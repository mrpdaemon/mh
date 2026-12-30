package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/down"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// wantFrozen checks whether the task is frozen, and returns its mark.
func wantFrozen(t *testing.T, what, dir string, want bool) *task.Frozen {
	t.Helper()
	f, err := task.ReadFrozen(dir)
	if err != nil || (f != nil) != want {
		t.Fatalf("%s: mark %+v, %v; want one: %v", what, f, err, want)
	}
	return f
}

func TestFreezeErrors(t *testing.T) {
	dir := rolesTask(t)
	tasks := filepath.Dir(dir)
	testutil.Git(t, filepath.Join(dir, "app"), "worktree", "add", "--quiet", "--detach", filepath.Join(tasks, "loose", "app"))
	if code, _, errOut := run(t, "task", "new", "broken", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatal(errOut)
	}
	writeTestFile(t, filepath.Join(tasks, "broken", ".mh", "task.toml"), "broken")
	const unchanged = " (nothing was changed)\n"
	for _, tt := range []struct {
		code       int
		want, tail string
		args       []string
	}{
		{ExitUsage, "--note must be a single line", "\n", []string{"freeze", "t1", "--note", "one\ntwo"}},
		{ExitUsage, "--wait and --now can't be used together", "\n", []string{"freeze", "t1", "--wait", "5m", "--now"}},
		{ExitUsage, `--wait "soon" is not a duration`, "\n", []string{"freeze", "t1", "--wait", "soon"}},
		{ExitUsage, "<task> must not be empty", "\n", []string{"freeze", ""}},
		{ExitUsage, "<task> must not be empty", "\n", []string{"unfreeze", ""}},
		{ExitUsage, "accepts 1 arg(s)", "\n", []string{"freeze"}},
		{ExitUsage, "accepts 1 arg(s)", "\n", []string{"unfreeze", "t1", "t2"}},
		{ExitFailure, "no task matches", unchanged, []string{"freeze", "nope"}},
		{ExitFailure, "no task matches", unchanged, []string{"unfreeze", "nope"}},
		{ExitFailure, filepath.Join(tasks, "loose") + " isn't managed by mh", unchanged, []string{"freeze", "loose"}},
		{ExitFailure, "", unchanged, []string{"freeze", "broken"}},
	} {
		if code, out, errOut := run(t, append([]string{"task"}, tt.args...)...); code != tt.code || out != "" || !strings.HasPrefix(errOut, "mh: "+tt.want) || !strings.HasSuffix(errOut, tt.tail) {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", tt.args, code, out, errOut)
		}
	}
	for _, name := range []string{"t1", "broken"} {
		wantFrozen(t, "after errors", filepath.Join(tasks, name), false)
	}
	wantWindDown(t, "after errors", dir, false)
}

// TestFreezeUnfreeze has an idle task and the terminal runner.
func TestFreezeUnfreeze(t *testing.T) {
	e, tasks := taskSetup(t)
	t.Setenv("MH_SET", "runner.kind=terminal")
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app,lib", "--no-run"); code != ExitOK {
		t.Fatal(errOut)
	}
	dir := filepath.Join(tasks, "t1")
	app, lib := filepath.Join(dir, "app"), filepath.Join(dir, "lib")
	works := func(want string, args ...string) {
		t.Helper()
		if code, out, errOut := run(t, append([]string{"task"}, args...)...); code != ExitOK || out != want || errOut != "" {
			t.Errorf("%q: exit %d, stderr %q, stdout:\n%s\nwant:\n%s", args, code, errOut, out, want)
		}
	}
	works("t1 isn't frozen\n", "unfreeze", "t1")
	works("t1 is frozen: "+dir+"\n  note: waits for  the API\nbring it back with: mh task unfreeze t1\n", "freeze", "t1", "--note", "waits for\x1b the API")
	mark := wantFrozen(t, "freeze", dir, true)
	since := mark.SinceText(time.Now())
	frozen := "t1 is already frozen since " + since + "\n"
	works(frozen+"  note: waits for  the API\n", "freeze", "t1")
	works(frozen+"  note: later\n", "freeze", "t1", "--note", "later")
	works(frozen, "freeze", "t1", "--note", "")
	works(frozen+"  note: later\n", "freeze", "t1", "--note", "later", "--now")
	if got := wantFrozen(t, "the notes", dir, true); !got.Since.Equal(mark.Since) || got.Note != "later" {
		t.Errorf("mark %+v, want the time of %+v", got, mark)
	}
	works("no events\n", "events", "t1", "--type", "winddown.started")

	// Meanwhile the default branch moves on, and one worktree has work.
	testutil.Commit(t, app, "work.txt", "one\n", "Work")
	writeTestFile(t, filepath.Join(app, "dirty.txt"), "dirty\n")
	other := testutil.Clone(t, testutil.Git(t, app, "remote", "get-url", "origin"))
	for _, name := range []string{"a", "b"} {
		testutil.Commit(t, other, name+".txt", name, "Add "+name)
	}
	testutil.Git(t, other, "push", "--quiet", "origin", "HEAD:main")
	// As a crash while freezing leaves it.
	windDown(t, dir)
	head := "t1 is no longer frozen (since " + since + ", <1m)\n"
	works(head+"  note: later\n"+
		"WORKTREE  BRANCH  BEHIND           STATE\n"+
		"app       t1      2 (origin/main)  1 ahead, uncommitted changes\n"+
		"lib       t1      0 (origin/main)  clean\n"+
		"continue with: mh task run t1\n", "unfreeze", "t1")
	wantFrozen(t, "unfreeze", dir, false)
	wantWindDown(t, "unfreeze", dir, false)
	if _, err := os.Stat(filepath.Join(app, "dirty.txt")); err != nil {
		t.Error(err)
	}

	// An unreadable mark, a fetch that fails, and a worktree that's gone, whose repo needs no fetch.
	writeTestFile(t, filepath.Join(dir, ".mh", task.FrozenName), "broken")
	for _, dir := range []string{app, lib} {
		testutil.Git(t, dir, "remote", "set-url", "origin", filepath.Join(e.Root, "gone.git"))
	}
	if err := os.RemoveAll(lib); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := run(t, "task", "unfreeze", "t1")
	want := "t1 is no longer frozen\n" +
		"WORKTREE  BRANCH  BEHIND           STATE\n" +
		"app       t1      2 (origin/main)  1 ahead, uncommitted changes\n" +
		"lib       t1      -                missing\n" +
		"continue with: mh task run t1\n"
	if code != ExitOK || out != want || !strings.HasPrefix(errOut, "mh: warning: app: fetch failed: ") || strings.Count(errOut, "mh: warning: ") != 1 || !strings.HasSuffix(errOut, "; counting against local refs\n") {
		t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errOut, out, want)
	}
	wantFrozen(t, "an unreadable mark", dir, false)

	writeTestFile(t, filepath.Join(dir, ".mh", task.FrozenName), "broken")
	works("t1 is frozen: "+dir+"\nbring it back with: mh task unfreeze t1\n", "freeze", "t1")
	wantFrozen(t, "freezing again", dir, true)
}

// TestUnfreezeFetchesOnce has two worktrees of one repo.
func TestUnfreezeFetchesOnce(t *testing.T) {
	_, tasks := taskSetup(t)
	t.Setenv("MH_SET", "runner.kind=terminal")
	dir := filepath.Join(tasks, "t1")
	for _, args := range [][]string{{"new", "t1", "--repos", "app", "--no-run"}, {"add-worktree", "t1", "app", "--name", "step-2"}} {
		if code, _, errOut := run(t, append([]string{"task"}, args...)...); code != ExitOK {
			t.Fatal(errOut)
		}
	}
	testutil.Git(t, filepath.Join(dir, "app"), "remote", "set-url", "origin", filepath.Join(tasks, "gone.git"))
	freeze(t, tasks, "t1", "")
	code, out, errOut := run(t, "task", "unfreeze", "t1")
	if code != ExitOK || strings.Count(out, "0 (origin/main)") != 2 || strings.Count(errOut, "fetch failed") != 1 {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestFreezeClosesWindow(t *testing.T) {
	_, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	testutil.StubClaude(t)
	t.Setenv("MH_SET", "runner.tmux.socket="+sock)
	for _, args := range [][]string{{"t1"}, {"t2", "--no-run"}} {
		if code, _, errOut := run(t, append([]string{"task", "new", "--repos", "app"}, args...)...); code != ExitOK {
			t.Fatal(errOut)
		}
	}
	waitShell(t, sock, "=home:t1.1")
	tmuxOutput(t, sock, "new-window", "-d", "-t", "=home:", "-n", "t2")
	windows := func() string { return tmuxOutput(t, sock, "list-windows", "-a", "-F", "#{window_name}") }
	const bringBack = "\nbring it back with: mh task unfreeze "
	for _, tt := range []struct{ name, tail string }{
		{"t2", "t2\nnote: left tmux window t2 in session home open, since mh didn't record it for this task\n"},
		{"t1", "t1\n"},
	} {
		if code, out, errOut := run(t, "task", "freeze", tt.name); code != ExitOK || !strings.HasSuffix(out, bringBack+tt.tail) || errOut != "" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", tt.name, code, out, errOut)
		}
		wantFrozen(t, tt.name, filepath.Join(tasks, tt.name), true)
	}
	if got := windows(); strings.Contains(got, "t1") || !strings.Contains(got, "t2") {
		t.Errorf("windows %q", got)
	}
	if code, _, errOut := run(t, "task", "unfreeze", "t1"); code != ExitOK {
		t.Error(errOut)
	}
	if got := windows(); strings.Contains(got, "t1") {
		t.Errorf("windows after unfreezing %q", got)
	}
}

// TestFreezeUnseen has a harness that hides its coordinator from mh, and no pane that could show one.
func TestFreezeUnseen(t *testing.T) {
	dir := unseenTask(t)
	sock := testutil.Tmux(t)
	testutil.StubAgent(t, "agy")
	const warning = "mh: warning: unseen doesn't report its sessions, so mh can't tell whether a coordinator of t1 still runs: if one does, quit it yourself\n"
	frozen := "t1 is frozen: " + dir + "\nbring it back with: mh task unfreeze t1\n"
	freezes := func(what, wantOut string, args ...string) {
		t.Helper()
		if code, out, errOut := run(t, append([]string{"task", "freeze", "t1"}, args...)...); code != ExitOK || out != wantOut || errOut != warning {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", what, code, out, errOut)
		}
		wantFrozen(t, what, dir, true)
		wantWindDown(t, what, dir, false)
		if _, err := task.Unfreeze(dir, "t1"); err != nil {
			t.Fatal(err)
		}
	}
	freezes("the terminal runner", frozen, "--set=runner.kind=terminal")

	t.Setenv("MH_SET", "runner.tmux.socket="+sock)
	freezes("no window", frozen)
	if code, _, errOut := run(t, "task", "run", "t1"); code != ExitOK {
		t.Fatalf("task run: %s", errOut)
	}
	waitShell(t, sock, "=home:t1.1")
	// The recorded window has another name by now, and another one has the task's.
	tmuxOutput(t, sock, "rename-window", "-t", "=home:t1", "other")
	tmuxOutput(t, sock, "new-window", "-d", "-t", "=home:", "-n", "t1")
	freezes("another window", frozen+"note: left tmux window t1 in session home open, since mh didn't record it for this task\n")
	if got := tmuxOutput(t, sock, "list-windows", "-a", "-F", "#{window_name}"); got != "other\nt1" {
		t.Errorf("windows %q", got)
	}
}

// TestFreezeNotStopped has a harness that hides its coordinator from mh, but a pane that may show it.
func TestFreezeNotStopped(t *testing.T) {
	dir := unseenTask(t)
	sock := testutil.Tmux(t)
	testutil.StubAgent(t, "agy")
	t.Setenv("MH_SET", "runner.tmux.socket="+sock)
	if code, _, errOut := run(t, "task", "run", "t1"); code != ExitOK {
		t.Fatalf("task run: %s", errOut)
	}
	const agent = "=home:t1.1"
	waitShell(t, sock, agent)
	tmuxOutput(t, sock, "send-keys", "-t", agent, "sleep 1000", "Enter")
	waitCommand(t, sock, agent, "sleep")
	refused := func(what, detail string) {
		t.Helper()
		code, out, errOut := run(t, "task", "freeze", "t1")
		if code != ExitFailure || !strings.HasPrefix(out, "TASK  STATUS       DETAIL\nt1    NOT STOPPED  unseen doesn't report its sessions"+detail) ||
			errOut != "mh: t1 isn't frozen: something in it still runs, or may; run mh task freeze t1 again once that's settled\n" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", what, code, out, errOut)
		}
		wantFrozen(t, what, dir, false)
		wantWindDown(t, what, dir, true)
	}
	refused("a busy pane", ": quit the coordinator in pane ")
	if got := tmuxOutput(t, sock, "list-windows", "-a", "-F", "#{window_name}"); got != "t1" {
		t.Errorf("windows %q", got)
	}
	testutil.FailTmux(t, "list-windows")
	refused("tmux fails", ", so mh can't tell whether a coordinator runs (tmux list-windows: ")
}

// TestFreezeStartedMeanwhile has a session that starts after the wind-down's last look.
func TestFreezeStartedMeanwhile(t *testing.T) {
	dir := rolesTask(t)
	next := sessiontest.Start(t, sessiontest.Sleep)
	sessiontest.Put(t, dir, "next", session.RoleCoordinator, next)
	record, aside := filepath.Join(dir, ".mh", "sessions", "next.toml"), filepath.Join(t.TempDir(), "next.toml")
	if err := os.Rename(record, aside); err != nil {
		t.Fatal(err)
	}
	first := sessiontest.Start(t, `trap 'mv "$1" "$2"; exit' TERM; echo ready; while :; do sleep 0.05; done`, aside, record)
	sessiontest.Put(t, dir, "first", session.RoleCoordinator, first)
	code, out, errOut := run(t, "task", "freeze", "t1", "--now", "--set=runner.kind=terminal")
	if code != ExitFailure || !strings.HasPrefix(out, "TASK  STATUS  DETAIL\nt1    started again\n") ||
		errOut != "mh: t1 isn't frozen: it was started again meanwhile; run mh task freeze t1 again once that's settled\n" {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	wantFrozen(t, "started meanwhile", dir, false)
}

// TestWhyNotDownStartedAgain has a task that was started again, and marked by another mh down since.
func TestWhyNotDownStartedAgain(t *testing.T) {
	dir := rolesTask(t)
	windDown(t, dir)
	res := down.Task{Name: "t1", Outcome: down.StartedAgain}
	want := "it was started again meanwhile; run mh task freeze t1 again once that's settled"
	if why := whyNotDown(t.Context(), &task.Entry{Dir: dir}, &res); why != want || res.Outcome != down.StartedAgain {
		t.Errorf("%q, %+v", why, res)
	}
}

// TestFreezeInside runs both commands in the task's own coordinator.
func TestFreezeInside(t *testing.T) {
	dir := rolesTask(t)
	t.Setenv("MH_SET", "runner.kind=terminal")
	refused := func(want string, args ...string) {
		t.Helper()
		before := testutil.Tree(t, filepath.Join(dir, ".mh"))
		if code, out, errOut := run(t, append([]string{"task"}, args...)...); code != ExitFailure || out != "" || errOut != "mh: "+want+" (nothing was changed)\n" {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
		if after := testutil.Tree(t, filepath.Join(dir, ".mh")); fmt.Sprint(before) != fmt.Sprint(after) {
			t.Errorf("%q changed the task", args)
		}
	}
	recordCoordinator(t, dir, os.Getpid(), "")
	refused("mh task freeze runs inside the coordinator of t1, which it would stop; run it from another terminal", "freeze", "t1", "--now")
	freeze(t, filepath.Dir(dir), "t1", "")
	refused("an agent of t1 runs this command, and only the user brings the task back: run it in another terminal", "unfreeze", "t1")
	wantFrozen(t, "unfreeze by an agent", dir, true)
}
