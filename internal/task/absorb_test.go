package task

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// absorbFixture has task t1 with an unlanded commit in app, and the survivor big.
func absorbFixture(t *testing.T) (f *fixture, t1, big string) {
	t.Helper()
	f = newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}, Issues: []string{"ABC-1", "ABC-2"}})
	f.new(NewOptions{Name: "big", Repos: []string{"app"}, Issues: []string{"abc-2"}})
	t1, big = filepath.Join(f.tasks, "t1"), filepath.Join(f.tasks, "big")
	testutil.Commit(t, filepath.Join(t1, "app"), "work.txt", "work\n", "Work")
	return f, t1, big
}

func (f *fixture) absorb(name, survivor string) *TeardownResult {
	f.t.Helper()
	return f.teardownWith(name, TeardownOptions{AbsorbedBy: f.entry(survivor)}, true)
}

// refusedWith checks that nothing was torn down because of exactly these problems.
func refusedWith(t *testing.T, res *TeardownResult, problems ...string) {
	t.Helper()
	if !res.Refused || !slices.Equal(res.Problems, problems) {
		t.Fatalf("refused %v, problems %q\nwant %q", res.Refused, res.Problems, problems)
	}
}

func archivedOK(t *testing.T, res *TeardownResult) {
	t.Helper()
	if res.Refused || len(res.Problems) > 0 || len(res.Errors) > 0 || len(res.Warnings) > 0 || res.ArchivedTo == "" {
		t.Fatalf("problems %q, errors %q, warnings %q", res.Problems, res.Errors, res.Warnings)
	}
}

const t1Unsafe = "app: branch t1 has commits that aren't in origin/main, pushed to origin/t1, or in task big"

func TestArchiveAbsorbed(t *testing.T) {
	f, t1, big := absorbFixture(t)
	refusedWith(t, f.absorb("t1", "big"), t1Unsafe)
	testutil.Git(t, filepath.Join(big, "app"), "merge", "--quiet", "t1")
	writeFile(t, filepath.Join(t1, "app", "dirty.txt"), "dirty\n")
	refusedWith(t, f.absorb("t1", "big"), "app: uncommitted changes")
	if err := os.Remove(filepath.Join(t1, "app", "dirty.txt")); err != nil {
		t.Fatal(err)
	}
	// Without the option, and for delete, the survivor doesn't count.
	refusedWith(t, f.teardown("t1", false, true), "app: branch t1 has commits that aren't in origin/main or pushed to origin/t1")
	refusedWith(t, f.teardownWith("t1", TeardownOptions{AbsorbedBy: f.entry("big")}, false),
		"app: branch t1 has commits that aren't in origin/main or pushed to origin/t1")

	res := f.absorb("t1", "big")
	archivedOK(t, res)
	if f.branchExists(f.app, "t1") || !f.branchExists(f.app, "big") {
		t.Error("wrong branches deleted")
	}
	if res.AbsorbedBy != "big" || !slices.Equal(res.MissingIssues, []string{"ABC-1"}) {
		t.Errorf("absorbed by %q, missing %q", res.AbsorbedBy, res.MissingIssues)
	}
	var af ArchiveFile
	if _, err := toml.DecodeFile(filepath.Join(res.ArchivedTo, MetaDir, ArchiveFileName), &af); err != nil || af.AbsorbedBy != "big" {
		t.Errorf("archive.toml: %+v, %v", af, err)
	}
	evs := logged(t, res.ArchivedTo)
	want := events.ArchivedData{OriginalPath: t1, Dest: res.ArchivedTo, AbsorbedBy: "big"}
	if d := dataOf[events.ArchivedData](t, evs[len(evs)-1]); d != want {
		t.Errorf("event %+v", d)
	}
	if tf, err := Load(big); err != nil || !slices.Equal(tf.Issues, []string{"abc-2"}) {
		t.Errorf("the survivor changed: %+v, %v", tf, err)
	}
}

// The work may be in a branch the survivor only recorded, or only has checked out.
func TestArchiveAbsorbedBranches(t *testing.T) {
	f, t1, big := absorbFixture(t)
	app := filepath.Join(big, "app")
	testutil.Git(t, app, "merge", "--quiet", "t1")
	testutil.Git(t, app, "switch", "--quiet", "-c", "other", "origin/main")
	testutil.Git(t, filepath.Join(t1, "app"), "switch", "--quiet", "--detach")
	testutil.Git(t, f.app, "branch", "--quiet", "-D", "t1")
	archivedOK(t, f.absorb("t1", "big"))

	f.new(NewOptions{Name: "t2", Repos: []string{"app"}})
	wt := filepath.Join(f.tasks, "t2", "app")
	testutil.Commit(t, wt, "two.txt", "two\n", "Two")
	testutil.Git(t, wt, "switch", "--quiet", "--detach")
	detached := testutil.Commit(t, wt, "three.txt", "three\n", "Three")
	refusedWith(t, f.absorb("t2", "big"),
		"app: detached HEAD has commits that aren't in origin/main or in task big",
		"app: branch t2 has commits that aren't in origin/main, pushed to origin/t2, or in task big")
	testutil.Git(t, app, "merge", "--quiet", detached)
	archivedOK(t, f.absorb("t2", "big"))
}

// The absorbed branch is kept if the survivor has it checked out, and then vouches for the rest.
func TestArchiveAbsorbedBranchInSurvivor(t *testing.T) {
	f, t1, big := absorbFixture(t)
	testutil.Git(t, filepath.Join(t1, "app"), "switch", "--quiet", "-c", "t1-more")
	testutil.Git(t, filepath.Join(big, "app"), "switch", "--quiet", "t1")
	res := f.absorb("t1", "big")
	archivedOK(t, res)
	if !hasLine(res.Notes, "app: keeping branch t1, checked out in ") || !f.branchExists(f.app, "t1") || f.branchExists(f.app, "t1-more") {
		t.Errorf("notes %q", res.Notes)
	}
}

// An unborn branch has no commits, and must not stop the search in the others.
func TestArchiveAbsorbedUnbornBranch(t *testing.T) {
	f, _, big := absorbFixture(t)
	orphan := filepath.Join(big, "app-orphan")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "--detach", orphan)
	testutil.Git(t, orphan, "switch", "--quiet", "--orphan", "scratch")
	refusedWith(t, f.absorb("t1", "big"), t1Unsafe)
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "big-z", filepath.Join(big, "app-z"), "t1")
	archivedOK(t, f.absorb("t1", "big"))
}

// A branch that the teardown deletes must not make itself or another one look
// safe, even if it's recorded as the survivor's.
func TestArchiveAbsorbedSelfVouching(t *testing.T) {
	record := func(t *testing.T, dir, branch string) {
		t.Helper()
		if err := Update(dir, func(tf *File) error {
			tf.Worktrees = append(tf.Worktrees, Worktree{Dir: "app-x", Repo: "app", Branch: branch})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("itself", func(t *testing.T) {
		f, _, big := absorbFixture(t)
		record(t, big, "t1")
		refusedWith(t, f.absorb("t1", "big"), t1Unsafe)
	})
	t.Run("detached HEAD", func(t *testing.T) {
		f, t1, big := absorbFixture(t)
		record(t, big, "t1")
		testutil.Git(t, filepath.Join(t1, "app"), "switch", "--quiet", "--detach")
		refusedWith(t, f.absorb("t1", "big"), "app: detached HEAD has commits that aren't in origin/main or in task big", t1Unsafe)
	})
	t.Run("a later worktree's branch", func(t *testing.T) {
		f, t1, big := absorbFixture(t)
		wt := filepath.Join(t1, "app-x")
		testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "x", wt, "t1")
		record(t, big, "x")
		xUnsafe := "app-x: branch x has commits that aren't in origin/main, pushed to origin/x, or in task big"
		refusedWith(t, f.absorb("t1", "big"), t1Unsafe, xUnsafe)
		// A copy that stays is fine.
		testutil.Git(t, f.app, "branch", "copy", "t1")
		record(t, big, "copy")
		archivedOK(t, f.absorb("t1", "big"))
	})
	t.Run("repo behind a symlink", func(t *testing.T) {
		f, t1, big := absorbFixture(t)
		wt := filepath.Join(t1, "app-x")
		testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "x", wt, "t1")
		record(t, t1, "x")
		record(t, big, "x")
		// Without the folder, the main checkout is found by its configured path.
		if err := os.RemoveAll(wt); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(f.env.Root, "link")
		if err := os.Symlink(f.app, link); err != nil {
			t.Fatal(err)
		}
		f.c.Repos["app"].Path = link
		if res := f.absorb("t1", "big"); !res.Refused || !hasLine(res.Problems, t1Unsafe) || len(res.Problems) != 2 {
			t.Fatalf("problems %q", res.Problems)
		}
	})
}

func TestArchiveAbsorbedLandings(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "big", Repos: []string{"app"}})
	big := filepath.Join(f.tasks, "big")
	wt := filepath.Join(big, "app")
	rec := landSquashed(t, f, wt)
	testutil.Git(t, wt, "reset", "--quiet", "--hard", rec.SHA)
	testutil.Git(t, f.app, "branch", "--quiet", "-D", "t1-step")
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}, Base: rec.Reviewed})

	refusedWith(t, f.absorb("t1", "big"), t1Unsafe)
	other := rec
	other.Repo = "lib"
	writeLanding(t, big, other)
	refusedWith(t, f.absorb("t1", "big"), t1Unsafe)
	writeFile(t, filepath.Join(big, MetaDir, landing.FileName), "not toml [")
	res := f.absorb("t1", "big")
	refusedWith(t, res, t1Unsafe)
	if len(res.Warnings) != 1 || !hasLine(res.Warnings, "checking without its recorded landings") {
		t.Errorf("warnings %q", res.Warnings)
	}
	writeLanding(t, big, rec)
	archivedOK(t, f.absorb("t1", "big"))
}

func TestArchiveAbsorbedBadSurvivor(t *testing.T) {
	f, t1, big := absorbFixture(t)
	pid := sessiontest.Start(t, sessiontest.Sleep)
	sessiontest.Put(t, t1, "s", session.RoleCoordinator, pid)
	other := testutil.Clone(t, f.appOrigin)
	testutil.Commit(t, other, "new.txt", "new\n", "Not fetched yet")
	testutil.Git(t, other, "push", "--quiet", "origin", "main")
	refs := testutil.Git(t, f.app, "for-each-ref")
	mkdir(t, filepath.Join(f.tasks, "v2"))
	testutil.Git(t, f.lib, "worktree", "add", "--quiet", "--detach", filepath.Join(f.tasks, "v2", "lib"))

	refused := func(survivor *Entry, want string) {
		t.Helper()
		res, err := Archive(context.Background(), f.c, f.entry("t1"), TeardownOptions{Force: true, Stop: true, AbsorbedBy: survivor})
		if err == nil || !strings.Contains(err.Error(), want) || !strings.HasSuffix(err.Error(), " (nothing was changed)") {
			t.Errorf("error %v, want %q", err, want)
		}
		if res.StopResult != nil || !alive(pid) || !exists(filepath.Join(t1, "app", ".git")) || testutil.Git(t, f.app, "for-each-ref") != refs {
			t.Errorf("%s: something was changed", want)
		}
	}
	refused(f.entry("t1"), "a task can't be absorbed by itself")
	refused(f.entry("v2"), "isn't managed by mh")
	e := f.entry("big")
	writeFile(t, FilePath(big), "not toml [")
	refused(e, "reading "+FilePath(big))
	if err := os.Remove(FilePath(big)); err != nil {
		t.Fatal(err)
	}
	refused(e, "but no task.toml")
	if err := os.RemoveAll(big); err != nil {
		t.Fatal(err)
	}
	refused(e, "there's no task in "+big)
}

// The absorbed task's agent moves the survivor away when it's told to stop.
func TestArchiveAbsorbedSurvivorGoneMeanwhile(t *testing.T) {
	f, t1, big := absorbFixture(t)
	testutil.Git(t, filepath.Join(big, "app"), "merge", "--quiet", "t1")
	sessiontest.Put(t, t1, "s", session.RoleCoordinator, sessiontest.Start(t,
		`trap 'mv "$1" "$1.gone"; exit' TERM; echo ready; while :; do sleep 0.05; done`, filepath.Join(big, MetaDir, FileName)))
	res, err := Archive(context.Background(), f.c, f.entry("t1"), TeardownOptions{Stop: true, AbsorbedBy: f.entry("big")})
	if err == nil || !strings.HasSuffix(err.Error(), " (nothing was removed)") || res.StopResult == nil {
		t.Errorf("%v, %+v", err, res)
	}
	if !exists(filepath.Join(t1, "app", ".git")) || !f.branchExists(f.app, "t1") {
		t.Error("something was removed")
	}
}

func TestArchiveAbsorbedUnknownIssues(t *testing.T) {
	f, t1, _ := absorbFixture(t)
	writeFile(t, FilePath(t1), "not toml [")
	res := f.teardownWith("t1", TeardownOptions{Force: true, AbsorbedBy: f.entry("big")}, true)
	if res.ArchivedTo == "" || res.AbsorbedBy != "big" || !hasLine(res.Warnings, "can't tell which issues task big lacks: ") {
		t.Errorf("%+v", res)
	}
}
