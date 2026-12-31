package history

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

var dev = tasktype.Development

func newTaskDir(t *testing.T) string {
	t.Helper()
	testutil.RequireGit(t)
	dir := filepath.Join(t.TempDir(), "my-task")
	if err := os.MkdirAll(filepath.Join(dir, task.MetaDir), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeDoc(t *testing.T, taskDir, rel, content string) {
	t.Helper()
	p := filepath.Join(taskDir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func histGit(t *testing.T, taskDir string, args ...string) string {
	t.Helper()
	out, err := runGit(context.Background(), taskDir, nil, args...)
	if err != nil {
		t.Fatalf("histGit %v: %v", args, err)
	}
	return strings.TrimSpace(out)
}

func assertNoDotGit(t *testing.T, taskDir string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(taskDir, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unexpected .git entry in task folder %s: err=%v", taskDir, err)
	}
}

func TestResolveDoc(t *testing.T) {
	cases := []struct {
		arg  string
		want string
		ok   bool
	}{
		{"task", "task.md", true},
		{"task.md", "task.md", true},
		{"./task.md", "task.md", true},
		{"design", "design.md", true},
		{"design.md", "design.md", true},
		{"progress", "progress.md", true},
		{"progress.md", "progress.md", true},
		{"notes", "notes", true},
		{"notes/", "notes", true},
		{"notes/.", "notes", true},
		{"./notes", "notes", true},
		{"notes/step-1.md", "notes/step-1.md", true},
		{"./notes/sub/review.md", "notes/sub/review.md", true},
		{"notes//a.md", "notes/a.md", true},
		{"notes/../task.md", "task.md", true},
		{"", "", false},
		{".", "", false},
		{"..", "", false},
		{"/task.md", "", false},
		{"/notes/a.md", "", false},
		{"../task.md", "", false},
		{"notes/..", "", false},
		{"notes/../README.md", "", false},
		{"notes/../../etc/passwd", "", false},
		{"notesfoo", "", false},
		{"README.md", "", false},
		{"mh/main.go", "", false},
		{"--stat", "", false},
		{"-", "", false},
	}
	for _, tc := range cases {
		got, ok := ResolveDoc(dev, tc.arg)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ResolveDoc(%q) = (%q, %v), want (%q, %v)", tc.arg, got, ok, tc.want, tc.ok)
		}
	}
}

func TestResolveDocByType(t *testing.T) {
	survey := tasktypetest.New()
	for arg, want := range map[string]string{
		"survey": "survey.md", "./survey.md": "survey.md", "progress": "progress.md", "notes/a.md": "notes/a.md",
		"finds": "finds", "finds/": "finds", "finds/a/b.md": "finds/a/b.md",
		"task": "", "design.md": "", "findsfoo": "", "finds/../task.md": "",
	} {
		if got, ok := ResolveDoc(survey, arg); got != want || ok != (want != "") {
			t.Errorf("%q: %q, %v, want %q", arg, got, ok, want)
		}
	}
	if got, ok := ResolveDoc(dev, "finds/a.md"); ok {
		t.Errorf("development has %q", got)
	}
}

func TestByType(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()
	survey := tasktypetest.New()
	dir := newTaskDir(t)
	writeDoc(t, dir, "task.md", "not a survey's\n")
	if res, err := Snapshot(ctx, dir, survey, "none", SnapshotOptions{}); err != nil || res.Commit != "" {
		t.Fatalf("a snapshot without documents: %+v, %v", res, err)
	}

	for _, doc := range []string{"survey.md", "progress.md", "notes/a.md", "finds/a.md", "finds/b/c.md"} {
		writeDoc(t, dir, doc, "v1\n")
	}
	testutil.Git(t, dir, "init", "--quiet", "finds/empty") // git can't add it
	res, err := Snapshot(ctx, dir, survey, "first", SnapshotOptions{})
	if !IsWarning(err) || !res.Committed {
		t.Fatalf("an entry of finds/ that git can't add: %+v, %v", res, err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "finds", "empty")); err != nil {
		t.Fatal(err)
	}
	files := strings.Fields(histGit(t, dir, "ls-tree", "-r", "--name-only", "HEAD"))
	if want := []string{"finds/a.md", "finds/b/c.md", "notes/a.md", "progress.md", "survey.md"}; !slices.Equal(files, want) {
		t.Errorf("the snapshot has %q, want %q", files, want)
	}

	for _, doc := range []string{"task.md", "design.md", "survey.md", "progress.md", "finds/a.md"} {
		writeDoc(t, dir, doc, "v2\n")
	}
	stat, err := Diff(ctx, dir, survey, DiffOptions{Stat: true})
	if err != nil || !strings.Contains(stat, "3 files changed") || strings.Contains(stat, "task.md") || !strings.Contains(stat, "finds/a.md") {
		t.Errorf("the diff: %v\n%s", err, stat)
	}
	edits, err := CheckUserEdits(ctx, dir, survey, time.Now())
	if err != nil || edits == nil || !slices.Equal(edits.Files, []string{"survey.md"}) || strings.Contains(edits.Diff, "finds") {
		t.Errorf("the user's edits: %+v, %v", edits, err)
	}

	histGit(t, dir, "tag", "approval")
	if _, err := Diff(ctx, dir, survey, DiffOptions{Since: SinceApproval}); err == nil || err.Error() != "tasks of type survey have no approval to compare with" {
		t.Errorf("since the approval: %v", err)
	}
}

func TestLazyCreationAndMissingMeta(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()

	// Unmanaged folder (no .mh/) fails Snapshot without creating .mh/ or .git.
	unmanaged := t.TempDir()
	writeDoc(t, unmanaged, "task.md", "# task\n")
	if _, err := Snapshot(ctx, unmanaged, dev, "snap", SnapshotOptions{}); err == nil {
		t.Fatal("Snapshot without .mh/ succeeded")
	}
	if _, err := os.Stat(filepath.Join(unmanaged, task.MetaDir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Snapshot created .mh/: %v", err)
	}
	assertNoDotGit(t, unmanaged)

	// .mh as a regular file also fails cleanly.
	badMeta := t.TempDir()
	if err := os.WriteFile(filepath.Join(badMeta, task.MetaDir), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Snapshot(ctx, badMeta, dev, "snap", SnapshotOptions{}); err == nil {
		t.Fatal("Snapshot with file .mh succeeded")
	}

	// Managed folder with no tracked docs: Snapshot is a no-op and does not create .mh/history/.
	dir := newTaskDir(t)
	writeDoc(t, dir, "unrelated.txt", "hello\n")
	if err := os.MkdirAll(filepath.Join(dir, "notes", "empty-sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := Snapshot(ctx, dir, dev, "empty", SnapshotOptions{})
	if err != nil {
		t.Fatalf("Snapshot on empty task: %v", err)
	}
	if res.Committed || res.Commit != "" || res.ApprovalTag != "" {
		t.Errorf("unexpected result on empty task: %+v", res)
	}
	if _, err := os.Stat(repoPath(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf(".mh/history should not exist before first tracked doc: err=%v", err)
	}
	assertNoDotGit(t, dir)

	// Adding a tracked doc lazily initializes .mh/history and commits.
	ts := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	writeDoc(t, dir, "task.md", "# Task\n")
	res, err = Snapshot(ctx, dir, dev, "turn s1", SnapshotOptions{Now: ts})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if !res.Committed || res.Commit == "" {
		t.Fatalf("expected commit, got %+v", res)
	}
	assertNoDotGit(t, dir)

	// Timestamp and author metadata match.
	meta := histGit(t, dir, "log", "-1", "--format=%an <%ae> %aI %s")
	wantMeta := "mh <mh@localhost> 2026-12-22T10:00:00Z turn s1"
	if meta != wantMeta {
		t.Errorf("commit metadata = %q, want %q", meta, wantMeta)
	}

	// Moving the task folder does not break .mh/history (no hardcoded core.worktree).
	moved := filepath.Join(t.TempDir(), "moved-task")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	writeDoc(t, moved, "task.md", "# Task updated\n")
	res2, err := Snapshot(ctx, moved, dev, "after move", SnapshotOptions{})
	if err != nil {
		t.Fatalf("Snapshot after move: %v", err)
	}
	if !res2.Committed || res2.Commit == res.Commit {
		t.Errorf("expected new commit after move, got %+v", res2)
	}
	assertNoDotGit(t, moved)
}

func TestStaleIndexLockAndAtomicInit(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()

	// A non-empty damaged .mh/history (missing HEAD) must NOT be deleted by ensureInit.
	damaged := newTaskDir(t)
	precious := filepath.Join(repoPath(damaged), "objects", "precious")
	if err := os.MkdirAll(filepath.Dir(precious), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(precious, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeDoc(t, damaged, "task.md", "v1\n")
	if _, err := Snapshot(ctx, damaged, dev, "should fail", SnapshotOptions{}); err == nil {
		t.Fatal("Snapshot over non-empty damaged .mh/history succeeded")
	}
	if got, err := os.ReadFile(precious); err != nil || string(got) != "keep me" {
		t.Fatalf("ensureInit damaged/deleted existing objects: %q, %v", got, err)
	}
	entries, err := os.ReadDir(metaPath(damaged))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "history-init-") {
			t.Errorf("failed ensureInit left temp dir behind: %s", e.Name())
		}
	}

	// An empty .mh/history directory IS atomically replaced by ensureInit.
	dir := newTaskDir(t)
	if err := os.MkdirAll(repoPath(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeDoc(t, dir, "task.md", "v1\n")
	res1, err := Snapshot(ctx, dir, dev, "snap 1", SnapshotOptions{})
	if err != nil || !res1.Committed {
		t.Fatalf("Snapshot over empty history dir: %+v, %v", res1, err)
	}

	// mh never creates .mh/history/index itself.
	if _, err := os.Stat(filepath.Join(repoPath(dir), "index")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected no .mh/history/index after Snapshot, got err=%v", err)
	}

	// Plant a stale .mh/history/index.lock: Snapshot, CheckUserEdits, and Diff
	// all use per-call temp indexes and must succeed regardless.
	lockFile := filepath.Join(repoPath(dir), "index.lock")
	if err := os.WriteFile(lockFile, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}

	writeDoc(t, dir, "task.md", "v2\n")
	res2, err := Snapshot(ctx, dir, dev, "snap 2", SnapshotOptions{})
	if err != nil || !res2.Committed || res2.Commit == res1.Commit {
		t.Fatalf("Snapshot with planted index.lock: %+v, %v", res2, err)
	}

	writeDoc(t, dir, "design.md", "d1\n")
	if out, err := Diff(ctx, dir, dev, DiffOptions{}); err != nil || !strings.Contains(out, "+d1") {
		t.Fatalf("Diff with planted index.lock: (%q, %v)", out, err)
	}
	edits, err := CheckUserEdits(ctx, dir, dev, time.Date(2026, 12, 22, 11, 0, 0, 0, time.UTC))
	if err != nil || edits == nil || !slices.Equal(edits.Files, []string{"design.md"}) {
		t.Fatalf("CheckUserEdits with planted index.lock: (%+v, %v)", edits, err)
	}

	// Backdated stale ref locks (>5m old) are cleaned up automatically before commit/tag.
	old := time.Now().Add(-10 * time.Minute)
	for _, rel := range []string{
		"HEAD.lock",
		filepath.Join("refs", "heads", "main.lock"),
		filepath.Join("refs", "tags", "approval.lock"),
		filepath.Join("refs", "tags", "approval-1.lock"),
	} {
		p := filepath.Join(repoPath(dir), rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("stale"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	writeDoc(t, dir, "task.md", "v3\n")
	res3, err := Snapshot(ctx, dir, dev, "snap 3", SnapshotOptions{TagApproval: true})
	if err != nil || !res3.Committed || res3.ApprovalTag != "approval-1" {
		t.Fatalf("Snapshot with stale ref locks: %+v, %v", res3, err)
	}

	// Same recovery for CheckUserEdits with a backdated main.lock.
	mainLock := filepath.Join(repoPath(dir), "refs", "heads", "main.lock")
	if err := os.WriteFile(mainLock, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(mainLock, old, old); err != nil {
		t.Fatal(err)
	}
	writeDoc(t, dir, "design.md", "d2\n")
	edits2, err := CheckUserEdits(ctx, dir, dev, time.Date(2026, 12, 22, 11, 30, 0, 0, time.UTC))
	if err != nil || edits2 == nil || !slices.Equal(edits2.Files, []string{"design.md"}) {
		t.Fatalf("CheckUserEdits with stale main.lock: (%+v, %v)", edits2, err)
	}
}

func TestUnaddableNotesEntry(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()
	dir := newTaskDir(t)

	writeDoc(t, dir, "task.md", "# task\n")
	writeDoc(t, dir, "design.md", "# design\n")
	writeDoc(t, dir, "progress.md", "phase: design\n")
	writeDoc(t, dir, "notes/good.md", "good note\n")

	// Empty nested git repo under notes/ cannot be added by git.
	spike := filepath.Join(dir, "notes", "spike")
	if err := os.MkdirAll(spike, 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, spike, "init", "--quiet", "-b", "main")

	// Snapshot returns a WarningError alongside a successful commit and approval tag.
	res, err := Snapshot(ctx, dir, dev, "approved snap", SnapshotOptions{TagApproval: true})
	if err == nil || !IsWarning(err) {
		t.Fatalf("expected WarningError for empty nested repo in notes/spike, got %v", err)
	}
	if !res.Committed || res.Commit == "" || res.ApprovalTag != "approval-1" {
		t.Fatalf("Snapshot should still commit and tag approval: res=%+v, err=%v", res, err)
	}
	files := strings.Split(histGit(t, dir, "ls-tree", "-r", "--name-only", "HEAD"), "\n")
	want := []string{"design.md", "notes/good.md", "progress.md", "task.md"}
	if !slices.Equal(files, want) {
		t.Errorf("committed files = %v, want %v", files, want)
	}
	if got := histGit(t, dir, "rev-parse", "refs/tags/approval"); got != res.Commit {
		t.Errorf("approval tag = %s, want %s", got, res.Commit)
	}

	// Diff of design.md doesn't even touch notes/ and succeeds with nil error.
	writeDoc(t, dir, "design.md", "# design\nupdated\n")
	writeDoc(t, dir, "notes/good.md", "good note\nmore\n")
	designDiff, err := Diff(ctx, dir, dev, DiffOptions{Docs: []string{"design.md"}})
	if err != nil {
		t.Fatalf("Diff(design.md) with broken notes/spike: %v", err)
	}
	if !strings.Contains(designDiff, "+updated") {
		t.Errorf("Diff(design.md) missing change:\n%s", designDiff)
	}

	// Default Diff (all tracked paths) returns both the usable diff and a WarningError.
	allDiff, err := Diff(ctx, dir, dev, DiffOptions{})
	if err == nil || !IsWarning(err) {
		t.Fatalf("Diff(all) with broken notes/spike: expected WarningError, got %v", err)
	}
	if !strings.Contains(allDiff, "+updated") || !strings.Contains(allDiff, "+more") {
		t.Errorf("Diff(all) missing expected changes:\n%s", allDiff)
	}

	// CheckUserEdits does not touch notes/ at all and succeeds without error.
	edits, err := CheckUserEdits(ctx, dir, dev, time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	if err != nil || edits == nil || !slices.Equal(edits.Files, []string{"design.md"}) {
		t.Fatalf("CheckUserEdits with broken notes/spike: (%+v, %v)", edits, err)
	}

	// Unreadable folder in notes/ before any note is tracked must not block Snapshot or approval.
	if os.Getuid() != 0 {
		t.Run("unreadable_notes_dir", func(t *testing.T) {
			uDir := newTaskDir(t)
			writeDoc(t, uDir, "task.md", "# task\n")
			writeDoc(t, uDir, "notes/good.md", "good\n")
			blocked := filepath.Join(uDir, "notes", "aaa-unreadable")
			if err := os.MkdirAll(blocked, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(blocked, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(blocked, 0o755) })

			res, err := Snapshot(ctx, uDir, dev, "first snap", SnapshotOptions{TagApproval: true})
			if err == nil || !IsWarning(err) {
				t.Fatalf("expected WarningError for unreadable notes subdir, got %v", err)
			}
			if !res.Committed || res.ApprovalTag != "approval-1" {
				t.Fatalf("expected commit and approval tag despite unreadable notes subdir: %+v", res)
			}
			gotFiles := strings.Split(histGit(t, uDir, "ls-tree", "-r", "--name-only", "HEAD"), "\n")
			if want := []string{"notes/good.md", "task.md"}; !slices.Equal(gotFiles, want) {
				t.Errorf("committed files = %v, want %v", gotFiles, want)
			}

			// Also verify when the unreadable subdir is the ONLY entry in notes/.
			uDir2 := newTaskDir(t)
			writeDoc(t, uDir2, "task.md", "# task\n")
			blocked2 := filepath.Join(uDir2, "notes", "aaa-unreadable")
			if err := os.MkdirAll(blocked2, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(blocked2, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(blocked2, 0o755) })

			res2, err := Snapshot(ctx, uDir2, dev, "first snap", SnapshotOptions{TagApproval: true})
			if err == nil || !IsWarning(err) {
				t.Fatalf("expected WarningError when only unreadable subdir in notes/, got %v", err)
			}
			if !res2.Committed || res2.ApprovalTag != "approval-1" {
				t.Fatalf("expected commit and approval tag: %+v", res2)
			}
			if got := histGit(t, uDir2, "ls-tree", "-r", "--name-only", "HEAD"); got != "task.md" {
				t.Errorf("committed files = %q, want task.md", got)
			}
		})
	}
}

func TestTrackedPathsOnlyAndWorktreeIsolation(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()
	dir := newTaskDir(t)

	// Create a sibling git repo (simulating a worktree), an unrelated file,
	// and a .gitignore that ignores *.md and notes/.
	wt := filepath.Join(dir, "mh")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, wt, "init", "--quiet", "-b", "main")
	testutil.Commit(t, wt, "main.go", "package main\n", "init worktree")

	writeDoc(t, dir, ".gitignore", "*.md\nnotes/\n")
	writeDoc(t, dir, "scratch.txt", "ignore me\n")
	writeDoc(t, dir, "task.md", "# task\n")
	writeDoc(t, dir, "design.md", "# design\n")
	writeDoc(t, dir, "progress.md", "# progress\n")
	writeDoc(t, dir, "notes/step-1.md", "notes 1\n")
	writeDoc(t, dir, "notes/sub/deep.md", "deep\n")

	res, err := Snapshot(ctx, dir, dev, "initial", SnapshotOptions{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if !res.Committed {
		t.Fatal("expected Committed=true")
	}

	files := strings.Split(histGit(t, dir, "ls-tree", "-r", "--name-only", "HEAD"), "\n")
	want := []string{"design.md", "notes/step-1.md", "notes/sub/deep.md", "progress.md", "task.md"}
	if !slices.Equal(files, want) {
		t.Errorf("tracked files = %v, want %v", files, want)
	}
	assertNoDotGit(t, dir)

	// Calling Snapshot from inside the sibling worktree (relative path) still works.
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := os.Chdir(wt); err != nil {
		t.Fatal(err)
	}
	writeDoc(t, dir, "design.md", "# design v2\n")
	res2, err := Snapshot(ctx, "..", dev, "from worktree", SnapshotOptions{})
	if err != nil {
		t.Fatalf("Snapshot from worktree: %v", err)
	}
	if !res2.Committed || res2.Commit == res.Commit {
		t.Errorf("expected commit from worktree, got %+v", res2)
	}
}

func TestAddModifyDeleteAndNoop(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()
	dir := newTaskDir(t)

	writeDoc(t, dir, "task.md", "v1\n")
	writeDoc(t, dir, "notes/a.md", "note a\n")
	res1, err := Snapshot(ctx, dir, dev, "snap 1", SnapshotOptions{})
	if err != nil || !res1.Committed {
		t.Fatalf("snap 1: %+v, %v", res1, err)
	}

	// No-op snapshot when nothing changed.
	noop, err := Snapshot(ctx, dir, dev, "noop", SnapshotOptions{})
	if err != nil {
		t.Fatalf("noop: %v", err)
	}
	if noop.Committed || noop.Commit != res1.Commit {
		t.Errorf("noop = %+v, want Committed=false Commit=%s", noop, res1.Commit)
	}

	// Modify task.md and delete notes/a.md, leaving notes/ empty.
	writeDoc(t, dir, "task.md", "v2\n")
	if err := os.Remove(filepath.Join(dir, "notes", "a.md")); err != nil {
		t.Fatal(err)
	}
	res2, err := Snapshot(ctx, dir, dev, "snap 2", SnapshotOptions{})
	if err != nil || !res2.Committed || res2.Commit == res1.Commit {
		t.Fatalf("snap 2: %+v, %v", res2, err)
	}
	if got := histGit(t, dir, "ls-tree", "-r", "--name-only", "HEAD"); got != "task.md" {
		t.Errorf("after delete notes/a.md, tree = %q, want task.md", got)
	}

	// Delete the last tracked file (task.md): commits empty tree cleanly.
	if err := os.Remove(filepath.Join(dir, "task.md")); err != nil {
		t.Fatal(err)
	}
	res3, err := Snapshot(ctx, dir, dev, "snap 3", SnapshotOptions{})
	if err != nil || !res3.Committed || res3.Commit == res2.Commit {
		t.Fatalf("snap 3 (delete last file): %+v, %v", res3, err)
	}
	if got := histGit(t, dir, "ls-tree", "-r", "--name-only", "HEAD"); got != "" {
		t.Errorf("after deleting last file, tree = %q, want empty", got)
	}

	// Subsequent snapshot on empty tree is a no-op.
	res4, err := Snapshot(ctx, dir, dev, "snap 4", SnapshotOptions{})
	if err != nil || res4.Committed || res4.Commit != res3.Commit {
		t.Fatalf("snap 4: %+v, %v", res4, err)
	}
}

func TestApprovalTagging(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()
	dir := newTaskDir(t)

	writeDoc(t, dir, "design.md", "v1\n")
	res1, err := Snapshot(ctx, dir, dev, "first approval", SnapshotOptions{TagApproval: true})
	if err != nil {
		t.Fatalf("first approval: %v", err)
	}
	if !res1.Committed || res1.ApprovalTag != "approval-1" {
		t.Fatalf("res1 = %+v, want Committed=true ApprovalTag=approval-1", res1)
	}
	if got := histGit(t, dir, "rev-parse", "refs/tags/approval-1"); got != res1.Commit {
		t.Errorf("approval-1 = %s, want %s", got, res1.Commit)
	}
	if got := histGit(t, dir, "rev-parse", "refs/tags/approval"); got != res1.Commit {
		t.Errorf("approval = %s, want %s", got, res1.Commit)
	}

	// Add an unrelated approval-foo tag to ensure non-numeric suffixes are ignored.
	histGit(t, dir, "tag", "approval-foo", "HEAD")

	// Second approval on a new commit creates approval-2 and moves approval.
	writeDoc(t, dir, "design.md", "v2\n")
	res2, err := Snapshot(ctx, dir, dev, "second approval", SnapshotOptions{TagApproval: true})
	if err != nil {
		t.Fatalf("second approval: %v", err)
	}
	if !res2.Committed || res2.ApprovalTag != "approval-2" || res2.Commit == res1.Commit {
		t.Fatalf("res2 = %+v", res2)
	}
	if got := histGit(t, dir, "rev-parse", "refs/tags/approval-1"); got != res1.Commit {
		t.Errorf("approval-1 moved to %s, want %s", got, res1.Commit)
	}
	if got := histGit(t, dir, "rev-parse", "refs/tags/approval-2"); got != res2.Commit {
		t.Errorf("approval-2 = %s, want %s", got, res2.Commit)
	}
	if got := histGit(t, dir, "rev-parse", "refs/tags/approval"); got != res2.Commit {
		t.Errorf("approval = %s, want %s", got, res2.Commit)
	}

	// Third approval when HEAD already matches working tree (Committed=false) still tags.
	res3, err := Snapshot(ctx, dir, dev, "re-tag unchanged", SnapshotOptions{TagApproval: true})
	if err != nil {
		t.Fatalf("third approval: %v", err)
	}
	if res3.Committed || res3.Commit != res2.Commit || res3.ApprovalTag != "approval-3" {
		t.Fatalf("res3 = %+v, want Committed=false Commit=%s ApprovalTag=approval-3", res3, res2.Commit)
	}
	if got := histGit(t, dir, "rev-parse", "refs/tags/approval-3"); got != res2.Commit {
		t.Errorf("approval-3 = %s, want %s", got, res2.Commit)
	}
	if got := histGit(t, dir, "rev-parse", "refs/tags/approval"); got != res2.Commit {
		t.Errorf("approval = %s, want %s", got, res2.Commit)
	}
}

func TestDiff(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()

	// Missing history on a managed task: default/turn returns "", approval returns ErrNoApproval,
	// explicit rev returns ErrNoHistory, leading '-' or '^' returns invalid revision error.
	dir := newTaskDir(t)
	if out, err := Diff(ctx, dir, dev, DiffOptions{}); err != nil || out != "" {
		t.Errorf("Diff(missing, default) = (%q, %v), want (\"\", nil)", out, err)
	}
	if out, err := Diff(ctx, dir, dev, DiffOptions{Since: SinceTurn}); err != nil || out != "" {
		t.Errorf("Diff(missing, turn) = (%q, %v), want (\"\", nil)", out, err)
	}
	if _, err := Diff(ctx, dir, dev, DiffOptions{Since: SinceApproval}); !errors.Is(err, ErrNoApproval) {
		t.Errorf("Diff(missing, approval) err = %v, want ErrNoApproval", err)
	}
	if _, err := Diff(ctx, dir, dev, DiffOptions{Since: "HEAD~1"}); !errors.Is(err, ErrNoHistory) {
		t.Errorf("Diff(missing, HEAD~1) err = %v, want ErrNoHistory", err)
	}
	if _, err := Diff(ctx, dir, dev, DiffOptions{Since: "--stat"}); err == nil {
		t.Errorf("Diff(missing, --stat) succeeded, want error")
	}
	if _, err := Diff(ctx, dir, dev, DiffOptions{Since: "^HEAD"}); err == nil {
		t.Errorf("Diff(missing, ^HEAD) succeeded, want error")
	}
	if _, err := os.Stat(lockPath(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Diff on missing history created lock file: %v", err)
	}

	// Unmanaged folder (no .mh/) behaves the same without creating .mh/.
	unmanaged := t.TempDir()
	if out, err := Diff(ctx, unmanaged, dev, DiffOptions{}); err != nil || out != "" {
		t.Errorf("Diff(unmanaged, default) = (%q, %v)", out, err)
	}
	if _, err := os.Stat(filepath.Join(unmanaged, task.MetaDir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Diff created .mh/ in unmanaged dir: %v", err)
	}

	// Initial snapshot without approval.
	writeDoc(t, dir, "task.md", "task line 1\n")
	writeDoc(t, dir, "design.md", "design line 1\n")
	res1, err := Snapshot(ctx, dir, dev, "snap 1", SnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Diff(ctx, dir, dev, DiffOptions{Since: SinceApproval}); !errors.Is(err, ErrNoApproval) {
		t.Errorf("Diff(approval before tag) err = %v, want ErrNoApproval", err)
	}
	if out, err := Diff(ctx, dir, dev, DiffOptions{}); err != nil || out != "" {
		t.Errorf("Diff(clean) = (%q, %v), want empty", out, err)
	}

	// Modify design.md, add untracked progress.md and notes/step-1.md, delete task.md.
	writeDoc(t, dir, "design.md", "design line 1\ndesign line 2\n")
	writeDoc(t, dir, "progress.md", "phase: design\n")
	writeDoc(t, dir, "notes/step-1.md", "note 1\n")
	if err := os.Remove(filepath.Join(dir, "task.md")); err != nil {
		t.Fatal(err)
	}

	// Full diff since turn shows all four changes.
	fullDiff, err := Diff(ctx, dir, dev, DiffOptions{})
	if err != nil {
		t.Fatalf("Diff(all): %v", err)
	}
	for _, want := range []string{
		"--- a/task.md",
		"-task line 1",
		"+++ b/design.md",
		"+design line 2",
		"+++ b/progress.md",
		"+phase: design",
		"+++ b/notes/step-1.md",
		"+note 1",
	} {
		if !strings.Contains(fullDiff, want) {
			t.Errorf("full diff missing %q:\n%s", want, fullDiff)
		}
	}

	// Diff must remain strictly read-only on .mh/history/index (never created).
	if _, err := os.Stat(filepath.Join(repoPath(dir), "index")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Diff created .mh/history/index: err=%v", err)
	}

	// Doc filtering: single file and notes subpath.
	designDiff, err := Diff(ctx, dir, dev, DiffOptions{Docs: []string{"design.md"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(designDiff, "+design line 2") || strings.Contains(designDiff, "task.md") || strings.Contains(designDiff, "notes/step-1.md") {
		t.Errorf("filtered design diff unexpected:\n%s", designDiff)
	}
	noteDiff, err := Diff(ctx, dir, dev, DiffOptions{Docs: []string{"notes/step-1.md"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(noteDiff, "+note 1") || strings.Contains(noteDiff, "design.md") {
		t.Errorf("filtered notes/step-1.md diff unexpected:\n%s", noteDiff)
	}
	missingDocDiff, err := Diff(ctx, dir, dev, DiffOptions{Docs: []string{"notes/nope.md"}})
	if err != nil || missingDocDiff != "" {
		t.Errorf("Diff(nonexistent note) = (%q, %v), want empty", missingDocDiff, err)
	}

	// --stat returns diffstat instead of patch hunks.
	statOut, err := Diff(ctx, dir, dev, DiffOptions{Stat: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(statOut, "design.md") || !strings.Contains(statOut, "files changed") || strings.Contains(statOut, "@@ ") {
		t.Errorf("stat diff unexpected:\n%s", statOut)
	}

	// Snapshot with approval tag, then make further edits and another snapshot.
	writeDoc(t, dir, "task.md", "task restored\n")
	res2, err := Snapshot(ctx, dir, dev, "approved", SnapshotOptions{TagApproval: true})
	if err != nil || res2.ApprovalTag != "approval-1" {
		t.Fatalf("approved snap: %+v, %v", res2, err)
	}
	writeDoc(t, dir, "design.md", "design line 1\ndesign line 2\ndesign post-approval\n")
	if _, err := Snapshot(ctx, dir, dev, "turn 2", SnapshotOptions{}); err != nil {
		t.Fatal(err)
	}
	writeDoc(t, dir, "design.md", "design line 1\ndesign line 2\ndesign post-approval\ndesign working\n")

	// --since approval spans across the intermediate turn 2 commit.
	sinceApp, err := Diff(ctx, dir, dev, DiffOptions{Since: SinceApproval, Docs: []string{"design.md"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sinceApp, "+design post-approval") || !strings.Contains(sinceApp, "+design working") {
		t.Errorf("since approval diff missing expected lines:\n%s", sinceApp)
	}

	// --since <rev> accepts explicit SHA and rejects unknown, leading-dash, and negated revisions.
	sinceRev, err := Diff(ctx, dir, dev, DiffOptions{Since: res1.Commit[:7], Docs: []string{"design.md"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sinceRev, "+design line 2") || !strings.Contains(sinceRev, "+design working") {
		t.Errorf("since %s diff unexpected:\n%s", res1.Commit[:7], sinceRev)
	}
	if _, err := Diff(ctx, dir, dev, DiffOptions{Since: "does-not-exist"}); err == nil || !strings.Contains(err.Error(), "unknown revision") {
		t.Errorf("unknown revision err = %v, want 'unknown revision'", err)
	}
	if _, err := Diff(ctx, dir, dev, DiffOptions{Since: "-bad"}); err == nil {
		t.Errorf("leading-dash revision succeeded, want error")
	}
	if _, err := Diff(ctx, dir, dev, DiffOptions{Since: "^HEAD"}); err == nil || strings.Contains(err.Error(), "-c ") {
		t.Errorf("negated revision err = %v, want clean invalid/unknown revision error", err)
	}
}

func TestDiffLiteralPathspecs(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()
	dir := newTaskDir(t)

	// Seed a baseline commit so Diff runs against HEAD while both files are untracked.
	writeDoc(t, dir, "task.md", "task v1\n")
	if _, err := Snapshot(ctx, dir, dev, "baseline", SnapshotOptions{}); err != nil {
		t.Fatal(err)
	}

	// Both notes/plan[1].md and notes/plan1.md are newly created (untracked).
	writeDoc(t, dir, "notes/plan[1].md", "bracket v1\n")
	writeDoc(t, dir, "notes/plan1.md", "plain v1\n")
	untrackedDiff, err := Diff(ctx, dir, dev, DiffOptions{Docs: []string{"notes/plan[1].md"}})
	if err != nil {
		t.Fatalf("Diff untracked literal path: %v", err)
	}
	if !strings.Contains(untrackedDiff, "notes/plan[1].md") || !strings.Contains(untrackedDiff, "+bracket v1") {
		t.Errorf("untracked diff missing plan[1].md:\n%s", untrackedDiff)
	}
	if strings.Contains(untrackedDiff, "plan1.md") || strings.Contains(untrackedDiff, "+plain v1") {
		t.Errorf("untracked diff matched glob sibling plan1.md:\n%s", untrackedDiff)
	}

	// Snapshot both, then edit both and verify Diff for notes/plan[1].md includes only plan[1].md.
	if _, err := Snapshot(ctx, dir, dev, "add plans", SnapshotOptions{}); err != nil {
		t.Fatal(err)
	}
	writeDoc(t, dir, "notes/plan[1].md", "bracket v1\nbracket v2\n")
	writeDoc(t, dir, "notes/plan1.md", "plain v1\nplain v2\n")
	editedDiff, err := Diff(ctx, dir, dev, DiffOptions{Docs: []string{"notes/plan[1].md"}})
	if err != nil {
		t.Fatalf("Diff edited literal path: %v", err)
	}
	if !strings.Contains(editedDiff, "notes/plan[1].md") || !strings.Contains(editedDiff, "+bracket v2") {
		t.Errorf("edited diff missing plan[1].md:\n%s", editedDiff)
	}
	if strings.Contains(editedDiff, "plan1.md") || strings.Contains(editedDiff, "+plain v2") {
		t.Errorf("edited diff matched glob sibling plan1.md:\n%s", editedDiff)
	}
}

func TestDiffUnbornHead(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()
	dir := newTaskDir(t)
	if err := ensureInit(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if out, err := Diff(ctx, dir, dev, DiffOptions{Since: SinceTurn}); err != nil || out != "" {
		t.Errorf("Diff(unborn, turn) = (%q, %v), want (\"\", nil)", out, err)
	}
	if _, err := Diff(ctx, dir, dev, DiffOptions{Since: SinceApproval}); !errors.Is(err, ErrNoApproval) {
		t.Errorf("Diff(unborn, approval) err = %v, want ErrNoApproval", err)
	}
	if _, err := Diff(ctx, dir, dev, DiffOptions{Since: "HEAD~1"}); err == nil {
		t.Errorf("Diff(unborn, HEAD~1) succeeded, want error")
	}
}

func TestCheckUserEdits(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()
	dir := newTaskDir(t)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	// No history yet: returns (nil, nil) without creating .mh/history or lock.
	writeDoc(t, dir, "task.md", "initial task\n")
	edits, err := CheckUserEdits(ctx, dir, dev, now)
	if err != nil || edits != nil {
		t.Fatalf("CheckUserEdits before history: (%+v, %v)", edits, err)
	}
	if _, err := os.Stat(lockPath(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("CheckUserEdits before history created lock file: %v", err)
	}

	// Baseline snapshot with task.md only.
	base, err := Snapshot(ctx, dir, dev, "turn 1", SnapshotOptions{Now: now})
	if err != nil {
		t.Fatal(err)
	}

	// Unchanged: returns (nil, nil), no new commit.
	edits, err = CheckUserEdits(ctx, dir, dev, now.Add(time.Minute))
	if err != nil || edits != nil {
		t.Fatalf("CheckUserEdits unchanged: (%+v, %v)", edits, err)
	}

	// progress.md and notes/ edits are ignored by CheckUserEdits.
	writeDoc(t, dir, "progress.md", "phase: outline\n")
	writeDoc(t, dir, "notes/a.md", "note\n")
	edits, err = CheckUserEdits(ctx, dir, dev, now.Add(2*time.Minute))
	if err != nil || edits != nil {
		t.Fatalf("CheckUserEdits on progress/notes only: (%+v, %v)", edits, err)
	}
	if got := histGit(t, dir, "rev-parse", "HEAD"); got != base.Commit {
		t.Errorf("progress/notes edit unexpectedly advanced HEAD to %s", got)
	}

	// Edit task.md and add new design.md: returns canonical order ["task.md", "design.md"],
	// unified diff, pre-edit short SHA, and commits ONLY task.md/design.md as "user-edit".
	writeDoc(t, dir, "task.md", "edited task\n")
	writeDoc(t, dir, "design.md", "brand new design\n")
	tEdit := now.Add(3 * time.Minute)
	edits, err = CheckUserEdits(ctx, dir, dev, tEdit)
	if err != nil || edits == nil {
		t.Fatalf("CheckUserEdits on task+design: (%+v, %v)", edits, err)
	}
	if want := []string{"task.md", "design.md"}; !slices.Equal(edits.Files, want) {
		t.Errorf("Files = %v, want %v", edits.Files, want)
	}
	wantShort := histGit(t, dir, "rev-parse", "--short", base.Commit)
	if edits.BaseCommit != wantShort {
		t.Errorf("BaseCommit = %q, want %q", edits.BaseCommit, wantShort)
	}
	if !strings.Contains(edits.Diff, "+edited task") || !strings.Contains(edits.Diff, "+brand new design") {
		t.Errorf("Diff missing expected changes:\n%s", edits.Diff)
	}
	if strings.Contains(edits.Diff, "progress.md") || strings.Contains(edits.Diff, "notes/a.md") {
		t.Errorf("Diff should not include progress.md or notes/:\n%s", edits.Diff)
	}
	if msg := histGit(t, dir, "log", "-1", "--format=%s"); msg != "user-edit" {
		t.Errorf("latest commit subject = %q, want user-edit", msg)
	}
	// CheckUserEdits commits directly from its tmpIdx of the shown documents without touching progress.md/notes/.
	tree := strings.Split(histGit(t, dir, "ls-tree", "-r", "--name-only", "HEAD"), "\n")
	if slices.Contains(tree, "progress.md") || slices.Contains(tree, "notes/a.md") {
		t.Errorf("user-edit commit should not include progress.md or notes/: %v", tree)
	}

	// Immediate second CheckUserEdits returns (nil, nil).
	edits, err = CheckUserEdits(ctx, dir, dev, now.Add(4*time.Minute))
	if err != nil || edits != nil {
		t.Fatalf("second CheckUserEdits: (%+v, %v)", edits, err)
	}

	// Deleting task.md is also surfaced as a user edit.
	if err := os.Remove(filepath.Join(dir, "task.md")); err != nil {
		t.Fatal(err)
	}
	edits, err = CheckUserEdits(ctx, dir, dev, now.Add(5*time.Minute))
	if err != nil || edits == nil {
		t.Fatalf("CheckUserEdits on deleted task.md: (%+v, %v)", edits, err)
	}
	if !slices.Equal(edits.Files, []string{"task.md"}) {
		t.Errorf("deleted task.md Files = %v, want [task.md]", edits.Files)
	}
	if !strings.Contains(edits.Diff, "-edited task") {
		t.Errorf("deleted task.md Diff unexpected:\n%s", edits.Diff)
	}

	// Renaming task.md to design.md (with identical multi-line content) reports
	// BOTH task.md (deleted) and design.md (added) thanks to --no-renames.
	renameDir := newTaskDir(t)
	body := "line 1\nline 2\nline 3\nline 4\nline 5\n"
	writeDoc(t, renameDir, "task.md", body)
	if _, err := Snapshot(ctx, renameDir, dev, "seed", SnapshotOptions{Now: now}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(renameDir, "task.md"), filepath.Join(renameDir, "design.md")); err != nil {
		t.Fatal(err)
	}
	edits, err = CheckUserEdits(ctx, renameDir, dev, now.Add(time.Minute))
	if err != nil || edits == nil {
		t.Fatalf("CheckUserEdits on rename: (%+v, %v)", edits, err)
	}
	if want := []string{"task.md", "design.md"}; !slices.Equal(edits.Files, want) {
		t.Errorf("rename Files = %v, want %v", edits.Files, want)
	}
	if !strings.Contains(edits.Diff, "--- a/task.md") || !strings.Contains(edits.Diff, "+++ b/design.md") {
		t.Errorf("rename Diff missing deletion or addition:\n%s", edits.Diff)
	}
}

func TestCheckUserEditsCommitFailure(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()
	dir := newTaskDir(t)
	now := time.Date(2026, 12, 22, 12, 30, 0, 0, time.UTC)

	writeDoc(t, dir, "design.md", "v1\n")
	base, err := Snapshot(ctx, dir, dev, "turn 1", SnapshotOptions{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	wantShort := histGit(t, dir, "rev-parse", "--short", base.Commit)

	// Block git commit from updating refs/heads/main while allowing read-tree, add, and diff.
	refLock := filepath.Join(repoPath(dir), "refs", "heads", "main.lock")
	if err := os.WriteFile(refLock, []byte("locked"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(refLock) })

	writeDoc(t, dir, "design.md", "v2\n")
	edits, err := CheckUserEdits(ctx, dir, dev, now.Add(time.Minute))
	if err == nil {
		t.Fatal("expected commit error when refs/heads/main.lock exists")
	}
	if edits == nil {
		t.Fatal("expected computed UserEdits to be returned alongside commit error")
	}
	if !slices.Equal(edits.Files, []string{"design.md"}) || edits.BaseCommit != wantShort || !strings.Contains(edits.Diff, "+v2") {
		t.Errorf("unexpected edits on commit failure: %+v", edits)
	}
	// Error message must omit the fixed -c / --git-dir / --work-tree prefix.
	errStr := err.Error()
	for _, forbidden := range []string{"-c ", "--git-dir=", "--work-tree="} {
		if strings.Contains(errStr, forbidden) {
			t.Errorf("gitError leaked internal flag %q: %s", forbidden, errStr)
		}
	}

	// Removing the lock lets the next CheckUserEdits succeed and commit cleanly.
	if err := os.Remove(refLock); err != nil {
		t.Fatal(err)
	}
	edits2, err := CheckUserEdits(ctx, dir, dev, now.Add(2*time.Minute))
	if err != nil || edits2 == nil || !slices.Equal(edits2.Files, []string{"design.md"}) {
		t.Fatalf("CheckUserEdits after lock cleared: (%+v, %v)", edits2, err)
	}
}

func TestHostileGitConfig(t *testing.T) {
	env := testutil.Env(t)
	ctx := context.Background()

	// Create failing hook scripts, a template dir with a failing hook, global excludes, and global attributes.
	hooksDir := filepath.Join(env.Root, "hostile-hooks")
	tmplHooksDir := filepath.Join(env.Root, "hostile-template", "hooks")
	for _, d := range []string{hooksDir, tmplHooksDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	failScript := "#!/bin/sh\necho 'hostile hook ran' >&2\nexit 1\n"
	for _, p := range []string{
		filepath.Join(hooksDir, "pre-commit"),
		filepath.Join(hooksDir, "commit-msg"),
		filepath.Join(tmplHooksDir, "pre-commit"),
	} {
		if err := os.WriteFile(p, []byte(failScript), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	excludes := filepath.Join(env.Root, "hostile-excludes")
	if err := os.WriteFile(excludes, []byte("*.md\nnotes/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	xdgGitDir := filepath.Join(env.ConfigHome, "git")
	if err := os.MkdirAll(xdgGitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xdgGitDir, "ignore"), []byte("*.md\nnotes/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xdgGitDir, "attributes"), []byte("*.md -diff\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hostileAttrs := filepath.Join(env.Root, "hostile-attributes")
	if err := os.WriteFile(hostileAttrs, []byte("*.md binary\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	hostileCfg := fmt.Sprintf(`[user]
	name = Hostile User
	email = hostile@example.com
[commit]
	gpgsign = true
[tag]
	gpgsign = true
[gpg]
	program = /nonexistent/gpg
[core]
	hooksPath = %s
	excludesFile = %s
	attributesFile = %s
[init]
	templateDir = %s
[diff]
	external = /bin/false
	noprefix = true
	mnemonicPrefix = true
[color]
	ui = always
`, hooksDir, excludes, hostileAttrs, filepath.Join(env.Root, "hostile-template"))

	if err := os.WriteFile(env.GitConfig, []byte(hostileCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env.Home, ".gitconfig"), []byte(hostileCfg), 0o644); err != nil {
		t.Fatal(err)
	}

	// Also inject hostile GIT_* variables into the process environment.
	t.Setenv("GIT_AUTHOR_NAME", "Inherited Author")
	t.Setenv("GIT_AUTHOR_EMAIL", "inherited@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Inherited Committer")
	t.Setenv("GIT_COMMITTER_EMAIL", "inherited@example.com")
	t.Setenv("GIT_DIR", filepath.Join(env.Root, "bogus.git"))
	t.Setenv("GIT_WORK_TREE", filepath.Join(env.Root, "bogus-wt"))
	t.Setenv("GIT_INDEX_FILE", filepath.Join(env.Root, "bogus-index"))

	dir := newTaskDir(t)
	writeDoc(t, dir, "task.md", "v1\n")
	writeDoc(t, dir, "design.md", "d1\n")
	writeDoc(t, dir, "notes/n.md", "n1\n")

	res, err := Snapshot(ctx, dir, dev, "hostile snap", SnapshotOptions{TagApproval: true})
	if err != nil {
		t.Fatalf("Snapshot under hostile config: %v", err)
	}
	if !res.Committed || res.ApprovalTag != "approval-1" {
		t.Fatalf("res = %+v", res)
	}

	// Verify no template hooks were copied into .mh/history/hooks.
	if _, err := os.Stat(filepath.Join(repoPath(dir), "hooks", "pre-commit")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("template hook leaked into .mh/history/hooks: err=%v", err)
	}

	// Verify commit author & committer are mh <mh@localhost>.
	ident := histGit(t, dir, "log", "-1", "--format=%an <%ae> | %cn <%ce>")
	wantIdent := "mh <mh@localhost> | mh <mh@localhost>"
	if ident != wantIdent {
		t.Errorf("identity = %q, want %q", ident, wantIdent)
	}

	// Verify Diff succeeds, produces text diff (ignoring global *.md -diff attributes),
	// uses standard a/ b/ prefixes, and has no ANSI color codes.
	writeDoc(t, dir, "design.md", "d1\nd2\n")
	d, err := Diff(ctx, dir, dev, DiffOptions{Since: SinceApproval, Docs: []string{"design.md"}})
	if err != nil {
		t.Fatalf("Diff under hostile config: %v", err)
	}
	if !strings.Contains(d, "--- a/design.md\n+++ b/design.md") || !strings.Contains(d, "+d2") {
		t.Errorf("Diff did not produce standard text diff:\n%s", d)
	}
	if strings.Contains(d, "Binary files") {
		t.Errorf("global git attributes affected Diff:\n%s", d)
	}
	if strings.Contains(d, "\x1b[") {
		t.Errorf("Diff contained ANSI color escapes:\n%q", d)
	}

	// Verify CheckUserEdits succeeds under hostile config and commits with mh identity.
	edits, err := CheckUserEdits(ctx, dir, dev, time.Date(2026, 12, 22, 13, 0, 0, 0, time.UTC))
	if err != nil || edits == nil {
		t.Fatalf("CheckUserEdits under hostile config: (%+v, %v)", edits, err)
	}
	if !slices.Equal(edits.Files, []string{"design.md"}) || !strings.Contains(edits.Diff, "+d2") {
		t.Errorf("CheckUserEdits unexpected result: %+v", edits)
	}
	ident2 := histGit(t, dir, "log", "-1", "--format=%an <%ae> | %cn <%ce>")
	if ident2 != wantIdent {
		t.Errorf("user-edit identity = %q, want %q", ident2, wantIdent)
	}
}

func TestConcurrentSnapshots(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()
	dir := newTaskDir(t)
	// No seed snapshot: workers race on lazy repo initialization, approval tagging,
	// diffs, and CheckUserEdits against edited design.md/task.md.
	writeDoc(t, dir, "task.md", "initial\n")

	const snapWorkers = 4
	const snapIters = 3

	var snapWG sync.WaitGroup
	var editWG sync.WaitGroup
	errs := make(chan error, 64)
	tags := make(chan string, snapWorkers)
	editHits := make(chan int, 2)
	snapDone := make(chan struct{})

	for w := range snapWorkers {
		snapWG.Add(1)
		go func(id int) {
			defer snapWG.Done()
			for i := range snapIters {
				note := filepath.Join("notes", fmt.Sprintf("w%d-%d.md", id, i))
				p := filepath.Join(dir, note)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					errs <- err
					return
				}
				if err := fsx.WriteFileNoSync(p, []byte(fmt.Sprintf("worker %d iter %d\n", id, i)), 0o644); err != nil {
					errs <- err
					return
				}
				res, err := Snapshot(ctx, dir, dev, fmt.Sprintf("w%d-%d", id, i), SnapshotOptions{TagApproval: i == 0})
				if err != nil {
					errs <- err
					return
				}
				if i == 0 {
					tags <- res.ApprovalTag
				}
				if _, err := Diff(ctx, dir, dev, DiffOptions{}); err != nil {
					errs <- err
					return
				}
			}
		}(w)
	}

	// Two workers concurrently edit design.md and task.md and call CheckUserEdits
	// throughout the snapshot burst (starting before history exists and continuing
	// until snapshots finish and at least one edit is surfaced).
	for _, doc := range []string{"design.md", "task.md"} {
		editWG.Add(1)
		go func(name string) {
			defer editWG.Done()
			hits := 0
			for i := 0; i < 100; i++ {
				if err := fsx.WriteFileNoSync(filepath.Join(dir, name), []byte(fmt.Sprintf("%s rev %d\n", name, i)), 0o644); err != nil {
					errs <- err
					return
				}
				edits, err := CheckUserEdits(ctx, dir, dev, time.Now())
				if err != nil {
					errs <- err
					return
				}
				if edits != nil {
					hits++
				} else {
					time.Sleep(5 * time.Millisecond)
				}
				select {
				case <-snapDone:
					if hits > 0 {
						editHits <- hits
						return
					}
				default:
				}
			}
			editHits <- hits
		}(doc)
	}

	snapWG.Wait()
	close(snapDone)
	editWG.Wait()
	close(errs)
	close(tags)
	close(editHits)

	for err := range errs {
		t.Fatal(err)
	}

	var gotTags []string
	for tag := range tags {
		gotTags = append(gotTags, tag)
	}
	slices.Sort(gotTags)
	wantTags := []string{"approval-1", "approval-2", "approval-3", "approval-4"}
	if !slices.Equal(gotTags, wantTags) {
		t.Errorf("concurrent approval tags = %v, want %v", gotTags, wantTags)
	}

	totalHits := 0
	for h := range editHits {
		totalHits += h
	}
	if totalHits == 0 {
		t.Error("expected at least one concurrent CheckUserEdits call to surface edits")
	}

	// Final snapshot ensures every written file is committed and repo passes fsck.
	if _, err := Snapshot(ctx, dir, dev, "final", SnapshotOptions{}); err != nil {
		t.Fatal(err)
	}
	histGit(t, dir, "fsck", "--full")
	files := strings.Split(histGit(t, dir, "ls-tree", "-r", "--name-only", "HEAD"), "\n")
	if wantCount := 2 + snapWorkers*snapIters; len(files) != wantCount {
		t.Errorf("committed %d files, want %d: %v", len(files), wantCount, files)
	}
}

func TestDebugLogging(t *testing.T) {
	testutil.Env(t)
	var buf bytes.Buffer
	orig := gitx.DebugOut
	gitx.DebugOut = &buf
	t.Cleanup(func() { gitx.DebugOut = orig })
	t.Setenv("MH_DEBUG", "1")

	dir := newTaskDir(t)
	writeDoc(t, dir, "task.md", "debug\n")
	if _, err := Snapshot(context.Background(), dir, dev, "debug snap", SnapshotOptions{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "+ git ") {
		t.Errorf("MH_DEBUG=1 produced no git trace: %q", buf.String())
	}
}

// Verify exec.Command("git") is isolated even when GIT_CONFIG_PARAMETERS is set.
func TestStripsAllGitEnvVars(t *testing.T) {
	testutil.Env(t)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "commit.gpgsign")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")

	env := isolatedEnv([]string{"GIT_INDEX_FILE=/tmp/idx"})
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "GIT_") &&
			name != "GIT_CONFIG_NOSYSTEM" &&
			name != "GIT_CONFIG_GLOBAL" &&
			name != "GIT_ATTR_NOSYSTEM" &&
			name != "GIT_TERMINAL_PROMPT" &&
			name != "GIT_INDEX_FILE" {
			t.Errorf("unexpected GIT_* var leaked: %s", kv)
		}
	}
	// Sanity-check real git works with those inherited vars present in process env.
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := newTaskDir(t)
	writeDoc(t, dir, "task.md", "clean\n")
	if _, err := Snapshot(context.Background(), dir, dev, "clean", SnapshotOptions{}); err != nil {
		t.Fatalf("Snapshot with GIT_CONFIG_COUNT: %v", err)
	}
}
