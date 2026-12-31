package fakegh

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// response is GitHub's answer to a query. Without data, the query was refused.
type response struct {
	Data   map[string]any   `json:"data,omitempty"`
	Errors []map[string]any `json:"errors,omitempty"`
}

// These are the queries of internal/github, with each run of whitespace as one space.
// Whoever changes one there changes what node answers here.
var (
	operation  = regexp.MustCompile(`^query\(([^)]*)\) \{ (.*) \} fragment pr on PullRequest \{ (.*) \}$`)
	parameter  = regexp.MustCompile(`^\$(\w+): (String!|Int!)$`)
	repository = regexp.MustCompile(`^(\w+): repository\(owner: \$(\w+), name: \$(\w+)\) \{ `)
	byBranch   = regexp.MustCompile(`^(\w+): pullRequests\(headRefName: \$(\w+), first: 20, orderBy: \{field: CREATED_AT, direction: DESC\}\) \{ nodes \{ \.\.\.pr \} \} `)
	byNumber   = regexp.MustCompile(`^(\w+): pullRequest\(number: \$(\w+)\) \{ \.\.\.pr \} `)
)

const (
	stackFields = "stack { number size } stackEntry { position } "
	prFields    = "number url title state isDraft mergeable isCrossRepository baseRefName headRefName headRefOid " +
		"reviewDecision statusCheckRollup { state } reviewThreads(first: 100) { nodes { isResolved } } " +
		"headRef { target { ... on Commit { committedDate } } } " +
		"reviews(last: 20) { nodes { url author { login } viewerDidAuthor state submittedAt commit { oid } comments { totalCount } } } " +
		"comments(last: 20) { nodes { url author { login } viewerDidAuthor createdAt } } " + stackFields +
		"mergeCommit { oid } mergedAt"
)

func (s *state) answer(req Request) (*response, error) {
	m := operation.FindStringSubmatch(strings.Join(strings.Fields(req.Query), " "))
	if m == nil {
		return nil, errors.New("it isn't one of internal/github's")
	}
	vars, err := variables(m[1], req.Variables)
	if err != nil {
		return nil, err
	}
	stacks := m[3] == prFields
	if !stacks && m[3] != strings.Replace(prFields, stackFields, "", 1) {
		return nil, errors.New("it asks for other fields of a PR")
	}
	a := &response{}
	if stacks && s.NoStacks {
		for _, field := range []string{"stack", "stackEntry"} {
			a.Errors = append(a.Errors, map[string]any{
				"path":       []any{"fragment pr", field},
				"extensions": map[string]any{"code": "undefinedField", "typeName": "PullRequest", "fieldName": field},
				"message":    fmt.Sprintf("Field '%s' doesn't exist on type 'PullRequest'", field),
			})
		}
		return a, nil
	}
	a.Data = map[string]any{}
	notFound := func(message string, path ...any) {
		a.Errors = append(a.Errors, map[string]any{"type": "NOT_FOUND", "path": path, "message": message})
	}

	rest := m[2] + " "
	// next consumes what re matches at the start of rest.
	next := func(re *regexp.Regexp) []string {
		m := re.FindStringSubmatch(rest)
		if m != nil {
			rest = rest[len(m[0]):]
		}
		return m
	}
	for rest != "" {
		r := next(repository)
		if r == nil {
			return nil, fmt.Errorf("unexpected %q", rest)
		}
		owner, isOwner := vars[r[2]].(string)
		name, isName := vars[r[3]].(string)
		if !isOwner || !isName {
			return nil, fmt.Errorf("%s has no owner or name", r[1])
		}
		repo := owner + "/" + name
		hidden := slices.Contains(s.Hidden, repo)
		found := map[string]any{}
		for !strings.HasPrefix(rest, "} ") {
			if b := next(byBranch); b != nil {
				branch, ok := vars[b[2]].(string)
				if !ok {
					return nil, fmt.Errorf("%s has no branch", b[1])
				}
				found[b[1]] = map[string]any{"nodes": s.byBranch(repo, branch, stacks)}
			} else if p := next(byNumber); p != nil {
				number, ok := vars[p[2]].(int)
				if !ok {
					return nil, fmt.Errorf("%s has no number", p[1])
				}
				if pr := s.pr(number); pr != nil && pr.Repo == repo {
					found[p[1]] = s.node(pr, stacks)
				} else {
					found[p[1]] = nil
					if !hidden {
						notFound(fmt.Sprintf("Could not resolve to a PullRequest with the number of %d.", number), r[1], p[1])
					}
				}
			} else {
				return nil, fmt.Errorf("unexpected %q", rest)
			}
		}
		rest = rest[len("} "):]
		if hidden {
			a.Data[r[1]] = nil
			notFound(fmt.Sprintf("Could not resolve to a Repository with the name '%s'.", repo), r[1])
		} else {
			a.Data[r[1]] = found
		}
	}
	return a, nil
}

// variables returns the values of the declared parameters, each a string or an int.
func variables(declared string, values map[string]any) (map[string]any, error) {
	vars := map[string]any{}
	for p := range strings.SplitSeq(declared, ", ") {
		m := parameter.FindStringSubmatch(p)
		if m == nil {
			return nil, fmt.Errorf("unexpected parameter %q", p)
		}
		switch v := values[m[1]].(type) {
		case string:
			if m[2] == "String!" {
				vars[m[1]] = v
			}
		case float64:
			if m[2] == "Int!" && v == float64(int(v)) {
				vars[m[1]] = int(v)
			}
		}
		if vars[m[1]] == nil {
			return nil, fmt.Errorf("variable $%s of type %s was given %v", m[1], m[2], values[m[1]])
		}
	}
	if len(vars) != len(values) {
		return nil, errors.New("it doesn't declare all of its variables")
	}
	return vars, nil
}

func (s *state) byBranch(repo, branch string, stacks bool) []any {
	nodes := []any{}
	for _, pr := range slices.Backward(s.PRs) {
		if pr.Repo == repo && pr.Branch == branch && len(nodes) < 20 {
			nodes = append(nodes, s.node(pr, stacks))
		}
	}
	return nodes
}

// orNull is an object with one field, or null without a value for it.
func orNull(value, field string) any {
	if value == "" {
		return nil
	}
	return map[string]any{field: value}
}

// newest is a connection with the last 20 nodes.
func newest(nodes []any) map[string]any {
	return map[string]any{"nodes": nodes[max(0, len(nodes)-20):]}
}

func (s *state) reviews(pr *PR) map[string]any {
	nodes := []any{}
	for _, r := range pr.Reviews {
		n := map[string]any{
			"url": r.URL, "author": orNull(r.Author, "login"), "viewerDidAuthor": r.Author == s.login(),
			"state": r.State, "submittedAt": r.At, "commit": orNull(r.Commit, "oid"),
			"comments": map[string]any{"totalCount": r.Comments},
		}
		if r.State == "PENDING" {
			if r.Author != s.login() {
				continue // only its author sees it
			}
			n["submittedAt"] = nil
		}
		nodes = append(nodes, n)
	}
	return newest(nodes)
}

func (s *state) comments(pr *PR) map[string]any {
	nodes := []any{}
	for _, c := range pr.Comments {
		nodes = append(nodes, map[string]any{
			"url": c.URL, "author": orNull(c.Author, "login"), "viewerDidAuthor": c.Author == s.login(), "createdAt": c.At,
		})
	}
	return newest(nodes)
}

// node is a PR with the fields of prFields.
func (s *state) node(pr *PR, stacks bool) map[string]any {
	threads := []any{}
	for i := range min(pr.Open+pr.Resolved, 100) {
		threads = append(threads, map[string]any{"isResolved": i >= pr.Open})
	}
	n := map[string]any{
		"number": pr.Number, "url": pr.url(), "title": pr.Title,
		"state": pr.State, "isDraft": pr.Draft, "mergeable": pr.Mergeable, "isCrossRepository": pr.Fork,
		"baseRefName": pr.Base, "headRefName": pr.Branch, "headRefOid": pr.Head,
		"reviewDecision": nil, "statusCheckRollup": orNull(pr.Checks, "state"),
		"reviewThreads": map[string]any{"nodes": threads},
		"headRef":       nil, "reviews": s.reviews(pr), "comments": s.comments(pr),
		"mergeCommit": orNull(pr.MergeCommit, "oid"), "mergedAt": pr.MergedAt,
	}
	if pr.HeadAt != nil {
		n["headRef"] = map[string]any{"target": map[string]any{"committedDate": pr.HeadAt}}
	}
	if pr.Review != "" {
		n["reviewDecision"] = pr.Review
	}
	if stacks {
		n["stack"], n["stackEntry"] = nil, nil
		if pr.Stack != 0 {
			size := 0
			for _, other := range s.PRs {
				if other.Stack == pr.Stack {
					size++
				}
			}
			n["stack"] = map[string]any{"number": pr.Stack, "size": size}
			n["stackEntry"] = map[string]any{"position": pr.Position}
		}
	}
	return n
}
