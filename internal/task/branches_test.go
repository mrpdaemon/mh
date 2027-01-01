package task

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// branchTask is task t1 with worktree lib, in a slow_init repo.
type branchTask struct {
	*fixture
	dir, wt string
}

func newBranchTask(t *testing.T) *branchTask {
	t.Helper()
	f := newFixture(t, "slow_init = true\n") // appended to [repos.lib]
	dir := f.new(NewOptions{Name: "t1", Repos: []string{"lib"}}).Dir
	return &branchTask{fixture: f, dir: dir, wt: filepath.Join(dir, "lib")}
}

func (b *branchTask) git(args ...string) string {
	b.t.Helper()
	return testutil.Git(b.t, b.wt, args...)
}

func (b *branchTask) add(name, base string) (*AddedBranch, error) {
	b.t.Helper()
	return AddBranch(context.Background(), b.c, b.entry("t1"), BranchOptions{Repo: "lib", Name: name, Base: base})
}

func (b *branchTask) mustAdd(name, base string) *AddedBranch {
	b.t.Helper()
	res, err := b.add(name, base)
	if err != nil {
		b.t.Fatal(err)
	}
	if got := b.git("branch", "--show-current"); got != res.Branch {
		b.t.Errorf("on %q after adding %s", got, res.Branch)
	}
	return res
}

func (b *branchTask) records() []Branch {
	b.t.Helper()
	f, err := Load(b.dir)
	if err != nil {
		b.t.Fatal(err)
	}
	return f.Branches
}

// state is everything that a refusal must leave alone.
func (b *branchTask) state() string {
	b.t.Helper()
	file, err := os.ReadFile(FilePath(b.dir))
	if err != nil {
		b.t.Fatal(err)
	}
	return fmt.Sprintf("%s\n%v\n", file, typesOf(logged(b.t, b.dir))) +
		testutil.Git(b.t, b.lib, "worktree", "list") + testutil.Git(b.t, b.lib, "branch", "--list", "-v") + b.git("status")
}

func TestAddBranch(t *testing.T) {
	b := newBranchTask(t)
	first := testutil.Commit(t, b.wt, "a.txt", "a\n", "A")
	api := b.mustAdd("api", "")
	want := AddedBranch{Repo: "lib", Dir: "lib", Path: b.wt, Branch: "t1-api", Base: "t1", BaseSHA: first, Created: api.Created}
	if !reflect.DeepEqual(*api, want) || api.Created.IsZero() {
		t.Errorf("got %+v, want %+v", *api, want)
	}
	second := testutil.Commit(t, b.wt, "b.txt", "b\n", "B")
	// The name comes from the task's branch, and the base from what's checked out.
	if ui := b.mustAdd("ui", ""); ui.Branch != "t1-ui" || ui.Base != "t1-api" || ui.BaseSHA != second {
		t.Errorf("a second one: %+v", ui)
	}
	main := testutil.Git(t, b.lib, "rev-parse", "origin/main")
	if side := b.mustAdd("side", "origin/main"); side.Base != "origin/main" || side.BaseSHA != main || b.git("rev-parse", "HEAD") != main {
		t.Errorf("with a base: %+v", side)
	}
	if cfg := testutil.Git(t, b.lib, "config", "--list"); strings.Contains(cfg, "branch.t1-side.") {
		t.Errorf("the branch tracks its base:\n%s", cfg)
	}

	recs := b.records()
	if len(recs) != 3 || recs[0] != (Branch{Repo: "lib", Branch: "t1-api", Base: "t1", BaseSHA: first, Created: api.Created}) ||
		recs[1].Branch != "t1-ui" || recs[2].Branch != "t1-side" {
		t.Errorf("records %+v", recs)
	}
	file, err := os.ReadFile(FilePath(b.dir))
	if err != nil || !strings.HasPrefix(string(file), "schema = 5\n") || !strings.Contains(string(file), "\n[[branches]]\nrepo = \"lib\"\nbranch = \"t1-api\"\nbase = \"t1\"\n") {
		t.Errorf("task.toml, %v:\n%s", err, file)
	}
	evs := logged(t, b.dir)
	if got := typesOf(evs[2:]); !slices.Equal(got, []string{events.BranchAdded, events.BranchAdded, events.BranchAdded}) {
		t.Errorf("events %v", got)
	}
	if d := dataOf[events.BranchAddedData](t, evs[2]); d != (events.BranchAddedData{Repo: "lib", Dir: "lib", Branch: "t1-api", Base: "t1", BaseSHA: first}) {
		t.Errorf("event %s", evs[2].Data)
	}

	// Other commands keep the records.
	if _, _, err := AddIssues(b.entry("t1"), []string{"ABC-1"}); err != nil {
		t.Fatal(err)
	}
	if got := b.records(); !reflect.DeepEqual(got, recs) {
		t.Errorf("after add-issue: %+v", got)
	}
}

func TestAddBranchTakesExisting(t *testing.T) {
	b := newBranchTask(t)
	old := testutil.Git(t, b.lib, "rev-parse", "main~1")
	b.git("branch", "t1-api", old)
	if res := b.mustAdd("api", ""); !res.Reused || res.Base != "t1" || res.BaseSHA != b.git("rev-parse", "t1") || b.git("rev-parse", "HEAD") != old {
		t.Errorf("an existing branch: %+v", res)
	}

	// Switched to by hand before.
	b.git("switch", "--quiet", "--create", "t1-ui")
	before := b.state()
	if _, err := b.add("ui", ""); err == nil || !strings.Contains(err.Error(), "has branch t1-ui checked out already; say with --base") {
		t.Errorf("without a base: %v", err)
	}
	if after := b.state(); after != before {
		t.Errorf("the refusal changed something:\n%s\nbefore:\n%s", after, before)
	}
	if res := b.mustAdd("ui", "t1-api"); !res.Reused || res.Base != "t1-api" || res.BaseSHA != old {
		t.Errorf("a checked-out branch: %+v", res)
	}

	// One that's only on origin isn't taken.
	testutil.Git(t, b.lib, "push", "--quiet", "origin", "main~1:refs/heads/t1-remote")
	tip := b.git("rev-parse", "t1")
	if res := b.mustAdd("remote", "t1"); res.Reused || b.git("rev-parse", "HEAD") != tip || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "origin/t1-remote exists too") {
		t.Errorf("a remote branch: %+v", res)
	}
}

func TestAddBranchRefusals(t *testing.T) {
	lock := func(b *branchTask) {
		path := BuilderLockPath(b.dir, "lib")
		mkdir(b.t, filepath.Dir(path))
		l, ok, err := fsx.TryLock(path)
		if err != nil || !ok {
			b.t.Fatal(ok, err)
		}
		b.t.Cleanup(func() { l.Close() })
	}
	rebase := func(b *branchTask) {
		testutil.Commit(b.t, b.wt, "a.txt", "mine\n", "Mine")
		b.git("branch", "other", "HEAD~1")
		b.git("switch", "--quiet", "other")
		testutil.Commit(b.t, b.wt, "a.txt", "other\n", "Other")
		b.git("switch", "--quiet", "t1")
		if err := exec.Command("git", "-C", b.wt, "rebase", "--quiet", "other").Run(); err == nil {
			b.t.Fatal("the rebase has no conflict")
		}
		b.git("reset", "--quiet", "--hard") // so that only the rebase is in the way
	}
	// cleanMerge leaves an unfinished merge on branch that changes no file.
	cleanMerge := func(b *branchTask, branch string) {
		b.git("switch", "--quiet", "--create", "other", "t1")
		b.git("commit", "--quiet", "--allow-empty", "-m", "Empty")
		b.git("switch", "--quiet", branch)
		b.git("merge", "--quiet", "--no-ff", "--no-commit", "other")
		if status := b.git("status", "--porcelain"); status != "" {
			b.t.Fatalf("the merge isn't clean: %s", status)
		}
	}
	for _, tc := range []struct {
		name  string
		setup func(b *branchTask)
		o     BranchOptions
		want  string
	}{
		{"unknown repo", nil, BranchOptions{Repo: "zzz"}, `no repo named "zzz"`},
		{"no worktree", nil, BranchOptions{Repo: "app"}, "the task has no worktree app; mh task add-repo t1 app adds it"},
		{"untracked file", func(b *branchTask) { writeFile(b.t, filepath.Join(b.wt, "x"), "") }, BranchOptions{}, "lib has uncommitted changes"},
		{"changed file", func(b *branchTask) { writeFile(b.t, filepath.Join(b.wt, "file.txt"), "x\n") }, BranchOptions{}, "lib has uncommitted changes"},
		{"rebase", rebase, BranchOptions{Base: "t1"}, "lib has an unfinished rebase; finish or abort it first"},
		{"bisect", func(b *branchTask) { b.git("bisect", "start", "HEAD", "HEAD~1") }, BranchOptions{Base: "t1"}, "lib has an unfinished bisect"},
		{"bisect from a detached HEAD", func(b *branchTask) {
			b.git("switch", "--quiet", "--detach")
			b.git("bisect", "start", "HEAD", "HEAD~1")
		}, BranchOptions{Base: "t1"}, "lib has an unfinished bisect"},
		{"merge", func(b *branchTask) { cleanMerge(b, "t1") }, BranchOptions{}, "lib has an unfinished merge"},
		{"merge on the branch itself", func(b *branchTask) {
			b.git("branch", "t1-x")
			cleanMerge(b, "t1-x")
		}, BranchOptions{Base: "t1"}, "lib has an unfinished merge"},
		{"branch without commits", func(b *branchTask) { b.git("switch", "--quiet", "--orphan", "t1-x") }, BranchOptions{Base: "t1"},
			"lib has branch t1-x checked out, which has no commits yet"},
		{"builder", lock, BranchOptions{}, "a builder is running in lib"},
		{"detached", func(b *branchTask) { b.git("switch", "--quiet", "--detach") }, BranchOptions{}, "lib has no branch checked out; say with --base"},
		{"unknown base", nil, BranchOptions{Base: "nope"}, "base nope not found"},
		{"its own base", nil, BranchOptions{Base: "t1-x"}, "can't be its own base"},
		{"invalid branch", nil, BranchOptions{Name: "x.lock"}, `invalid branch name "t1-x.lock"`},
		{"recorded for a worktree of the task", func(b *branchTask) {
			b.record("t1", Worktree{Dir: "lib-x", Repo: "lib", Branch: "t1-x"})
		}, BranchOptions{}, "branch t1-x of lib is already used by this task's worktree lib-x"},
		{"recorded already", func(b *branchTask) { b.mustAdd("x", ""); b.git("switch", "--quiet", "t1") }, BranchOptions{},
			"branch t1-x of lib is already recorded in this task, for worktree lib"},
		{"another task's worktree", func(b *branchTask) {
			b.new(NewOptions{Name: "t1-x", Repos: []string{"lib"}})
		}, BranchOptions{}, "branch t1-x of lib belongs to task t1-x"},
		{"another task's record", func(b *branchTask) {
			b.new(NewOptions{Name: "t2"})
			b.recordBranch("t2", Branch{Repo: "lib", Branch: "t1-x"})
		}, BranchOptions{}, "branch t1-x of lib belongs to task t2"},
		{"ref directory", func(b *branchTask) { b.git("branch", "t1-x/old") }, BranchOptions{}, "clashes with existing branch t1-x/old"},
		{"checked out elsewhere", func(b *branchTask) {
			b.git("worktree", "add", "--quiet", "-b", "t1-x", filepath.Join(b.env.Root, "elsewhere"))
		}, BranchOptions{}, "t1-x"},
		{"another repo's worktree", func(b *branchTask) {
			b.git("worktree", "move", b.wt, filepath.Join(b.env.Root, "moved"))
			testutil.Git(b.t, b.app, "worktree", "add", "--quiet", "-b", "wrong", b.wt)
		}, BranchOptions{}, "not of lib's main checkout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBranchTask(t)
			if tc.setup != nil {
				tc.setup(b)
			}
			if tc.o.Repo == "" {
				tc.o.Repo = "lib"
			}
			if tc.o.Name == "" {
				tc.o.Name = "x"
			}
			before := b.state()
			res, err := AddBranch(context.Background(), b.c, b.entry("t1"), tc.o)
			if err == nil || res != nil || !strings.Contains(err.Error(), tc.want) || !strings.HasSuffix(err.Error(), " (nothing was changed)") {
				t.Errorf("got %+v, %v; want %q", res, err, tc.want)
			}
			if after := b.state(); after != before {
				t.Errorf("the refusal changed something:\n%s\nbefore:\n%s", after, before)
			}
		})
	}
}

func (f *fixture) record(name string, w Worktree) {
	f.t.Helper()
	if err := record(filepath.Join(f.tasks, name), w); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) recordBranch(name string, b Branch) {
	f.t.Helper()
	err := Update(filepath.Join(f.tasks, name), func(tf *File) error {
		tf.Branches = append(tf.Branches, b)
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

func TestAddBranchFolderGone(t *testing.T) {
	b := newBranchTask(t)
	removeAll(t, b.wt)
	if _, err := b.add("x", ""); err == nil || !strings.Contains(err.Error(), "the folder of worktree lib is gone; mh task add-repo t1 lib creates it again") {
		t.Errorf("got %v", err)
	}
	if b.branchExists(b.lib, "t1-x") || len(b.records()) > 0 {
		t.Error("the refusal left a branch or a record")
	}
}

// git has switched by the time that a post-checkout hook fails.
func TestAddBranchFailingHook(t *testing.T) {
	b := newBranchTask(t)
	hook := filepath.Join(b.lib, ".git", "hooks", "post-checkout")
	writeFile(t, hook, "#!/bin/sh\necho hook says no >&2\nexit 1\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	if res := b.mustAdd("x", ""); len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "hook says no") || len(b.records()) != 1 {
		t.Errorf("got %+v, records %+v", res, b.records())
	}
}

// Running the command that the error names records the branch.
func TestAddBranchCantRecord(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	b := newBranchTask(t)
	mkdir(t, filepath.Dir(BuilderLockPath(b.dir, "lib")))
	meta := filepath.Join(b.dir, MetaDir)
	if err := os.Chmod(meta, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(meta, 0o755) })
	_, err := b.add("x", "")
	if err == nil || !strings.HasPrefix(err.Error(), "lib is on branch t1-x now, but the task doesn't record it: ") || !strings.HasSuffix(err.Error(), "; run this again with --base t1") {
		t.Errorf("got %v", err)
	}
	if err := os.Chmod(meta, 0o755); err != nil {
		t.Fatal(err)
	}
	if res := b.mustAdd("x", "t1"); !res.Reused || len(b.records()) != 1 {
		t.Errorf("again: %+v, records %+v", res, b.records())
	}
}

// The other commands that record a branch know those of add-branch.
func TestGuardKnowsBranches(t *testing.T) {
	b := newBranchTask(t)
	b.mustAdd("x", "")
	b.git("switch", "--quiet", "t1")
	if r := b.new(NewOptions{Name: "t1-x", Repos: []string{"lib"}}).Repos[0]; r.Outcome != Failed || !strings.Contains(r.Reason, "branch t1-x of lib belongs to task t1 ") {
		t.Errorf("task new: %+v", r)
	}
	b.c.Repos["lib"].SlowInit = false
	r, err := AddWorktree(context.Background(), b.c, b.entry("t1"), WorktreeOptions{Repo: "lib", Name: "x"}, Stdio{Out: &bytes.Buffer{}})
	if err != nil || r.Outcome != Failed || !strings.Contains(r.Reason, "already recorded in this task, for worktree lib") {
		t.Errorf("add-worktree: %+v, %v", r, err)
	}
	// The same name in another repo is something else.
	if r := b.new(NewOptions{Name: "t1-x", Repos: []string{"app"}}).Repos[0]; r.Outcome != Ready {
		t.Errorf("another repo: %+v", r)
	}
}

func TestLoadBranches(t *testing.T) {
	dir := t.TempDir()
	const rest = "name = \"t1\"\n[roles.coordinator]\nharness = \"claude-code\"\n[[branches]]\nrepo = \"app\"\nbranch = \"t1-x\"\nbase = \"t1\"\nbase_sha = \"4f1c\"\ncreated = 2026-12-20T10:00:00Z\n"
	writeTaskFile(t, dir, "schema = 4\n"+rest)
	want := []Branch{{Repo: "app", Branch: "t1-x", Base: "t1", BaseSHA: "4f1c", Created: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)}}
	if f, err := Load(dir); err != nil || !reflect.DeepEqual(f.Branches, want) {
		t.Errorf("schema 4: %+v, %v", f, err)
	}
	writeTaskFile(t, dir, "schema = 3\n"+rest)
	if f, err := Load(dir); err != nil || f.Branches != nil {
		t.Errorf("schema 3: %+v, %v", f, err)
	}
	if err := Update(dir, func(*File) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if file, err := os.ReadFile(FilePath(dir)); err != nil || !strings.HasPrefix(string(file), "schema = 5\n") || strings.Contains(string(file), "branches") {
		t.Errorf("schema 3 written as, %v:\n%s", err, file)
	}
}

func TestBranchesIn(t *testing.T) {
	b := newBranchTask(t)
	ctx := context.Background()
	b.mustAdd("api", "")
	b.mustAdd("gone", "")
	b.mustAdd("ui", "t1-api")
	b.git("branch", "--quiet", "-D", "t1-gone")
	b.git("branch", "unrelated")
	testutil.Git(t, b.lib, "worktree", "add", "--quiet", filepath.Join(b.dir, "extra"), "t1-api")
	testutil.Git(t, b.lib, "worktree", "add", "--quiet", "-b", "by-hand", filepath.Join(b.dir, "hand"))
	testutil.Git(t, b.lib, "worktree", "add", "--quiet", "-b", "outside", filepath.Join(b.env.Root, "outside"))
	testutil.Git(t, b.app, "worktree", "add", "--quiet", "-b", "t1", filepath.Join(b.dir, "app"))
	writeFile(t, filepath.Join(b.dir, "broken", ".git"), "gitdir: /nowhere\n")

	list := func(repo, main string) string {
		t.Helper()
		branches, err := BranchesIn(ctx, b.c, b.dir, b.entry("t1").File, repo, main)
		if err != nil {
			t.Fatal(err)
		}
		described, err := Describe(ctx, b.c, b.entry("t1")).BranchesIn(ctx, b.c, b.entry("t1").File, repo, main)
		if err != nil || !reflect.DeepEqual(described, branches) {
			t.Errorf("%s after Describe: %+v, %v; want %+v", repo, described, err, branches)
		}
		var lines []string
		for _, tb := range branches {
			lines = append(lines, fmt.Sprintf("%s: for %q shared %v from %q in %q exists %v", tb.Name, tb.RecordedFor, tb.Shared, tb.Base, tb.Worktree, tb.Exists))
		}
		return strings.Join(lines, "\n")
	}
	want := strings.Join([]string{
		`t1: for "lib" shared false from "origin/main" in "" exists true`,
		`t1-api: for "lib" shared true from "t1" in "extra" exists true`,
		`t1-gone: for "lib" shared true from "t1-api" in "" exists false`,
		`t1-ui: for "lib" shared true from "t1-api" in "lib" exists true`,
		`by-hand: for "" shared false from "" in "hand" exists true`,
	}, "\n")
	if got := list("lib", b.lib); got != want {
		t.Errorf("lib:\n%s\nwant:\n%s", got, want)
	}
	if got, want := list("app", b.app), `t1: for "" shared false from "" in "app" exists true`; got != want {
		t.Errorf("app:\n%s\nwant:\n%s", got, want)
	}

	// The folder tells the repo even if the config has another name for it, and
	// without the folder, the config does.
	r := b.c.Repos["lib"]
	delete(b.c.Repos, "lib")
	b.c.Repos["renamed"] = r
	if got := list("renamed", b.lib); got != want {
		t.Errorf("renamed:\n%s\nwant:\n%s", got, want)
	}
	delete(b.c.Repos, "renamed")
	b.c.Repos["lib"] = r
	removeAll(t, b.wt)
	if got, want := list("lib", b.lib), strings.Replace(want, `in "lib"`, `in ""`, 1); got != want {
		t.Errorf("without the folder:\n%s\nwant:\n%s", got, want)
	}
	if branches, err := BranchesIn(ctx, b.c, b.dir, nil, "lib", b.lib); err != nil || len(branches) != 2 || branches[0].Name != "t1-api" || branches[1].Name != "by-hand" {
		t.Errorf("without a task.toml: %+v, %v", branches, err)
	}
}

func TestDescribeBranches(t *testing.T) {
	b := newBranchTask(t)
	describe := func() []BranchInfo { return Describe(context.Background(), b.c, b.entry("t1")).Branches }
	if got := describe(); got == nil || len(got) > 0 {
		t.Errorf("without records: %#v", got)
	}
	api, ui := b.mustAdd("api", ""), b.mustAdd("ui", "")
	b.git("switch", "--quiet", "t1-api")
	want := []BranchInfo{
		{Repo: "lib", Branch: "t1-api", Base: "t1", BaseSHA: api.BaseSHA, Created: &api.Created, Exists: true, Worktree: "lib"},
		{Repo: "lib", Branch: "t1-ui", Base: "t1-api", BaseSHA: ui.BaseSHA, Created: &ui.Created, Exists: true},
	}
	if got := describe(); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	b.git("branch", "--quiet", "-D", "t1-ui")
	want[1].Exists = false
	if got := describe(); !reflect.DeepEqual(got, want) {
		t.Errorf("after a deletion: got %+v\nwant %+v", got, want)
	}
	delete(b.c.Repos, "lib") // the folder still leads to the repo
	if got := describe(); !reflect.DeepEqual(got, want) {
		t.Errorf("unregistered: got %+v\nwant %+v", got, want)
	}
	removeAll(t, b.wt)
	if got := describe(); len(got) != 2 || got[0].Error != "mh can't find its repo" || got[0].Exists {
		t.Errorf("without a repo: %+v", got)
	}
}
