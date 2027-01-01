package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// reviewSetup makes the review rev of app's pull requests 12 and 13, and returns its folder,
// app's main checkout and the commits, both newer than the default branch.
func reviewSetup(t *testing.T) (dir, app string, heads map[int]string) {
	t.Helper()
	_, tasks := taskSetup(t)
	t.Setenv("MH_SET", "runner.kind=terminal")
	newReview(t, "rev")
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	dir, app, heads = filepath.Join(tasks, "rev"), l.Config.Repos["app"].Path, map[int]string{}
	author := testutil.Clone(t, testutil.Git(t, app, "remote", "get-url", "origin"))
	for _, n := range []int{12, 13} {
		ref := fmt.Sprintf("refs/pull/%d/head", n)
		heads[n] = testutil.Commit(t, author, fmt.Sprintf("%d.txt", n), "x\n", "Change")
		testutil.Git(t, author, "push", "--quiet", "origin", "HEAD:"+ref)
		testutil.Git(t, app, "fetch", "--quiet", "origin", ref)
		err := task.Update(dir, func(f *task.File) error {
			_, err := task.AddPRWorktree(context.Background(), l.Config, dir, f, "app", n, heads[n])
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return dir, app, heads
}

func TestReviewTaskShown(t *testing.T) {
	dir, _, heads := reviewSetup(t)
	first, second := heads[12][:12], heads[13][:12]
	one, two := filepath.Join(dir, "app-pr-12"), filepath.Join(dir, "app-pr-13")
	works := func(want string, args ...string) {
		t.Helper()
		if code, out, errOut := run(t, append([]string{"task"}, args...)...); code != ExitOK || !strings.HasSuffix(out, want) || errOut != "" {
			t.Errorf("%q: exit %d, stderr %q, stdout:\n%s\nwant at the end:\n%s", args, code, errOut, out, want)
		}
	}
	works("worktrees:\n"+
		"  app-pr-12 (repo app)\n    path:   "+one+"\n    pr:     app#12\n    commit: "+first+"\n    state:  clean\n"+
		"  app-pr-13 (repo app)\n    path:   "+two+"\n    pr:     app#13\n    commit: "+second+"\n    state:  clean\n", "status", "rev")

	// A branch that's checked out by hand, and another commit.
	testutil.Git(t, one, "switch", "--quiet", "-c", "fix")
	at := testutil.Commit(t, two, "mine.txt", "mine\n", "Mine")[:12]
	writeTestFile(t, filepath.Join(two, "dirty.txt"), "")
	works("    pr:     app#12\n    commit: "+first+"\n    state:  on branch fix, clean\n"+
		"  app-pr-13 (repo app)\n    path:   "+two+"\n    pr:     app#13\n    commit: "+second+"\n    state:  HEAD at "+at+", uncommitted changes\n", "status", "rev")
	works("TASK  WORKTREE   BRANCH                  STATE\n"+
		"rev   app-pr-12  app#12 at "+first+"  on branch fix, clean\n"+
		"rev   app-pr-13  app#13 at "+second+"  HEAD at "+at+", uncommitted changes\n", "list", "--verbose")

	writeTestFile(t, filepath.Join(dir, "progress.md"), "---\nphase: done\n---\n")
	code, out, _ := run(t, "task", "status", "rev")
	want := "not ready:    app-pr-13: uncommitted changes\n" +
		"              app-pr-13: HEAD is at " + at + ", not at " + second + ", the commit of pull request #13\nphase:  "
	if code != ExitOK || !strings.Contains(out, want) {
		t.Errorf("not ready:\n%s\nwant:\n%s", out, want)
	}
	_, out, _ = run(t, "task", "status", "rev", "--json")
	var s struct {
		Worktrees []struct {
			PR            int
			Head, Branch  string
			CurrentBranch string `json:"current_branch"`
			CurrentHead   string `json:"current_head"`
			Upstream      *string
		}
	}
	if err := json.Unmarshal([]byte(out), &s); err != nil || len(s.Worktrees) != 2 {
		t.Fatalf("%v\n%s", err, out)
	}
	if w := s.Worktrees[0]; w.PR != 12 || w.Head != heads[12] || w.CurrentHead != heads[12] || w.Branch != "" || w.CurrentBranch != "fix" || w.Upstream != nil {
		t.Errorf("--json: %+v", w)
	}
	if w := s.Worktrees[1]; w.CurrentHead[:12] != at || w.Head != heads[13] {
		t.Errorf("--json: %+v", w)
	}

	if err := os.RemoveAll(one); err != nil {
		t.Fatal(err)
	}
	freeze(t, filepath.Dir(dir), "rev", "")
	works("WORKTREE   PR      COMMIT        STATE\n"+
		"app-pr-12  app#12  "+first+"  missing\n"+
		"app-pr-13  app#13  "+second+"  HEAD at "+at+", uncommitted changes\n"+
		"look for new commits with: mh review refresh rev\n"+
		"continue with: mh task run rev\n", "unfreeze", "rev")
}

func TestUnfreezeEmptyReview(t *testing.T) {
	_, tasks := taskSetup(t)
	t.Setenv("MH_SET", "runner.kind=terminal")
	newReview(t, "rev")
	freeze(t, tasks, "rev", "")
	if code, out, errOut := run(t, "task", "unfreeze", "rev"); code != ExitOK || errOut != "" || strings.Contains(out, "WORKTREE") || strings.Contains(out, "refresh") {
		t.Errorf("exit %d, stderr %q, stdout:\n%s", code, errOut, out)
	}
}

func TestReviewTaskArchive(t *testing.T) {
	dir, app, heads := reviewSetup(t)
	wt := filepath.Join(dir, "app-pr-12")
	testutil.Git(t, app, "update-ref", "refs/mh/review/rev/12/1", heads[12])
	testutil.Git(t, wt, "switch", "--quiet", "-c", "fix")
	writeTestFile(t, filepath.Join(wt, "mine.txt"), "")
	code, _, errOut := run(t, "task", "archive", "rev")
	if code != ExitFailure || !strings.HasPrefix(errOut, "mh: problems:\n  app-pr-12: uncommitted changes\nmh: nothing was changed") {
		t.Errorf("refused: exit %d, stderr %q", code, errOut)
	}
	if err := os.Remove(filepath.Join(wt, "mine.txt")); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := run(t, "task", "archive", "rev")
	want := "task rev: " + dir + "\n  app-pr-12: keeping branch fix, which isn't the task's\n" +
		"  app-pr-12: removed worktree\n  app-pr-13: removed worktree\n" +
		"archived to " + filepath.Join(filepath.Dir(dir), ".archived-tasks", "rev") + "\n"
	if code != ExitOK || out != want || errOut != "" {
		t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errOut, out, want)
	}
	if got := testutil.Git(t, app, "for-each-ref", "--format=%(refname)", "refs/heads/fix", "refs/mh/"); got != "refs/heads/fix" {
		t.Errorf("refs %q", got)
	}
}
