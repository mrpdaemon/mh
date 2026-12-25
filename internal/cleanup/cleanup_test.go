package cleanup

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

var ctx = context.Background()

type fixture struct {
	*testing.T
	root, tasks string
	origin, app string
	config      string
	l           *config.Loaded
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	e := testutil.Env(t)
	f := &fixture{T: t, root: e.Root, tasks: filepath.Join(e.Root, "tasks"), origin: testutil.Origin(t), config: e.ConfigFile}
	f.app = testutil.Clone(t, f.origin)
	f.configure("[repos.app]\npath = \"" + f.app + "\"\n")
	return f
}

func (f *fixture) configure(repos string) {
	f.Helper()
	f.write(f.config, "[paths]\ntasks_dir = \""+f.tasks+"\"\n"+repos)
	l, err := config.Load(ctx, config.Options{})
	if err != nil {
		f.Fatal(err)
	}
	f.l = l
}

func (f *fixture) write(path, content string) {
	f.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) git(args ...string) string {
	f.Helper()
	return testutil.Git(f, f.app, args...)
}

// new creates a task and returns its folder.
func (f *fixture) new(name string, repos ...string) string {
	f.Helper()
	o := task.NewOptions{Name: name, Repos: repos}
	o.Stdio.Out = &bytes.Buffer{}
	res, err := task.New(ctx, f.l, o)
	if err != nil || res.Failed() {
		f.Fatal(res, err)
	}
	return res.Dir
}

func (f *fixture) archive(name string) {
	f.Helper()
	e, err := task.Find(ctx, f.l.Config, name, "")
	if err != nil {
		f.Fatal(err)
	}
	if res, err := task.Archive(ctx, f.l.Config, e, task.TeardownOptions{Force: true}); err != nil || res.ArchivedTo == "" {
		f.Fatal(res, err)
	}
}

// worktree adds a worktree by hand on a new branch with one commit.
func (f *fixture) worktree(path, branch string) string {
	f.Helper()
	f.git("worktree", "add", "--quiet", "--no-track", "-b", branch, path, "origin/main")
	testutil.Commit(f, path, branch+".txt", branch+"\n", "Add "+branch)
	return path
}

func (f *fixture) inspect(repos ...string) *Report {
	f.Helper()
	rep, err := Inspect(ctx, f.l.Config, repos)
	if err != nil {
		f.Fatal(err)
	}
	return rep
}

// app is the report on repo app alone.
func (f *fixture) inspectApp() *Repo {
	f.Helper()
	return f.inspect("app").Repos[0]
}

func branch(t *testing.T, r *Repo, name string) Branch {
	t.Helper()
	i := slices.IndexFunc(r.Branches, func(b Branch) bool { return b.Branch == name })
	if i < 0 {
		t.Fatalf("no branch %s in %+v", name, r.Branches)
	}
	return r.Branches[i]
}

func TestUnknownRepoFetchesNothing(t *testing.T) {
	f := newFixture(t)
	testutil.Git(t, f.origin, "branch", "theirs", "main")
	if rep, err := Inspect(ctx, f.l.Config, []string{"app", "nope"}); rep != nil || err == nil || err.Error() != `no repo named "nope"` {
		t.Errorf("%+v, %v", rep, err)
	}
	if out := f.git("for-each-ref", "refs/remotes/origin/theirs"); out != "" {
		t.Errorf("fetched %s", out)
	}
}

func TestPushed(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree(filepath.Join(f.root, "wt"), "b")
	verdict := func(want string, commits, warnings int) {
		t.Helper()
		r := f.inspectApp()
		if b := branch(t, r, "b"); b.Verdict != want || b.Commits != commits || len(r.Warnings) != warnings {
			t.Errorf("%s (%d commits), warnings %q; want %s (%d), %d warnings", b.Verdict, b.Commits, r.Warnings, want, commits, warnings)
		}
	}
	verdict("unique", 1, 0)
	testutil.Git(t, wt, "push", "--quiet", "origin", "b")
	verdict("pushed", 0, 0)
	testutil.Commit(t, wt, "more.txt", "x\n", "Not pushed")
	verdict("unique", 1, 0)
	testutil.Git(t, wt, "push", "--quiet", "origin", "b")

	// Someone else force-pushed the branch, without these commits.
	testutil.Git(t, f.origin, "update-ref", "refs/heads/b", "main")
	verdict("unique", 2, 0)
	testutil.Git(t, wt, "push", "--quiet", "origin", "b")
	testutil.Git(t, f.origin, "update-ref", "-d", "refs/heads/b")
	verdict("unique", 2, 0)
	f.git("remote", "set-url", "origin", f.origin+"-gone")
	verdict("pushed", 0, 1)
}

func TestNoTarget(t *testing.T) {
	f := newFixture(t)
	f.worktree(filepath.Join(f.root, "wt"), "b")
	f.configure("[repos.app]\npath = \"" + f.app + "\"\ndefault_branch = \"trunk\"\n")
	r := f.inspectApp()
	if b := branch(t, r, "main"); b.Verdict != "unique" || b.Commits != 0 || !slices.Equal(b.Worktrees, []string{f.app}) {
		t.Errorf("main: %+v", b)
	}
	if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "there's no origin/trunk") {
		t.Errorf("warnings %q", r.Warnings)
	}
}

func TestOwners(t *testing.T) {
	f := newFixture(t)
	f.configure("[repos.app]\npath = \"" + f.app + "\"\n[repos.lib]\npath = \"" + testutil.Clone(t, testutil.Origin(t)) + "\"\n")
	// The same task name twice, so that the second folder gets a timestamp.
	for range 2 {
		f.new("twice", "app")
		f.archive("twice")
	}
	first := filepath.Join(f.tasks, task.ArchivedDir, "twice", ".mh")
	f.write(filepath.Join(first, "task.toml"), "schema = 1\nname = \"older\"\n[[worktrees]]\ndir = \"app\"\nrepo = \"app\"\nbranch = \"twice\"\n")
	f.write(filepath.Join(first, "archive.toml"), "original_path = \"x\"\narchived = 2020-01-01T00:00:00Z\n")
	f.new("libonly", "lib")
	active := f.new("active", "app")
	f.git("branch", "twice", "origin/main")
	f.git("branch", "libonly", "origin/main") // recorded for another repo

	r := f.inspectApp()
	if b := branch(t, r, "twice"); b.Owner != "twice" || b.OwnerState != OwnerArchived || b.Verdict != "landed" || b.ReadyToArchive {
		t.Errorf("recorded by two archived tasks: %+v", b)
	}
	if b := branch(t, r, "libonly"); b.Owner != "" || b.OwnerState != "" {
		t.Errorf("recorded for another repo: %+v", b)
	}
	if len(r.Branches) != 2 || r.ActiveWorktrees != 1 {
		t.Errorf("report %+v", r)
	}

	// An active task owns what it recorded, also under the repo's earlier name, and
	// what's checked out in its folder.
	testutil.Git(t, filepath.Join(active, "app"), "checkout", "--quiet", "twice")
	f.configure("[repos.renamed]\npath = \"" + f.app + "\"\n")
	r = f.inspect().Repos[0]
	if len(r.Branches) != 1 || r.Branches[0].Branch != "libonly" {
		t.Errorf("branches %+v, want only libonly", r.Branches)
	}

	// Without its folder, the worktree still counts as the task's.
	if err := os.RemoveAll(filepath.Join(active, "app")); err != nil {
		t.Fatal(err)
	}
	if r = f.inspect().Repos[0]; len(r.Worktrees) != 0 || r.ActiveWorktrees != 1 || len(r.Branches) != 1 {
		t.Errorf("missing folder of an active task: %+v", r)
	}
}

func TestScanKeepsWhatIsActive(t *testing.T) {
	f := newFixture(t)
	dir := f.new("t1", "app")
	rep, _, err := scan(ctx, f.l.Config, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := rep.Repos[0]
	if len(r.Worktrees) != 1 || r.Worktrees[0].Class != ClassActive || r.Worktrees[0].Path != filepath.Join(dir, "app") {
		t.Errorf("worktrees %+v", r.Worktrees)
	}
	if b := branch(t, r, "t1"); b.Owner != "t1" || b.OwnerState != OwnerActive || b.Verdict != "" || len(b.Worktrees) != 1 {
		t.Errorf("branch %+v", b)
	}
}

// TestReadyAfterEveryFetch has a task whose last landing only shows after its
// second repo is fetched.
func TestReadyAfterEveryFetch(t *testing.T) {
	f := newFixture(t)
	origin := testutil.Origin(t)
	f.configure("[repos.app]\npath = \"" + f.app + "\"\n[repos.lib]\npath = \"" + testutil.Clone(t, origin) + "\"\n")
	dir := f.new("t1", "app", "lib")
	f.write(filepath.Join(dir, "progress.md"), "---\nphase: done\napproved: 2026-12-18\n---\n")
	testutil.Commit(t, filepath.Join(dir, "lib"), "work.txt", "x\n", "Work")
	testutil.Git(t, filepath.Join(dir, "lib"), "push", "--quiet", origin, "HEAD:main") // by URL, so origin/main stays behind
	rep := f.inspect()
	for _, r := range rep.Repos {
		if b := branch(t, r, "t1"); !b.ReadyToArchive || b.Verdict != "landed" {
			t.Errorf("%s: %+v", r.Repo, b)
		}
	}
}

// TestLandingOfAnotherTask has a branch that only an archived task's landing explains.
func TestLandingOfAnotherTask(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree(filepath.Join(f.root, "wt"), "step")
	other := testutil.Clone(t, f.origin)
	sha := testutil.Commit(t, other, "step.txt", "step\n", "Squashed")
	testutil.Commit(t, other, "step.txt", "changed\n", "Change it again")
	testutil.Git(t, other, "push", "--quiet", "origin", "main")
	if b := branch(t, f.inspectApp(), "step"); b.Verdict != "unique" {
		t.Fatalf("without a landing: %+v", b)
	}
	f.new("t1", "app")
	f.archive("t1")
	meta := filepath.Join(f.tasks, task.ArchivedDir, "t1", ".mh")
	f.write(filepath.Join(meta, "landings.toml"), "[[landings]]\nrepo = \"app\"\nworktree = \"app\"\nsha = \""+sha+
		"\"\napproved = \""+testutil.Git(t, wt, "rev-parse", "HEAD")+"\"\nlanded = 2026-12-24T18:04:05Z\n")
	if b := branch(t, f.inspectApp(), "step"); b.Verdict != "landed" {
		t.Errorf("with the landing: %+v", b)
	}
	f.write(filepath.Join(meta, "landings.toml"), "not toml [")
	rep := f.inspect()
	if len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "checking without its landings") {
		t.Errorf("warnings %q", rep.Warnings)
	}
}

func TestUnreadableTasks(t *testing.T) {
	f := newFixture(t)
	// An archived v2-style task has no task.toml, which is fine.
	f.worktree(filepath.Join(f.tasks, "v2", "app"), "v2")
	if r := f.inspectApp(); r.ActiveWorktrees != 1 || len(r.Branches) != 0 {
		t.Errorf("unmanaged task: %+v", r)
	}
	f.archive("v2")
	if rep := f.inspect(); len(rep.Warnings) != 0 {
		t.Errorf("warnings %q", rep.Warnings)
	}

	dir := f.new("broken", "app")
	f.git("branch", "recorded", "origin/main")
	f.write(task.FilePath(dir), "not toml [")
	f.write(task.FilePath(filepath.Join(f.tasks, task.ArchivedDir, "gone")), "not toml [")
	rep := f.inspect()
	if len(rep.Warnings) != 2 || !strings.HasPrefix(rep.Warnings[0], "active task broken: ") || !strings.HasPrefix(rep.Warnings[1], "archived task gone: ") {
		t.Errorf("warnings %q", rep.Warnings)
	}
	if r := rep.Repos[0]; len(r.Branches) != 1 || r.Branches[0].Branch != "recorded" || r.ActiveWorktrees != 1 {
		t.Errorf("what's checked out in its folder is still its own: %+v", r)
	}
}

func TestBranchInRebase(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree(filepath.Join(f.root, "wt"), "b")
	testutil.Commit(t, f.app, "b.txt", "conflict\n", "Conflict")
	cmd := exec.Command("git", "-C", wt, "rebase", "--quiet", "main")
	if err := cmd.Run(); err == nil {
		t.Fatal("the rebase has no conflict")
	}
	r := f.inspectApp()
	if b := branch(t, r, "b"); !slices.Equal(b.Worktrees, []string{wt}) {
		t.Errorf("branch %+v", b)
	}
	if w := r.Worktrees[0]; w.Branch != "" || w.Verdict != "unique" || !w.Dirty {
		t.Errorf("worktree %+v", w)
	}
}

func TestWorktreeClasses(t *testing.T) {
	f := newFixture(t)
	archived := filepath.Join(f.tasks, task.ArchivedDir)
	missing := f.worktree(filepath.Join(archived, "a"), "a")
	f.worktree(filepath.Join(f.tasks, "no-task", "deep", "b"), "b")
	whole := f.worktree(filepath.Join(f.tasks, "whole", "c"), "c")
	kept := f.worktree(filepath.Join(f.tasks, "kept", "d"), "d")
	f.write(task.FilePath(filepath.Join(f.tasks, "kept")), "schema = 1\nname = \"kept\"\n")
	hollow := f.worktree(filepath.Join(f.app, "hollow"), "e") // in the main checkout, where git would find that repo
	for _, dir := range []string{missing, filepath.Dir(whole), kept, filepath.Join(hollow, ".git")} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	// tasks_dir moved, with a symlink left behind, so git's records lead through that.
	moved := filepath.Join(f.root, "moved")
	if err := os.Rename(f.tasks, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, f.tasks); err != nil {
		t.Fatal(err)
	}
	r := f.inspectApp()
	got := map[string]string{}
	for _, w := range r.Worktrees {
		got[w.Branch] = w.Class + " " + w.Error
		if w.Dirty || w.Ignored > 0 {
			t.Errorf("state of %+v", w)
		}
	}
	for b, want := range map[string]string{"a": "archived missing", "b": "elsewhere ", "c": "prunable ",
		"e": "elsewhere not a git worktree any more: its .git file is gone"} {
		if got[b] != want {
			t.Errorf("%s: %q, want %q", b, got[b], want)
		}
	}
	if len(got) != 4 || r.ActiveWorktrees != 1 {
		t.Errorf("worktrees %+v, %d active", got, r.ActiveWorktrees)
	}
	for _, b := range r.Branches {
		if len(b.Worktrees) != 1 {
			t.Errorf("%s is in use in %q", b.Branch, b.Worktrees)
		}
	}
}

// TestNotInspected has folders with files in them that git can't answer for.
// None may look clean, or like a stale record.
func TestNotInspected(t *testing.T) {
	const noGit = "not a git worktree any more: its .git file is gone"
	for _, tc := range []struct {
		name   string
		damage func(f *fixture, wt string)
		want   string
	}{
		{"no .git", func(f *fixture, wt string) { f.remove(filepath.Join(wt, ".git")) }, noGit},
		{"no .git, locked", func(f *fixture, wt string) {
			f.git("worktree", "lock", wt)
			f.remove(filepath.Join(wt, ".git"))
		}, noGit},
		{"broken .git", func(f *fixture, wt string) { f.write(filepath.Join(wt, ".git"), "junk") }, "invalid gitfile"},
		{"another repo", func(f *fixture, wt string) {
			f.remove(wt)
			testutil.Git(f, f.root, "clone", "--quiet", f.origin, wt)
		}, "belongs to another repo"},
		{"another worktree moved there", func(f *fixture, wt string) {
			other := f.worktree(filepath.Join(f.root, "other"), "other")
			f.remove(wt)
			if err := os.Rename(other, wt); err != nil {
				f.Fatal(err)
			}
		}, "its .git file is that of another worktree record: "},
		{"unreadable", func(f *fixture, wt string) { f.lock(wt) }, "permission denied"},
		{"unreadable subfolder", func(f *fixture, wt string) {
			f.write(filepath.Join(wt, "sub", "new.txt"), "x")
			f.lock(filepath.Join(wt, "sub"))
		}, "ermission denied"},
	} {
		for _, where := range []string{ClassArchived, ClassElsewhere, ClassActive} {
			t.Run(tc.name+", "+where, func(t *testing.T) {
				f := newFixture(t)
				wt := map[string]string{ClassArchived: filepath.Join(f.tasks, task.ArchivedDir, "t0", "wt"), ClassElsewhere: filepath.Join(f.root, "wt"),
					ClassActive: filepath.Join(f.tasks, "t0", "wt")}[where]
				if where == ClassActive {
					f.write(task.FilePath(filepath.Dir(wt)), "schema = 1\nname = \"t0\"\n")
				}
				f.worktree(wt, "b")
				f.write(filepath.Join(wt, "new.txt"), "x")
				tc.damage(f, wt)
				rep, _, err := scan(ctx, f.l.Config, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				r := rep.Repos[0]
				i := slices.IndexFunc(r.Worktrees, func(w Worktree) bool { return w.Path == wt })
				if i < 0 {
					t.Fatalf("no %s in %+v", wt, r.Worktrees)
				}
				w := r.Worktrees[i]
				if w.Class != where {
					t.Errorf("class %s", w.Class)
				}
				// The files of an active task's worktrees aren't looked at.
				if where != ClassActive || tc.name != "unreadable subfolder" {
					if !strings.Contains(w.Error, tc.want) {
						t.Errorf("error %q, want %q", w.Error, tc.want)
					}
					if where == ClassActive && (len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], tc.want)) {
						t.Errorf("warnings %q", r.Warnings)
					}
				}
				if b := branch(t, r, "b"); !slices.Contains(b.Worktrees, wt) {
					t.Errorf("b is in use in %q", b.Worktrees)
				}
			})
		}
	}
}

func (f *fixture) remove(path string) {
	f.Helper()
	if err := os.RemoveAll(path); err != nil {
		f.Fatal(err)
	}
}

// lock makes a folder unreadable until the test ends.
func (f *fixture) lock(dir string) {
	f.Helper()
	if os.Geteuid() == 0 {
		f.Skip("root can read everything")
	}
	if err := os.Chmod(dir, 0); err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
}

func TestMissingCheckouts(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree(filepath.Join(f.root, "wt"), "b")
	f.configure("[repos.gone]\npath = \"" + f.app + "-gone\"\n[repos.linked]\npath = \"" + wt + "\"\n")
	rep := f.inspect()
	for i, warnings := range []int{0, 1} {
		r := rep.Repos[i]
		if !r.Missing || len(r.Warnings) != warnings || r.Worktrees == nil || r.Branches == nil {
			t.Errorf("%+v", r)
		}
	}
}

func TestCancelled(t *testing.T) {
	f := newFixture(t)
	c, cancel := context.WithCancel(ctx)
	cancel()
	if rep, err := Inspect(c, f.l.Config, nil); err == nil || rep != nil {
		t.Errorf("%+v, %v", rep, err)
	}
}

// unfinished leaves a rebase or a bisect of branch in the worktree at wt, with
// nothing for git status to show, and returns the autostash if there is one.
func (f *fixture) unfinished(how, wt string) string {
	f.Helper()
	if how == "bisect" {
		testutil.Git(f, wt, "bisect", "start", "HEAD", "HEAD~1")
		testutil.Git(f, wt, "checkout", "--quiet", "--detach", "origin/main")
		return ""
	}
	args := []string{"-C", wt, "rebase", "--quiet", "--interactive", "HEAD~1"}
	if how == "autostash" {
		args = append(args, "--autostash")
		f.write(filepath.Join(wt, "file.txt"), "not committed\n")
	}
	cmd := exec.Command("git", args...)
	cmd.Env = append(os.Environ(), "GIT_SEQUENCE_EDITOR=sed -i.bak s/^pick/edit/")
	if out, err := cmd.CombinedOutput(); err != nil {
		f.Fatalf("rebase: %v: %s", err, out)
	}
	b, err := os.ReadFile(filepath.Join(testutil.Git(f, wt, "rev-parse", "--absolute-git-dir"), "rebase-merge", "autostash"))
	if (err == nil) != (how == "autostash") {
		f.Fatalf("autostash: %v", err)
	}
	return strings.TrimSpace(string(b))
}

// TestUnfinishedInDamagedWorktree has a branch that only git's record of a
// worktree says is in use.
func TestUnfinishedInDamagedWorktree(t *testing.T) {
	for _, how := range []string{"rebase", "bisect", "autostash"} {
		for _, damage := range []string{"folder", ".git"} {
			for _, active := range []bool{false, true} {
				name := how + ", no " + damage
				if active {
					name += ", active"
				}
				t.Run(name, func(t *testing.T) {
					f := newFixture(t)
					wt := filepath.Join(f.root, "wt")
					if active {
						wt = filepath.Join(f.new("t1"), "wt")
					}
					f.worktree(wt, "b")
					f.git("push", "--quiet", "origin", "b")
					f.git("branch", "other", "origin/main")
					stash := f.unfinished(how, wt)
					if damage == "folder" {
						f.remove(wt)
					} else {
						f.remove(filepath.Join(wt, ".git"))
					}

					rep, _, err := scan(ctx, f.l.Config, nil, nil)
					if err != nil {
						t.Fatal(err)
					}
					r := rep.Repos[0]
					b := branch(t, r, "b")
					if !slices.Equal(b.Worktrees, []string{wt}) || (b.OwnerState == OwnerActive) != active {
						t.Errorf("branch %+v", b)
					}
					if w := r.Worktrees[0]; !active && (w.Autostash != stash || w.Dirty != (stash != "" && damage != "folder")) {
						t.Errorf("worktree %+v, want autostash %q", w, stash)
					}

					want := "in use in " + wt
					if active {
						want = "belongs to active task t1"
					}
					before := f.refs()
					for _, force := range []bool{false, true} {
						p := f.check(Request{Branches: app("other", "b"), Force: force})
						if len(p.Problems) != 1 || p.Problems[0].Item != "app:b" || !strings.HasPrefix(p.Problems[0].Message, want) {
							t.Errorf("force %v: problems %+v, want %q", force, p.Problems, want)
						}
						if res, err := Delete(ctx, p); err != nil || len(res.Problems) != 1 {
							t.Errorf("%+v, %v", res, err)
						}
					}
					if after := f.refs(); after != before {
						t.Errorf("before:\n%s\nafter:\n%s", before, after)
					}
				})
			}
		}
	}
}

// TestUnreadableRecord has state that mh can't read, which git takes for none at all.
func TestUnreadableRecord(t *testing.T) {
	for _, tc := range []struct {
		name, lock string
		gone       bool
		worktree   bool // git still lists the worktree
	}{
		{"rebase", "rebase-merge", false, true},
		{"rebase, no folder", "rebase-merge", true, true},
		{"all", "", false, false},
		{"all, no folder", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			wt := f.worktree(filepath.Join(f.root, "wt"), "b")
			f.git("branch", "other", "origin/main")
			f.unfinished("rebase", wt)
			if tc.gone {
				f.remove(wt)
			}
			f.lock(filepath.Join(f.app, ".git", "worktrees", "wt", tc.lock))
			r := f.inspectApp()
			if tc.worktree && (len(r.Worktrees) != 1 || !strings.Contains(r.Worktrees[0].Error, "permission denied")) ||
				!tc.worktree && (len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "permission denied")) {
				t.Errorf("report %+v", r)
			}
			p := f.check(Request{Branches: app("other", "b"), Force: true})
			if len(p.Problems) != 1 || !strings.HasPrefix(p.Problems[0].Message, "mh can't tell which branches are in use there: ") {
				t.Errorf("problems %+v", p.Problems)
			}
			if !tc.worktree {
				return
			}
			if p := f.check(Request{Worktrees: []string{wt}, Force: true}); len(p.Problems) != 1 || !strings.HasPrefix(p.Problems[0].Message, "mh can't inspect it: ") {
				t.Errorf("problems with the worktree %+v", p.Problems)
			}
		})
	}
}

// TestArchivedUnreadable has a folder above the worktree that can't be looked into.
func TestArchivedUnreadable(t *testing.T) {
	f := newFixture(t)
	old := filepath.Join(f.tasks, task.ArchivedDir, "old")
	f.worktree(filepath.Join(old, "wt"), "b")
	f.lock(old)
	if r := f.inspectApp(); len(r.Worktrees) != 1 || r.Worktrees[0].Class != ClassArchived || !strings.Contains(r.Worktrees[0].Error, "permission denied") {
		t.Errorf("worktrees %+v", r.Worktrees)
	}
}
