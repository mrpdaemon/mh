package cli

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const (
	liftedNote = "mh: t1 is no longer winding down, so agents can start in it again\n"
	keptNote   = "mh: t1 is still winding down (mh down): only the user lifts that, with `mh task run t1` in another terminal\n"
)

func windDown(t *testing.T, dir string) {
	t.Helper()
	if _, err := task.SetWindDown(dir, "t1", time.Now()); err != nil {
		t.Fatal(err)
	}
}

func wantWindDown(t *testing.T, what, dir string, want bool) {
	t.Helper()
	if w, err := task.ReadWindDown(dir); err != nil || (w != nil) != want {
		t.Errorf("%s: mark %+v, %v; want one: %v", what, w, err, want)
	}
}

// TestTaskRunFailsWindingDown checks that a start that fails keeps the mark, and
// that the same start lifts it once it works.
func TestTaskRunFailsWindingDown(t *testing.T) {
	_, tasks := taskSetup(t)
	testutil.StubClaude(t)
	execs := countExecs(t)
	dir := filepath.Join(tasks, "t1")
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	windDown(t, dir)
	fails := func(what, want string, args ...string) {
		t.Helper()
		code, _, errOut := run(t, append([]string{"task", "run", "t1", "--set", "runner.kind=terminal"}, args...)...)
		if code != ExitFailure || !strings.Contains(errOut, want) || strings.Contains(errOut, "winding down") {
			t.Errorf("%s: exit %d, stderr %q", what, code, errOut)
		}
		wantWindDown(t, what, dir, true)
	}
	setTerminal(t, false)
	fails("without a terminal", "there's no terminal here")
	setTerminal(t, true)
	fails("nothing to continue", "", "--continue")
	pid, stop := testutil.Sleeper(t)
	recordCoordinator(t, dir, pid, "")
	fails("a live coordinator elsewhere", "is already running")
	stop()
	path, bin := os.Getenv("PATH"), t.TempDir()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	fails("without claude", "terminal runner: ")
	t.Setenv("PATH", path)
	if *execs != 0 {
		t.Errorf("claude was started %d times", *execs)
	}

	code, _, errOut := run(t, "task", "run", "t1", "--set", "runner.kind=terminal")
	if code != ExitOK || !strings.Contains(errOut, liftedNote) || *execs != 1 {
		t.Errorf("exit %d, stderr %q, %d starts", code, errOut, *execs)
	}
	wantWindDown(t, "after the start", dir, false)
}

// TestTaskRunByAgentWindingDown checks that an agent can't call off mh down.
func TestTaskRunByAgentWindingDown(t *testing.T) {
	_, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	testutil.StubClaude(t)
	dir := filepath.Join(tasks, "t1")
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	windDown(t, dir)
	pane := tmuxOutput(t, sock, "new-session", "-d", "-s", "other", "-P", "-F", "#{pane_id}")
	taskRun := func(what, want string) {
		t.Helper()
		code, out, errOut := run(t, "task", "run", "t1", "--set", "runner.tmux.socket="+sock)
		if code != ExitOK || !strings.HasPrefix(out, "coordinator already running in tmux session other (") || errOut != want {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", what, code, out, errOut)
		}
		wantWindDown(t, what, dir, want == keptNote)
	}

	recordCoordinator(t, dir, os.Getpid(), pane)
	taskRun("in the coordinator's session", keptNote)
	pid, _ := testutil.Sleeper(t)
	recordCoordinator(t, dir, pid, pane)
	t.Setenv("MH_ROLE", "builder")
	taskRun("in a builder's process", keptNote)
	t.Setenv("MH_ROLE", "")
	taskRun("in another terminal", liftedNote)
}

// TestAgentStartsNothingWindingDown runs mh in a second session of a task whose
// coordinator has ended. A new one would lift the mark as its session starts.
func TestAgentStartsNothingWindingDown(t *testing.T) {
	_, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	execs := countExecs(t)
	setTerminal(t, true)
	dir := filepath.Join(tasks, "t1")
	inTmux := "--set=runner.tmux.socket=" + sock
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	sessiontest.Put(t, dir, "extra", session.RoleExtra, os.Getpid())
	refused := func(what string, args ...string) {
		t.Helper()
		windDown(t, dir)
		before := testutil.Tree(t, dir)
		code, out, errOut := run(t, append([]string{"task", "run", "t1"}, args...)...)
		if code != ExitFailure || out != "" || errOut != keptNote {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", what, code, out, errOut)
		}
		if !maps.Equal(before, testutil.Tree(t, dir)) {
			t.Errorf("%s changed the task folder", what)
		}
	}
	refused("without a window", inTmux)
	refused("with new roles", inTmux, "--role", "coordinator.model=sonnet")
	refused("in this terminal", "--here", inTmux)
	refused("with the terminal runner", "--set=runner.kind=terminal")
	if exec.Command("tmux", "-L", sock, "has-session", "-t", "=home").Run() == nil {
		t.Error("a window was opened")
	}

	if _, err := task.LiftWindDown(dir, "t1", events.LiftedByRun); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := run(t, "task", "run", "t1", inTmux); code != ExitOK {
		t.Fatalf("task run without the mark: %s", errOut)
	}
	waitCalls(t, log, 1)
	waitShell(t, sock, "=home:t1.1")
	refused("with a free window", inTmux)
	waitCalls(t, log, 1)
	if *execs != 0 {
		t.Errorf("claude was started %d times here", *execs)
	}
}

// TestTaskRunOwnPaneWindingDown runs mh in the coordinator's pane without a
// terminal, as an agent there would whose session mh has missed.
func TestTaskRunOwnPaneWindingDown(t *testing.T) {
	_, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	dir := filepath.Join(tasks, "t1")
	set := "--set=runner.tmux.socket=" + sock
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", set); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	waitCalls(t, log, 1)
	waitShell(t, sock, "=home:t1.1")
	windDown(t, dir)
	setTerminal(t, false)
	t.Setenv("TMUX", "inside")
	t.Setenv("TMUX_PANE", tmuxOutput(t, sock, "display-message", "-p", "-t", "=home:t1.1", "#{pane_id}"))
	code, out, errOut := run(t, "task", "run", "t1", set)
	if code != ExitOK || !strings.Contains(out, "mh itself runs in the coordinator's pane") || errOut != keptNote {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	wantWindDown(t, "in the coordinator's pane", dir, true)

	t.Setenv("TMUX", "")
	if code, out, errOut := run(t, "task", "run", "t1", set); code != ExitOK || !strings.Contains(out, "coordinator started") || !strings.HasPrefix(errOut, liftedNote) {
		t.Errorf("from another pane: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	wantWindDown(t, "after the relaunch", dir, false)
}

// TestUpWindingDown covers who may end the wind-down with mh up, and its messages.
func TestUpWindingDown(t *testing.T) {
	_, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	dir := filepath.Join(tasks, "t1")
	set := "--set=runner.tmux.socket=" + sock
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", set); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	waitCalls(t, log, 1)
	waitShell(t, sock, "=home:t1.1")
	windDown(t, dir)
	up := func(what, status, count, note string, args ...string) {
		t.Helper()
		code, out, errOut := run(t, append([]string{"up", "--resume", set}, args...)...)
		want := "WINDOW  SESSION  STATUS\nt1      home     " + status + "\n" + count + ", skipped 0, failed 0\n"
		if code != ExitOK || !strings.HasPrefix(out, want) || !strings.HasPrefix(errOut, note) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", what, code, out, errOut)
		}
		wantWindDown(t, what, dir, note != liftedNote)
	}
	const dryNote = "mh: t1 would no longer be winding down\n"
	const kept, open = "already open: still winding down", "created 0, already open 1"

	up("dry run", "would restart", "would create 0, would restart 1, already open 0", dryNote, "--dry-run")
	pid, stop := testutil.Sleeper(t)
	recordCoordinator(t, dir, os.Getpid(), "")
	up("in the coordinator's session", kept, open, keptNote)
	recordCoordinator(t, dir, pid, "")
	t.Setenv("MH_ROLE", "builder")
	up("in a builder's process", kept, open, keptNote)
	t.Setenv("MH_ROLE", "")
	up("dry run with a live coordinator", "already open", "would create 0, already open 1", dryNote, "--dry-run")
	up("with a live coordinator", "already open", open, liftedNote)
	stop()

	windDown(t, dir)
	t.Setenv("TMUX", "inside")
	t.Setenv("TMUX_PANE", tmuxOutput(t, sock, "display-message", "-p", "-t", "=home:t1.1", "#{pane_id}"))
	setTerminal(t, false)
	up("in the coordinator's pane, without a terminal", kept, open, keptNote)
	setTerminal(t, true)
	up("in the coordinator's pane", "already open: mh up itself runs in the coordinator's pane; to start it there: mh task run t1", open, liftedNote)
	t.Setenv("TMUX", "")

	windDown(t, dir)
	up("in another terminal", "restarted", "created 0, restarted 1, already open 0", liftedNote)
	waitCalls(t, log, 2)

	// TMUX_PANE is still the recorded pane, as if a new tmux server had reused its ID.
	windDown(t, dir)
	tmuxOutput(t, sock, "kill-window", "-t", "=home:t1")
	t.Setenv("TMUX", "inside")
	setTerminal(t, false)
	up("in another pane with the same ID", "created", "created 1, already open 0", liftedNote)
	t.Setenv("TMUX", "")
	waitCalls(t, log, 3)

	windDown(t, dir)
	code, out, errOut := run(t, "up", "--set=runner.kind=terminal")
	if code != ExitFailure || out != "" || !strings.HasPrefix(errOut, liftedNote+"mh: mh up opens tmux windows, but ") || !strings.HasSuffix(errOut, ":\n  mh task run t1\n") {
		t.Errorf("terminal runner: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	wantWindDown(t, "terminal runner", dir, false)
}
