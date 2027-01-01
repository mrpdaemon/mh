package cleanup

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func (f *fixture) check(req Request) *Plan {
	f.Helper()
	p, err := Check(ctx, f.l.Config, req)
	if err != nil {
		f.Fatal(err)
	}
	return p
}

// checked is check for a request without problems.
func (f *fixture) checked(req Request) *Plan {
	f.Helper()
	p := f.check(req)
	if len(p.Problems) > 0 {
		f.Fatalf("problems: %+v", p.Problems)
	}
	return p
}

func (f *fixture) refs() string { f.Helper(); return f.git("for-each-ref") + f.git("worktree", "list") }

func app(branches ...string) (targets []Target) {
	for _, b := range branches {
		targets = append(targets, Target{"app", b})
	}
	return targets
}

// TestDeleteChecksAgain changes something between the check and the deletion.
func TestDeleteChecksAgain(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(f *fixture, wt string)
		want   string
	}{
		{"branch moved", func(f *fixture, wt string) { f.git("branch", "--force", "free", "b") }, "app:free: changed since it was checked"},
		{"branch deleted", func(f *fixture, wt string) { f.git("branch", "-D", "free") }, "app:free: no such branch"},
		{"branch checked out", func(f *fixture, wt string) { f.git("checkout", "--quiet", "free") }, "app:free: in use in the main checkout"},
		{"branch taken by a task", func(f *fixture, wt string) {
			dir := f.new("t1", "app")
			f.write(task.FilePath(dir), "schema = 1\nname = \"t1\"\n[[worktrees]]\ndir = \"app\"\nrepo = \"app\"\nbranch = \"free\"\n")
		}, "app:free: belongs to active task t1"},
		{"task broken", func(f *fixture, wt string) { f.write(task.FilePath(filepath.Join(f.tasks, "t1")), "not toml [") }, "active task t1: its task.toml can't be read"},
		{"HEAD moved", func(f *fixture, wt string) { testutil.Commit(f, wt, "more.txt", "x\n", "More") }, ": changed since it was checked"},
		{"worktree dirty", func(f *fixture, wt string) { f.write(filepath.Join(wt, "new.txt"), "x") }, ": has modified or untracked files"},
		{"worktree gone", func(f *fixture, wt string) { f.git("worktree", "remove", wt) }, ": not a worktree of a registered repo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			wt := f.worktree(filepath.Join(f.root, "wt"), "b")
			testutil.Git(t, wt, "checkout", "--quiet", "--detach")
			f.git("branch", "free", "origin/main")
			f.git("branch", "good", "origin/main")
			p := f.checked(Request{Branches: app("free", "good"), Worktrees: []string{wt}, Force: true})
			tc.change(f, wt)
			before := f.refs()
			res, err := Delete(ctx, p)
			if err != nil || len(res.Worktrees)+len(res.Branches) > 0 {
				t.Fatalf("%+v, %v", res, err)
			}
			if len(res.Problems) != 1 || !strings.Contains(res.Problems[0].Item+": "+res.Problems[0].Message, tc.want) {
				t.Errorf("problems %+v, want %q", res.Problems, tc.want)
			}
			if after := f.refs(); after != before {
				t.Errorf("before:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

// TestDeleteExtraWorktreesBranch has a task with a step worktree.
func TestDeleteExtraWorktreesBranch(t *testing.T) {
	f := newFixture(t)
	dir := f.new("t1", "app")
	e, err := task.Find(ctx, f.l.Config, "t1", "")
	if err != nil {
		t.Fatal(err)
	}
	r, err := task.AddWorktree(ctx, f.l.Config, e, task.WorktreeOptions{Repo: "app", Name: "step-2"}, task.Stdio{Out: &bytes.Buffer{}})
	if err != nil || r.Outcome != task.Ready {
		t.Fatalf("add-worktree: %+v, %v", r, err)
	}
	const (
		owned   = "belongs to active task t1"
		archive = ", which is ready to archive: mh task archive t1"
	)
	check := func(main, extra string) {
		t.Helper()
		want := []Problem{{"app:t1", owned + main}, {"app:t1-step-2", owned + extra}}
		if p := f.check(Request{Branches: app("t1", "t1-step-2"), Force: true}); !slices.Equal(p.Problems, want) {
			t.Errorf("problems %+v, want %+v", p.Problems, want)
		}
	}
	check("", "; mh task rm-worktree t1 app-step-2 takes a step worktree out of the task")
	if err := landing.Append(dir, landing.Record{Repo: "app", Worktree: "app-step-2", SHA: strings.Repeat("1", 40), Landed: time.Now()}); err != nil {
		t.Fatal(err)
	}
	check("", "")
	f.write(filepath.Join(dir, "progress.md"), "---\nphase: done\napproved: 2026-01-15\n---\n")
	check(archive, archive)
}

// TestDeleteWithoutFetching checks again by what the remote had the first time.
func TestDeleteWithoutFetching(t *testing.T) {
	f := newFixture(t)
	f.git("worktree", "remove", f.worktree(filepath.Join(f.root, "wt"), "b"))
	f.git("push", "--quiet", "origin", "b")
	f.git("branch", "stale", "b")
	f.git("update-ref", "refs/remotes/origin/stale", "stale")
	if p := f.check(Request{Branches: app("b", "stale")}); len(p.Problems) != 1 || p.Problems[0].Item != "app:stale" {
		t.Fatalf("problems: %+v", p.Problems)
	}
	p := f.checked(Request{Branches: app("b")})
	f.git("remote", "set-url", "origin", f.origin+"-gone")
	if res, err := Delete(ctx, p); err != nil || len(res.Branches) != 1 {
		t.Errorf("%+v, %v", res, err)
	}
}

// TestDeleteStops has a folder that git can't delete, which it only notices halfway.
func TestDeleteStops(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can delete everything")
	}
	f := newFixture(t)
	first := f.worktree(filepath.Join(f.root, "first"), "b")
	wt := f.worktree(filepath.Join(f.root, "wt"), "kept")
	testutil.Git(t, wt, "checkout", "--quiet", "--detach")
	head := testutil.Commit(t, wt, "sub/file.txt", "x\n", "On no branch")
	last := f.worktree(filepath.Join(f.root, "last"), "c")
	if err := os.Chmod(filepath.Join(wt, "sub"), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(wt, "sub"), 0o755) })

	res, err := Delete(ctx, f.checked(Request{Branches: app("b"), Worktrees: []string{first, wt, last}, Force: true}))
	if err == nil || !strings.Contains(err.Error(), "ermission denied") || len(res.Problems) > 0 || len(res.Branches) > 0 || len(res.Worktrees) != 2 {
		t.Fatalf("%+v, %v", res, err)
	}
	// git dropped the record all the same, and nothing else has the commit.
	if lines := res.Restore(); len(lines) != 1 || !strings.HasSuffix(lines[0], " branch restored-"+head[:12]+" "+head) {
		t.Errorf("restore: %q", lines)
	}
	if f.git("branch", "--list", "b", "c") == "" || !strings.Contains(f.git("worktree", "list"), last) {
		t.Error("it went on after the error")
	}
}

func TestDetachedKeepers(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree(filepath.Join(f.root, "wt"), "b")
	testutil.Git(t, wt, "checkout", "--quiet", "--detach")
	twin := filepath.Join(f.root, "twin")
	f.git("worktree", "add", "--quiet", "--detach", twin, "b")
	f.git("branch", "other", "b")
	both := []string{wt, twin}
	if p := f.checked(Request{Worktrees: both}); len(p.Worktrees[0].Lost) > 0 {
		t.Error("lost, with two branches that have it")
	}
	if p := f.check(Request{Branches: app("b"), Worktrees: both}); len(p.Problems) != 1 || p.Problems[0].Item != "app:b" {
		t.Errorf("one branch stays: %+v", p.Problems)
	}
	req := Request{Branches: app("b", "other"), Worktrees: both}
	if p := f.check(req); len(p.Problems) != 4 {
		t.Errorf("no branch stays: %+v", p.Problems)
	}
	req.Force = true
	res, err := Delete(ctx, f.checked(req))
	if err != nil || len(res.Worktrees) != 2 {
		t.Fatalf("%+v, %v", res, err)
	}
	if lines := res.Restore(); len(lines) != 3 { // one for both worktrees
		t.Errorf("restore: %q", lines)
	}
}

func TestStaleRecords(t *testing.T) {
	f := newFixture(t)
	archived := f.worktree(filepath.Join(f.tasks, task.ArchivedDir, "t0", "app"), "a")
	other := f.worktree(filepath.Join(f.root, "other"), "b")
	f.remove(archived)
	f.remove(other)
	// Only the named record goes, and the branch that it has checked out can go too.
	res, err := Delete(ctx, f.checked(Request{Branches: app("a"), Worktrees: []string{archived}, Force: true}))
	if err != nil || len(res.Worktrees) != 1 || len(res.Branches) != 1 {
		t.Fatalf("%+v, %v", res, err)
	}
	if list := f.git("worktree", "list"); strings.Contains(list, archived) || !strings.Contains(list, other) {
		t.Errorf("worktrees: %s", list)
	}
	f.git("worktree", "lock", other)
	if p := f.check(Request{Worktrees: []string{other}, Force: true}); len(p.Problems) != 1 || !strings.HasPrefix(p.Problems[0].Message, "locked") {
		t.Errorf("a locked record: %+v", p.Problems)
	}
}

// TestTwoNames has two registered names for one checkout.
func TestTwoNames(t *testing.T) {
	f := newFixture(t)
	link := filepath.Join(f.root, "link")
	if err := os.Symlink(f.app, link); err != nil {
		t.Fatal(err)
	}
	f.configure("[repos.app]\npath = \"" + f.app + "\"\n[repos.app2]\npath = \"" + link + "\"\n")
	wt := f.worktree(filepath.Join(f.root, "wt"), "b")
	res, err := Delete(ctx, f.checked(Request{Branches: []Target{{"app", "b"}, {"app2", "b"}}, Worktrees: []string{wt}, Force: true}))
	if err != nil || len(res.Branches) != 1 || len(res.Worktrees) != 1 {
		t.Errorf("%+v, %v", res, err)
	}
}

// TestSamePathInTwoRepos has a stale record of one repo where another has a worktree now.
func TestSamePathInTwoRepos(t *testing.T) {
	f := newFixture(t)
	lib := testutil.Clone(t, testutil.Origin(t))
	wt := f.worktree(filepath.Join(f.root, "wt"), "b")
	f.remove(wt)
	testutil.Git(t, lib, "worktree", "add", "--quiet", "--detach", wt, "origin/main")
	for _, names := range [][]string{{"app", "lib"}, {"z", "lib"}} {
		f.configure("[repos." + names[0] + "]\npath = \"" + f.app + "\"\n[repos.lib]\npath = \"" + lib + "\"\n")
		p := f.checked(Request{Worktrees: []string{wt}})
		if len(p.Worktrees) != 1 || p.Worktrees[0].Repo.Repo != "lib" {
			t.Errorf("%q: %+v", names, p.Worktrees)
		}
		// It isn't app's worktree that's named.
		if p := f.check(Request{Branches: []Target{{names[0], "b"}}, Worktrees: []string{wt}, Force: true}); len(p.Problems) != 1 || !strings.HasPrefix(p.Problems[0].Message, "in use in ") {
			t.Errorf("%q: problems %+v", names, p.Problems)
		}
	}
}

// TestNotMainCheckouts has repos registered at a linked worktree and at a subfolder.
func TestNotMainCheckouts(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree(filepath.Join(f.root, "wt"), "b")
	linked := f.worktree(filepath.Join(f.root, "linked"), "c")
	sub := filepath.Join(f.app, "sub")
	f.write(filepath.Join(sub, "x"), "x")
	for _, path := range []string{linked, sub} {
		for _, name := range []string{"aaa", "zzz"} { // before and after app
			f.configure("[repos.app]\npath = \"" + f.app + "\"\n[repos." + name + "]\npath = \"" + path + "\"\n")
			if p := f.checked(Request{Worktrees: []string{wt}}); len(p.Worktrees) != 1 || p.Worktrees[0].Repo.Repo != "app" {
				t.Errorf("%s at %s: %+v", name, path, p.Worktrees)
			}
			if p := f.check(Request{Worktrees: []string{f.app}}); len(p.Problems) != 1 || p.Problems[0].Message != "it's the main checkout of repo app" {
				t.Errorf("%s at %s: problems %+v", name, path, p.Problems)
			}
		}
	}

	// What such a repo has inside the worktree is still protected.
	f.write(filepath.Join(f.app, ".git", "info", "exclude"), "in/\n")
	lib, inner := testutil.Clone(t, testutil.Origin(t)), filepath.Join(wt, "in", "lib")
	testutil.Git(t, lib, "worktree", "add", "--quiet", "--detach", inner, "origin/main")
	libLinked := filepath.Join(f.root, "lib-linked")
	testutil.Git(t, lib, "worktree", "add", "--quiet", "--detach", libLinked, "origin/main")
	f.configure("[repos.app]\npath = \"" + f.app + "\"\n[repos.lib]\npath = \"" + libLinked + "\"\n")
	if p := f.check(Request{Worktrees: []string{wt}, Force: true}); len(p.Problems) != 1 || p.Problems[0].Message != "the worktree "+inner+" is inside it" {
		t.Errorf("problems %+v", p.Problems)
	}
	// It isn't usable to find a worktree, and the message names it.
	if p := f.check(Request{Worktrees: []string{inner}}); len(p.Problems) != 1 || !strings.HasSuffix(p.Problems[0].Message, "mh couldn't list those of lib") {
		t.Errorf("problems %+v", p.Problems)
	}
}

func TestWorktreeHoldsMore(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree(filepath.Join(f.root, "wt"), "b")
	f.write(filepath.Join(f.app, ".git", "info", "exclude"), "in/\n")
	f.tasks = filepath.Join(wt, "in", "tasks")
	lib := filepath.Join(wt, "in", "lib")
	f.write(filepath.Join(f.tasks, "t1", ".mh", "task.toml"), "schema = 1\nname = \"t1\"\n")
	testutil.Git(t, f.root, "clone", "--quiet", f.origin, lib)
	f.configure("[repos.app]\npath = \"" + f.app + "\"\n[repos.lib]\npath = \"" + lib + "\"\n")
	p := f.check(Request{Worktrees: []string{wt}, Force: true})
	var got []string
	for _, pr := range p.Problems {
		got = append(got, pr.Message)
	}
	if want := []string{"the main checkout of repo lib is inside it", "the folder of task t1 is inside it"}; !slices.Equal(got, want) {
		t.Errorf("problems %q, want %q", got, want)
	}
}

// TestTaskFolderUnreadable has a task that task.List leaves out.
func TestTaskFolderUnreadable(t *testing.T) {
	f := newFixture(t)
	dir := f.new("t1", "app")
	testutil.Git(t, filepath.Join(dir, "app"), "checkout", "--quiet", "--detach")
	wt := f.worktree(filepath.Join(f.root, "wt"), "b")
	f.lock(dir)
	p := f.check(Request{Branches: app("t1"), Force: true})
	if len(p.Problems) != 1 || !strings.Contains(p.Problems[0].Message, "mh doesn't know which branches it owns") {
		t.Errorf("problems %+v", p.Problems)
	}
	f.checked(Request{Worktrees: []string{wt}}) // no branch, so that doesn't matter
}

// TestDeleteAutostash has changes that only git's record of a missing worktree leads to.
func TestDeleteAutostash(t *testing.T) {
	for _, archived := range []bool{false, true} {
		f := newFixture(t)
		wt := filepath.Join(f.root, "wt")
		if archived {
			wt = filepath.Join(f.tasks, task.ArchivedDir, "old", "wt")
		}
		f.worktree(wt, "b")
		stash := f.unfinished("autostash", wt)
		f.remove(wt)
		f.git("branch", "keeper", stash)
		req := Request{Worktrees: []string{wt}}
		if p := f.checked(req); len(p.Worktrees[0].Lost) != 0 {
			t.Errorf("a branch has it, but it's lost: %+v", p.Worktrees[0])
		}
		f.git("branch", "--quiet", "-D", "keeper")
		if p := f.check(req); len(p.Problems) != 1 || !strings.Contains(p.Problems[0].Message, stash+", the changes that an unfinished rebase set aside; --force removes it anyway") {
			t.Errorf("problems %+v", p.Problems)
		}

		req.Branches, req.Force = app("b"), true
		tip := f.git("rev-parse", "b")
		res, err := Delete(ctx, f.checked(req))
		if err != nil || len(res.Worktrees) != 1 || len(res.Branches) != 1 {
			t.Fatalf("%+v, %v", res, err)
		}
		lines := res.Restore()
		if len(lines) != 3 || !strings.HasSuffix(lines[0], " branch restored-"+tip[:12]+" "+tip) || !strings.HasSuffix(lines[1], " branch restored-"+stash[:12]+" "+stash) {
			t.Fatalf("restore: %q", lines)
		}
		if out, err := exec.Command("sh", "-ec", strings.Join(lines, "\n")).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		f.git("stash", "apply", "--quiet", "restored-"+stash[:12])
		if got := f.git("diff", "HEAD", "--", "file.txt"); !strings.Contains(got, "+not committed") {
			t.Errorf("restored: %s", got)
		}
	}
}

// TestSamePathTwice has two records for one path. git takes either when it's told to remove it.
func TestSamePathTwice(t *testing.T) {
	for _, aliased := range []bool{false, true} {
		f := newFixture(t)
		link := filepath.Join(f.root, "link")
		if err := os.Symlink(f.root, link); err != nil {
			t.Fatal(err)
		}
		wt := f.worktree(filepath.Join(f.root, "wt"), "b")
		stash := f.unfinished("autostash", wt)
		tip := f.git("rev-parse", "b")
		f.remove(wt)
		moved := f.worktree(filepath.Join(f.root, "moved"), "c")
		if err := os.Rename(moved, wt); err != nil {
			t.Fatal(err)
		}
		path := wt
		if aliased {
			path = filepath.Join(link, "wt")
		}
		f.write(filepath.Join(f.app, ".git", "worktrees", "moved", "gitdir"), filepath.Join(path, ".git")+"\n")

		// Only one of the records is about the folder that's there.
		r := f.inspectApp()
		if len(r.Worktrees) != 2 {
			t.Fatalf("worktrees %+v", r.Worktrees)
		}
		for _, w := range r.Worktrees {
			if stale := w.Branch == ""; stale != (w.Error != "") || stale != (w.Autostash == stash) || stale != w.Dirty {
				t.Errorf("aliased %v: %+v", aliased, w)
			}
		}
		if p := f.check(Request{Worktrees: []string{wt}, Force: true}); len(p.Problems) != 2 || !strings.Contains(p.Problems[0].Message, "that of another worktree record") {
			t.Errorf("aliased %v: problems %+v", aliased, p.Problems)
		}

		f.remove(wt)
		// Branch b stays, and has the detached HEAD.
		if p := f.check(Request{Worktrees: []string{path}}); len(p.Problems) != 1 || !strings.Contains(p.Problems[0].Message, stash) {
			t.Errorf("aliased %v: problems without the folder %+v", aliased, p.Problems)
		}
		res, err := Delete(ctx, f.checked(Request{Branches: app("b", "c"), Worktrees: []string{path}, Force: true}))
		if err != nil || len(res.Worktrees) != 2 || len(res.Branches) != 2 {
			t.Fatalf("aliased %v: %+v, %v", aliased, res, err)
		}
		if lines := res.Restore(); len(lines) != 4 || !strings.Contains(lines[0], tip) || !strings.Contains(lines[1], stash) {
			t.Errorf("aliased %v: restore %q", aliased, lines)
		}
		if list := f.git("worktree", "list"); strings.Contains(list, "\n") {
			t.Errorf("aliased %v: worktrees left: %s", aliased, list)
		}
	}
}

// TestRecordWithoutPath has a record that doesn't say where its worktree is,
// which git takes for no worktree at all.
func TestRecordWithoutPath(t *testing.T) {
	for _, missing := range []bool{false, true} {
		f := newFixture(t)
		f.write(filepath.Join(f.app, ".git", "info", "exclude"), "in/\n")
		wt := f.worktree(filepath.Join(f.root, "wt"), "b")
		inner := f.worktree(filepath.Join(wt, "in", "inner"), "c")
		stale := f.worktree(filepath.Join(f.root, "stale"), "d")
		f.remove(stale)
		f.git("branch", "other", "origin/main")
		f.unfinished("rebase", inner)
		record := filepath.Join(f.app, ".git", "worktrees", "inner")
		f.write(filepath.Join(record, "gitdir"), "")
		if missing {
			f.remove(filepath.Join(record, "gitdir"))
		}
		// As for a user, git would prune the record after a fetch that allows maintenance.
		f.git("config", "maintenance.auto", "true")
		f.git("config", "maintenance.autoDetach", "false")

		said := "git's worktree record in " + record + " doesn't say where the worktree is; git worktree repair, run in that worktree, fixes this"
		if r := f.inspectApp(); len(r.Warnings) != 1 || !strings.HasPrefix(r.Warnings[0], said) {
			t.Errorf("missing %v: warnings %q", missing, r.Warnings)
		}
		for _, req := range []Request{{Branches: app("other", "c")}, {Worktrees: []string{wt}}} {
			req.Force = true
			if p := f.check(req); len(p.Problems) != 1 || !strings.Contains(p.Problems[0].Message, ": "+said) {
				t.Errorf("missing %v: problems %+v", missing, p.Problems)
			}
		}
		f.checked(Request{Worktrees: []string{stale}, Force: true})

		// What the message suggests.
		testutil.Git(t, inner, "worktree", "repair")
		if p := f.check(Request{Worktrees: []string{wt}, Force: true}); len(p.Problems) != 1 || p.Problems[0].Message != "the worktree "+inner+" is inside it" {
			t.Errorf("missing %v: problems after the repair %+v", missing, p.Problems)
		}
	}
}

// TestUnreadableRecordElsewhere has a worktree of another repo inside the one to
// remove, where git ignores it, and a record that would say so but can't be read.
func TestUnreadableRecordElsewhere(t *testing.T) {
	for _, linked := range []bool{false, true} { // whether lib is registered at a linked worktree
		f := newFixture(t)
		f.write(filepath.Join(f.app, ".git", "info", "exclude"), "in/\n")
		wt := f.worktree(filepath.Join(f.root, "wt"), "b")
		stale := f.worktree(filepath.Join(f.root, "stale"), "c")
		f.remove(stale)
		lib := testutil.Clone(t, testutil.Origin(t))
		testutil.Git(t, lib, "worktree", "add", "--quiet", "--detach", filepath.Join(wt, "in", "inner"), "origin/main")
		registered := lib
		if linked {
			registered = filepath.Join(f.root, "lib-linked")
			testutil.Git(t, lib, "worktree", "add", "--quiet", "--detach", registered, "origin/main")
		}
		f.configure("[repos.app]\npath = \"" + f.app + "\"\n[repos.lib]\npath = \"" + registered + "\"\n")
		record := filepath.Join(lib, ".git", "worktrees", "inner")
		f.lock(record)
		for _, force := range []bool{false, true} {
			p := f.check(Request{Worktrees: []string{wt, stale}, Force: force})
			if want := "another worktree may be inside it: can't read git's worktree record in " + record + ": permission denied"; len(p.Problems) != 1 || p.Problems[0] != (Problem{wt, want}) {
				t.Errorf("linked %v, force %v: problems %+v", linked, force, p.Problems)
			}
		}
		// Nothing is inside a folder that's gone, and lib's records don't matter to app's branches.
		res, err := Delete(ctx, f.checked(Request{Branches: app("c"), Worktrees: []string{stale}, Force: true}))
		if err != nil || len(res.Worktrees) != 1 || len(res.Branches) != 1 {
			t.Errorf("linked %v: %+v, %v", linked, res, err)
		}
	}
}
