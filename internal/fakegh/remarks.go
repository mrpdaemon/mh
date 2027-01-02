package fakegh

import (
	"fmt"
	"slices"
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
// and threads stay as they are. Submit adds a review with texts and threads.
func (h *Hub) AddReview(number int, author, verdict string, comments int) (url string) {
	h.tb.Helper()
	return h.addReview(number, Review{Author: author, State: verdict, Comments: comments}).URL
}

// Inline is a comment that starts a thread.
type Inline struct {
	Place
	Body string
}

// Submit is AddReview with a text, and with a new thread for each inline comment. It returns
// the review and the threads' IDs.
func (h *Hub) Submit(number int, author, verdict, body string, inline ...Inline) (review Review, threads []string) {
	h.tb.Helper()
	review = h.addReview(number, Review{Author: author, State: verdict, Body: body, Comments: len(inline)})
	h.update(func(s *state) {
		pr := h.find(s, number)
		for _, i := range inline {
			s.Remarks++
			t := Thread{ID: fmt.Sprintf("PRRT_%d", s.Remarks), Place: i.Place, Comments: []Comment{s.inThread(pr, review, i.Body)}}
			pr.Threads = append(pr.Threads, t)
			threads = append(threads, t.ID)
		}
	})
	return review, threads
}

// AddReply adds a reply in a review thread and returns its URL. GitHub has it as a review
// of its own, with one comment. Reply adds one with a text to a thread from Submit.
func (h *Hub) AddReply(number int, author string) (url string) {
	h.tb.Helper()
	return h.AddReview(number, author, "COMMENTED", 1)
}

// Reply is AddReply for the thread with an ID from Submit.
func (h *Hub) Reply(number int, thread, author, body string) (reply Comment) {
	h.tb.Helper()
	review := h.addReview(number, Review{Author: author, State: "COMMENTED", Comments: 1})
	h.update(func(s *state) { reply = s.inThread(h.find(s, number), review, body) })
	h.EditThread(number, thread, func(t *Thread) { t.Comments = append(t.Comments, reply) })
	return reply
}

// EditThread changes a thread, such as to a resolved or an outdated one. A push changes none.
func (h *Hub) EditThread(number int, thread string, change func(*Thread)) {
	h.tb.Helper()
	h.Edit(number, func(pr *PR) {
		for i := range pr.Threads {
			if pr.Threads[i].ID == thread {
				change(&pr.Threads[i])
				return
			}
		}
		h.tb.Fatalf("fakegh: PR #%d has no thread %s", number, thread)
	})
}

// AddComment adds a comment on a PR itself and returns its URL.
func (h *Hub) AddComment(number int, author string) (url string) {
	h.tb.Helper()
	return h.Comment(number, author, "").URL
}

// Comment is AddComment with a text.
func (h *Hub) Comment(number int, author, body string) (c Comment) {
	h.tb.Helper()
	h.update(func(s *state) {
		pr := h.find(s, number)
		c = Comment{Author: author, Body: body, At: pr.nextRemark()}
		c.ID, c.URL = s.identify(pr, "IC_", "issuecomment-")
		pr.Comments = append(pr.Comments, c)
	})
	return c
}

// RequestReview requests reviews of a PR from logins. An empty one stands for a team that
// the user can't see. A request ends when its reviewer submits a review.
func (h *Hub) RequestReview(number int, reviewers ...string) {
	h.tb.Helper()
	h.Edit(number, func(pr *PR) {
		for _, r := range reviewers {
			if r != "" && r == pr.Author {
				h.tb.Fatalf("fakegh: GitHub requests no review from %s, the author of PR #%d", r, number)
			}
		}
		pr.Requested = append(pr.Requested, reviewers...)
	})
}

func (h *Hub) addReview(number int, r Review) Review {
	h.tb.Helper()
	h.oneOf(r.State, "COMMENTED", "APPROVED", "CHANGES_REQUESTED", "PENDING")
	h.update(func(s *state) {
		pr := h.find(s, number)
		r.ID, r.URL = s.identify(pr, "PRR_", "pullrequestreview-")
		r.Commit, r.At = pr.Head, pr.nextRemark()
		pr.Reviews = append(pr.Reviews, r)
		if r.State != "PENDING" && r.Author != "" {
			pr.Requested = slices.DeleteFunc(pr.Requested, func(reviewer string) bool { return reviewer == r.Author })
		}
	})
	return r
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

// identify returns the ID and the URL of something new on a PR.
func (s *state) identify(pr *PR, id, url string) (string, string) {
	s.Remarks++
	return fmt.Sprintf("%s%d", id, s.Remarks), fmt.Sprintf("%s#%s%d", pr.url(), url, s.Remarks)
}

// inThread is the comment in a thread that belongs to a review.
func (s *state) inThread(pr *PR, r Review, body string) Comment {
	c := Comment{Author: r.Author, Body: body, At: r.At, Commit: r.Commit, Review: r.ID}
	c.ID, c.URL = s.identify(pr, "PRRC_", "discussion_r")
	return c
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
