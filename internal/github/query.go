package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
)

// fragments are the sets of fields that a query can spread, each as "...<name> ".
var fragments = []struct{ name, fields string }{
	{"pr", prFields},
	{"details", detailsFields},
	{"threadComment", threadCommentFields},
}

// query is a GraphQL query under construction. Names go in as variables, never as
// part of its text.
type query struct {
	body   strings.Builder
	params []string
	vars   map[string]any
	repos  int
	accept func(graphError) bool // says whether the answer is of use despite an error; may be nil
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

// text adds the fragments that the query spreads, and only those: GitHub refuses a query
// with one that isn't used.
func (q *query) text(stacks bool) string {
	text := "query(" + strings.Join(q.params, ", ") + ") {\n" + q.body.String() + "}\n"
	for _, f := range fragments {
		if strings.Contains(q.body.String(), "..."+f.name+" ") {
			text += "fragment " + f.name + " " + f.fields + "\n"
		}
	}
	if !stacks {
		text = strings.ReplaceAll(text, stackFields, "")
	}
	return text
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
// is returned, unless q.accept accepts it.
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
			if q.accept != nil && q.accept(e) {
				continue
			}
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
