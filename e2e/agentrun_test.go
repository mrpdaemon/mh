package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestAgentRun runs the reviewer on the fake adapter, with the real binary as {mh}.
func TestAgentRun(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	app := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\n"+
		"[roles.reviewer]\nharness = \"fake\"\n")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	taskDir := filepath.Join(tasks, "t1")
	writeFile(t, filepath.Join(taskDir, "notes", "b.md"), "Review it.\n")

	script := filepath.Join(e.Root, "script.json")
	writeFile(t, script, `{"touch":["`+filepath.Join(taskDir, "app", "x.txt")+`"]}`)
	r := mh(t, taskDir, []string{"MH_FAKE_SCRIPT=" + script}, "agent", "run", "reviewer", "--brief", "notes/b.md", "--out", "notes/r.md")
	if r.code != 0 || !strings.HasPrefix(r.stdout, "findings: "+filepath.Join(taskDir, "notes", "r.md")+"\nsession: fake-session\n"+
		"WARNING: HEAD or status changed during the run in: app\n\n## Summary\n") {
		t.Fatalf("agent run: %+v", r)
	}
	r = mh(t, taskDir, nil, "agent", "run", "reviewer", "--brief", "notes/b.md", "--out", "notes/r.md", "--resume")
	if r.code != 0 || !strings.Contains(r.stdout, "session: fake-session\n") {
		t.Errorf("resume: %+v", r)
	}
}

// TestTaskProfile creates a task with a profile and reviews it with the profile's reviewer.
func TestTaskProfile(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	app := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\n"+
		"[profiles.p.roles.reviewer]\nharness = \"fake\"\n")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run", "--profile", "p", "--role", "reviewer.model=m1")
	taskDir := filepath.Join(tasks, "t1")
	writeFile(t, filepath.Join(taskDir, "notes", "b.md"), "Review it.\n")
	mustMH(t, taskDir, "agent", "run", "reviewer", "--brief", "notes/b.md", "--out", "notes/r.md")
	evs := readEvents(t, taskDir)
	if got := eventTypes(evs); !slices.Equal(got, []string{"task.created", "worktree.added", "run.started", "run.finished"}) {
		t.Fatalf("events %v", got)
	}
	if data := string(evs[2].Data); !strings.Contains(data, `"harness":"fake"`) || !strings.Contains(data, `"model":"m1"`) {
		t.Errorf("run.started %s", data)
	}

	var in struct {
		Profile string
		Roles   map[string]map[string]string
	}
	out := mustMH(t, taskDir, "task", "show", "--json").stdout
	if err := json.Unmarshal([]byte(out), &in); err != nil {
		t.Fatal(err)
	}
	want := map[string]map[string]string{"coordinator": {"harness": "claude-code"}, "reviewer": {"harness": "fake", "model": "m1"}}
	if in.Profile != "p" || !reflect.DeepEqual(in.Roles, want) {
		t.Errorf("show --json: %s", out)
	}
}

// TestAgentRunSIGTERM checks that a signal to mh stops the harness's whole process group.
func TestAgentRunSIGTERM(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	app := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\n"+
		"[roles.reviewer]\nharness = \"fake\"\n")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	taskDir := filepath.Join(tasks, "t1")
	writeFile(t, filepath.Join(taskDir, "notes", "b.md"), "Review it.\n")
	out := filepath.Join(taskDir, "notes", "r.md")
	writeFile(t, out, "old findings\n")
	pidFile := filepath.Join(e.Root, "child.pid")
	script := filepath.Join(e.Root, "script.json")
	writeFile(t, script, `{"delay":"60s","child_pid_file":"`+pidFile+`"}`)

	var stdout, stderr bytes.Buffer
	cmd := exec.Command(mhBin, "agent", "run", "reviewer", "--brief", "notes/b.md", "--out", "notes/r.md")
	cmd.Dir, cmd.Stdout, cmd.Stderr = taskDir, &stdout, &stderr
	cmd.Env = append(os.Environ(), "MH_FAKE_SCRIPT="+script)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var waitErr error
	done := make(chan struct{})
	go func() { waitErr = cmd.Wait(); close(done) }()
	// SIGTERM first, so mh stops the fake agent's process group too.
	t.Cleanup(func() {
		select {
		case <-done:
			return
		default:
		}
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	})
	pid := waitPID(t, pidFile)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("mh didn't exit after SIGTERM")
	}
	err := waitErr
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 || !strings.HasPrefix(stderr.String(), "REVIEW FAILED: cancelled\n") {
		t.Fatalf("exit %v, stdout %q, stderr %q", err, stdout.String(), stderr.String())
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != "old findings\n" {
		t.Errorf("--out is %q, %v", b, err)
	}
	// The run's own PID is in run.started, and a cancelled run still logs run.failed, which reads as interrupted.
	evs := readEvents(t, taskDir)
	if got := eventTypes(evs); !slices.Equal(got, []string{"task.created", "worktree.added", "run.started", "run.failed"}) {
		t.Fatalf("events %v", got)
	}
	if want := `"pid":` + strconv.Itoa(cmd.Process.Pid) + `}`; !strings.HasSuffix(string(evs[2].Data), want) ||
		!strings.Contains(string(evs[3].Data), `"reason":"cancelled"`) {
		t.Errorf("events %+v", evs[2:])
	}
	if s := mustMH(t, taskDir, "task", "status").stdout; !strings.Contains(s, "  notes/r.md  interrupted, <1m ago: cancelled\n") {
		t.Errorf("task status:\n%s", s)
	}
	if s := mustMH(t, e.Root, "task", "list").stdout; !strings.Contains(s, "  stopped: never started, notes/r.md interrupted\n") {
		t.Errorf("task list:\n%s", s)
	}
	deadline := time.Now().Add(5 * time.Second)
	for alive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("child %d survived", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// waitPID waits for the fake agent to write its child's PID, and kills the child at cleanup.
func waitPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if b, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the fake agent never started its child")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// alive reports whether pid exists and isn't a zombie, which a container
// whose PID 1 doesn't reap orphans may leave behind.
func alive(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return false
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	fields := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
	return len(fields) == 0 || fields[0] != "Z"
}
