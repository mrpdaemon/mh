package github

import (
	"context"
	"errors"
	"fmt"
)

// Found is a PR that Search found.
type Found struct {
	PRRef
	URL    string
	Title  string
	Author string // a login; "ghost" for a deleted account
	Draft  bool
}

// requestedSearch also finds requests to the user's teams, as GitHub documents it.
const requestedSearch = "is:pr is:open review-requested:@me"

// Search asks GitHub for the open PRs of all repos where the user's review is requested.
// leftOut is how many more there are that gh has no access to, such as those of an
// organization that wants SAML.
func Search(ctx context.Context, run Runner) (found []Found, leftOut int, err error) {
	type result struct {
		Number     int
		URL        string
		Title      string
		IsDraft    bool
		Author     *author
		Repository struct{ NameWithOwner string }
	}
	var results pages[result]
	for !results.done {
		q := newQuery()
		q.accept = aboutResult
		fmt.Fprintf(&q.body, "  search(type: ISSUE, query: %s, %s) {\n    %s\n"+
			"    nodes { ... on PullRequest { number url title isDraft author { login } repository { nameWithOwner } } }\n  }\n",
			q.variable("String!", requestedSearch), results.args(q), pageFields)
		var data struct{ Search *connection[result] }
		if _, err := q.ask(ctx, run, &data); err != nil {
			return nil, 0, err
		}
		if data.Search == nil {
			return nil, 0, errors.New("GitHub's answer has no search results")
		}
		if err := results.add(data.Search); err != nil {
			return nil, 0, err
		}
	}
	found, leftOut = []Found{}, results.nulls
	for _, r := range results.nodes {
		if r.Repository.NameWithOwner == "" {
			leftOut++
			continue
		}
		slug, err := parseSlug(r.Repository.NameWithOwner)
		if err != nil {
			return nil, 0, err
		}
		found = append(found, Found{PRRef: PRRef{slug, r.Number}, URL: r.URL, Title: r.Title, Author: r.Author.name(), Draft: r.IsDraft})
	}
	return found, leftOut, nil
}

// aboutResult says whether an error is about one of a search's results, which GitHub then
// gives as null.
func aboutResult(e graphError) bool {
	return len(e.Path) >= 3 && e.Path[0] == "search" && e.Path[1] == "nodes" && (e.Type == "FORBIDDEN" || e.Type == "NOT_FOUND")
}
