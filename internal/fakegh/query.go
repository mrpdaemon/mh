package fakegh

import (
	"fmt"
	"reflect"
	"slices"
)

// response is GitHub's answer to a query. Without data, the query was refused.
type response struct {
	Data   map[string]any   `json:"data,omitempty"`
	Errors []map[string]any `json:"errors,omitempty"`
}

// answer has the fields that the queries of internal/github ask for. Whoever changes one
// there changes the objects here.
func (s *state) answer(req Request) (*response, error) {
	d, err := parse(req.Query, req.Variables)
	if err != nil {
		return nil, err
	}
	var missing []string
	if s.NoStacks {
		missing = []string{"stack", "stackEntry"}
	}
	if errs := d.refusal(missing...); errs != nil {
		return &response{Errors: errs}, nil
	}
	return d.answer(object{
		"repository": resolver(func(args map[string]any) (any, error) {
			return s.repository(take[string](args, "owner") + "/" + take[string](args, "name"))
		}),
	})
}

func (s *state) repository(name string) (any, error) {
	if slices.Contains(s.Hidden, name) {
		return nil, notFound(fmt.Sprintf("Could not resolve to a Repository with the name '%s'.", name))
	}
	return object{
		"pullRequests": resolver(func(args map[string]any) (any, error) {
			branch, order := take[string](args, "headRefName"), take[map[string]any](args, "orderBy")
			if branch == "" || !reflect.DeepEqual(order, map[string]any{"field": "CREATED_AT", "direction": "DESC"}) {
				return nil, fmt.Errorf("it can't be asked for branch %q, ordered by %v", branch, order)
			}
			nodes := []any{}
			for _, pr := range slices.Backward(s.PRs) {
				if pr.Repo == name && pr.Branch == branch {
					nodes = append(nodes, s.node(pr))
				}
			}
			return connection("pullRequests", nodes)(args)
		}),
		"pullRequest": resolver(func(args map[string]any) (any, error) {
			number := take[int](args, "number")
			if pr := s.pr(number); pr != nil && pr.Repo == name {
				return s.node(pr), nil
			}
			return nil, notFound(fmt.Sprintf("Could not resolve to a PullRequest with the number of %d.", number))
		}),
	}, nil
}

// orNull is an object with one field, or null without a value for it.
func orNull(value, field string) any {
	if value == "" {
		return nil
	}
	return object{field: value}
}

func (s *state) reviews(pr *PR) resolver {
	nodes := []any{}
	for _, r := range pr.Reviews {
		n := object{
			"url": r.URL, "author": orNull(r.Author, "login"), "viewerDidAuthor": r.Author == s.login(),
			"state": r.State, "submittedAt": r.At, "commit": orNull(r.Commit, "oid"),
			"comments": object{"totalCount": r.Comments},
		}
		if r.State == "PENDING" {
			if r.Author != s.login() {
				continue // only its author sees it
			}
			n["submittedAt"] = nil
		}
		nodes = append(nodes, n)
	}
	return connection("reviews", nodes)
}

func (s *state) comments(pr *PR) resolver {
	nodes := []any{}
	for _, c := range pr.Comments {
		nodes = append(nodes, object{
			"url": c.URL, "author": orNull(c.Author, "login"), "viewerDidAuthor": c.Author == s.login(), "createdAt": c.At,
		})
	}
	return connection("comments", nodes)
}

func (s *state) node(pr *PR) object {
	threads := []any{}
	for i := range pr.Open + pr.Resolved {
		threads = append(threads, object{"isResolved": i >= pr.Open})
	}
	n := object{
		"__typename": "PullRequest",
		"number":     pr.Number, "url": pr.url(), "title": pr.Title,
		"state": pr.State, "isDraft": pr.Draft, "mergeable": pr.Mergeable, "isCrossRepository": pr.Fork,
		"baseRefName": pr.Base, "headRefName": pr.Branch, "headRefOid": pr.Head,
		"reviewDecision": nil, "statusCheckRollup": orNull(pr.Checks, "state"),
		"reviewThreads": connection("reviewThreads", threads),
		"headRef":       nil, "reviews": s.reviews(pr), "comments": s.comments(pr),
		"mergeCommit": orNull(pr.MergeCommit, "oid"), "mergedAt": pr.MergedAt,
		"stack": nil, "stackEntry": nil,
	}
	if pr.HeadAt != nil {
		n["headRef"] = object{"target": object{"__typename": "Commit", "committedDate": pr.HeadAt}}
	}
	if pr.Review != "" {
		n["reviewDecision"] = pr.Review
	}
	if pr.Stack != 0 {
		size := 0
		for _, other := range s.PRs {
			if other.Stack == pr.Stack {
				size++
			}
		}
		n["stack"] = object{"number": pr.Stack, "size": size}
		n["stackEntry"] = object{"position": pr.Position}
	}
	return n
}
