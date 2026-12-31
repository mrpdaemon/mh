package github

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestRemarksOfAnswer(t *testing.T) {
	head := strings.Repeat("a", 40)
	answer := `{"number":7,"state":"OPEN","headRefOid":"` + head + `","headRef":{"target":{"committedDate":"2026-01-02T03:00:00Z"}},
		"reviews":{"nodes":[
			{"url":"r1","author":{"login":"review-bot"},"viewerDidAuthor":false,"state":"COMMENTED","submittedAt":"2026-01-02T03:01:00Z","commit":{"oid":"` + head + `"},"comments":{"totalCount":3}},
			null,
			{"url":"r2","author":{"login":"dev"},"viewerDidAuthor":true,"state":"PENDING","submittedAt":null,"commit":{"oid":"` + head + `"},"comments":{"totalCount":1}},
			{"url":"r3","author":null,"viewerDidAuthor":false,"state":"CHANGES_REQUESTED","submittedAt":"2026-01-02T03:03:00Z","commit":null,"comments":{"totalCount":0}}]},
		"comments":{"nodes":[
			{"url":"c1","author":{"login":"dev"},"viewerDidAuthor":true,"createdAt":"2026-01-02T03:00:30Z"},
			null,
			{"url":"c2","author":{"login":"octocat"},"viewerDidAuthor":false,"createdAt":"2026-01-02T03:02:00Z"}]}}`
	parse := func(answer string) (PR, error) {
		t.Helper()
		var n node
		if err := json.Unmarshal([]byte(answer), &n); err != nil {
			t.Fatal(err)
		}
		return n.pr(time.Now())
	}
	pr, err := parse(answer)
	if err != nil {
		t.Fatal(err)
	}
	at := func(minute, sec int) time.Time { return time.Date(2026, 1, 2, 3, minute, sec, 0, time.UTC) }
	want := []Remark{
		{Kind: KindComment, URL: "c1", Author: "dev", Own: true, At: at(0, 30)},
		{Kind: KindReview, URL: "r1", Author: "review-bot", State: Commented, Commit: head, Comments: 3, At: at(1, 0)},
		{Kind: KindComment, URL: "c2", Author: "octocat", At: at(2, 0)},
		{Kind: KindReview, URL: "r3", Author: "ghost", State: ChangesRequested, At: at(3, 0)},
	}
	if !reflect.DeepEqual(pr.Remarks, want) {
		t.Errorf(" got %+v\nwant %+v", pr.Remarks, want)
	}
	if !reflect.DeepEqual(pr.NewReviews, want[1:]) {
		t.Errorf("new: %+v", pr.NewReviews)
	}
	if pr.HeadAt == nil || !pr.HeadAt.Equal(at(0, 0)) {
		t.Errorf("head of %v", pr.HeadAt)
	}

	if _, err := parse(strings.Replace(answer, `"COMMENTED"`, `"PONDERED"`, 1)); err == nil || !strings.Contains(err.Error(), `unknown state "PONDERED" of a review for PR #7`) {
		t.Errorf("an unknown state: %v", err)
	}
	pr, err = parse(`{"state":"OPEN","headRef":null}`)
	if err != nil || pr.HeadAt != nil || pr.Remarks == nil || pr.NewReviews == nil || len(pr.Remarks)+len(pr.NewReviews) != 0 {
		t.Errorf("without a branch or remarks: %+v, %v", pr, err)
	}
}

func TestWaiting(t *testing.T) {
	const head, old = "head", "old"
	at := func(minute int) time.Time { return time.Date(2026, 1, 2, 3, minute, 0, 0, time.UTC) }
	review := func(minute int, state, commit string, comments int) Remark {
		return Remark{Kind: KindReview, Author: "octocat", State: state, Commit: commit, Comments: comments, At: at(minute)}
	}
	comment := func(minute int) Remark { return Remark{Kind: KindComment, Author: "octocat", At: at(minute)} }
	own := func(r Remark) Remark { r.Author, r.Own = "dev", true; return r }
	headAt := at(10)
	for _, tc := range []struct {
		name    string
		remarks []Remark
		headAt  *time.Time
		want    []int // indexes of remarks
	}{
		{"none", nil, &headAt, nil},
		{"on the head", []Remark{review(11, Commented, head, 3)}, &headAt, []int{0}},
		{"only a summary", []Remark{review(11, Commented, head, 0)}, &headAt, []int{0}},
		{"on an older commit, after the head", []Remark{review(11, Commented, old, 1)}, &headAt, []int{0}},
		{"on an older commit, before the head", []Remark{review(9, Commented, old, 3)}, &headAt, nil},
		{"on an older commit, at the time of the head", []Remark{review(10, Commented, old, 3)}, &headAt, nil},
		{"on an older commit, before the user's own", []Remark{review(11, Commented, old, 3), own(comment(12))}, &headAt, nil},
		{"on the head, whose commit has a later date", []Remark{review(9, Commented, head, 3)}, &headAt, []int{0}},
		{"changes requested", []Remark{review(11, ChangesRequested, head, 0)}, &headAt, []int{0}},
		{"approved", []Remark{review(11, Approved, head, 0)}, &headAt, nil},
		{"approved with comments", []Remark{review(11, Approved, head, 1)}, &headAt, []int{0}},
		{"approved with comments, on an older commit", []Remark{review(11, Approved, old, 1)}, &headAt, []int{0}},
		{"approved with comments, moved to a later head", []Remark{review(9, Approved, head, 1)}, &headAt, nil},
		{"dismissed", []Remark{review(11, Dismissed, head, 2)}, &headAt, nil},
		{"a comment after the head", []Remark{comment(11)}, &headAt, []int{0}},
		{"a comment before the head", []Remark{comment(9)}, &headAt, nil},
		{"a comment at the time of the head", []Remark{comment(10)}, &headAt, nil},
		{"the head's date isn't known", []Remark{review(11, Commented, head, 0), comment(12), review(13, Commented, old, 1), review(14, Approved, head, 1)}, nil, []int{0}},
		{"the user's own", []Remark{own(review(11, Commented, head, 1)), own(comment(12))}, &headAt, nil},
		{"before the user's reply", []Remark{review(11, Commented, head, 3), comment(12), own(review(13, Commented, head, 1))}, &headAt, nil},
		{"before the user's comment", []Remark{review(11, Commented, head, 3), comment(12), own(comment(13))}, &headAt, nil},
		{"after the user's own", []Remark{review(11, Commented, head, 3), own(comment(12)), review(13, Commented, head, 1), comment(14)}, &headAt, []int{2, 3}},
		{"at the time of the user's own", []Remark{comment(11), own(comment(11))}, &headAt, nil},
		{"several", []Remark{review(11, Commented, head, 3), comment(12), review(13, Approved, head, 0), review(14, ChangesRequested, head, 1)}, &headAt, []int{0, 1, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := []Remark{}
			for _, i := range tc.want {
				want = append(want, tc.remarks[i])
			}
			for state, want := range map[string][]Remark{Open: want, Merged: {}, Closed: {}} {
				if got := waiting(PR{State: state, Head: head, HeadAt: tc.headAt, Remarks: tc.remarks}); !reflect.DeepEqual(got, want) {
					t.Errorf("%s:\n got %+v\nwant %+v", state, got, want)
				}
			}
		})
	}
}

// TestRemarksFromGh writes and answers reviews on the fake GitHub, all within a second or so.
func TestRemarksFromGh(t *testing.T) {
	hub, origin, clone := fixture(t)
	testutil.Git(t, clone, "switch", "--quiet", "-c", "b")
	push := func(content string) string {
		t.Helper()
		commit := testutil.Commit(t, clone, "f.txt", content, "Change f")
		hub.Push(clone, "b")
		return commit
	}
	first := push("1\n")
	n := hub.Open(origin, "b", "main")
	look := func() PR {
		t.Helper()
		a, err := Lookup(t.Context(), Run, refs("b"))
		if err != nil {
			t.Fatal(err)
		}
		pr, ok := a.Shown(Ref{app, "b"})
		if !ok {
			t.Fatal("no PR")
		}
		return pr
	}
	// want checks the URLs of what waits, and returns the PR.
	want := func(when string, urls ...string) PR {
		t.Helper()
		pr := look()
		var got []string
		for _, r := range pr.NewReviews {
			got = append(got, r.URL)
		}
		if !slices.Equal(got, urls) {
			t.Errorf("%s: %q wait, want %q", when, got, urls)
		}
		return pr
	}
	want("nothing written")

	bot := hub.AddReview(n, "review-bot", "COMMENTED", 3)
	pr := want("a review", bot)
	if r := pr.NewReviews[0]; r.Kind != KindReview || r.Author != "review-bot" || r.Own || r.State != Commented || r.Commit != first || r.Comments != 3 || !r.At.After(*pr.HeadAt) {
		t.Errorf("review %+v, head of %v", r, pr.HeadAt)
	}
	comment := hub.AddComment(n, "octocat")
	want("and a comment", bot, comment)
	hub.AddReview(n, fakegh.DefaultLogin, "PENDING", 1)
	hub.AddReview(n, "octocat", "PENDING", 1)
	want("and drafts", bot, comment)
	hub.AddReply(n, fakegh.DefaultLogin)
	want("after the user's reply")
	reply := hub.AddReply(n, "octocat")
	want("after a reply to that", reply)
	comment = hub.AddComment(n, "")
	want("after a comment by a deleted account", reply, comment)
	second := push("2\n")
	if pr := want("after a push"); pr.Head != second || len(pr.Remarks) != 5 {
		t.Errorf("head %s, remarks %+v", pr.Head, pr.Remarks)
	}
	reply = hub.AddReply(n, "octocat")
	hub.SetReviewCommit(n, reply, first)
	if pr := want("after a reply on the older commit", reply); pr.NewReviews[0].Commit != first {
		t.Errorf("a reply on %s: %+v", first, pr.NewReviews)
	}
	hub.AddReply(n, fakegh.DefaultLogin)
	want("after the user's answer to it")

	changes := hub.AddReview(n, "octocat", "CHANGES_REQUESTED", 0)
	hub.AddReview(n, "hubot", "APPROVED", 0)
	want("changes requested", changes)
	hub.DismissReview(n, changes)
	want("dismissed")
	comment = hub.AddComment(n, "dev-bot")
	want("another account's comment", comment)
	hub.SetLogin("dev-bot")
	want("with that account's login")
	hub.SetLogin(fakegh.DefaultLogin)
	want("with the first login", comment)
	hub.Edit(n, func(pr *fakegh.PR) { pr.Comments[len(pr.Comments)-1].At = pr.HeadAt.Add(-time.Minute) })
	want("a comment from before the head")

	for range 25 {
		hub.AddReply(n, "octocat")
		hub.AddComment(n, "octocat")
	}
	if pr := look(); len(pr.Remarks) != 40 || len(pr.NewReviews) != 40 {
		t.Errorf("%d remarks and %d new ones, want 40", len(pr.Remarks), len(pr.NewReviews))
	}

	hub.DeleteBranches()
	hub.SquashMerge(n)
	if pr := look(); pr.HeadAt != nil || len(pr.Remarks) != 40 || len(pr.NewReviews) != 0 {
		t.Errorf("merged, without its branch: head of %v, %d remarks and %d new ones; want 40 and none", pr.HeadAt, len(pr.Remarks), len(pr.NewReviews))
	}
}

func TestCacheFromBeforeRemarks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prs.json")
	const old = `{"as_of":"2026-01-02T03:04:05Z","asked":[],"prs":[{"repo":"app","number":1,"state":"open","fork":true}],"unseen":null,"failed":null}`
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	c := LoadCache(path)
	if want := []PR{{Repo: "app", Number: 1, State: Open, Fork: true, NewReviews: []Remark{}}}; !reflect.DeepEqual(c.PRs, want) {
		t.Errorf(" got %+v\nwant %+v", c.PRs, want)
	}
}
