package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// waitCalls waits until the stub claude has logged n launches and returns the log.
func waitCalls(t *testing.T, log string, n int) string {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		b, _ := os.ReadFile(log)
		if strings.Count(string(b), "ENV ") >= n {
			return string(b)
		}
	}
	t.Fatalf("claude wasn't launched %d times", n)
	return ""
}

func TestTaskNewAndRunTmux(t *testing.T) {
	e, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	set := []string{"--set", "runner.tmux_socket=" + sock}
	dir := filepath.Join(tasks, "t1")
	plugin := filepath.Join(e.DataHome, "mh", "claude-code", "plugin")

	code, out, errOut := run(t, append([]string{"task", "new", "t1", "--repos", "app", "--from", "ABC-1 it's; urgent"}, set...)...)
	if code != ExitOK || !strings.Contains(out, "coordinator started in tmux session mh, window t1") ||
		!strings.Contains(out, "attach with: tmux -L "+sock+" attach -t mh") {
		t.Fatalf("task new: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	got := waitCalls(t, log, 1)
	want := "ARGS [--plugin-dir] [" + plugin + "] [--model] [opus] [--effort] [high] [/mh:new-task ABC-1 it's; urgent]\nPWD " + dir + "\nENV coordinator t1\n"
	if got != want {
		t.Errorf("launch log = %q\nwant %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(plugin, "commands", "new-task.md")); err != nil {
		t.Errorf("plugin not generated: %v", err)
	}

	// With the window open, task run and a re-run of task new only focus it.
	t.Chdir(filepath.Join(dir, "app"))
	focused := "coordinator window already open in tmux session mh\nattach with: tmux -L " + sock + " attach -t mh\n"
	code, out, errOut = run(t, append([]string{"task", "run"}, set...)...)
	if code != ExitOK || out != focused {
		t.Errorf("task run with window: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, out, errOut = run(t, append([]string{"task", "new", "t1", "--repos", "app"}, set...)...)
	if code != ExitOK || !strings.HasSuffix(out, focused) {
		t.Errorf("task new re-run with window: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if got := tmuxOutput(t, sock, "list-windows", "-a", "-F", "#{window_name}"); got != "t1" {
		t.Errorf("windows = %q, want one t1", got)
	}
	if err := exec.Command("tmux", "-L", sock, "kill-window", "-t", "=mh:t1").Run(); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = run(t, append([]string{"task", "run", "t1"}, set...)...)
	if code != ExitOK || !strings.Contains(out, "coordinator started") {
		t.Errorf("task run without window: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if got := waitCalls(t, log, 2); !strings.Contains(got, "[--effort] [high] [/mh:new-task]\n") {
		t.Errorf("relaunch log = %q", got)
	}

	if code, _, _ := run(t, append([]string{"task", "run", "nope"}, set...)...); code != ExitFailure {
		t.Errorf("task run nope: exit %d", code)
	}
	if code, _, _ := run(t, "task", "run", "a", "b"); code != ExitUsage {
		t.Errorf("task run a b: exit %d", code)
	}
}

func tmuxOutput(t *testing.T, sock string, args ...string) string {
	t.Helper()
	out, err := exec.Command("tmux", append([]string{"-L", sock}, args...)...).Output()
	if err != nil {
		t.Fatalf("tmux %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func TestTaskNewForeground(t *testing.T) {
	_, tasks := taskSetup(t)
	testutil.StubClaude(t)
	var dir string
	var argv, env []string
	foregroundExec = func(d, _ string, a, e []string) error {
		dir, argv, env = d, a, e
		return nil
	}
	t.Cleanup(func() { foregroundExec = nil })
	code, out, errOut := run(t, "task", "new", "t1", "--repos", "app", "--set", "runner.kind=foreground")
	if code != ExitOK || !strings.Contains(out, "app: ready") {
		t.Fatalf("task new: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if dir != filepath.Join(tasks, "t1") || argv[0] != "claude" || argv[len(argv)-1] != "/mh:new-task" {
		t.Errorf("exec in %q: %q", dir, argv)
	}
	if !slices.Contains(env, "MH_ROLE=coordinator") || !slices.Contains(env, "MH_TASK=t1") || !slices.Contains(env, "MH_TASK_DIR="+dir) {
		t.Errorf("env lacks the MH_ variables")
	}
}

func TestInstallClaudeCode(t *testing.T) {
	testutil.Env(t)
	testutil.StubClaude(t)
	code, out, errOut := run(t, "install", "claude-code")
	if code != ExitOK || !strings.Contains(out, "plugin: valid") {
		t.Errorf("install: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if code, _, _ := run(t, "install", "claude-code", "extra"); code != ExitUsage {
		t.Errorf("extra arg: exit %d", code)
	}
	if code, _, _ := run(t, "install", "bogus"); code != ExitUsage {
		t.Errorf("unknown integration: exit %d", code)
	}
	t.Setenv("PATH", t.TempDir())
	if code, _, errOut := run(t, "install", "claude-code"); code != ExitFailure || !strings.Contains(errOut, "claude not found") {
		t.Errorf("without claude: exit %d, stderr %q", code, errOut)
	}
}
