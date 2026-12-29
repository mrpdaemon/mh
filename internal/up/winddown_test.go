package up

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/runner/tmux"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func (f *fixture) windDown(names ...string) {
	f.Helper()
	for _, name := range names {
		if _, err := task.SetWindDown(filepath.Join(f.tasks, name), name, time.Now()); err != nil {
			f.Fatal(err)
		}
	}
}

// wantMarked checks which of the tasks are winding down.
func (f *fixture) wantMarked(what string, want ...string) {
	f.Helper()
	entries, err := task.List(f.tasks)
	if err != nil {
		f.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		if w, err := task.ReadWindDown(e.Dir); w != nil || err != nil {
			got = append(got, e.FullName())
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	f.equal(what+": marked tasks", got, want)
}

func (f *fixture) command(pane string) string {
	f.Helper()
	return f.tmux("display-message", "-p", "-t", pane, "#{pane_current_command}")
}

// ran waits until the stub claude has run n times for the task and its pane is free again.
func (f *fixture) ran(name string, n int) {
	f.Helper()
	f.wait("claude in "+name, func() bool { return strings.Count(f.read(f.log), "ENV coordinator "+name+"\n") == n })
	f.wait("the shell of "+name, func() bool { return procx.IsShell(f.command("=home:" + name + ".1")) })
}

func TestRunRestarts(t *testing.T) {
	f := newFixture(t)
	names := []string{"free", "unmarked", "closed", "busy", "live", "finished", "broken", "gone", "unknown", "hidden"}
	for i, name := range names {
		f.managed(name, fmt.Sprintf("%02d", i+1), config.HarnessClaudeCode)
	}
	f.write("tasks/finished/progress.md", doneFrontMatter)
	l := f.load("")
	f.up(l, Options{Resume: true})
	for _, name := range names {
		if name != "finished" {
			f.ran(name, 1)
		}
	}
	f.tmux("kill-pane", "-t", "=home:closed.1")
	f.tmux("kill-window", "-t", "=home:gone")
	for _, name := range []string{"busy", "hidden"} {
		f.tmux("send-keys", "-t", "=home:"+name+".1", "sleep 1000", "Enter")
		f.wait("sleep", func() bool { return f.command("=home:"+name+".1") == "sleep" })
	}
	f.managed("hidden", "10", config.HarnessFx) // what runs there may be its coordinator
	pid, _ := testutil.Sleeper(t)
	sessiontest.Put(t, filepath.Join(f.tasks, "live"), "s1", session.RoleCoordinator, pid)
	f.managed("broken", "07", "no-such-harness")
	f.write("tasks/unknown/.mh/runner.toml", "") // as if an older mh had opened the window
	marked := []string{"free", "closed", "busy", "live", "finished", "broken", "gone", "unknown", "hidden"}
	f.windDown(marked...)

	const busy = "busy home open: " + keptReason + ": sleep is running in the coordinator's pane"
	const hidden = "hidden home open: sleep is running in the coordinator's pane"
	const unknown = "unknown home open: " + keptReason + ": mh doesn't know which pane is the coordinator's; if none is running there, close the window and run mh up again"
	check := func(what string, got []string, restarted, created string) {
		t.Helper()
		if i := slices.IndexFunc(got, func(s string) bool { return strings.HasPrefix(s, "broken home failed: invalid config") }); i >= 0 {
			got[i] = "broken failed"
		}
		f.equal(what, got, []string{"free home " + restarted, "unmarked home open", "closed home " + restarted, busy,
			"live home open", "finished home open: phase done", "broken failed", "gone home " + created, unknown, hidden})
	}
	panes := func() string {
		return f.tmux("list-panes", "-a", "-F", "#{window_id} #{pane_id} #{pane_current_command}")
	}
	before, open := testutil.Tree(t, f.tasks), panes()
	res, got := f.up(l, Options{Resume: true, DryRun: true})
	check("dry run", got, "would restart", "would create")
	lifted := []string{"live", "free", "closed", "finished", "gone", "hidden"}
	f.equal("dry run: lifted", res.Lifted, lifted)
	if res.CommandTyped {
		t.Error("dry run: CommandTyped is set")
	}
	if !maps.Equal(before, testutil.Tree(t, f.tasks)) {
		t.Error("the dry run changed the task folders")
	}
	if got := panes(); got != open {
		t.Errorf("the dry run changed the panes:\n%s\nwere:\n%s", got, open)
	}

	res, got = f.up(l, Options{Resume: true})
	check("up", got, "restarted", "created")
	f.equal("lifted", res.Lifted, lifted)
	if !res.CommandTyped || res.Attach != "home" || len(res.Warnings) != 0 {
		t.Errorf("up: %+v", res)
	}
	f.equal("kept", res.Kept, nil) // that's for agents
	f.wantMarked("up", "broken", "busy", "unknown")
	f.ran("free", 2)
	f.ran("closed", 2)
	f.ran("gone", 2)
	for _, name := range []string{"unmarked", "busy", "live", "broken", "unknown", "hidden"} {
		if n := strings.Count(f.read(f.log), "ENV coordinator "+name+"\n"); n != 1 {
			t.Errorf("claude ran %d times in %s", n, name)
		}
	}
	log, err := events.Read(filepath.Join(f.tasks, "gone"), 0)
	if err != nil || len(log.Events) != 2 || log.Events[1].Type != events.WindDownLifted || string(log.Events[1].Data) != `{"by":"up"}` {
		t.Errorf("events %+v, %v", log, err)
	}

	// What failed is tried again.
	f.managed("broken", "07", config.HarnessClaudeCode)
	f.tmux("send-keys", "-t", "=home:busy.1", "C-c")
	f.wait("the shell of busy", func() bool { return procx.IsShell(f.command("=home:busy.1")) })
	res, got = f.up(l, Options{})
	f.equal("again", got, []string{"free home open", "unmarked home open", "closed home open", "busy home restarted", "live home open",
		"finished home open: phase done", "broken home restarted", "gone home open", unknown, "hidden home open"})
	f.equal("lifted again", res.Lifted, []string{"busy", "broken"})
	f.wantMarked("again", "unknown")
	agent := "=home:broken.1"
	f.wait("the typed command", func() bool { return strings.Contains(f.tmux("capture-pane", "-p", "-J", "-t", agent), "/mh:new-task") })
	if n := strings.Count(f.read(f.log), "ENV coordinator broken\n"); n != 1 {
		t.Errorf("claude ran %d times in broken before Enter", n)
	}
	f.tmux("send-keys", "-t", agent, "Enter")
	f.ran("broken", 2)
}

// TestRunByAgent checks that an agent neither calls off the wind-down of its task
// nor starts a coordinator there, whose session would.
func TestRunByAgent(t *testing.T) {
	f := newFixture(t)
	names := []string{"own", "own-closed", "unclear", "unclear-closed", "unclear-live", "other"}
	for i, name := range names {
		f.managed(name, fmt.Sprintf("%02d", i+1), config.HarnessClaudeCode)
	}
	l := f.load("")
	f.up(l, Options{Resume: true})
	for _, name := range names {
		f.ran(name, 1)
	}
	f.tmux("kill-window", "-t", "=home:own-closed")
	f.tmux("kill-window", "-t", "=home:unclear-closed")
	pid, _ := testutil.Sleeper(t)
	sessiontest.Put(t, filepath.Join(f.tasks, "unclear-live"), "s1", session.RoleCoordinator, pid)
	f.windDown(names...)
	o := Options{Resume: true, ByAgent: func(name, _ string) (bool, error) {
		switch name {
		case "other":
			return false, nil
		case "unclear", "unclear-closed", "unclear-live":
			return false, errors.New("no idea")
		}
		return true, nil
	}}
	for _, dry := range []bool{true, false} {
		o.DryRun = dry
		other := "other home restarted"
		if dry {
			other = "other home would restart"
		}
		res, got := f.up(l, o)
		f.equal("windows", got, []string{"own home open: " + keptReason, "own-closed home skipped: " + keptReason,
			"unclear home failed: " + keptReason + ": no idea", "unclear-closed home failed: " + keptReason + ": no idea",
			"unclear-live home open: " + keptReason, other})
		f.equal("kept", res.Kept, []string{"own", "own-closed"})
		if len(res.Warnings) != 3 || !strings.Contains(res.Warnings[0], "unclear") || !strings.HasSuffix(res.Warnings[0], ": no idea") {
			t.Errorf("warnings %q", res.Warnings)
		}
	}
	f.wantMarked("by an agent", "own", "own-closed", "unclear", "unclear-closed", "unclear-live")
	f.ran("other", 2)
	f.ran("own", 1)
	f.ran("unclear", 1)
}

// TestRunRestartsAfterPin checks that a task that gives way to a pinned window of the
// same name is still restarted once that's renamed.
func TestRunRestartsAfterPin(t *testing.T) {
	f := newFixture(t)
	f.managed("t1", "01", config.HarnessClaudeCode)
	f.up(f.load(""), Options{Resume: true})
	f.ran("t1", 1)
	f.windDown("t1")
	pin := func(name string) *config.Loaded {
		return f.load(fmt.Sprintf("[[runner.tmux.pinned]]\nname = %q\nsession = \"misc\"\ndir = %q\n", name, f.e.Home))
	}
	res, got := f.up(pin("t1"), Options{Resume: true})
	f.equal("same name", got, []string{"t1 misc created", "t1 home skipped: a pinned window has the same name; rename it in runner.tmux.pinned"})
	f.equal("lifted", res.Lifted, nil)
	f.wantMarked("same name", "t1")

	f.tmux("kill-session", "-t", "=misc")
	_, got = f.up(pin("notes"), Options{Resume: true})
	f.equal("renamed", got, []string{"notes misc created", "t1 home restarted"})
	f.wantMarked("renamed")
	f.ran("t1", 2)
}

// TestRunWindDownWithoutTmux checks that a failing tmux doesn't keep a running
// coordinator winding down, and that a stopped one can still be restarted later.
func TestRunWindDownWithoutTmux(t *testing.T) {
	f := newFixture(t)
	f.managed("stopped", "01", config.HarnessClaudeCode)
	f.managed("live", "02", config.HarnessClaudeCode)
	pid, _ := testutil.Sleeper(t)
	sessiontest.Put(t, filepath.Join(f.tasks, "live"), "s1", session.RoleCoordinator, pid)
	f.windDown("stopped", "live")
	l := f.load("")
	t.Setenv("PATH", t.TempDir())
	res, err := Run(context.Background(), l, f.r, Options{Resume: true})
	if err == nil || len(res.Windows) != 0 {
		t.Fatalf("%+v, %v", res, err)
	}
	f.equal("lifted", res.Lifted, []string{"live"})
	f.wantMarked("without tmux", "stopped")
}

func TestTerminalRunnerWindDown(t *testing.T) {
	e := testutil.Env(t)
	f := &fixture{T: t, e: e, tasks: filepath.Join(e.Root, "tasks"), r: &tmux.Runner{Socket: "mh-test-unused"}}
	for i, name := range []string{"live", "stopped", "own"} {
		f.managed(name, fmt.Sprintf("%02d", i+1), config.HarnessClaudeCode)
	}
	pid, _ := testutil.Sleeper(t)
	sessiontest.Put(t, filepath.Join(f.tasks, "live"), "s1", session.RoleCoordinator, pid)
	f.windDown("live", "stopped", "own")
	l := f.load("", "runner.kind=terminal")
	o := Options{DryRun: true, ByAgent: func(name, _ string) (bool, error) { return name == "own", nil }}
	res, err := Run(context.Background(), l, f.r, o)
	if err == nil {
		t.Fatal("dry run: no error")
	}
	f.equal("dry run: lifted", res.Lifted, []string{"live", "stopped"})
	f.wantMarked("dry run", "live", "stopped", "own")

	o.DryRun = false
	res, err = Run(context.Background(), l, f.r, o)
	if err == nil || !strings.HasSuffix(err.Error(), ":\n  mh task run stopped\n  mh task run own") {
		t.Fatalf("error %v", err)
	}
	f.equal("lifted", res.Lifted, []string{"live", "stopped"})
	f.equal("kept", res.Kept, []string{"own"})
	f.wantMarked("up", "own")
}
