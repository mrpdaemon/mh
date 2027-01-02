package fakegh

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// response is GitHub's answer to a query. Without data, the query was refused.
type response struct {
	Data   map[string]any   `json:"data,omitempty"`
	Errors []map[string]any `json:"errors,omitempty"`
}

// answer has the fields that the queries of internal/github ask for. Whoever needs another
// one there adds it to the objects here and to schemaText, which a test compares.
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
	if err := d.check(); err != nil {
		return nil, err
	}
	return d.answer(s.root())
}

func (s *state) root() object {
	return object{
		"repository": resolver(func(args map[string]any) (any, error) {
			return s.repository(take[string](args, "owner") + "/" + take[string](args, "name"))
		}),
		"viewer": object{"__typename": "User", "login": s.login(), "isViewer": true},
		"search": resolver(s.search),
		"node": resolver(func(args map[string]any) (any, error) {
			id := take[string](args, "id")
			for _, pr := range s.PRs {
				for _, t := range s.threads(pr) {
					if t := t.(object); t["id"] == id {
						return t, nil
					}
				}
			}
			return nil, notFound(fmt.Sprintf("Could not resolve to a node with the global id of '%s'.", id))
		}),
	}
}

// search finds the open PRs where the user's review is requested, and nothing else.
func (s *state) search(args map[string]any) (any, error) {
	kind, query := take[string](args, "type"), take[string](args, "query")
	if kind != "ISSUE" || query != "is:pr is:open review-requested:@me" {
		return nil, fmt.Errorf("it can't search for %q of type %s", query, kind)
	}
	nodes := []any{}
	for _, pr := range slices.Backward(s.PRs) {
		if pr.State == "OPEN" && slices.Contains(pr.Requested, s.login()) && !s.hides(pr.Repo) {
			nodes = append(nodes, s.node(pr))
		}
	}
	return connection("search", nodes)(args)
}

func (s *state) hides(repo string) bool { return contains(s.Hidden, repo) }

// contains compares names of repos as GitHub does, without regard to case.
func contains(repos []string, repo string) bool {
	return slices.ContainsFunc(repos, func(r string) bool { return strings.EqualFold(r, repo) })
}

func (s *state) repository(name string) (any, error) {
	if s.hides(name) {
		return nil, notFound(fmt.Sprintf("Could not resolve to a Repository with the name '%s'.", name))
	}
	for _, pr := range s.PRs {
		if strings.EqualFold(pr.Repo, name) {
			name = pr.Repo // GitHub's spelling
		}
	}
	return s.repo(name), nil
}

func (s *state) repo(name string) object {
	return object{
		"nameWithOwner": name,
		"visibility":    s.visibility(name),
		"pullRequests": resolver(func(args map[string]any) (any, error) {
			branch, order := take[string](args, "headRefName"), take[map[string]any](args, "orderBy")
			if !reflect.DeepEqual(order, map[string]any{"field": "CREATED_AT", "direction": "DESC"}) {
				return nil, fmt.Errorf("it can't be ordered by %v", order)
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
		"issueOrPullRequest": resolver(func(args map[string]any) (any, error) {
			number := take[int](args, "number")
			if pr := s.pr(number); pr != nil && pr.Repo == name {
				return s.node(pr), nil
			}
			for _, i := range s.Issues {
				if i.Number == number && strings.EqualFold(i.Repo, name) {
					return object{"__typename": "Issue", "url": fmt.Sprintf("https://github.com/%s/issues/%d", i.Repo, number)}, nil
				}
			}
			return nil, notFound(fmt.Sprintf("Could not resolve to an issue or pull request with the number of %d.", number))
		}),
	}
}

func (s *state) visibility(repo string) string {
	if contains(s.Private, repo) {
		return "PRIVATE"
	}
	return "PUBLIC"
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
			"id": r.ID, "url": r.URL, "author": orNull(r.Author, "login"), "viewerDidAuthor": r.Author == s.login(), "body": r.Body,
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
		nodes = append(nodes, s.comment(c))
	}
	return connection("comments", nodes)
}

func (s *state) comment(c Comment) object {
	return object{
		"id": c.ID, "url": c.URL, "author": orNull(c.Author, "login"), "viewerDidAuthor": c.Author == s.login(),
		"body": c.Body, "createdAt": c.At,
	}
}

// threads returns the threads of a PR, without those of others' pending reviews.
func (s *state) threads(pr *PR) []any {
	pending := map[string]string{} // the authors of pending reviews by ID
	for _, r := range pr.Reviews {
		if r.State == "PENDING" {
			pending[r.ID] = r.Author
		}
	}
	threads := []any{}
	for _, t := range pr.Threads {
		comments := []any{}
		for _, c := range t.Comments {
			author, isPending := pending[c.Review]
			if isPending && author != s.login() {
				continue
			}
			n := s.comment(c)
			n["__typename"], n["state"], n["publishedAt"] = "PullRequestReviewComment", "SUBMITTED", c.At
			if isPending {
				n["state"], n["publishedAt"] = "PENDING", nil
			}
			n["originalCommit"], n["pullRequestReview"] = object{"oid": c.Commit}, object{"id": c.Review}
			comments = append(comments, n)
		}
		if len(comments) == 0 {
			continue
		}
		side := "RIGHT"
		if t.Old {
			side = "LEFT"
		}
		// startLine is there for a single line too, and only the other two fields say that it's one.
		n := object{
			"__typename": "PullRequestReviewThread", "id": t.ID, "path": t.Path,
			"line": t.Line, "startLine": t.Line, "startDiffSide": nil, "diffSide": side,
			"originalLine": t.Line, "originalStartLine": nil,
			"subjectType": "LINE", "isResolved": t.Resolved, "isOutdated": t.Outdated, "comments": connection(t.ID, comments),
		}
		if t.StartLine != 0 {
			n["startLine"], n["originalStartLine"], n["startDiffSide"] = t.StartLine, t.StartLine, side
		}
		if t.Outdated {
			n["line"], n["startLine"] = nil, nil
		}
		if t.Line == 0 { // a guess: no such thread has been seen
			n["subjectType"] = "FILE"
			n["line"], n["startLine"], n["originalLine"] = nil, nil, nil
		}
		threads = append(threads, n)
	}
	return threads
}

// requests returns a PR's review requests, and the user's own one if there is one.
func (s *state) requests(pr *PR) (all resolver, own any) {
	nodes := []any{}
	for i, login := range pr.Requested {
		if login == "" {
			nodes = append(nodes, object{"requestedReviewer": nil})
			continue
		}
		isViewer := login == s.login()
		n := object{"id": fmt.Sprintf("RR_%d_%d", pr.Number, i), "requestedReviewer": object{"__typename": "User", "login": login, "isViewer": isViewer}}
		if isViewer {
			own = n
		}
		nodes = append(nodes, n)
	}
	return connection("reviewRequests", nodes), own
}

func (s *state) node(pr *PR) object {
	threads := s.threads(pr)
	for i := range pr.Open + pr.Resolved {
		threads = append(threads, object{"isResolved": i >= pr.Open})
	}
	requests, own := s.requests(pr)
	n := object{
		"__typename": "PullRequest",
		"number":     pr.Number, "url": pr.url(), "title": pr.Title, "body": pr.Body,
		"author": orNull(pr.Author, "login"), "viewerDidAuthor": pr.Author == s.login(),
		"repository":     s.repo(pr.Repo),
		"reviewRequests": requests, "viewerLatestReviewRequest": own,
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
