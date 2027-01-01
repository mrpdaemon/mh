package github

import (
	"fmt"
	"slices"
	"time"
)

// Values of Remark.Kind, and those of Remark.State that PR.Review doesn't have.
const (
	KindReview  = "review"
	KindComment = "comment"

	Commented = "commented"
	Dismissed = "dismissed"
)

// Remark is a review of a PR, or a comment on the PR itself. A reply in a review thread
// is a review with one comment.
type Remark struct {
	Kind     string    `json:"kind"`
	URL      string    `json:"url"`      // tells one remark from another
	Author   string    `json:"author"`   // a login; "ghost" for a deleted account
	Own      bool      `json:"own"`      // written by the account that gh is logged in to
	State    string    `json:"state"`    // of a review: commented, approved, changes-requested or dismissed
	Commit   string    `json:"commit"`   // of a review: as GitHub recorded it, not always the PR's head at that time
	Comments int       `json:"comments"` // of a review: its inline comments
	At       time.Time `json:"at"`
}

type author struct{ Login string }

func (a *author) name() string {
	if a == nil {
		return "ghost"
	}
	return a.Login
}

// remarkNode is a review or a comment in GitHub's answer.
type remarkNode struct {
	URL             string
	Author          *author
	ViewerDidAuthor bool

	// of a review
	State       string
	SubmittedAt time.Time // zero for a pending one
	Commit      *commit
	Comments    struct{ TotalCount int }

	// of a comment
	CreatedAt time.Time
}

const pending = "PENDING"

var reviewStates = map[string]string{"COMMENTED": Commented, "APPROVED": Approved, "CHANGES_REQUESTED": ChangesRequested, "DISMISSED": Dismissed}

func (n *remarkNode) remark(kind string) Remark {
	return Remark{Kind: kind, URL: n.URL, Author: n.Author.name(), Own: n.ViewerDidAuthor}
}

// remarks returns the PR's reviews and comments, oldest first, without the user's draft
// of a review.
func (n *node) remarks() ([]Remark, error) {
	remarks := []Remark{}
	for _, node := range n.Reviews.Nodes {
		if node == nil || node.State == pending {
			continue
		}
		r := node.remark(KindReview)
		state, ok := reviewStates[node.State]
		if !ok {
			return nil, fmt.Errorf("GitHub's answer has an unknown state %q of a review for PR #%d", node.State, n.Number)
		}
		r.State, r.At, r.Comments = state, node.SubmittedAt, node.Comments.TotalCount
		if node.Commit != nil {
			r.Commit = node.Commit.OID
		}
		remarks = append(remarks, r)
	}
	for _, node := range n.Comments.Nodes {
		if node == nil {
			continue
		}
		r := node.remark(KindComment)
		r.At = node.CreatedAt
		remarks = append(remarks, r)
	}
	slices.SortStableFunc(remarks, func(a, b Remark) int { return a.At.Compare(b.At) })
	return remarks, nil
}

// waiting returns those of an open PR's remarks that the user hasn't dealt with: others
// wrote them after the user's own last one, and nothing was pushed since. The date of the
// head stands for the push. A review of the head waits whatever its date, but its commit
// alone can't tell: GitHub often records an older one for a reply, and can move an
// approval's to a rebased head.
func waiting(pr PR) []Remark {
	wait := []Remark{}
	if pr.State != Open {
		return wait
	}
	var own time.Time
	for _, r := range pr.Remarks {
		if r.Own && r.At.After(own) {
			own = r.At
		}
	}
	for _, r := range pr.Remarks {
		if r.Own || !r.At.After(own) {
			continue
		}
		if r.State == Dismissed || r.State == Approved && r.Comments == 0 {
			continue
		}
		onHead := r.Kind == KindReview && r.State != Approved && r.Commit == pr.Head
		if onHead || pr.HeadAt != nil && r.At.After(*pr.HeadAt) {
			wait = append(wait, r)
		}
	}
	return wait
}
