package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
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
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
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

// allowArgs is how the stub claude logs the rules for mh's commands that run without a prompt.
const allowArgs = "[--allowedTools] [Bash(mh role *)] [Bash(mh task status *)] [Bash(mh task preview *)] [Bash(mh task diff *)] [Bash(mh task transcript *)] [Bash(mh agent begin *)] [Bash(mh agent finish *)]"

func TestTaskNewAndRunTmux(t *testing.T) {
	e, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	set := []string{"--set", "runner.tmux.socket=" + sock}
	dir := filepath.Join(tasks, "t1")
	plugin := filepath.Join(e.DataHome, "mh", "claude-code", "plugin")

	code, out, errOut := run(t, append([]string{"task", "new", "t1", "--repos", "app", "--from", "ABC-1 it's; urgent"}, set...)...)
	if code != ExitOK || !strings.Contains(out, "coordinator started in tmux session home, window t1") ||
		!strings.Contains(out, "attach with: tmux -L "+sock+" attach -t home") {
		t.Fatalf("task new: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	got := waitCalls(t, log, 1)
	want := "ARGS [--model] [opus] [--effort] [high] " + allowArgs + " [--plugin-dir] [" + plugin + "] [/mh:new-task ABC-1 it's; urgent]\nPWD " + dir + "\nENV coordinator t1\n"
	if got != want {
		t.Errorf("launch log = %q\nwant %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(plugin, "commands", "new-task.md")); err != nil {
		t.Errorf("plugin not generated: %v", err)
	}

	// The stub has exited, so task run and a re-run of task new relaunch it in the open window.
	t.Chdir(filepath.Join(dir, "app"))
	attach := "attach with: tmux -L " + sock + " attach -t home\n"
	started := "coordinator started in tmux session home, window t1\n" + attach
	agent := "=home:t1.1"
	for i, args := range [][]string{{"task", "run"}, {"task", "new", "t1", "--repos", "app"}} {
		waitShell(t, sock, agent)
		code, out, errOut = run(t, append(args, set...)...)
		if code != ExitOK || !strings.HasSuffix(out, started) {
			t.Errorf("%v with an idle window: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
		if got := waitCalls(t, log, i+2); !strings.HasSuffix(got, "[/mh:new-task]\nPWD "+dir+"\nENV coordinator t1\n") {
			t.Errorf("%v relaunch log = %q", args, got)
		}
	}

	// With the pane busy, or unknown, they only focus the window.
	waitShell(t, sock, agent)
	tmuxOutput(t, sock, "send-keys", "-t", agent, "sleep 1000", "Enter")
	waitCommand(t, sock, agent, "sleep")
	focused := func(why string) {
		t.Helper()
		want := "coordinator window already open in tmux session home; nothing was started: " + why + "\n" + attach
		for _, args := range [][]string{{"task", "run"}, {"task", "new", "t1", "--repos", "app"}} {
			code, out, errOut := run(t, append(args, set...)...)
			if code != ExitOK || !strings.HasSuffix(out, want) {
				t.Errorf("%v: exit %d, stdout %q, stderr %q; want %q", args, code, out, errOut, want)
			}
		}
	}
	focused("sleep is running in the coordinator's pane")
	if err := os.Remove(filepath.Join(dir, ".mh", "runner.toml")); err != nil {
		t.Fatal(err)
	}
	focused("mh doesn't know which pane is the coordinator's. If none is running there, close the window and run mh task run t1 again")
	waitCalls(t, log, 3)

	if got := tmuxOutput(t, sock, "list-windows", "-a", "-F", "#{window_name} #{window_panes}"); got != "t1 2" {
		t.Errorf("windows = %q, want one t1", got)
	}
	if err := exec.Command("tmux", "-L", sock, "kill-window", "-t", "=home:t1").Run(); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = run(t, append([]string{"task", "run", "t1"}, set...)...)
	if code != ExitOK || !strings.Contains(out, "coordinator started") {
		t.Errorf("task run without window: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if got := waitCalls(t, log, 4); strings.Count(got, "ENV ") != 4 {
		t.Errorf("launch log = %q", got)
	}

	if code, _, _ := run(t, append([]string{"task", "run", "nope"}, set...)...); code != ExitFailure {
		t.Errorf("task run nope: exit %d", code)
	}
	if code, _, _ := run(t, "task", "run", "a", "b"); code != ExitUsage {
		t.Errorf("task run a b: exit %d", code)
	}
}

// waitShell waits for any shell, since macOS's /bin/sh runs as bash.
func waitShell(t *testing.T, sock, pane string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !procx.IsShell(tmuxOutput(t, sock, "display-message", "-p", "-t", pane, "#{pane_current_command}")); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("pane %s never returned to a shell", pane)
		}
	}
}

// waitCommand waits until a pane runs command in the foreground.
func waitCommand(t *testing.T, sock, pane, command string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); tmuxOutput(t, sock, "display-message", "-p", "-t", pane, "#{pane_current_command}") != command; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("pane %s never ran %s", pane, command)
		}
	}
}

// recordCoordinator registers process pid as the task's live coordinator.
func recordCoordinator(t *testing.T, dir string, pid int, pane string) {
	t.Helper()
	p, err := procx.Get(pid)
	if err != nil {
		t.Fatal(err)
	}
	err = session.Update(dir, "coord", func(r *session.Record, _ bool) (bool, error) {
		r.Harness, r.Role = config.HarnessClaudeCode, session.RoleCoordinator
		r.PID, r.PIDStart, r.TmuxPane = pid, p.Start, pane
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestTaskRunOpenWindowBroken checks that the coordinator's launch is only
// prepared to start it: a busy window can still be reached when that fails.
func TestTaskRunOpenWindowBroken(t *testing.T) {
	flags := map[string][]string{"nothing to continue": {"--continue"}}
	for name, breakLaunch := range map[string]func(t *testing.T, e *testutil.Environment, dir string){
		"nothing to continue": func(*testing.T, *testutil.Environment, string) {},
		"config": func(t *testing.T, _ *testutil.Environment, dir string) {
			path := filepath.Join(dir, ".mh", "task.toml")
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, path, coordinatorGone(t, string(b)))
		},
		"prepare": func(t *testing.T, e *testutil.Environment, _ string) {
			// A file where the plugin's folder goes.
			if err := os.RemoveAll(filepath.Join(e.DataHome, "mh")); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(e.DataHome, "mh"), "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, tasks := taskSetup(t)
			sock := testutil.Tmux(t)
			log := testutil.StubClaude(t)
			set := []string{"--set", "runner.tmux.socket=" + sock}
			if code, _, errOut := run(t, append([]string{"task", "new", "t1", "--repos", "app"}, set...)...); code != ExitOK {
				t.Fatalf("task new: %s", errOut)
			}
			first := waitCalls(t, log, 1)
			agent := "=home:t1.1"
			waitShell(t, sock, agent)
			breakLaunch(t, e, filepath.Join(tasks, "t1"))
			taskRun := slices.Concat([]string{"task", "run", "t1"}, flags[name], set)

			tmuxOutput(t, sock, "send-keys", "-t", agent, "typed")
			screen := func() string { return tmuxOutput(t, sock, "capture-pane", "-p", "-t", agent) }
			for deadline := time.Now().Add(10 * time.Second); !strings.HasSuffix(screen(), "typed"); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the text was never typed")
				}
			}
			if code, out, errOut := run(t, taskRun...); code != ExitFailure || out != "" || strings.Contains(errOut, "runner:") {
				t.Errorf("at a shell: exit %d, stdout %q, stderr %q", code, out, errOut)
			}
			if got := screen(); !strings.HasSuffix(got, "typed") {
				t.Errorf("the pane was changed: %q", got)
			}

			tmuxOutput(t, sock, "send-keys", "-t", agent, "C-u")
			tmuxOutput(t, sock, "send-keys", "-t", agent, "sleep 1000", "Enter")
			waitCommand(t, sock, agent, "sleep")
			focused := func(why string) {
				t.Helper()
				code, out, errOut := run(t, taskRun...)
				if code != ExitOK || !strings.Contains(out, "nothing was started: "+why) || errOut != "" {
					t.Errorf("%s: exit %d, stdout %q, stderr %q", why, code, out, errOut)
				}
			}
			focused("sleep is running")
			t.Setenv("TMUX", "inside")
			t.Setenv("TMUX_PANE", tmuxOutput(t, sock, "display-message", "-p", "-t", agent, "#{pane_id}"))
			focused("mh itself runs")
			if err := os.Remove(filepath.Join(tasks, "t1", ".mh", "runner.toml")); err != nil {
				t.Fatal(err)
			}
			focused("mh doesn't know")
			if got := waitCalls(t, log, 1); got != first {
				t.Errorf("claude log = %q", got)
			}
		})
	}
}

// TestTaskRunLiveCoordinator checks that a live coordinator keeps task new and
// task run from starting another, wherever it runs.
func TestTaskRunLiveCoordinator(t *testing.T) {
	_, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	set := []string{"--set", "runner.tmux.socket=" + sock}
	dir := filepath.Join(tasks, "t1")
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	pid, stop := testutil.Sleeper(t)
	proc := fmt.Sprintf("process %d", pid)
	taskRun := append([]string{"task", "run", "t1"}, set...)
	taskContinue := append([]string{"task", "run", "--continue", "t1"}, set...)
	taskNew := append([]string{"task", "new", "t1", "--repos", "app"}, set...)

	pane := tmuxOutput(t, sock, "new-session", "-d", "-s", "other", "-n", "mine", "-P", "-F", "#{pane_id}")
	tmuxOutput(t, sock, "new-window", "-t", "=other:", "-n", "front")
	recordCoordinator(t, dir, pid, pane)
	want := "coordinator already running in tmux session other (" + proc + ")\nattach with: tmux -L " + sock + " attach -t other\n"
	for _, args := range [][]string{taskRun, taskContinue, taskNew} {
		if code, out, errOut := run(t, args...); code != ExitOK || !strings.HasSuffix(out, want) || errOut != "" {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
		if got := tmuxOutput(t, sock, "display-message", "-p", "-t", "=other:", "#{window_name}"); got != "mine" {
			t.Errorf("%v: window %s is selected", args, got)
		}
		tmuxOutput(t, sock, "select-window", "-t", "=other:front")
	}
	windDown(t, dir)
	if code, _, errOut := run(t, taskNew...); code != ExitFailure || !strings.HasPrefix(errOut, "mh: t1 is winding down since ") {
		t.Errorf("task new while winding down: exit %d, stderr %q", code, errOut)
	}
	if code, out, errOut := run(t, taskRun...); code != ExitOK || !strings.HasSuffix(out, want) || errOut != liftedNote {
		t.Errorf("task run while winding down: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	wantWindDown(t, "after task run", dir, false)

	elsewhere := "the coordinator of t1 is already running outside tmux windows mh can see (" + proc + "); mh task stop t1 ends it\n"
	for _, pane := range []string{"", "%99"} {
		recordCoordinator(t, dir, pid, pane)
		for _, args := range [][]string{taskRun, taskContinue} {
			if code, out, errOut := run(t, args...); code != ExitFailure || out != "" || errOut != "mh: "+elsewhere {
				t.Errorf("%v, pane %q: exit %d, stdout %q, stderr %q", args, pane, code, out, errOut)
			}
		}
		if code, _, errOut := run(t, taskNew...); code != ExitOK || errOut != "mh: warning: "+elsewhere {
			t.Errorf("task new, pane %q: exit %d, stderr %q", pane, code, errOut)
		}
	}
	if got := tmuxOutput(t, sock, "list-windows", "-a", "-F", "#{window_name}"); got != "mine\nfront" {
		t.Errorf("windows = %q", got)
	}
	if b, err := os.ReadFile(log); !os.IsNotExist(err) {
		t.Errorf("claude ran: %s", b)
	}

	stop()
	if code, out, errOut := run(t, taskRun...); code != ExitOK || !strings.Contains(out, "coordinator started in tmux session home, window t1") {
		t.Errorf("task run once it's gone: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	waitCalls(t, log, 1)
}

// claudeConversation is a Claude Code transcript with a reply.
const claudeConversation = `{"type":"user","entrypoint":"cli","message":{"content":"hi"}}` + "\n" + `{"type":"assistant","message":{"content":[{"type":"text","text":"ok"}]}}` + "\n"

// TestTaskRunContinue reopens a conversation in a new window, in the open one
// and in the foreground.
func TestTaskRunContinue(t *testing.T) {
	e, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	dir := filepath.Join(tasks, "t1")
	plugin := filepath.Join(e.DataHome, "mh", "claude-code", "plugin")
	taskRun := []string{"task", "run", "--continue", "t1", "--set", "runner.tmux.socket=" + sock}
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}

	if code, out, errOut := run(t, taskRun...); code != ExitFailure || out != "" || !strings.HasPrefix(errOut, "mh: nothing to continue: ") {
		t.Errorf("without a conversation: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if err := exec.Command("tmux", "-L", sock, "has-session").Run(); err == nil {
		t.Error("a window was opened without a conversation")
	}

	projects := filepath.Join(e.Home, ".claude", "projects", task.ClaudeSlug(dir))
	writeTestFile(t, filepath.Join(projects, "coord.jsonl"), claudeConversation)
	writeTestFile(t, filepath.Join(projects, "other.jsonl"), claudeConversation)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(projects, "coord.jsonl"), old, old); err != nil {
		t.Fatal(err)
	}
	pid, stop := testutil.Sleeper(t)
	recordCoordinator(t, dir, pid, "")
	stop()

	args := "[--model] [opus] [--effort] [high] " + allowArgs + " [--plugin-dir] [" + plugin + "] [--resume] [coord]"
	want := "ARGS " + args + "\nPWD " + dir + "\nENV coordinator t1\n"
	for i, where := range []string{"new window", "open window"} {
		code, out, errOut := run(t, taskRun...)
		if code != ExitOK || !strings.Contains(out, "coordinator started in tmux session home, window t1") {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", where, code, out, errOut)
		}
		if got := waitCalls(t, log, i+1); got != strings.Repeat(want, i+1) {
			t.Errorf("%s: launch log = %q\nwant %d times %q", where, got, i+1, want)
		}
		waitShell(t, sock, "=home:t1.1")
	}
	if got := tmuxOutput(t, sock, "list-windows", "-a", "-F", "#{window_name}"); got != "t1" {
		t.Errorf("windows = %q", got)
	}

	var argv, env []string
	terminalExec = func(_, _ string, a, e []string) error {
		argv, env = a, e
		return nil
	}
	t.Cleanup(func() { terminalExec = nil })
	setTerminal(t, true)
	code, _, errOut := run(t, "task", "run", "--continue", "t1", "--set", "runner.kind=terminal")
	if got := "[" + strings.Join(argv[1:], "] [") + "]"; code != ExitOK || got != args || !slices.Contains(env, "MH_ROLE=coordinator") {
		t.Errorf("terminal: exit %d, args %q, stderr %q", code, got, errOut)
	}
}

// TestTaskRunContinueAgy reopens the last agy conversation, not the Claude Code
// session that ran in the task after it, and brings agy's files up to date. After
// a change to Claude Code, it's the other way round.
func TestTaskRunContinueAgy(t *testing.T) {
	e, tasks := taskSetup(t)
	dir := filepath.Join(tasks, "t1")
	var argv []string
	terminalExec = func(_, _ string, a, _ []string) error {
		argv = a
		return nil
	}
	t.Cleanup(func() { terminalExec = nil })
	setTerminal(t, true)
	testutil.StubAgent(t, "agy")
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run", "--role", "coordinator.harness=agy"); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	writeTestFile(t, filepath.Join(e.Home, ".gemini", "antigravity-cli", "brain", "c-1", ".system_generated", "logs", "transcript_full.jsonl"),
		`{"type":"USER_INPUT","content":"<USER_REQUEST>\nhi\n</USER_REQUEST>"}`+"\n"+`{"type":"PLANNER_RESPONSE","content":"ok"}`+"\n")
	writeTestFile(t, filepath.Join(e.Home, ".claude", "projects", task.ClaudeSlug(dir), "coord.jsonl"), claudeConversation)
	ended := func(id, harnessName string, active time.Time) {
		t.Helper()
		err := session.Update(dir, id, func(r *session.Record, _ bool) (bool, error) {
			r.Harness, r.Role, r.ActivitySince = harnessName, session.RoleCoordinator, active
			r.End("gone", active)
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	ended("c-1", config.HarnessAgy, time.Now().Add(-time.Hour))
	ended("coord", config.HarnessClaudeCode, time.Now())
	code, _, errOut := run(t, "task", "run", "--continue", "t1", "--set", "runner.kind=terminal")
	if code != ExitOK || len(argv) < 2 || argv[0] != "agy" || !slices.Equal(argv[len(argv)-2:], []string{"--conversation", "c-1"}) || slices.Contains(argv, "-i") {
		t.Errorf("exit %d, argv %q, stderr %q", code, argv, errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, ".agents", "hooks.json")); err != nil {
		t.Error(err)
	}

	testutil.StubClaude(t)
	if code, _, errOut := run(t, "task", "roles", "t1", "--role", "coordinator.harness=claude-code"); code != ExitOK {
		t.Fatalf("task roles: %s", errOut)
	}
	ended("c-1", config.HarnessAgy, time.Now().Add(time.Minute))
	code, _, errOut = run(t, "task", "run", "--continue", "t1", "--set", "runner.kind=terminal")
	if code != ExitOK || len(argv) < 2 || argv[0] != "claude" || !slices.Equal(argv[len(argv)-2:], []string{"--resume", "coord"}) {
		t.Errorf("back in Claude Code: exit %d, argv %q, stderr %q", code, argv, errOut)
	}
}

// TestTaskRunContinueFx reopens the last fx conversation, or starts a new one and
// says why if fx would go on with a turn that was cut off.
func TestTaskRunContinueFx(t *testing.T) {
	e, tasks := taskSetup(t)
	dir := filepath.Join(tasks, "t1")
	var argv []string
	terminalExec = func(_, _ string, a, _ []string) error {
		argv = a
		return nil
	}
	t.Cleanup(func() { terminalExec = nil })
	setTerminal(t, true)
	testutil.StubAgent(t, "fx")
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run", "--role", "coordinator.harness=fx"); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	ended := func(id string, active time.Time) {
		t.Helper()
		err := session.Update(dir, id, func(r *session.Record, _ bool) (bool, error) {
			r.Harness, r.Role, r.ActivitySince = config.HarnessFx, session.RoleCoordinator, active
			r.End("gone", active)
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	const why = "mh: warning: a new conversation starts from the task's files, since the last one, "
	continues := func(want []string, warned bool, flags ...string) {
		t.Helper()
		argv = nil
		code, _, errOut := run(t, append([]string{"task", "run", "--continue", "t1", "--set", "runner.kind=terminal"}, flags...)...)
		if code != ExitOK || !slices.Equal(argv, want) || (strings.Count(errOut, why) == 1) != warned {
			t.Errorf("exit %d, argv %q, stderr %q; want %q", code, argv, errOut, want)
		}
	}
	writeFxConversation(t, e, "_f-1", fxConversation+`{"v":1,"kind":"turn_committed","turn":1}`+"\n")
	ended("_f-1", time.Now().Add(-time.Hour))
	continues([]string{"fx", "--effort", "high", "--resume", "_f-1"}, false)
	writeFxConversation(t, e, "f-2", fxConversation)
	ended("f-2", time.Now())
	continues([]string{"fx", "--effort", "high", "$mh-new-task"}, true)

	// The check before a role change doesn't take that for a launch that would fail.
	continues([]string{"fx", "--effort", "low", "$mh-new-task"}, true, "--role", "coordinator.effort=low")
	if b, err := os.ReadFile(task.FilePath(dir)); err != nil || !strings.Contains(string(b), `effort = "low"`) {
		t.Errorf("task.toml: %s, %v", b, err)
	}
}

// TestTaskRunContinueFails checks that a --continue that can't work writes nothing.
func TestTaskRunContinueFails(t *testing.T) {
	for _, harnessName := range config.InteractiveHarnesses() {
		t.Run(harnessName, func(t *testing.T) {
			e, tasks := taskSetup(t)
			terminalExec = func(string, string, []string, []string) error {
				t.Error("the coordinator was launched")
				return nil
			}
			t.Cleanup(func() { terminalExec = nil })
			setTerminal(t, true)
			if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run", "--role", "coordinator.harness="+harnessName); code != ExitOK {
				t.Fatalf("task new: %s", errOut)
			}
			files := func() (paths []string) {
				t.Helper()
				err := filepath.WalkDir(e.Root, func(p string, _ fs.DirEntry, err error) error {
					paths = append(paths, p)
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
				return paths
			}
			if harnessName == config.HarnessAgy {
				// Someone ran Claude Code by hand in the agy task.
				dir := filepath.Join(tasks, "t1")
				writeTestFile(t, filepath.Join(e.Home, ".claude", "projects", task.ClaudeSlug(dir), "coord.jsonl"), claudeConversation)
				pid, stop := testutil.Sleeper(t)
				recordCoordinator(t, dir, pid, "")
				stop()
			}
			before := files()
			code, out, errOut := run(t, "task", "run", "--continue", "t1", "--set", "runner.kind=terminal")
			if code != ExitFailure || out != "" || !strings.HasPrefix(errOut, "mh: nothing to continue: ") || !strings.Contains(errOut, "mh task run t1 ") {
				t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
			}
			if after := files(); !slices.Equal(after, before) {
				t.Errorf("files changed:\n%q\nwant %q", after, before)
			}
		})
	}
}

// TestTaskRunConversationGone deletes the conversations that mh has records of, as a
// harness may do after some weeks. mh task run --continue then says that there's
// nothing to continue, and mh task run starts a new conversation.
func TestTaskRunConversationGone(t *testing.T) {
	for harnessName, tt := range map[string]struct {
		program  string
		write    func(t *testing.T, e *testutil.Environment, dir, id string) (path string)
		reopened func(id, path string) []string // the end of the command that reopens it
		prompt   string
	}{
		config.HarnessClaudeCode: {"claude", func(t *testing.T, e *testutil.Environment, dir, id string) string {
			path := filepath.Join(e.Home, ".claude", "projects", task.ClaudeSlug(dir), id+".jsonl")
			writeTestFile(t, path, claudeConversation)
			return path
		}, func(id, _ string) []string { return []string{"--resume", id} }, "/mh:new-task"},
		config.HarnessAgy: {"agy", func(t *testing.T, e *testutil.Environment, _, id string) string {
			return writeAgyConversation(t, e, id, agyPrompt+agyReply)
		}, func(id, _ string) []string { return []string{"--conversation", id} }, "/mh-new-task"},
		config.HarnessPi: {"pi", writePiConversation,
			func(_, path string) []string { return []string{"--session", path} }, "/mh-new-task"},
		config.HarnessFx: {"fx", func(t *testing.T, e *testutil.Environment, _, id string) string {
			return writeFxConversation(t, e, id, fxConversation+`{"v":1,"kind":"turn_committed","turn":1}`+"\n")
		}, func(id, _ string) []string { return []string{"--resume", id} }, "$mh-new-task"},
	} {
		t.Run(harnessName, func(t *testing.T) {
			e, tasks := taskSetup(t)
			dir := filepath.Join(tasks, "t1")
			testutil.StubAgent(t, tt.program)
			var argv []string
			terminalExec = func(_, _ string, a, _ []string) error {
				argv = a
				return nil
			}
			t.Cleanup(func() { terminalExec = nil })
			setTerminal(t, true)
			if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run", "--role", "coordinator.harness="+harnessName); code != ExitOK {
				t.Fatalf("task new: %s", errOut)
			}
			var paths []string
			for i, id := range []string{"c-1", "c-2"} {
				path := tt.write(t, e, dir, id)
				paths = append(paths, path)
				err := session.Update(dir, id, func(r *session.Record, _ bool) (bool, error) {
					r.Harness, r.Role, r.ActivitySince = harnessName, session.RoleCoordinator, time.Now().Add(time.Duration(i-2)*time.Hour)
					if harnessName != config.HarnessFx { // its hooks don't report a path
						r.Transcript = path
					}
					r.End("gone", time.Now())
					return true, nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			start := func(flags ...string) (code int, out, errOut string) {
				t.Helper()
				argv = nil
				return run(t, append([]string{"task", "run", "t1", "--set", "runner.kind=terminal"}, flags...)...)
			}
			reopens := func(id, path string) {
				t.Helper()
				want := tt.reopened(id, path)
				if code, _, errOut := start("--continue"); code != ExitOK || len(argv) < 2 || !slices.Equal(argv[len(argv)-2:], want) {
					t.Errorf("exit %d, argv %q, stderr %q; want the end %q", code, argv, errOut, want)
				}
			}
			remove := func(path string) {
				t.Helper()
				if err := os.RemoveAll(path); err != nil {
					t.Fatal(err)
				}
			}
			gone := func(what string) {
				t.Helper()
				before := testutil.Tree(t, dir)
				code, out, errOut := start("--continue")
				if code != ExitFailure || out != "" || argv != nil || !strings.HasPrefix(errOut, "mh: nothing to continue: ") ||
					!strings.HasSuffix(errOut, "; mh task run t1 starts a new conversation from the task's files\n") || strings.Contains(errOut, "no such file") {
					t.Errorf("%s, --continue: exit %d, argv %q, stdout %q, stderr %q", what, code, argv, out, errOut)
				}
				if !maps.Equal(before, testutil.Tree(t, dir)) {
					t.Errorf("%s: --continue changed the task folder", what)
				}
				if code, _, errOut := start(); code != ExitOK || len(argv) < 2 || argv[0] != tt.program || argv[len(argv)-1] != tt.prompt {
					t.Errorf("%s: exit %d, argv %q, stderr %q; want a new conversation", what, code, argv, errOut)
				}
			}

			reopens("c-2", paths[1])
			remove(paths[1])
			reopens("c-1", paths[0]) // the one before it is still there
			remove(paths[0])
			gone("without the files")
			for _, path := range paths {
				remove(filepath.Dir(path))
			}
			gone("without their folders")
		})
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
				set := []string{"--set", "runner.tmux.socket=" + sock, "--set", "runner.tmux.layout=" + c.layout,
					"--set", "runner.tmux.home_session=tasks", "--set", "runner.tmux.session=all"}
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

// TestTaskDetachedTmux runs mh in a tmux session without a client to switch.
func TestTaskDetachedTmux(t *testing.T) {
	taskSetup(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	testutil.InsideDetachedTmux(t, sock, "work")
	want := "coordinator started in tmux session home, window t1\nattach with: tmux -L " + sock + " attach -t home\n"
	for i, args := range [][]string{{"task", "new", "t1", "--repos", "app"}, {"task", "run", "t1"}} {
		code, out, errOut := run(t, append(args, "--set", "runner.tmux.socket="+sock)...)
		if code != ExitOK || !strings.HasSuffix(out, want) || strings.Contains(errOut, "switch") || strings.Contains(errOut, "start it later") {
			t.Fatalf("%v: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
		waitCalls(t, log, i+1)
		waitShell(t, sock, "=home:t1.1")
	}
}

// TestTaskFocusFails checks each way to the coordinator's window when only going
// there fails: mh must not say that the coordinator didn't start.
func TestTaskFocusFails(t *testing.T) {
	_, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	testutil.FailTmux(t, "select-window")
	const failed = "couldn't switch to the window: tmux select-window: boom\n"
	taskNew, taskRun := []string{"task", "new", "t1", "--repos", "app"}, []string{"task", "run", "t1"}
	check := func(args []string, wantOut string) {
		t.Helper()
		wantCode, wantErr := ExitFailure, "mh: "+failed
		if args[1] == "new" {
			wantCode, wantErr = ExitOK, "mh: warning: "+failed
		}
		code, out, errOut := run(t, append(slices.Clone(args), "--set", "runner.tmux.socket="+sock)...)
		if code != wantCode || !strings.HasSuffix(out, wantOut+"\n") || !strings.HasSuffix(errOut, wantErr) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want %q and %q", args, code, out, errOut, wantOut, wantErr)
		}
	}
	agent := "=home:t1.1"
	started := "coordinator started in tmux session home, window t1"
	check(taskNew, started) // in a new window
	waitCalls(t, log, 1)
	waitShell(t, sock, agent)
	check(taskRun, started) // in the open one
	waitCalls(t, log, 2)
	waitShell(t, sock, agent)

	tmuxOutput(t, sock, "send-keys", "-t", agent, "sleep 1000", "Enter")
	waitCommand(t, sock, agent, "sleep")
	pid, _ := testutil.Sleeper(t)
	for _, want := range []string{
		"coordinator window already open in tmux session home; nothing was started: sleep is running in the coordinator's pane",
		fmt.Sprintf("coordinator already running in tmux session home (process %d)", pid),
	} {
		check(taskNew, want)
		check(taskRun, want)
		recordCoordinator(t, filepath.Join(tasks, "t1"), pid, tmuxOutput(t, sock, "display-message", "-p", "-t", agent, "#{pane_id}"))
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

func TestTaskNewTerminal(t *testing.T) {
	_, tasks := taskSetup(t)
	testutil.StubClaude(t)
	var dir string
	var argv, env []string
	terminalExec = func(d, _ string, a, e []string) error {
		dir, argv, env = d, a, e
		return nil
	}
	t.Cleanup(func() { terminalExec = nil })
	setTerminal(t, true)
	code, out, errOut := run(t, "task", "new", "t1", "--repos", "app", "--set", "runner.kind=terminal")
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
type stubHarness struct {
	harness.Interactive // nil: for the methods no test calls
	prepareErr          error
}

func (stubHarness) Name() string { return "stub" }

func (h stubHarness) Prepare(_ context.Context, _ *config.Loaded, in harness.Launch) error {
	if h.prepareErr != nil {
		return h.prepareErr
	}
	return os.WriteFile(filepath.Join(in.TaskDir, "stub.txt"), []byte(in.Version), 0o644)
}

func (stubHarness) WriteTaskFiles(context.Context, *config.Loaded, harness.Launch) (harness.TaskFiles, error) {
	return harness.TaskFiles{Warnings: []string{"stub files"}}, nil
}

func (stubHarness) GeneratedFiles(context.Context, *config.Loaded, harness.Launch) (map[string][]byte, error) {
	return nil, nil
}

func (stubHarness) Command(l *config.Loaded, in harness.Launch) ([]string, error) {
	return []string{"stub", "--model", l.Config.ResolveModel(l.Config.Roles.Coordinator.Model), "start " + in.Source}, nil
}

func (stubHarness) ContinueCommand(_ *config.Loaded, _ harness.Launch, earlier []harness.Conversation, _ []string) ([]string, error) {
	return []string{"stub", "continue", fmt.Sprint(earlier)}, nil
}

func registerStub(t *testing.T, h stubHarness) {
	t.Helper()
	t.Cleanup(config.RegisterInteractive(h.Name(), config.InteractiveHarness{
		Rule:      func(m string) (string, error) { return m, nil },
		Subagents: true,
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
	set := []string{"--set", "runner.tmux.socket=" + sock}
	dir := filepath.Join(tasks, "t1")

	code, out, errOut := run(t, append([]string{"task", "new", "t1", "--repos", "app", "--from", "ABC-1 it's; urgent",
		"--set", "roles.coordinator.harness=stub"}, set...)...)
	if code != ExitOK || !strings.Contains(out, "coordinator started in tmux session home, window t1") {
		t.Fatalf("task new: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	first := "ARGS [--model] [] [start ABC-1 it's; urgent]\nPWD " + dir + "\nENV coordinator t1\n"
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
	want := first + "ARGS [--model] [] [start ]\nPWD " + dir + "\nENV coordinator t1\n"
	if got := waitCalls(t, log, 2); got != want {
		t.Errorf("relaunch log = %q\nwant %q", got, want)
	}
	checkStubPrepared(t, e, dir)
}

func TestStubHarnessTerminal(t *testing.T) {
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
	terminalExec = func(d, _ string, a, e []string) error {
		dir, argv, env = d, a, e
		return nil
	}
	t.Cleanup(func() { terminalExec = nil })
	setTerminal(t, true)
	code, out, errOut := run(t, "task", "new", "t1", "--repos", "app", "--from", "ABC-1",
		"--set", "runner.kind=terminal", "--role", "coordinator.harness=stub")
	if code != ExitOK {
		t.Fatalf("task new: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if !strings.Contains(errOut, "mh: warning: the coordinator will run "+filepath.Join(bin, "mh")+", not this mh (") {
		t.Errorf("no PATH warning in stderr %q", errOut)
	}
	if !strings.Contains(errOut, "mh: warning: stub files\n") {
		t.Errorf("no warning about the task files in stderr %q", errOut)
	}
	if want := []string{"stub", "--model", "", "start ABC-1"}; dir != filepath.Join(tasks, "t1") || !slices.Equal(argv, want) {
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
	terminalExec = func(string, string, []string, []string) error {
		t.Error("the coordinator was launched")
		return nil
	}
	t.Cleanup(func() { terminalExec = nil })
	setTerminal(t, true)
	set := []string{"--set", "runner.kind=terminal", "--set", "roles.coordinator.harness=stub"}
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

// startingPane gives the task a coordinator pane whose shell hasn't started, with a
// tmux that has the test's own process as the pane's and as the server. It returns
// the file that has the keys typed there.
func startingPane(t *testing.T, dir string, submitted bool) (typed string) {
	t.Helper()
	writeTestFile(t, filepath.Join(dir, ".mh", "runner.toml"),
		fmt.Sprintf("session = \"home\"\nwindow = \"@1\"\nagent_pane = \"%%2\"\nagent_submitted = %v\n", submitted))
	bin := t.TempDir()
	typed = filepath.Join(bin, "typed")
	writeTestFile(t, filepath.Join(bin, "tmux"), fmt.Sprintf(`#!/bin/sh
case "$*" in
*list-windows*) printf 'home\t@1\t\tt1\n' ;;
*list-panes*) printf 'home\t@1\t%%%%2\t0\t0\t%[1]d\t%[1]d\ttmux\t/\n' ;;
*send-keys*) echo "$*" >> '%[2]s' ;;
esac
`, os.Getpid(), typed))
	if err := os.Chmod(filepath.Join(bin, "tmux"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return typed
}

func TestStartingPane(t *testing.T) {
	for _, submitted := range []bool{false, true} {
		t.Run(fmt.Sprintf("submitted=%v", submitted), func(t *testing.T) {
			dir := rolesTask(t)
			testutil.StubClaude(t)
			setTerminal(t, true)
			execs := countExecs(t)
			typed := startingPane(t, dir, submitted)

			const why = "the coordinator is still starting in its pane"
			check := func(want, wantErr string, args ...string) {
				t.Helper()
				code, out, errOut := run(t, args...)
				if (code == ExitOK) != (wantErr == "") || !strings.HasPrefix(out, want) || wantErr != "" && errOut != wantErr {
					t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, out, errOut)
				}
			}
			here := []string{"task", "run", "t1", "--here"}
			roles := []string{"task", "roles", "t1", "--role", "coordinator.harness=agy"}
			if submitted {
				check("", "mh: nothing was started: "+why+"; mh task run t1 goes to it\n", here...)
				check("", "mh: "+why+", so the coordinator's harness can't change; end it, then run this command again, then mh task run t1 (nothing was changed)\n", roles...)
				check("coordinator window already open in tmux session home; nothing was started: "+why+"\nattach with: ", "", "task", "run", "t1")
				windDown(t, dir)
				check("WINDOW  SESSION  STATUS\nt1      home     already open: still winding down: "+why+"\n", "", "up", "--resume")
			} else {
				check("", "", here...)
				check("coordinator started in tmux session home, window t1\n", "", "task", "run", "t1")
			}
			if _, err := os.Stat(typed); (err == nil) == submitted {
				t.Errorf("typed keys: %v", err)
			}
			if want := map[bool]int{false: 1}[submitted]; *execs != want {
				t.Errorf("%d launches here, want %d", *execs, want)
			}
		})
	}
}
