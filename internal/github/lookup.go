package github

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/mrpdaemon/mh/internal/repo"
)

// batch is how many branches or PRs one request asks about.
const batch = 50

// perBranch is how many PRs a request asks for per branch, the newest first. PRs from
// forks count towards it, since GitHub has no filter for them.
const perBranch = 20

// Slug names a repo on GitHub.
type Slug = repo.Slug

// Origin returns the repo on GitHub that a checkout's origin names.
func Origin(ctx context.Context, checkout string) (Slug, error) { return repo.Origin(ctx, checkout) }

// Ref is a branch of a repo on GitHub.
type Ref struct {
	Slug
	Branch string `json:"branch"`
}

// PRRef is a number in a repo on GitHub, such as that of a PR.
type PRRef struct {
	Slug
	Number int `json:"number"`
}

func (r PRRef) String() string { return fmt.Sprintf("%s#%d", r.Slug, r.Number) }

// canExist is false for a number for which GitHub would refuse the whole request.
func (r PRRef) canExist() bool { return r.Number > 0 && r.Number <= math.MaxInt32 }

// Answer is what GitHub said about some branches and numbers.
type Answer struct {
	AsOf     time.Time
	PRs      map[Ref][]PR // by head branch, newest first, without PRs from forks
	Numbered map[PRRef]PR // by number, forks' PRs included; without the numbers that aren't a PR's
	Unseen   []Slug       // the repos that don't exist or that gh has no access to
	// Failed has the repos with a number whose PR couldn't be read. Numbered has none of theirs.
	Failed map[Slug]error
}

// Shown returns the PR that stands for ref, as the function Shown has it.
func (a Answer) Shown(ref Ref) (PR, bool) { return Shown(a.PRs[ref]) }

// Lookup is LookupAll for branches.
func Lookup(ctx context.Context, run Runner, refs []Ref) (Answer, error) {
	return LookupAll(ctx, run, refs, nil)
}

// LookupNumbers is LookupAll for the PRs of one repo. visible is false if gh can't see it.
func LookupNumbers(ctx context.Context, run Runner, slug Slug, numbers []int) (prs map[int]PR, visible bool, err error) {
	var refs []PRRef
	for _, n := range numbers {
		refs = append(refs, PRRef{slug, n})
	}
	a, err := LookupAll(ctx, run, nil, refs)
	if err == nil {
		err = a.Failed[slug]
	}
	if err != nil || len(a.Unseen) > 0 {
		return nil, false, err
	}
	prs = map[int]PR{}
	for ref, pr := range a.Numbered {
		prs[ref.Number] = pr
	}
	return prs, true, nil
}

// LookupAll asks GitHub for the PRs of branches, and for PRs by number, with one request
// per 50 of them. A repo that gh can't see isn't an error, see Answer.Unseen, and neither is
// a number whose PR can't be read, see Answer.Failed. A branch whose PRs can't be read is one.
func LookupAll(ctx context.Context, run Runner, branches []Ref, numbers []PRRef) (Answer, error) {
	a := Answer{AsOf: now(), PRs: map[Ref][]PR{}, Numbered: map[PRRef]PR{}, Failed: map[Slug]error{}}
	var all []wanted
	for _, ref := range unique(branches) {
		all = append(all, wanted{Slug: ref.Slug, branch: ref.Branch})
	}
	for _, ref := range unique(numbers) {
		if ref.canExist() {
			all = append(all, wanted{Slug: ref.Slug, number: ref.Number})
		}
	}
	for part := range slices.Chunk(all, batch) {
		if err := a.lookup(ctx, run, part); err != nil {
			return Answer{}, err
		}
	}
	maps.DeleteFunc(a.Numbered, func(ref PRRef, _ PR) bool { return a.Failed[ref.Slug] != nil })
	return a, nil
}

// fail notes that the PR of a number can't be read.
func (a *Answer) fail(w wanted, err error) {
	if a.Failed[w.Slug] == nil {
		a.Failed[w.Slug] = err
	}
}

// wanted is a branch whose PRs are looked up, or a PR's number.
type wanted struct {
	Slug
	branch string
	number int // 0 for a branch
}

func (a *Answer) lookup(ctx context.Context, run Runner, all []wanted) error {
	q := newQuery()
	repos := byRepo(all, func(w wanted) Slug { return w.Slug })
	for _, items := range repos {
		q.repo(items[0].Slug)
		for i, w := range items {
			if w.number != 0 {
				fmt.Fprintf(&q.body, "    p%d: pullRequest(number: %s) { ...pr }\n", i, q.variable("Int!", w.number))
				continue
			}
			fmt.Fprintf(&q.body, "    b%d: pullRequests(headRefName: %s, first: %d, orderBy: {field: CREATED_AT, direction: DESC}) { nodes { ...pr } }\n",
				i, q.variable("String!", w.branch), perBranch)
		}
		q.body.WriteString("  }\n")
	}
	numbers := map[string]wanted{} // by alias
	for r, items := range repos {
		for i, w := range items {
			if w.number != 0 {
				numbers[fmt.Sprintf("r%d/p%d", r, i)] = w
			}
		}
	}
	q.accept = func(e graphError) bool {
		if len(e.Path) < 2 {
			return false
		}
		w, ok := numbers[graphError{Path: e.Path[:2]}.alias()]
		if ok {
			a.fail(w, fmt.Errorf("PR #%d: %s", w.number, cmp.Or(e.Message, "GitHub gave no reason")))
		}
		return ok
	}
	var data map[string]map[string]*struct {
		node          // of a number
		Nodes []*node // of a branch
	}
	missing, err := q.ask(ctx, run, &data)
	if err != nil {
		return err
	}
	for r, items := range repos {
		repo, slug := fmt.Sprintf("r%d", r), items[0].Slug
		if data[repo] == nil && missing[repo] {
			if !slices.Contains(a.Unseen, slug) {
				a.Unseen = append(a.Unseen, slug)
			}
			continue
		}
		for i, w := range items {
			if w.number != 0 {
				alias := fmt.Sprintf("p%d", i)
				found := data[repo][alias]
				if found == nil {
					if !missing[repo+"/"+alias] {
						a.fail(w, fmt.Errorf("GitHub's answer has nothing about PR #%d of %s", w.number, slug))
					}
					continue
				}
				pr, err := found.pr(a.AsOf)
				if err != nil {
					a.fail(w, err)
					continue
				}
				a.Numbered[PRRef{slug, w.number}] = pr
				continue
			}
			found := data[repo][fmt.Sprintf("b%d", i)]
			if found == nil {
				return fmt.Errorf("GitHub's answer has nothing about branch %s of %s", w.branch, slug)
			}
			ref := Ref{slug, w.branch}
			for _, n := range found.Nodes {
				if n == nil || n.IsCrossRepository {
					continue
				}
				pr, err := n.pr(a.AsOf)
				if err != nil {
					return err
				}
				a.PRs[ref] = append(a.PRs[ref], pr)
			}
		}
	}
	return nil
}

// now is the time of a lookup.
func now() time.Time { return time.Now().UTC().Truncate(time.Second) }

func unique[T comparable](items []T) (kept []T) {
	seen := map[T]bool{}
	for _, item := range items {
		if !seen[item] {
			seen[item] = true
			kept = append(kept, item)
		}
	}
	return kept
}

// byRepo groups items by their repo, in the order in which the repos first appear.
func byRepo[T any](items []T, repo func(T) Slug) (groups [][]T) {
	index := map[Slug]int{}
	for _, item := range items {
		i, ok := index[repo(item)]
		if !ok {
			i = len(groups)
			index[repo(item)] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], item)
	}
	return groups
}
