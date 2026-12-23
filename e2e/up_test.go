package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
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
		"[runner]\ntmux_socket = \""+sock+"\"\n"+
		"[[runner.pinned]]\nname = \"notes\"\ndir = \""+e.Home+"\"\npanes = [\"echo ran >> "+pinned+"\", \"\"]\n")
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

	testutil.KillTmux(sock)
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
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
	mustMH(t, e.Root, "task", "run", "second")
	waitFile(t, log, "ENV coordinator second\n")
	tmux("send-keys", "-t", "=home:second.1", "echo done >> "+log, "Enter")
	if got := waitFile(t, log, "done\n"); strings.Count(got, "ENV coordinator second\n") != 1 {
		t.Errorf("claude log = %q", got)
	}

	// A coordinator that survived the reboot drill, outside tmux, keeps its task's window from opening.
	testutil.KillTmux(sock)
	pid, stop := testutil.Sleeper(t)
	p, err := procx.Get(pid)
	if err != nil {
		t.Fatal(err)
	}
	err = session.Update(filepath.Join(tasks, "first"), "s1", func(r *session.Record, _ bool) (bool, error) {
		r.Role, r.PID, r.PIDStart = session.RoleCoordinator, pid, p.Start
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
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
