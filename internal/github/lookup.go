package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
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

// query is a GraphQL query under construction. Names go in as variables, never as
// part of its text.
type query struct {
	body   strings.Builder
	params []string
	vars   map[string]any
	repos  int
}

func newQuery() *query { return &query{vars: map[string]any{}} }

func (q *query) variable(kind string, value any) string {
	name := fmt.Sprintf("v%d", len(q.params))
	q.params = append(q.params, "$"+name+": "+kind)
	q.vars[name] = value
	return "$" + name
}

// repo opens the selection of a repo, with the next alias of r0, r1, and so on.
func (q *query) repo(slug Slug) {
	fmt.Fprintf(&q.body, "  r%d: repository(owner: %s, name: %s) {\n", q.repos, q.variable("String!", slug.Owner), q.variable("String!", slug.Name))
	q.repos++
}

func (q *query) text(stacks bool) string {
	return "query(" + strings.Join(q.params, ", ") + ") {\n" + q.body.String() + "}\n" + prFields(stacks)
}

// graphError is an error in an answer. Path has aliases, field names and indexes.
type graphError struct {
	Type       string
	Message    string
	Path       []any
	Extensions struct{ FieldName string }
}

func (e graphError) alias() string {
	var parts []string
	for _, p := range e.Path {
		parts = append(parts, fmt.Sprint(p))
	}
	return strings.Join(parts, "/")
}

func (e graphError) aboutStacks() bool {
	isStack := func(name any) bool { return name == "stack" || name == "stackEntry" }
	return isStack(e.Extensions.FieldName) || slices.ContainsFunc(e.Path, isStack) ||
		strings.Contains(e.Message, "'stack'") || strings.Contains(e.Message, "'stackEntry'")
}

// noStacks is set once GitHub has refused the fields for stacks, which are new and may go away.
var noStacks atomic.Bool

// ask sends the query and decodes the answer's data. missing has the aliases of what
// doesn't exist or can't be seen, such as "r0" or "r0/p3"; any other error in the answer
// is returned.
func (q *query) ask(ctx context.Context, run Runner, data any) (missing map[string]bool, err error) {
	stacks := !noStacks.Load()
	errs, err := q.send(ctx, run, stacks, data)
	if stacks && slices.ContainsFunc(errs, graphError.aboutStacks) {
		noStacks.Store(true)
		errs, err = q.send(ctx, run, false, data)
	}
	if err != nil && len(errs) == 0 {
		return nil, err
	}
	missing = map[string]bool{}
	for _, e := range errs {
		notFound := e.Type == "NOT_FOUND" && len(e.Path) <= 2
		noAccess := e.Type == "FORBIDDEN" && len(e.Path) == 1 // such as an organization that wants SAML
		if !notFound && !noAccess || len(e.Path) == 0 {
			if err == nil {
				err = errors.New(e.Message)
			}
			return nil, fmt.Errorf("asking GitHub about pull requests: %w", err)
		}
		missing[e.alias()] = true
	}
	return missing, nil
}

// send returns the errors in the answer. err is gh's own failure, which comes with
// an answer that has errors too.
func (q *query) send(ctx context.Context, run Runner, stacks bool, data any) ([]graphError, error) {
	// Not -F, which reads @file and turns a branch named 123 or true into another type.
	request, err := json.Marshal(map[string]any{"query": q.text(stacks), "variables": q.vars})
	if err != nil {
		return nil, err
	}
	out, runErr := run(ctx, []string{"api", "graphql", "--input", "-"}, request)
	var answer struct {
		Data   json.RawMessage
		Errors []graphError
	}
	if err := json.Unmarshal(out, &answer); err != nil {
		if runErr != nil {
			return nil, runErr
		}
		return nil, fmt.Errorf("gh printed something other than GitHub's answer: %w", err)
	}
	if runErr != nil && len(answer.Errors) == 0 {
		return nil, runErr
	}
	if len(answer.Data) > 0 {
		if err := json.Unmarshal(answer.Data, data); err != nil {
			return nil, fmt.Errorf("reading GitHub's answer: %w", err)
		}
	}
	return answer.Errors, runErr
}
