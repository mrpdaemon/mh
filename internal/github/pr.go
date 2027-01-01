package github

import (
	"fmt"
	"time"
)

// Values of PR.State, PR.Review and PR.Checks.
const (
	Open   = "open"
	Merged = "merged"
	Closed = "closed"

	ReviewNone       = "none"
	ReviewRequired   = "required"
	Approved         = "approved"
	ChangesRequested = "changes-requested"

	ChecksNone    = "none"
	ChecksPending = "pending"
	ChecksPassing = "passing"
	ChecksFailing = "failing"
)

// PR is what GitHub said about a pull request, as `mh task status --json` prints it.
type PR struct {
	Repo        string     `json:"repo"` // mh's name for the repo; a lookup leaves it to the caller
	Branch      string     `json:"branch"`
	Number      int        `json:"number"`
	URL         string     `json:"url"`
	Title       string     `json:"title"`
	State       string     `json:"state"`
	Draft       bool       `json:"draft"`
	Conflicts   bool       `json:"conflicts"`
	Base        string     `json:"base"`
	Head        string     `json:"head"` // a commit ID
	Review      string     `json:"review"`
	Checks      string     `json:"checks"`
	OpenThreads int        `json:"open_threads"` // among the first 100
	Stack       *Stack     `json:"stack"`
	MergeCommit string     `json:"merge_commit"` // "" until it's merged
	MergedAt    *time.Time `json:"merged_at"`
	NewReviews  []Remark   `json:"new_reviews"` // those of Remarks that wait for the user, oldest first
	AsOf        time.Time  `json:"as_of"`       // when GitHub was asked

	// The cache keeps these as well.
	Fork    bool       `json:"-"`
	HeadAt  *time.Time `json:"-"` // when the head commit was made; nil once the branch is deleted
	Remarks []Remark   `json:"-"` // oldest first: the newest 20 reviews and the newest 20 comments
}

// Stack is a PR's place in a stack of PRs. The bottom one has position 1.
type Stack struct {
	Number   int `json:"number"`
	Position int `json:"position"`
	Size     int `json:"size"`
}

// Shown returns the one of a branch's PRs that stands for the branch: an open one
// if there is one, else the newest. prs has the newest first.
func Shown(prs []PR) (PR, bool) {
	for _, pr := range prs {
		if pr.State == Open {
			return pr, true
		}
	}
	if len(prs) == 0 {
		return PR{}, false
	}
	return prs[0], true
}

// stackFields is the part of prFields that GitHub may refuse, see noStacks.
const stackFields = `
  stack { number size }
  stackEntry { position }`

// prFields is what a query asks for each PR.
const prFields = `on PullRequest {
  number url title state isDraft mergeable isCrossRepository
  baseRefName headRefName headRefOid
  reviewDecision
  statusCheckRollup { state }
  reviewThreads(first: 100) { nodes { isResolved } }
  headRef { target { ... on Commit { committedDate } } }
  reviews(last: 20) { nodes { url author { login } viewerDidAuthor state submittedAt commit { oid } comments { totalCount } } }
  comments(last: 20) { nodes { url author { login } viewerDidAuthor createdAt } }` + stackFields + `
  mergeCommit { oid }
  mergedAt
}`

type commit struct{ OID string }

// node is a PR in GitHub's answer.
type node struct {
	Number            int
	URL               string
	Title             string
	State             string
	IsDraft           bool
	Mergeable         string
	IsCrossRepository bool
	BaseRefName       string
	HeadRefName       string
	HeadRefOID        string
	ReviewDecision    string // "" for null
	StatusCheckRollup *struct{ State string }
	ReviewThreads     struct{ Nodes []*struct{ IsResolved bool } }
	HeadRef           *struct {
		Target struct{ CommittedDate *time.Time }
	}
	Reviews     struct{ Nodes []*remarkNode }
	Comments    struct{ Nodes []*remarkNode }
	Stack       *struct{ Number, Size int }
	StackEntry  *struct{ Position int }
	MergeCommit *commit
	MergedAt    *time.Time
}

var (
	states  = map[string]string{"OPEN": Open, "MERGED": Merged, "CLOSED": Closed}
	reviews = map[string]string{"": ReviewNone, "REVIEW_REQUIRED": ReviewRequired, "APPROVED": Approved, "CHANGES_REQUESTED": ChangesRequested}
	checks  = map[string]string{"": ChecksNone, "EXPECTED": ChecksPending, "PENDING": ChecksPending, "SUCCESS": ChecksPassing, "ERROR": ChecksFailing, "FAILURE": ChecksFailing}
)

func (n *node) pr(asOf time.Time) (PR, error) {
	pr := PR{
		Branch: n.HeadRefName, Number: n.Number, URL: n.URL, Title: n.Title, Draft: n.IsDraft,
		Conflicts: n.Mergeable == "CONFLICTING", Base: n.BaseRefName, Head: n.HeadRefOID,
		MergedAt: n.MergedAt, AsOf: asOf, Fork: n.IsCrossRepository,
	}
	rollup := ""
	if n.StatusCheckRollup != nil {
		rollup = n.StatusCheckRollup.State
	}
	for _, f := range []struct {
		to     *string
		field  string
		value  string
		values map[string]string
	}{
		{&pr.State, "state", n.State, states},
		{&pr.Review, "reviewDecision", n.ReviewDecision, reviews},
		{&pr.Checks, "statusCheckRollup", rollup, checks},
	} {
		v, ok := f.values[f.value]
		if !ok {
			return PR{}, fmt.Errorf("GitHub's answer has an unknown %s %q for PR #%d", f.field, f.value, n.Number)
		}
		*f.to = v
	}
	for _, t := range n.ReviewThreads.Nodes {
		if t != nil && !t.IsResolved {
			pr.OpenThreads++
		}
	}
	if n.Stack != nil && n.StackEntry != nil {
		pr.Stack = &Stack{Number: n.Stack.Number, Position: n.StackEntry.Position, Size: n.Stack.Size}
	}
	if n.MergeCommit != nil {
		pr.MergeCommit = n.MergeCommit.OID
	}
	if n.HeadRef != nil {
		pr.HeadAt = n.HeadRef.Target.CommittedDate
	}
	var err error
	if pr.Remarks, err = n.remarks(); err != nil {
		return PR{}, err
	}
	pr.NewReviews = waiting(pr)
	return pr, nil
}
