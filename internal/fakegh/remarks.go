package fakegh

import (
	"fmt"
	"time"
)

// Reviews and comments get a time that's later than the PR's head and than its other
// reviews and comments, so that a test needn't wait between them. Edit can set another one.

// SetLogin sets the account that gh is logged in to. What it wrote is the user's own.
func (h *Hub) SetLogin(login string) {
	h.tb.Helper()
	h.update(func(s *state) { s.Login = login })
}

// AddReview adds a review of a PR's current head, with a number of inline comments, and
// returns its URL. The verdict is COMMENTED, APPROVED, CHANGES_REQUESTED, or PENDING for one
// that isn't submitted yet. An author of "" is a deleted account. The PR's reviewDecision
// and threads stay as they are.
func (h *Hub) AddReview(number int, author, verdict string, comments int) (url string) {
	h.tb.Helper()
	h.oneOf(verdict, "COMMENTED", "APPROVED", "CHANGES_REQUESTED", "PENDING")
	h.update(func(s *state) {
		pr := h.find(s, number)
		url = s.remarkURL(pr, "pullrequestreview-")
		pr.Reviews = append(pr.Reviews, Review{URL: url, Author: author, State: verdict, Commit: pr.Head, Comments: comments, At: pr.nextRemark()})
	})
	return url
}

// AddReply adds a reply in a review thread and returns its URL. GitHub has it as a review
// of its own, with one comment.
func (h *Hub) AddReply(number int, author string) (url string) {
	h.tb.Helper()
	return h.AddReview(number, author, "COMMENTED", 1)
}

// AddComment adds a comment on a PR itself and returns its URL.
func (h *Hub) AddComment(number int, author string) (url string) {
	h.tb.Helper()
	h.update(func(s *state) {
		pr := h.find(s, number)
		url = s.remarkURL(pr, "issuecomment-")
		pr.Comments = append(pr.Comments, Comment{URL: url, Author: author, At: pr.nextRemark()})
	})
	return url
}

// DismissReview dismisses the review with a URL from AddReview. As on GitHub, it has to be
// an approval or a request for changes.
func (h *Hub) DismissReview(number int, url string) {
	h.tb.Helper()
	h.editReview(number, url, func(r *Review) {
		h.oneOf(r.State, "APPROVED", "CHANGES_REQUESTED")
		r.State = "DISMISSED"
	})
}

// SetReviewCommit changes the commit of the review or reply with a URL from AddReview or
// AddReply. GitHub often records an older commit than the head for a reply after a push.
func (h *Hub) SetReviewCommit(number int, url, commit string) {
	h.tb.Helper()
	h.editReview(number, url, func(r *Review) { r.Commit = commit })
}

func (h *Hub) editReview(number int, url string, change func(*Review)) {
	h.tb.Helper()
	h.Edit(number, func(pr *PR) {
		for i := range pr.Reviews {
			if pr.Reviews[i].URL == url {
				change(&pr.Reviews[i])
				return
			}
		}
		h.tb.Fatalf("fakegh: PR #%d has no review %s", number, url)
	})
}

func (s *state) remarkURL(pr *PR, kind string) string {
	s.Remarks++
	return fmt.Sprintf("%s#%s%d", pr.url(), kind, s.Remarks)
}

// nextRemark is the time for a new review or comment.
func (pr *PR) nextRemark() time.Time {
	at := pr.afterRemarks(time.Now().UTC().Truncate(time.Second))
	if pr.HeadAt != nil {
		at = after(at, *pr.HeadAt)
	}
	return at
}

// afterRemarks is at, or a second after the PR's last review or comment if that's later.
func (pr *PR) afterRemarks(at time.Time) time.Time {
	for _, r := range pr.Reviews {
		at = after(at, r.At)
	}
	for _, c := range pr.Comments {
		at = after(at, c.At)
	}
	return at
}

// after is at, or a second after other if at isn't later than that.
func after(at, other time.Time) time.Time {
	if at.After(other) {
		return at
	}
	return other.Add(time.Second)
}
