package task

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
)

func TestWindDown(t *testing.T) {
	f := newFixture(t, "")
	dir := f.new(NewOptions{Name: "t1"}).Dir
	if w, err := ReadWindDown(dir); w != nil || err != nil {
		t.Errorf("without a mark: %+v, %v", w, err)
	}
	if lifted, err := LiftWindDown(dir, "t1", events.LiftedByUp); lifted || err != nil {
		t.Errorf("lifting no mark: %v, %v", lifted, err)
	}

	since := time.Date(2026, 12, 20, 18, 2, 3, 123456789, time.FixedZone("", 3600))
	want := since.Truncate(time.Millisecond)
	for _, now := range []time.Time{since, since.Add(time.Hour)} { // the second one keeps the mark
		if w, err := SetWindDown(dir, "t1", now); err != nil || !w.Since.Equal(want) {
			t.Errorf("set: %+v, %v", w, err)
		}
		if w, err := ReadWindDown(dir); err != nil || !w.Since.Equal(want) {
			t.Errorf("read: %+v, %v", w, err)
		}
	}
	for _, want := range []bool{true, false} {
		if lifted, err := LiftWindDown(dir, "t1", events.LiftedByRun); lifted != want || err != nil {
			t.Errorf("lift: %v, %v; want %v", lifted, err, want)
		}
	}
	if err := CheckWindDown(dir, "t1"); err != nil {
		t.Errorf("after the lift: %v", err)
	}
	evs := logged(t, dir)
	if got := typesOf(evs); !slices.Equal(got, []string{events.TaskCreated, events.WindDownStarted, events.WindDownLifted}) {
		t.Fatalf("types %v", got)
	}
	if got := string(evs[1].Data) + string(evs[2].Data); got != `{"since":"2026-12-20T17:02:03.123Z"}{"by":"run"}` {
		t.Errorf("data %s", got)
	}
}

func TestWindDownUnreadable(t *testing.T) {
	f := newFixture(t, "")
	dir := f.new(NewOptions{Name: "t1"}).Dir
	for _, content := range []string{"", "since = ["} {
		writeFile(t, windDownPath(dir), content)
		if err := CheckWindDown(dir, "t1"); err == nil || !strings.Contains(err.Error(), "mh can't tell whether t1 is winding down") {
			t.Errorf("%q: %v", content, err)
		}
		if err := CheckWindDownForReviewer(dir, "t1"); err == nil || !strings.HasSuffix(err.Error(), ". "+reviewerAdvice) || strings.Contains(err.Error(), "mh task run") {
			t.Errorf("%q: for a reviewer: %v", content, err)
		}
		if lifted, err := LiftWindDown(dir, "t1", events.LiftedByUp); !lifted || err != nil {
			t.Errorf("%q: lift: %v, %v", content, lifted, err)
		}
	}
	writeFile(t, windDownPath(dir), "")
	now := time.Now()
	if w, err := SetWindDown(dir, "t1", now); err != nil || !w.Since.Equal(now.Truncate(time.Millisecond)) {
		t.Errorf("set: %+v, %v", w, err)
	}
}

// Marking never makes a folder count as managed.
func TestWindDownUnmanaged(t *testing.T) {
	dir := t.TempDir()
	if w, err := SetWindDown(dir, "t1", time.Now()); err == nil || !w.Since.IsZero() {
		t.Errorf("set: %+v, %v", w, err)
	}
	if exists(filepath.Join(dir, MetaDir)) {
		t.Errorf("the folder got a %s", MetaDir)
	}
}

func TestWindDownRefusal(t *testing.T) {
	f := newFixture(t, "")
	now := time.Now()
	const rest = " (mh down), so mh starts nothing in it. Update progress.md and end your turn. Only the user lifts this, with `mh task run t1` or `mh up` in another terminal"
	for _, tc := range []struct {
		name   string
		since  time.Time
		layout string
	}{{"today", now, "15:04"}, {"yesterday", now.AddDate(0, 0, -1).UTC(), "2006-01-02 15:04"}} {
		dir := f.new(NewOptions{Name: tc.name}).Dir
		if _, err := SetWindDown(dir, "t1", tc.since); err != nil {
			t.Fatal(err)
		}
		if err := CheckWindDown(dir, "t1"); err == nil || err.Error() != "t1 is winding down since "+tc.since.Local().Format(tc.layout)+rest {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

func TestWindDownRefusesWorktrees(t *testing.T) {
	f := newFixture(t, "")
	ctx := context.Background()
	dir := f.new(NewOptions{Name: "t1", Repos: []string{"app"}}).Dir
	if _, err := SetWindDown(dir, "t1", time.Now()); err != nil {
		t.Fatal(err)
	}
	e := f.entry("t1")
	calls := map[string]func() error{
		"add-repo": func() error { _, err := AddRepo(ctx, f.c, e, "lib", Stdio{}); return err },
		"add-worktree": func() error {
			_, err := AddWorktree(ctx, f.c, e, WorktreeOptions{Repo: "app", Name: "s2"}, Stdio{})
			return err
		},
		"add-branch": func() error {
			_, err := AddBranch(ctx, f.c, e, BranchOptions{Repo: "app", Name: "x"})
			return err
		},
		"new": func() error {
			_, err := New(ctx, f.l, NewOptions{Name: "t1", Repos: []string{"lib"}, Issues: []string{"ABC-1"}})
			return err
		},
	}
	before, err := os.ReadFile(FilePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	for name, call := range calls {
		if err := call(); err == nil || !strings.Contains(err.Error(), "t1 is winding down since ") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if after, _ := os.ReadFile(FilePath(dir)); string(after) != string(before) || exists(filepath.Join(dir, "lib")) || exists(filepath.Join(dir, "app-s2")) {
		t.Errorf("a refused command changed the task:\n%s", after)
	}
	if _, _, err := AddIssues(e, []string{"ABC-1"}); err != nil {
		t.Errorf("add-issue: %v", err)
	}
	if _, err := LiftWindDown(dir, "t1", events.LiftedByRun); err != nil {
		t.Fatal(err)
	}
	for name, call := range calls {
		if name == "new" {
			continue // lib is there already
		}
		if err := call(); err != nil {
			t.Errorf("%s after the lift: %v", name, err)
		}
	}
}
