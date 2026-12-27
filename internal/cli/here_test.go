package cli

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// setTerminal decides for mh whether it's at a terminal.
func setTerminal(t *testing.T, at bool) {
	t.Helper()
	old := atTerminal
	atTerminal = func(*cobra.Command) bool { return at }
	t.Cleanup(func() { atTerminal = old })
}

// countExecs makes the terminal runner only count its launches.
func countExecs(t *testing.T) *int {
	t.Helper()
	n := 0
	terminalExec = func(string, string, []string, []string) error {
		n++
		return nil
	}
	t.Cleanup(func() { terminalExec = nil })
	return &n
}

// withoutTmux leaves only git and the stub claude on PATH.
func withoutTmux(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	for _, name := range []string{"git", "claude"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
}

func TestIsHarness(t *testing.T) {
	registerStub(t, stubHarness{}) // has no command
	for name, want := range map[string]bool{
		"claude": true, "agy": true,
		"": false, "stub": false, "claude-code": false, "node": false, "tmux: server": false, "go": false,
	} {
		if got := isHarness(procx.Proc{PID: 7, Name: name}, nil); got != want {
			t.Errorf("%q: %v, want %v", name, got, want)
		}
	}
	if isHarness(procx.Proc{Name: "claude"}, errors.New("only shells")) {
		t.Error("an unknown caller counts as a harness")
	}
}

// TestNoTerminal checks that without a terminal the coordinator isn't started
// there, and that nothing is written.
func TestNoTerminal(t *testing.T) {
	_, tasks := taskSetup(t)
	testutil.StubClaude(t)
	execs := countExecs(t)
	setTerminal(t, false)
	dir := filepath.Join(tasks, "t1")
	message := func(command string) string {
		return "not started: there's no terminal here. In a terminal, run:\n  " + command + "\n"
	}

	code, out, errOut := run(t, "task", "new", "t1", "--repos", "app", "--set", "runner.kind=terminal")
	if code != ExitOK || !strings.HasSuffix(out, "\n"+message("mh task run t1")) || strings.Contains(errOut, "warning") || strings.Contains(errOut, "start it later") {
		t.Errorf("task new: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	// The record of a session that died unnoticed isn't touched either.
	pid, stop := testutil.Sleeper(t)
	recordCoordinator(t, dir, pid, "")
	stop()
	for _, tt := range []struct {
		command string
		args    []string
	}{
		{"mh task run t1", []string{"task", "run", "t1", "--set", "runner.kind=terminal"}},
		{"mh task run t1", []string{"task", "run", "t1", "--set", "runner.kind=foreground"}},
		{"mh task run --continue t1", []string{"task", "run", "--continue", "t1", "--set", "runner.kind=terminal"}},
		{"mh task run --here t1", []string{"task", "run", "t1", "--here"}},
		{"mh task run --here t1", []string{"task", "run", "t1", "--here", "--set", "runner.kind=terminal"}},
		{"mh task run --continue --here t1", []string{"task", "run", "--here", "--continue", "t1"}},
	} {
		before := testutil.Tree(t, dir)
		if code, out, errOut := run(t, tt.args...); code != ExitFailure || out != "" || errOut != "mh: "+message(tt.command) {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", tt.args, code, out, errOut)
		}
		if !maps.Equal(before, testutil.Tree(t, dir)) {
			t.Errorf("%q changed the task folder", tt.args)
		}
	}

	code, out, errOut = run(t, "task", "new", "t2", "--repos", "app", "--here")
	if code != ExitOK || !strings.HasSuffix(out, "\n"+message("mh task run --here t2")) || strings.Contains(errOut, "start it later") {
		t.Errorf("task new --here: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(tasks, "t2", ".claude")); !os.IsNotExist(err) {
		t.Errorf("the harness's files were written: %v", err)
	}
	if *execs != 0 {
		t.Errorf("the coordinator was launched %d times", *execs)
	}
}

func TestHereNoRun(t *testing.T) {
	_, tasks := taskSetup(t)
	code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--here", "--no-run")
	if code != ExitUsage || !strings.Contains(errOut, "--no-run") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(tasks, "t1")); !os.IsNotExist(err) {
		t.Errorf("the task was created: %v", err)
	}
}

// TestInTerminalLiveCoordinator checks that a live coordinator comes first: no
// other is started, with or without a terminal.
func TestInTerminalLiveCoordinator(t *testing.T) {
	_, tasks := taskSetup(t)
	testutil.StubClaude(t)
	pid, _ := testutil.Sleeper(t)
	withoutTmux(t)
	execs := countExecs(t)
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	want := fmt.Sprintf("the coordinator of t1 is already running (process %d); mh task stop t1 ends it\n", pid)
	for _, terminal := range []bool{true, false} {
		setTerminal(t, terminal)
		for _, flag := range []string{"--here", "--set=runner.kind=terminal"} {
			for _, pane := range []string{"", "%1"} { // the lookup of %1 finds no tmux
				recordCoordinator(t, filepath.Join(tasks, "t1"), pid, pane)
				if code, out, errOut := run(t, "task", "run", "t1", flag); code != ExitFailure || out != "" || errOut != "mh: "+want {
					t.Errorf("terminal %v, pane %q, run %s: exit %d, stdout %q, stderr %q", terminal, pane, flag, code, out, errOut)
				}
				if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", flag); code != ExitOK || errOut != "mh: warning: "+want {
					t.Errorf("terminal %v, pane %q, new %s: exit %d, stderr %q", terminal, pane, flag, code, errOut)
				}
			}
		}
	}
	if *execs != 0 {
		t.Errorf("the coordinator was launched %d times", *execs)
	}
}

func TestHereLiveInWindow(t *testing.T) {
	_, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	testutil.StubClaude(t)
	execs := countExecs(t)
	setTerminal(t, true)
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	pid, _ := testutil.Sleeper(t)
	pane := tmuxOutput(t, sock, "new-session", "-d", "-s", "other", "-P", "-F", "#{pane_id}")
	recordCoordinator(t, filepath.Join(tasks, "t1"), pid, pane)
	inWindow := fmt.Sprintf("mh: the coordinator of t1 is already running in tmux session other (process %d); mh task run t1 goes to it\n", pid)
	// With the terminal runner, mh task run wouldn't go to the window.
	stop := fmt.Sprintf("mh: the coordinator of t1 is already running (process %d); mh task stop t1 ends it\n", pid)
	for _, tt := range []struct {
		want string
		args []string
	}{
		{inWindow, []string{"--here"}},
		{stop, []string{"--set", "runner.kind=terminal"}},
		{stop, []string{"--here", "--set", "runner.kind=terminal"}},
	} {
		args := append([]string{"task", "run", "t1", "--set", "runner.tmux_socket=" + sock}, tt.args...)
		if code, out, errOut := run(t, args...); code != ExitFailure || out != "" || errOut != tt.want || *execs != 0 {
			t.Errorf("%q: exit %d, stdout %q, stderr %q, %d launches", tt.args, code, out, errOut, *execs)
		}
	}
}

// TestHereAgentPane checks what a task's open window means for --here.
func TestHereAgentPane(t *testing.T) {
	_, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	execs := countExecs(t)
	set := []string{"--set", "runner.tmux_socket=" + sock}
	dir := filepath.Join(tasks, "t1")
	if code, _, errOut := run(t, append([]string{"task", "new", "t1", "--repos", "app"}, set...)...); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	waitCalls(t, log, 1)
	setTerminal(t, true)
	agent := "=home:t1.1"
	waitShell(t, sock, agent)
	windows := func() string { return tmuxOutput(t, sock, "list-panes", "-a", "-F", "#{window_name} #{pane_id}") }
	before := windows()
	here := func(what string, wantExecs int, wantErr string) {
		t.Helper()
		*execs = 0
		code, out, errOut := run(t, append([]string{"task", "run", "t1", "--here"}, set...)...)
		if (code == ExitOK) != (wantErr == "") || out != "" || *execs != wantExecs || wantErr != "" && errOut != wantErr {
			t.Errorf("%s: exit %d, stdout %q, stderr %q, %d launches", what, code, out, errOut, *execs)
		}
	}
	here("idle", 1, "")

	tmuxOutput(t, sock, "send-keys", "-t", agent, "sleep 1000", "Enter")
	waitCommand(t, sock, agent, "sleep")
	busy := "nothing was started: sleep is running in the coordinator's pane; mh task run t1 goes to it\n"
	here("busy", 0, "mh: "+busy)
	code, _, errOut := run(t, append([]string{"task", "new", "t1", "--repos", "app", "--here"}, set...)...)
	if code != ExitOK || !strings.HasSuffix(errOut, "mh: warning: "+busy) || *execs != 0 {
		t.Errorf("task new: exit %d, stderr %q, %d launches", code, errOut, *execs)
	}

	t.Setenv("TMUX", "inside")
	t.Setenv("TMUX_PANE", tmuxOutput(t, sock, "display-message", "-p", "-t", agent, "#{pane_id}"))
	here("mh's own pane", 1, "")
	if err := os.Remove(filepath.Join(dir, ".mh", "runner.toml")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_PANE", "%99")
	here("unknown pane", 1, "")
	if after := windows(); after != before {
		t.Errorf("panes = %q, were %q", after, before)
	}
	waitCalls(t, log, 1)
}

// TestHereLookupFails checks that --here works when tmux doesn't, even if the
// task has a recorded window.
func TestHereLookupFails(t *testing.T) {
	_, tasks := taskSetup(t)
	testutil.StubClaude(t)
	execs := countExecs(t)
	setTerminal(t, true)
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	writeTestFile(t, filepath.Join(tasks, "t1", ".mh", "runner.toml"), "session = \"home\"\nwindow = \"@1\"\nagent_pane = \"%2\"\n")
	const warning = "looking for the task's window"
	// The tmux on the tests' PATH fails without a private socket.
	if code, _, errOut := run(t, "task", "run", "t1", "--here"); code != ExitOK || *execs != 1 || !strings.Contains(errOut, "mh: warning: "+warning) {
		t.Errorf("tmux fails: exit %d, %d launches, stderr %q", code, *execs, errOut)
	}
	withoutTmux(t)
	for i, args := range [][]string{{"task", "run", "t1", "--here"}, {"task", "new", "t1", "--repos", "app", "--here"}} {
		if code, _, errOut := run(t, args...); code != ExitOK || *execs != i+2 || strings.Contains(errOut, "tmux") || strings.Contains(errOut, warning) {
			t.Errorf("without tmux, %q: exit %d, %d launches, stderr %q", args, code, *execs, errOut)
		}
	}
}

// TestHereLaunch checks that --here launches as the terminal runner does.
func TestHereLaunch(t *testing.T) {
	_, tasks := taskSetup(t)
	testutil.StubClaude(t)
	withoutTmux(t)
	setTerminal(t, true)
	var dir string
	var argv, env []string
	terminalExec = func(d, _ string, a, e []string) error {
		dir, argv, env = d, a, e
		return errors.New("exec failed")
	}
	t.Cleanup(func() { terminalExec = nil })
	code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--from", "ABC-1", "--here")
	if code != ExitOK || !strings.HasSuffix(errOut, "mh: warning: terminal runner: exec failed\nmh: start it later with: mh task run --here t1\n") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	if dir != filepath.Join(tasks, "t1") || argv[0] != config.InteractiveCommand(config.HarnessClaudeCode) || argv[len(argv)-1] != "/mh:new-task ABC-1" || !slices.Contains(env, "MH_ROLE=coordinator") {
		t.Errorf("exec in %q: %q", dir, argv)
	}
}

// TestStartWithPendingRole checks that a role that mh can't run yet keeps every
// way to start a coordinator from doing so, before anything is written.
func TestStartWithPendingRole(t *testing.T) {
	e, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	testutil.StubClaude(t)
	execs := countExecs(t)
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	const refused = "roles.builder: mh can't run the builder as a separate process yet (roles.builder.run_as = \"process\" from --set)\n"
	set := []string{"--set", "runner.tmux_socket=" + sock, "--set", "roles.builder.run_as=process"}
	for _, tt := range []struct {
		terminal bool
		flags    []string
	}{
		{true, nil},
		{false, nil},
		{true, []string{"--here"}},
		{false, []string{"--here"}},
		{true, []string{"--set", "runner.kind=terminal"}},
		{false, []string{"--set", "runner.kind=terminal"}},
		{true, []string{"--here", "--set", "runner.kind=terminal"}},
	} {
		setTerminal(t, tt.terminal)
		flags := slices.Concat(set, tt.flags)
		before := testutil.Tree(t, e.Root)
		check := func(what string, code, wantCode int, errOut, want string) {
			t.Helper()
			if code != wantCode || !strings.HasPrefix(errOut, want) || *execs != 0 {
				t.Errorf("%s, terminal %v, %q: exit %d, stderr %q, %d launches; want %q", what, tt.terminal, tt.flags, code, errOut, *execs, want)
			}
			after := testutil.Tree(t, e.Root)
			for p := range after {
				// task new writes an existing task's record again, whatever becomes of the launch.
				record := what == "task new again" && strings.HasPrefix(p, filepath.Join(tasks, "t1", ".mh"))
				if before[p] != after[p] && !record {
					t.Errorf("%s, terminal %v, %q: %s changed", what, tt.terminal, tt.flags, p)
				}
			}
			before = after
			if err := exec.Command("tmux", "-L", sock, "has-session").Run(); err == nil {
				t.Fatalf("%s, terminal %v, %q: a window was opened", what, tt.terminal, tt.flags)
			}
		}
		// In the current terminal, not having one comes first.
		runErr, newErr := "mh: "+refused, "mh: warning: "+refused
		if len(tt.flags) > 0 && !tt.terminal {
			runErr, newErr = "mh: not started: there's no terminal here.", ""
		}
		code, _, errOut := run(t, slices.Concat([]string{"task", "run", "t1"}, flags)...)
		check("task run", code, ExitFailure, errOut, runErr)
		code, _, errOut = run(t, slices.Concat([]string{"task", "new", "t1", "--repos", "app"}, flags)...)
		check("task new again", code, ExitOK, errOut, newErr)
		code, _, errOut = run(t, slices.Concat([]string{"task", "new", "t2", "--repos", "app"}, flags)...)
		check("task new", code, ExitFailure, errOut, "mh: the new task can't start with these roles (nothing was changed):\n"+refused)
		if _, err := os.Stat(filepath.Join(tasks, "t2")); !os.IsNotExist(err) {
			t.Errorf("%q created the task: %v", tt.flags, err)
		}
	}
}
