package e2e

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// integrateStep commits a step in the extra worktree app-step and fast-forwards the
// task branch to it.
func (l *landRepo) integrateStep() (step, tip string) {
	l.Helper()
	mustMH(l.T, l.taskDir, "task", "add-worktree", "app", "--name", "step")
	step = filepath.Join(l.taskDir, "app-step")
	testutil.Commit(l, step, "work.txt", "one\n", "Step 1")
	tip = testutil.Commit(l, step, "work.txt", "one\ntwo\n", "Step 2")
	l.git("merge", "--quiet", "--ff-only", "t1-step")
	return step, tip
}

// landRewritten squashes the task branch, changes the step's own lines in the squash
// and lands it, so that no landing rule finds the step's commits.
func (l *landRepo) landRewritten() {
	l.Helper()
	l.squash("Add work")
	writeFile(l.T, filepath.Join(l.wt, "work.txt"), "one\n2\n")
	l.git("commit", "--quiet", "--all", "--amend", "--no-edit")
	head := l.git("rev-parse", "HEAD")
	l.landed(l.remote(), l.land(head, "--unreviewed"), head)
	writeFile(l.T, filepath.Join(l.taskDir, "progress.md"), "---\nphase: done\napproved: 2026-01-15\nsteps:\n  - {id: 1, worktree: app-step, status: done}\n---\n")
}

// ready checks that the task is ready to archive, and that an archive agrees.
func (l *landRepo) ready() {
	l.Helper()
	if out := mustMH(l.T, l.taskDir, "task", "status").stdout; !strings.Contains(out, "\nattention:    ready to archive\n") || strings.Contains(out, "isn't one of the task's worktrees") {
		l.Errorf("status:\n%s", out)
	}
	if r := mh(l.T, l.root, nil, "task", "archive", "t1"); r.code != 0 || r.stderr != "" {
		l.Fatalf("archive: %+v", r)
	}
	if branchExists(l.T, l.app, "t1") || branchExists(l.T, l.app, "t1-step") {
		l.Error("archive kept a branch")
	}
}

// stuck checks that the step branch keeps the task from being archived, and runs the
// command that the status names, which needs --force. It returns that one's output.
func (l *landRepo) stuck() string {
	l.Helper()
	const command = "task rm-worktree t1 app-step"
	want := "\nnot ready:    app-step: branch t1-step has commits that haven't landed on origin/" + l.branch +
		"\n              mh " + command + " takes a step worktree out of the task\n"
	if out := mustMH(l.T, l.taskDir, "task", "status").stdout; !strings.Contains(out, want) {
		l.Errorf("status:\n%s\nwant %s", out, want)
	}
	if r := mh(l.T, l.root, nil, "task", "archive", "t1"); r.code != 1 || !strings.Contains(r.stderr, "app-step: branch t1-step has commits") {
		l.Fatalf("archive: %+v", r)
	}
	args := strings.Fields(command)
	want = "mh: app-step: branch t1-step has 2 commits that aren't in another branch of the task, landed or pushed\n" +
		"they were in t1 before it was rewritten\n" +
		"nothing was changed; --force removes the worktree and deletes the branch anyway\n"
	if r := mh(l.T, l.root, nil, args...); r.code != 1 || r.stdout != "" || r.stderr != want || !branchExists(l.T, l.app, "t1-step") {
		l.Fatalf("rm-worktree: %+v, want %s", r, want)
	}
	return mustMH(l.T, l.root, append(args, "--force")...).stdout
}

// TestRmWorktreeAfterRewrite takes out the step's worktree only after the landing.
func TestRmWorktreeAfterRewrite(t *testing.T) {
	bothDefaults(t, func(t *testing.T, branch string) {
		l := newLandRepo(t, branch)
		step, tip := l.integrateStep()
		l.landRewritten()
		if out, want := l.stuck(), "removed worktree app-step and branch t1-step (was "+tip[:12]+")\n"; out != want || exists(step) {
			t.Errorf("rm-worktree --force printed %q, want %q", out, want)
		}
		l.ready()
	})
}

// TestRmWorktreeAtIntegration has the same history, with the worktree taken out as
// soon as the task branch has the step.
func TestRmWorktreeAtIntegration(t *testing.T) {
	bothDefaults(t, func(t *testing.T, branch string) {
		l := newLandRepo(t, branch)
		step, tip := l.integrateStep()
		r := mustMH(t, l.taskDir, "task", "rm-worktree", "app-step")
		if want := "removed worktree app-step and branch t1-step (was " + tip[:12] + ")\n"; r.stdout != want || r.stderr != "" || exists(step) {
			t.Errorf("rm-worktree: %+v, want %q", r, want)
		}
		l.landRewritten()
		l.ready()
	})
}

// TestRmWorktreeRemovedByHand has the step's worktree removed without mh.
func TestRmWorktreeRemovedByHand(t *testing.T) {
	t.Run("with its branch", func(t *testing.T) {
		l := newLandRepo(t, "main")
		step, _ := l.integrateStep()
		l.landRewritten()
		testutil.Git(t, l.app, "worktree", "remove", step)
		testutil.Git(t, l.app, "branch", "--quiet", "-D", "t1-step")
		l.ready()
	})
	t.Run("without its branch", func(t *testing.T) {
		l := newLandRepo(t, "main")
		step, tip := l.integrateStep()
		l.landRewritten()
		l.remove(step)
		if out, want := l.stuck(), "removed worktree app-step, whose folder was already gone, and branch t1-step (was "+tip[:12]+")\n"; out != want {
			t.Errorf("rm-worktree --force printed %q, want %q", out, want)
		}
		l.ready()
	})
}
