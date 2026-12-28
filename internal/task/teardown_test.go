package task

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func (f *fixture) teardown(name string, force, archive bool) *TeardownResult {
	f.t.Helper()
	return f.teardownWith(name, TeardownOptions{Force: force}, archive)
}

func (f *fixture) teardownWith(name string, o TeardownOptions, archive bool) *TeardownResult {
	f.t.Helper()
	tear := Delete
	if archive {
		tear = Archive
	}
	res, err := tear(context.Background(), f.c, f.entry(name), o)
	if err != nil {
		f.t.Fatal(err)
	}
	return res
}

func (f *fixture) branchExists(repoDir, b string) bool {
	f.t.Helper()
	return testutil.Git(f.t, repoDir, "branch", "--list", b) != ""
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func hasLine(lines []string, sub string) bool {
	return slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, sub) })
}

func TestArchiveRefuses(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app", "lib"}})
	dir := filepath.Join(f.tasks, "t1")
	testutil.Commit(t, filepath.Join(dir, "app"), "work.txt", "work\n", "Unmerged work")
	writeFile(t, filepath.Join(dir, "lib", "dirty.txt"), "dirty\n")

	res := f.teardown("t1", false, true)
	if !res.Refused || !hasLine(res.Problems, "app: branch t1 has commits that aren't in origin/main or pushed to origin/t1") ||
		!hasLine(res.Problems, "lib: uncommitted changes") || len(res.Problems) != 2 {
		t.Fatalf("problems %q, refused %v", res.Problems, res.Refused)
	}
	if !exists(filepath.Join(dir, "app", ".git")) || !exists(filepath.Join(dir, "lib", "dirty.txt")) ||
		!f.branchExists(f.app, "t1") || !f.branchExists(f.lib, "t1") || exists(filepath.Join(f.tasks, ArchivedDir)) {
		t.Fatal("a refused archive changed something")
	}
	if res := f.teardown("t1", false, false); !res.Refused || !exists(dir) {
		t.Fatal("delete didn't refuse")
	}

	// Pushing the branch makes it safe; the dirty file still blocks.
	testutil.Git(t, filepath.Join(dir, "app"), "push", "--quiet", "origin", "t1")
	res = f.teardown("t1", false, true)
	if !res.Refused || len(res.Problems) != 1 || !hasLine(res.Problems, "lib: uncommitted changes") {
		t.Fatalf("after push: problems %q", res.Problems)
	}

	if err := os.Remove(filepath.Join(dir, "lib", "dirty.txt")); err != nil {
		t.Fatal(err)
	}
	res = f.teardown("t1", false, true)
	if res.Refused || len(res.Errors) > 0 || res.ArchivedTo != filepath.Join(f.tasks, ArchivedDir, "t1") {
		t.Fatalf("archive: %+v", res)
	}
	if exists(dir) || f.branchExists(f.app, "t1") || f.branchExists(f.lib, "t1") {
		t.Error("archive left the folder or a branch")
	}
	if list := testutil.Git(t, f.app, "worktree", "list"); strings.Contains(list, "t1") {
		t.Errorf("worktree still listed: %s", list)
	}
}

func TestArchiveLandings(t *testing.T) {
	f := newFixture(t, "")
	for _, tc := range []struct {
		name string
		land func(wt string)
	}{
		{"squash", func(wt string) {
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
			testutil.Commit(t, wt, "b.txt", "b\n", "B")
			other := testutil.Clone(t, f.appOrigin)
			writeFile(t, filepath.Join(other, "a.txt"), "a\n")
			testutil.Git(t, other, "add", "a.txt")
			testutil.Commit(t, other, "b.txt", "b\n", "A and B, squashed")
			testutil.Git(t, other, "push", "--quiet", "origin", "main")
		}},
		{"rebase", func(wt string) {
			testutil.Commit(t, wt, "c.txt", "c\n", "C")
			other := testutil.Clone(t, f.appOrigin)
			testutil.Commit(t, other, "unrelated.txt", "x\n", "Someone else's change")
			testutil.Commit(t, other, "c.txt", "c\n", "C, rebased")
			testutil.Git(t, other, "push", "--quiet", "origin", "main")
		}},
		{"merge", func(wt string) {
			testutil.Commit(t, wt, "d.txt", "d\n", "D")
			testutil.Git(t, wt, "push", "--quiet", "origin", "HEAD:main")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := "land-" + tc.name
			f.new(NewOptions{Name: name, Repos: []string{"app"}})
			tc.land(filepath.Join(f.tasks, name, "app"))
			res := f.teardown(name, false, true)
			if res.Refused || len(res.Errors) > 0 || res.ArchivedTo == "" {
				t.Fatalf("problems %q, errors %q", res.Problems, res.Errors)
			}
			if f.branchExists(f.app, name) {
				t.Error("branch kept")
			}
		})
	}
}

// landSquashed lands wt's work as one commit from a step branch, squashed after
// the review, then changes the same lines in origin/main again. It returns what
// a landing would record.
func landSquashed(t *testing.T, f *fixture, wt string) landing.Record {
	t.Helper()
	testutil.Commit(t, wt, "work.txt", "one\n", "Step 1")
	reviewed := testutil.Commit(t, wt, "work.txt", "one\ntwo\n", "Step 2")
	testutil.Git(t, wt, "branch", "t1-step", reviewed+"~1")
	testutil.Git(t, wt, "reset", "--quiet", "--soft", "origin/main")
	testutil.Git(t, wt, "commit", "--quiet", "-m", "Both steps")
	sha := testutil.Git(t, wt, "rev-parse", "HEAD")
	testutil.Git(t, wt, "push", "--quiet", "origin", "HEAD:main")
	testutil.Git(t, wt, "reset", "--quiet", "--hard", reviewed)

	other := testutil.Clone(t, f.appOrigin)
	testutil.Commit(t, other, "work.txt", "ONE\nTWO\n", "Same lines again")
	testutil.Git(t, other, "push", "--quiet", "origin", "main")
	testutil.Git(t, f.app, "fetch", "--quiet", "origin")
	return landing.Record{Repo: "app", Worktree: "app", Branch: "t1", DefaultBranch: "main", SHA: sha, Commits: 1,
		Approved: sha, Reviewed: reviewed, Landed: now()}
}

func writeLanding(t *testing.T, taskDir string, r landing.Record) {
	t.Helper()
	writeFile(t, filepath.Join(taskDir, MetaDir, landing.FileName), "[[landings]]\nrepo = \""+r.Repo+"\"\nworktree = \""+r.Worktree+
		"\"\nsha = \""+r.SHA+"\"\napproved = \""+r.Approved+"\"\nreviewed = \""+r.Reviewed+"\"\nlanded = 2026-12-24T18:04:05Z\n")
}

func TestArchiveRecordedLanding(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	dir := filepath.Join(f.tasks, "t1")
	wt := filepath.Join(dir, "app")
	rec := landSquashed(t, f, wt)
	testutil.Git(t, f.app, "worktree", "add", "--quiet", filepath.Join(dir, "app-step"), "t1-step")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "--detach", filepath.Join(dir, "app-detached"), "t1-step")

	unsafe := []string{"app: branch t1 has commits", "app-step: branch t1-step has commits", "app-detached: detached HEAD has commits"}
	refused := func(what string, warnings int) {
		t.Helper()
		res := f.teardown("t1", false, true)
		if !res.Refused || len(res.Problems) != len(unsafe) || len(res.Warnings) != warnings {
			t.Fatalf("%s: problems %q, warnings %q", what, res.Problems, res.Warnings)
		}
		for _, p := range unsafe {
			if !hasLine(res.Problems, p) {
				t.Errorf("%s: no %q in %q", what, p, res.Problems)
			}
		}
		if warnings > 0 && !hasLine(res.Warnings, "checking without the recorded landings") {
			t.Errorf("%s: warnings %q", what, res.Warnings)
		}
	}
	refused("without a record", 0)
	other := rec
	other.Repo = "lib"
	writeLanding(t, dir, other)
	refused("landed in another repo", 0)
	writeFile(t, filepath.Join(dir, MetaDir, landing.FileName), "not toml [")
	refused("unreadable", 1)

	writeLanding(t, dir, rec)
	testutil.Commit(t, wt, "more.txt", "more\n", "Work after the landing")
	if res := f.teardown("t1", false, true); !res.Refused || len(res.Problems) != 1 || !hasLine(res.Problems, unsafe[0]) {
		t.Fatalf("with later work: problems %q", res.Problems)
	}
	testutil.Git(t, wt, "reset", "--quiet", "--hard", "HEAD~1")
	res := f.teardown("t1", false, true)
	if res.Refused || len(res.Errors) > 0 || len(res.Warnings) > 0 || res.ArchivedTo == "" {
		t.Fatalf("problems %q, errors %q, warnings %q", res.Problems, res.Errors, res.Warnings)
	}
	if f.branchExists(f.app, "t1") || f.branchExists(f.app, "t1-step") {
		t.Error("a branch was kept")
	}
	if !exists(filepath.Join(res.ArchivedTo, MetaDir, landing.FileName)) {
		t.Error("the landings weren't archived")
	}
}

func TestArchiveFetchFailure(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	wt := filepath.Join(f.tasks, "t1", "app")
	testutil.Commit(t, wt, "work.txt", "work\n", "Work")
	// The push updates the local origin/main too, so local refs show the landing.
	testutil.Git(t, wt, "push", "--quiet", "origin", "HEAD:main")
	testutil.Git(t, f.app, "remote", "set-url", "origin", filepath.Join(f.env.Root, "gone.git"))

	res := f.teardown("t1", false, true)
	if res.Refused || len(res.Errors) > 0 || !hasLine(res.Warnings, "app: fetch failed") {
		t.Fatalf("problems %q, errors %q, warnings %q", res.Problems, res.Errors, res.Warnings)
	}
}

func TestTeardownForce(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	dir := filepath.Join(f.tasks, "t1")
	wt := filepath.Join(dir, "app")
	testutil.Commit(t, wt, "work.txt", "work\n", "Unmerged")
	writeFile(t, filepath.Join(wt, "dirty.txt"), "dirty\n")

	res := f.teardown("t1", true, false)
	if res.Refused || len(res.Errors) > 0 || len(res.Problems) != 2 {
		t.Fatalf("problems %q, errors %q", res.Problems, res.Errors)
	}
	if exists(dir) || f.branchExists(f.app, "t1") {
		t.Error("delete --force left the folder or the branch")
	}
	if w := res.Worktrees; len(w) != 1 || !w[0].Removed || !slices.Equal(w[0].Branches, []string{"t1"}) {
		t.Errorf("worktrees %+v", w)
	}
}

func TestTeardownErrorKeepsFolder(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app", "lib"}})
	dir := filepath.Join(f.tasks, "t1")
	testutil.Git(t, f.app, "worktree", "lock", filepath.Join(dir, "app"))

	res := f.teardown("t1", false, true)
	if res.Refused || len(res.Errors) != 1 || !strings.HasPrefix(res.Errors[0], "app: ") {
		t.Fatalf("problems %q, errors %q", res.Problems, res.Errors)
	}
	// The locked worktree is untouched; lib was torn down; the folder stays.
	if !exists(filepath.Join(dir, "app", ".git")) || !f.branchExists(f.app, "t1") ||
		exists(filepath.Join(dir, "lib")) || f.branchExists(f.lib, "t1") || !exists(dir) || res.ArchivedTo != "" {
		t.Error("unexpected state after a failed removal")
	}
}

func TestTeardownBranches(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app", "lib"}})
	dir := filepath.Join(f.tasks, "t1")
	// app: switched to another branch; the recorded t1 is checked out in the main checkout.
	testutil.Git(t, filepath.Join(dir, "app"), "switch", "--quiet", "-c", "other")
	testutil.Git(t, f.app, "switch", "--quiet", "t1")
	// lib: on the default branch.
	testutil.Git(t, f.lib, "switch", "--quiet", "--detach")
	testutil.Git(t, filepath.Join(dir, "lib"), "switch", "--quiet", "main")

	res := f.teardown("t1", false, false)
	if res.Refused || len(res.Errors) > 0 {
		t.Fatalf("problems %q, errors %q", res.Problems, res.Errors)
	}
	if !hasLine(res.Notes, "app: keeping branch t1, checked out in "+f.app) || !hasLine(res.Notes, "lib: keeping branch main, the default branch") {
		t.Errorf("notes %q", res.Notes)
	}
	if !f.branchExists(f.app, "t1") || f.branchExists(f.app, "other") || !f.branchExists(f.lib, "main") || f.branchExists(f.lib, "t1") {
		t.Error("wrong branches deleted")
	}
}

func TestTeardownRecordedBranchAndMissingFolder(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app", "lib"}})
	dir := filepath.Join(f.tasks, "t1")
	testutil.Git(t, filepath.Join(dir, "app"), "switch", "--quiet", "-c", "other")
	// lib's folder was deleted by hand, so git still has t1 checked out there.
	if err := os.RemoveAll(filepath.Join(dir, "lib")); err != nil {
		t.Fatal(err)
	}

	res := f.teardown("t1", false, false)
	if res.Refused || len(res.Errors) > 0 {
		t.Fatalf("problems %q, errors %q", res.Problems, res.Errors)
	}
	if f.branchExists(f.app, "t1") || f.branchExists(f.app, "other") || f.branchExists(f.lib, "t1") {
		t.Error("a branch was kept")
	}
}

// Two worktrees list branch x, and their repo is found by different paths.
func TestTeardownSharedBranchBehindSymlink(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	dir := filepath.Join(f.tasks, "t1")
	testutil.Git(t, filepath.Join(dir, "app"), "switch", "--quiet", "-c", "x")
	// Without a folder, the main checkout is found by its configured path.
	if err := Update(dir, func(tf *File) error {
		tf.Worktrees = append(tf.Worktrees, Worktree{Dir: "app-x", Repo: "app", Branch: "x"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(f.env.Root, "link")
	if err := os.Symlink(f.app, link); err != nil {
		t.Fatal(err)
	}
	f.c.Repos["app"].Path = link

	res := f.teardown("t1", false, true)
	if res.Refused || len(res.Errors) > 0 || res.ArchivedTo == "" || f.branchExists(f.app, "x") {
		t.Fatalf("problems %q, errors %q", res.Problems, res.Errors)
	}
}

func TestTeardownDetached(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	wt := filepath.Join(f.tasks, "t1", "app")
	testutil.Git(t, wt, "switch", "--quiet", "--detach")
	testutil.Commit(t, wt, "work.txt", "work\n", "Detached work")

	if res := f.teardown("t1", false, false); !res.Refused || !hasLine(res.Problems, "app: detached HEAD has commits that aren't in origin/main") {
		t.Fatalf("problems %q", res.Problems)
	}
}

func TestArchiveUnmanagedAndBroken(t *testing.T) {
	f := newFixture(t, "")
	v2 := filepath.Join(f.tasks, "v2")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "v2", filepath.Join(v2, "app"))
	res := f.teardown("v2", false, true)
	if res.Refused || len(res.Errors) > 0 || f.branchExists(f.app, "v2") {
		t.Fatalf("unmanaged: problems %q, errors %q", res.Problems, res.Errors)
	}
	if !exists(filepath.Join(res.ArchivedTo, MetaDir, ArchiveFileName)) {
		t.Error("no archive.toml for an unmanaged task")
	}

	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	writeFile(t, FilePath(filepath.Join(f.tasks, "t1")), "not toml [")
	e, err := Find(context.Background(), f.c, "t1", "")
	if err != nil {
		t.Fatal(err)
	}
	res, err = Archive(context.Background(), f.c, e, TeardownOptions{})
	if err != nil || !res.Refused || !hasLine(res.Problems, "task.toml: ") {
		t.Fatalf("broken: %v, problems %q", err, res.Problems)
	}
	if res, err = Archive(context.Background(), f.c, e, TeardownOptions{Force: true}); err != nil || len(res.Errors) > 0 || res.ArchivedTo == "" {
		t.Fatalf("broken --force: %v, %+v", err, res)
	}
	if f.branchExists(f.app, "t1") {
		t.Error("the checked-out branch of a task with a broken task.toml was kept")
	}
}

func TestArchiveFile(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app", "lib"}})
	dir := filepath.Join(f.tasks, "t1")

	res := f.teardown("t1", false, true)
	var af ArchiveFile
	if _, err := toml.DecodeFile(filepath.Join(res.ArchivedTo, MetaDir, ArchiveFileName), &af); err != nil {
		t.Fatal(err)
	}
	projects := filepath.Join(f.env.Home, ".claude", "projects")
	want := []string{
		filepath.Join(projects, ClaudeSlug(dir)),
		filepath.Join(projects, ClaudeSlug(filepath.Join(dir, "app"))),
		filepath.Join(projects, ClaudeSlug(filepath.Join(dir, "lib"))),
	}
	if b, _ := os.ReadFile(filepath.Join(res.ArchivedTo, MetaDir, ArchiveFileName)); strings.Contains(string(b), "absorbed_by") {
		t.Errorf("absorbed_by without a survivor:\n%s", b)
	}
	if af.OriginalPath != dir || af.Archived.IsZero() || !slices.Equal(af.ClaudeTranscripts, want) {
		t.Errorf("archive.toml: %+v, want transcripts %q", af, want)
	}

	// The same name again gets a timestamp; CLAUDE_CONFIG_DIR moves the transcripts.
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(f.env.Root, "claude"))
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	res2 := f.teardown("t1", false, true)
	if !strings.HasPrefix(res2.ArchivedTo, res.ArchivedTo+".") || len(filepath.Base(res2.ArchivedTo)) != len("t1.20060102-150405") {
		t.Errorf("second archive went to %s", res2.ArchivedTo)
	}
	af = ArchiveFile{}
	if _, err := toml.DecodeFile(filepath.Join(res2.ArchivedTo, MetaDir, ArchiveFileName), &af); err != nil {
		t.Fatal(err)
	}
	if len(af.ClaudeTranscripts) != 2 || af.ClaudeTranscripts[0] != filepath.Join(f.env.Root, "claude", "projects", ClaudeSlug(dir)) {
		t.Errorf("with CLAUDE_CONFIG_DIR: %q", af.ClaudeTranscripts)
	}
	if entries, _ := List(f.tasks); len(entries) != 0 {
		t.Errorf("archived tasks are still listed: %d", len(entries))
	}
}

func TestClaudeSlug(t *testing.T) {
	if got := ClaudeSlug("/home/u/my_tasks/fix.foo-2"); got != "-home-u-my-tasks-fix-foo-2" {
		t.Errorf("got %q", got)
	}
}

func TestWithin(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "t1")
	if err := os.MkdirAll(filepath.Join(dir, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{dir: true, filepath.Join(dir, "app"): true, root: false, dir + "x": false} {
		if got := Within(dir, path); got != want {
			t.Errorf("Within(%s) = %v", path, got)
		}
	}
}

func TestTeardownMoreProblems(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app", "lib"}})
	dir := filepath.Join(f.tasks, "t1")
	// app: pushed, then one more local commit.
	app := filepath.Join(dir, "app")
	testutil.Commit(t, app, "a.txt", "a\n", "Pushed")
	testutil.Git(t, app, "push", "--quiet", "origin", "t1")
	testutil.Commit(t, app, "b.txt", "b\n", "Not pushed")
	// An unrecorded linked worktree with unmerged work.
	extra := filepath.Join(dir, "lib-x")
	testutil.Git(t, f.lib, "worktree", "add", "--quiet", "-b", "x", extra)
	testutil.Commit(t, extra, "x.txt", "x\n", "Unmerged")
	// A hand-edited task.toml pointing outside the task.
	if err := Update(dir, func(tf *File) error {
		tf.Worktrees = append(tf.Worktrees, Worktree{Dir: "../other", Repo: "app", Branch: "main"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	res := f.teardown("t1", false, true)
	if !res.Refused || len(res.Problems) != 3 ||
		!hasLine(res.Problems, "app: branch t1 has commits that aren't in origin/main or pushed to origin/t1") ||
		!hasLine(res.Problems, "lib-x: branch x has commits") ||
		!hasLine(res.Problems, `records worktree "../other", which isn't a folder in the task`) {
		t.Fatalf("problems %q", res.Problems)
	}
}

// A tag named like the branch, on a merged commit, must not make unmerged work look safe.
func TestTeardownTagShadowsBranch(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app", "lib"}})
	dir := filepath.Join(f.tasks, "t1")
	for _, repo := range []string{f.app, f.lib} {
		testutil.Git(t, repo, "tag", "t1", "origin/main")
	}
	testutil.Commit(t, filepath.Join(dir, "app"), "a.txt", "a\n", "Unmerged, checked out")
	lib := filepath.Join(dir, "lib")
	testutil.Commit(t, lib, "b.txt", "b\n", "Unmerged, recorded only")
	testutil.Git(t, lib, "switch", "--quiet", "-c", "other", "origin/main")

	res := f.teardown("t1", false, false)
	if !res.Refused || !hasLine(res.Problems, "app: branch t1 has commits") || !hasLine(res.Problems, "lib: branch t1 has commits") {
		t.Fatalf("problems %q", res.Problems)
	}
}

func TestTeardownForceLocked(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	dir := filepath.Join(f.tasks, "t1")
	testutil.Git(t, f.app, "worktree", "lock", filepath.Join(dir, "app"))

	res := f.teardown("t1", true, true)
	if len(res.Errors) > 0 || res.ArchivedTo == "" || f.branchExists(f.app, "t1") {
		t.Fatalf("errors %q, warnings %q", res.Errors, res.Warnings)
	}
	if list := testutil.Git(t, f.app, "worktree", "list"); strings.Contains(list, "t1") {
		t.Errorf("worktree still listed: %s", list)
	}
}

func alive(pid int) bool {
	_, err := procx.Get(pid)
	return err == nil
}

func TestTeardownLiveSession(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	dir := filepath.Join(f.tasks, "t1")
	dirty := filepath.Join(dir, "app", "dirty.txt")
	writeFile(t, dirty, "dirty\n")
	pid := sessiontest.Start(t, sessiontest.Sleep)
	sessiontest.Put(t, dir, "s", session.RoleCoordinator, pid)

	// With Stop, the dirty file refuses it before anything is stopped.
	for _, o := range []TeardownOptions{{}, {Force: true}, {Stop: true}} {
		for _, archive := range []bool{true, false} {
			res := f.teardownWith("t1", o, archive)
			if !res.Refused || len(res.Sessions) != 1 || len(res.Problems) != 1 || res.StopResult != nil {
				t.Errorf("%+v, archive %v: %+v", o, archive, res)
			}
		}
	}
	if !alive(pid) || !exists(dirty) || !f.branchExists(f.app, "t1") {
		t.Fatal("a refused teardown changed something")
	}

	if err := os.Remove(dirty); err != nil {
		t.Fatal(err)
	}
	if res := f.teardown("t1", false, true); !res.Refused || len(res.Sessions) != 1 || len(res.Problems) != 0 {
		t.Errorf("without other problems: %+v", res)
	}
	res := f.teardownWith("t1", TeardownOptions{Stop: true}, true)
	if res.Refused || res.StopErr != nil || len(res.StopResult.Stopped) != 1 || len(res.Errors) > 0 || res.ArchivedTo == "" {
		t.Fatalf("with Stop: %+v", res)
	}
	if alive(pid) || exists(dir) {
		t.Error("the session or the folder is still there")
	}
	if r, err := session.Load(res.ArchivedTo, "s"); err != nil || r.EndReason != session.ReasonStopped {
		t.Errorf("the archived record: %+v, %v", r, err)
	}
}

// Nothing is stopped or removed for a program that Stop can't end.
func TestTeardownPaneProgram(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	dir := filepath.Join(f.tasks, "t1")
	pid := sessiontest.Start(t, sessiontest.Sleep)
	sessiontest.Put(t, dir, "s", session.RoleExtra, pid)
	program := "vim"
	pane := func() string { return program }
	for _, o := range []TeardownOptions{{}, {Force: true}, {Stop: true}, {Force: true, Stop: true}} {
		o.PaneProgram = pane
		res := f.teardownWith("t1", o, false)
		if !res.Refused || res.PaneProgram != "vim" || len(res.Sessions) != 1 || res.StopResult != nil {
			t.Errorf("force %v, stop %v: %+v", o.Force, o.Stop, res)
		}
	}
	if !alive(pid) || !exists(filepath.Join(dir, "app", ".git")) {
		t.Fatal("a refused teardown changed something")
	}
	program = ""
	if res := f.teardownWith("t1", TeardownOptions{Stop: true, PaneProgram: pane}, false); res.Refused || exists(dir) {
		t.Errorf("an idle pane: %+v", res)
	}
}

// The program in the pane can be the recorded coordinator, which Stop does end.
func TestTeardownRecordedPaneProgram(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	dir := filepath.Join(f.tasks, "t1")
	pid := sessiontest.Start(t, sessiontest.Sleep)
	sessiontest.Put(t, dir, "s", session.RoleCoordinator, pid)
	other := "vim"
	o := TeardownOptions{PaneProgram: func() string {
		if alive(pid) {
			return "claude"
		}
		return other
	}}
	if res := f.teardownWith("t1", o, false); !res.Refused || res.PaneProgram != "" || len(res.Sessions) != 1 {
		t.Errorf("without stop: %+v", res)
	}
	o.Stop = true
	if res := f.teardownWith("t1", o, false); !res.Refused || res.PaneProgram != "vim" || len(res.StopResult.Stopped) != 1 || !exists(dir) {
		t.Errorf("another program after the stop: %+v", res)
	}
	other = ""
	pid = sessiontest.Start(t, sessiontest.Sleep)
	sessiontest.Put(t, dir, "s2", session.RoleCoordinator, pid)
	if res := f.teardownWith("t1", o, false); res.Refused || len(res.StopResult.Stopped) != 1 || exists(dir) {
		t.Errorf("with stop: %+v", res)
	}
}

func TestTeardownStopForce(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	dir := filepath.Join(f.tasks, "t1")
	writeFile(t, filepath.Join(dir, "app", "dirty.txt"), "dirty\n")
	pid := sessiontest.Start(t, sessiontest.Sleep)
	sessiontest.Put(t, dir, "s", "", pid)

	res := f.teardownWith("t1", TeardownOptions{Force: true, Stop: true}, false)
	if res.Refused || len(res.Problems) != 1 || len(res.Errors) > 0 || alive(pid) || exists(dir) {
		t.Errorf("%+v", res)
	}
}

// The agent commits when it's told to stop, after the first check passed.
func TestTeardownStopChecksAgain(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	dir := filepath.Join(f.tasks, "t1")
	wt := filepath.Join(dir, "app")
	sessiontest.Put(t, dir, "s", session.RoleCoordinator, sessiontest.Start(t, `cd "$1" || exit
trap 'echo work > work.txt; git add work.txt; git commit --quiet -m Work; exit' TERM
echo ready
while :; do sleep 0.05; done`, wt))

	res := f.teardownWith("t1", TeardownOptions{Stop: true}, false)
	if !res.Refused || len(res.Problems) != 1 || !hasLine(res.Problems, "app: branch t1 has commits") {
		t.Fatalf("problems %q, refused %v", res.Problems, res.Refused)
	}
	if len(res.StopResult.Stopped) != 1 || len(res.Sessions) != 0 {
		t.Errorf("%+v", res)
	}
	if !exists(filepath.Join(wt, "work.txt")) || !f.branchExists(f.app, "t1") {
		t.Error("the work is gone")
	}
}

func TestTeardownStopFails(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	dir := filepath.Join(f.tasks, "t1")
	sessiontest.Put(t, dir, "unknown", "", 0)
	// Force is about lost work: it must not end a session mh can't identify.
	res := f.teardownWith("t1", TeardownOptions{Force: true, Stop: true}, false)
	if !res.Refused || len(res.StopResult.Unverified) != 1 || !exists(filepath.Join(dir, "app", ".git")) {
		t.Errorf("unknown process: %+v", res)
	}

	sessiontest.Put(t, dir, "own", "", os.Getpid())
	res, err := Delete(context.Background(), f.c, f.entry("t1"), TeardownOptions{Stop: true})
	if err == nil || !strings.Contains(err.Error(), "runs inside session own") || !exists(filepath.Join(dir, "app", ".git")) {
		t.Errorf("from inside a session: %v, %+v", err, res)
	}
}
