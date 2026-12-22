package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/launch"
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
	if code != ExitOK || !strings.Contains(out, "coordinator started in tmux session home, window t1") ||
		!strings.Contains(out, "attach with: tmux -L "+sock+" attach -t home") {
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
	focused := "coordinator window already open in tmux session home\nattach with: tmux -L " + sock + " attach -t home\n"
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
	if err := exec.Command("tmux", "-L", sock, "kill-window", "-t", "=home:t1").Run(); err != nil {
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

func TestTaskSessionLayouts(t *testing.T) {
	for _, c := range []struct{ layout, session string }{
		{"per-project", "tasks"},
		{"single", "all"},
	} {
		for _, inside := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s inside=%v", c.layout, inside), func(t *testing.T) {
				taskSetup(t)
				sock := testutil.Tmux(t)
				log := testutil.StubClaude(t)
				if inside {
					testutil.InsideTmux(t, sock, "work")
				}
				set := []string{"--set", "runner.tmux_socket=" + sock, "--set", "runner.layout=" + c.layout,
					"--set", "runner.home_session=tasks", "--set", "runner.session=all"}
				client := func(want string) {
					t.Helper()
					if inside {
						if got := testutil.TmuxClientSession(t, sock); got != want {
							t.Errorf("client shows %q, want %q", got, want)
						}
					}
				}
				for i, args := range [][]string{{"task", "new", "t1", "--repos", "app"}, {"task", "run", "t1"}} {
					code, out, errOut := run(t, append(args, set...)...)
					if code != ExitOK || !strings.Contains(out, "coordinator started in tmux session "+c.session+", window t1\n") ||
						strings.Contains(out, "attach with:") == inside {
						t.Fatalf("%v: exit %d, stdout %q, stderr %q", args, code, out, errOut)
					}
					waitCalls(t, log, i+1)
					client(c.session)
					if got := tmuxOutput(t, sock, "list-windows", "-t", "="+c.session, "-F", "#{window_name}"); got != "t1" {
						t.Errorf("windows in %s = %q", c.session, got)
					}
					if inside {
						tmuxOutput(t, sock, "switch-client", "-t", "=work")
						client("work")
					}
					tmuxOutput(t, sock, "kill-window", "-t", "="+c.session+":t1")
				}
			})
		}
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

// stubHarness is a second interactive harness, run by a testutil.StubAgent called stub.
type stubHarness struct{ prepareErr error }

func (stubHarness) Name() string { return "stub" }

func (h stubHarness) Prepare(_ context.Context, _ *config.Loaded, in harness.Launch) error {
	if h.prepareErr != nil {
		return h.prepareErr
	}
	return os.WriteFile(filepath.Join(in.TaskDir, "stub.txt"), []byte(in.Version), 0o644)
}

func (stubHarness) Command(l *config.Loaded, in harness.Launch) ([]string, error) {
	return []string{"stub", "--model", l.Config.ResolveModel(l.Config.Roles.Coordinator.Model), "start " + in.Source}, nil
}

func registerStub(t *testing.T, h stubHarness) {
	t.Helper()
	t.Cleanup(config.RegisterInteractive(h.Name(), config.InteractiveHarness{
		Rule:         func(m string) (string, error) { return m, nil },
		DefaultModel: "stub-model",
	}))
	t.Cleanup(launch.Register(h))
}

// checkStubPrepared checks that only the stub's Prepare ran, not Claude Code's.
func checkStubPrepared(t *testing.T, e *testutil.Environment, dir string) {
	t.Helper()
	if b, err := os.ReadFile(filepath.Join(dir, "stub.txt")); err != nil || string(b) != "1.2.3-test" {
		t.Errorf("stub.txt = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(e.DataHome, "mh", "claude-code")); !os.IsNotExist(err) {
		t.Errorf("Claude Code plugin folder exists: %v", err)
	}
}

func TestStubHarnessTmux(t *testing.T) {
	e, tasks := taskSetup(t)
	registerStub(t, stubHarness{})
	sock := testutil.Tmux(t)
	log := testutil.StubAgent(t, "stub")
	set := []string{"--set", "runner.tmux_socket=" + sock}
	dir := filepath.Join(tasks, "t1")

	code, out, errOut := run(t, append([]string{"task", "new", "t1", "--repos", "app", "--from", "ABC-1 it's; urgent",
		"--set", "roles.coordinator.harness=stub"}, set...)...)
	if code != ExitOK || !strings.Contains(out, "coordinator started in tmux session home, window t1") {
		t.Fatalf("task new: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	first := "ARGS [--model] [stub-model] [start ABC-1 it's; urgent]\nPWD " + dir + "\nENV coordinator t1\n"
	if got := waitCalls(t, log, 1); got != first {
		t.Errorf("launch log = %q\nwant %q", got, first)
	}
	checkStubPrepared(t, e, dir)

	if err := exec.Command("tmux", "-L", sock, "kill-window", "-t", "=home:t1").Run(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "stub.txt")); err != nil {
		t.Fatal(err)
	}
	// The harness was recorded at creation, so task run needs no --set for it.
	code, out, errOut = run(t, append([]string{"task", "run", "t1"}, set...)...)
	if code != ExitOK || !strings.Contains(out, "coordinator started") {
		t.Errorf("task run: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	want := first + "ARGS [--model] [stub-model] [start ]\nPWD " + dir + "\nENV coordinator t1\n"
	if got := waitCalls(t, log, 2); got != want {
		t.Errorf("relaunch log = %q\nwant %q", got, want)
	}
	checkStubPrepared(t, e, dir)
}

func TestStubHarnessForeground(t *testing.T) {
	e, tasks := taskSetup(t)
	registerStub(t, stubHarness{})
	testutil.StubAgent(t, "stub")
	bin := t.TempDir()
	writeTestFile(t, filepath.Join(bin, "mh"), "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(bin, "mh"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var dir string
	var argv, env []string
	foregroundExec = func(d, _ string, a, e []string) error {
		dir, argv, env = d, a, e
		return nil
	}
	t.Cleanup(func() { foregroundExec = nil })
	code, out, errOut := run(t, "task", "new", "t1", "--repos", "app", "--from", "ABC-1",
		"--set", "runner.kind=foreground", "--role", "coordinator.harness=stub")
	if code != ExitOK {
		t.Fatalf("task new: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if !strings.Contains(errOut, "mh: warning: the coordinator will run "+filepath.Join(bin, "mh")+", not this mh (") {
		t.Errorf("no PATH warning in stderr %q", errOut)
	}
	if want := []string{"stub", "--model", "stub-model", "start ABC-1"}; dir != filepath.Join(tasks, "t1") || !slices.Equal(argv, want) {
		t.Errorf("exec in %q: %q, want %q", dir, argv, want)
	}
	for _, v := range []string{"MH_ROLE=coordinator", "MH_TASK=t1", "MH_TASK_DIR=" + dir} {
		if !slices.Contains(env, v) {
			t.Errorf("env lacks %s", v)
		}
	}
	checkStubPrepared(t, e, dir)
}

func TestStubHarnessPrepareFails(t *testing.T) {
	_, tasks := taskSetup(t)
	registerStub(t, stubHarness{prepareErr: errors.New("stub not ready")})
	foregroundExec = func(string, string, []string, []string) error {
		t.Error("the coordinator was launched")
		return nil
	}
	t.Cleanup(func() { foregroundExec = nil })
	set := []string{"--set", "runner.kind=foreground", "--set", "roles.coordinator.harness=stub"}
	code, _, errOut := run(t, append([]string{"task", "new", "t1", "--repos", "app"}, set...)...)
	if code != ExitOK || errOut != "mh: warning: stub not ready\nmh: start it later with: mh task run t1\n" {
		t.Errorf("task new: exit %d, stderr %q", code, errOut)
	}
	for _, p := range []string{filepath.Join(".mh", "task.toml"), filepath.Join("app", ".git")} {
		if _, err := os.Stat(filepath.Join(tasks, "t1", p)); err != nil {
			t.Errorf("task incomplete: %v", err)
		}
	}
	if code, _, errOut := run(t, append([]string{"task", "run", "t1"}, set...)...); code != ExitFailure || !strings.Contains(errOut, "stub not ready") {
		t.Errorf("task run: exit %d, stderr %q", code, errOut)
	}
}
