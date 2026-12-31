package down

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/frontmatter"
	"github.com/mrpdaemon/mh/internal/history"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// forever is a limit that no test reaches.
const forever = time.Minute

// output is a writer that a test can read while Run writes.
type output struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.String()
}

type fixture struct {
	*testing.T
	e      *testutil.Environment
	tasks  string
	l      *config.Loaded
	out    *output
	panes  map[string]Pane // by task
	inside string          // a task whose unrecorded coordinator runs mh
}

func setDelay(t *testing.T, d *time.Duration, to time.Duration) {
	t.Helper()
	old := *d
	*d = to
	t.Cleanup(func() { *d = old })
}

func newFixture(t *testing.T, names ...string) *fixture {
	t.Helper()
	e := testutil.Env(t)
	f := &fixture{T: t, e: e, tasks: filepath.Join(e.Root, "tasks"), out: &output{}, panes: map[string]Pane{}}
	setDelay(t, &pollInterval, 10*time.Millisecond)
	setDelay(t, &idleDelay, 0)
	setDelay(t, &runDelay, 0)
	setDelay(t, &paneWait, 300*time.Millisecond)
	f.write(e.ConfigFile, "[paths]\ntasks_dir = \""+f.tasks+"\"\n")
	for _, name := range names {
		f.task(name, config.HarnessClaudeCode)
	}
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	f.l = l
	return f
}

func (f *fixture) write(path, content string) {
	f.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) dir(name string) string { return filepath.Join(f.tasks, name) }

func (f *fixture) task(name, harness string) {
	f.Helper()
	f.write(filepath.Join(f.dir(name), ".mh", "task.toml"),
		fmt.Sprintf("schema = 2\nname = %q\ncreated = 2026-01-02T00:00:00Z\n[roles.coordinator]\nharness = %q\n", name, harness))
}

func (f *fixture) progress(name, frontMatter string) {
	f.Helper()
	f.write(filepath.Join(f.dir(name), frontmatter.FileName), "---\n"+frontMatter+"\n---\n")
}

// session records a session in a process of its own and returns its PID.
func (f *fixture) session(name, id, role, activity string, subagents int) int {
	f.Helper()
	pid, _ := testutil.Sleeper(f)
	sessiontest.Put(f, f.dir(name), id, role, pid)
	f.set(name, id, func(r *session.Record) {
		r.Harness, r.Subagents, r.SubagentsKnown = config.HarnessClaudeCode, subagents, subagents >= 0
		r.Started = time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
		r.SetActivity(activity, time.Now().Add(-time.Hour))
	})
	return pid
}

func (f *fixture) set(name, id string, change func(*session.Record)) {
	f.Helper()
	err := session.Update(f.dir(name), id, func(r *session.Record, _ bool) (bool, error) { change(r); return true, nil })
	if err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) activity(name, id, activity string) {
	f.Helper()
	f.set(name, id, func(r *session.Record) { r.SetActivity(activity, time.Now()) })
}

func (f *fixture) log(name, typ string, data any) {
	f.Helper()
	if err := task.LogEvent(f.dir(name), name, typ, data); err != nil {
		f.Fatal(err)
	}
}

// run logs a run that a process of its own stands in for. finish ends it.
func (f *fixture) run(name, out, role string) (pid int, finish func()) {
	f.Helper()
	pid, stop := testutil.Sleeper(f)
	path := filepath.Join(f.dir(name), out)
	f.log(name, events.RunStarted, events.RunStartedData{Role: role, Out: path, PID: pid})
	return pid, func() {
		f.log(name, events.RunFinished, events.RunFinishedData{Out: path})
		stop()
	}
}

func (f *fixture) options(wait time.Duration, names ...string) Options {
	f.Helper()
	o := Options{Wait: wait, Progress: f.out,
		Pane:          func(_ context.Context, name, _ string) (Pane, error) { return f.panes[name], nil },
		InCoordinator: func(e *task.Entry) bool { return e.Name == f.inside },
	}
	for _, name := range names {
		e, err := task.Find(context.Background(), f.l.Config, name, "")
		if err != nil {
			f.Fatal(err)
		}
		o.Tasks = append(o.Tasks, e)
	}
	return o
}

// down runs Run, and checks each task as "name: outcome" or "name: outcome: detail".
func (f *fixture) down(wait time.Duration, want ...string) *Result {
	f.Helper()
	res, err := Run(context.Background(), f.l, f.options(wait))
	if err != nil {
		f.Fatal(err)
	}
	f.want(res, want...)
	return res
}

func (f *fixture) want(res *Result, want ...string) {
	f.Helper()
	var got []string
	for _, t := range res.Tasks {
		s := t.Name + ": " + string(t.Outcome)
		if t.Detail != "" {
			s += ": " + t.Detail
		}
		got = append(got, s)
	}
	if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
		f.Errorf("got:\n%s\nwant:\n%s\nprogress:\n%s", g, w, f.out)
	}
}

// background is down in a goroutine. The returned function waits for it.
func (f *fixture) background(ctx context.Context, wait time.Duration) func() *Result {
	f.Helper()
	o, done := f.options(wait), make(chan *Result, 1)
	go func() {
		res, err := Run(ctx, f.l, o)
		if err != nil {
			f.Error(err)
			res = &Result{}
		}
		done <- res
	}()
	return func() *Result {
		f.Helper()
		select {
		case res := <-done:
			return res
		case <-time.After(30 * time.Second):
			f.Fatalf("Run didn't end; progress:\n%s", f.out)
			return nil
		}
	}
}

func (f *fixture) waitFor(line string) {
	f.Helper()
	for deadline := time.Now().Add(20 * time.Second); !strings.Contains(f.out.String(), line+"\n"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			f.Fatalf("no line %q in the progress:\n%s", line, f.out)
		}
	}
}

func (f *fixture) wantMarked(name string, want bool) {
	f.Helper()
	if w, err := task.ReadWindDown(f.dir(name)); err != nil || (w != nil) != want {
		f.Errorf("%s: mark %+v, %v; want one: %v", name, w, err, want)
	}
}

func alive(pid int) bool {
	_, err := procx.Get(pid) // a zombie is gone
	return err == nil
}

func (f *fixture) wantAlive(what string, pid int, want bool) {
	f.Helper()
	if alive(pid) != want {
		f.Errorf("%s: alive %v, want %v", what, !want, want)
	}
}

func (f *fixture) waitGone(pid int) {
	f.Helper()
	for deadline := time.Now().Add(20 * time.Second); alive(pid); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			f.Fatal("the process didn't end")
		}
	}
}

func TestIdle(t *testing.T) {
	f := newFixture(t, "idle", "asks", "empty", "extra", "ended")
	f.progress("idle", "phase: implementing\napproved: 2026-12-18\nsteps:\n  - {id: 1, status: done}\nnext: start step 2")
	f.progress("asks", "phase: design\nwaiting: {kind: approval, summary: the design}\nnext: build it")
	pids := []int{
		f.session("idle", "s1", session.RoleCoordinator, session.Idle, 0),
		f.session("asks", "s1", session.RoleCoordinator, session.Idle, -1),
		f.session("extra", "s1", session.RoleExtra, session.Idle, 0),
	}
	gone, stop := testutil.Sleeper(t)
	sessiontest.Put(t, f.dir("ended"), "s1", session.RoleCoordinator, gone)
	stop()
	f.panes["empty"] = Pane{ID: "%1"}
	res := f.down(forever, "asks: stopped: design; next: build it", "empty: not running", "ended: not running",
		"extra: stopped", "idle: stopped: implementing; next: start step 2")
	if !res.OK() || f.out.String() != "" {
		t.Errorf("ok %v, progress %q", res.OK(), f.out)
	}
	for _, pid := range pids {
		f.wantAlive("a session", pid, false)
	}
	for name, want := range map[string]bool{"idle": true, "asks": true, "extra": true, "empty": false, "ended": false} {
		f.wantMarked(name, want)
	}

	// Again, there's nothing to do, and the marks stay.
	f.down(forever, "asks: not running", "empty: not running", "ended: not running", "extra: not running", "idle: not running")
	f.wantMarked("idle", true)
}

// An fx that has restarted itself for an update waits in a process of its own, here without a pane.
func TestRestartedFx(t *testing.T) {
	f := newFixture(t)
	t.Cleanup(config.RegisterHookProbe(config.HarnessFx, func(string) config.Hooks { return config.HooksApply }))
	var pids []int
	for _, name := range []string{"exited", "restarted"} {
		f.task(name, config.HarnessFx)
		pids = append(pids, f.session(name, "s1", session.RoleCoordinator, session.Idle, 0))
		f.set(name, "s1", func(r *session.Record) { r.Harness = config.HarnessFx; r.End("exit", time.Now()) })
	}
	gone, stop := testutil.Sleeper(t)
	f.set("exited", "s1", func(r *session.Record) { r.PID = gone })
	stop()
	f.down(forever, "exited: not running", "restarted: stopped")
	f.wantAlive("the fx of another task", pids[0], true)
	f.wantAlive("the restarted fx", pids[1], false)
	f.wantMarked("exited", false)
	f.wantMarked("restarted", true)
}

// TestSnapshot has a user who edits task.md after the last snapshot. The next
// prompt shows that edit, unless mh down had to take a snapshot for the coordinator's turn.
func TestSnapshot(t *testing.T) {
	f := newFixture(t, "extra", "idle", "subagent", "turn")
	f.session("idle", "s1", session.RoleCoordinator, session.Idle, 0)
	f.session("turn", "s1", session.RoleCoordinator, session.Working, 0)
	f.session("extra", "s1", session.RoleCoordinator, session.Idle, 0)
	f.session("extra", "s2", session.RoleExtra, session.Working, 0)
	f.session("subagent", "s1", session.RoleCoordinator, session.Permission, 1)
	f.set("subagent", "s1", func(r *session.Record) { r.PromptAgent = "a1" }) // its own turn is over
	snapshots := map[string]bool{"extra": false, "idle": false, "subagent": false, "turn": true}
	for name := range snapshots {
		f.write(filepath.Join(f.dir(name), "task.md"), "Build it.\n")
		if _, err := history.Snapshot(context.Background(), f.dir(name), tasktype.Development, "turn s1", history.SnapshotOptions{}); err != nil {
			t.Fatal(err)
		}
		f.write(filepath.Join(f.dir(name), "task.md"), "Build it in blue.\n")
	}
	f.down(0, "extra: interrupted: another session stopped in a turn", "idle: stopped",
		"subagent: interrupted: stopped at a permission prompt; 1 subagent", "turn: interrupted: stopped in a turn")
	for name, want := range snapshots {
		msg := testutil.Git(t, filepath.Join(f.dir(name), ".mh", "history"), "log", "-1", "--format=%s")
		if got := strings.HasPrefix(msg, "down 20"); got != want {
			t.Errorf("%s: the last snapshot is %q", name, msg)
		}
		if edits, err := history.CheckUserEdits(context.Background(), f.dir(name), tasktype.Development, time.Now()); err != nil || (edits == nil) != want {
			t.Errorf("%s: the user's edits: %+v, %v", name, edits, err)
		}
	}
}

func TestSnapshotByType(t *testing.T) {
	f := newFixture(t, "next", "sur")
	survey := tasktypetest.Register(t)
	for name, typ := range map[string]string{"next": "review", "sur": survey.Name} {
		f.write(task.FilePath(f.dir(name)), fmt.Sprintf("schema = 5\ntype = %q\nname = %q\n[roles.coordinator]\nharness = %q\n", typ, name, config.HarnessClaudeCode))
		f.write(filepath.Join(f.dir(name), "task.md"), "Not a survey's.\n")
		f.write(filepath.Join(f.dir(name), "survey.md"), "Ask them.\n")
		f.session(name, "s1", session.RoleCoordinator, session.Working, 0)
	}
	f.down(0, "next: interrupted: stopped in a turn", "sur: interrupted: stopped in a turn")
	if got := testutil.Git(t, filepath.Join(f.dir("sur"), ".mh", "history"), "ls-tree", "--name-only", "HEAD"); strings.TrimSpace(got) != "survey.md" {
		t.Errorf("the snapshot of a survey has %q", got)
	}
	if _, err := os.Stat(filepath.Join(f.dir("next"), ".mh", "history")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a snapshot of an unknown type: %v", err)
	}
	if got := f.out.String(); !strings.Contains(got, "mh: warning: next: saving the documents to the history: ") || !strings.Contains(got, `unknown type "review"`) {
		t.Errorf("progress:\n%s", got)
	}
}

func TestNamedTasks(t *testing.T) {
	f := newFixture(t, "a", "b")
	a := f.session("a", "s1", session.RoleCoordinator, session.Idle, 0)
	b := f.session("b", "s1", session.RoleCoordinator, session.Idle, 0)
	res, err := Run(context.Background(), f.l, f.options(forever, "b"))
	if err != nil {
		t.Fatal(err)
	}
	f.want(res, "b: stopped")
	f.wantAlive("a", a, true)
	f.wantAlive("b", b, false)
	f.wantMarked("a", false)

	f.write(filepath.Join(f.dir("old"), "app", ".git"), "gitdir: elsewhere\n")
	if _, err := Run(context.Background(), f.l, f.options(forever, "a", "old")); err == nil || !strings.Contains(err.Error(), "isn't managed by mh") {
		t.Errorf("an unmanaged task: %v", err)
	}
	f.wantMarked("a", false)
}

func TestTurn(t *testing.T) {
	f := newFixture(t, "t1")
	pid := f.session("t1", "s1", session.RoleCoordinator, session.Working, 0)
	wait := f.background(context.Background(), forever)
	f.waitFor("mh: t1: waiting for the coordinator's turn to end")
	f.wantMarked("t1", true)
	f.activity("t1", "s1", session.Permission)
	f.waitFor("mh: t1: waiting for your answer to the coordinator's permission prompt")
	f.wantAlive("the coordinator", pid, true)
	f.activity("t1", "s1", session.Idle)
	f.want(wait(), "t1: stopped")
	f.waitFor("mh: t1: stopped")
	f.wantAlive("the coordinator", pid, false)
}

// TestSettles checks that the coordinator can still take the result of a run that ended.
func TestSettles(t *testing.T) {
	f := newFixture(t, "t1", "t2")
	setDelay(t, &runDelay, 2*time.Second)
	pid := f.session("t1", "s1", session.RoleCoordinator, session.Idle, 0)
	_, finish := f.run("t1", "notes/r.md", "reviewer")
	_, finishAlone := f.run("t2", "notes/e.md", "explorer")
	start := time.Now()
	wait := f.background(context.Background(), forever)
	f.waitFor("mh: t1: waiting for notes/r.md (reviewer)")
	f.waitFor("mh: t2: waiting for notes/e.md (explorer)")
	finishAlone() // nobody waits for this one
	f.waitFor("mh: t2: stopped")
	finish()
	time.Sleep(100 * time.Millisecond)
	f.wantAlive("the coordinator after the run", pid, true)
	f.activity("t1", "s1", session.Working)
	f.waitFor("mh: t1: waiting for the coordinator's turn to end")
	f.activity("t1", "s1", session.Idle)
	f.want(wait(), "t1: stopped", "t2: stopped")
	if d := time.Since(start); d < 2*time.Second {
		t.Errorf("stopped after %v", d)
	}
}

func TestIdleDelay(t *testing.T) {
	f := newFixture(t, "t1")
	setDelay(t, &idleDelay, 2*time.Second)
	f.session("t1", "s1", session.RoleCoordinator, session.Idle, 0)
	f.set("t1", "s1", func(r *session.Record) { r.ActivitySince = time.Now().UTC().Truncate(time.Second) })
	start := time.Now()
	f.down(forever, "t1: stopped")
	if d := time.Since(start); d < time.Second {
		t.Errorf("stopped after %v", d)
	}
}

const steps = "phase: implementing\napproved: 2026-12-18\nsteps:\n  - {id: 1, status: done}\n  - {id: 2, status: implementing}\nnext: go on"

func TestSubagents(t *testing.T) {
	f := newFixture(t, "count", "extra", "norole", "unknown")
	f.progress("count", steps)
	f.progress("unknown", steps)
	f.session("count", "s1", session.RoleCoordinator, session.Idle, 2)
	f.session("unknown", "s1", session.RoleCoordinator, session.Idle, -1)
	f.session("extra", "s1", session.RoleCoordinator, session.Idle, 0)
	f.session("extra", "s2", session.RoleExtra, session.Idle, 1)
	f.session("norole", "s2", "", session.Idle, 2)
	wait := f.background(context.Background(), forever)
	f.waitFor("mh: count: waiting for 2 subagents")
	f.waitFor("mh: unknown: waiting for step 2 implementing, where mh can't tell whether an agent still runs")
	f.waitFor("mh: extra: waiting for another session's 1 subagent")
	f.waitFor("mh: norole: waiting for another session's 2 subagents")
	for _, s := range [][2]string{{"count", "s1"}, {"extra", "s2"}, {"norole", "s2"}, {"unknown", "s1"}} {
		f.set(s[0], s[1], func(r *session.Record) { r.Subagents, r.SubagentsKnown = 0, true })
	}
	f.want(wait(), "count: stopped: implementing; next: go on", "extra: stopped", "norole: stopped", "unknown: stopped: implementing; next: go on")
}

// TestCommands checks that mh names background commands and doesn't wait for them.
func TestCommands(t *testing.T) {
	f := newFixture(t, "extra", "idle", "turn")
	f.progress("idle", "phase: implementing\napproved: 2026-12-18\nnext: go on")
	for _, s := range []struct {
		task, id, role, activity string
		commands                 int
	}{
		{"extra", "s1", session.RoleCoordinator, session.Idle, 0},
		{"extra", "s2", session.RoleExtra, session.Idle, 2},
		{"idle", "s1", session.RoleCoordinator, session.Idle, 1},
		{"turn", "s1", session.RoleCoordinator, session.Working, 1}, // it may have ended since
	} {
		f.session(s.task, s.id, s.role, s.activity, 0)
		f.set(s.task, s.id, func(r *session.Record) { r.Commands = s.commands })
	}
	res, err := Run(context.Background(), f.l, f.options(forever, "extra", "idle"))
	if err != nil {
		t.Fatal(err)
	}
	f.want(res, "extra: interrupted: another session's 2 background commands", "idle: interrupted: 1 background command")
	if !res.OK() || f.out.String() != "" {
		t.Errorf("ok %v, progress %q", res.OK(), f.out)
	}
	f.down(0, "extra: not running", "idle: not running", "turn: interrupted: stopped in a turn")
}

func TestLimit(t *testing.T) {
	for _, wait := range []time.Duration{0, 200 * time.Millisecond} {
		t.Run(wait.String(), func(t *testing.T) {
			f := newFixture(t, "agents", "extra", "idle", "prompt", "review", "run", "turn", "unknown")
			for _, name := range []string{"agents", "prompt", "turn", "unknown"} {
				f.progress(name, steps)
			}
			at := ""
			if wait > 0 {
				at = " at the time limit"
			}
			pids := []int{
				f.session("agents", "s1", session.RoleCoordinator, session.Idle, 1),
				f.session("extra", "s1", session.RoleCoordinator, session.Idle, 0),
				f.session("extra", "s2", session.RoleExtra, session.Idle, 2),
				f.session("idle", "s1", session.RoleCoordinator, session.Idle, 0),
				f.session("prompt", "s1", session.RoleCoordinator, session.Permission, 1),
				f.session("turn", "s1", session.RoleCoordinator, session.Permission, 1),
				f.session("turn", "s2", session.RoleExtra, session.Working, 0),
				f.session("unknown", "s1", session.RoleCoordinator, session.Idle, -1),
			}
			f.set("prompt", "s1", func(r *session.Record) { r.PromptAgent = "a1" }) // the subagent asks
			review := f.session("review", "s1", session.RoleCoordinator, session.Idle, 1)
			f.log("review", events.RunStarted, events.RunStartedData{Role: "reviewer", RunAs: config.RunSubagent, Out: filepath.Join(f.dir("review"), "notes", "s.md"), PID: review})
			for _, r := range [][2]string{{"agents", "notes/b.md"}, {"run", "notes/a.md"}, {"turn", "notes/r.md"}} {
				pid, _ := f.run(r[0], r[1], "reviewer")
				pids = append(pids, pid)
			}
			res := f.down(wait, "agents: interrupted: step 2 implementing (1 subagent), notes/b.md (reviewer)",
				"extra: interrupted: another session's 2 subagents",
				"idle: stopped",
				"prompt: interrupted: stopped at a permission prompt"+at+"; step 2 implementing (1 subagent)",
				"review: interrupted: notes/s.md (reviewer)",
				"run: interrupted: notes/a.md (reviewer)",
				"turn: interrupted: stopped at a permission prompt"+at+"; another session stopped in a turn"+at+"; step 2 implementing, notes/r.md (reviewer)",
				"unknown: interrupted: step 2 implementing (mh can't tell whether an agent still ran)")
			if !res.OK() || len(res.Tasks[6].Interrupted) != 4 {
				t.Errorf("%+v", res)
			}
			for _, pid := range append(pids, review) {
				f.wantAlive("a process", pid, false)
			}
			if late := strings.Contains(f.out.String(), "mh: turn: the time limit is over, so mh stops it now\n"); late != (wait > 0) {
				t.Errorf("progress:\n%s", f.out)
			}
		})
	}
}

// TestReplacedRun has two runs for one file. The first to start goes on after the last one ended.
func TestReplacedRun(t *testing.T) {
	f := newFixture(t, "t1")
	pid, _ := f.run("t1", "notes/r.md", "reviewer")
	_, finish := f.run("t1", "notes/r.md", "reviewer")
	finish()
	f.down(100*time.Millisecond, "t1: stopped") // the stand-in doesn't log that it was cancelled
	f.wantAlive("the first run", pid, false)
	f.waitFor("mh: t1: waiting for notes/r.md (reviewer)")
}

func TestStartedAgain(t *testing.T) {
	f := newFixture(t, "t1")
	pid := f.session("t1", "s1", session.RoleCoordinator, session.Working, 0)
	wait := f.background(context.Background(), forever)
	f.waitFor("mh: t1: waiting for the coordinator's turn to end")
	if _, err := task.LiftWindDown(f.dir("t1"), "t1", events.LiftedByUp); err != nil {
		t.Fatal(err)
	}
	res := wait()
	f.want(res, "t1: started again")
	if res.OK() {
		t.Error("the task counts as down")
	}
	f.wantAlive("the coordinator", pid, true)
	f.wantMarked("t1", false)
}

func TestFrozen(t *testing.T) {
	f := newFixture(t, "a", "b", "c")
	freeze := func(name string) {
		t.Helper()
		if _, err := task.Freeze(f.dir(name), name, "", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	freeze("b")
	f.write(filepath.Join(f.dir("c"), ".mh", task.FrozenName), "broken")
	running := f.session("b", "s1", session.RoleCoordinator, session.Idle, 0)
	pid := f.session("a", "s1", session.RoleCoordinator, session.Working, 0)

	wait := f.background(context.Background(), forever)
	f.waitFor("mh: a: waiting for the coordinator's turn to end")
	f.wantAlive("the session in the frozen task", running, true)
	if !strings.Contains(f.out.String(), "mh: warning: c counts as frozen: reading ") {
		t.Errorf("no warning in the progress:\n%s", f.out)
	}
	// What mh task freeze does once its own wind-down has stopped the sessions.
	freeze("a")
	res := wait()
	f.want(res, "a: frozen")
	if !res.OK() {
		t.Error("the task doesn't count as down")
	}
	f.wantAlive("the coordinator", pid, true)
	f.wantMarked("a", false)
	f.wantMarked("b", false)
}

// slow starts a process that ends only some time after SIGTERM. asked waits for
// the signal, and release lets it end.
func (f *fixture) slow() (pid int, asked, release func()) {
	f.Helper()
	signaled, gate := filepath.Join(f.TempDir(), "signaled"), filepath.Join(f.TempDir(), "gate")
	pid = sessiontest.Start(f, `trap 'echo >"$1"; until test -e "$2"; do sleep 0.02; done; exit' TERM
echo ready; while :; do sleep 0.02; done`, signaled, gate)
	return pid, func() {
		f.Helper()
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(signaled); err == nil {
				return
			} else if time.Now().After(deadline) {
				f.Fatal("the process got no SIGTERM")
			}
		}
	}, func() { f.write(gate, "") }
}

// TestStartedAgainDuringStop checks that mh leaves alone what starts after the
// mark was lifted, while it waits for a run or a session that it stopped.
func TestStartedAgainDuringStop(t *testing.T) {
	lift := func(f *fixture) {
		f.Helper()
		if _, err := task.LiftWindDown(f.dir("t1"), "t1", events.LiftedByUp); err != nil {
			f.Fatal(err)
		}
	}
	t.Run("run", func(t *testing.T) {
		f := newFixture(t, "t1")
		run, asked, release := f.slow()
		f.log("t1", events.RunStarted, events.RunStartedData{Role: "reviewer", Out: filepath.Join(f.dir("t1"), "notes", "r.md"), PID: run})
		wait := f.background(context.Background(), 0)
		asked()
		lift(f)
		pid := f.session("t1", "new", session.RoleCoordinator, session.Idle, 0)
		release()
		f.want(wait(), "t1: started again: notes/r.md (reviewer)")
		f.wantAlive("the new coordinator", pid, true)
	})
	t.Run("session", func(t *testing.T) {
		f := newFixture(t, "t1")
		old, asked, release := f.slow()
		sessiontest.Put(t, f.dir("t1"), "s1", session.RoleCoordinator, old)
		wait := f.background(context.Background(), 0)
		asked()
		lift(f)
		run, _ := f.run("t1", "notes/r.md", "reviewer")
		release()
		f.want(wait(), "t1: started again")
		f.wantAlive("the old coordinator", old, false)
		f.wantAlive("the new run", run, true)
	})
}

func TestCancelled(t *testing.T) {
	f := newFixture(t, "done", "t1")
	f.session("done", "s1", session.RoleCoordinator, session.Idle, 0)
	f.progress("done", "phase: design")
	pid := f.session("t1", "s1", session.RoleCoordinator, session.Working, 1) // it may have ended since
	f.session("t1", "s2", session.RoleExtra, session.Idle, 1)
	run, _ := f.run("t1", "notes/r.md", "builder")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wait := f.background(ctx, forever)
	f.waitFor("mh: t1: waiting for the coordinator's turn to end, another session's 1 subagent and notes/r.md (builder)")
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) { // once done is stopped
		if r, err := session.Load(f.dir("done"), "s1"); err != nil {
			t.Fatal(err)
		} else if !r.Ended.IsZero() {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("done wasn't stopped")
		}
	}
	cancel()
	res := wait()
	f.want(res, "done: stopped: design", "t1: winding down: still running: the coordinator (in a turn), another session (idle), another session's 1 subagent, notes/r.md (builder)")
	if res.OK() {
		t.Error("the task counts as down")
	}
	f.wantAlive("the coordinator", pid, true)
	f.wantAlive("the run", run, true)
	f.wantMarked("t1", true)

	// The next one keeps the mark and finishes.
	old, _ := task.ReadWindDown(f.dir("t1"))
	f.down(0, "done: not running", "t1: interrupted: stopped in a turn; another session's 1 subagent, notes/r.md (builder)")
	if now, _ := task.ReadWindDown(f.dir("t1")); now == nil || !now.Since.Equal(old.Since) {
		t.Errorf("the mark was %+v and is %+v", old, now)
	}
}

// TestCancelledDuringStop presses Ctrl-C while mh waits for a session to end after SIGTERM.
func TestCancelledDuringStop(t *testing.T) {
	for _, tc := range []struct {
		name string
		ends bool // just before Ctrl-C
		want string
	}{
		{"it ended", true, "t1: interrupted: stopped in a turn"},
		{"it still runs", false, "t1: winding down: still running: the coordinator (in a turn)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "t1")
			pid, asked, release := f.slow()
			sessiontest.Put(t, f.dir("t1"), "s1", session.RoleCoordinator, pid)
			f.activity("t1", "s1", session.Working)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			wait := f.background(ctx, 0)
			asked()
			if tc.ends {
				release()
				f.waitGone(pid)
			}
			cancel()
			f.want(wait(), tc.want)
			f.wantMarked("t1", true)
		})
	}
}

// TestStoppedInPart has mh stop only another session, and not the coordinator
// or its agents. The report must not say that those were cut off.
func TestStoppedInPart(t *testing.T) {
	t.Run("unknown process", func(t *testing.T) {
		f := newFixture(t, "agents", "turn")
		for name, activity := range map[string]string{"agents": session.Idle, "turn": session.Working} {
			f.progress(name, steps)
			sessiontest.Put(t, f.dir(name), "s1", session.RoleCoordinator, 0)
			f.set(name, "s1", func(r *session.Record) { r.Subagents, r.SubagentsKnown = 2, true })
			f.activity(name, "s1", activity)
		}
		f.session("agents", "s2", session.RoleExtra, session.Idle, 1)
		f.session("turn", "s2", session.RoleExtra, session.Working, 0)
		const unknown = "mh can't tell which process session s1 is: once it's gone, run mh task stop --force "
		f.down(0, "agents: not stopped: "+unknown+"agents; interrupted: another session's 1 subagent",
			"turn: not stopped: "+unknown+"turn; interrupted: another session stopped in a turn")
	})
	t.Run("Ctrl-C", func(t *testing.T) {
		f := newFixture(t, "t1")
		pid, asked, release := f.slow()
		defer release()
		sessiontest.Put(t, f.dir("t1"), "s1", session.RoleCoordinator, pid)
		f.activity("t1", "s1", session.Working)
		other := f.session("t1", "s2", session.RoleExtra, session.Working, 0)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		wait := f.background(ctx, 0)
		asked()
		f.waitGone(other)
		cancel()
		f.want(wait(), "t1: winding down: still running: the coordinator (in a turn); interrupted: another session stopped in a turn")
	})
}

func TestNotStopped(t *testing.T) {
	f := newFixture(t, "pane", "unmarked", "unreadable", "unverified", "slow")
	const vim = "vim is running in the coordinator's pane"
	f.panes["pane"] = Pane{ID: "%3", Use: vim}
	sessiontest.Put(t, f.dir("unverified"), "s1", session.RoleCoordinator, 0)
	f.write(filepath.Join(f.dir("unreadable"), ".mh", "sessions"), "not a folder")
	f.session("unmarked", "s1", session.RoleCoordinator, session.Idle, 0)
	if err := os.Mkdir(filepath.Join(f.dir("unmarked"), ".mh", task.WindDownName), 0o755); err != nil {
		t.Fatal(err)
	}
	// The shell gets the pane back a moment after the coordinator is gone.
	f.session("slow", "s1", session.RoleCoordinator, session.Idle, 0)
	o := f.options(100 * time.Millisecond)
	looks := 0
	o.Pane = func(_ context.Context, name, _ string) (Pane, error) {
		if name == "slow" {
			if looks++; looks < 4 {
				return Pane{ID: "%4", Use: "claude is running in the coordinator's pane"}, nil
			}
		}
		return f.panes[name], nil
	}
	res, err := Run(context.Background(), f.l, o)
	if err != nil {
		t.Fatal(err)
	}
	for i, prefix := range []string{"pane: not stopped: " + vim + ", and mh has no record of a session there: quit it in pane %3", "slow: stopped",
		"unmarked: not stopped: mh couldn't mark it as winding down: ", "unreadable: not stopped: ",
		"unverified: not stopped: mh can't tell which process session s1 is: once it's gone, run mh task stop --force unverified"} {
		got := res.Tasks[i]
		if s := fmt.Sprintf("%s: %s: %s", got.Name, got.Outcome, got.Detail); !strings.HasPrefix(s, prefix) {
			t.Errorf("got %s, want %s", s, prefix)
		}
	}
	if res.OK() {
		t.Error("the tasks count as down")
	}
}

func TestHiddenSessions(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{"busy", "elsewhere", "free", "known", "run"} {
		f.task(name, config.HarnessFx)
	}
	f.session("known", "s1", session.RoleCoordinator, session.Idle, 0) // from when its hooks still ran
	f.panes = map[string]Pane{"busy": {ID: "%5", Use: "fx is running in the coordinator's pane"}, "free": {ID: "%6"}, "run": {ID: "%7"}}
	_, finish := f.run("run", "notes/b.md", "builder")
	wait := f.background(context.Background(), forever)
	f.waitFor("mh: run: waiting for notes/b.md (builder)")
	finish()
	f.want(wait(), "busy: not stopped: fx doesn't report its sessions: quit the coordinator in pane %5",
		"elsewhere: not stopped: fx doesn't report its sessions, so mh can't tell whether a coordinator runs",
		"free: not running", "known: stopped", "run: stopped")
	f.wantMarked("busy", true)
	f.wantMarked("elsewhere", true)
	f.wantMarked("free", false)

	f.run("busy", "notes/b.md", "builder")
	res, err := Run(context.Background(), f.l, f.options(0, "busy"))
	if err != nil {
		t.Fatal(err)
	}
	f.want(res, "busy: not stopped: fx doesn't report its sessions: quit the coordinator in pane %5; interrupted: notes/b.md (builder)")
}

// TestAllowUnseen has tasks whose coordinator mh can't see. Only having no pane to look at is let pass.
func TestAllowUnseen(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{"broken", "busy", "cut", "elsewhere", "free", "unverified"} {
		f.task(name, config.HarnessFx)
	}
	f.panes = map[string]Pane{"busy": {ID: "%5", Use: "fx is running in the coordinator's pane"}, "free": {ID: "%6"}}
	f.run("cut", "notes/b.md", "builder")
	sessiontest.Put(t, f.dir("unverified"), "s1", session.RoleExtra, 0)
	o := f.options(0)
	o.AllowUnseen = true
	look := o.Pane
	o.Pane = func(ctx context.Context, name, dir string) (Pane, error) {
		if name == "broken" {
			return Pane{}, errors.New("boom")
		}
		return look(ctx, name, dir)
	}
	res, err := Run(context.Background(), f.l, o)
	if err != nil {
		t.Fatal(err)
	}
	f.want(res, "broken: not stopped: fx doesn't report its sessions, so mh can't tell whether a coordinator runs (boom)",
		"busy: not stopped: fx doesn't report its sessions: quit the coordinator in pane %5",
		"cut: interrupted: notes/b.md (builder)", "elsewhere: stopped", "free: not running",
		"unverified: not stopped: mh can't tell which process session s1 is: once it's gone, run mh task stop --force unverified")
	for _, got := range res.Tasks {
		want := ""
		if got.Name == "cut" || got.Name == "elsewhere" {
			want = config.HarnessFx
		}
		if got.Unseen != want {
			t.Errorf("%s: unseen %q, want %q", got.Name, got.Unseen, want)
		}
		f.wantMarked(got.Name, got.Name != "free")
	}
}

func TestInside(t *testing.T) {
	f := newFixture(t, "a", "b")
	f.session("a", "s1", session.RoleCoordinator, session.Idle, 0)
	refused := func(what, want string) {
		t.Helper()
		_, err := Run(context.Background(), f.l, f.options(0))
		if err == nil || err.Error() != "mh down runs inside "+want+" of b, which it would stop; run it from another terminal, or name other tasks (nothing was changed)" {
			t.Errorf("%s: %v", what, err)
		}
		f.wantMarked("a", false)
		f.wantMarked("b", false)
	}
	f.inside = "b"
	refused("an unrecorded coordinator", "the coordinator")
	f.inside = ""
	sessiontest.Put(t, f.dir("b"), "s1", session.RoleCoordinator, os.Getpid())
	refused("a coordinator", "the coordinator")
	f.set("b", "s1", func(r *session.Record) { r.Role = session.RoleExtra })
	refused("an extra session", "session s1")

	res, err := Run(context.Background(), f.l, f.options(0, "a"))
	if err != nil {
		t.Fatal(err)
	}
	f.want(res, "a: stopped")
}

// TestAgain checks the advice for a run that can't be stopped, which takes too long to try.
func TestAgain(t *testing.T) {
	for command, want := range map[string]string{defaultCommand: "run mh down again", "mh task freeze": "run mh task freeze t1 again"} {
		d := &downer{Options: Options{Command: command}}
		if got := d.again("t1"); got != want {
			t.Errorf("%s: %q, want %q", command, got, want)
		}
	}
}
