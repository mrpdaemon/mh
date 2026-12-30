package agentrun

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/task"
)

const windingDown = "t1 is winding down since "

func (f *fixture) windDown() {
	f.t.Helper()
	if _, err := task.SetWindDown(f.taskDir, "t1", time.Now()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) liftWindDown() {
	f.t.Helper()
	if _, err := task.LiftWindDown(f.taskDir, "t1", events.LiftedByRun); err != nil {
		f.t.Fatal(err)
	}
}

func TestRunRefusedWhileWindingDown(t *testing.T) {
	f := newFixture(t, "")
	f.windDown()
	if _, err := f.run(`{}`, false); err == nil || !strings.HasPrefix(err.Error(), windingDown) {
		t.Errorf("error %v", err)
	}
	f.wantEvents(events.WindDownStarted)
	if exists(f.paths().Prompt) || exists(f.paths().Record) || exists(f.record) {
		t.Error("a refused run left something behind")
	}
	f.liftWindDown()
	if o := f.mustRun(`{}`, false); o.Failure != "" {
		t.Errorf("after the lift: %+v", o)
	}
}

// A run marked after its first check, here during the last thing before its
// harness, ends without starting it.
func TestWindDownBeforeHarness(t *testing.T) {
	f := newFixture(t, "")
	f.earlierRun()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	mark := filepath.Join(f.taskDir, task.MetaDir, task.WindDownName)
	stub := "#!/bin/sh\ncase \" $* \" in *\" status \"*) echo 'since = 2026-12-20T18:00:00Z' > '" + mark + "' ;; esac\nexec '" + git + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	o := f.mustRun(`{}`, true)
	if !strings.HasPrefix(o.Failure, windingDown) {
		t.Errorf("failure %q", o.Failure)
	}
	f.checkFailedWait(o)
	evs := f.wantEvents(events.RunStarted, events.RunFailed)
	if runs, _ := Runs(f.taskDir, evs); len(runs) != 1 || runs[0].State != StateFailed || runs[0].Reason != o.Failure {
		t.Errorf("runs %+v", runs)
	}
	// An older record would count as an earlier run's.
	if rec := readRecord(t, f.paths().Record); rec.Finished.Before(evs[0].TS.Time) {
		t.Errorf("the record ends at %s, before run.started at %s", rec.Finished, evs[0].TS)
	}
}

// A run that already waits for a service when the task is marked ends at once.
func TestWindDownDuringWait(t *testing.T) {
	t.Run(events.WaitPlace, func(t *testing.T) {
		f := newServiceFixture(t, `touch "$STUB/started" "$STUB/up"; exec sleep 100`)
		f.earlierRun()
		release, err := f.services().Acquire(context.Background(), []string{"a"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(release)
		done := f.background(context.Background(), `{}`)
		f.wantWaiting(f.waitEvents(1)[0], events.WaitPlace)
		f.windDown()
		f.checkWindDownWait(wait(t, done))
		if exists(filepath.Join(f.root, "stub", "started")) {
			t.Error("the service was started")
		}
	})
	t.Run(events.WaitStart, func(t *testing.T) {
		f := newServiceFixture(t, `exec sleep 100`)
		f.earlierRun()
		done := f.background(context.Background(), `{}`)
		f.wantWaiting(f.waitEvents(1)[0], events.WaitStart)
		f.windDown()
		f.checkWindDownWait(wait(t, done))
	})
}

func (f *fixture) checkWindDownWait(o *Outcome) {
	f.t.Helper()
	if !strings.HasPrefix(o.Failure, windingDown) {
		f.t.Errorf("failure %q", o.Failure)
	}
	f.checkFailedWait(o)
	evs := f.wantEvents(events.RunWaiting, events.WindDownStarted, events.RunFailed)
	if runs, _ := Runs(f.taskDir, evs); len(runs) != 1 || runs[0].State != StateFailed {
		f.t.Errorf("runs %+v", runs)
	}
}

func TestSubagentReviewWhileWindingDown(t *testing.T) {
	f := newSubagentFixture(t)
	f.mustBegin()
	f.windDown()
	f.mustFinish("## Summary\n- Findings: 0 high, 0 medium, 0 low\n")
	if _, err := f.begin(); err == nil || !strings.HasPrefix(err.Error(), windingDown) || !strings.HasSuffix(err.Error(), ". Reply with this message and stop") {
		t.Errorf("begin: %v", err)
	}
	f.wantEvents(events.RunStarted, events.WindDownStarted, events.RunFinished)
	if exists(f.paths().Begin) {
		t.Error("a refused begin left something behind")
	}
	f.liftWindDown()
	f.mustBegin()
}

func TestFrozenRefusesRuns(t *testing.T) {
	f := newSubagentFixture(t)
	if _, err := task.Freeze(f.taskDir, "t1", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.begin(); err == nil || !strings.HasPrefix(err.Error(), "t1 is frozen since ") || !strings.HasSuffix(err.Error(), ". Reply with this message and stop") {
		t.Errorf("begin: %v", err)
	}
	f = newFixture(t, "")
	if _, err := task.Freeze(f.taskDir, "t1", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.run(`{}`, false); err == nil || !strings.HasPrefix(err.Error(), "t1 is frozen since ") || !strings.HasSuffix(err.Error(), "`mh task unfreeze t1` in another terminal") {
		t.Errorf("run: %v", err)
	}
	f.wantEvents(events.TaskFrozen)
}
