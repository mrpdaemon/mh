package github

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// batch is how many branches or PRs one request asks about.
const batch = 50

// perBranch is how many PRs a request asks for per branch, the newest first. PRs from
// forks count towards it, since GitHub has no filter for them.
const perBranch = 20

// Ref is a branch of a repo on GitHub.
type Ref struct {
	Slug
	Branch string `json:"branch"`
}

// Answer is what GitHub said about some branches.
type Answer struct {
	AsOf   time.Time
	PRs    map[Ref][]PR // by head branch, newest first, without PRs from forks
	Unseen []Slug       // the repos that don't exist or that gh has no access to
}

// Shown returns the PR that stands for ref, as the function Shown has it.
func (a Answer) Shown(ref Ref) (PR, bool) { return Shown(a.PRs[ref]) }

// Lookup asks GitHub for the PRs of refs, with one request per 50 of them. A repo that
// gh can't see isn't an error, see Answer.Unseen.
func Lookup(ctx context.Context, run Runner, refs []Ref) (Answer, error) {
	a := Answer{AsOf: time.Now().UTC().Truncate(time.Second), PRs: map[Ref][]PR{}}
	var unique []Ref
	seen := map[Ref]bool{}
	for _, ref := range refs {
		if !seen[ref] {
			seen[ref] = true
			unique = append(unique, ref)
		}
	}
	for part := range slices.Chunk(unique, batch) {
		if err := a.lookup(ctx, run, part); err != nil {
			return Answer{}, err
		}
	}
	return a, nil
}

func (a *Answer) lookup(ctx context.Context, run Runner, refs []Ref) error {
	q := newQuery()
	var slugs []Slug
	branches := map[Slug][]string{}
	for _, ref := range refs {
		if branches[ref.Slug] == nil {
			slugs = append(slugs, ref.Slug)
		}
		branches[ref.Slug] = append(branches[ref.Slug], ref.Branch)
	}
	for _, slug := range slugs {
		q.repo(slug)
		for i, branch := range branches[slug] {
			fmt.Fprintf(&q.body, "    b%d: pullRequests(headRefName: %s, first: %d, orderBy: {field: CREATED_AT, direction: DESC}) { nodes { ...pr } }\n",
				i, q.variable("String!", branch), perBranch)
		}
		q.body.WriteString("  }\n")
	}
	var data map[string]map[string]*struct{ Nodes []*node }
	missing, err := q.ask(ctx, run, &data)
	if err != nil {
		return err
	}
	for r, slug := range slugs {
		alias := fmt.Sprintf("r%d", r)
		if data[alias] == nil && missing[alias] {
			if !slices.Contains(a.Unseen, slug) {
				a.Unseen = append(a.Unseen, slug)
			}
			continue
		}
		for i, branch := range branches[slug] {
			found := data[alias][fmt.Sprintf("b%d", i)]
			if found == nil {
				return fmt.Errorf("GitHub's answer has nothing about branch %s of %s", branch, slug)
			}
			ref := Ref{slug, branch}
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

// LookupNumbers asks GitHub for PRs of one repo by number, forks' PRs included.
// Numbers that aren't a PR's are left out. visible is false if gh can't see the repo.
func LookupNumbers(ctx context.Context, run Runner, slug Slug, numbers []int) (prs map[int]PR, visible bool, err error) {
	asOf := time.Now().UTC().Truncate(time.Second)
	prs = map[int]PR{}
	numbers = slices.Compact(slices.Sorted(slices.Values(numbers)))
	for part := range slices.Chunk(numbers, batch) {
		q := newQuery()
		q.repo(slug)
		for i, number := range part {
			fmt.Fprintf(&q.body, "    p%d: pullRequest(number: %s) { ...pr }\n", i, q.variable("Int!", number))
		}
		q.body.WriteString("  }\n")
		var data map[string]map[string]*node
		missing, err := q.ask(ctx, run, &data)
		if err != nil {
			return nil, false, err
		}
		if data["r0"] == nil && missing["r0"] {
			return nil, false, nil
		}
		for i, number := range part {
			alias := fmt.Sprintf("p%d", i)
			n := data["r0"][alias]
			switch {
			case n != nil:
				if prs[number], err = n.pr(asOf); err != nil {
					return nil, false, err
				}
			case !missing["r0/"+alias]:
				return nil, false, fmt.Errorf("GitHub's answer has nothing about PR #%d of %s", number, slug)
			}
		}
	}
	return prs, true, nil
}
