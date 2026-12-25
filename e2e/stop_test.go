package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestCoordinatorLifecycle runs, stops, relaunches and archives a coordinator.
// The stub claude keeps running, and the test records its sessions, as the hooks would.
func TestCoordinatorLifecycle(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	pids := filepath.Join(e.Root, "pids")
	t.Setenv("STUB_STAY", pids)
	t.Setenv("PATH", filepath.Dir(mhBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	tasks := filepath.Join(e.Root, "tasks")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[runner]\ntmux_socket = \""+sock+"\"\n")
	mustMH(t, e.Root, "repo", "add", testutil.Clone(t, testutil.Origin(t)), "--name", "app")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	dir := filepath.Join(tasks, "t1")
	transcripts := filepath.Join(e.Home, ".claude", "projects", task.ClaudeSlug(dir))

	launches := 0
	// start runs the coordinator, checks its last arguments, and records it as session id.
	start := func(id, lastArgs string, args ...string) (pid int) {
		t.Helper()
		if r := mustMH(t, e.Root, append([]string{"task", "run", "t1"}, args...)...); !strings.HasPrefix(r.stdout, "coordinator started in tmux session home, window t1\n") || r.stderr != "" {
			t.Errorf("run %q: %+v", args, r)
		}
		launches++
		var lines []string
		for deadline := time.Now().Add(10 * time.Second); len(lines) < launches; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("claude started %d times, want %d", len(lines), launches)
			}
			b, _ := os.ReadFile(pids)
			lines = strings.SplitAfter(string(b), "\n")
			lines = lines[:len(lines)-1] // empty, or still being written
		}
		var pane string
		if _, err := fmt.Sscan(lines[launches-1], &pid, &pane); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(log); err != nil || !strings.HasSuffix(string(b), " "+lastArgs+"\nPWD "+dir+"\nENV coordinator t1\n") {
			t.Errorf("run %q: claude log = %q, %v; want the last call to end in %s", args, b, err, lastArgs)
		}
		sessiontest.Put(t, dir, id, session.RoleCoordinator, pid)
		err := session.Update(dir, id, func(r *session.Record, _ bool) (bool, error) {
			r.Harness, r.TmuxPane, r.Ended, r.EndReason = config.HarnessClaudeCode, pane, time.Time{}, ""
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(transcripts, id+".jsonl"), `{"type":"user","entrypoint":"cli","message":{"content":"hi"}}`+"\n"+`{"type":"assistant","message":{"content":[{"type":"text","text":"ok"}]}}`+"\n")
		return pid
	}
	stopped := func(id string, pid int) string {
		return fmt.Sprintf("stopped session %s (coordinator, process %d)\n", id, pid)
	}
	stop := func(id string, pid int) {
		t.Helper()
		if r := mustMH(t, e.Root, "task", "stop", "t1"); r.stdout != stopped(id, pid) || r.stderr != "" {
			t.Errorf("stop: %+v", r)
		}
		waitShell(t, sock, "=home:t1.1")
	}

	pid := start("s-1", "[/mh:new-task]")
	for _, args := range [][]string{{"task", "run", "t1"}, {"task", "run", "--continue", "t1"}} {
		if r := mustMH(t, e.Root, args...); !strings.HasPrefix(r.stdout, fmt.Sprintf("coordinator already running in tmux session home (process %d)\n", pid)) {
			t.Errorf("%q with a live coordinator: %+v", args, r)
		}
	}
	stop("s-1", pid)
	stop("s-1", start("s-1", "[--resume] [s-1]", "--continue"))
	pid = start("s-2", "[/mh:new-task]")

	if r := mh(t, e.Root, nil, "task", "archive", "--force", "t1"); r.code != 1 || !strings.Contains(r.stderr, "use --stop to end it") || !exists(dir) {
		t.Errorf("archive of a live task: %+v", r)
	}
	if r := mustMH(t, e.Root, "task", "archive", "--stop", "t1"); !strings.Contains(r.stdout, stopped("s-2", pid)) || r.stderr != "" {
		t.Errorf("archive --stop: %+v", r)
	}
	if b, _ := os.ReadFile(pids); strings.Count(string(b), "\n") != launches {
		t.Errorf("claude started %d times, want %d:\n%s", strings.Count(string(b), "\n"), launches, b)
	}
	evs := readEvents(t, filepath.Join(tasks, ".archived-tasks", "t1"))
	if got, want := eventTypes(evs), []string{"task.created", "worktree.added", "session.ended", "session.ended", "session.ended", "archived"}; !slices.Equal(got, want) {
		t.Errorf("events %v, want %v", got, want)
	}
}

// waitShell waits for any shell, since macOS's /bin/sh runs as bash.
func waitShell(t *testing.T, sock, pane string) {
	t.Helper()
	var got string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		out, _ := exec.Command("tmux", "-L", sock, "display-message", "-p", "-t", pane, "#{pane_current_command}").Output()
		if got = strings.TrimSpace(string(out)); procx.IsShell(got) {
			return
		}
	}
	t.Fatalf("pane %s runs %q, want a shell", pane, got)
}
