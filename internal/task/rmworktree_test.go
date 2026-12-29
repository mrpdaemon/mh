package task

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// stepTask is task t1 with worktree app and the extra worktree app-s1.
type stepTask struct {
	*fixture
	dir, wt, step string // the task's folder, and its worktrees
}

func newStepTask(t *testing.T) *stepTask {
	t.Helper()
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	dir := filepath.Join(f.tasks, "t1")
	s := &stepTask{fixture: f, dir: dir, wt: filepath.Join(dir, "app"), step: filepath.Join(dir, "app-s1")}
	s.add("s1", "")
	return s
}

func (s *stepTask) add(name, base string) {
	s.t.Helper()
	r, err := AddWorktree(context.Background(), s.c, s.entry("t1"), WorktreeOptions{Repo: "app", Name: name, Base: base}, Stdio{Out: &bytes.Buffer{}})
	if err != nil || r.Outcome != Ready {
		s.t.Fatalf("add-worktree: %+v, %v", r, err)
	}
}

// integrate commits to the step and fast-forwards the task branch to it.
func (s *stepTask) integrate() (tip string) {
	s.t.Helper()
	tip = testutil.Commit(s.t, s.step, "step.txt", "step\n", "Step 1")
	testutil.Git(s.t, s.wt, "merge", "--quiet", "--ff-only", "t1-s1")
	return tip
}

func (s *stepTask) rm(dir string, o RemoveWorktreeOptions) (*RemovedWorktree, error) {
	s.t.Helper()
	return RemoveWorktree(context.Background(), s.c, s.entry("t1"), dir, o)
}

// remove expects the removal of app-s1 to work.
func (s *stepTask) remove(o RemoveWorktreeOptions) *RemovedWorktree {
	s.t.Helper()
	res, err := s.rm("app-s1", o)
	if err != nil {
		s.t.Fatal(err)
	}
	if exists(s.step) || slices.Contains(s.recorded(), "app-s1") {
		s.t.Errorf("the folder or the record is still there: %v", s.recorded())
	}
	if list := testutil.Git(s.t, s.app, "worktree", "list"); strings.Contains(list, "app-s1") {
		s.t.Errorf("git still lists the worktree:\n%s", list)
	}
	return res
}

func (s *stepTask) recorded() []string {
	s.t.Helper()
	f, err := Load(s.dir)
	if err != nil {
		s.t.Fatal(err)
	}
	var dirs []string
	for _, w := range f.Worktrees {
		dirs = append(dirs, w.Dir)
	}
	return dirs
}

// refused expects an error with want, and that nothing changed.
func (s *stepTask) refused(dir string, o RemoveWorktreeOptions, want string) {
	s.t.Helper()
	state := func() string {
		b, err := os.ReadFile(FilePath(s.dir))
		if err != nil {
			s.t.Fatal(err)
		}
		return fmt.Sprintf("%s\n%v\n", b, typesOf(logged(s.t, s.dir))) + testutil.Git(s.t, s.app, "worktree", "list") + testutil.Git(s.t, s.app, "branch", "--list", "-v")
	}
	before := state()
	res, err := s.rm(dir, o)
	if err == nil || res != nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "nothing was changed") {
		s.t.Errorf("%s, %+v: %+v, %v; want %q", dir, o, res, err, want)
	}
	if after := state(); after != before {
		s.t.Errorf("%s: a refusal changed something:\n%s\nbefore:\n%s", dir, after, before)
	}
}

func TestRemoveWorktree(t *testing.T) {
	s := newStepTask(t)
	tip := s.integrate()
	// The commits needn't be anywhere but in the task, so the remote isn't asked.
	testutil.Git(t, s.app, "remote", "set-url", "origin", filepath.Join(s.env.Root, "gone.git"))
	writeFile(t, filepath.Join(s.app, ".git", "info", "exclude"), ".env\nbin/\n")
	writeFile(t, filepath.Join(s.step, ".env"), "x\n")
	writeFile(t, filepath.Join(s.step, "bin", "tool"), "x\n")

	res := s.remove(RemoveWorktreeOptions{Cwd: s.dir})
	deleted := []events.DeletedBranch{{Name: "t1-s1", SHA: tip}}
	slices.Sort(res.Ignored)
	if res.Dir != "app-s1" || res.Repo != "app" || !slices.Equal(res.Branches, deleted) || res.Forced || res.FolderGone || res.DetachedHead != "" ||
		!slices.Equal(res.Ignored, []string{".env", "bin/"}) || len(res.Notes)+len(res.Warnings) > 0 {
		t.Errorf("result %+v", res)
	}
	if s.branchExists(s.app, "t1-s1") || !s.branchExists(s.app, "t1") || !slices.Equal(s.recorded(), []string{"app"}) {
		t.Error("wrong branches or records are left")
	}
	evs := logged(t, s.dir)
	last := evs[len(evs)-1]
	if d := dataOf[events.WorktreeRemovedData](t, last); last.Type != events.WorktreeRemoved || last.Task != "t1" ||
		d.Dir != "app-s1" || d.Repo != "app" || d.Branch != "t1-s1" || !slices.Equal(d.Branches, deleted) || d.Forced {
		t.Errorf("event %s %s", last.Type, last.Data)
	}
	s.gone()
}

// gone checks that a worktree that's gone is no longer known.
func (s *stepTask) gone() {
	s.t.Helper()
	if _, err := s.rm("app-s1", RemoveWorktreeOptions{}); err == nil || !strings.Contains(err.Error(), "isn't a worktree the task records") {
		s.t.Errorf("a second removal: %v", err)
	}
}

func TestRemoveWorktreeRefuses(t *testing.T) {
	s := newStepTask(t)
	s.integrate()
	force := RemoveWorktreeOptions{Force: true}
	for _, o := range []RemoveWorktreeOptions{{}, force} {
		s.refused("app", o, "app is the task's worktree for app; mh task archive removes it")
		for _, dir := range []string{"nope", "", ".", "..", MetaDir, "../t1/app-s1"} {
			s.refused(dir, o, "isn't a worktree the task records")
		}
	}

	testutil.Git(t, s.app, "worktree", "add", "--quiet", "-b", "x", filepath.Join(s.dir, "app-x"), "t1")
	s.refused("app-x", RemoveWorktreeOptions{}, `"app-x" isn't a worktree the task records`)

	for _, cwd := range []string{s.step, filepath.Join(s.step, "sub")} {
		if err := os.MkdirAll(cwd, 0o755); err != nil {
			t.Fatal(err)
		}
		s.refused("app-s1", RemoveWorktreeOptions{Force: true, Cwd: cwd}, "the current directory is inside app-s1")
	}

	if err := os.MkdirAll(filepath.Dir(BuilderLockPath(s.dir, "app-s1")), 0o755); err != nil {
		t.Fatal(err)
	}
	lock, ok, err := fsx.TryLock(BuilderLockPath(s.dir, "app-s1"))
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	s.refused("app-s1", force, "a builder is running in app-s1")
	lock.Close()

	// The user's config must not hide the file.
	testutil.Git(t, s.app, "config", "status.showUntrackedFiles", "no")
	untracked := filepath.Join(s.step, "new.txt")
	writeFile(t, untracked, "x\n")
	s.refused("app-s1", force, "app-s1: uncommitted changes or untracked files: new.txt")
	if err := os.Remove(untracked); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(s.step, "step.txt"), "changed\n")
	s.refused("app-s1", force, "app-s1: uncommitted changes or untracked files: step.txt")
	testutil.Git(t, s.step, "checkout", "--quiet", "step.txt")

	path := filepath.Join(s.dir, MetaDir, landing.FileName)
	writeFile(t, path, "not toml [")
	s.refused("app-s1", force, "can't tell whether something landed from app-s1")
	sha := testutil.Git(t, s.wt, "rev-parse", "HEAD")
	writeLanding(t, s.dir, landing.Record{Repo: "app", Worktree: "app-s1", SHA: sha, Approved: sha})
	s.refused("app-s1", force, "work landed from app-s1")
	writeLanding(t, s.dir, landing.Record{Repo: "app", Worktree: "app", SHA: sha, Approved: sha})
	s.remove(RemoveWorktreeOptions{})
}

func TestRemoveWorktreeNotAWorktree(t *testing.T) {
	s := newStepTask(t)
	if err := os.RemoveAll(s.step); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(s.step, "kept.txt"), "x\n")
	s.refused("app-s1", RemoveWorktreeOptions{Force: true}, "app-s1: isn't a git worktree")
	if !exists(filepath.Join(s.step, "kept.txt")) {
		t.Error("the folder's file is gone")
	}
}

// unfinishedRebase stops a rebase of the step that has set a change aside, and
// returns the commits of HEAD and of the change.
func (s *stepTask) unfinishedRebase() (head, stash string) {
	s.t.Helper()
	testutil.Commit(s.t, s.step, "other.txt", "one\n", "Other")
	writeFile(s.t, filepath.Join(s.step, "other.txt"), "two\n")
	testutil.Git(s.t, s.step, "-c", "sequence.editor=echo break >>", "rebase", "--quiet", "-i", "--autostash", "HEAD~1")
	if got := testutil.Git(s.t, s.step, "status", "--porcelain"); got != "" {
		s.t.Fatalf("the change wasn't set aside: %q", got)
	}
	b, err := os.ReadFile(filepath.Join(testutil.Git(s.t, s.step, "rev-parse", "--absolute-git-dir"), "rebase-merge", "autostash"))
	if err != nil {
		s.t.Fatal(err)
	}
	return testutil.Git(s.t, s.step, "rev-parse", "HEAD"), strings.TrimSpace(string(b))
}

func TestRemoveWorktreeUnfinishedRebase(t *testing.T) {
	s := newStepTask(t)
	s.unfinishedRebase()
	s.refused("app-s1", RemoveWorktreeOptions{Force: true}, "an unfinished rebase has set uncommitted changes aside")
}

// Only git's record of the missing worktree leads to the changes.
func TestRemoveWorktreeMissingAutostash(t *testing.T) {
	s := newStepTask(t)
	head, stash := s.unfinishedRebase()
	testutil.Git(t, s.wt, "merge", "--quiet", "--ff-only", "t1-s1")
	if err := os.RemoveAll(s.step); err != nil {
		t.Fatal(err)
	}
	s.refused("app-s1", RemoveWorktreeOptions{}, "app-s1: only git's record of the worktree has commit "+stash+", the changes that an unfinished rebase set aside\n"+
		"nothing was changed; --force removes the worktree and deletes the branch anyway")
	res := s.remove(RemoveWorktreeOptions{Force: true})
	if !res.Forced || !res.FolderGone || res.Autostash != stash || res.DetachedHead != head || len(res.Branches) != 1 {
		t.Errorf("result %+v", res)
	}
	evs := logged(t, s.dir)
	if d := dataOf[events.WorktreeRemovedData](t, evs[len(evs)-1]); d.Autostash != stash || !d.Forced {
		t.Errorf("event %s", evs[len(evs)-1].Data)
	}
	// As the output's command promises.
	testutil.Git(t, s.wt, "stash", "apply", "--quiet", stash)
	if b, err := os.ReadFile(filepath.Join(s.wt, "other.txt")); err != nil || string(b) != "two\n" {
		t.Errorf("after git stash apply: %q, %v", b, err)
	}
}

func TestRemoveWorktreeMissingDetached(t *testing.T) {
	s := newStepTask(t)
	testutil.Git(t, s.step, "switch", "--quiet", "--detach")
	head := testutil.Commit(t, s.step, "a.txt", "a\n", "A")
	if err := os.RemoveAll(s.step); err != nil {
		t.Fatal(err)
	}
	s.refused("app-s1", RemoveWorktreeOptions{}, "app-s1: detached HEAD has 1 commit that isn't in another branch")
	res := s.remove(RemoveWorktreeOptions{Force: true})
	if !res.Forced || !res.FolderGone || res.DetachedHead != head || len(res.Branches) != 1 || res.Autostash != "" {
		t.Errorf("result %+v", res)
	}
}

// The commit is in the task branch, so nothing is lost with git's record.
func TestRemoveWorktreeMissingDetachedKept(t *testing.T) {
	s := newStepTask(t)
	testutil.Git(t, s.step, "switch", "--quiet", "--detach")
	testutil.Git(t, s.wt, "merge", "--quiet", "--ff-only", testutil.Commit(t, s.step, "a.txt", "a\n", "A"))
	if err := os.RemoveAll(s.step); err != nil {
		t.Fatal(err)
	}
	if res := s.remove(RemoveWorktreeOptions{}); res.Forced || !res.FolderGone {
		t.Errorf("result %+v", res)
	}
}

// Another missing worktree's detached HEAD is still found afterwards.
func TestRemoveWorktreeKeepsOtherRecords(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprintf("missing=%v", missing), func(t *testing.T) {
			s := newStepTask(t)
			s.add("s2", "")
			other := filepath.Join(s.dir, "app-s2")
			testutil.Git(t, other, "switch", "--quiet", "--detach")
			testutil.Commit(t, other, "a.txt", "a\n", "A")
			gone := []string{other}
			if missing {
				gone = append(gone, s.step)
			}
			for _, dir := range gone {
				if err := os.RemoveAll(dir); err != nil {
					t.Fatal(err)
				}
			}
			if res := s.remove(RemoveWorktreeOptions{}); res.FolderGone != missing || len(res.Branches) != 1 {
				t.Errorf("result %+v", res)
			}
			s.refused("app-s2", RemoveWorktreeOptions{}, "app-s2: detached HEAD has 1 commit that isn't in another branch")
		})
	}
}

// git leaves a record without a path out of its list, so the check can't look there.
func TestRemoveWorktreeMissingUnreadableRecord(t *testing.T) {
	s := newStepTask(t)
	// Else git's detached maintenance after a commit can prune the record first.
	testutil.Git(t, s.app, "config", "maintenance.auto", "false")
	s.integrate()
	if err := os.RemoveAll(s.step); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(s.app, ".git", "worktrees", "app-s1", "gitdir"), "")
	s.refused("app-s1", RemoveWorktreeOptions{Force: true}, "doesn't say where the worktree is")
}

func TestRemoveWorktreeUnkept(t *testing.T) {
	s := newStepTask(t)
	testutil.Commit(t, s.step, "a.txt", "a\n", "A")
	s.refused("app-s1", RemoveWorktreeOptions{}, "app-s1: branch t1-s1 has 1 commit that isn't in another branch of the task, landed or pushed\n"+
		"nothing was changed; --force removes the worktree and deletes the branch anyway")
	tip := testutil.Commit(t, s.step, "b.txt", "b\n", "B")
	s.refused("app-s1", RemoveWorktreeOptions{}, "branch t1-s1 has 2 commits that aren't in another branch of the task, landed or pushed\nnothing")

	res := s.remove(RemoveWorktreeOptions{Force: true})
	if !res.Forced || !slices.Equal(res.Branches, []events.DeletedBranch{{Name: "t1-s1", SHA: tip}}) || s.branchExists(s.app, "t1-s1") {
		t.Errorf("forced: %+v", res)
	}
	evs := logged(t, s.dir)
	if d := dataOf[events.WorktreeRemovedData](t, evs[len(evs)-1]); !d.Forced || len(d.Branches) != 1 || d.Branches[0].SHA != tip {
		t.Errorf("event %s", evs[len(evs)-1].Data)
	}
	// As the output's commit promises.
	testutil.Git(t, s.app, "branch", "t1-s1", tip)
}

// The task branch was squashed after the step went in.
func TestRemoveWorktreeRewritten(t *testing.T) {
	s := newStepTask(t)
	testutil.Commit(t, s.step, "a.txt", "a\n", "A")
	s.integrate()
	testutil.Git(t, s.wt, "reset", "--quiet", "--soft", "origin/main")
	writeFile(t, filepath.Join(s.wt, "step.txt"), "changed\n")
	testutil.Git(t, s.wt, "commit", "--quiet", "-am", "Squashed and changed")

	s.refused("app-s1", RemoveWorktreeOptions{}, "branch t1-s1 has 2 commits that aren't in another branch of the task, landed or pushed\n"+
		"they were in t1 before it was rewritten\nnothing was changed; ")
	// Work after the integration was never in the task branch.
	testutil.Commit(t, s.step, "later.txt", "later\n", "Later")
	if _, err := s.rm("app-s1", RemoveWorktreeOptions{}); err == nil || strings.Contains(err.Error(), "rewritten") {
		t.Errorf("with later work: %v", err)
	}
	testutil.Git(t, s.step, "reset", "--quiet", "--hard", "HEAD~1")
	if res := s.remove(RemoveWorktreeOptions{Force: true}); !res.Forced {
		t.Errorf("forced: %+v", res)
	}
}

func TestRemoveWorktreeKeptByRemote(t *testing.T) {
	for _, target := range []string{"t1-s1", "main"} {
		t.Run(target, func(t *testing.T) {
			s := newStepTask(t)
			testutil.Commit(t, s.step, "a.txt", "a\n", "A")
			testutil.Git(t, s.step, "push", "--quiet", "origin", "HEAD:"+target)
			if res := s.remove(RemoveWorktreeOptions{Force: true}); res.Forced || len(res.Branches) != 1 || len(res.Warnings) > 0 {
				t.Errorf("result %+v", res)
			}
		})
	}
}

func TestRemoveWorktreeRecordedLanding(t *testing.T) {
	s := newStepTask(t)
	rec := landSquashed(t, s.fixture, s.wt)
	testutil.Git(t, s.step, "reset", "--quiet", "--hard", "t1-step")
	testutil.Git(t, s.wt, "reset", "--quiet", "--hard", rec.SHA)
	s.refused("app-s1", RemoveWorktreeOptions{}, "branch t1-s1 has 1 commit that isn't")
	writeLanding(t, s.dir, rec)
	if res := s.remove(RemoveWorktreeOptions{}); res.Forced {
		t.Errorf("result %+v", res)
	}
}

func TestRemoveWorktreeFetchFails(t *testing.T) {
	s := newStepTask(t)
	testutil.Commit(t, s.step, "a.txt", "a\n", "A")
	testutil.Git(t, s.app, "remote", "set-url", "origin", filepath.Join(s.env.Root, "gone.git"))
	s.refused("app-s1", RemoveWorktreeOptions{}, "checked against local refs")
	if res := s.remove(RemoveWorktreeOptions{Force: true}); !hasLine(res.Warnings, "app: fetch failed") {
		t.Errorf("warnings %q", res.Warnings)
	}
}

// Step 2 was cut from step 1, so step 1 can go first and step 2 can't.
func TestRemoveWorktreeStackedStep(t *testing.T) {
	s := newStepTask(t)
	testutil.Commit(t, s.step, "a.txt", "a\n", "A")
	s.add("s2", "t1-s1")
	testutil.Commit(t, filepath.Join(s.dir, "app-s2"), "b.txt", "b\n", "B")
	s.refused("app-s2", RemoveWorktreeOptions{}, "branch t1-s2 has 1 commit that isn't in another branch")
	if res := s.remove(RemoveWorktreeOptions{}); res.Forced {
		t.Errorf("result %+v", res)
	}
	s.refused("app-s2", RemoveWorktreeOptions{}, "branch t1-s2 has 2 commits that aren't in another branch")
	if !slices.Equal(s.recorded(), []string{"app", "app-s2"}) {
		t.Errorf("recorded %v", s.recorded())
	}
}

func TestRemoveWorktreeMissingFolder(t *testing.T) {
	s := newStepTask(t)
	testutil.Commit(t, s.step, "a.txt", "a\n", "A")
	if err := os.RemoveAll(s.step); err != nil {
		t.Fatal(err)
	}
	s.refused("app-s1", RemoveWorktreeOptions{}, "branch t1-s1 has 1 commit that isn't")
	testutil.Git(t, s.wt, "merge", "--quiet", "--ff-only", "t1-s1")
	r := s.c.Repos["app"]
	delete(s.c.Repos, "app")
	s.refused("app-s1", RemoveWorktreeOptions{Force: true}, "repo app isn't configured, so branch t1-s1 can't be checked")
	s.c.Repos["app"] = r
	if res := s.remove(RemoveWorktreeOptions{}); !res.FolderGone || len(res.Branches) != 1 || s.branchExists(s.app, "t1-s1") {
		t.Errorf("result %+v", res)
	}
}

func TestRemoveWorktreeOnlyRecordLeft(t *testing.T) {
	s := newStepTask(t)
	testutil.Git(t, s.app, "worktree", "remove", s.step)
	testutil.Git(t, s.app, "branch", "--quiet", "-D", "t1-s1")
	if res := s.remove(RemoveWorktreeOptions{}); !res.FolderGone || res.Branches == nil || len(res.Branches) > 0 {
		t.Errorf("result %+v", res)
	}
}

// git refuses to remove a locked worktree.
func TestRemoveWorktreeRetry(t *testing.T) {
	s := newStepTask(t)
	s.integrate()
	testutil.Git(t, s.app, "worktree", "lock", s.step)
	res, err := s.rm("app-s1", RemoveWorktreeOptions{Force: true})
	if err == nil || res != nil || !strings.Contains(err.Error(), "locked") || !strings.Contains(err.Error(), "run the command again") {
		t.Fatalf("locked: %+v, %v", res, err)
	}
	if !exists(filepath.Join(s.step, ".git")) || !s.branchExists(s.app, "t1-s1") || !slices.Contains(s.recorded(), "app-s1") {
		t.Fatal("a failed removal touched something else")
	}
	testutil.Git(t, s.app, "worktree", "unlock", s.step)
	s.remove(RemoveWorktreeOptions{})
	s.gone()
}

// git can't delete all of the folder, which it only notices halfway.
func TestRemoveWorktreeRetryHalfDone(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can delete everything")
	}
	s := newStepTask(t)
	testutil.Git(t, s.step, "switch", "--quiet", "--detach")
	head := testutil.Commit(t, s.step, "a.txt", "a\n", "On no branch")
	writeFile(t, filepath.Join(s.app, ".git", "info", "exclude"), "build/\n")
	build := filepath.Join(s.step, "build")
	writeFile(t, filepath.Join(build, "out"), "x\n")
	if err := os.Chmod(build, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(build, 0o755) })

	res, err := s.rm("app-s1", RemoveWorktreeOptions{Force: true})
	if err == nil || !strings.Contains(err.Error(), "ermission denied") || strings.Contains(err.Error(), "nothing was changed") ||
		!strings.Contains(err.Error(), "the task still records the worktree; delete the rest of the folder and run the command again") {
		t.Fatalf("read-only folder: %v", err)
	}
	if res == nil || !res.Partial || res.DetachedHead != head || len(res.Branches) > 0 {
		t.Fatalf("read-only folder: %+v", res)
	}
	if !s.branchExists(s.app, "t1-s1") || !slices.Contains(s.recorded(), "app-s1") {
		t.Error("the branch or the record is gone")
	}
	// git may or may not have got to the .git file.
	s.refused("app-s1", RemoveWorktreeOptions{Force: true}, "delete the folder and run the command again")
	writeFile(t, filepath.Join(s.step, ".git"), "gitdir: "+filepath.Join(s.app, ".git", "worktrees", "app-s1")+"\n")
	s.refused("app-s1", RemoveWorktreeOptions{Force: true}, "delete the folder and run the command again")

	if err := os.Chmod(build, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(s.step); err != nil {
		t.Fatal(err)
	}
	if res := s.remove(RemoveWorktreeOptions{}); !res.FolderGone || res.Partial || len(res.Branches) != 1 || s.branchExists(s.app, "t1-s1") {
		t.Errorf("rerun: %+v", res)
	}
}

// A builder commits while the command fetches.
func TestRemoveWorktreeMovedDuringCheck(t *testing.T) {
	for _, detached := range []bool{false, true} {
		t.Run(fmt.Sprintf("detached=%v", detached), func(t *testing.T) {
			s := newStepTask(t)
			want := "branch t1-s1 moved from "
			if detached {
				testutil.Git(t, s.step, "switch", "--quiet", "--detach")
				want = "something else was checked out during the check"
			}
			testutil.Commit(t, s.step, "a.txt", "a\n", "A")
			script := filepath.Join(s.env.Root, "upload-pack")
			writeFile(t, script, "#!/bin/sh\n(cd '"+s.step+"' && echo late > late.txt && git add late.txt && git commit --quiet -m Late) >&2\nexec git upload-pack \"$@\"\n")
			if err := os.Chmod(script, 0o755); err != nil {
				t.Fatal(err)
			}
			testutil.Git(t, s.app, "config", "remote.origin.uploadpack", script)
			res, err := s.rm("app-s1", RemoveWorktreeOptions{Force: true})
			if err == nil || res != nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "nothing was changed") {
				t.Errorf("%+v, %v", res, err)
			}
			if !exists(filepath.Join(s.step, "late.txt")) || !s.branchExists(s.app, "t1-s1") || !slices.Contains(s.recorded(), "app-s1") {
				t.Error("something was removed")
			}
		})
	}
}

// Deleting the first branch moves the second one, with a git hook.
func TestRemoveWorktreeMovedBeforeDeletion(t *testing.T) {
	s := newStepTask(t)
	s.integrate()
	testutil.Git(t, s.step, "switch", "--quiet", "-c", "side")
	late := testutil.Git(t, s.app, "commit-tree", "-p", "t1", "-m", "Late", "t1^{tree}")
	hook := filepath.Join(s.app, ".git", "hooks", "reference-transaction")
	writeFile(t, hook, "#!/bin/sh\nif [ \"$1\" = committed ] && grep -q refs/heads/side; then git update-ref refs/heads/t1-s1 "+late+"; fi\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := s.rm("app-s1", RemoveWorktreeOptions{})
	if err == nil || res == nil || !strings.Contains(err.Error(), "to "+late) || len(res.Branches) != 1 || res.Branches[0].Name != "side" {
		t.Fatalf("%+v, %v", res, err)
	}
	if got := testutil.Git(t, s.app, "rev-parse", "refs/heads/t1-s1"); got != late || !slices.Contains(s.recorded(), "app-s1") {
		t.Errorf("t1-s1 is at %s, recorded %v", got, s.recorded())
	}
	s.refused("app-s1", RemoveWorktreeOptions{}, "branch t1-s1 has 1 commit that isn't")
}

// The folder goes, but the branch can't be deleted.
func TestRemoveWorktreeRetryBranch(t *testing.T) {
	s := newStepTask(t)
	tip := testutil.Commit(t, s.step, "a.txt", "a\n", "A")
	lock := filepath.Join(s.app, ".git", "refs", "heads", "t1-s1.lock")
	writeFile(t, lock, "")
	res, err := s.rm("app-s1", RemoveWorktreeOptions{Force: true})
	if err == nil || res == nil || len(res.Branches) > 0 || !strings.Contains(err.Error(), "the task still records the worktree") {
		t.Fatalf("locked branch: %+v, %v", res, err)
	}
	if exists(s.step) || !slices.Contains(s.recorded(), "app-s1") {
		t.Error("the folder is still there, or the record is gone")
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if res := s.remove(RemoveWorktreeOptions{Force: true}); !res.FolderGone || !slices.Equal(res.Branches, []events.DeletedBranch{{Name: "t1-s1", SHA: tip}}) {
		t.Errorf("rerun: %+v", res)
	}
}

func TestRemoveWorktreeOtherBranches(t *testing.T) {
	s := newStepTask(t)
	s.integrate()
	// The step's worktree is on another branch than the recorded one.
	testutil.Git(t, s.step, "switch", "--quiet", "-c", "side")
	testutil.Commit(t, s.step, "side.txt", "side\n", "Side")
	s.refused("app-s1", RemoveWorktreeOptions{}, "app-s1: branch side has 1 commit that isn't in another branch of the task, landed or pushed\n"+
		"nothing was changed; --force removes the worktree and deletes the branches anyway")
	testutil.Git(t, s.step, "reset", "--quiet", "--hard", "HEAD~1")
	if res := s.remove(RemoveWorktreeOptions{}); len(res.Branches) != 2 || s.branchExists(s.app, "side") || s.branchExists(s.app, "t1-s1") {
		t.Errorf("result %+v", res)
	}
}

// The step's worktree has the task branch checked out, and the main one doesn't.
func TestRemoveWorktreeKeepsTaskBranch(t *testing.T) {
	s := newStepTask(t)
	testutil.Git(t, s.wt, "switch", "--quiet", "-c", "aside")
	testutil.Git(t, s.step, "switch", "--quiet", "t1")
	testutil.Commit(t, s.step, "a.txt", "a\n", "A")
	res := s.remove(RemoveWorktreeOptions{})
	if !s.branchExists(s.app, "t1") || len(res.Branches) != 1 || res.Branches[0].Name != "t1-s1" ||
		!hasLine(res.Notes, "app-s1: keeping branch t1, which the task records for app") {
		t.Errorf("result %+v", res)
	}
}

func TestRemoveWorktreeKeepsDefaultBranch(t *testing.T) {
	s := newStepTask(t)
	testutil.Git(t, s.app, "switch", "--quiet", "--detach")
	testutil.Git(t, s.step, "switch", "--quiet", "main")
	res := s.remove(RemoveWorktreeOptions{})
	if !s.branchExists(s.app, "main") || len(res.Branches) != 1 || !hasLine(res.Notes, "keeping branch main, the default branch") {
		t.Errorf("result %+v", res)
	}
}

func TestRemoveWorktreeDetached(t *testing.T) {
	s := newStepTask(t)
	testutil.Git(t, s.step, "switch", "--quiet", "--detach")
	head := testutil.Commit(t, s.step, "a.txt", "a\n", "A")
	s.refused("app-s1", RemoveWorktreeOptions{}, "app-s1: detached HEAD has 1 commit that isn't in another branch")
	res := s.remove(RemoveWorktreeOptions{Force: true})
	if !res.Forced || res.DetachedHead != head || len(res.Branches) != 1 || res.Branches[0].Name != "t1-s1" {
		t.Errorf("result %+v", res)
	}
	evs := logged(t, s.dir)
	if d := dataOf[events.WorktreeRemovedData](t, evs[len(evs)-1]); d.DetachedHead != head {
		t.Errorf("event %s", evs[len(evs)-1].Data)
	}
}

func TestRemoveWorktreeUnmanaged(t *testing.T) {
	f := newFixture(t, "")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "t9", filepath.Join(f.tasks, "t9", "app-x"))
	if _, err := RemoveWorktree(context.Background(), f.c, f.entry("t9"), "app-x", RemoveWorktreeOptions{}); err == nil || !strings.Contains(err.Error(), "isn't managed by mh") {
		t.Errorf("unmanaged: %v", err)
	}
}

// Another repo's branch of the same name keeps nothing.
func TestRemoveWorktreeOtherRepo(t *testing.T) {
	s := newStepTask(t)
	s.new(NewOptions{Name: "t1", Repos: []string{"lib"}})
	testutil.Git(t, filepath.Join(s.dir, "lib"), "branch", "--quiet", "-m", "t1", "lib-only")
	if err := Update(s.dir, func(f *File) error {
		for i := range f.Worktrees {
			if f.Worktrees[i].Dir == "lib" {
				f.Worktrees[i].Branch = "lib-only"
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	testutil.Commit(t, s.step, "a.txt", "a\n", "A")
	testutil.Git(t, s.app, "branch", "lib-only", "t1-s1")
	s.refused("app-s1", RemoveWorktreeOptions{}, "branch t1-s1 has 1 commit that isn't")
}
