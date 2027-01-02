package e2e

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// harnessVar makes the test binary stand in for a harness, see actAsHarness.
const harnessVar = "MH_TEST_HARNESS"

// actAsHarness runs a shell command as its child, on the same terminal, like a
// tool call or a hook. With arguments, as when mh launches it, it then keeps
// running.
func actAsHarness(command string) int {
	var err error
	if os.Getenv(helperVar) != "" {
		err = runThroughHelpers(command)
	} else {
		cmd := exec.Command("sh", "-c", command)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		err = cmd.Run()
	}
	if len(os.Args) > 1 {
		time.Sleep(1000 * time.Second)
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode()
	} else if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 99
	}
	return 0
}

// helperVar makes actAsHarness run each line of its command through a detached
// copy of itself, as fx does.
const helperVar = "MH_TEST_HARNESS_HELPER"

func runThroughHelpers(commands string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	for line := range strings.Lines(commands) {
		cmd := exec.Command(self)
		cmd.Env = append(os.Environ(), harnessVar+"="+line, helperVar+"=")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return err
		}
	}
	return nil
}

// harnessBinary puts the test binary into dir under a harness's name. The stub
// scripts won't do, since macOS names a script's process after its shell.
func harnessBinary(t *testing.T, dir, name string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	path := filepath.Join(dir, name)
	out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(out, in)
	if err := errors.Join(err, out.Close()); err != nil {
		t.Fatal(err)
	}
	return path
}

// pane is a tmux pane with a shell, as the user's terminal.
type pane struct {
	sock, id string
	pid      int // the shell
	lines    int
}

func tmuxOut(t *testing.T, sock string, args ...string) string {
	t.Helper()
	out, err := exec.Command("tmux", append([]string{"-L", sock}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("tmux %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// openPane opens window "mine" in session "user". Set the environment first,
// since the tmux server passes it on.
func openPane(t *testing.T, sock string, insideTmux bool) *pane {
	t.Helper()
	p := &pane{sock: sock}
	out := tmuxOut(t, sock, "new-session", "-d", "-s", "user", "-n", "mine", "-x", "200", "-y", "50", "-P", "-F", "#{pane_id} #{pane_pid}")
	if _, err := fmt.Sscan(out, &p.id, &p.pid); err != nil {
		t.Fatalf("%q: %v", out, err)
	}
	if !insideTmux {
		p.typeLine(t, "unset TMUX TMUX_PANE")
	}
	return p
}

func (p *pane) typeLine(t *testing.T, line string) {
	t.Helper()
	tmuxOut(t, p.sock, "send-keys", "-t", p.id, "-l", line)
	tmuxOut(t, p.sock, "send-keys", "-t", p.id, "Enter")
}

// run runs a command line that ends by itself, and returns the screen and the exit code.
func (p *pane) run(t *testing.T, line string) (screen string, code int) {
	t.Helper()
	p.lines++
	p.typeLine(t, fmt.Sprintf("clear; %s; echo end%d=$?", line, p.lines))
	end := regexp.MustCompile(fmt.Sprintf(`(?m)^end%d=(\d+)$`, p.lines))
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		screen = tmuxOut(t, p.sock, "capture-pane", "-p", "-J", "-t", p.id)
		if m := end.FindStringSubmatch(screen); m != nil {
			code, _ = strconv.Atoi(m[1])
			return screen, code
		}
	}
	t.Fatalf("%q never ended:\n%s", line, screen)
	return "", 0
}

// wait waits until the screen has want, and returns it.
func (p *pane) wait(t *testing.T, want string) (screen string) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if screen = tmuxOut(t, p.sock, "capture-pane", "-p", "-J", "-t", p.id); strings.Contains(screen, want) {
			return screen
		}
	}
	t.Fatalf("the screen never showed %q:\n%s", want, screen)
	return ""
}

// terminalSetup registers repo app, puts mh on PATH, and returns the tasks folder.
func terminalSetup(t *testing.T, e *testutil.Environment, runner string) (tasks string) {
	t.Helper()
	t.Setenv("PATH", filepath.Dir(mhBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	tasks = filepath.Join(e.Root, "tasks")
	app := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\n[runner]\n"+runner+"\n")
	return tasks
}

func noTerminal(command string) string {
	return "not started: there's no terminal here. In a terminal, run:\n  " + command + "\n"
}

// TestStartInTerminal checks that the coordinator replaces mh in the terminal.
func TestStartInTerminal(t *testing.T) {
	for _, tt := range []struct {
		name, flag string
		insideTmux bool
	}{
		{"terminal runner outside tmux", "--set runner.kind=terminal", false},
		{"terminal runner inside tmux", "--set runner.kind=terminal", true},
		{"here outside tmux", "--here", false},
		{"here inside tmux", "--here", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := testutil.Env(t)
			sock := testutil.Tmux(t)
			log := testutil.StubClaude(t)
			pids := filepath.Join(e.Root, "pids")
			t.Setenv("STUB_STAY", pids)
			tasks := terminalSetup(t, e, "tmux.socket = \""+sock+"\"")
			p := openPane(t, sock, tt.insideTmux)
			wantPane := ""
			if tt.insideTmux {
				wantPane = p.id
			}
			for i, command := range []string{"mh task new t1 --repos app ", "mh task run t1 "} {
				p.typeLine(t, command+tt.flag)
				var pid int
				var tmuxPane string
				for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
					b, _ := os.ReadFile(pids)
					if lines := strings.SplitAfter(string(b), "\n"); len(lines) == i+2 {
						_, _ = fmt.Sscan(lines[i], &pid, &tmuxPane)
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("%s: claude never started:\n%s", command, tmuxOut(t, sock, "capture-pane", "-p", "-J", "-t", p.id))
					}
				}
				if proc, err := procx.Get(pid); err != nil || proc.PPID != p.pid || tmuxPane != wantPane {
					t.Errorf("%s: claude is %+v in pane %q, %v; want a child of the shell, %d, in %q", command, proc, tmuxPane, err, p.pid, wantPane)
				}
				if b, _ := os.ReadFile(log); !strings.HasSuffix(string(b), " [/mh:new-task]\nPWD "+filepath.Join(tasks, "t1")+"\nENV coordinator t1\n") {
					t.Errorf("%s: claude log = %q", command, b)
				}
				if got := tmuxOut(t, sock, "list-windows", "-a", "-F", "#{window_name}"); got != "mine" {
					t.Errorf("%s: windows = %q", command, got)
				}
				if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
				waitShell(t, sock, p.id)
			}
		})
	}
}

// TestTmuxRunnerTerminal checks that the tmux runner opens a window with and
// without a terminal.
func TestTmuxRunnerTerminal(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	terminalSetup(t, e, "tmux.socket = \""+sock+"\"")
	p := openPane(t, sock, false)
	for name, run := range map[string]func(command string) (string, int){
		"with": func(command string) (string, int) { return p.run(t, "mh "+command) },
		"without": func(command string) (string, int) {
			r := mh(t, e.Root, nil, strings.Fields(command)...)
			return r.stdout, r.code
		},
	} {
		for _, command := range []string{"task new " + name + " --repos app", "task run " + name} {
			out, code := run(command)
			if code != 0 || !strings.Contains(out, "coordinator started in tmux session home, window "+name+"\n") {
				t.Errorf("%s a terminal, %s: exit %d:\n%s", name, command, code, out)
			}
			waitFile(t, log, "ENV coordinator "+name+"\n")
			if err := os.Remove(log); err != nil {
				t.Fatal(err)
			}
			tmuxOut(t, sock, "kill-window", "-t", "=home:"+name)
		}
	}
}

// TestNoTerminal needs no tmux: without a terminal, mh starts nothing.
func TestNoTerminal(t *testing.T) {
	for _, tt := range []struct{ name, config, flag, command string }{
		{"terminal runner", "kind = \"terminal\"", "", "mh task run t1"},
		{"here", "", "--here", "mh task run --here t1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := testutil.Env(t)
			log := testutil.StubClaude(t)
			tasks := terminalSetup(t, e, tt.config)
			flags := strings.Fields(tt.flag)
			r := mustMH(t, e.Root, append([]string{"task", "new", "t1", "--repos", "app"}, flags...)...)
			if !strings.HasSuffix(r.stdout, "\n"+noTerminal(tt.command)) || r.stderr != "" {
				t.Errorf("new: %+v", r)
			}
			before := testutil.Tree(t, tasks)
			r = mh(t, e.Root, nil, append([]string{"task", "run", "t1"}, flags...)...)
			if r.code != 1 || r.stdout != "" || r.stderr != "mh: "+noTerminal(tt.command) {
				t.Errorf("run: %+v", r)
			}
			if !maps.Equal(before, testutil.Tree(t, tasks)) {
				t.Error("run changed the task")
			}
			if r := mustMH(t, e.Root, "task", "list"); !strings.Contains(r.stdout, "stopped: never started\n") {
				t.Errorf("list:\n%s", r.stdout)
			}
			if exists(log) {
				t.Error("claude ran")
			}
		})
	}
}

// TestTerminalOfHarness runs mh on a real terminal, but as a harness's child.
func TestTerminalOfHarness(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	tasks := terminalSetup(t, e, "tmux.socket = \""+sock+"\"")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app")
	first := waitFile(t, log, "ENV coordinator t1\n")
	agent := &pane{sock: sock, id: tmuxOut(t, sock, "display-message", "-p", "-t", "=home:t1.1", "#{pane_id}")}
	waitShell(t, sock, agent.id)
	p := openPane(t, sock, false)
	bin := t.TempDir()
	under := func(p *pane, name, command string) (string, int) {
		t.Helper()
		path := filepath.Join(bin, name)
		if !exists(path) {
			harnessBinary(t, bin, name)
		}
		// The exit keeps the shell between the two.
		return p.run(t, harnessVar+"='"+command+"; exit $?' "+path)
	}

	before := testutil.Tree(t, tasks)
	for _, name := range []string{"claude", "agy", "pi", "fx"} {
		for command, want := range map[string]string{
			"mh task run t1 --set runner.kind=terminal": "mh task run t1",
			"mh task run t1 --here":                     "mh task run --here t1",
		} {
			if screen, code := under(p, name, command); code != 1 || !strings.Contains(screen, "mh: "+noTerminal(want)) {
				t.Errorf("%s under %s: exit %d:\n%s", command, name, code, screen)
			}
		}
		why := "nothing was started: mh itself runs in the coordinator's pane, without a terminal\n"
		if screen, code := under(agent, name, "mh task run t1"); code != 0 || !strings.Contains(screen, why) {
			t.Errorf("in the coordinator's pane under %s: exit %d:\n%s", name, code, screen)
		}
	}
	if !maps.Equal(before, testutil.Tree(t, tasks)) {
		t.Error("the task was changed")
	}
	if b, _ := os.ReadFile(log); string(b) != first {
		t.Errorf("claude ran:\n%s", b)
	}
	// Under any other name, the same program's terminal will do.
	if screen, code := under(p, "other", "mh task run t1 --here"); code != 0 {
		t.Errorf("under another program: exit %d:\n%s", code, screen)
	}
	if b, _ := os.ReadFile(log); string(b) != first+first {
		t.Errorf("claude log = %q, want %q twice", b, first)
	}
}

// TestHereLifecycle checks that the other commands handle a coordinator started
// with --here, whose session the real hook records.
func TestHereLifecycle(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	tasks := terminalSetup(t, e, "tmux.socket = \""+sock+"\"")
	dir := filepath.Join(tasks, "t1")
	bin := t.TempDir()
	harnessBinary(t, bin, "claude")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	payload := filepath.Join(e.Root, "payload")
	started := filepath.Join(e.Root, "started")
	t.Setenv(harnessVar, "mh hook session-start < "+payload+" && echo started >> "+started)
	p := openPane(t, sock, true)
	// A window that only shares the task's name isn't the task's.
	tmuxOut(t, sock, "rename-window", "-t", p.id, "t1")
	windows := func() {
		t.Helper()
		if got := tmuxOut(t, sock, "list-panes", "-a", "-F", "#{window_name} #{pane_id}"); got != "t1 "+p.id {
			t.Errorf("panes = %q", got)
		}
	}
	// start returns the coordinator's process once the hook has recorded it.
	start := func(id, tmuxPane string) (process string) {
		t.Helper()
		writeFile(t, payload, `{"session_id":"`+id+`","transcript_path":"/t/`+id+`.jsonl","cwd":"`+dir+`","hook_event_name":"SessionStart","source":"startup"}`)
		_ = os.Remove(started)
		p.typeLine(t, "mh task run --here t1")
		waitFile(t, started, "started\n")
		r, err := session.Load(dir, id)
		if err != nil {
			t.Fatal(err)
		}
		if proc, err := procx.Get(r.PID); err != nil || proc.PPID != p.pid || r.TmuxPane != tmuxPane || r.Role != session.RoleCoordinator {
			t.Errorf("session %+v of process %+v, %v; want a child of %d in pane %q", r, proc, err, p.pid, tmuxPane)
		}
		return r.Process()
	}
	refused := func(where string) {
		t.Helper()
		if r := mh(t, e.Root, nil, "task", "run", "--here", "t1"); r.code != 1 || r.stderr != "mh: the coordinator of t1 is already running "+where+"\n" {
			t.Errorf("a second --here: %+v", r)
		}
	}

	proc := start("s-1", p.id)
	refused("in tmux session user (" + proc + "); mh task run t1 goes to it")
	if r := mustMH(t, e.Root, "task", "status", "t1"); !strings.Contains(r.stdout, strings.TrimPrefix(proc, "process ")) || strings.Contains(r.stdout, "never started") {
		t.Errorf("status:\n%s", r.stdout)
	}
	if r := mustMH(t, e.Root, "task", "run", "t1"); !strings.HasPrefix(r.stdout, "coordinator already running in tmux session user ("+proc+")\n") {
		t.Errorf("task run: %+v", r)
	}
	if r := mustMH(t, e.Root, "task", "stop", "t1"); r.stdout != "stopped session s-1 (coordinator, "+proc+")\n" {
		t.Errorf("stop: %+v", r)
	}
	waitShell(t, sock, p.id)
	windows()

	p.typeLine(t, "unset TMUX TMUX_PANE")
	proc = start("s-2", "")
	refused("(" + proc + "); mh task stop t1 ends it")
	r := mustMH(t, e.Root, "task", "archive", "--stop", "t1")
	if !strings.Contains(r.stdout, "stopped session s-2 (coordinator, "+proc+")\n") {
		t.Errorf("archive --stop: %+v", r)
	}
	waitShell(t, sock, p.id)
	windows()
	evs := eventTypes(readEvents(t, filepath.Join(tasks, ".archived-tasks", "t1")))
	want := []string{"task.created", "worktree.added", "session.started", "session.claimed", "session.ended",
		"session.started", "session.claimed", "session.ended", "archived"}
	if !slices.Equal(evs, want) {
		t.Errorf("events %q, want %q", evs, want)
	}
}
