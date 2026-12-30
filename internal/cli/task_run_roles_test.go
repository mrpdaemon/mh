package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const quickProfile = "[profiles.quick.roles.coordinator]\nmodel = \"sonnet\"\n[profiles.quick.roles.reviewer]\neffort = \"low\"\n"

// addConfig appends to the config file.
func addConfig(t *testing.T, text string) {
	t.Helper()
	path := os.Getenv("MH_CONFIG")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, path, string(b)+text)
}

// runRoles runs mh task run on task t1 with role flags, and checks what becomes of
// the task's record.
type runRoles struct {
	t   *testing.T
	dir string
	set []string // for every call
}

func (r *runRoles) recorded() (taskTOML []byte, changes int) {
	r.t.Helper()
	b, err := os.ReadFile(filepath.Join(r.dir, ".mh", "task.toml"))
	if err != nil {
		r.t.Fatal(err)
	}
	read, err := events.Read(r.dir, 0)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, e := range read.Events {
		if e.Type == events.RolesChanged {
			changes++
		}
	}
	return b, changes
}

func (r *runRoles) run(args ...string) (code int, out, errOut string) {
	r.t.Helper()
	return run(r.t, slices.Concat([]string{"task", "run", "t1"}, r.set, args)...)
}

// refused expects exit 1 with errOut containing want, and nothing recorded or printed.
func (r *runRoles) refused(want string, args ...string) (errOut string) {
	r.t.Helper()
	before, changes := r.recorded()
	code, out, errOut := r.run(args...)
	if code != ExitFailure || out != "" || !strings.Contains(errOut, want) || strings.Contains(errOut, "were changed") {
		r.t.Errorf("%q: exit %d, stdout %q, stderr %q, want %q", args, code, out, errOut, want)
	}
	if after, n := r.recorded(); !bytes.Equal(before, after) || n != changes {
		r.t.Errorf("%q: %d new events, and task.toml is\n%s\nwant\n%s", args, n-changes, after, before)
	}
	return errOut
}

// saved expects wantCode, and roles in task.toml that contain each of want.
func (r *runRoles) saved(wantCode int, want []string, args ...string) (out, errOut string) {
	r.t.Helper()
	_, changes := r.recorded()
	code, out, errOut := r.run(args...)
	if code != wantCode {
		r.t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, out, errOut)
	}
	after, n := r.recorded()
	if n != changes+1 {
		r.t.Errorf("%q: logged %d changes", args, n-changes)
	}
	for _, w := range want {
		if !strings.Contains(string(after), w) {
			r.t.Errorf("%q: no %q in task.toml:\n%s", args, w, after)
		}
	}
	return out, errOut
}

func TestRunRolesStopped(t *testing.T) {
	r := &runRoles{t: t, dir: rolesTask(t)}
	addConfig(t, quickProfile)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	r.set = []string{"--set=runner.tmux.socket=" + sock}
	const started = "coordinator started in tmux session home, window t1\n"
	launched := func(n int, out, model, effort string) {
		t.Helper()
		if !strings.Contains(out, started) || strings.Contains(out, "the next time it starts") {
			t.Errorf("launch %d: stdout %q", n, out)
		}
		calls := strings.Split(waitCalls(t, log, n), "ARGS ")
		if want := "[--model] [" + model + "] [--effort] [" + effort + "] "; !strings.HasPrefix(calls[len(calls)-1], want) {
			t.Errorf("launch %d: %q, want %q", n, calls[len(calls)-1], want)
		}
		waitShell(t, sock, "=home:t1.1")
	}

	out, _ := r.saved(ExitOK, []string{`model = "haiku"`}, "--role", "coordinator.model=haiku")
	if want := "coordinator: claude-code, model opus (alias strongest), effort high -> claude-code, model haiku, effort high\n" + started; !strings.HasPrefix(out, want) {
		t.Errorf("--role: stdout %q, want %q", out, want)
	}
	launched(1, out, "haiku", "high")

	out, _ = r.saved(ExitOK, []string{`profile = "quick"`, `model = "sonnet"`}, "--profile", "quick")
	if !strings.Contains(out, "\nchanges to other roles apply from their next run\n"+started) {
		t.Errorf("--profile: stdout %q", out)
	}
	launched(2, out, "sonnet", "high")

	// --profile goes first, whatever the order.
	both := []string{"--role", "coordinator.effort=low", "--role", "builder.model=haiku", "--profile", "quick"}
	out, _ = r.saved(ExitOK, []string{`profile = "quick"`, `model = "sonnet"`, `model = "haiku"`}, both...)
	launched(3, out, "sonnet", "low")

	before, changes := r.recorded()
	code, out, errOut := r.run(both...)
	if after, n := r.recorded(); code != ExitOK || !strings.HasPrefix(out, "roles: nothing to change\n"+started) || !bytes.Equal(before, after) || n != changes {
		t.Errorf("nothing new: exit %d, stdout %q, stderr %q, %d events", code, out, errOut, n-changes)
	}
	launched(4, out, "sonnet", "low")

	out, _ = r.saved(ExitOK, nil, "--role", "explorer.effort=")
	if !strings.HasPrefix(out, "recorded, but every role runs as before\n"+started) {
		t.Errorf("no visible change: stdout %q", out)
	}
	launched(5, out, "sonnet", "low")

	out, _ = r.saved(ExitOK, []string{`model = "haiku"`, `effort = "max"`}, "--role", "coordinator.effort=max", "--coordinator", "claude-code,haiku,high")
	if want := "coordinator: claude-code, model sonnet, effort low -> claude-code, model haiku, effort max\n" + started; !strings.HasPrefix(out, want) {
		t.Errorf("--coordinator: stdout %q, want %q", out, want)
	}
	launched(6, out, "haiku", "max")

	if code, out, _ := run(t, "__complete", "task", "run", "t1", "--profile", ""); code != ExitOK || !strings.HasPrefix(out, "agy\nquick\n") {
		t.Errorf("--profile completion: %q", out)
	}
}

func TestRunRolesOtherHarness(t *testing.T) {
	r := &runRoles{t: t, dir: rolesTask(t)}
	registerStub(t, stubHarness{})
	addConfig(t, "[profiles.stub.roles.coordinator]\nharness = \"stub\"\nmodel = \"big\"\n")
	sock := testutil.Tmux(t)
	testutil.StubClaude(t)
	log := testutil.StubAgent(t, "stub") // claude's log too
	r.set = []string{"--set=runner.tmux.socket=" + sock}
	if code, _, errOut := r.run(); code != ExitOK {
		t.Fatalf("task run: %s", errOut)
	}
	first := waitCalls(t, log, 1)
	waitShell(t, sock, "=home:t1.1")
	if _, err := os.Stat(filepath.Join(r.dir, ".claude", "settings.json")); err != nil {
		t.Fatal(err)
	}

	out, _ := r.saved(ExitOK, []string{`profile = "stub"`, `harness = "stub"`}, "--profile", "stub")
	if !strings.HasPrefix(out, "coordinator: claude-code, ") || !strings.Contains(out, "coordinator started in tmux session home, window t1\n") {
		t.Errorf("stdout %q", out)
	}
	if got, want := waitCalls(t, log, 2), first+"ARGS [--model] [big] [start ]\n"; !strings.HasPrefix(got, want) {
		t.Errorf("launch log %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(r.dir, ".claude")); !os.IsNotExist(err) {
		t.Errorf("the old harness's files are still there: %v", err)
	}
}

func TestRunRolesRunning(t *testing.T) {
	r := &runRoles{t: t, dir: rolesTask(t)}
	addConfig(t, quickProfile)
	sock := testutil.Tmux(t)
	testutil.StubClaude(t)
	r.set = []string{"--set=runner.tmux.socket=" + sock}
	pid, _ := testutil.Sleeper(t)
	pane := tmuxOutput(t, sock, "new-session", "-d", "-s", "other", "-n", "mine", "-P", "-F", "#{pane_id}")
	tmuxOutput(t, sock, "new-window", "-t", "=other:", "-n", "front")
	recordCoordinator(t, r.dir, pid, pane)
	focused := func(what, out, want string) {
		t.Helper()
		want += fmt.Sprintf("coordinator already running in tmux session other (process %d)\n", pid)
		if !strings.Contains(out, want) {
			t.Errorf("%s: stdout %q, want %q", what, out, want)
		}
		if got := tmuxOutput(t, sock, "display-message", "-p", "-t", "=other:", "#{window_name}"); got != "mine" {
			t.Errorf("%s: window %s is selected", what, got)
		}
		tmuxOutput(t, sock, "select-window", "-t", "=other:front")
	}
	marked := func() bool {
		t.Helper()
		rec, err := session.Load(r.dir, "coord")
		if err != nil {
			t.Fatal(err)
		}
		return rec.RolesChanged
	}

	// --continue has no effect here, so it doesn't matter that there's no conversation.
	out, _ := r.saved(ExitOK, []string{`model = "haiku"`}, "--continue", "--role", "coordinator.model=haiku")
	const nextStart = "\nthe coordinator's change applies the next time it starts: mh task run t1\n"
	focused("the coordinator's model", out, nextStart)
	if marked() {
		t.Error("the coordinator is marked for its own model")
	}
	out, _ = r.saved(ExitOK, []string{`model = "haiku"`}, "--role", "builder.model=haiku")
	const told = "changes to other roles apply from their next run; the running coordinator is told to load its instructions again, at its next prompt or when its turn ends\n"
	focused("another role", out, "\n"+told)
	if !marked() || strings.Contains(out, "the next time it starts") {
		t.Errorf("another role: marked %v, stdout %q", marked(), out)
	}
	out, _ = r.saved(ExitOK, []string{`model = "haiku"`, `effort = "low"`}, "--coordinator", ",,low")
	focused("the coordinator's own flag", out, nextStart)
	// The profile names no harness for the coordinator, so it can apply now.
	for _, tt := range []struct{ args, want []string }{
		{[]string{"--profile", "quick"}, []string{`profile = "quick"`, `model = "sonnet"`}},
		{[]string{"--profile", "quick", "--role", "builder.model=haiku", "--role", "coordinator.effort=low"}, []string{`profile = "quick"`, `model = "sonnet"`, `model = "haiku"`}},
	} {
		if err := clearRolesChanged(r.dir, "coord"); err != nil {
			t.Fatal(err)
		}
		out, _ := r.saved(ExitOK, tt.want, tt.args...)
		focused(strings.Join(tt.args, " "), out, nextStart+told)
		if !marked() {
			t.Errorf("%q: the coordinator isn't marked", tt.args)
		}
	}

	running := fmt.Sprintf("mh: the coordinator of t1 is running in claude-code (process %d), so its harness can't change; run mh task stop t1, then this command again (nothing was changed)\n", pid)
	for _, args := range [][]string{{"--role", "coordinator.harness=agy"}, {"--coordinator", "agy"}, {"--profile", "agy"}, {"--profile", "agy", "--here"}, {"--profile", "agy", "--set=runner.kind=terminal"}} {
		if errOut := r.refused(running, args...); errOut != running {
			t.Errorf("%q: stderr %q", args, errOut)
		}
	}
	setTerminal(t, true)
	r.refused("is already running in tmux session other", "--here", "--role", "builder.model=opus")

	recordCoordinator(t, r.dir, pid, "%99")
	elsewhere := fmt.Sprintf("mh: the coordinator of t1 is already running outside tmux windows mh can see (process %d); mh task stop t1 ends it\n", pid)
	if errOut := r.refused(elsewhere, "--role", "builder.model=opus"); errOut != elsewhere {
		t.Errorf("outside tmux: stderr %q", errOut)
	}
}

func TestRunRolesRunAs(t *testing.T) {
	r := &runRoles{t: t, dir: rolesTask(t), set: []string{"--set=runner.kind=terminal"}}
	addConfig(t, "[profiles.process.roles.builder]\nrun_as = \"process\"\n")
	testutil.StubClaude(t)
	execs := countExecs(t)
	setTerminal(t, true)
	r.saved(ExitOK, []string{`profile = "process"`, `run_as = "process"`}, "--profile", "process")
	r.saved(ExitOK, []string{"[roles.explorer]\nrun_as = \"process\""}, "--role", "explorer.run_as=process")
	definition := filepath.Join(r.dir, ".claude", "agents", "mh-reviewer.md")
	if _, err := os.Stat(definition); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a definition for a reviewer in another harness: %v", err)
	}
	r.saved(ExitOK, []string{"[roles.reviewer]\nharness = \"\""}, "--role", "reviewer.harness=")
	if _, err := os.Stat(definition); err != nil {
		t.Errorf("a reviewer in the coordinator's harness: %v", err)
	}
	if *execs != 3 {
		t.Errorf("%d launches", *execs)
	}
	const suffix = " (nothing was changed)\n"
	for _, tt := range []struct {
		want string
		args []string
	}{
		{"roles.builder.run_as", []string{"--role", "builder.harness=agy", "--role", "builder.run_as=subagent"}},
		{"for another model, set roles.reviewer.run_as", []string{"--role", "reviewer.model=opus[1m]"}},
		{`no profile named "nope"`, []string{"--profile", "nope"}},
		{`no harness named "gone"`, []string{"--role", "reviewer.harness=gone"}},
	} {
		if errOut := r.refused(tt.want, tt.args...); !strings.HasSuffix(errOut, suffix) {
			t.Errorf("%q: stderr %q", tt.args, errOut)
		}
	}
	if *execs != 3 {
		t.Errorf("%d launches after the refusals", *execs)
	}
}

func TestRunRolesNoTerminal(t *testing.T) {
	r := &runRoles{t: t, dir: rolesTask(t)}
	addConfig(t, quickProfile)
	execs := countExecs(t)
	setTerminal(t, false)
	for _, tt := range []struct {
		command string
		args    []string
	}{
		{"mh task run --profile quick t1", []string{"--profile", "quick", "--set=runner.kind=terminal"}},
		{"mh task run --here --role 'builder.model=haiku' t1", []string{"--role", "builder.model=haiku", "--here"}},
		{"mh task run --continue --here --profile agy --role 'reviewer.model=big model' --role 'builder.effort=low' --role 'reviewer.harness=claude-code' t1",
			[]string{"--role", "reviewer.model=big model", "--profile", "agy", "--role", "builder.effort=low", "--here", "--continue", "--role", "reviewer.harness=claude-code"}},
		{"mh task run --here --coordinator ,,low --builder 'agy,big model' --role 'coordinator.effort=max' t1",
			[]string{"--role", "coordinator.effort=max", "--builder", "claude-code", "--builder", "agy,big model", "--here", "--coordinator", ",,low"}},
	} {
		before := testutil.Tree(t, r.dir)
		want := "mh: not started: there's no terminal here. In a terminal, run:\n  " + tt.command + "\n"
		if errOut := r.refused(want, tt.args...); errOut != want {
			t.Errorf("%q: stderr %q, want %q", tt.args, errOut, want)
		}
		if !maps.Equal(before, testutil.Tree(t, r.dir)) {
			t.Errorf("%q changed the task folder", tt.args)
		}
	}
	if *execs != 0 {
		t.Errorf("%d launches", *execs)
	}
}

func TestRunRolesTerminalLive(t *testing.T) {
	r := &runRoles{t: t, dir: rolesTask(t)}
	testutil.StubClaude(t)
	pid, _ := testutil.Sleeper(t)
	withoutTmux(t)
	execs := countExecs(t)
	recordCoordinator(t, r.dir, pid, "")
	refusal := fmt.Sprintf("mh: the coordinator of t1 is already running (process %d); mh task stop t1 ends it", pid)
	for _, terminal := range []bool{true, false} {
		setTerminal(t, terminal)
		for flag, want := range map[string]string{
			"--set=runner.kind=terminal": refusal + ", and mh task roles t1 changes the task's roles while it runs\n",
			"--here":                     refusal + "\n",
		} {
			if errOut := r.refused(want, flag, "--role", "builder.model=haiku"); errOut != want {
				t.Errorf("terminal %v, %s: stderr %q, want %q", terminal, flag, errOut, want)
			}
		}
	}
	if *execs != 0 {
		t.Errorf("%d launches", *execs)
	}
}

// TestRunRolesPane checks what a program in the coordinator's pane, or an unknown
// pane, means for a change.
func TestRunRolesPane(t *testing.T) {
	r := &runRoles{t: t, dir: rolesTask(t)}
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	execs := countExecs(t)
	setTerminal(t, true)
	r.set = []string{"--set=runner.tmux.socket=" + sock}
	if code, _, errOut := r.run(); code != ExitOK {
		t.Fatalf("task run: %s", errOut)
	}
	waitCalls(t, log, 1)
	agent := "=home:t1.1"
	waitShell(t, sock, agent)
	r.refused("nothing to continue: ", "--continue", "--role", "builder.model=haiku")

	tmuxOutput(t, sock, "send-keys", "-t", agent, "sleep 1000", "Enter")
	waitCommand(t, sock, agent, "sleep")
	busy := "mh: sleep is running in the coordinator's pane, so the coordinator's harness can't change; end it, then run this command again (nothing was changed)\n"
	if errOut := r.refused(busy, "--profile", "agy"); errOut != busy {
		t.Errorf("another harness: stderr %q", errOut)
	}
	r.refused("nothing was started: sleep is running in the coordinator's pane", "--here", "--role", "builder.model=haiku")
	notStarted := func(why, role, model string, flags ...string) {
		t.Helper()
		out, errOut := r.saved(ExitOK, []string{`model = "` + model + `"`}, append(flags, "--role", role+".model="+model)...)
		if waits := strings.Contains(out, "\nthe coordinator's change applies the next time it starts: mh task run t1\n"); waits != (role == "coordinator") {
			t.Errorf("%s, %s: stdout %q", why, role, out)
		}
		if !strings.Contains(out, "\ncoordinator window already open in tmux session home; nothing was started: "+why) || errOut != "" {
			t.Errorf("%s: stdout %q, stderr %q", why, out, errOut)
		}
	}
	notStarted("sleep is running", "builder", "haiku")
	notStarted("sleep is running", "coordinator", "haiku")
	// As without the role flags, --continue doesn't matter if nothing starts.
	notStarted("sleep is running", "builder", "sonnet", "--continue")

	t.Run("own pane", func(t *testing.T) {
		r := &runRoles{t: t, dir: r.dir, set: r.set}
		t.Setenv("TMUX", "inside")
		t.Setenv("TMUX_PANE", tmuxOutput(t, sock, "display-message", "-p", "-t", agent, "#{pane_id}"))
		r.refused("nothing to continue: ", "--continue", "--role", "builder.model=opus")
		r.saved(ExitOK, []string{`model = "opus"`}, "--role", "builder.model=opus")
		if *execs != 1 {
			t.Errorf("%d launches", *execs)
		}
		setTerminal(t, false)
		out, _ := r.saved(ExitOK, []string{`model = "haiku"`}, "--continue", "--role", "builder.model=haiku")
		if !strings.Contains(out, "nothing was started: mh itself runs in the coordinator's pane, without a terminal") || *execs != 1 {
			t.Errorf("without a terminal: stdout %q, %d launches", out, *execs)
		}
	})

	if err := os.Remove(filepath.Join(r.dir, ".mh", "runner.toml")); err != nil {
		t.Fatal(err)
	}
	notStarted("mh doesn't know which pane", "builder", "sonnet", "--continue")
	notStarted("mh doesn't know which pane", "coordinator", "sonnet")
	if got := waitCalls(t, log, 1); strings.Count(got, "ENV ") != 1 {
		t.Errorf("launch log %q", got)
	}
}

func TestRunRolesTmuxFails(t *testing.T) {
	r := &runRoles{t: t, dir: rolesTask(t)}
	// The tests' tmux fails without a private socket.
	r.refused("mh: tmux runner: ", "--role", "builder.model=haiku")
	testutil.StubClaude(t)
	withoutTmux(t)
	r.refused("mh: tmux runner: ", "--role", "builder.model=haiku")
}

func TestRunRolesContinue(t *testing.T) {
	r := &runRoles{t: t, dir: rolesTask(t), set: []string{"--set=runner.kind=terminal"}}
	testutil.StubClaude(t)
	var argv []string
	terminalExec = func(_, _ string, a, _ []string) error {
		argv = a
		return nil
	}
	t.Cleanup(func() { terminalExec = nil })
	setTerminal(t, true)
	r.refused("nothing to continue: ", "--continue", "--role", "coordinator.model=sonnet")

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(home, ".claude", "projects", task.ClaudeSlug(r.dir), "coord.jsonl"), claudeConversation)
	pid, stop := testutil.Sleeper(t)
	recordCoordinator(t, r.dir, pid, "")
	stop()
	r.refused("mh has no record of an earlier agy conversation", "--continue", "--profile", "agy")
	if argv != nil {
		t.Errorf("launched %q", argv)
	}
	r.saved(ExitOK, []string{`model = "sonnet"`}, "--continue", "--role", "coordinator.model=sonnet")
	if len(argv) < 3 || !slices.Equal(argv[1:3], []string{"--model", "sonnet"}) || !slices.Equal(argv[len(argv)-2:], []string{"--resume", "coord"}) {
		t.Errorf("launched %q", argv)
	}
}

// TestRunRolesNotInstalled changes to a harness whose program isn't on PATH.
func TestRunRolesNotInstalled(t *testing.T) {
	r := &runRoles{t: t, dir: rolesTask(t)}
	registerStub(t, stubHarness{})
	addConfig(t, "[profiles.stub.roles.coordinator]\nharness = \"stub\"\n")
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	execs := countExecs(t)
	setTerminal(t, true)
	r.set = []string{"--set=runner.tmux.socket=" + sock}
	if code, _, errOut := r.run(); code != ExitOK {
		t.Fatalf("task run: %s", errOut)
	}
	waitCalls(t, log, 1)
	agent := "=home:t1.1"
	waitShell(t, sock, agent)
	if _, err := os.Stat(filepath.Join(r.dir, ".claude", "settings.json")); err != nil {
		t.Fatal(err)
	}

	const missing = "mh: terminal runner: exec: \"stub\": executable file not found in $PATH (nothing was changed)\n"
	refused := func(t *testing.T, want string, args ...string) {
		t.Helper()
		r := &runRoles{t: t, dir: r.dir, set: r.set}
		before := testutil.Tree(t, r.dir)
		if errOut := r.refused(want, args...); errOut != want {
			t.Errorf("%q: stderr %q", args, errOut)
		}
		if !maps.Equal(before, testutil.Tree(t, r.dir)) {
			t.Errorf("%q changed the task folder", args)
		}
	}
	refused(t, missing, "--set=runner.kind=terminal", "--profile", "stub")
	refused(t, missing, "--here", "--profile", "stub")
	refused(t, missing, "--here", "--continue", "--role", "coordinator.harness=stub")
	t.Run("own pane", func(t *testing.T) {
		t.Setenv("TMUX", "inside")
		t.Setenv("TMUX_PANE", tmuxOutput(t, sock, "display-message", "-p", "-t", agent, "#{pane_id}"))
		refused(t, missing, "--profile", "stub")
		setHarness(t, procx.Proc{PID: os.Getpid(), Name: "claude"})
		refused(t, "mh: claude is running in the coordinator's pane, so the coordinator's harness can't change; end it, then run this command again (nothing was changed)\n", "--profile", "stub")
	})
	if *execs != 0 {
		t.Errorf("%d launches", *execs)
	}

	// In another pane, only the shell there notices.
	out, _ := r.saved(ExitOK, []string{`profile = "stub"`}, "--profile", "stub")
	if !strings.Contains(out, "coordinator started in tmux session home, window t1\n") {
		t.Errorf("another pane: stdout %q", out)
	}
}

// TestRunRolesLaunchFails checks launches that mh can't tell beforehand will fail.
func TestRunRolesLaunchFails(t *testing.T) {
	e, tasks := taskSetup(t)
	stubServices(t, e)
	testutil.StubClaude(t)
	execs := countExecs(t)
	setTerminal(t, true)
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	addConfig(t, "[models.local]\nid = \"haiku\"\nneeds = [\"broken\"]\n")
	r := &runRoles{t: t, dir: filepath.Join(tasks, "t1")}
	_, errOut := r.saved(ExitFailure, []string{`model = "local"`}, "--here", "--role", "coordinator.model=local")
	if want := "\n  no such model\nthe roles of t1 were changed\nthe coordinator of t1 wasn't started; to try again: mh task run --here t1\n"; !strings.HasSuffix(errOut, want) || *execs != 0 {
		t.Errorf("a service: stderr %q, %d launches, want %q", errOut, *execs, want)
	}
	// The roles are recorded now, so they aren't changed again.
	code, out, errOut := r.run("--role", "coordinator.model=local")
	if code != ExitFailure || out != "roles: nothing to change\n" || strings.Contains(errOut, "were changed") || !strings.HasSuffix(errOut, "to try again: mh task run t1\n") {
		t.Errorf("again: exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	// A file where the plugin's folder goes.
	if err := os.RemoveAll(filepath.Join(e.DataHome, "mh")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(e.DataHome, "mh"), "")
	if _, errOut = r.saved(ExitFailure, []string{`model = "haiku"`}, "--role", "coordinator.model=haiku"); !strings.HasSuffix(errOut, "\nthe roles of t1 were changed\n") {
		t.Errorf("Prepare: stderr %q", errOut)
	}
}

func TestRunRolesUsage(t *testing.T) {
	r := &runRoles{t: t, dir: rolesTask(t)}
	before, _ := r.recorded()
	for _, args := range [][]string{{"--profile", ""}, {"--profile", "", "--role", "builder.model=haiku"}, {"--role", "model=opus"}, {"--role", "builder.timeout=1h"}, {"--reviewer", ""}, {"--builder", "a,b,c,d"}} {
		if code, out, errOut := r.run(args...); code != ExitUsage || out != "" || !strings.Contains(errOut, args[0]) {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
	}
	if after, n := r.recorded(); !bytes.Equal(before, after) || n != 0 {
		t.Errorf("%d events, task.toml:\n%s", n, after)
	}
}

func TestRunRolesInProcess(t *testing.T) {
	r := &runRoles{t: t, dir: rolesTask(t), set: []string{"--set=runner.kind=terminal"}}
	testutil.StubClaude(t)
	execs := countExecs(t)
	setTerminal(t, true)
	for i, role := range []string{"builder", "explorer", "reviewer"} {
		t.Setenv("MH_ROLE", role)
		want := "mh: mh task run with --profile, --role or a per-role flag is refused for the " + role + " "
		r.refused(want, "--profile", "agy")
		// Before it checks the flags.
		r.refused(want, "--role", "nonsense")
		r.refused(want, "--reviewer", "")
		r.refused(want, "--reviewer", "agy,,low")
		if code, _, errOut := r.run(); code != ExitOK || *execs != i+1 {
			t.Errorf("%s, without the flags: exit %d, %d launches, stderr %q", role, code, *execs, errOut)
		}
	}
	t.Setenv("MH_ROLE", "coordinator")
	r.saved(ExitOK, []string{`model = "haiku"`}, "--role", "builder.model=haiku")
}

// The README's example has to work as written.
func TestRunRolesReadme(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(readme), "\n**Changing them and starting the task in one command.**")
	_, rest, _ := strings.Cut(section, "```toml\n")
	profile, rest, _ := strings.Cut(rest, "```\n")
	_, rest, _ = strings.Cut(rest, "```sh\nmh task run fix-login ")
	flags, _, ok := strings.Cut(rest, "\n```\n")
	if !ok {
		t.Fatal("the README has no example")
	}
	r := &runRoles{t: t, dir: rolesTask(t), set: []string{"--set=runner.kind=terminal"}}
	addConfig(t, profile)
	testutil.StubAgent(t, "agy")
	execs := countExecs(t)
	setTerminal(t, true)
	r.saved(ExitOK, []string{`profile = "local"`, `run_as = "process"`, `model = "pro"`}, strings.Fields(strings.ReplaceAll(flags, "<model>", "pro"))...)
	if *execs != 1 {
		t.Errorf("%d launches", *execs)
	}
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	f, err := task.Load(r.dir)
	if err != nil {
		t.Fatal(err)
	}
	merged, err := task.Config(context.Background(), l, r.dir, f)
	if err != nil {
		t.Fatal(err)
	}
	if h, mode := merged.Config.RoleHarness("builder"), merged.RunMode("builder"); merged.Config.Roles.Coordinator.Harness != "agy" || h != "claude-code" || mode.As != "process" {
		t.Errorf("the coordinator runs in %s, the builder in %s as %s", merged.Config.Roles.Coordinator.Harness, h, mode.As)
	}
}

func TestTaskRunCommand(t *testing.T) {
	flags := runFlags{cont: true, here: true, profile: "p", roleArgs: []string{"--reviewer", "agy,,low", "--role", "builder.model=a b"}}
	if got, want := taskRunCommand("t1", flags), "mh task run --continue --here --profile p --reviewer agy,,low --role 'builder.model=a b' t1"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
	if got, want := taskRunCommand("t1", flags.withoutRoles()), "mh task run --continue --here t1"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
}
