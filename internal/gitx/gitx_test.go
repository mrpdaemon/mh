package gitx_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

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
	got := gitx.CommandLine("/a b", []string{"commit", "-m", "it's done", "a^", "b~1", "{c,d}", "=e"})
	want := `git -C '/a b' commit -m 'it'\''s done' a^ 'b~1' '{c,d}' '=e'`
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

func TestTopLevelAndCommonDir(t *testing.T) {
	_, clone := setup(t)
	root := filepath.Dir(clone)
	wt, newline := filepath.Join(root, "wt"), filepath.Join(root, "new\nline")
	for branch, dir := range map[string]string{"a": wt, "b": newline} {
		if err := gitx.WorktreeAdd(ctx, clone, dir, branch, "origin/main", true); err != nil {
			t.Fatal(err)
		}
	}
	for dir, want := range map[string]string{clone: filepath.Join(clone, ".git"), wt: filepath.Join(clone, ".git"), newline: ""} {
		if top, common, err := gitx.TopLevelAndCommonDir(ctx, dir); err != nil || top != dir || common != want {
			t.Errorf("%q: %q, %q, %v; want the common dir %q", dir, top, common, err, want)
		}
	}
	for _, dir := range []string{t.TempDir(), filepath.Join(clone, ".git")} {
		_, want := gitx.TopLevel(ctx, dir)
		if top, common, err := gitx.TopLevelAndCommonDir(ctx, dir); err == nil || err.Error() != want.Error() || top != "" || common != "" {
			t.Errorf("%s: %q, %q, %v; want the error of TopLevel: %v", dir, top, common, err, want)
		}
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

	if got, ok := gitx.OriginHead(ctx, clone); got != "trunk" || !ok {
		t.Errorf("OriginHead = %q, %v", got, ok)
	}

	// Without origin/HEAD it falls back to main.
	testutil.Git(t, clone, "remote", "set-head", "origin", "--delete")
	if got, ok := gitx.OriginHead(ctx, clone); ok {
		t.Errorf("OriginHead = %q without one", got)
	}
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

func TestSwitch(t *testing.T) {
	_, clone := setup(t)
	wt := filepath.Join(filepath.Dir(clone), "wt")
	testutil.Git(t, clone, "worktree", "add", "--quiet", "-b", "low", wt, "main")
	if dir, err := gitx.GitDir(ctx, wt); err != nil || dir != filepath.Join(clone, ".git", "worktrees", "wt") {
		t.Errorf("GitDir = %q, %v", dir, err)
	}
	on := func(want string) {
		t.Helper()
		if got, err := gitx.CurrentBranch(ctx, wt); err != nil || got != want {
			t.Errorf("on %q, %v; want %s", got, err, want)
		}
	}
	if err := gitx.SwitchCreate(ctx, wt, "top", "origin/main"); err != nil {
		t.Fatal(err)
	}
	on("top")
	if cfg := testutil.Git(t, clone, "config", "--list"); strings.Contains(cfg, "branch.top.") {
		t.Errorf("top tracks its base:\n%s", cfg)
	}
	if err := gitx.Switch(ctx, wt, "low"); err != nil {
		t.Fatal(err)
	}
	on("low")

	testutil.Git(t, clone, "push", "--quiet", "origin", "main:remote")
	for _, branch := range []string{"main", "remote", "none"} { // in use, only on origin, missing
		if err := gitx.Switch(ctx, wt, branch); err == nil {
			t.Errorf("switched to %s", branch)
		}
	}
	if err := gitx.SwitchCreate(ctx, wt, "top", "main"); err == nil {
		t.Error("created an existing branch")
	}
	if err := os.WriteFile(filepath.Join(wt, "file.txt"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := gitx.SwitchCreate(ctx, wt, "blocked", "main~1"); err == nil {
		t.Error("switched over an uncommitted change")
	}
	if local, _, _ := gitx.BranchExists(ctx, clone, "blocked"); local {
		t.Error("a failed switch left its branch")
	}
	on("low")
}

func TestOperation(t *testing.T) {
	_, clone := setup(t)
	wt := filepath.Join(filepath.Dir(clone), "wt")
	testutil.Git(t, clone, "worktree", "add", "--quiet", "-b", "top", wt, "main")
	testutil.Commit(t, wt, "a.txt", "a\n", "A")
	testutil.Commit(t, wt, "b.txt", "b\n", "B")
	testutil.Git(t, wt, "format-patch", "--quiet", "-1", "HEAD~1", "--output", filepath.Join(filepath.Dir(clone), "a.patch"))
	testutil.Commit(t, clone, "a.txt", "other\n", "Conflict")
	gitDir, err := gitx.GitDir(ctx, wt)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		if got, err := gitx.Operation(gitDir); err != nil || got != want {
			t.Errorf("Operation = %q, %v; want %q", got, err, want)
		}
	}
	conflict := func(args ...string) {
		t.Helper()
		if err := exec.Command("git", append([]string{"-C", wt}, args...)...).Run(); err == nil {
			t.Fatalf("git %v has no conflict", args)
		}
	}
	check("")
	for _, detached := range []bool{false, true} {
		if detached {
			testutil.Git(t, wt, "switch", "--quiet", "--detach")
		}
		for _, how := range []string{"--merge", "--apply"} {
			conflict("rebase", "--quiet", how, "main")
			check("rebase")
			testutil.Git(t, wt, "rebase", "--abort")
		}
		testutil.Git(t, wt, "bisect", "start", "HEAD", "HEAD~2")
		check("bisect")
		testutil.Git(t, wt, "bisect", "reset")
		conflict("merge", "--quiet", "main")
		check("merge")
		testutil.Git(t, wt, "merge", "--abort")
		check("")
	}
	conflict("revert", "--no-edit", "main") // which isn't in the branch
	check("revert")
	testutil.Git(t, wt, "revert", "--abort")

	testutil.Git(t, wt, "switch", "--quiet", "--create", "other", "main")
	conflict("am", "--quiet", filepath.Join(filepath.Dir(clone), "a.patch"))
	check("am")
	testutil.Git(t, wt, "am", "--abort")
	conflict("cherry-pick", "top~1", "top")
	check("cherry-pick")
	testutil.Commit(t, wt, "a.txt", "both\n", "Resolved")
	check("cherry-pick or revert")
	testutil.Git(t, wt, "cherry-pick", "--abort")
	check("")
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

func TestReflog(t *testing.T) {
	_, clone := setup(t)
	base := testutil.Git(t, clone, "rev-parse", "HEAD")
	testutil.Git(t, clone, "checkout", "--quiet", "-b", "work")
	testutil.Git(t, clone, "tag", "work", base+"~1")
	dropped := testutil.Commit(t, clone, "x.txt", "x\n", "X")
	testutil.Git(t, clone, "reset", "--quiet", "--hard", base)
	tip := testutil.Commit(t, clone, "y.txt", "y\n", "Ý: y")
	// Nothing here may change the output.
	for _, kv := range [][2]string{{"log.showSignature", "true"}, {"log.decorate", "full"}, {"log.date", "iso"}, {"format.pretty", "raw"},
		{"color.ui", "always"}, {"i18n.logOutputEncoding", "UTF-16"}} {
		testutil.Git(t, clone, "config", kv[0], kv[1])
	}
	want := []gitx.ReflogEntry{{SHA: tip, Message: "commit: Ý: y"}, {SHA: base, Message: "reset: moving to " + base},
		{SHA: dropped, Message: "commit: X"}, {SHA: base, Message: "branch: Created from HEAD"}}
	if got, err := gitx.Reflog(ctx, clone, "work"); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Reflog = %q, %v; want %q", got, err, want)
	}
	if got, err := gitx.Reflog(ctx, clone, "none"); err != nil || got != nil {
		t.Errorf("without the branch: %q, %v", got, err)
	}
	if err := os.Remove(filepath.Join(clone, ".git", "logs", "refs", "heads", "work")); err != nil {
		t.Fatal(err)
	}
	if got, err := gitx.Reflog(ctx, clone, "work"); err != nil || len(got) != 0 {
		t.Errorf("without a reflog: %q, %v", got, err)
	}
	if _, err := gitx.Reflog(ctx, t.TempDir(), "work"); err == nil {
		t.Error("no error outside a repo")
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

func TestBeforeMerge(t *testing.T) {
	ctx := context.Background()
	_, clone := setup(t)
	commit := func(msg string) string { return testutil.Commit(t, clone, msg+".txt", msg+"\n", msg) }
	merge := func(branch string) string {
		testutil.Git(t, clone, "merge", "--quiet", "--no-ff", "-m", "Merge", branch)
		return testutil.Git(t, clone, "rev-parse", "HEAD")
	}
	check := func(what, id, want string) {
		t.Helper()
		if got, err := gitx.BeforeMerge(ctx, clone, id, "main"); err != nil || got != want {
			t.Errorf("%s: %q, %v, want %q", what, got, err, want)
		}
	}
	testutil.Git(t, clone, "switch", "--quiet", "-c", "lower")
	commit("lower")
	testutil.Git(t, clone, "switch", "--quiet", "-c", "upper")
	upper := commit("upper")
	testutil.Git(t, clone, "switch", "--quiet", "main")
	before := commit("before")
	check("not merged", upper, "")

	// Into main through another branch.
	testutil.Git(t, clone, "switch", "--quiet", "lower")
	merge("upper")
	testutil.Git(t, clone, "switch", "--quiet", "main")
	top := merge("lower")
	check("merged", upper, before)
	check("its newest commit", top, "")
	next := commit("next")
	check("merged, with more on top", upper, before)
	commit("last")
	check("moved forward", next, next)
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
	testutil.Git(t, clone, "config", "status.showUntrackedFiles", "no")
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

func TestMoveBranch(t *testing.T) {
	_, clone := setup(t)
	base := testutil.Git(t, clone, "rev-parse", "main")
	testutil.Git(t, clone, "branch", "side")
	next := testutil.Commit(t, clone, "x.txt", "x\n", "X")
	at := func(want string) {
		t.Helper()
		if got := testutil.Git(t, clone, "rev-parse", "side"); got != want {
			t.Errorf("side is at %s, want %s", got, want)
		}
	}
	if err := gitx.MoveBranch(ctx, clone, "side", next, next, "moving"); err == nil {
		t.Error("moved a branch that's somewhere else")
	}
	at(base)
	if err := gitx.MoveBranch(ctx, clone, "side", base, next, "moving"); err != nil {
		t.Fatal(err)
	}
	at(next)
	if log, err := gitx.Reflog(ctx, clone, "side"); err != nil || len(log) != 2 || log[0] != (gitx.ReflogEntry{SHA: next, Message: "moving"}) {
		t.Errorf("reflog %q, %v", log, err)
	}

	path := filepath.Join(clone, "x.txt")
	if err := os.WriteFile(path, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := gitx.ResetKeep(ctx, clone, base); err == nil || !strings.Contains(err.Error(), "x.txt") {
		t.Errorf("reset over an uncommitted change: %v", err)
	}
	if text, _ := os.ReadFile(path); string(text) != "mine\n" || testutil.Git(t, clone, "rev-parse", "main") != next {
		t.Errorf("a failed reset left %q", text)
	}
	testutil.Git(t, clone, "checkout", "--quiet", "--", "x.txt")
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if testutil.Git(t, clone, "diff-files", "--name-only") != "x.txt" {
		t.Fatal("the index has the new time already")
	}
	lock := filepath.Join(clone, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := gitx.ResetKeep(ctx, clone, base); err == nil || !strings.Contains(err.Error(), lock) {
		t.Errorf("a locked index: %v", err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := gitx.ResetKeep(ctx, clone, base); err != nil {
		t.Fatalf("a touched file: %v", err)
	}
	if _, err := os.Stat(path); err == nil || testutil.Git(t, clone, "rev-parse", "main") != base {
		t.Error("the reset didn't move the branch with its files")
	}
}

func TestRemoteTip(t *testing.T) {
	_, clone := setup(t)
	head := testutil.Git(t, clone, "rev-parse", "HEAD")
	testutil.Git(t, clone, "tag", "-a", "-m", "x", "annotated")
	for name, id := range map[string]string{"remote": "HEAD", "both": "HEAD", "local-missing": "HEAD", "local-garbage": "HEAD",
		"dir/below": "HEAD", "tag": "annotated", "tree": "HEAD^{tree}"} {
		testutil.Git(t, clone, "update-ref", "refs/remotes/origin/"+name, testutil.Git(t, clone, "rev-parse", id))
	}
	testutil.Git(t, clone, "branch", "both")
	testutil.Git(t, clone, "branch", "local")
	// git finds this one for a ref that doesn't exist.
	testutil.Git(t, clone, "update-ref", "refs/heads/refs/remotes/origin/nested", "HEAD")
	missing := strings.Repeat("1", 40)
	for ref, content := range map[string]string{"heads/local-missing": missing, "heads/local-garbage": "x", "remotes/origin/missing": missing,
		"remotes/origin/garbage": "x", "remotes/origin/dangling": "ref: refs/remotes/origin/nowhere"} {
		if err := os.WriteFile(filepath.Join(clone, ".git", "refs", filepath.FromSlash(ref)), []byte(content+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	for name, want := range map[string]struct{ tip, err string }{
		"remote": {tip: head}, "both": {tip: head}, "tag": {tip: head}, "local-garbage": {tip: head},
		"local": {}, "none": {}, "dir": {}, "nested": {}, "garbage": {}, "dangling": {},
		"local-missing": {err: "show-ref --verify --quiet refs/heads/local-missing: "},
		"missing":       {err: "show-ref --verify --quiet refs/remotes/origin/missing: "},
		"tree":          {err: "rev-parse --verify --end-of-options 'refs/remotes/origin/tree^{commit}': "},
	} {
		tip, err := gitx.RemoteTip(ctx, clone, name)
		if tip != want.tip || (err == nil) != (want.err == "") || err != nil && !strings.Contains(err.Error(), want.err) {
			t.Errorf("%s: %q, %v; want %q and the error %q", name, tip, err, want.tip, want.err)
		}
	}
	if _, err := gitx.RemoteReflog(ctx, clone, "missing"); err == nil || !strings.Contains(err.Error(), "show-ref") {
		t.Errorf("the reflog of a broken ref: %v", err)
	}
	if _, err := gitx.RemoteTip(ctx, t.TempDir(), "remote"); err == nil || !strings.Contains(err.Error(), "show-ref") {
		t.Errorf("outside a repo: %v", err)
	}
}

func TestRefreshIndex(t *testing.T) {
	_, clone := setup(t)
	path := filepath.Join(clone, "file.txt")
	// stale is whether the index has another time for the file than the file itself.
	stale := func() bool { return testutil.Git(t, clone, "diff-files", "--name-only") != "" }
	touch := func() {
		t.Helper()
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
		if !stale() {
			t.Fatal("the index has the new time already")
		}
	}
	if err := gitx.RefreshIndex(ctx, clone); err != nil {
		t.Errorf("nothing new: %v", err)
	}
	touch()
	lock := filepath.Join(clone, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := gitx.RefreshIndex(ctx, clone); err == nil || !strings.Contains(err.Error(), lock) {
		t.Errorf("a locked index: %v", err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := gitx.RefreshIndex(ctx, clone); err != nil || stale() {
		t.Errorf("a touched file: %v, stale %v", err, stale())
	}
	if err := os.WriteFile(path, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := gitx.RefreshIndex(ctx, clone); err == nil || !strings.Contains(err.Error(), "file.txt") {
		t.Errorf("a changed file: %v", err)
	}
	testutil.Commit(t, clone, ".gitattributes", "!foo text\n", "Attributes")
	if err := gitx.RefreshIndex(ctx, clone); err == nil || !strings.Contains(err.Error(), "warning: ") || !strings.Contains(err.Error(), "file.txt") {
		t.Errorf("a changed file and a warning: %v", err)
	}
}

// GitHub replaces a branch that was pushed from here.
func TestRemoteReflog(t *testing.T) {
	origin, clone := setup(t)
	old := testutil.Commit(t, clone, "x.txt", "x\n", "X")
	testutil.Git(t, clone, "push", "--quiet", "origin", "HEAD:refs/heads/a", "HEAD:refs/heads/b")
	other := testutil.Clone(t, origin)
	testutil.Git(t, other, "commit", "--quiet", "--allow-empty", "-m", "Other")
	testutil.Git(t, other, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/a", "HEAD:refs/heads/b")
	testutil.Git(t, clone, "config", "fetch.prune", "true")
	testutil.Git(t, clone, "update-ref", "refs/remotes/origin/gone", old)

	if err := gitx.FetchBranches(ctx, clone, "a"); err != nil {
		t.Fatal(err)
	}
	log, err := gitx.RemoteReflog(ctx, clone, "a")
	if head := testutil.Git(t, other, "rev-parse", "HEAD"); err != nil || len(log) != 2 || log[0].SHA != head || log[1].SHA != old {
		t.Errorf("a: %q, %v", log, err)
	}
	if log, err := gitx.RemoteReflog(ctx, clone, "b"); err != nil || len(log) != 1 || log[0].SHA != old {
		t.Errorf("b was fetched too: %q, %v", log, err)
	}
	if _, remote, _ := gitx.BranchExists(ctx, clone, "gone"); !remote {
		t.Error("the fetch pruned")
	}
	if log, err := gitx.RemoteReflog(ctx, clone, "none"); err != nil || log != nil {
		t.Errorf("none: %q, %v", log, err)
	}
	if err := gitx.FetchBranches(ctx, clone, "a", "none"); !gitx.IsWarning(err) {
		t.Errorf("a branch that's gone: %v", err)
	}
}

func TestFetchAll(t *testing.T) {
	origin, clone := setup(t)
	testutil.Git(t, clone, "push", "--quiet", "origin", "main:gone", "main:theirs")
	testutil.Git(t, origin, "update-ref", "-d", "refs/heads/gone")
	other := testutil.Clone(t, origin)
	theirs := testutil.Commit(t, other, "theirs.txt", "x\n", "Theirs")
	testutil.Git(t, other, "push", "--quiet", "origin", "HEAD:theirs", "HEAD:refs/tags/v1")
	// Config that would prune, or fetch into local branches or tags.
	testutil.Git(t, clone, "config", "fetch.prune", "true")
	testutil.Git(t, clone, "config", "remote.origin.tagOpt", "--tags")
	testutil.Git(t, clone, "config", "remote.origin.fetch", "+refs/heads/*:refs/heads/copy/*")

	local := testutil.Git(t, clone, "for-each-ref", "refs/heads", "refs/tags")
	if err := gitx.FetchAll(ctx, clone); err != nil {
		t.Fatal(err)
	}
	if now := testutil.Git(t, clone, "for-each-ref", "refs/heads", "refs/tags"); now != local {
		t.Errorf("local refs were\n%s\nand are\n%s", local, now)
	}
	if got := testutil.Git(t, clone, "rev-parse", "refs/remotes/origin/theirs"); got != theirs {
		t.Errorf("origin/theirs is at %s, want %s", got, theirs)
	}
	if _, stale, err := gitx.BranchExists(ctx, clone, "gone"); err != nil || !stale {
		t.Errorf("origin/gone: %v, %v", stale, err)
	}
	if _, err := os.Stat(filepath.Join(clone, ".git", "FETCH_HEAD")); !os.IsNotExist(err) {
		t.Errorf("FETCH_HEAD: %v", err)
	}

	heads, err := gitx.RemoteHeads(ctx, clone)
	if want := map[string]bool{"main": true, "theirs": true}; err != nil || !reflect.DeepEqual(heads, want) {
		t.Errorf("RemoteHeads = %v, %v; want %v", heads, err, want)
	}
	testutil.Git(t, clone, "remote", "set-url", "origin", origin+"-gone")
	if err := gitx.FetchAll(ctx, clone); !gitx.IsWarning(err) {
		t.Errorf("FetchAll without a remote: %v", err)
	}
	if heads, err := gitx.RemoteHeads(ctx, clone); !gitx.IsWarning(err) || heads != nil {
		t.Errorf("RemoteHeads without a remote: %v, %v", heads, err)
	}
}

func TestFetchCommit(t *testing.T) {
	origin, clone := setup(t)
	other := testutil.Clone(t, origin)
	replaced := testutil.Commit(t, other, "a.txt", "a\n", "A")
	testutil.Git(t, other, "push", "--quiet", "origin", "HEAD:work")
	testutil.Git(t, other, "commit", "--quiet", "--amend", "-m", "B")
	head := testutil.Git(t, other, "rev-parse", "HEAD")
	testutil.Git(t, other, "push", "--quiet", "--force", "origin", "HEAD:work", "HEAD:refs/pull/1/head", "HEAD:refs/tags/v1")
	testutil.Git(t, clone, "config", "remote.origin.tagOpt", "--tags")

	refs := testutil.Git(t, clone, "for-each-ref")
	for ref, id := range map[string]string{replaced: replaced, "refs/pull/1/head": head} {
		if ok, err := gitx.CommitExists(ctx, clone, id); err != nil || ok {
			t.Fatalf("test setup: %s before the fetch: %v, %v", id, ok, err)
		}
		if err := gitx.FetchCommit(ctx, clone, "origin", ref); err != nil {
			t.Fatal(err)
		}
		if ok, err := gitx.CommitExists(ctx, clone, id); err != nil || !ok {
			t.Errorf("%s after fetching %s: %v, %v", id, ref, ok, err)
		}
	}
	if now := testutil.Git(t, clone, "for-each-ref"); now != refs {
		t.Errorf("refs were\n%s\nand are\n%s", refs, now)
	}
	if _, err := os.Stat(filepath.Join(clone, ".git", "FETCH_HEAD")); !os.IsNotExist(err) {
		t.Errorf("FETCH_HEAD: %v", err)
	}
	if err := gitx.FetchCommit(ctx, clone, "origin", strings.Repeat("1", 40)); !gitx.IsWarning(err) {
		t.Errorf("a commit that the origin lacks: %v", err)
	}
}

func TestBranches(t *testing.T) {
	_, clone := setup(t)
	testutil.Git(t, clone, "branch", "a/b", "main~1")
	testutil.Git(t, clone, "tag", "a/b", "main")
	old, tip := testutil.Git(t, clone, "rev-parse", "main~1"), testutil.Git(t, clone, "rev-parse", "main")
	got, err := gitx.Branches(ctx, clone)
	if want := []gitx.Branch{{Name: "a/b", SHA: old}, {Name: "main", SHA: tip}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Branches = %+v, %v; want %+v", got, err, want)
	}
	for _, c := range []struct {
		refs []string
		want int
	}{{nil, 2}, {[]string{old}, 1}, {[]string{old, tip}, 0}} {
		if n, err := gitx.CountMissing(ctx, clone, "refs/heads/main", c.refs...); err != nil || n != c.want {
			t.Errorf("CountMissing(%v) = %d, %v; want %d", c.refs, n, err, c.want)
		}
	}
	if _, err := gitx.CountMissing(ctx, clone, "refs/heads/none"); err == nil {
		t.Error("CountMissing of a missing branch succeeded")
	}
}

func TestBranchesWith(t *testing.T) {
	_, clone := setup(t)
	head := testutil.Commit(t, clone, "a.txt", "a\n", "A")
	testutil.Git(t, clone, "branch", "x/y")
	testutil.Git(t, clone, "branch", "old", "main~1")
	testutil.Git(t, clone, "tag", "x/y", "main~1")
	if got, err := gitx.BranchesWith(ctx, clone, head); err != nil || !reflect.DeepEqual(got, []string{"main", "x/y"}) {
		t.Errorf("BranchesWith = %q, %v", got, err)
	}
	testutil.Git(t, clone, "checkout", "--quiet", "--detach")
	head = testutil.Commit(t, clone, "b.txt", "b\n", "B")
	if got, err := gitx.BranchesWith(ctx, clone, head); err != nil || got != nil {
		t.Errorf("a commit on no branch: %q, %v", got, err)
	}
}

func TestBranchesInUse(t *testing.T) {
	_, clone := setup(t)
	wt := filepath.Join(filepath.Dir(clone), "wt")
	testutil.Git(t, clone, "worktree", "add", "--quiet", "-b", "top", wt, "main")
	testutil.Commit(t, wt, "a.txt", "a\n", "A")
	testutil.Git(t, wt, "branch", "mid")
	testutil.Commit(t, wt, "b.txt", "b\n", "B")
	testutil.Commit(t, clone, "a.txt", "other\n", "Conflict")

	check := func(dir string, want ...string) {
		t.Helper()
		g, admin := record(t, clone, dir)
		if got, err := gitx.BranchesInUse(admin, g.Branch); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("BranchesInUse = %q, %v; want %q", got, err, want)
		}
		if dir == wt { // nothing of this is in the worktree itself
			if err := os.Rename(wt, wt+"-away"); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.Rename(wt+"-away", wt) }()
		}
		// git has the last word.
		for _, b := range want {
			if err := gitx.DeleteBranch(ctx, clone, b); err == nil {
				t.Errorf("git deleted %s", b)
			}
		}
	}
	rebase := func(args ...string) {
		t.Helper()
		if err := exec.Command("git", append([]string{"-C", wt, "rebase", "--quiet"}, args...)...).Run(); err == nil {
			t.Fatal("the rebase has no conflict")
		}
	}
	check(clone, "main")
	check(wt, "top")
	rebase("--merge", "--update-refs", "main")
	check(wt, "top", "mid")
	testutil.Git(t, wt, "rebase", "--abort")
	rebase("--apply", "main")
	check(wt, "top")
	testutil.Git(t, wt, "rebase", "--abort")
	testutil.Git(t, wt, "bisect", "start", "HEAD", "HEAD~3")
	check(wt, "top")
	testutil.Git(t, wt, "bisect", "reset")
	testutil.Git(t, wt, "checkout", "--quiet", "--detach")
	check(wt)
	rebase("--merge", "main")
	check(wt)
	_, admin := record(t, clone, wt)
	if sha, err := gitx.Autostash(admin); err != nil || sha != "" {
		t.Errorf("Autostash without one = %q, %v", sha, err)
	}
	testutil.Git(t, wt, "rebase", "--abort")
	for _, how := range []string{"--merge", "--apply"} {
		if err := os.WriteFile(filepath.Join(wt, "b.txt"), []byte("not committed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		rebase(how, "--autostash", "main")
		sha, err := gitx.Autostash(admin)
		if err != nil || sha == "" || testutil.Git(t, clone, "show", sha+":b.txt") != "not committed" {
			t.Errorf("Autostash with %s = %q, %v", how, sha, err)
		}
		testutil.Git(t, wt, "rebase", "--abort")
		testutil.Git(t, wt, "checkout", "--quiet", "b.txt")
	}
	rebase("--merge", "main")
	testutil.Git(t, wt, "rebase", "--abort")
	testutil.Git(t, wt, "bisect", "start", "HEAD", "HEAD~3")
	check(wt)

	for name, get := range map[string]func() error{
		"rebase-merge/autostash": func() error { _, err := gitx.Autostash(admin); return err },
		"rebase-merge/head-name": func() error { _, err := gitx.BranchesInUse(admin, ""); return err },
		"BISECT_START":           func() error { _, err := gitx.BranchesInUse(admin, ""); return err },
	} {
		path := filepath.Join(admin, name)
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(path, 0o755); err != nil { // a folder can't be read as a file
			t.Fatal(err)
		}
		if err := get(); err == nil {
			t.Errorf("no error with an unreadable %s", name)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(admin, "rebase-merge", "autostash"), []byte("junk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if sha, err := gitx.Autostash(admin); err == nil {
		t.Errorf("Autostash with junk = %q", sha)
	}
}

// record is the entry of git's list for the worktree at dir, and its admin folder.
func record(t *testing.T, repo, dir string) (gitx.Worktree, string) {
	t.Helper()
	list, err := gitx.WorktreeList(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	admins, errs := gitx.AdminDirs(ctx, repo, list)
	if errs != nil {
		t.Fatal(errs)
	}
	i := slices.IndexFunc(list, func(g gitx.Worktree) bool { return g.Path == dir })
	if i < 0 {
		t.Fatalf("no %s in %+v", dir, list)
	}
	return list[i], admins[i]
}

func TestAdminDirs(t *testing.T) {
	_, clone := setup(t)
	parent := filepath.Dir(clone)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(parent, link); err != nil {
		t.Fatal(err)
	}
	add := func(path, branch string, args ...string) {
		t.Helper()
		testutil.Git(t, filepath.Join(link, filepath.Base(clone)), append(args, "worktree", "add", "--quiet", "-b", branch, path)...)
		testutil.Commit(t, path, branch+".txt", branch, branch)
	}
	add(filepath.Join(parent, "a"), "plain")
	add(filepath.Join(link, "b", "a"), "linked") // git calls this one a1
	add(filepath.Join(link, "c"), "relative", "-c", "worktree.useRelativePaths=true")
	add(filepath.Join(parent, "one"), "one")
	add(filepath.Join(parent, "two"), "two")
	add(filepath.Join(parent, "three"), "three")
	add(filepath.Join(parent, "broken"), "broken")
	worktrees := filepath.Join(clone, ".git", "worktrees")
	gitdir := func(id, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(worktrees, id, "gitdir"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Three records for one path, one of them through the symlink.
	gitdir("two", filepath.Join(parent, "one", ".git")+"\n")
	gitdir("three", filepath.Join(link, "one", ".git")+"\n")
	testutil.Git(t, filepath.Join(parent, "one"), "checkout", "--quiet", "--detach")

	check := func(want map[string]string) {
		t.Helper()
		list, err := gitx.WorktreeList(ctx, clone)
		if err != nil {
			t.Fatal(err)
		}
		for range 2 { // git's order of equal paths is arbitrary, so also try the reverse
			admins, errs := gitx.AdminDirs(ctx, clone, list)
			if errs != nil {
				t.Error(errs)
			}
			got := map[string]string{}
			for i, g := range list {
				got[g.Branch] = admins[i]
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got %q, want %q", got, want)
			}
			slices.Reverse(list[1:])
		}
	}
	all := map[string]string{"main": filepath.Join(clone, ".git")}
	for branch, id := range map[string]string{"plain": "a", "linked": "a1", "relative": "c", "": "one", "two": "two", "three": "three", "broken": "broken"} {
		all[branch] = filepath.Join(worktrees, id)
	}
	check(all)
	for _, dir := range []string{"a", "b", "c", "one"} {
		if err := os.RemoveAll(filepath.Join(parent, dir)); err != nil {
			t.Fatal(err)
		}
	}
	check(all)

	if err := os.WriteFile(filepath.Join(worktrees, "stray"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	check(all)

	// git ignores a record that it can't read or that has no path.
	broken := filepath.Join(worktrees, "broken", "gitdir")
	remove := func() {
		t.Helper()
		if err := os.Remove(broken); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name   string
		damage func()
		want   string
	}{
		{"empty", func() { gitdir("broken", "") }, " doesn't say where the worktree is; "},
		{"blank", func() { gitdir("broken", "\n") }, " doesn't say where the worktree is; "},
		{"missing", remove, " doesn't say where the worktree is; "},
		{"unreadable", func() {
			if err := os.Mkdir(broken, 0o755); err != nil {
				t.Fatal(err)
			}
		}, ": is a directory"},
	} {
		tc.damage()
		list, _ := gitx.WorktreeList(ctx, clone)
		admins, errs := gitx.AdminDirs(ctx, clone, append(list, gitx.Worktree{Path: "/nope"}))
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), " in "+filepath.Join(worktrees, "broken")+tc.want) {
			t.Errorf("%s: %v", tc.name, errs)
		}
		unknown := admins[len(list)]
		found := slices.DeleteFunc(admins, func(dir string) bool { return dir == "" }) // git lists a blank one by its record's folder
		if unknown != "" || len(found) != len(all)-1 {
			t.Errorf("%s, with an unknown path: %q, %q", tc.name, unknown, found)
		}
	}
}

func TestWorktreeFiles(t *testing.T) {
	_, clone := setup(t)
	testutil.Git(t, clone, "config", "status.showUntrackedFiles", "no")
	if changed, ignored, err := gitx.WorktreeFiles(ctx, clone); err != nil || changed != nil || ignored != nil {
		t.Errorf("clean: %q, %q, %v", changed, ignored, err)
	}
	testutil.Git(t, clone, "mv", "file.txt", "moved.txt")
	for path, content := range map[string]string{".git/info/exclude": "*.log\nout/\n", "a b.log": "", "out/1": "", "out/2": "", "new/x": "", "new/y": ""} {
		path = filepath.Join(clone, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	changed, ignored, err := gitx.WorktreeFiles(ctx, clone)
	if err != nil || !reflect.DeepEqual(changed, []string{"file.txt", "moved.txt", "new/"}) || !reflect.DeepEqual(ignored, []string{"a b.log", "out/"}) {
		t.Errorf("changed %q, ignored %q, %v", changed, ignored, err)
	}
}

// A harmless pattern in .gitattributes makes git status warn in a clean worktree.
func TestChangedFiles(t *testing.T) {
	_, clone := setup(t)
	if err := os.Mkdir(filepath.Join(clone, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.Commit(t, clone, "docs/a.md", "a\n", "Docs")
	testutil.Commit(t, clone, ".gitattributes", "!foo text\n", "Attributes")
	wt := filepath.Join(filepath.Dir(clone), "wt")
	testutil.Git(t, clone, "worktree", "add", "--quiet", "--detach", wt)
	// git only warns when it compares a file, which it may not do for one that's as in the index.
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(wt, "file.txt"), old, old); err != nil {
		t.Fatal(err)
	}
	if _, _, err := gitx.WorktreeFiles(ctx, wt); err == nil || !strings.Contains(err.Error(), "git status: warning: ") {
		t.Fatalf("git status doesn't warn: %v", err)
	}
	if changed, err := gitx.ChangedFiles(ctx, wt); err != nil || len(changed) != 0 {
		t.Errorf("clean: %q, %v", changed, err)
	}
	sub := filepath.Join(wt, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "mine.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := gitx.ChangedFiles(ctx, wt); err != nil || !slices.Equal(changed, []string{"sub/"}) {
		t.Errorf("an untracked file: %q, %v", changed, err)
	}

	if os.Geteuid() == 0 {
		t.Skip("root can read every folder")
	}
	if err := os.Chmod(sub, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sub, 0o755) })
	if changed, err := gitx.ChangedFiles(ctx, wt); err == nil || !strings.Contains(err.Error(), "sub/") {
		t.Errorf("a folder that can't be read: %q, %v", changed, err)
	}
	if err := os.Chmod(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}

	docs := filepath.Join(wt, "docs")
	if err := os.WriteFile(filepath.Join(docs, "a.md"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(docs, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(docs, 0o755) })
	if changed, err := gitx.ChangedFiles(ctx, wt); err == nil || !strings.Contains(err.Error(), "docs/a.md: ") {
		t.Errorf("a folder that can be listed but not entered: %q, %v", changed, err)
	}
}

func TestCheckWorktree(t *testing.T) {
	_, clone := setup(t)
	parent := filepath.Dir(clone)
	for name, args := range map[string][]string{"absolute": nil, "relative": {"-c", "worktree.useRelativePaths=true"}} {
		wt := filepath.Join(parent, name)
		testutil.Git(t, clone, append(args, "worktree", "add", "--quiet", "--detach", wt)...)
		if err := gitx.CheckWorktree(ctx, filepath.Join(clone, ".git", "worktrees", name), wt); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The repo and the worktree through a symlink.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(parent, link); err != nil {
		t.Fatal(err)
	}
	if err := gitx.CheckWorktree(ctx, filepath.Join(link, filepath.Base(clone), ".git", "worktrees", "absolute"), filepath.Join(link, "absolute")); err != nil {
		t.Errorf("through a symlink: %v", err)
	}
	admin := filepath.Join(clone, ".git", "worktrees", "absolute")
	for name, dir := range map[string]string{"a plain folder": parent, "another worktree": filepath.Join(parent, "relative"), "the main checkout": clone} {
		if err := gitx.CheckWorktree(ctx, admin, dir); err == nil {
			t.Errorf("%s passed", name)
		}
	}
}

func TestRemoteURLs(t *testing.T) {
	origin, clone := setup(t)
	testutil.Git(t, clone, "config", "--global", "url./elsewhere.insteadOf", origin)
	testutil.Git(t, clone, "remote", "add", "a.B", "https://example.com/x y")
	testutil.Git(t, clone, "config", "--add", "remote.a.B.url", "second")
	testutil.Git(t, clone, "config", "remote.origin.pushurl", "push=1")
	testutil.Git(t, clone, "config", "--add", "remote.origin.pushurl", "")
	testutil.Git(t, clone, "config", "remote.pushDefault", "url")
	urls, pushURLs, err := gitx.RemoteURLs(ctx, clone)
	if err != nil || !slices.Equal(urls, []string{origin, "https://example.com/x y", "second"}) || !slices.Equal(pushURLs, []string{"push=1"}) {
		t.Errorf("%q, %q, %v", urls, pushURLs, err)
	}

	empty := t.TempDir()
	if _, _, err := gitx.RemoteURLs(ctx, empty); err == nil {
		t.Error("no error outside a repo")
	}
	testutil.Git(t, empty, "init", "--quiet")
	if urls, pushURLs, err := gitx.RemoteURLs(ctx, empty); err != nil || urls != nil || pushURLs != nil {
		t.Errorf("without remotes: %q, %q, %v", urls, pushURLs, err)
	}
	sub := filepath.Join(empty, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := gitx.RemoteURLs(ctx, sub); err == nil || !strings.Contains(err.Error(), "isn't the root of a git checkout") {
		t.Errorf("in a subfolder: %v", err)
	}
}

func TestWorktreeAddDetached(t *testing.T) {
	_, clone := setup(t)
	first := testutil.Git(t, clone, "rev-parse", "main~1")
	wt := filepath.Join(filepath.Dir(clone), "wt")
	if err := gitx.WorktreeAddDetached(ctx, clone, wt, first); err != nil {
		t.Fatal(err)
	}
	list, err := gitx.WorktreeList(ctx, clone)
	if err != nil || len(list) != 2 || list[1].Path != wt || list[1].Head != first || !list[1].Detached {
		t.Errorf("%+v, %v", list, err)
	}
	if b := testutil.Git(t, clone, "for-each-ref", "--format=%(refname)", "refs/heads/"); b != "refs/heads/main" {
		t.Errorf("branches: %q", b)
	}
	if err := gitx.WorktreeAddDetached(ctx, clone, wt, first); err == nil {
		t.Error("added a worktree in a folder that's there")
	}
	gone := filepath.Join(filepath.Dir(clone), "gone")
	if err := gitx.WorktreeAddDetached(ctx, clone, gone, strings.Repeat("ab", 20)); err == nil {
		t.Error("added a worktree at an unknown commit")
	}
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Errorf("the folder is there: %v", err)
	}
}

func TestPatch(t *testing.T) {
	_, clone := setup(t)
	from := testutil.Commit(t, clone, "é.txt", "1\n2\n3\n4\n\n6\n7\n8\n", "From")
	testutil.Git(t, clone, "mv", "README.md", "moved.md")
	testutil.Commit(t, clone, "é.txt", "1\n2\n3\n4\n\nsix\n7\n8\n", "Edit and rename")
	to := testutil.Commit(t, clone, "a.bin", "\x00\x01", "Binary")

	want, err := gitx.Patch(ctx, clone, from, to)
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"rename from README.md\nrename to moved.md\n", "--- a/é.txt\n+++ b/é.txt\n@@ -3,6 +3,6 @@",
		"\n 4\n \n-6\n+six\n 7\n 8\n", "Binary files /dev/null and b/a.bin differ\n"} {
		if !strings.Contains(want, sub) {
			t.Errorf("no %q in:\n%s", sub, want)
		}
	}
	if got, err := gitx.Patch(ctx, clone, from+"^{tree}", to+"^{tree}"); err != nil || got != want {
		t.Errorf("of trees: %v\n%s", err, got)
	}

	order, attributes := filepath.Join(filepath.Dir(clone), "order"), filepath.Join(filepath.Dir(clone), "attributes")
	for path, content := range map[string]string{order: "moved.md\n", attributes: "*.txt -diff\n"} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, kv := range []string{"diff.context=0", "diff.interHunkContext=5", "diff.renames=false", "diff.renameLimit=1", "diff.external=false",
		"diff.noprefix=true", "diff.mnemonicPrefix=true", "diff.srcPrefix=x/", "diff.dstPrefix=y/", "diff.algorithm=patience",
		"diff.indentHeuristic=false", "diff.suppressBlankEmpty=true", "diff.orderFile=" + order, "diff.relative=true",
		"diff.submodule=log", "diff.ignoreSubmodules=all", "color.ui=always", "core.abbrev=5", "core.quotePath=true",
		"core.attributesFile=" + attributes} {
		k, v, _ := strings.Cut(kv, "=")
		testutil.Git(t, clone, "config", k, v)
		if got, err := gitx.Patch(ctx, clone, from, to); err != nil || got != want {
			t.Errorf("with %s: %v\n%s\nwant:\n%s", kv, err, got, want)
		}
	}
}

func TestMergeTree(t *testing.T) {
	_, clone := setup(t)
	testutil.Git(t, clone, "switch", "--quiet", "-c", "side")
	testutil.Commit(t, clone, "side.txt", "side\n", "Side")
	testutil.Git(t, clone, "switch", "--quiet", "main")
	main := testutil.Commit(t, clone, "file.txt", "ONE\ntwo\nthree\n", "Main")

	tree, conflicted, err := gitx.MergeTree(ctx, clone, main, "side")
	if err != nil || conflicted {
		t.Fatalf("%v, %v", conflicted, err)
	}
	if got := testutil.Git(t, clone, "ls-tree", "--name-only", tree); got != "README.md\nfile.txt\nside.txt" {
		t.Errorf("merged tree: %q", got)
	}
	if out, err := gitx.Patch(ctx, clone, tree, "side"); err != nil || strings.Contains(out, "side.txt") || !strings.Contains(out, "-ONE\n+one\n") {
		t.Errorf("%v\n%s", err, out)
	}

	testutil.Git(t, clone, "switch", "--quiet", "side")
	testutil.Commit(t, clone, "file.txt", "eins\ntwo\nthree\n", "Conflict")
	tree, conflicted, err = gitx.MergeTree(ctx, clone, main, "side")
	if err != nil || !conflicted || testutil.Git(t, clone, "cat-file", "-t", tree) != "tree" {
		t.Errorf("conflict: %q, %v, %v", tree, conflicted, err)
	}
	if _, _, err := gitx.MergeTree(ctx, clone, main, "no-such-branch"); err == nil {
		t.Error("merged an unknown branch")
	}
}

func TestOwnRefs(t *testing.T) {
	_, clone := setup(t)
	first, second := testutil.Git(t, clone, "rev-parse", "main~1"), testutil.Git(t, clone, "rev-parse", "main")
	create := func(name, commit string) {
		t.Helper()
		if err := gitx.CreateRef(ctx, clone, name, commit); err != nil {
			t.Error(err)
		}
	}
	create("refs/mh/review/app/1/1", first)
	create("refs/mh/review/app/1/1", first)
	create("refs/mh/review/app/1/2", second)
	create("refs/mh/review/app-2/1/1", first)
	for _, c := range [][2]string{
		{"refs/mh/review/app/1/1", second}, // another commit
		{"refs/mh/review/app", first},      // a folder of refs
		{"refs/mh/review/a..b/1", first},
		{"refs/heads/x", first},
		{"refs/mh/review/app/1/3", "main"},
		{"refs/mh/review/app/1/3", strings.Repeat("ab", 20)},
	} {
		if err := gitx.CreateRef(ctx, clone, c[0], c[1]); err == nil {
			t.Errorf("created %s at %s", c[0], c[1])
		}
	}

	list := func(prefix string, want ...gitx.Ref) {
		t.Helper()
		if got, err := gitx.Refs(ctx, clone, prefix); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %+v, %v, want %+v", prefix, got, err, want)
		}
	}
	other := gitx.Ref{Name: "refs/mh/review/app-2/1/1", SHA: first}
	list("refs/mh/review/app/", gitx.Ref{Name: "refs/mh/review/app/1/1", SHA: first}, gitx.Ref{Name: "refs/mh/review/app/1/2", SHA: second})
	list("refs/mh/review/app*/")
	list("refs/mh/review//")

	one, two := gitx.Ref{Name: "refs/mh/review/app/1/1", SHA: second}, gitx.Ref{Name: "refs/mh/review/app/1/2", SHA: first}
	if err := gitx.SetRefs(ctx, clone, []gitx.Ref{one, two}); err != nil {
		t.Error(err)
	}
	list("refs/mh/review/app/", one, two)
	for _, bad := range []gitx.Ref{
		{Name: "refs/heads/x", SHA: first}, {Name: "refs/mh/review/app/1/2", SHA: "main"}, {Name: "refs/mh/review/app/1/2", SHA: strings.Repeat("ab", 20)},
	} {
		if err := gitx.SetRefs(ctx, clone, []gitx.Ref{{Name: one.Name, SHA: first}, bad}); err == nil {
			t.Errorf("set %+v", bad)
		}
	}
	list("refs/mh/review/app/", one, two) // none of them
	if err := gitx.SetRefs(ctx, clone, nil); err != nil {
		t.Error(err)
	}

	before := testutil.Git(t, clone, "for-each-ref")
	for _, prefix := range []string{"", "refs/heads/", "refs/", "refs/mh/review/app"} {
		if err := gitx.DeleteRefs(ctx, clone, prefix); err == nil {
			t.Errorf("deleted %q", prefix)
		}
	}
	if after := testutil.Git(t, clone, "for-each-ref"); after != before {
		t.Errorf("refs:\n%s\nwant:\n%s", after, before)
	}
	for range 2 {
		if err := gitx.DeleteRefs(ctx, clone, "refs/mh/review/app/"); err != nil {
			t.Error(err)
		}
	}
	list("refs/mh/", other)
}
