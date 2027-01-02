package github

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// PRDetails is what GitHub said about a PR that the user may review.
type PRDetails struct {
	PRRef       // with GitHub's spelling of the repo
	URL         string
	Title       string
	Description string
	Author      string // a login; "ghost" for a deleted account
	Own         bool   // opened by the account that gh is logged in to
	State       string // Open, Merged or Closed
	Draft       bool
	Fork        bool
	Head        string // a commit ID
	Branch      string // the head's, in the fork if it's from one
	Base        string // a branch
	Public      bool   // the repo is
	Requested   bool   // the user's review is, see detailsNode.requested
}

// DetailsAnswer is what GitHub said about some numbers. Each one that was asked about is in
// PRs, Issues or Missing, or its repo is in Unseen.
type DetailsAnswer struct {
	AsOf    time.Time
	Login   string // of the account that gh is logged in to
	PRs     map[PRRef]PRDetails
	Issues  map[PRRef]string // their URLs
	Missing []PRRef
	Unseen  []Slug // the repos that don't exist or that gh has no access to
}

const detailsFields = `on IssueOrPullRequest {
  __typename
  ... on Issue { url }
  ... on PullRequest {
    number url title body state isDraft
    author { login } viewerDidAuthor
    isCrossRepository headRefOid headRefName baseRefName
    ` + requestFields + `
  }
}`

// requestFields is what detailsNode.requested needs.
const requestFields = `viewerLatestReviewRequest { id }
    reviewRequests(first: 100) { nodes { requestedReviewer { ... on User { isViewer } } } }`

// requested says whether the user's review is requested. This is a guess from GitHub's schema
// that no real request has confirmed. A request to a team of the user's would show only in
// viewerLatestReviewRequest, if at all, and whether that one ends with the user's review isn't
// known. A request to a team that the user can't see has a null reviewer.
func (n *detailsNode) requested() bool {
	if n.ViewerLatestReviewRequest != nil {
		return true
	}
	for _, r := range n.ReviewRequests.Nodes {
		if r != nil && r.RequestedReviewer != nil && r.RequestedReviewer.IsViewer {
			return true
		}
	}
	return false
}

// detailsNode is an issue or a PR in GitHub's answer.
type detailsNode struct {
	Typename          string `json:"__typename"`
	URL               string
	Number            int
	Title             string
	Body              string
	State             string
	IsDraft           bool
	Author            *author
	ViewerDidAuthor   bool
	IsCrossRepository bool
	HeadRefOID        string
	HeadRefName       string
	BaseRefName       string

	ViewerLatestReviewRequest *struct{ ID string }
	ReviewRequests            struct {
		Nodes []*struct {
			RequestedReviewer *struct{ IsViewer bool }
		}
	}
}

// Details asks GitHub what the numbers of refs are, and about those that are PRs, with one
// request per 50 of them.
func Details(ctx context.Context, run Runner, refs []PRRef) (DetailsAnswer, error) {
	a := DetailsAnswer{AsOf: now(), PRs: map[PRRef]PRDetails{}, Issues: map[PRRef]string{}}
	var all []PRRef
	for _, ref := range unique(refs) {
		if ref.canExist() {
			all = append(all, ref)
		} else {
			a.Missing = append(a.Missing, ref)
		}
	}
	for part := range slices.Chunk(all, batch) {
		if err := a.ask(ctx, run, part); err != nil {
			return DetailsAnswer{}, err
		}
	}
	return a, nil
}

func (a *DetailsAnswer) ask(ctx context.Context, run Runner, refs []PRRef) error {
	q := newQuery()
	q.body.WriteString("  viewer { login }\n")
	repos := byRepo(refs, func(r PRRef) Slug { return r.Slug })
	for _, refs := range repos {
		q.repo(refs[0].Slug)
		q.body.WriteString("    nameWithOwner visibility\n")
		for i, ref := range refs {
			fmt.Fprintf(&q.body, "    p%d: issueOrPullRequest(number: %s) { ...details }\n", i, q.variable("Int!", ref.Number))
		}
		q.body.WriteString("  }\n")
	}
	var data map[string]map[string]json.RawMessage
	missing, err := q.ask(ctx, run, &data)
	if err != nil {
		return err
	}
	field := func(of, name string, to any) error {
		if err := json.Unmarshal(data[of][name], to); err != nil {
			return fmt.Errorf("reading %s of %s in GitHub's answer: %w", name, of, err)
		}
		return nil
	}
	if err := field("viewer", "login", &a.Login); err != nil {
		return err
	}
	for r, refs := range repos {
		repo := fmt.Sprintf("r%d", r)
		if data[repo] == nil && missing[repo] {
			if !slices.Contains(a.Unseen, refs[0].Slug) {
				a.Unseen = append(a.Unseen, refs[0].Slug)
			}
			continue
		}
		var name, visibility string
		if err := field(repo, "nameWithOwner", &name); err != nil {
			return err
		}
		if err := field(repo, "visibility", &visibility); err != nil {
			return err
		}
		for i, ref := range refs {
			alias := fmt.Sprintf("p%d", i)
			if missing[repo+"/"+alias] {
				a.Missing = append(a.Missing, ref)
				continue
			}
			var n *detailsNode
			if err := field(repo, alias, &n); err != nil {
				return err
			}
			switch {
			case n == nil:
				return fmt.Errorf("GitHub's answer has nothing about %s", ref)
			case n.Typename == "Issue":
				a.Issues[ref] = n.URL
			default:
				pr, err := n.details(name)
				if err != nil {
					return err
				}
				pr.Public = visibility == "PUBLIC" // and not PRIVATE or INTERNAL
				a.PRs[ref] = pr
			}
		}
	}
	return nil
}

func (n *detailsNode) details(repo string) (PRDetails, error) {
	slug, err := parseSlug(repo)
	if err != nil {
		return PRDetails{}, err
	}
	state, ok := states[n.State]
	if !ok {
		return PRDetails{}, fmt.Errorf("GitHub's answer has an unknown state %q for PR #%d", n.State, n.Number)
	}
	return PRDetails{
		PRRef: PRRef{slug, n.Number}, URL: n.URL, Title: n.Title, Description: n.Body,
		Author: n.Author.name(), Own: n.ViewerDidAuthor, State: state, Draft: n.IsDraft, Fork: n.IsCrossRepository,
		Head: n.HeadRefOID, Branch: n.HeadRefName, Base: n.BaseRefName, Requested: n.requested(),
	}, nil
}

// parseSlug reads a nameWithOwner.
func parseSlug(name string) (Slug, error) {
	owner, repo, ok := strings.Cut(name, "/")
	if !ok {
		return Slug{}, fmt.Errorf("GitHub's answer names a repo %q", name)
	}
	return Slug{Owner: owner, Name: repo}, nil
}
