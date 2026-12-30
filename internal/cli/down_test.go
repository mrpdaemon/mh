package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestDownUsage(t *testing.T) {
	dir := rolesTask(t)
	for _, tt := range []struct {
		want string
		args []string
	}{
		{"--wait and --now can't be used together", []string{"--wait", "5m", "--now"}},
		{`--wait "soon" is not a duration such as 10m, or 0`, []string{"--wait", "soon"}},
		{`--wait "-1m" is not a duration`, []string{"--wait=-1m"}},
		{`--wait "" is not a duration`, []string{"--wait", ""}},
		{"<task> must not be empty", []string{"t1", ""}},
	} {
		if code, _, errOut := run(t, append([]string{"down"}, tt.args...)...); code != ExitUsage || !strings.HasPrefix(errOut, "mh: "+tt.want) {
			t.Errorf("%q: exit %d, stderr %q", tt.args, code, errOut)
		}
	}
	if code, _, errOut := run(t, "down", "t1", "nope"); code != ExitFailure || !strings.HasSuffix(errOut, " (nothing was changed)\n") {
		t.Errorf("an unknown task: exit %d, stderr %q", code, errOut)
	}
	wantWindDown(t, "after errors", dir, false)
}

// TestDownWait checks where the limit comes from, with a coordinator in a turn that never ends.
func TestDownWait(t *testing.T) {
	dir := rolesTask(t)
	const now, late = "stopped in a turn", "stopped in a turn at the time limit"
	for _, tt := range []struct {
		want string
		args []string
	}{
		{now, []string{"--now"}},
		{now, []string{"--wait", "0"}},
		{now, []string{"--set", "down.wait=0"}},
		{late, []string{"--set", "down.wait=20ms"}},
		{late, []string{"--set", "down.wait=0", "--wait", "20ms"}},
	} {
		sessiontest.Put(t, dir, "s1", session.RoleCoordinator, sessiontest.Start(t, sessiontest.Sleep))
		err := session.Update(dir, "s1", func(r *session.Record, _ bool) (bool, error) {
			r.Ended, r.EndReason, r.Activity = time.Time{}, "", session.Working
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		_, out, errOut := run(t, append([]string{"down", "t1", "t1", "--set=runner.kind=terminal"}, tt.args...)...)
		want := "TASK  STATUS       DETAIL\nt1    interrupted  " + tt.want + "\ninterrupted 1\ncontinue each with:\n  mh task run t1\n"
		if out != want {
			t.Errorf("%q: stdout:\n%s\nwant:\n%s\nstderr %q", tt.args, out, want, errOut)
		}
	}
}

func TestDownWithoutTasks(t *testing.T) {
	_, tasks := taskSetup(t)
	if code, out, errOut := run(t, "down"); code != ExitOK || out != "no active tasks in "+tasks+"\n" || errOut != "" {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

// TestDownWithoutSessions has a coordinator that only its pane can show.
func TestDownWithoutSessions(t *testing.T) {
	dir := unseenTask(t)
	sock := testutil.Tmux(t)
	testutil.StubAgent(t, "agy")
	t.Setenv("MH_SET", "runner.tmux.socket="+sock)
	down := func(what string, wantCode int, row string, args ...string) {
		t.Helper()
		code, out, errOut := run(t, append([]string{"down", "--now"}, args...)...)
		if code != wantCode || !strings.Contains(out, "\n"+row+"\n") || errOut != "" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", what, code, out, errOut)
		}
	}
	const cantTell = "t1    NOT STOPPED  unseen doesn't report its sessions, so mh can't tell whether a coordinator runs"
	down("no pane", ExitFailure, cantTell)
	wantWindDown(t, "no pane", dir, true)
	down("the terminal runner", ExitFailure, cantTell, "--set=runner.kind=terminal")

	if code, _, errOut := run(t, "task", "run", "t1"); code != ExitOK {
		t.Fatalf("task run: %s", errOut)
	}
	agent := "=home:t1.1"
	waitShell(t, sock, agent)
	down("an idle pane", ExitOK, "t1    not running")
	wantWindDown(t, "an idle pane", dir, false)

	tmuxOutput(t, sock, "send-keys", "-t", agent, "sleep 1000", "Enter")
	waitCommand(t, sock, agent, "sleep")
	pane := tmuxOutput(t, sock, "display-message", "-p", "-t", agent, "#{pane_id}")
	down("a busy pane", ExitFailure, "t1    NOT STOPPED  unseen doesn't report its sessions: quit the coordinator in pane "+pane)
	wantWindDown(t, "a busy pane", dir, true)
}

// TestDownInside runs mh down in coordinators that mh has no session of, and in one that it has.
func TestDownInside(t *testing.T) {
	above := startHarness(t).Name
	dir := unseenTask(t)
	sock := testutil.Tmux(t)
	testutil.StubAgent(t, "agy")
	t.Setenv("MH_SET", "runner.tmux.socket="+sock)
	if code, _, errOut := run(t, "task", "run", "t1"); code != ExitOK {
		t.Fatalf("task run: %s", errOut)
	}
	waitShell(t, sock, "=home:t1.1")
	const refusal = "mh: mh down runs inside the coordinator of t1, which it would stop; run it from another terminal, or name other tasks (nothing was changed)\n"
	refused := func(what string) {
		t.Helper()
		if code, out, errOut := run(t, "down", "--now"); code != ExitFailure || out != "" || errOut != refusal {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", what, code, out, errOut)
		}
		wantWindDown(t, what, dir, false)
	}
	unseenCommand(t, above)
	t.Setenv("MH_ROLE", "coordinator")
	t.Setenv("MH_TASK_DIR", dir)
	refused("by its environment")
	t.Setenv("MH_ROLE", "")
	t.Setenv("TMUX", "inside")
	t.Setenv("TMUX_PANE", tmuxOutput(t, sock, "display-message", "-p", "-t", "=home:t1.1", "#{pane_id}"))
	refused("by its pane")
	unseenCommand(t, "unseen")
	if code, out, errOut := run(t, "down", "--now"); code != ExitOK || !strings.Contains(out, "\nt1    not running\n") {
		t.Errorf("at the pane's shell: exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	// As after a restart of tmux: the pane has the recorded ID, but it isn't in the task's window.
	tmuxOutput(t, sock, "rename-window", "-t", "=home:t1", "other")
	for _, command := range []string{"unseen", above} {
		unseenCommand(t, command)
		code, out, errOut := run(t, "down", "--now")
		if code != ExitFailure || !strings.Contains(out, "\nt1    NOT STOPPED  unseen doesn't report its sessions, so mh can't tell") || errOut != "" {
			t.Errorf("in a pane that reuses the ID, under %s: exit %d, stdout %q, stderr %q", command, code, out, errOut)
		}
	}
	wantWindDown(t, "in a pane that reuses the ID", dir, true)
}
