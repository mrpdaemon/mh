package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestUp is the reboot drill: kill the tmux server, then rebuild its windows.
func TestUp(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	t.Setenv("PATH", filepath.Dir(mhBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	app := testutil.Clone(t, testutil.Origin(t))
	tasks := filepath.Join(e.Root, "tasks")
	pinned := filepath.Join(e.Root, "pinned")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\n"+
		"[runner.tmux]\nsocket = \""+sock+"\"\n"+
		"[[runner.tmux.pinned]]\nname = \"notes\"\ndir = \""+e.Home+"\"\npanes = [\"echo ran >> "+pinned+"\", \"\"]\n")
	tmux := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("tmux", append([]string{"-L", sock}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	list := func() string {
		return tmux("list-windows", "-a", "-F", "#{session_name}:#{window_index} #{window_id} #{window_name} #{window_panes}")
	}

	mustMH(t, e.Root, "task", "new", "first", "--repos", "app")
	waitFile(t, log, "ENV coordinator first\n")
	mustMH(t, e.Root, "task", "new", "second", "--repos", "app", "--no-run")
	testutil.Git(t, app, "worktree", "add", "-q", "-b", "v2", filepath.Join(tasks, "v2", "app"))
	writeFile(t, filepath.Join(tasks, "broken", ".mh", "task.toml"), "schema = [")

	first := filepath.Join(tasks, "first")
	writeFile(t, filepath.Join(first, "progress.md"),
		"---\nphase: implementing\napproved: 2026-12-18\nsteps: [{id: 1, worktree: app, status: implementing}]\n---\n")
	pid, stop := testutil.Sleeper(t)
	putCoordinator(t, first, "s0", pid)
	if r := mustMH(t, e.Root, "task", "list"); !strings.Contains(r.stdout, "waiting on agents, <1m: step 1 implementing\n") {
		t.Errorf("task list before the reboot:\n%s", r.stdout)
	}

	stop()
	testutil.KillTmux(sock)
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	checkStopped(t, e.Root)
	// check runs mh up; the broken task always fails, and the others all have status.
	check := func(status, count string, args ...string) {
		t.Helper()
		r := mh(t, e.Root, nil, append([]string{"up"}, args...)...)
		start := "WINDOW  SESSION  STATUS\nnotes   home     " + status + "\nfirst   home     " + status +
			"\nsecond  home     " + status + "\nbroken  -        FAILED: reading "
		end := "\nv2      home     " + status + "\n" + count + ", skipped 0, failed 1\n"
		if len(args) == 0 || args[0] != "--dry-run" {
			end += "attach with: tmux -L " + sock + " attach -t home\n"
		}
		if r.code != 1 || r.stderr != "mh: failed: broken\n" || !strings.HasPrefix(r.stdout, start) || !strings.HasSuffix(r.stdout, end) {
			t.Errorf("up %v: exit %d, stderr %q, stdout:\n%s", args, r.code, r.stderr, r.stdout)
		}
	}
	check("would create", "would create 4, already open 0", "--dry-run")
	if exec.Command("tmux", "-L", sock, "has-session").Run() == nil {
		t.Fatal("up --dry-run started a tmux server")
	}

	check("created", "created 4, already open 0")
	waitFile(t, pinned, "ran\n")
	if got := tmux("list-windows", "-t", "=home", "-F", "#{window_name} #{window_panes}"); got != "notes 2\nfirst 2\nsecond 2\nv2 2" {
		t.Errorf("windows = %q", got)
	}
	agent := "=home:first.1"
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(tmux("capture-pane", "-p", "-J", "-t", agent), "/mh:new-task"); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the coordinator command was never typed")
		}
	}
	before := list()
	check("already open", "created 0, already open 4")
	if after := list(); after != before {
		t.Errorf("the second up changed the windows:\n%s\nwere:\n%s", after, before)
	}
	if exists(log) {
		t.Errorf("claude ran before Enter")
	}
	tmux("send-keys", "-t", agent, "Enter")
	if got := waitFile(t, log, "ENV coordinator first\n"); !strings.Contains(got, "[/mh:new-task]\n") {
		t.Errorf("claude log = %q", got)
	}

	// task run replaces the command that up left typed, so it runs once.
	if r := mustMH(t, e.Root, "task", "run", "second"); !strings.Contains(r.stdout, "coordinator started in tmux session home, window second\n") {
		t.Errorf("task run second: %+v", r)
	}
	waitFile(t, log, "ENV coordinator second\n")
	tmux("send-keys", "-t", "=home:second.1", "echo done >> "+log, "Enter")
	if got := waitFile(t, log, "done\n"); strings.Count(got, "ENV coordinator second\n") != 1 {
		t.Errorf("claude log = %q", got)
	}

	// A coordinator that survived the reboot drill, outside tmux, keeps its task's window from opening.
	testutil.KillTmux(sock)
	pid, stop = testutil.Sleeper(t)
	putCoordinator(t, first, "s1", pid)
	r := mh(t, e.Root, nil, "up")
	if want := fmt.Sprintf("\nfirst   home     skipped: its coordinator is running (process %d)\n", pid); !strings.Contains(r.stdout, want) ||
		!strings.Contains(r.stdout, "created 3, already open 0, skipped 1, failed 1\n") {
		t.Errorf("up with a live coordinator: %+v", r)
	}
	stop()
	r = mh(t, e.Root, nil, "up")
	if !strings.Contains(r.stdout, "\nfirst   home     created\n") {
		t.Errorf("up once the coordinator is gone: %+v", r)
	}
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(tmux("capture-pane", "-p", "-J", "-t", agent), "/mh:new-task"); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the command wasn't typed once the coordinator was gone")
		}
	}

	testutil.KillTmux(sock)
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	check("created", "created 4, already open 0", "--resume")
	waitFile(t, log, "ENV coordinator first\n")
	if got := waitFile(t, log, "ENV coordinator second\n"); strings.Count(got, "[/mh:new-task]\n") != 2 {
		t.Errorf("claude log = %q", got)
	}
}

// TestUpAfterDown restarts the coordinators of tasks that wind down in their open windows.
func TestUpAfterDown(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	t.Setenv("PATH", filepath.Dir(mhBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	tasks := filepath.Join(e.Root, "tasks")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[runner.tmux]\nsocket = \""+sock+"\"\n")
	mustMH(t, e.Root, "repo", "add", testutil.Clone(t, testutil.Origin(t)), "--name", "app")
	tmux := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("tmux", append([]string{"-L", sock}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	waitPane := func(name string, ok func(command string) bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); !ok(tmux("display-message", "-p", "-t", "=home:"+name+".1", "#{pane_current_command}")); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the coordinator's pane of %s never got there", name)
			}
		}
	}
	for _, name := range []string{"busy", "free", "unmarked"} {
		mustMH(t, e.Root, "task", "new", name, "--repos", "app")
		waitFile(t, log, "ENV coordinator "+name+"\n")
		waitPane(name, procx.IsShell)
		if name == "unmarked" {
			continue
		}
		if _, err := task.SetWindDown(filepath.Join(tasks, name), name, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	tmux("send-keys", "-t", "=home:busy.1", "sleep 1000", "Enter")
	waitPane("busy", func(command string) bool { return command == "sleep" })
	list := func() string { return tmux("list-panes", "-a", "-F", "#{window_id} #{pane_id} #{window_name}") }
	before := list()

	r := mustMH(t, e.Root, "up", "--resume")
	for _, want := range []string{
		"\nbusy      home     already open: still winding down: sleep is running in the coordinator's pane\n",
		"\nfree      home     restarted\n",
		"\nunmarked  home     already open\n",
		"\ncreated 0, restarted 1, already open 2, skipped 0, failed 0\n",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("up doesn't print %q:\n%s", want, r.stdout)
		}
	}
	for deadline := time.Now().Add(10 * time.Second); strings.Count(waitFile(t, log, ""), "ENV coordinator free\n") < 2; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the coordinator of free wasn't restarted")
		}
	}
	waitPane("free", procx.IsShell)
	if after := list(); after != before {
		t.Errorf("up changed the panes:\n%s\nwere:\n%s", after, before)
	}
	for name, want := range map[string]string{"busy": "winddown.started", "free": "winddown.lifted"} {
		if types := eventTypes(readEvents(t, filepath.Join(tasks, name))); types[len(types)-1] != want {
			t.Errorf("events of %s: %q", name, types)
		}
	}
	if r := mustMH(t, e.Root, "up", "--resume"); !strings.Contains(r.stdout, "\ncreated 0, already open 3, skipped 0, failed 0\n") || r.stderr != "" {
		t.Errorf("a second up: %+v", r)
	}
	if got := waitFile(t, log, ""); strings.Count(got, "ENV coordinator ") != 4 {
		t.Errorf("claude log = %q", got)
	}

	// Once its pane is free, the busy one gets its turn.
	tmux("send-keys", "-t", "=home:busy.1", "C-c")
	waitPane("busy", procx.IsShell)
	if r := mustMH(t, e.Root, "up", "--resume"); !strings.Contains(r.stdout, "\nbusy      home     restarted\n") {
		t.Errorf("a third up: %+v", r)
	}
}

// putCoordinator records process pid as the task's idle coordinator.
func putCoordinator(t *testing.T, dir, id string, pid int) {
	t.Helper()
	p, err := procx.Get(pid)
	if err != nil {
		t.Fatal(err)
	}
	err = session.Update(dir, id, func(r *session.Record, _ bool) (bool, error) {
		r.Role, r.PID, r.PIDStart = session.RoleCoordinator, pid, p.Start
		r.SetActivity(session.Idle, time.Now())
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// checkStopped checks that task list has first's phase and steps, and no live session.
func checkStopped(t *testing.T, dir string) {
	t.Helper()
	r := mustMH(t, dir, "task", "list")
	if !strings.Contains(r.stdout, "\nfirst            implementing  0/1    <1m   stopped, <1m: step 1 implementing\n") {
		t.Errorf("task list after the reboot:\n%s", r.stdout)
	}
	var list []struct {
		Name     string
		Sessions []struct {
			ID   string
			Live bool
		}
	}
	if err := json.Unmarshal([]byte(mustMH(t, dir, "task", "list", "--json").stdout), &list); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, task := range list {
		for _, s := range task.Sessions {
			n++
			if s.Live {
				t.Errorf("%s: session %s reads as live", task.Name, s.ID)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d sessions, want 1", n)
	}
}
