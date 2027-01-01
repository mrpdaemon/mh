package github

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestThreads(t *testing.T) {
	hub, origin, clone := fixture(t)
	first := testutil.Commit(t, clone, "f.txt", "1\n", "First")
	hub.Push(clone, "b")
	n := hub.Open(origin, "b", "main")
	ref := PRRef{app, n}
	if d, err := Threads(t.Context(), Run, ref); err != nil || !reflect.DeepEqual(d, Discussion{[]Thread{}, []Comment{}, []Review{}}) {
		t.Errorf("nothing written: %+v, %v", d, err)
	}

	me := fakegh.DefaultLogin
	review, threads := hub.Submit(n, me, "COMMENTED", "[marker]\n\nTwo things.",
		fakegh.Inline{Place: fakegh.Place{Path: "f.txt", Line: 7}, Body: "One line"},
		fakegh.Inline{Place: fakegh.Place{Path: "file.txt", Line: 5, StartLine: 3, Old: true}, Body: "A range"})
	second := testutil.Commit(t, clone, "f.txt", "2\n", "Second")
	hub.Push(clone, "b")
	reply := hub.Reply(n, threads[0], "octocat", "Done")
	hub.EditThread(n, threads[0], func(t *fakegh.Thread) { t.Resolved = true })
	hub.EditThread(n, threads[1], func(t *fakegh.Thread) { t.Outdated = true })
	comment := hub.Comment(n, "", "From nobody")
	hub.Submit(n, me, "PENDING", "A draft", fakegh.Inline{Place: fakegh.Place{Path: "f.txt", Line: 1}, Body: "Of a draft"})
	hub.Submit(n, "hubot", "PENDING", "Another's", fakegh.Inline{Place: fakegh.Place{Path: "f.txt", Line: 1}, Body: "Of another's"})
	approval, _ := hub.Submit(n, "hubot", "APPROVED", "")

	d, err := Threads(t.Context(), Run, ref)
	if err != nil {
		t.Fatal(err)
	}
	pr := fmt.Sprintf("https://github.com/acme/app/pull/%d#", n)
	in := func(c fakegh.Comment, own bool) ThreadComment {
		return ThreadComment{Comment: Comment{ID: c.ID, URL: c.URL, Author: c.Author, Own: own, Body: c.Body, At: c.At}, Commit: c.Commit, ReviewID: c.Review}
	}
	var stored []fakegh.Thread
	var replied fakegh.Review
	hub.Edit(n, func(pr *fakegh.PR) { stored, replied = pr.Threads, pr.Reviews[1] })
	want := Discussion{
		Threads: []Thread{
			{ID: threads[0], Path: "f.txt", Line: 7, OriginalLine: 7, Side: "right", Resolved: true,
				Comments: []ThreadComment{in(stored[0].Comments[0], true), in(reply, false)}},
			{ID: threads[1], Path: "file.txt", OriginalLine: 5, OriginalStartLine: 3, Side: "left", StartSide: "left", Outdated: true,
				Comments: []ThreadComment{in(stored[1].Comments[0], true)}},
		},
		Comments: []Comment{{ID: comment.ID, URL: comment.URL, Author: "ghost", Body: "From nobody", At: comment.At}},
		Reviews: []Review{
			{Comment{ID: review.ID, URL: review.URL, Author: me, Own: true, Body: "[marker]\n\nTwo things.", At: review.At}, Commented, first},
			{Comment{ID: reply.Review, URL: replied.URL, Author: "octocat", At: reply.At}, Commented, second},
			{Comment{ID: approval.ID, URL: approval.URL, Author: "hubot", At: approval.At}, Approved, second},
		},
	}
	if !reflect.DeepEqual(d, want) {
		t.Errorf(" got %+v\nwant %+v", d, want)
	}
	if c := d.Threads[0].Comments[0]; c.Commit != first || c.ReviewID != review.ID || !strings.HasPrefix(c.URL, pr+"discussion_r") || c.Body != "One line" {
		t.Errorf("the first comment: %+v", c)
	}

	if _, err := Threads(t.Context(), Run, PRRef{app, 99}); err == nil || err.Error() != "GitHub has no pull request acme/app#99" {
		t.Errorf("no such PR: %v", err)
	}
	hub.Hide(origin)
	if _, err := Threads(t.Context(), Run, ref); err == nil || err.Error() != "gh can't see acme/app" {
		t.Errorf("a hidden repo: %v", err)
	}
}

// Each list ends on another page, so that one is asked for after another is done.
func TestThreadsPages(t *testing.T) {
	hub, origin, _ := fixture(t)
	n := hub.Open(origin, "main", "main")
	var inline []fakegh.Inline
	for i := range 230 {
		inline = append(inline, fakegh.Inline{Place: fakegh.Place{Path: "file.txt", Line: i + 1}, Body: fmt.Sprintf("thread %d", i)})
	}
	_, threads := hub.Submit(n, "octocat", "COMMENTED", "Many", inline...)
	hub.Edit(n, func(pr *fakegh.PR) {
		start := pr.Reviews[0].At
		for i := range 130 {
			pr.Reviews = append(pr.Reviews, fakegh.Review{ID: fmt.Sprintf("r%d", i), State: "COMMENTED", At: start})
		}
		pr.Comments = append(pr.Comments, fakegh.Comment{ID: "c", At: start})
		long := &pr.Threads[150]
		for i := range 220 {
			long.Comments = append(long.Comments, fakegh.Comment{ID: fmt.Sprintf("tc%d", i), At: start})
		}
	})

	d, err := Threads(t.Context(), Run, PRRef{app, n})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Threads) != 230 || len(d.Comments) != 1 || len(d.Reviews) != 131 {
		t.Fatalf("%d threads, %d comments, %d reviews; want 230, 1 and 131", len(d.Threads), len(d.Comments), len(d.Reviews))
	}
	for i, thread := range d.Threads {
		comments := 1
		if i == 150 {
			comments = 221
		}
		if thread.ID != threads[i] || thread.Line != i+1 || len(thread.Comments) != comments || thread.Comments[0].Body != fmt.Sprintf("thread %d", i) {
			t.Fatalf("thread %d: %s on line %d with %d comments", i, thread.ID, thread.Line, len(thread.Comments))
		}
	}
	for i, c := range d.Threads[150].Comments[1:] {
		if c.ID != fmt.Sprintf("tc%d", i) {
			t.Fatalf("comment %d of the long thread: %s", i+1, c.ID)
		}
	}
	if d.Reviews[130].ID != "r129" {
		t.Errorf("the last review: %+v", d.Reviews[130])
	}
	if got := len(hub.Requests()); got != 5 { // three pages of threads, and two more of the long one
		t.Errorf("%d requests, want 5", got)
	}
}

func TestThreadsErrors(t *testing.T) {
	const none = `{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}`
	answer := func(threads, reviews string) string {
		return `{"data":{"r0":{"p0":{"reviewThreads":` + threads + `,"comments":` + none + `,"reviews":` + reviews + `}}}}`
	}
	nodes := func(node string) string { return strings.Replace(none, "[]", "["+node+"]", 1) }
	more := strings.Replace(none, `false,"endCursor":null`, `true,"endCursor":"c"`, 1)
	for _, tc := range []struct {
		name string
		out  []string
		want string
	}{
		{"no list", []string{answer("null", none)}, "lacks a list"},
		{"a page without a cursor", []string{answer(strings.Replace(more, `"c"`, "null", 1), none)}, "doesn't say where the next one starts"},
		{"the same page again", []string{answer(more, none), answer(more, none)}, "doesn't say where the next one starts"},
		{"an unknown state", []string{answer(none, nodes(`{"state":"PONDERED"}`))}, `unknown state "PONDERED" of a review for acme/app#1`},
		{"a thread that's gone", []string{answer(nodes(`{"id":"t","comments":`+more+`}`), none), `{"data":{"node":null},"errors":[{"type":"NOT_FOUND","path":["node"],"message":"Could not resolve"}]}`}, "GitHub has no thread t any more"},
	} {
		if _, err := Threads(t.Context(), (&answers{t: t, out: tc.out}).run, PRRef{app, 1}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}

	// A comment counts from when its review was submitted. Without its range, startLine is the line.
	const thread = `{"id":"t","path":"f","line":4,"startLine":4,"originalLine":3,"originalStartLine":null,"diffSide":"RIGHT","startDiffSide":null,
		"comments":{"pageInfo":{"hasNextPage":false},"nodes":[null,{"id":"c","createdAt":"2026-01-02T03:00:00Z","publishedAt":"2026-01-02T04:00:00Z","originalCommit":null}]}}`
	d, err := Threads(t.Context(), (&answers{t: t, out: []string{answer(nodes(thread), none)}}).run, PRRef{app, 1})
	want := []Thread{{ID: "t", Path: "f", Line: 4, OriginalLine: 3, Side: "right", Comments: []ThreadComment{
		{Comment: Comment{ID: "c", Author: "ghost", At: time.Date(2026, 1, 2, 4, 0, 0, 0, time.UTC)}},
	}}}
	if err != nil || !reflect.DeepEqual(d.Threads, want) {
		t.Errorf(" got %+v, %v\nwant %+v", d.Threads, err, want)
	}
}
