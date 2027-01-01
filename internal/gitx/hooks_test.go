package gitx_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// prWorktree is a main checkout with TreeCode, and a folder for a worktree at head, a commit
// of somebody else's with scripts of its own. next is a later one.
func prWorktree(t *testing.T) (code *testutil.TreeCode, clone, wt, head, next string) {
	t.Helper()
	origin, clone := setup(t)
	code = testutil.NewTreeCode(t, clone)
	author := testutil.Clone(t, origin)
	head = code.Commit(t, author, "author")
	next = testutil.Commit(t, author, "new.txt", "new\n", "Next")
	testutil.Git(t, author, "push", "--quiet", "origin", "HEAD:refs/pull/1/head")
	return code, clone, filepath.Join(filepath.Dir(clone), "wt"), head, next
}

func TestWithoutHooks(t *testing.T) {
	code, clone, wt, head, next := prWorktree(t)
	off := gitx.WithoutHooks(ctx)
	for _, s := range []struct {
		name string
		run  func() error
	}{
		{"fetch", func() error { return gitx.FetchCommit(off, clone, "origin", "refs/pull/1/head") }},
		{"add", func() error { return gitx.WorktreeAddDetached(off, clone, wt, head) }},
		{"status", func() error { _, err := gitx.StatusPorcelain(off, wt); return err }},
		{"files", func() error {
			changed, _, err := gitx.WorktreeFiles(off, wt)
			if len(changed) != 0 {
				t.Errorf("changed: %q", changed)
			}
			return err
		}},
		{"reset", func() error { return gitx.ResetKeep(off, wt, next) }},
		{"ref", func() error { return gitx.CreateRef(off, clone, "refs/mh/review/t/1/1", head) }},
		{"delete refs", func() error { return gitx.DeleteRefs(off, clone, "refs/mh/review/t/") }},
		{"remove", func() error { return gitx.WorktreeRemove(off, clone, wt, false) }},
		{"prune", func() error { return gitx.WorktreePrune(off, clone) }},
	} {
		if err := s.run(); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if ran := code.Ran(t); ran != nil {
			t.Errorf("%s ran %q", s.name, ran)
		}
	}

	// The same helpers run them without that context.
	if err := gitx.WorktreeAddDetached(ctx, clone, wt, head); err != nil {
		t.Fatal(err)
	}
	if ran := code.Ran(t); !slices.Contains(ran, "author post-index-change") || code.Named && !slices.Contains(ran, "author named") {
		t.Errorf("control: add ran %q", ran)
	}
	if _, err := gitx.StatusPorcelain(ctx, wt); err != nil {
		t.Fatal(err)
	}
	if ran := code.Ran(t); !slices.Contains(ran, "author fsmonitor") {
		t.Errorf("control: status ran %q", ran)
	}
}

// core.hooksPath alone stops neither a file system monitor nor hooks that the config names.
func TestHooksPathIsNotEnough(t *testing.T) {
	code, clone, wt, head, _ := prWorktree(t)
	off := gitx.WithoutHooks(ctx)
	if err := gitx.FetchCommit(off, clone, "origin", "refs/pull/1/head"); err != nil {
		t.Fatal(err)
	}
	if err := gitx.WorktreeAddDetached(off, clone, wt, head); err != nil {
		t.Fatal(err)
	}
	code.Ran(t)
	testutil.Git(t, wt, "-c", "core.hooksPath="+os.DevNull, "status")
	want := []string{"author fsmonitor"}
	if code.Named {
		want = append(want, "author named")
	}
	if ran := code.Ran(t); !slices.Equal(ran, want) {
		t.Errorf("status ran %q", ran)
	}
}
