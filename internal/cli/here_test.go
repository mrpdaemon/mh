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
	"time"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// setTerminal decides for mh whether it's at a terminal.
func setTerminal(t *testing.T, at bool) {
	t.Helper()
	old := atTerminal
	atTerminal = func(*cobra.Command) bool { return at }
	t.Cleanup(func() { atTerminal = old })
}

// setHarness makes p the process that runs mh, until the test ends. It's
// package state, so not for parallel tests.
func setHarness(t *testing.T, p procx.Proc) {
	t.Helper()
	t.Cleanup(procx.StubHarness(func(int) (procx.Proc, error) { return p, nil }))
}

// startHarness starts a process and makes it the one that runs mh, as setHarness does.
func startHarness(t *testing.T) procx.Proc {
	t.Helper()
	pid, _ := testutil.Sleeper(t)
	p, err := procx.Get(pid)
	if err != nil {
		t.Fatal(err)
	}
	setHarness(t, p)
	return p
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
		"claude": true, "agy": true, "fx": true,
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
		args := append([]string{"task", "run", "t1", "--set", "runner.tmux.socket=" + sock}, tt.args...)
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
	set := []string{"--set", "runner.tmux.socket=" + sock}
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

// TestStartWithInvalidRole checks that a task's role that doesn't fit the config
// keeps every way to start a coordinator from doing so, before anything is written.
func TestStartWithInvalidRole(t *testing.T) {
	e, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	testutil.StubClaude(t)
	execs := countExecs(t)
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	file := task.FilePath(filepath.Join(tasks, "t1"))
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, file, string(b)+"[roles.reviewer]\nharness = \"\"\nmodel = \"opus[1m]\"\n")
	refused := "invalid config with the roles in " + file + ":\nroles.reviewer: can't be a subagent, since its model "
	set := []string{"--set", "runner.tmux.socket=" + sock}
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
	}
}

// TestHereServices checks when --here starts the services that the coordinator
// needs, and that runner.kind decides where they run.
func TestHereServices(t *testing.T) {
	e, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	testutil.StubClaude(t)
	pidFile := stubServices(t, e)
	up := func() bool {
		return exec.Command("sh", "-c", `read -r pid < "$1" && kill -0 "$pid"`, "sh", pidFile).Run() == nil
	}
	launches := 0
	terminalExec = func(string, string, []string, []string) error {
		launches++
		if !up() {
			t.Error("the coordinator was launched before the service was up")
		}
		return nil
	}
	t.Cleanup(func() { terminalExec = nil })
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	const inTmux, needsA = "--set=runner.kind=tmux", `--set=harnesses.claude-code.needs=["a"]`
	socket := "--set=runner.tmux.socket=" + sock
	state := filepath.Join(e.StateHome, "mh")
	nothing := func(what string) {
		t.Helper()
		if _, err := os.Stat(state); !os.IsNotExist(err) || launches != 0 {
			t.Errorf("%s: a service was started (%v), or the coordinator (%d launches)", what, err, launches)
		}
	}

	setTerminal(t, false)
	for _, args := range [][]string{
		{"task", "run", "t1", "--here"}, {"task", "run", "t1", "--here", inTmux, socket},
		{"task", "run", "t1"}, {"task", "run", "t1", "--set=runner.kind=foreground"},
	} {
		if code, _, errOut := run(t, append(args, needsA)...); code != ExitFailure || !strings.HasPrefix(errOut, "mh: not started: there's no terminal here.") {
			t.Errorf("%q without a terminal: exit %d, stderr %q", args, code, errOut)
		}
	}
	for name, flag := range map[string]string{"n1": "--here", "n2": "--no-run=false"} {
		if code, out, errOut := run(t, "task", "new", name, "--repos", "app", flag, needsA); code != ExitOK || !strings.Contains(out, "\nnot started: ") || errOut != "" {
			t.Errorf("task new %s without a terminal: exit %d, stdout %q, stderr %q", flag, code, out, errOut)
		}
	}
	nothing("without a terminal")

	setTerminal(t, true)
	pid, stop := testutil.Sleeper(t)
	recordCoordinator(t, filepath.Join(tasks, "t1"), pid, "")
	for _, args := range [][]string{{"--here"}, {"--here", inTmux, socket}, {}} {
		if code, _, errOut := run(t, append([]string{"task", "run", "t1", needsA}, args...)...); code != ExitFailure || !strings.Contains(errOut, "is already running") {
			t.Errorf("%q with a live coordinator: exit %d, stderr %q", args, code, errOut)
		}
	}
	stop()
	nothing("with a live coordinator")

	// Without a private socket, the tests' tmux fails.
	code, _, errOut := run(t, "task", "run", "--continue", "--here", "t1", inTmux, `--set=harnesses.claude-code.needs=["broken"]`)
	if code != ExitFailure || strings.Contains(errOut, "wasn't started") {
		t.Errorf("nothing to continue: exit %d, stderr %q", code, errOut)
	}
	code, _, errOut = run(t, "task", "run", "--here", "t1", inTmux, needsA)
	if code != ExitFailure || launches != 0 || up() || !strings.Contains(errOut, `mh: a can't be started: runner.kind is "tmux", and tmux doesn't work here (`) ||
		!strings.HasSuffix(errOut, "mh service start a\nthe coordinator of t1 wasn't started; to try again: mh task run --here t1\n") {
		t.Errorf("tmux fails: exit %d, %d launches, stderr %q", code, launches, errOut)
	}
	code, _, errOut = run(t, "task", "new", "t1", "--repos", "app", "--here", `--set=harnesses.claude-code.needs=["broken"]`)
	if code != ExitOK || launches != 0 || !strings.Contains(errOut, "mh: warning: broken ended") || !strings.HasSuffix(errOut, "\n  no such model\nmh: start it later with: mh task run --here t1\n") {
		t.Errorf("task new with a failure: exit %d, %d launches, stderr %q", code, launches, errOut)
	}

	for i, tt := range []struct {
		where string
		args  []string
	}{
		{"~/.local/state/mh/services/a/log", []string{"run", "t1"}},
		{"tmux session home, window a", []string{"run", "t1", inTmux, socket}},
		{"~/.local/state/mh/services/a/log", []string{"new", "t1", "--repos", "app", "--set=runner.kind=foreground"}},
	} {
		code, _, errOut := run(t, append([]string{"task", "--here", needsA}, tt.args...)...)
		if code != ExitOK || launches != i+1 || !strings.Contains(errOut, "mh: starting a; its output is in "+tt.where+"\n") {
			t.Errorf("%q: exit %d, %d launches, stderr %q", tt.args, code, launches, errOut)
		}
		if code, _, errOut := run(t, "service", "stop", "a"); code != ExitOK {
			t.Fatalf("stopping a: %s", errOut)
		}
	}
	if _, err := os.Stat(state); err != nil {
		t.Errorf("the services' state is elsewhere: %v", err)
	}
}

// TestOwnPaneServices types mh task run in the coordinator's own pane, and next
// to one that's busy.
func TestOwnPaneServices(t *testing.T) {
	e, _ := taskSetup(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	pidFile := stubServices(t, e)
	execs := countExecs(t)
	setTerminal(t, true)
	set := []string{"--set=runner.kind=tmux", "--set=runner.tmux.socket=" + sock}
	if code, _, errOut := run(t, append([]string{"task", "new", "t1", "--repos", "app"}, set...)...); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	waitCalls(t, log, 1)
	agent := "=home:t1.1"
	waitShell(t, sock, agent)
	tmuxOutput(t, sock, "send-keys", "-t", agent, "sleep 1000", "Enter")
	waitCommand(t, sock, agent, "sleep")
	set = append(set, `--set=harnesses.claude-code.needs=["a"]`)
	if code, _, errOut := run(t, append([]string{"task", "run", "--here", "t1"}, set...)...); code != ExitFailure || !strings.Contains(errOut, "sleep is running in the coordinator's pane") {
		t.Errorf("busy pane: exit %d, stderr %q", code, errOut)
	}
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) || *execs != 0 {
		t.Errorf("busy pane: a was started (%v), or the coordinator (%d launches)", err, *execs)
	}

	t.Setenv("TMUX", "inside")
	t.Setenv("TMUX_PANE", tmuxOutput(t, sock, "display-message", "-p", "-t", agent, "#{pane_id}"))
	broken := append(slices.Clone(set), `--set=harnesses.claude-code.needs=["broken"]`)
	code, _, errOut := run(t, append([]string{"task", "run", "t1"}, broken...)...)
	if code != ExitFailure || *execs != 0 || !strings.HasSuffix(errOut, "\nthe coordinator of t1 wasn't started; to try again: mh task run t1\n") {
		t.Errorf("own pane, broken: exit %d, %d launches, stderr %q", code, *execs, errOut)
	}
	code, _, errOut = run(t, append([]string{"task", "run", "t1"}, set...)...)
	if code != ExitOK || *execs != 1 || !strings.Contains(errOut, "mh: starting a; its output is in tmux session home, window a\n") {
		t.Errorf("own pane: exit %d, %d launches, stderr %q", code, *execs, errOut)
	}
}

// TestChangesDuringWait changes the task while mh waits for a service. The
// service's start command makes the change, so it's done before the wait ends.
func TestChangesDuringWait(t *testing.T) {
	e, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	stubServices(t, e)
	socket := "--set=runner.tmux.socket=" + sock
	dir := filepath.Join(tasks, "t1")
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--set=runner.kind=tmux", socket); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	waitCalls(t, log, 1)
	waitShell(t, sock, "=home:t1.1")
	own := tmuxOutput(t, sock, "display-message", "-p", "-t", "=home:t1.1", "#{pane_id}")
	other := tmuxOutput(t, sock, "new-session", "-d", "-s", "other", "-P", "-F", "#{pane_id}")

	pidFile, saved := filepath.Join(e.Root, "w.pid"), filepath.Join(e.Root, "saved.toml")
	record := filepath.Join(dir, ".mh", "sessions", "coord.toml")
	b, err := os.ReadFile(e.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, e.ConfigFile, string(b)+"[services.w]\ncheck = 'read -r pid < \""+pidFile+"\" && kill -0 \"$pid\"'\n"+
		"start = 'mv \""+saved+"\" \""+record+"\"; rm -rf \""+dir+"/.claude\"; echo $$ > \""+pidFile+"\"; exec sleep 100'\n"+
		"[harnesses.claude-code]\nneeds = [\"w\"]\n")
	t.Cleanup(func() { run(t, "service", "stop", "w") })
	setTerminal(t, true)
	var argv []string
	terminalExec = func(_, _ string, a, _ []string) error {
		argv = a
		if _, err := os.Stat(filepath.Join(dir, ".claude", "settings.json")); err != nil {
			t.Errorf("the generated files weren't updated: %v", err)
		}
		return nil
	}
	t.Cleanup(func() { terminalExec = nil })
	// during runs mh while process pid is recorded as the task's coordinator.
	during := func(pid int, pane string, args ...string) (int, string, string) {
		t.Helper()
		argv = nil
		recordCoordinator(t, dir, pid, pane)
		if err := os.Rename(record, saved); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := run(t, args...)
		if !strings.Contains(errOut, "mh: w is up after ") {
			t.Errorf("%q didn't wait: %q", args, errOut)
		}
		if code, _, errOut := run(t, "service", "stop", "w"); code != ExitOK {
			t.Fatalf("stopping w: %s", errOut)
		}
		if err := os.Remove(record); err != nil {
			t.Fatal(err)
		}
		return code, out, errOut
	}

	pid, stop := testutil.Sleeper(t)
	running := fmt.Sprintf("the coordinator of t1 is already running (process %d); mh task stop t1 ends it\n", pid)
	inWindow := fmt.Sprintf("the coordinator of t1 is already running in tmux session other (process %d); mh task run t1 goes to it\n", pid)
	for _, tt := range []struct {
		pane, want string
		code       int
		args       []string
	}{
		{"", "\nmh: " + running, ExitFailure, []string{"task", "run", "t1"}},
		{"", "\nmh: " + running, ExitFailure, []string{"task", "run", "t1", "--here"}},
		{other, "\nmh: " + inWindow, ExitFailure, []string{"task", "run", "t1", "--here", "--set=runner.kind=tmux", socket}},
		{"", "\nmh: warning: " + running, ExitOK, []string{"task", "new", "t1", "--repos", "app", "--here"}},
	} {
		if code, _, errOut := during(pid, tt.pane, tt.args...); code != tt.code || !strings.HasSuffix(errOut, tt.want) || argv != nil {
			t.Errorf("%q: exit %d, launched %q, stderr %q", tt.args, code, argv, errOut)
		}
	}

	stop()
	projects := filepath.Join(e.Home, ".claude", "projects", task.ClaudeSlug(dir))
	writeTestFile(t, filepath.Join(projects, "coord.jsonl"), claudeConversation)
	writeTestFile(t, filepath.Join(projects, "newest.jsonl"), claudeConversation)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(projects, "coord.jsonl"), old, old); err != nil {
		t.Fatal(err)
	}
	ended, end := testutil.Sleeper(t)
	recordCoordinator(t, dir, ended, "")
	end()
	if err := os.Rename(record, saved); err != nil {
		t.Fatal(err)
	}
	argv = nil
	code, _, errOut := run(t, "task", "run", "--continue", "t1")
	if code != ExitOK || len(argv) == 0 || argv[len(argv)-1] != "coord" {
		t.Errorf("--continue: exit %d, launched %q, stderr %q", code, argv, errOut)
	}
	if code, _, errOut := run(t, "service", "stop", "w"); code != ExitOK {
		t.Fatalf("stopping w: %s", errOut)
	}
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}

	t.Setenv("TMUX", "inside")
	t.Setenv("TMUX_PANE", own)
	pid, _ = testutil.Sleeper(t)
	code, out, errOut := during(pid, other, "task", "run", "t1", "--set=runner.kind=tmux", socket)
	if want := fmt.Sprintf("coordinator already running in tmux session other (process %d)\nattach with: tmux -L %s attach -t other\n", pid, sock); code != ExitOK || out != want || argv != nil {
		t.Errorf("own pane: exit %d, launched %q, stdout %q, stderr %q", code, argv, out, errOut)
	}
}
