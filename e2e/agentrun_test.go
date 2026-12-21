package e2e

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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
	mh := func(dir string, env []string, args ...string) (code int, stdout, stderr string) {
		t.Helper()
		var out, errb bytes.Buffer
		cmd := exec.Command(mhBin, args...)
		cmd.Dir, cmd.Stdout, cmd.Stderr = dir, &out, &errb
		cmd.Env = append(os.Environ(), env...)
		err := cmd.Run()
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return code, out.String(), errb.String()
	}
	if code, _, errOut := mh(e.Root, nil, "task", "new", "t1", "--repos", "app", "--no-run"); code != 0 {
		t.Fatalf("task new: %s", errOut)
	}
	taskDir := filepath.Join(tasks, "t1")
	writeFile(t, filepath.Join(taskDir, "notes", "b.md"), "Review it.\n")

	script := filepath.Join(e.Root, "script.json")
	writeFile(t, script, `{"touch":["`+filepath.Join(taskDir, "app", "x.txt")+`"]}`)
	code, out, errOut := mh(taskDir, []string{"MH_FAKE_SCRIPT=" + script}, "agent", "run", "reviewer", "--brief", "notes/b.md", "--out", "notes/r.md")
	if code != 0 || !strings.HasPrefix(out, "findings: "+filepath.Join(taskDir, "notes", "r.md")+"\nsession: fake-session\n"+
		"WARNING: HEAD or status changed during the run in: app\n\n## Summary\n") {
		t.Fatalf("agent run: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, out, errOut = mh(taskDir, nil, "agent", "run", "reviewer", "--brief", "notes/b.md", "--out", "notes/r.md", "--resume")
	if code != 0 || !strings.Contains(out, "session: fake-session\n") {
		t.Errorf("resume: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

// TestAgentRunSIGTERM checks that a signal to mh stops the harness's whole process group.
func TestAgentRunSIGTERM(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	app := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\n"+
		"[roles.reviewer]\nharness = \"fake\"\n")
	create := exec.Command(mhBin, "task", "new", "t1", "--repos", "app", "--no-run")
	create.Dir = e.Root
	if out, err := create.CombinedOutput(); err != nil {
		t.Fatalf("task new: %v\n%s", err, out)
	}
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

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
