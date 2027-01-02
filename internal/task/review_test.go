package task

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// newReview creates a review task with two pull requests' worktrees, recorded by hand. Only
// the second has a comment.
func newReview(t *testing.T, f *fixture) (dir, head string) {
	t.Helper()
	dir = f.new(NewOptions{Name: "r1", Type: tasktype.Review}).Dir
	head = testutil.Git(t, f.app, "rev-parse", "origin/main")
	at := time.Date(2026, 12, 30, 9, 41, 12, 0, time.UTC)
	for _, w := range []Worktree{
		{Dir: "app-pr-12", Repo: "app", PR: 12, Head: head, Created: at},
		{Dir: "app-pr-13", Repo: "app", PR: 13, Head: head, Created: at, Seen: at, Requested: true},
	} {
		testutil.Git(t, f.app, "worktree", "add", "--quiet", "--detach", filepath.Join(dir, w.Dir), head)
		if err := record(dir, w); err != nil {
			t.Fatal(err)
		}
	}
	return dir, head
}

func TestReviewRecord(t *testing.T) {
	f := newFixture(t, "")
	dir, head := newReview(t, f)
	b, err := os.ReadFile(FilePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	_, got, _ := strings.Cut(string(b), "[[worktrees]]\n")
	want := `dir = "app-pr-12"
repo = "app"
created = 2026-12-30T09:41:12Z
pr = 12
head = "` + head + `"

[[worktrees]]
dir = "app-pr-13"
repo = "app"
created = 2026-12-30T09:41:12Z
pr = 13
head = "` + head + `"
seen = 2026-12-30T09:41:12Z
requested = true
`
	if lines := strings.Split(got, "\n"); strings.Join(trimmed(lines), "\n") != want {
		t.Errorf("recorded\n%s\nwant\n%s", got, want)
	}

	before, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(dir, before); err != nil {
		t.Fatal(err)
	}
	if after, err := Load(dir); err != nil || !reflect.DeepEqual(after, before) {
		t.Errorf("saved and loaded again: %+v, %v\nwant %+v", after, err, before)
	}

	// A branch's worktree has none of the new keys.
	dev := f.new(NewOptions{Name: "d1", Repos: []string{"app"}}).Dir
	if b, err = os.ReadFile(FilePath(dev)); err != nil {
		t.Fatal(err)
	}
	_, got, _ = strings.Cut(string(b), "[[worktrees]]\n")
	var keys []string
	for _, line := range trimmed(strings.Split(got, "\n")) {
		if key, _, ok := strings.Cut(line, " = "); ok {
			keys = append(keys, key)
		}
	}
	if want := []string{"dir", "repo", "branch", "base", "base_sha", "created"}; !slices.Equal(keys, want) {
		t.Errorf("a development task records %q, want %q", keys, want)
	}
}

func trimmed(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, strings.TrimSpace(l))
	}
	return out
}

func TestReviewShown(t *testing.T) {
	f := newFixture(t, twoTrackers) // the repo lib names one
	dir, head := newReview(t, f)
	lib := Worktree{Dir: "lib-pr-3", Repo: "lib", PR: 3, Head: head}
	if err := record(dir, lib); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "app-pr-12", "dirty.txt"), "")

	type worktree struct {
		Dir    string
		Branch *string
		PR     int
		Head   string
	}
	var worktrees []worktree
	none := ""
	for _, n := range []int{12, 13} {
		worktrees = append(worktrees, worktree{map[int]string{12: "app-pr-12", 13: "app-pr-13"}[n], &none, n, head})
	}
	worktrees = append(worktrees, worktree{"lib-pr-3", &none, 3, head})
	ctx := context.Background()
	in := Describe(ctx, f.c, f.entry("r1"))
	res, err := Resolve(ctx, f.c, "r1", "")
	if err != nil {
		t.Fatal(err)
	}
	for what, v := range map[string]any{"status": in, "resolve": res.Matches[0]} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var got struct{ Worktrees []worktree }
		if err := json.Unmarshal(b, &got); err != nil || !reflect.DeepEqual(got.Worktrees, worktrees) {
			t.Errorf("%s: %v\n%s", what, err, b)
		}
	}
	if b, err := json.Marshal(in); err != nil || in.Tracker != nil || !strings.Contains(string(b), `"tracker":null`) {
		t.Errorf("tracker %+v, %v", in.Tracker, err)
	}

	// None of them is a step's worktree, and the command that removes those leaves them alone.
	blockers, err := Unlanded(ctx, in, nil)
	if err != nil || !slices.ContainsFunc(blockers, func(b Blocker) bool { return b.Worktree == "app-pr-12" }) ||
		slices.ContainsFunc(blockers, func(b Blocker) bool { return b.Removable }) {
		t.Errorf("Unlanded = %+v, %v", blockers, err)
	}
	if _, err := RemoveWorktree(ctx, f.c, f.entry("r1"), "app-pr-13", RemoveWorktreeOptions{Force: true}); err == nil || !strings.Contains(err.Error(), nothingChanged) {
		t.Errorf("RemoveWorktree: %v", err)
	}
}

func TestReviewTakesNoRepos(t *testing.T) {
	f := newFixture(t, "")
	const want = "r1 is a review task, which has only worktrees of pull requests, so it takes no repos (nothing was changed)"
	if _, err := New(context.Background(), f.l, NewOptions{Name: "r1", Type: tasktype.Review, Repos: []string{"app"}}); errorText(err) != want {
		t.Errorf("New: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.tasks, "r1")); !os.IsNotExist(err) {
		t.Errorf("the refused task has a folder: %v", err)
	}
	if err := CheckNew(f.c, "r1"); err != nil {
		t.Errorf("a name that's free: %v", err)
	}
	f.new(NewOptions{Name: "r1", Type: tasktype.Review})
	if err := CheckNew(f.c, "r1"); errorText(err) != "mh task new is for development tasks; r1 is a review task" {
		t.Errorf("CheckNew: %v", err)
	}
}
