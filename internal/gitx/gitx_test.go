package gitx_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/testutil"
)

var ctx = context.Background()

// setup returns an origin and a main checkout of it.
func setup(t *testing.T) (origin, clone string) {
	t.Helper()
	testutil.Env(t)
	origin = testutil.Origin(t)
	return origin, testutil.Clone(t, origin)
}

func TestErrorIncludesCommandAndStderr(t *testing.T) {
	_, clone := setup(t)
	_, err := gitx.Head(ctx, filepath.Join(clone, "missing"))
	var ge *gitx.Error
	if !errors.As(err, &ge) {
		t.Fatalf("err = %v, want *gitx.Error", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "git -C "+filepath.Join(clone, "missing")+" rev-parse --verify HEAD") {
		t.Errorf("message lacks command line: %q", msg)
	}
	if ge.Stderr == "" || !strings.Contains(msg, strings.TrimSpace(ge.Stderr)) {
		t.Errorf("message lacks stderr %q: %q", ge.Stderr, msg)
	}
	if ge.ExitCode <= 0 {
		t.Errorf("exit code = %d", ge.ExitCode)
	}
}

func TestDebugEcho(t *testing.T) {
	_, clone := setup(t)
	var buf bytes.Buffer
	old := gitx.DebugOut
	gitx.DebugOut = &buf
	t.Cleanup(func() { gitx.DebugOut = old })

	if _, err := gitx.Head(ctx, clone); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Errorf("echoed without MH_DEBUG: %q", buf.String())
	}
	t.Setenv("MH_DEBUG", "1")
	if _, err := gitx.Head(ctx, clone); err != nil {
		t.Fatal(err)
	}
	if want := "+ git -C " + clone + " rev-parse --verify HEAD\n"; buf.String() != want {
		t.Errorf("echo = %q, want %q", buf.String(), want)
	}
}

func TestCommandLineQuoting(t *testing.T) {
	got := gitx.CommandLine("/a b", []string{"commit", "-m", "it's done", "origin/main^{tree}"})
	want := `git -C '/a b' commit -m 'it'\''s done' origin/main^{tree}`
	if got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestRepoDirs(t *testing.T) {
	_, clone := setup(t)
	sub := filepath.Join(clone, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(filepath.Dir(clone), "wt")
	if err := gitx.WorktreeAdd(ctx, clone, wt, "feature", "origin/main", true); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct{ dir, top string }{{clone, clone}, {sub, clone}, {wt, wt}} {
		top, err := gitx.TopLevel(ctx, c.dir)
		if err != nil || top != c.top {
			t.Errorf("TopLevel(%s) = %q, %v; want %q", c.dir, top, err, c.top)
		}
		common, err := gitx.CommonDir(ctx, c.dir)
		if err != nil || common != filepath.Join(clone, ".git") {
			t.Errorf("CommonDir(%s) = %q, %v; want %q", c.dir, common, err, filepath.Join(clone, ".git"))
		}
		if !gitx.IsRepo(ctx, c.dir) {
			t.Errorf("IsRepo(%s) = false", c.dir)
		}
	}
	plain := t.TempDir()
	if gitx.IsRepo(ctx, plain) {
		t.Errorf("IsRepo(%s) = true for a plain folder", plain)
	}
	if gitx.IsRepo(ctx, filepath.Join(plain, "missing")) {
		t.Error("IsRepo = true for a missing folder")
	}
}

func TestDefaultBranch(t *testing.T) {
	origin, clone := setup(t)
	if got := gitx.DefaultBranch(ctx, clone, ""); got != "main" {
		t.Errorf("detected %q, want main", got)
	}
	if got := gitx.DefaultBranch(ctx, clone, "release"); got != "release" {
		t.Errorf("configured value: got %q, want release", got)
	}

	// origin/HEAD pointing elsewhere is detected.
	testutil.Git(t, clone, "push", "--quiet", "origin", "main:trunk")
	testutil.Git(t, origin, "symbolic-ref", "HEAD", "refs/heads/trunk")
	testutil.Git(t, clone, "remote", "set-head", "origin", "--auto")
	if got := gitx.DefaultBranch(ctx, clone, ""); got != "trunk" {
		t.Errorf("detected %q, want trunk", got)
	}

	// A local branch named origin/trunk doesn't confuse detection.
	testutil.Git(t, clone, "branch", "origin/trunk")
	if got := gitx.DefaultBranch(ctx, clone, ""); got != "trunk" {
		t.Errorf("with a local origin/trunk branch: detected %q, want trunk", got)
	}

	// Without origin/HEAD it falls back to main.
	testutil.Git(t, clone, "remote", "set-head", "origin", "--delete")
	if got := gitx.DefaultBranch(ctx, clone, ""); got != "main" {
		t.Errorf("fallback %q, want main", got)
	}
}

func TestFetchAndSync(t *testing.T) {
	origin, clone := setup(t)
	other := testutil.Clone(t, origin)
	testutil.Git(t, clone, "branch", "side", "origin/main")
	head := testutil.Commit(t, other, "new.txt", "new\n", "Upstream change")
	testutil.Git(t, other, "push", "--quiet", "origin", "main", "main:side")

	if err := gitx.Fetch(ctx, clone, "main"); err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, clone, "rev-parse", "origin/main"); got != head {
		t.Errorf("origin/main = %s, want %s", got, head)
	}
	if ahead, behind, err := gitx.AheadBehind(ctx, clone, "HEAD", "origin/main"); err != nil || ahead != 0 || behind != 1 {
		t.Errorf("AheadBehind = %d, %d, %v; want 0, 1", ahead, behind, err)
	}

	if err := gitx.PullFFOnly(ctx, clone, "main"); err != nil {
		t.Fatal(err)
	}
	if got, _ := gitx.Head(ctx, clone); got != head {
		t.Errorf("HEAD after pull = %s, want %s", got, head)
	}
	if err := gitx.FetchIntoBranch(ctx, clone, "side"); err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, clone, "rev-parse", "side"); got != head {
		t.Errorf("side = %s, want %s", got, head)
	}

	// Diverged: pull --ff-only fails.
	testutil.Commit(t, clone, "local.txt", "local\n", "Local change")
	testutil.Commit(t, other, "more.txt", "more\n", "More upstream")
	testutil.Git(t, other, "push", "--quiet", "origin", "main")
	if err := gitx.PullFFOnly(ctx, clone, "main"); err == nil {
		t.Error("PullFFOnly succeeded on diverged branches")
	}

	// A failed fetch is warning-class.
	testutil.Git(t, clone, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
	err := gitx.Fetch(ctx, clone, "main")
	if err == nil || !gitx.IsWarning(err) {
		t.Errorf("Fetch from missing origin = %v, want a warning", err)
	}
	var ge *gitx.Error
	if !errors.As(err, &ge) {
		t.Errorf("fetch warning doesn't wrap *gitx.Error: %v", err)
	}
	if gitx.IsWarning(errors.New("other")) {
		t.Error("IsWarning true for a plain error")
	}
}

func TestBranchState(t *testing.T) {
	_, clone := setup(t)
	if b, err := gitx.CurrentBranch(ctx, clone); err != nil || b != "main" {
		t.Errorf("CurrentBranch = %q, %v", b, err)
	}
	testutil.Git(t, clone, "tag", "main")
	if b, err := gitx.CurrentBranch(ctx, clone); err != nil || b != "main" {
		t.Errorf("CurrentBranch with a tag of the same name = %q, %v", b, err)
	}
	status, err := gitx.StatusPorcelain(ctx, clone)
	if err != nil || status != "" {
		t.Errorf("clean status = %q, %v", status, err)
	}
	if err := os.WriteFile(filepath.Join(clone, "a b.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if status, _ := gitx.StatusPorcelain(ctx, clone); status != "?? a b.txt\x00" {
		t.Errorf("dirty status = %q", status)
	}

	testutil.Commit(t, clone, "c.txt", "c\n", "Local commit")
	if ahead, behind, err := gitx.AheadBehind(ctx, clone, "HEAD", "origin/main"); err != nil || ahead != 1 || behind != 0 {
		t.Errorf("AheadBehind = %d, %d, %v; want 1, 0", ahead, behind, err)
	}

	testutil.Git(t, clone, "checkout", "--quiet", "--detach")
	if b, err := gitx.CurrentBranch(ctx, clone); err != nil || b != "" {
		t.Errorf("detached CurrentBranch = %q, %v", b, err)
	}
}

func TestBranchExists(t *testing.T) {
	_, clone := setup(t)
	testutil.Git(t, clone, "branch", "local-only")
	testutil.Git(t, clone, "push", "--quiet", "origin", "main:remote-only")
	testutil.Git(t, clone, "fetch", "--quiet", "origin")

	for _, c := range []struct {
		name          string
		local, remote bool
	}{
		{"main", true, true},
		{"local-only", true, false},
		{"remote-only", false, true},
		{"nope", false, false},
	} {
		local, remote, err := gitx.BranchExists(ctx, clone, c.name)
		if err != nil || local != c.local || remote != c.remote {
			t.Errorf("BranchExists(%s) = %v, %v, %v; want %v, %v", c.name, local, remote, err, c.local, c.remote)
		}
	}
}

func TestRefConflicts(t *testing.T) {
	_, clone := setup(t)
	testutil.Git(t, clone, "branch", "feat")
	testutil.Git(t, clone, "tag", "feat") // makes %(refname:short) print heads/feat
	testutil.Git(t, clone, "branch", "team/x/y")

	for name, want := range map[string]string{
		"feat/sub":    "feat",
		"team":        "team/x/y",
		"team/x":      "team/x/y",
		"team/x/y/z":  "team/x/y",
		"team/other":  "",
		"feature":     "",
		"fea":         "",
		"teams/x":     "",
		"brand-new/a": "",
	} {
		got, err := gitx.RefConflicts(ctx, clone, name)
		if err != nil || got != want {
			t.Errorf("RefConflicts(%s) = %q, %v; want %q", name, got, err, want)
		}
	}
}

func TestCheckRefFormatBranch(t *testing.T) {
	_, clone := setup(t)
	for _, name := range []string{"fix-foo", "team/fix-foo", "v1.2", "ABC-12-thing"} {
		if err := gitx.CheckRefFormatBranch(ctx, clone, name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	for _, name := range []string{"", "a..b", "a b", "a~b", "-x", "x.lock", "a/", "@{-1}", "x@{u}", "HEAD", "a:b"} {
		if err := gitx.CheckRefFormatBranch(ctx, clone, name); err == nil {
			t.Errorf("%q accepted", name)
		}
	}
	var ge *gitx.Error
	if err := gitx.CheckRefFormatBranch(ctx, filepath.Join(clone, "missing"), "ok"); !errors.As(err, &ge) {
		t.Errorf("missing repo: %v, want a wrapped *gitx.Error", err)
	}
}

func TestBranchOps(t *testing.T) {
	origin, clone := setup(t)
	head := testutil.Git(t, clone, "rev-parse", "HEAD")
	if got, err := gitx.RevParse(ctx, clone, "origin/main"); err != nil || got != head {
		t.Errorf("RevParse(origin/main) = %q, %v; want %s", got, err, head)
	}
	testutil.Git(t, clone, "tag", "-a", "-m", "v1", "v1")
	if got, err := gitx.RevParse(ctx, clone, "v1"); err != nil || got != head {
		t.Errorf("RevParse(annotated tag) = %q, %v; want the commit %s", got, err, head)
	}
	if _, err := gitx.RevParse(ctx, clone, "no-such-ref"); err == nil {
		t.Error("RevParse of a missing ref succeeded")
	}

	testutil.Git(t, clone, "checkout", "--quiet", "-b", "doomed")
	testutil.Commit(t, clone, "d.txt", "d\n", "Unmerged work")
	testutil.Git(t, clone, "checkout", "--quiet", "main")
	if err := gitx.DeleteBranch(ctx, clone, "doomed"); err != nil {
		t.Fatal(err)
	}
	if local, _, _ := gitx.BranchExists(ctx, clone, "doomed"); local {
		t.Error("branch still exists after DeleteBranch")
	}
	if err := gitx.DeleteBranch(ctx, clone, "doomed"); err == nil {
		t.Error("deleting a missing branch succeeded")
	}

	if url, err := gitx.RemoteURL(ctx, clone, "origin"); err != nil || url != origin {
		t.Errorf("RemoteURL = %q, %v; want %s", url, err, origin)
	}
	if _, err := gitx.RemoteURL(ctx, clone, "upstream"); err == nil {
		t.Error("RemoteURL of a missing remote succeeded")
	}

	dir := filepath.Join(t.TempDir(), "not", "yet", "cloned")
	if err := gitx.Clone(ctx, origin, dir); err != nil {
		t.Fatal(err)
	}
	if got := gitx.DefaultBranch(ctx, dir, ""); got != "main" {
		t.Errorf("cloned default branch = %q", got)
	}
	if err := gitx.Clone(ctx, origin, dir); err == nil {
		t.Error("cloning into an existing folder succeeded")
	}
	rel := t.TempDir()
	t.Chdir(rel)
	if err := gitx.Clone(ctx, origin, filepath.Join("a", "b")); err != nil {
		t.Fatal(err)
	}
	if !gitx.IsRepo(ctx, filepath.Join(rel, "a", "b")) {
		t.Error("relative clone not at a/b")
	}
}

func TestIsAncestor(t *testing.T) {
	_, clone := setup(t)
	base := testutil.Git(t, clone, "rev-parse", "HEAD")
	tip := testutil.Commit(t, clone, "x.txt", "x\n", "X")
	if ok, err := gitx.IsAncestor(ctx, clone, base, tip); err != nil || !ok {
		t.Errorf("IsAncestor(base, tip) = %v, %v", ok, err)
	}
	if ok, err := gitx.IsAncestor(ctx, clone, tip, base); err != nil || ok {
		t.Errorf("IsAncestor(tip, base) = %v, %v", ok, err)
	}
	if _, err := gitx.IsAncestor(ctx, clone, "no-such-ref", base); err == nil {
		t.Error("IsAncestor with a bad ref returned no error")
	}
}

func TestCommitExists(t *testing.T) {
	_, clone := setup(t)
	for id, want := range map[string]bool{testutil.Git(t, clone, "rev-parse", "HEAD"): true, strings.Repeat("ab", 20): false} {
		if ok, err := gitx.CommitExists(ctx, clone, id); err != nil || ok != want {
			t.Errorf("CommitExists(%s) = %v, %v", id, ok, err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := gitx.CommitExists(cancelled, clone, "HEAD"); err == nil {
		t.Error("no error when git didn't run")
	}
}

func TestMergeBase(t *testing.T) {
	_, clone := setup(t)
	base := testutil.Git(t, clone, "rev-parse", "HEAD")
	testutil.Commit(t, clone, "x.txt", "x\n", "X")
	testutil.Git(t, clone, "checkout", "--quiet", "-b", "side", base)
	testutil.Commit(t, clone, "y.txt", "y\n", "Y")
	if got, err := gitx.MergeBase(ctx, clone, "main", "side"); err != nil || got != base {
		t.Errorf("MergeBase = %q, %v; want %s", got, err, base)
	}
	testutil.Git(t, clone, "checkout", "--quiet", "--orphan", "root")
	testutil.Git(t, clone, "commit", "--quiet", "-m", "Unrelated root")
	if got, err := gitx.MergeBase(ctx, clone, "main", "root"); err != nil || got != "" {
		t.Errorf("unrelated history: %q, %v", got, err)
	}
	if _, err := gitx.MergeBase(ctx, clone, "main", "no-such-ref"); err == nil {
		t.Error("a bad ref returned no error")
	}
}

func TestDiffIgnoresConfig(t *testing.T) {
	_, clone := setup(t)
	testutil.Commit(t, clone, ".gitattributes", "*.txt diff=custom\n", "Attributes")
	from := testutil.Git(t, clone, "rev-parse", "HEAD")
	testutil.Git(t, clone, "mv", "README.md", "moved.md")
	testutil.Commit(t, clone, "file.txt", "ONE\ntwo\nTHREE\n", "Edit and rename")
	to := testutil.Commit(t, clone, "a.bin", "\x00\x01", "Binary")

	want, err := gitx.Diff(ctx, clone, from, to)
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"@@ -1 +1 @@\n-one\n+ONE\n@@ -3 +3 @@", "deleted file mode", "GIT binary patch"} {
		if !strings.Contains(want, sub) {
			t.Errorf("no %q in:\n%s", sub, want)
		}
	}
	for _, kv := range []string{"diff.context=5", "diff.interHunkContext=5", "diff.renames=copies", "diff.external=false", "diff.custom.command=false",
		"diff.custom.textconv=false", "color.ui=always", "diff.relative=true", "diff.submodule=log", "diff.ignoreSubmodules=all"} {
		k, v, _ := strings.Cut(kv, "=")
		testutil.Git(t, clone, "config", k, v)
	}
	if got, err := gitx.Diff(ctx, clone, from, to); err != nil || got != want {
		t.Errorf("with other config: %v\n%s\nwant:\n%s", err, got, want)
	}
}

func TestNumStat(t *testing.T) {
	_, clone := setup(t)
	from := testutil.Git(t, clone, "rev-parse", "HEAD")
	testutil.Git(t, clone, "mv", "README.md", "a\tb é.md")
	testutil.Commit(t, clone, "file.txt", "ONE\ntwo\n", "Edit and rename")
	to := testutil.Commit(t, clone, "a.bin", "\x00\x01", "Binary")
	testutil.Git(t, clone, "config", "diff.renames", "copies")

	n := func(i int) *int { return &i }
	want := []gitx.FileStat{{Path: "README.md", Added: n(0), Deleted: n(1)}, {Path: "a\tb é.md", Added: n(1), Deleted: n(0)},
		{Path: "a.bin"}, {Path: "file.txt", Added: n(1), Deleted: n(2)}}
	if got, err := gitx.NumStat(ctx, clone, from, to); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("NumStat = %+v, %v", got, err)
	}
	if got, err := gitx.NumStat(ctx, clone, to, to); err != nil || len(got) != 0 {
		t.Errorf("without changes: %+v, %v", got, err)
	}
}

func TestLog(t *testing.T) {
	_, clone := setup(t)
	from := testutil.Git(t, clone, "rev-parse", "HEAD")
	one := testutil.Commit(t, clone, "one.txt", "1\n", "One\n\nWith a body.\n\n- and a list")
	testutil.Git(t, clone, "checkout", "--quiet", "-b", "side")
	two := testutil.Commit(t, clone, "two.txt", "2\n", "Two")
	testutil.Git(t, clone, "checkout", "--quiet", "main")
	testutil.Git(t, clone, "merge", "--quiet", "--no-ff", "-m", "Merge side", "side")
	testutil.Git(t, clone, "commit", "--quiet", "--allow-empty", "--allow-empty-message", "-m", "")
	testutil.Git(t, clone, "config", "log.showSignature", "true")
	merge, last := testutil.Git(t, clone, "rev-parse", "HEAD~1"), testutil.Git(t, clone, "rev-parse", "HEAD")

	want := []gitx.Commit{
		{SHA: one, Parents: []string{from}, Message: "One\n\nWith a body.\n\n- and a list"},
		{SHA: two, Parents: []string{one}, Message: "Two"},
		{SHA: merge, Parents: []string{one, two}, Message: "Merge side"},
		{SHA: last, Parents: []string{merge}},
	}
	if got, err := gitx.Log(ctx, clone, from, last); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Log = %+v, %v; want %+v", got, err, want)
	}
	if got, err := gitx.Log(ctx, clone, last, last); err != nil || len(got) != 0 {
		t.Errorf("without commits: %+v, %v", got, err)
	}
}

// landing sets up a branch with two commits off origin/main, plus an
// unrelated upstream commit on origin/main, and returns the clone.
func landing(t *testing.T) string {
	t.Helper()
	origin, clone := setup(t)
	testutil.Git(t, clone, "checkout", "--quiet", "-b", "feature", "origin/main")
	testutil.Commit(t, clone, "feature.txt", "one\n", "Feature part 1")
	testutil.Commit(t, clone, "feature.txt", "one\ntwo\n", "Feature part 2")

	other := testutil.Clone(t, origin)
	testutil.Commit(t, other, "unrelated.txt", "u\n", "Unrelated upstream")
	testutil.Git(t, other, "push", "--quiet", "origin", "main")
	testutil.Git(t, clone, "fetch", "--quiet", "origin")
	return clone
}

func pushMain(t *testing.T, clone string) {
	t.Helper()
	testutil.Git(t, clone, "push", "--quiet", "origin", "HEAD:main")
	testutil.Git(t, clone, "fetch", "--quiet", "origin")
	testutil.Git(t, clone, "checkout", "--quiet", "feature")
}

func contained(t *testing.T, clone string) bool {
	t.Helper()
	ok, err := gitx.ContainedIn(ctx, clone, "feature", "origin/main")
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestContainedInUnmerged(t *testing.T) {
	clone := landing(t)
	if contained(t, clone) {
		t.Error("unmerged branch reported contained")
	}
}

func TestContainedInSquash(t *testing.T) {
	clone := landing(t)
	testutil.Git(t, clone, "checkout", "--quiet", "--detach", "origin/main")
	testutil.Git(t, clone, "merge", "--quiet", "--squash", "feature")
	testutil.Git(t, clone, "commit", "--quiet", "-m", "Feature (squashed)")
	pushMain(t, clone)

	if ok, _ := gitx.IsAncestor(ctx, clone, "feature", "origin/main"); ok {
		t.Fatal("test setup: squash left feature an ancestor")
	}
	if !contained(t, clone) {
		t.Error("squash-landed branch not contained")
	}
}

func TestContainedInRebase(t *testing.T) {
	clone := landing(t)
	testutil.Git(t, clone, "checkout", "--quiet", "--detach", "origin/main")
	testutil.Git(t, clone, "cherry-pick", "origin/main..feature")
	pushMain(t, clone)

	if ok, _ := gitx.IsAncestor(ctx, clone, "feature", "origin/main"); ok {
		t.Fatal("test setup: rebase left feature an ancestor")
	}
	if !contained(t, clone) {
		t.Error("rebase-landed branch not contained")
	}
}

func TestContainedInMerged(t *testing.T) {
	clone := landing(t)
	testutil.Git(t, clone, "checkout", "--quiet", "--detach", "origin/main")
	testutil.Git(t, clone, "merge", "--quiet", "--no-ff", "-m", "Merge feature", "feature")
	pushMain(t, clone)
	if !contained(t, clone) {
		t.Error("merged branch not contained")
	}
}

func TestContainedInPartial(t *testing.T) {
	clone := landing(t)
	testutil.Git(t, clone, "checkout", "--quiet", "--detach", "origin/main")
	testutil.Git(t, clone, "cherry-pick", "feature~1")
	pushMain(t, clone)
	if contained(t, clone) {
		t.Error("half-landed branch reported contained")
	}
}

func TestContainedInConflict(t *testing.T) {
	origin, clone := setup(t)
	testutil.Git(t, clone, "checkout", "--quiet", "-b", "feature", "origin/main")
	testutil.Commit(t, clone, "file.txt", "one\nTWO-feature\nthree\n", "Feature edit")
	other := testutil.Clone(t, origin)
	testutil.Commit(t, other, "file.txt", "one\nTWO-upstream\nthree\n", "Upstream edit")
	testutil.Git(t, other, "push", "--quiet", "origin", "main")
	testutil.Git(t, clone, "fetch", "--quiet", "origin")

	if contained(t, clone) {
		t.Error("conflicting branch reported contained")
	}
}

func TestContainedInUnrelated(t *testing.T) {
	_, clone := setup(t)
	testutil.Git(t, clone, "checkout", "--quiet", "--orphan", "feature")
	testutil.Git(t, clone, "rm", "--quiet", "-r", "--cached", ".")
	testutil.Commit(t, clone, "own.txt", "own\n", "Unrelated root")
	if contained(t, clone) {
		t.Error("unrelated branch reported contained")
	}
}

func TestContainedInBadRef(t *testing.T) {
	_, clone := setup(t)
	if _, err := gitx.ContainedIn(ctx, clone, "no-such-branch", "origin/main"); err == nil {
		t.Error("missing branch returned no error")
	}
}

func TestWorktrees(t *testing.T) {
	_, clone := setup(t)
	parent := filepath.Dir(clone)
	created := filepath.Join(parent, "created")
	reused := filepath.Join(parent, "reused")
	testutil.Git(t, clone, "branch", "existing", "origin/main")

	if err := gitx.WorktreeAdd(ctx, clone, created, "new-branch", "origin/main", true); err != nil {
		t.Fatal(err)
	}
	if err := gitx.WorktreeAdd(ctx, clone, reused, "existing", "", false); err != nil {
		t.Fatal(err)
	}
	if up, err := gitx.CurrentBranch(ctx, created); err != nil || up != "new-branch" {
		t.Errorf("created worktree branch = %q, %v", up, err)
	}
	if out, err := exec.Command("git", "-C", clone, "config", "--get-regexp", `^branch\.new-branch\.`).Output(); err == nil {
		t.Errorf("new branch tracks upstream: %q", out)
	}
	if err := gitx.WorktreeAdd(ctx, clone, filepath.Join(parent, "dup"), "existing", "", false); err == nil {
		t.Error("checking out a branch twice succeeded")
	}

	// A branch only on origin isn't guessed; it's reused by creating it from origin/<b>.
	testutil.Git(t, clone, "push", "--quiet", "origin", "main:remote-only")
	testutil.Git(t, clone, "fetch", "--quiet", "origin")
	remoteOnly := filepath.Join(parent, "remote-only")
	if err := gitx.WorktreeAdd(ctx, clone, remoteOnly, "remote-only", "", false); err == nil {
		t.Error("create=false guessed a remote branch")
	}
	if err := gitx.WorktreeAdd(ctx, clone, remoteOnly, "remote-only", "origin/remote-only", true); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", clone, "config", "--get-regexp", `^branch\.remote-only\.`).Output(); err == nil {
		t.Errorf("reused remote branch tracks upstream: %q", out)
	}
	if err := gitx.WorktreeRemove(ctx, clone, remoteOnly, false); err != nil {
		t.Fatal(err)
	}

	list, err := gitx.WorktreeList(ctx, clone)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, w := range list {
		got[w.Path] = w.Branch
		if w.Head == "" {
			t.Errorf("%s: empty HEAD", w.Path)
		}
	}
	want := map[string]string{clone: "main", created: "new-branch", reused: "existing"}
	if len(got) != len(want) || list[0].Path != clone {
		t.Errorf("WorktreeList = %+v", list)
	}
	for p, b := range want {
		if got[p] != b {
			t.Errorf("worktree %s branch = %q, want %q", p, got[p], b)
		}
	}

	// Dirty worktrees need force.
	if err := os.WriteFile(filepath.Join(created, "dirty.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := gitx.WorktreeRemove(ctx, clone, created, false); err == nil {
		t.Error("removing a dirty worktree without force succeeded")
	}
	testutil.Git(t, clone, "worktree", "lock", created)
	if err := gitx.WorktreeRemove(ctx, clone, created, true); err != nil {
		t.Errorf("forced remove of a dirty, locked worktree: %v", err)
	}
	if _, err := os.Stat(created); !os.IsNotExist(err) {
		t.Errorf("worktree folder still there: %v", err)
	}

	// Prune drops worktrees whose folders vanished.
	if err := os.RemoveAll(reused); err != nil {
		t.Fatal(err)
	}
	if list, _ := gitx.WorktreeList(ctx, clone); len(list) != 2 || !list[1].Prunable {
		t.Errorf("before prune: %+v", list)
	}
	if err := gitx.WorktreePrune(ctx, clone); err != nil {
		t.Fatal(err)
	}
	if list, _ := gitx.WorktreeList(ctx, clone); len(list) != 1 {
		t.Errorf("after prune: %+v", list)
	}
}
