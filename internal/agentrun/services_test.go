package agentrun

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/service"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const interval = 20 * time.Millisecond

// newServiceFixture has a reviewer whose model needs service "a", which is up
// once the file up exists in the stub folder, $STUB. Its process is stopped on cleanup.
func newServiceFixture(t *testing.T, start string) *fixture {
	t.Helper()
	f := newFixture(t, `[runner]
kind = "terminal"
[services.a]
check = 'test -e "$STUB/up"'
ready_timeout = "20s"
start = '''
`+start+`'''
`, "reviewer.model=reviewer")
	write(t, filepath.Join(filepath.Dir(f.l.ConfigFile), "config.d", "10-models.toml"), "[models]\nreviewer = {id = \"m1\", needs = [\"a\"]}\n")
	f.load()
	stub := filepath.Join(f.root, "stub")
	if err := os.Mkdir(stub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUB", stub)
	t.Cleanup(func() {
		// Without up, Stop doesn't take a stub that never ran for one started by hand.
		_ = os.Remove(filepath.Join(stub, "up"))
		if _, err := f.services().Stop(context.Background(), "a"); err != nil {
			t.Error(err)
		}
	})
	return f
}

func (f *fixture) services() *service.Manager {
	f.t.Helper()
	m, err := service.New(f.l.Config, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	m.Interval = interval
	return m
}

type ended struct {
	*Outcome
	err error
}

// background starts a run and returns where its outcome arrives.
func (f *fixture) background(ctx context.Context, script string) <-chan ended {
	done := make(chan ended, 1)
	go func() {
		o, err := f.runCtx(ctx, script, false)
		done <- ended{o, err}
	}()
	return done
}

func wait(t *testing.T, done <-chan ended) *Outcome {
	t.Helper()
	select {
	case e := <-done:
		if e.err != nil {
			t.Fatal(e.err)
		}
		return e.Outcome
	case <-time.After(20 * time.Second):
		t.Fatal("the run didn't end")
		return nil
	}
}

// waitEvents waits for the run's n-th event and returns all of them.
func (f *fixture) waitEvents(n int) []events.Event {
	f.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(interval) {
		evs := f.runEvents()
		if len(evs) >= n {
			return evs
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("only %d events, want %d: %+v", len(evs), n, evs)
		}
	}
}

func types(evs []events.Event) []string {
	var out []string
	for _, ev := range evs {
		out = append(out, ev.Type)
	}
	return out
}

func (f *fixture) wantEvents(want ...string) []events.Event {
	f.t.Helper()
	evs := f.runEvents()
	if got := types(evs); !slices.Equal(got, want) {
		f.t.Fatalf("events %q, want %q", got, want)
	}
	return evs
}

func (f *fixture) wantWaiting(ev events.Event, reason string) {
	f.t.Helper()
	want := events.RunWaitingData{Role: "reviewer", Out: f.out(), Service: "a", Reason: reason, PID: os.Getpid()}
	if got := decode[events.RunWaitingData](f.t, ev); ev.Type != events.RunWaiting || got != want {
		f.t.Errorf("%s %+v, want %+v", ev.Type, got, want)
	}
}

// The wait is longer than the role's timeout, and the worktree changes during it.
func TestRunStartsService(t *testing.T) {
	f := newServiceFixture(t, `sleep 2.5
git -C "$APP" commit --quiet --allow-empty -m "During the wait"
touch "$STUB/up"
exec sleep 100`)
	app := filepath.Join(f.taskDir, "app")
	t.Setenv("APP", app)
	f.set("roles.reviewer.timeout=2s")
	before := testutil.Git(t, app, "rev-parse", "HEAD")

	o := f.mustRun(`{}`, false)
	if o.Failure != "" || len(o.Warnings) != 0 {
		t.Fatalf("outcome %+v", o)
	}
	evs := f.wantEvents(events.RunWaiting, events.RunStarted, events.RunFinished)
	f.wantWaiting(evs[0], events.WaitStart)
	r := readRecord(t, f.paths().Record)
	if head := testutil.Git(t, app, "rev-parse", "HEAD"); head == before || r.Worktrees["app"].Head != head {
		t.Errorf("the record has %s; HEAD was %s before the wait, and is %s", r.Worktrees["app"].Head, before, head)
	}
	if waited := r.Started.Sub(evs[0].TS.Time); waited < 2*time.Second {
		t.Errorf("the record starts %s after the wait began", waited)
	}

	// Now it's up, so there's no wait and nothing to tell.
	if o := f.mustRun(`{}`, true); o.Failure != "" {
		t.Fatalf("second run: %+v", o)
	}
	f.wantEvents(events.RunWaiting, events.RunStarted, events.RunFinished, events.RunStarted, events.RunFinished)
}

func TestRunWaitsForPlaceThenStart(t *testing.T) {
	f := newServiceFixture(t, `sleep 0.3; touch "$STUB/up"; exec sleep 100`)
	ctx := context.Background()
	release, err := f.services().Acquire(ctx, []string{"a"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)

	done := f.background(ctx, `{"delay":"1s"}`)
	evs := f.waitEvents(1)
	f.wantWaiting(evs[0], events.WaitPlace)
	if runs, _ := Runs(f.taskDir, evs); len(runs) != 1 || runs[0].State != StateWaiting || runs[0].Service != "a" || runs[0].Reason != "" {
		t.Errorf("runs %+v", runs)
	}
	release()

	evs = f.waitEvents(3)
	f.wantWaiting(evs[1], events.WaitStart)
	if evs[2].Type != events.RunStarted {
		t.Fatalf("events %q", types(evs))
	}
	short, cancel := context.WithTimeout(ctx, 5*interval)
	defer cancel()
	if _, err := f.services().Acquire(short, []string{"a"}, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a place while the harness runs: %v", err)
	}

	if o := wait(t, done); o.Failure != "" {
		t.Fatalf("outcome %+v", o)
	}
	f.wantEvents(events.RunWaiting, events.RunWaiting, events.RunStarted, events.RunFinished)
	again, err := f.services().Acquire(ctx, []string{"a"}, func(string) { t.Error("the place is still taken after the run") })
	if err != nil {
		t.Fatal(err)
	}
	again()
}

// earlierRun leaves what a run for the same --out did.
func (f *fixture) earlierRun() {
	f.t.Helper()
	write(f.t, f.out(), "old findings\n")
	write(f.t, f.paths().Session, "s-old\n")
	write(f.t, f.paths().Log, "old log\n")
}

// checkFailedWait checks what a run that failed in its wait leaves behind, and returns its report.
func (f *fixture) checkFailedWait(o *Outcome) string {
	f.t.Helper()
	if b := read(f.t, f.out()); b != "old findings\n" {
		f.t.Errorf("--out changed to %q", b)
	}
	if s := read(f.t, f.paths().Session); s != "s-old\n" {
		f.t.Errorf("session changed to %q", s)
	}
	if r := readRecord(f.t, f.paths().Record); r.Failure != o.Failure || r.ExitCode != -1 || r.Started.IsZero() || r.Finished.Before(r.Started) || r.Worktrees != nil {
		f.t.Errorf("record %+v", r)
	}
	if _, err := os.Stat(f.record); !errors.Is(err, os.ErrNotExist) {
		f.t.Error("the harness ran")
	}
	var b bytes.Buffer
	PrintFailure(&b, o)
	if s := b.String(); !strings.HasPrefix(s, "REVIEW FAILED: "+o.Failure+"\n") || strings.Contains(s, "old log") || strings.Contains(s, f.paths().Log) {
		f.t.Errorf("report:\n%s", s)
	}
	return b.String()
}

func TestServiceFails(t *testing.T) {
	t.Run("ended early", func(t *testing.T) {
		f := newServiceFixture(t, `echo loading; echo no memory left; exit 3`)
		f.earlierRun()
		o := f.mustRun(`{}`, false)
		if !strings.HasPrefix(o.Failure, "a ended before it was ready: ") || !strings.HasSuffix(o.Failure, filepath.Join("mh", "services", "a", "log")) {
			t.Errorf("failure %q", o.Failure)
		}
		if s := f.checkFailedWait(o); !strings.HasSuffix(s, "\nlast 2 lines of a's output:\n  loading\n  no memory left\n") {
			t.Errorf("report:\n%s", s)
		}
		evs := f.wantEvents(events.RunWaiting, events.RunFailed)
		if d := decode[events.RunFailedData](t, evs[1]); d.Reason != o.Failure || d.Out != f.out() || d.Session != "" {
			t.Errorf("run.failed %+v", d)
		}
		if runs, _ := Runs(f.taskDir, evs); len(runs) != 1 || runs[0].State != StateFailed || runs[0].Role != "reviewer" || runs[0].Service != "" {
			t.Errorf("runs %+v", runs)
		}
	})
	t.Run("no start command", func(t *testing.T) {
		f := newServiceFixture(t, "")
		f.earlierRun()
		o := f.mustRun(`{}`, true)
		if !strings.Contains(o.Failure, "it has no start command") {
			t.Errorf("failure %q", o.Failure)
		}
		if s := f.checkFailedWait(o); s != "REVIEW FAILED: "+o.Failure+"\n" {
			t.Errorf("report:\n%s", s)
		}
		evs := f.wantEvents(events.RunFailed) // it never waited
		if runs, _ := Runs(f.taskDir, evs); len(runs) != 1 || runs[0].State != StateFailed || runs[0].Role != "reviewer" {
			t.Errorf("runs %+v", runs)
		}
	})
}

func TestCancelledWait(t *testing.T) {
	for _, reason := range []string{events.WaitPlace, events.WaitStart} {
		t.Run(reason, func(t *testing.T) {
			f := newServiceFixture(t, `exec sleep 100`)
			f.earlierRun()
			if reason == events.WaitPlace {
				release, err := f.services().Acquire(context.Background(), []string{"a"}, nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(release)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := f.background(ctx, `{}`)
			f.wantWaiting(f.waitEvents(1)[0], reason)
			cancel()
			start := time.Now()
			o := wait(t, done)
			if took := time.Since(start); o.Failure != "cancelled" || took > 3*time.Second {
				t.Errorf("failure %q after %s", o.Failure, took)
			}
			f.checkFailedWait(o)
			evs := f.wantEvents(events.RunWaiting, events.RunFailed)
			if runs, _ := Runs(f.taskDir, evs); len(runs) != 1 || runs[0].State != StateInterrupted || runs[0].Reason != "cancelled" {
				t.Errorf("runs %+v", runs)
			}
		})
	}
}

// Services that the run doesn't need are left alone, whatever their state.
func TestUnneededService(t *testing.T) {
	f := newServiceFixture(t, "")
	f.set("models.other=m2;roles.reviewer.model=other")
	if o := f.mustRun(`{}`, false); o.Failure != "" || len(o.Warnings) != 0 {
		t.Fatalf("outcome %+v", o)
	}
	f.wantEvents(events.RunStarted, events.RunFinished)
	if _, err := os.Stat(f.services().Dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the state folder of services: %v", err)
	}
}

// A run needs what the harness and model that it ends up with need.
func TestNeedsOfTheResolvedRole(t *testing.T) {
	t.Cleanup(config.RegisterInteractive("fake2", config.InteractiveHarness{
		Rule: func(m string) (string, error) { return m, nil }, Subagents: true,
	}))
	f := newServiceFixture(t, "")
	b, err := os.ReadFile(filepath.Join("..", "..", "adapters", "fake.toml"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(filepath.Dir(f.l.ConfigFile), "config.d", "10-fake2.toml"), strings.ReplaceAll(string(b), "harnesses.fake.", "harnesses.fake2.")+
		"[harnesses.fake2]\nneeds = [\"b\"]\n[services.b]\ncheck = \"false\"\n[services.c]\ncheck = \"false\"\n")
	taskFile, err := os.ReadFile(task.FilePath(f.taskDir))
	if err != nil {
		t.Fatal(err)
	}
	setTask := func(t *testing.T, roles string) {
		t.Helper()
		write(t, task.FilePath(f.taskDir), string(taskFile)+"\n"+roles)
	}
	const fake2 = "[roles.reviewer]\nharness = \"fake2\"\n"
	req := Request{Role: "reviewer", Brief: "notes/brief.md", Out: "notes/review.md", Cwd: f.taskDir}
	for _, tt := range []struct {
		name, task, set string
		harness, model  string
		needs           []string
	}{
		{name: "as configured", harness: "fake", model: "m1", needs: []string{"a"}},
		{name: "reset", task: fake2, harness: "fake2", needs: []string{"b"}},
		{name: "reset with a new alias", task: fake2, set: `models.reviewer.id=m2;models.reviewer.needs=["c"]`, harness: "fake2", needs: []string{"b"}},
		{name: "not reset by MH_SET", set: "roles.reviewer.harness=fake2", harness: "fake2", model: "m1", needs: []string{"a", "b"}},
		{name: "the coordinator's harness", task: "[roles.reviewer]\nharness = \"\"\nrun_as = \"process\"\n", set: "roles.coordinator.harness=fake2", harness: "fake2", needs: []string{"b"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setTask(t, tt.task)
			f.set(tt.set)
			r, err := validate(context.Background(), f.l, req)
			if err != nil {
				t.Fatal(err)
			}
			if r.harnessName != tt.harness || r.model != tt.model || !slices.Equal(r.needs, tt.needs) {
				t.Errorf("%s with %q needs %q; want %s with %q, %q", r.harnessName, r.model, r.needs, tt.harness, tt.model, tt.needs)
			}
		})
	}

	// The alias's service, which is down and has no start command, isn't in the way.
	setTask(t, fake2)
	f.set("services.b.check=true")
	if o := f.mustRun(`{}`, false); o.Failure != "" || len(o.Warnings) != 0 {
		t.Errorf("outcome %+v", o)
	}
}

// A builder has its worktree to itself from before the wait.
func TestBuilderWaitsWithItsWorktree(t *testing.T) {
	f := newServiceFixture(t, "exec sleep 100")
	f.set("roles.builder.harness=fake;roles.builder.model=reviewer")
	release, err := f.services().Acquire(context.Background(), []string{"a"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)

	script := filepath.Join(f.root, "script.json")
	write(t, script, "{}")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan ended, 1)
	go func() {
		o, err := Run(ctx, f.l, f.request(Request{Role: "builder", Out: "notes/b1.md", Worktree: "app"}, script))
		done <- ended{o, err}
	}()
	f.waitEvents(1)
	if _, err := f.runRole(Request{Role: "builder", Out: "notes/b2.md", Worktree: "app"}, "{}"); err == nil || !strings.HasPrefix(err.Error(), "another builder is running in worktree app; ") {
		t.Errorf("a second builder during the wait: %v", err)
	}
	cancel()
	var b bytes.Buffer
	PrintFailure(&b, wait(t, done))
	if b.String() != "RUN FAILED (builder): cancelled\n" {
		t.Errorf("stderr %q", b.String())
	}
}
