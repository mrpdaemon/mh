package github

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Discussion is everything that was written on a PR, each list in GitHub's order, which has
// the oldest first. The user's draft of a review isn't in it.
type Discussion struct {
	Threads  []Thread  `json:"threads"`
	Comments []Comment `json:"comments"` // on the PR itself
	Reviews  []Review  `json:"reviews"`
}

// Thread is a review thread. Its lines are those of the PR's head, and 0 if GitHub has none,
// as for an outdated thread. The original ones are those of the commit of its first comment.
// Only a thread on several lines has a start line.
type Thread struct {
	ID                string          `json:"id"`
	Path              string          `json:"path"`
	Line              int             `json:"line,omitempty"`
	StartLine         int             `json:"start_line,omitempty"`
	OriginalLine      int             `json:"original_line,omitempty"`
	OriginalStartLine int             `json:"original_start_line,omitempty"`
	Side              string          `json:"side"` // "right", or "left" for lines of the file before the change
	StartSide         string          `json:"start_side,omitempty"`
	Resolved          bool            `json:"resolved"`
	Outdated          bool            `json:"outdated"`
	Comments          []ThreadComment `json:"comments"`
}

// Comment is a comment on a PR itself, or the part of a ThreadComment that's the same.
type Comment struct {
	ID     string    `json:"id"`
	URL    string    `json:"url"`
	Author string    `json:"author"` // a login; "ghost" for a deleted account
	Own    bool      `json:"own"`    // written by the account that gh is logged in to
	Body   string    `json:"body"`
	At     time.Time `json:"at"` // when others could first see it
}

// ThreadComment is a comment in a thread.
type ThreadComment struct {
	Comment
	Commit   string `json:"commit"`    // the one that it was written on
	ReviewID string `json:"review_id"` // of the review that it's part of; a reply has one of its own
}

// Review is a submitted review of a PR. That of a reply in a thread has no text.
type Review struct {
	Comment
	State  string `json:"state"`  // Commented, Approved, ChangesRequested or Dismissed
	Commit string `json:"commit"` // the one that was reviewed, also after a force-push
}

const threadCommentFields = `on PullRequestReviewComment {
  id url author { login } viewerDidAuthor state body createdAt publishedAt
  originalCommit { oid } pullRequestReview { id }
}`

type commentNode struct {
	ID              string
	URL             string
	Author          *author
	ViewerDidAuthor bool
	Body            string
	CreatedAt       time.Time
}

func (n *commentNode) comment(at time.Time) Comment {
	return Comment{ID: n.ID, URL: n.URL, Author: n.Author.name(), Own: n.ViewerDidAuthor, Body: n.Body, At: at}
}

type threadCommentNode struct {
	commentNode
	State             string
	PublishedAt       *time.Time // later than CreatedAt if it was part of a draft
	OriginalCommit    *commit
	PullRequestReview *struct{ ID string }
}

type reviewNode struct {
	commentNode
	State       string
	SubmittedAt time.Time
	Commit      *commit
}

type threadNode struct {
	ID                string
	Path              string
	Line              int // 0 for null, as are the other lines
	StartLine         int
	OriginalLine      int
	OriginalStartLine int
	DiffSide          string
	StartDiffSide     string // "" for null, which says that the thread is on one line
	IsResolved        bool
	IsOutdated        bool
	Comments          *connection[threadCommentNode]
}

// Threads asks GitHub for what was written on a PR, all of it, in as many requests as that
// takes.
func Threads(ctx context.Context, run Runner, ref PRRef) (Discussion, error) {
	var (
		threads  pages[threadNode]
		comments pages[commentNode]
		reviews  pages[reviewNode]
	)
	for !threads.done || !comments.done || !reviews.done {
		q := newQuery()
		q.repo(ref.Slug)
		fmt.Fprintf(&q.body, "    p0: pullRequest(number: %s) {\n", q.variable("Int!", ref.Number))
		if !threads.done {
			fmt.Fprintf(&q.body, "      reviewThreads(%s) { %s nodes {\n"+
				"        id path line startLine originalLine originalStartLine diffSide startDiffSide isResolved isOutdated\n"+
				"        comments(first: %d) { %s nodes { ...threadComment } }\n      } }\n", threads.args(q), pageFields, perPage, pageFields)
		}
		if !comments.done {
			fmt.Fprintf(&q.body, "      comments(%s) { %s nodes { id url author { login } viewerDidAuthor body createdAt } }\n", comments.args(q), pageFields)
		}
		if !reviews.done {
			fmt.Fprintf(&q.body, "      reviews(%s) { %s nodes { id url author { login } viewerDidAuthor state body submittedAt commit { oid } } }\n", reviews.args(q), pageFields)
		}
		q.body.WriteString("    }\n  }\n")
		var data map[string]map[string]*struct {
			ReviewThreads *connection[threadNode]
			Comments      *connection[commentNode]
			Reviews       *connection[reviewNode]
		}
		missing, err := q.ask(ctx, run, &data)
		if err != nil {
			return Discussion{}, err
		}
		page := data["r0"]["p0"]
		switch {
		case missing["r0"]:
			return Discussion{}, fmt.Errorf("gh can't see %s", ref.Slug)
		case page == nil:
			return Discussion{}, fmt.Errorf("GitHub has no pull request %s", ref)
		}
		if !threads.done {
			err = threads.add(page.ReviewThreads)
		}
		if err == nil && !comments.done {
			err = comments.add(page.Comments)
		}
		if err == nil && !reviews.done {
			err = reviews.add(page.Reviews)
		}
		if err != nil {
			return Discussion{}, err
		}
	}

	d := Discussion{Threads: []Thread{}, Comments: []Comment{}, Reviews: []Review{}}
	for _, n := range threads.nodes {
		t, err := n.thread(ctx, run)
		if err != nil {
			return Discussion{}, err
		}
		if len(t.Comments) > 0 {
			d.Threads = append(d.Threads, t)
		}
	}
	for _, n := range comments.nodes {
		d.Comments = append(d.Comments, n.comment(n.CreatedAt))
	}
	for _, n := range reviews.nodes {
		if n.State == pending {
			continue
		}
		state, ok := reviewStates[n.State]
		if !ok {
			return Discussion{}, fmt.Errorf("GitHub's answer has an unknown state %q of a review for %s", n.State, ref)
		}
		r := Review{Comment: n.comment(n.SubmittedAt), State: state}
		if n.Commit != nil {
			r.Commit = n.Commit.OID
		}
		d.Reviews = append(d.Reviews, r)
	}
	return d, nil
}

// thread asks for the rest of the comments if the thread has more than a page of them.
func (n *threadNode) thread(ctx context.Context, run Runner) (Thread, error) {
	t := Thread{
		ID: n.ID, Path: n.Path, Line: n.Line, OriginalLine: n.OriginalLine,
		Side: strings.ToLower(n.DiffSide), Resolved: n.IsResolved, Outdated: n.IsOutdated, Comments: []ThreadComment{},
	}
	if n.StartDiffSide != "" {
		t.StartLine, t.OriginalStartLine, t.StartSide = n.StartLine, n.OriginalStartLine, strings.ToLower(n.StartDiffSide)
	}
	var comments pages[threadCommentNode]
	if err := comments.add(n.Comments); err != nil {
		return Thread{}, err
	}
	for !comments.done {
		q := newQuery()
		fmt.Fprintf(&q.body, "  node(id: %s) { ... on PullRequestReviewThread {\n    comments(%s) { %s nodes { ...threadComment } }\n  } }\n",
			q.variable("ID!", n.ID), comments.args(q), pageFields)
		var data struct {
			Node *struct {
				Comments *connection[threadCommentNode]
			}
		}
		if _, err := q.ask(ctx, run, &data); err != nil {
			return Thread{}, err
		}
		if data.Node == nil {
			return Thread{}, fmt.Errorf("GitHub has no thread %s any more", n.ID)
		}
		if err := comments.add(data.Node.Comments); err != nil {
			return Thread{}, err
		}
	}
	for _, c := range comments.nodes {
		if c.State == pending {
			continue
		}
		at := c.CreatedAt
		if c.PublishedAt != nil {
			at = *c.PublishedAt
		}
		tc := ThreadComment{Comment: c.comment(at)}
		if c.OriginalCommit != nil {
			tc.Commit = c.OriginalCommit.OID
		}
		if c.PullRequestReview != nil {
			tc.ReviewID = c.PullRequestReview.ID
		}
		t.Comments = append(t.Comments, tc)
	}
	return t, nil
}
