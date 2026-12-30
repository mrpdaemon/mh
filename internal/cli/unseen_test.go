package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness/agy"
	"github.com/mrpdaemon/mh/internal/launch"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// unseenHarness has agy's files, but doesn't report its sessions.
type unseenHarness struct{ agy.Harness }

func (unseenHarness) Name() string { return "unseen" }

const cantTell = "mh: note: unseen doesn't report its sessions to mh, and t1 has no open coordinator pane to look at, so mh can't tell whether its coordinator is still running\n"

const idlePane = "mh: note: nothing runs in t1's coordinator pane, but unseen doesn't report its sessions to mh, so mh can't tell whether the coordinator runs in another terminal\n"

// unseenTask is rolesTask with a coordinator in unseenHarness.
func unseenTask(t *testing.T) (dir string) {
	t.Helper()
	dir = rolesTask(t)
	t.Cleanup(launch.Register(unseenHarness{}))
	unseenCommand(t, "unseen")
	if code, _, errOut := run(t, "task", "roles", "t1", "--role", "coordinator.harness=unseen", "--set=runner.kind=terminal"); code != ExitOK || errOut != "" {
		t.Fatalf("task roles: exit %d, stderr %q", code, errOut)
	}
	return dir
}

// unseenCommand registers unseenHarness, or registers it again, with an executable
// of that name until the test ends.
func unseenCommand(t *testing.T, command string) {
	t.Helper()
	if config.IsInteractive("unseen") {
		removeUnseen()
	} else {
		t.Cleanup(func() { removeUnseen() })
	}
	removeUnseen = config.RegisterInteractive("unseen", config.InteractiveHarness{
		Rule:      func(string) (string, error) { return "", nil },
		Command:   command,
		Subagents: true,
	})
}

var removeUnseen func()

func TestRoleWithoutSessions(t *testing.T) {
	dir := unseenTask(t)
	builder := filepath.Join(dir, ".agents", "agents", "mh-builder.md")
	role := func(wantStale bool, args ...string) {
		t.Helper()
		code, out, errOut := run(t, append([]string{"role", "coordinator", "--task", "t1"}, args...)...)
		if code != ExitOK || errOut != "" {
			t.Errorf("%q: exit %d, stderr %q", args, code, errOut)
		}
		if stale := strings.HasSuffix(out, "\n\n"+launch.StaleFilesNote+"\n"); stale != wantStale {
			t.Errorf("%q: says that the files are out of date: %v", args, stale)
		}
	}
	written := func(want bool) {
		t.Helper()
		if _, err := os.Stat(builder); (err == nil) != want {
			t.Errorf("the builder's definition: %v, want it %v", err, want)
		}
	}

	// In the user's own shell, as another role's process, and in another task's coordinator.
	for _, env := range [][2]string{{"", ""}, {"", dir}, {"reviewer", dir}, {"coordinator", ""}, {"coordinator", filepath.Join(filepath.Dir(dir), "t2")}} {
		t.Setenv("MH_ROLE", env[0])
		t.Setenv("MH_TASK_DIR", env[1])
		role(false)
		role(false, "--phase", "design")
		written(false)
	}

	t.Setenv("MH_ROLE", "coordinator")
	t.Setenv("MH_TASK_DIR", dir)
	role(true, "--phase", "design")
	role(false, "--sections")
	written(false)
	role(false)
	written(true)
	role(false, "--phase", "design")
	before := fmt.Sprint(testutil.Tree(t, dir))
	role(false)
	if after := fmt.Sprint(testutil.Tree(t, dir)); after != before {
		t.Errorf("loading the role again changed the task's files:\n%s\nwas\n%s", after, before)
	}

	if code, _, errOut := run(t, "task", "roles", "t1", "--role", "builder.harness=claude-code"); code != ExitOK {
		t.Fatal(errOut)
	}
	role(true, "--phase", "design")
	written(true)
	role(false)
	written(false)
	role(false, "--phase", "design")
}

func TestTaskRolesWithoutSessions(t *testing.T) {
	dir := unseenTask(t)
	t.Setenv("MH_SET", "runner.kind=terminal")
	change := func(want, wantErr string, args ...string) {
		t.Helper()
		code, out, errOut := run(t, append([]string{"task", "roles", "t1", "--role"}, args...)...)
		if code != ExitOK || !strings.HasSuffix(out, want) || errOut != wantErr {
			t.Errorf("%q: exit %d, stdout\n%s\nstderr %q, want %q and %q", args, code, out, errOut, want, wantErr)
		}
	}
	const applies = "\nchanges to other roles apply from their next run"
	const tell = "unseen doesn't report its sessions to mh, so if the coordinator is running, tell it to load its instructions again (mh role coordinator)\n"
	change(applies+"; "+tell, "", "builder.harness=claude-code")
	change("\n}\n", "mh: note: "+tell, "builder.harness=fake", "--json")
	change("the next time it starts: mh task run t1\n", "", "coordinator.model=big")

	// The coordinator itself: only its own environment, under its harness, counts.
	above := startHarness(t).Name
	model := 0
	caller := func(role, taskDir, command string, self bool) {
		t.Helper()
		t.Setenv("MH_ROLE", role)
		t.Setenv("MH_TASK_DIR", taskDir)
		unseenCommand(t, command)
		want := applies + "; " + tell
		note := "mh: note: " + tell
		if self {
			want, note = applies+"\n"+session.RolesNotice+"\n", "mh: note: "+session.RolesNotice+"\n"
		}
		model++
		change(want, "", fmt.Sprintf("builder.model=a%d", model))
		change("\n}\n", note, fmt.Sprintf("builder.model=b%d", model), "--json")
	}
	caller("coordinator", dir, above, true)
	caller("coordinator", dir, "unseen", false) // the pane's shell
	caller("coordinator", filepath.Join(filepath.Dir(dir), "t2"), above, false)
	caller("", "", above, false)

	// A coordinator that mh does have a record of.
	pid, stop := testutil.Sleeper(t)
	recordCoordinator(t, dir, pid, "")
	change(applies+"; the running coordinator is told to load its instructions again, at its next prompt or when its turn ends\n", "", "builder.harness=claude-code")
	stop()

	change(applies+"\n", cantTell, "coordinator.harness=claude-code")
}

// mh task run says it only if a coordinator may run already, not if it starts one.
func TestRunRolesWithoutSessions(t *testing.T) {
	r := &runRoles{t: t, dir: unseenTask(t)}
	sock := testutil.Tmux(t)
	log := testutil.StubAgent(t, "agy")
	r.set = []string{"--set=runner.tmux.socket=" + sock}
	const applies = "changes to other roles apply from their next run"
	out, _ := r.saved(ExitOK, nil, "--role", "builder.harness=claude-code")
	if !strings.Contains(out, applies+"\n") || !strings.Contains(out, "coordinator started in") {
		t.Errorf("with a start: stdout %q", out)
	}
	waitCalls(t, log, 1)
	agent := "=home:t1.1"
	waitShell(t, sock, agent)
	tmuxOutput(t, sock, "send-keys", "-t", agent, "sleep 1000", "Enter")
	waitCommand(t, sock, agent, "sleep")
	out, _ = r.saved(ExitOK, nil, "--role", "builder.harness=fake")
	if !strings.Contains(out, applies+"; unseen doesn't report its sessions to mh, so if the coordinator is running, tell it ") || !strings.Contains(out, "nothing was started: sleep is running") {
		t.Errorf("with a busy pane: stdout %q", out)
	}
}

const mayRun = "mh: note: unseen doesn't report its sessions to mh, and t1 has no open coordinator pane to look at, so mh can't tell whether its coordinator is already running\n"

// A start says that another coordinator may run, unless a pane could show it. It
// never refuses because of that.
func TestTaskRunWithoutSessions(t *testing.T) {
	unseenTask(t)
	sock := testutil.Tmux(t)
	log := testutil.StubAgent(t, "agy")
	execs := countExecs(t)
	setTerminal(t, true)
	start := func(what string, noted bool, args ...string) {
		t.Helper()
		code, _, errOut := run(t, append(args, "--set=runner.tmux.socket="+sock)...)
		want := 0
		if noted {
			want = 1
		}
		if code != ExitOK || strings.Count(errOut, mayRun) != want || strings.Count(errOut, "can't tell") != want {
			t.Errorf("%s: exit %d, stderr %q, want the note: %v", what, code, errOut, noted)
		}
	}
	terminal := []string{"task", "run", "t1", "--set=runner.kind=terminal"}
	start("terminal runner", true, terminal...)
	start("here, no window", true, "task", "run", "t1", "--here")
	if *execs != 2 {
		t.Errorf("%d launches in the terminal", *execs)
	}

	start("no window", true, "task", "run", "t1")
	waitCalls(t, log, 1)
	agent := "=home:t1.1"
	waitShell(t, sock, agent)
	start("idle pane", false, "task", "run", "t1")
	waitCalls(t, log, 2)
	waitShell(t, sock, agent)
	start("here, idle pane", false, "task", "run", "t1", "--here")
	tmuxOutput(t, sock, "kill-pane", "-t", agent)
	start("closed pane", true, "task", "run", "t1")
	waitCalls(t, log, 3)
	waitShell(t, sock, agent)
	tmuxOutput(t, sock, "send-keys", "-t", agent, "sleep 1000", "Enter")
	waitCommand(t, sock, agent, "sleep")
	start("busy pane", false, "task", "run", "t1")

	tmuxOutput(t, sock, "kill-window", "-t", "=home:t1")
	start("existing task", true, "task", "new", "t1", "--repos", "app")
	start("new task", false, "task", "new", "t2", "--repos", "app", "--role", "coordinator.harness=unseen")
	start("another harness", false, "task", "new", "t3", "--repos", "app", "--no-run")
	start("another harness", false, "task", "run", "t3", "--set=runner.kind=terminal")
}

// A shell that's still starting in the pane shows that no coordinator runs there.
func TestTaskRunStartingPaneWithoutSessions(t *testing.T) {
	dir := unseenTask(t)
	testutil.StubAgent(t, "agy")
	setTerminal(t, true)
	countExecs(t)
	startingPane(t, dir, false)
	for _, args := range [][]string{{"--here"}, nil} {
		if code, _, errOut := run(t, append([]string{"task", "run", "t1"}, args...)...); code != ExitOK || strings.Contains(errOut, "can't tell") {
			t.Errorf("%q: exit %d, stderr %q", args, code, errOut)
		}
	}
}

func TestUpWithoutSessions(t *testing.T) {
	const note = "mh: note: unseen doesn't report its sessions to mh, and t1 had no open window before, so another coordinator of t1 may be running elsewhere\n"
	dir := unseenTask(t)
	sock := testutil.Tmux(t)
	testutil.StubAgent(t, "agy")
	testutil.StubClaude(t)
	if code, _, errOut := run(t, "task", "new", "other", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatal(errOut)
	}
	up := func(what, out string, noted bool, args ...string) {
		t.Helper()
		code, stdout, errOut := run(t, append([]string{"up", "--set=runner.tmux.socket=" + sock}, args...)...)
		want := 0
		if noted {
			want = 1
		}
		if code != ExitOK || !strings.Contains(stdout, out) || strings.Count(errOut, note) != want || strings.Count(errOut, "mh: note: ") != want {
			t.Errorf("%s: exit %d, stdout %q, stderr %q, want the note: %v", what, code, stdout, errOut, noted)
		}
	}
	up("dry run", "would create 2", false, "--dry-run")
	up("missing", "created 2", true)
	up("open", "already open 2", false)

	// Restarted in a new pane, there was none to look at. In its old one, there was.
	const paneNote = "mh: note: unseen doesn't report its sessions to mh, and t1 had no open coordinator pane before, so another coordinator of t1 may be running elsewhere\n"
	windDown(t, dir)
	waitShell(t, sock, "=home:t1.1")
	up("restarted", "restarted 1", false)
	windDown(t, dir)
	tmuxOutput(t, sock, "kill-pane", "-t", "=home:t1.1")
	if code, out, errOut := run(t, "up", "--set=runner.tmux.socket="+sock); code != ExitOK || !strings.Contains(out, "restarted 1") || !strings.Contains(errOut, paneNote) {
		t.Errorf("a new pane: exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	tmuxOutput(t, sock, "kill-window", "-t", "=home:t1")
	writeTestFile(t, filepath.Join(dir, "progress.md"), "---\nphase: done\napproved: 2026-01-01\n---\n")
	up("done", "created: phase done", false)
}

// mh reads the conversations that it has a record of, but there may be later ones.
func TestTranscriptWithoutSessions(t *testing.T) {
	dir := unseenTask(t)
	path := filepath.Join(t.TempDir(), "s-1.jsonl")
	writeTestFile(t, path, claudeConversation)
	putCoordinator(t, dir, "s-1", config.HarnessClaudeCode, path, time.Hour, procx.Proc{})
	const note = "mh: note: unseen doesn't report its sessions to mh, so mh can't tell whether the coordinator has had a later one in it\n"
	for _, tc := range []struct {
		args []string
		note string
	}{{nil, note}, {[]string{"--json"}, note}, {[]string{"--session", "s-1"}, ""}} {
		code, out, errOut := run(t, append([]string{"task", "transcript", "t1"}, tc.args...)...)
		if code != ExitOK || !strings.Contains(out, "s-1") || errOut != tc.note {
			t.Errorf("%q: exit %d, %q, stderr %q; want %q", tc.args, code, out, errOut, tc.note)
		}
	}

	// Its files are a place that mh looks in, all the same.
	writeTestFile(t, filepath.Join(dir, ".mh", "task.toml"), "schema = 2\nname = \"t1\"\nfull_name = \"t1\"\n[roles.coordinator]\nharness = \"claude-code\"\n")
	if code, _, errOut := run(t, "task", "transcript", "t1", "--session", "x-1"); code != ExitFailure || !strings.HasSuffix(errOut, "\nmh also looked in agy, pi, fx, unseen\n") {
		t.Errorf("an unknown ID: exit %d, stderr %q", code, errOut)
	}
}

func TestTaskStopWithoutSessions(t *testing.T) {
	dir := unseenTask(t)
	const note = "mh: note: unseen doesn't report its sessions to mh, so mh can't end a coordinator that runs in it; if one is running, end it yourself\n"
	stop := func(want string) {
		t.Helper()
		if code, out, errOut := run(t, "task", "stop", "t1"); code != ExitOK || out != want || errOut != note {
			t.Errorf("exit %d, stdout %q, stderr %q; want %q and %q", code, out, errOut, want, note)
		}
	}
	stop("no running session of t1 on record\n")
	pid := sessiontest.Start(t, sessiontest.Sleep)
	sessiontest.Put(t, dir, "s", session.RoleExtra, pid)
	stop(fmt.Sprintf("stopped session s (extra, process %d)\n", pid))
}

func TestTeardownWithoutSessions(t *testing.T) {
	dir := unseenTask(t)
	sock := testutil.Tmux(t)
	testutil.StubAgent(t, "agy") // what unseenHarness launches
	t.Setenv("MH_SET", "runner.tmux.socket="+sock)
	if code, _, errOut := run(t, "task", "run", "t1"); code != ExitOK {
		t.Fatalf("task run: %s", errOut)
	}
	agent := "=home:t1.1"
	waitShell(t, sock, agent)
	tmuxOutput(t, sock, "send-keys", "-t", agent, "sleep 1000", "Enter")
	waitCommand(t, sock, agent, "sleep")

	refused := func(want string, args ...string) {
		t.Helper()
		for _, verb := range []string{"archive", "delete"} {
			code, _, errOut := run(t, append([]string{"task", verb, "t1"}, args...)...)
			if want := strings.ReplaceAll(want, "VERB", verb); code != ExitFailure || errOut != want {
				t.Errorf("%s %v: exit %d, stderr:\n%swant:\n%s", verb, args, code, errOut, want)
			}
		}
	}
	const running = "mh: sleep is running in the coordinator's pane"
	refused(running + "\nmh: nothing was changed; end sleep, then run this command again\n")
	refused(running+"\nmh: nothing was changed; end sleep, then run this command again\n", "--force")
	refused(running+", and --stop can't end it\nmh: nothing was changed; end sleep, then run this command again\n", "--stop")

	dirty := filepath.Join(dir, "app", "dirty.txt")
	writeTestFile(t, dirty, "dirty\n")
	refused("mh: problems:\n  app: uncommitted changes\n" + running +
		"\nmh: nothing was changed; end sleep, then fix the problems, or re-run with --force to VERB anyway\n")
	if err := os.Remove(dirty); err != nil {
		t.Fatal(err)
	}

	pid := sessiontest.Start(t, sessiontest.Sleep)
	sessiontest.Put(t, dir, "s", session.RoleExtra, pid)
	live := fmt.Sprintf("mh: session s (extra, process %d) is still running", pid)
	refused(running + "\n" + live + "; use --stop to end it\nmh: nothing was changed; end sleep, then re-run with --stop to VERB\n")
	refused(running+"\n"+live+"; use --stop to end it\nmh: nothing was changed; end sleep, then re-run with --stop --force to VERB\n", "--force")
	if code, _, errOut := run(t, "task", "stop", "t1"); code != ExitOK {
		t.Fatal(errOut)
	}

	want := "mh: sleep is running in the coordinator's pane, so the coordinator's harness can't change; end it, then run this command again, then mh task run t1 (nothing was changed)\n"
	if code, _, errOut := run(t, "task", "roles", "t1", "--role", "coordinator.harness=agy"); code != ExitFailure || errOut != want {
		t.Errorf("another harness: exit %d, stderr %q", code, errOut)
	}

	tmuxOutput(t, sock, "send-keys", "-t", agent, "C-c")
	waitShell(t, sock, agent)
	if code, _, errOut := run(t, "task", "roles", "t1", "--role", "coordinator.harness=claude-code"); code != ExitOK || errOut != idlePane {
		t.Errorf("another harness, idle pane: exit %d, stderr %q", code, errOut)
	}
	if code, _, errOut := run(t, "task", "roles", "t1", "--role", "coordinator.harness=unseen"); code != ExitOK || errOut != "" {
		t.Errorf("back again: exit %d, stderr %q", code, errOut)
	}
	if code, out, errOut := run(t, "task", "archive", "t1"); code != ExitOK || !strings.Contains(out, "archived to ") || errOut != idlePane {
		t.Errorf("idle pane: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

// A coordinator that mh has just started may not show in its pane yet. A shell that's
// still starting there without one is an idle pane.
func TestTeardownStartingPaneWithoutSessions(t *testing.T) {
	const starting = "mh: the coordinator is still starting in its pane"
	for _, verb := range []string{"archive", "delete"} {
		t.Run(verb, func(t *testing.T) {
			dir := unseenTask(t)
			startingPane(t, dir, true)
			for _, tt := range []struct{ flag, want string }{
				{"--force", starting + "\nmh: nothing was changed; end the coordinator, then run this command again\n"},
				{"--stop", starting + ", and --stop can't end it\nmh: nothing was changed; end the coordinator, then run this command again\n"},
			} {
				if code, _, errOut := run(t, "task", verb, "t1", tt.flag); code != ExitFailure || errOut != tt.want {
					t.Errorf("%s: exit %d, stderr %q, want %q", tt.flag, code, errOut, tt.want)
				}
			}
			want := starting + ", so the coordinator's harness can't change; end it, then run this command again, then mh task run t1 (nothing was changed)\n"
			if code, _, errOut := run(t, "task", "roles", "t1", "--role", "coordinator.harness=agy"); code != ExitFailure || errOut != want {
				t.Errorf("another harness: exit %d, stderr %q, want %q", code, errOut, want)
			}

			startingPane(t, dir, false)
			if code, _, errOut := run(t, "task", verb, "t1"); code != ExitOK || errOut != idlePane {
				t.Errorf("nothing submitted: exit %d, stderr %q, want %q", code, errOut, idlePane)
			}
		})
	}
}

// Under the coordinator, its pane runs the harness. At the pane's shell, nothing does.
// Both have the environment that mh gives the pane, unless something unset it.
func TestTeardownInOwnPane(t *testing.T) {
	for _, verb := range []string{"archive", "delete"} {
		t.Run(verb, func(t *testing.T) {
			above := startHarness(t).Name
			dir := unseenTask(t)
			sock := testutil.Tmux(t)
			testutil.StubAgent(t, "agy")
			t.Setenv("MH_SET", "runner.tmux.socket="+sock)
			if code, _, errOut := run(t, "task", "run", "t1"); code != ExitOK {
				t.Fatalf("task run: %s", errOut)
			}
			t.Setenv("TMUX", "inside")
			t.Setenv("TMUX_PANE", tmuxOutput(t, sock, "display-message", "-p", "-t", "=home:t1.1", "#{pane_id}"))

			check := func(what string, wantCode int, wantErr string) {
				t.Helper()
				if code, _, errOut := run(t, "task", verb, "t1"); code != wantCode || errOut != wantErr {
					t.Errorf("%s: exit %d, stderr %q, want exit %d, %q", what, code, errOut, wantCode, wantErr)
				}
			}
			unseenCommand(t, above)
			check("in the coordinator, without its variables", ExitFailure, "mh: "+above+" is running in the coordinator's pane\nmh: nothing was changed; end "+above+", then run this command again\n")
			t.Setenv("MH_ROLE", "coordinator")
			t.Setenv("MH_TASK_DIR", dir)
			check("in the coordinator", ExitFailure, "mh: unseen, which runs this command, is the task's coordinator\nmh: nothing was changed; end unseen, then run this command again\n")
			unseenCommand(t, "unseen")
			check("at the shell", ExitOK, idlePane)
		})
	}
}

// A harness that reports its sessions has a record of any coordinator, so what
// else runs in the pane doesn't matter.
func TestTeardownBusyPaneWithSessions(t *testing.T) {
	for _, harness := range []string{"claude-code", "agy"} {
		for _, verb := range []string{"archive", "delete"} {
			t.Run(harness+" "+verb, func(t *testing.T) {
				_, tasks := taskSetup(t)
				sock := testutil.Tmux(t)
				testutil.StubClaude(t)
				log := testutil.StubAgent(t, "agy") // claude's log too
				t.Setenv("MH_SET", "runner.tmux.socket="+sock)
				if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--role", "coordinator.harness="+harness); code != ExitOK {
					t.Fatalf("task new: %s", errOut)
				}
				waitCalls(t, log, 1)
				agent := "=home:t1.1"
				waitShell(t, sock, agent)
				tmuxOutput(t, sock, "send-keys", "-t", agent, "sleep 1000", "Enter")
				waitCommand(t, sock, agent, "sleep")
				if code, _, errOut := run(t, "task", verb, "t1"); code != ExitOK || errOut != "" {
					t.Errorf("exit %d, stderr %q", code, errOut)
				}
				if _, err := os.Stat(filepath.Join(tasks, "t1")); !os.IsNotExist(err) {
					t.Errorf("the task folder is still there: %v", err)
				}
			})
		}
	}
}

// Without a pane to look at, mh says so once and goes on.
func TestTeardownWithoutPane(t *testing.T) {
	for _, tt := range []struct{ name, set string }{
		{"no window", "runner.kind=tmux"},
		{"terminal runner", "runner.kind=terminal"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := unseenTask(t)
			sock := testutil.Tmux(t)
			set := []string{"--set=" + tt.set, "--set=runner.tmux.socket=" + sock}
			sessiontest.Put(t, dir, "s", session.RoleExtra, sessiontest.Start(t, sessiontest.Sleep))
			code, out, errOut := run(t, append([]string{"task", "delete", "--stop", "t1"}, set...)...)
			if code != ExitOK || !strings.HasSuffix(out, "deleted "+dir+"\n") || errOut != cantTell {
				t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
			}
		})
	}
}

// A coordinator that runs mh itself is refused without a pane too, and so are its
// subagents. A shell with the same environment is the user's.
func TestOwnCoordinatorWithoutPane(t *testing.T) {
	const own = "unseen, which runs this command, is the task's coordinator"
	for _, tt := range []struct{ name, set string }{
		{"no window", "runner.kind=tmux"},
		{"terminal runner", "runner.kind=terminal"},
	} {
		for _, verb := range []string{"archive", "delete"} {
			t.Run(tt.name+" "+verb, func(t *testing.T) {
				above := startHarness(t).Name
				dir := unseenTask(t)
				t.Setenv("MH_SET", tt.set+";runner.tmux.socket="+testutil.Tmux(t))
				check := func(what string, wantCode int, wantErr string, args ...string) {
					t.Helper()
					if code, _, errOut := run(t, append([]string{"task"}, args...)...); code != wantCode || errOut != wantErr {
						t.Errorf("%s, %v: exit %d, stderr\n%swant\n%s", what, args, code, errOut, wantErr)
					}
				}
				t.Setenv("MH_ROLE", "coordinator")
				t.Setenv("MH_TASK_DIR", dir)

				unseenCommand(t, above)
				const again = "\nmh: nothing was changed; end unseen, then run this command again\n"
				check("the coordinator", ExitFailure, "mh: "+own+again, verb, "t1")
				check("the coordinator", ExitFailure, "mh: "+own+again, verb, "t1", "--force")
				check("the coordinator", ExitFailure, "mh: "+own+", and --stop can't end it"+again, verb, "t1", "--stop")
				change := []string{"roles", "t1", "--role", "coordinator.harness=claude-code"}
				check("the coordinator", ExitFailure, "mh: "+own+", so the coordinator's harness can't change; end it, then run this command again, then mh task run t1 (nothing was changed)\n", change...)

				t.Setenv("MH_TASK_DIR", filepath.Join(filepath.Dir(dir), "t2"))
				check("another task's coordinator", ExitOK, cantTell, change...)
				check("back again", ExitOK, "", "roles", "t1", "--role", "coordinator.harness=unseen")
				t.Setenv("MH_TASK_DIR", dir)
				unseenCommand(t, "unseen")
				check("a shell", ExitOK, cantTell, change...)
				check("back again", ExitOK, "", "roles", "t1", "--role", "coordinator.harness=unseen")
				check("a shell", ExitOK, cantTell, verb, "t1")
			})
		}
	}
}

// Where coordinators have session records, the environment says nothing.
func TestOwnCoordinatorWithSessions(t *testing.T) {
	for harness, other := range map[string]string{"claude-code": "fx", "agy": "claude-code"} {
		for _, args := range [][]string{{"archive", "t1"}, {"delete", "t1"}, {"roles", "t1", "--role", "coordinator.harness=" + other}} {
			t.Run(harness+" "+args[0], func(t *testing.T) {
				_, tasks := taskSetup(t)
				t.Setenv("MH_SET", "runner.kind=terminal")
				if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run", "--role", "coordinator.harness="+harness); code != ExitOK {
					t.Fatalf("task new: %s", errOut)
				}
				t.Setenv("MH_ROLE", "coordinator")
				t.Setenv("MH_TASK_DIR", filepath.Join(tasks, "t1"))
				p := startHarness(t)
				p.Name = config.InteractiveCommand(harness)
				setHarness(t, p)
				if code, _, errOut := run(t, append([]string{"task"}, args...)...); code != ExitOK || errOut != "" {
					t.Errorf("exit %d, stderr %q", code, errOut)
				}
			})
		}
	}
}

// fxHooksTask is a task with a coordinator in an fx that has hooks, but no session on record.
func fxHooksTask(t *testing.T) (dir string) {
	t.Helper()
	_, tasks := taskSetup(t)
	testutil.StubAgent(t, "fx")
	t.Setenv("STUB_FX_HOOKS", "on")
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run", "--role", "coordinator.harness=fx", "--role", "builder.model=", "--role", "explorer.model="); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	return filepath.Join(tasks, "t1")
}

// With hooks, what mh says is about the coordinators that they record. But one can have
// started before, so mh still recognizes it when it runs a command itself.
func TestFxHooksWithoutRecord(t *testing.T) {
	dir := fxHooksTask(t)
	t.Setenv("MH_SET", "runner.kind=terminal")
	check := func(wantCode int, wantOut, wantErr string, args ...string) {
		t.Helper()
		if code, out, errOut := run(t, args...); code != wantCode || !strings.Contains(out, wantOut) || errOut != wantErr {
			t.Errorf("%q: exit %d, stdout\n%s\nstderr %q; want %q and %q", args, code, out, errOut, wantOut, wantErr)
		}
	}
	check(ExitOK, "stopped: never started", "", "task", "list")
	check(ExitOK, "no running session of t1 on record\n", "", "task", "stop", "t1")
	check(ExitOK, "\nchanges to other roles apply from their next run\n", "", "task", "roles", "t1", "--role", "builder.model=a/b")

	t.Setenv("MH_ROLE", "coordinator")
	t.Setenv("MH_TASK_DIR", dir)
	p := startHarness(t)
	p.Name = "fx"
	setHarness(t, p)
	const own = "fx, which runs this command, is the task's coordinator"
	for _, verb := range []string{"archive", "delete"} {
		check(ExitFailure, "", "mh: "+own+"\nmh: nothing was changed; end fx, then run this command again\n", "task", verb, "t1")
	}
	check(ExitFailure, "", "mh: "+own+", so the coordinator's harness can't change; end it, then run this command again, then mh task run t1 (nothing was changed)\n",
		"task", "roles", "t1", "--role", "coordinator.harness=agy")
	check(ExitOK, "\n"+session.RolesNotice+"\n", "", "task", "roles", "t1", "--role", "builder.model=a/c")

	const unchecked, checked = "Nothing checks `progress.md` for you", "- **Front matter check.** mh checks the front matter"
	check(ExitOK, unchecked, "mh: note: trusted mh's hooks for fx in t1\n", "role", "coordinator", "--task", "t1")
	putCoordinator(t, dir, "f-1", config.HarnessFx, "", 0, p)
	check(ExitOK, checked, "", "role", "coordinator", "--task", "t1")
	if _, out, _ := run(t, "role", "coordinator", "--task", "t1"); strings.Contains(out, unchecked) {
		t.Error("a recorded session is told that nothing checks progress.md")
	}

	// Loading the instructions again leaves nothing to remind of, but loading a phase does.
	reload := func(want bool, args ...string) {
		t.Helper()
		err := session.Update(dir, "f-1", func(r *session.Record, _ bool) (bool, error) { r.Reload = true; return true, nil })
		if err != nil {
			t.Fatal(err)
		}
		check(ExitOK, "", "", append([]string{"role", "coordinator", "--task", "t1"}, args...)...)
		if r, err := session.Load(dir, "f-1"); err != nil || r.Reload != want {
			t.Errorf("%q: %+v, %v; want Reload %v", args, r, err, want)
		}
	}
	reload(true, "--phase", "design")
	reload(false)
}

// If the user has to trust the task's folder, fx runs a coordinator there without mh's
// hooks. So mh can't see one, whatever holds in other folders.
func TestFxHooksUntrusted(t *testing.T) {
	dir := fxHooksTask(t)
	setTerminal(t, true)
	execs := countExecs(t)
	t.Setenv("MH_SET", "runner.kind=terminal")
	writeTestFile(t, filepath.Join(dir, ".mcp.json"), "{}")
	const hidden = "mh: note: fx doesn't report its sessions to mh, "
	noted := func(want string, args ...string) (out string) {
		t.Helper()
		code, out, errOut := run(t, args...)
		if code != ExitOK || !strings.Contains(errOut, want) {
			t.Errorf("%q: exit %d, stderr %q, want %q", args, code, errOut, want)
		}
		return out
	}
	noted("until you run fx hook trust in ", "task", "run", "t1")
	noted(hidden+"and t1 has no open coordinator pane to look at, so mh can't tell whether its coordinator is already running\n", "task", "run", "t1")
	if *execs != 2 {
		t.Errorf("%d launches", *execs)
	}
	if out := noted("", "task", "list"); !strings.Contains(out, "unknown (hooks not trusted)") {
		t.Errorf("task list: %s", out)
	}
	if out := noted("", "task", "status", "t1"); !strings.Contains(out, "unknown: fx doesn't report its sessions to mh until you run fx hook trust in the task folder\n") {
		t.Errorf("task status: %s", out)
	}
	noted(hidden+"so mh can't end a coordinator that runs in it", "task", "stop", "t1")
	if out := noted("", "task", "roles", "t1", "--role", "builder.model=a/b"); !strings.Contains(out, "; fx doesn't report its sessions to mh, so if the coordinator is running, tell it") {
		t.Errorf("task roles: %s", out)
	}
	noted(hidden+"and t1 has no open coordinator pane to look at, so mh can't tell whether its coordinator is still running\n", "task", "archive", "t1")
}

// A hook file of the user's own without mh's hooks hides a coordinator as well.
func TestFxHooksMissing(t *testing.T) {
	dir := fxHooksTask(t)
	setTerminal(t, true)
	countExecs(t)
	t.Setenv("MH_SET", "runner.kind=terminal")
	check := func(wantOut, wantErr string, args ...string) {
		t.Helper()
		if code, out, errOut := run(t, args...); code != ExitOK || !strings.Contains(out, wantOut) || !strings.Contains(errOut, wantErr) {
			t.Errorf("%q: exit %d, stdout\n%s\nstderr %q; want %q and %q", args, code, out, errOut, wantOut, wantErr)
		}
	}
	check("stopped: never started", "", "task", "list")
	writeTestFile(t, filepath.Join(dir, ".fx", "hooks.json"), `{"hooks": {
  "Stop": [{"hooks": [{"type": "command", "command": "make lint"}]}]
}}`)
	const hidden = "mh: note: fx doesn't report its sessions to mh, "
	check("", "it lacks some of mh's hooks", "task", "run", "t1")
	check("", hidden+"and t1 has no open coordinator pane to look at, so mh can't tell whether its coordinator is already running\n", "task", "run", "t1")
	check("unknown (no hooks)", "", "task", "list")
	check("unknown: fx doesn't report its sessions to mh\n", "", "task", "status", "t1")
	check("", hidden+"so mh can't end a coordinator that runs in it", "task", "stop", "t1")
}

// fx isn't asked about a task whose coordinator mh knows.
func TestFxNotAskedWithRecord(t *testing.T) {
	dir := fxHooksTask(t)
	t.Setenv("MH_SET", "runner.kind=terminal")
	asked := os.Getenv("STUB_LOG") + ".hooks"
	pid := sessiontest.Start(t, sessiontest.Sleep)
	p, err := procx.Get(pid)
	if err != nil {
		t.Fatal(err)
	}
	putCoordinator(t, dir, "f-1", config.HarnessFx, "", 0, p)
	for _, args := range [][]string{{"list"}, {"status", "t1"}, {"roles", "t1", "--role", "builder.model=a/b"}, {"stop", "t1"}} {
		if code, _, errOut := run(t, append([]string{"task"}, args...)...); code != ExitOK || errOut != "" {
			t.Errorf("%q: exit %d, stderr %q", args, code, errOut)
		}
	}
	if b, err := os.ReadFile(asked); !os.IsNotExist(err) {
		t.Errorf("fx was asked: %s, %v", b, err)
	}
	if code, _, errOut := run(t, "task", "list"); code != ExitOK || errOut != "" {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	if b, err := os.ReadFile(asked); err != nil || string(b) != dir+": hook list --json\n" {
		t.Errorf("without a live record, fx was asked: %q, %v", b, err)
	}
}

// Whether fx has hooks is the same for every task, so one answer without them is enough.
// With them, each folder has its own trust.
func TestFxAskedOnceWithoutHooks(t *testing.T) {
	for mode, calls := range map[string]int{"": 1, "off": 1, "on": 2} {
		dir := fxHooksTask(t)
		if code, _, errOut := run(t, "task", "new", "t2", "--repos", "app", "--no-run", "--role", "coordinator.harness=fx"); code != ExitOK {
			t.Fatalf("task new: %s", errOut)
		}
		t.Setenv("STUB_FX_HOOKS", mode)
		code, out, errOut := run(t, "task", "list")
		want := "unknown (no hooks)"
		if mode == "on" {
			want = "stopped: never started"
		}
		if code != ExitOK || errOut != "" || strings.Count(out, want) != 2 {
			t.Errorf("%q: exit %d, stdout\n%s\nstderr %q; want %q twice", mode, code, out, errOut, want)
		}
		b, err := os.ReadFile(os.Getenv("STUB_LOG") + ".hooks")
		if err != nil || strings.Count(string(b), ": hook list --json\n") != calls || !strings.HasPrefix(string(b), dir+": ") {
			t.Errorf("%q: fx was asked %q, %v; want %d calls", mode, b, err, calls)
		}
	}
}

// A coordinator from before the hooks can run in the pane until a record shows otherwise.
func TestTeardownBusyPaneWithFxHooks(t *testing.T) {
	dir := fxHooksTask(t)
	sock := testutil.Tmux(t)
	t.Setenv("MH_SET", "runner.tmux.socket="+sock)
	if code, _, errOut := run(t, "task", "run", "t1"); code != ExitOK || strings.Contains(errOut, "can't tell") {
		t.Fatalf("task run: exit %d, %s", code, errOut)
	}
	agent := "=home:t1.1"
	waitShell(t, sock, agent)
	tmuxOutput(t, sock, "send-keys", "-t", agent, "sleep 1000", "Enter")
	waitCommand(t, sock, agent, "sleep")
	const busy = "mh: sleep is running in the coordinator's pane\nmh: nothing was changed; end sleep, then run this command again\n"
	for _, verb := range []string{"archive", "delete"} {
		if code, _, errOut := run(t, "task", verb, "t1"); code != ExitFailure || errOut != busy {
			t.Errorf("%s: exit %d, stderr %q, want %q", verb, code, errOut, busy)
		}
	}
	pid, _ := testutil.Sleeper(t)
	p, err := procx.Get(pid)
	if err != nil {
		t.Fatal(err)
	}
	putCoordinator(t, dir, "f-1", config.HarnessFx, "", 0, p)
	if code, _, errOut := run(t, "task", "archive", "t1"); code != ExitFailure || strings.Contains(errOut, "sleep is running") || !strings.Contains(errOut, "; use --stop to end it\n") {
		t.Errorf("with a record: exit %d, stderr %q", code, errOut)
	}
	if err := os.Remove(filepath.Join(dir, ".mh", "sessions", "f-1.toml")); err != nil {
		t.Fatal(err)
	}
	tmuxOutput(t, sock, "send-keys", "-t", agent, "C-c")
	waitShell(t, sock, agent)
	if code, _, errOut := run(t, "task", "archive", "t1"); code != ExitOK || errOut != "" {
		t.Errorf("idle pane: exit %d, stderr %q", code, errOut)
	}
}
