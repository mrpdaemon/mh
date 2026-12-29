package agentrun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// envStopRun has the --out of the run that TestAgentRunProcess stands in for.
const envStopRun = "MH_TEST_STOP_RUN"

// TestAgentRunProcess does nothing by itself. In the process that startRun
// starts, it stands in for mh agent run, signals included.
func TestAgentRunProcess(t *testing.T) {
	out := os.Getenv(envStopRun)
	if out == "" {
		return
	}
	taskDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, taskDir: taskDir, record: out + ".prompt"}
	f.load()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	if _, err := Run(ctx, f.l, f.request(Request{Role: "reviewer", Out: out}, out+".script")); err != nil {
		t.Fatal(err)
	}
}

// startRun runs the reviewer in a process of its own and returns its PID.
func (f *fixture) startRun(out, script string) int {
	f.t.Helper()
	write(f.t, out+".script", script)
	log, err := os.Create(out + ".output")
	if err != nil {
		f.t.Fatal(err)
	}
	defer log.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestAgentRunProcess$")
	cmd.Dir, cmd.Env = f.taskDir, append(os.Environ(), envStopRun+"="+out)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM) // not SIGKILL, so that it stops its agent too
		_ = cmd.Wait()
		if f.t.Failed() {
			f.t.Logf("output of the run for %s:\n%s", out, read(f.t, log.Name()))
		}
	})
	return cmd.Process.Pid
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(interval) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for: %s", what)
		}
	}
}

// waitPID waits for the PID that the fake agent writes to path.
func waitPID(t *testing.T, path string) (pid int) {
	t.Helper()
	waitFor(t, "PID in "+path, func() bool {
		b, _ := os.ReadFile(path)
		var err error
		pid, err = strconv.Atoi(string(b))
		return err == nil
	})
	return pid
}

// logRun logs the start of a review in process pid and returns the task's folder.
func logRun(t *testing.T, at time.Time, runAs string, pid int) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, task.MetaDir), 0o755); err != nil {
		t.Fatal(err)
	}
	ev := runEvent(t, at, events.RunStarted, events.RunStartedData{Role: "reviewer", RunAs: runAs, Out: filepath.Join(dir, "notes", "r.md"), PID: pid})
	if err := events.Append(dir, ev); err != nil {
		t.Fatal(err)
	}
	return dir
}

func wantOuts(t *testing.T, what string, runs []RunStatus, state string, outs ...string) {
	t.Helper()
	got := map[string]bool{}
	for _, r := range runs {
		got[r.Out] = true
		if r.State != state {
			t.Errorf("%s: %s is %s, want %s", what, r.Out, r.State, state)
		}
	}
	for _, out := range outs {
		if !got[out] {
			t.Errorf("%s: no %s in %+v", what, out, runs)
		}
	}
	if len(runs) != len(outs) {
		t.Errorf("%s: %+v, want %q", what, runs, outs)
	}
}

func TestStop(t *testing.T) {
	f := newFixture(t, "")
	ended := f.startRun(f.out(), `{}`) // by itself, so Stop leaves it out
	waitFor(t, "end of the first run", func() bool { return !alive(ended) })
	notes := filepath.Join(f.taskDir, "notes")
	var pids []int
	for _, name := range []string{"a", "b"} {
		child := filepath.Join(f.root, name+".pid")
		pids = append(pids, f.startRun(filepath.Join(notes, name+".md"), `{"delay":"60s","child_pid_file":"`+child+`"}`), waitPID(t, child))
	}
	res, err := Stop(context.Background(), f.taskDir, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantOuts(t, "stopped", res.Stopped, StateInterrupted, "notes/a.md", "notes/b.md")
	wantOuts(t, "running", res.Running, "")
	for _, pid := range pids {
		if alive(pid) {
			t.Errorf("process %d still runs", pid)
		}
	}
	for _, name := range []string{"a.md", "b.md"} {
		if rec := readRecord(t, StatePaths(f.taskDir, name).Record); rec.Failure != "cancelled" {
			t.Errorf("record of %s: %+v", name, rec)
		}
	}
	if res, err := Stop(context.Background(), f.taskDir, 0); err != nil || len(res.Stopped)+len(res.Running) > 0 {
		t.Errorf("stopping again: %+v, %v", res, err)
	}
}

// Two runs for the same --out: the later one hides the first in Runs, and the
// first one's end hides the later.
func TestStopRunsForSameOut(t *testing.T) {
	for _, firstEnds := range []bool{false, true} {
		t.Run(fmt.Sprintf("first ends: %v", firstEnds), func(t *testing.T) {
			f := newFixture(t, "")
			child := func(name string) (path, script string) {
				path = filepath.Join(f.root, name+".pid")
				return path, `{"delay":"60s","child_pid_file":"` + path + `"}`
			}
			path, script := child("first")
			gate := filepath.Join(f.root, "gate")
			if firstEnds {
				script = `{"commands":["printf %s $$ >'` + path + `'; until test -e '` + gate + `'; do sleep 0.05; done"]}`
			}
			first := f.startRun(f.out(), script)
			waitPID(t, path) // it has read its script, which the second run's replaces
			path, script = child("second")
			second := f.startRun(f.out(), script)
			agent := waitPID(t, path)
			want := []string{"notes/review.md", "notes/review.md"}
			if firstEnds {
				write(t, gate, "")
				waitFor(t, "end of the first run", func() bool { return !alive(first) })
				if runs, _ := Runs(f.taskDir, f.runEvents()); len(runs) != 1 || runs[0].State != StateFinished {
					t.Fatalf("runs %+v", runs)
				}
				want = want[:1]
			}
			procs, err := Processes(f.taskDir)
			if err != nil {
				t.Fatal(err)
			}
			wantOuts(t, "processes", procs, StateRunning, want...)

			res, err := Stop(context.Background(), f.taskDir, 0)
			if err != nil {
				t.Fatal(err)
			}
			wantOuts(t, "stopped", res.Stopped, StateInterrupted, want...)
			wantOuts(t, "running", res.Running, "")
			if procs, err := Processes(f.taskDir); err != nil || len(procs) != 0 {
				t.Errorf("processes after the stop: %+v, %v", procs, err)
			}
			for _, pid := range []int{first, second, agent} {
				if alive(pid) {
					t.Errorf("process %d still runs", pid)
				}
			}
		})
	}
}

func TestAfterStop(t *testing.T) {
	testutil.Env(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	live, _ := testutil.Sleeper(t)
	gone, stop := testutil.Sleeper(t)
	stop()
	gone2, stop := testutil.Sleeper(t)
	stop()
	const finished, cancelled = "", "cancelled"
	for _, tc := range []struct {
		name             string
		pids             []int
		ends             []string // reasons, during the stop
		stopped, running string   // states
	}{
		{"finished first", []int{gone}, []string{finished}, "[finished]", "[]"},
		{"failed first", []int{gone}, []string{"exit status 3"}, "[failed]", "[]"},
		{"cancelled", []int{gone}, []string{cancelled}, "[interrupted]", "[]"},
		{"gone without a word", []int{gone}, nil, "[interrupted]", "[]"},
		{"one finished last", []int{gone, gone2}, []string{cancelled, finished}, "[interrupted interrupted]", "[]"},
		{"both finished", []int{gone, gone2}, []string{finished, finished}, "[finished finished]", "[]"},
		{"the later one runs on", []int{gone, live}, []string{cancelled}, "[interrupted]", "[running]"},
		{"the earlier one runs on", []int{live, gone}, []string{finished}, "[finished]", "[running]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const out = "/t1/notes/r.md"
			var evs []events.Event
			add := func(typ string, data any) {
				ev := runEvent(t, now, typ, data)
				ev.Seq = int64(len(evs) + 1)
				evs = append(evs, ev)
			}
			add(events.RunFailed, events.RunFailedData{Out: out, Reason: cancelled}) // an earlier run's, which doesn't count
			for _, pid := range tc.pids {
				add(events.RunStarted, events.RunStartedData{Role: "reviewer", Out: out, PID: pid})
			}
			seen := int64(len(evs))
			procs := runProcesses("/t1", evs)
			for _, reason := range tc.ends {
				if reason == finished {
					add(events.RunFinished, events.RunFinishedData{Out: out})
				} else {
					add(events.RunFailed, events.RunFailedData{Out: out, Reason: reason})
				}
			}
			states := func(runs []RunStatus) string {
				s := []string{}
				for _, r := range runs {
					s = append(s, r.State)
				}
				return fmt.Sprint(s)
			}
			res := afterStop(t.TempDir(), procs, evs, seen)
			if got := states(res.Stopped); got != tc.stopped {
				t.Errorf("stopped %s, want %s", got, tc.stopped)
			}
			if got := states(res.Running); got != tc.running {
				t.Errorf("running %s, want %s", got, tc.running)
			}
		})
	}
}

// The file's last review was a subagent's, which doesn't make this run one.
func TestStopWaitingRun(t *testing.T) {
	f := newServiceFixture(t, `exec sleep 100`)
	saveRecord(t, f.taskDir, Record{Role: "reviewer", RunAs: "subagent", Out: f.out(), Finished: time.Now().Add(-time.Minute)})
	release, err := f.services().Acquire(context.Background(), []string{"a"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	pid := f.startRun(f.out(), `{}`)
	f.waitEvents(1)
	res, err := Stop(context.Background(), f.taskDir, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantOuts(t, "stopped", res.Stopped, StateInterrupted, "notes/review.md")
	wantOuts(t, "running", res.Running, "")
	if alive(pid) {
		t.Errorf("process %d still runs", pid)
	}
	f.wantEvents(events.RunWaiting, events.RunFailed)
}

func TestStopSignalsNoOtherProcess(t *testing.T) {
	testutil.Env(t)
	for _, tc := range []struct {
		name  string
		runAs string
		ago   time.Duration
		then  string // run_as of another run that's logged with the PID
	}{
		{"a subagent's harness", "subagent", 0, ""},
		{"a reused PID", "process", time.Hour, ""},
		{"a run's PID that a subagent's harness has now", "process", 0, "subagent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pid, _ := testutil.Sleeper(t)
			dir := logRun(t, time.Now().Add(-tc.ago), tc.runAs, pid)
			if tc.then != "" {
				data := events.RunStartedData{Role: "reviewer", RunAs: tc.then, Out: filepath.Join(dir, "notes", "s.md"), PID: pid}
				if err := events.Append(dir, runEvent(t, time.Now(), events.RunStarted, data)); err != nil {
					t.Fatal(err)
				}
			}
			if res, err := Stop(context.Background(), dir, time.Second); err != nil || len(res.Stopped)+len(res.Running) > 0 {
				t.Errorf("got %+v, %v", res, err)
			}
			if !alive(pid) {
				t.Error("the process was signaled")
			}
		})
	}
}

func TestStopUncheckedProcess(t *testing.T) {
	testutil.Env(t)
	pid, _ := testutil.Sleeper(t)
	dir := logRun(t, time.Now(), "process", pid)
	errCheck := errors.New("can't tell")
	t.Cleanup(func() { getProc = procx.Get })
	getProc = func(int) (procx.Proc, error) { return procx.Proc{}, errCheck }
	res, err := Stop(context.Background(), dir, time.Second)
	if !errors.Is(err, errCheck) {
		t.Errorf("error %v", err)
	}
	wantOuts(t, "stopped", res.Stopped, "")
	wantOuts(t, "running", res.Running, StateRunning, "notes/r.md")
	if !alive(pid) {
		t.Error("the process was signaled")
	}

	// Otherwise every run that ever ended would be reported.
	if err := events.Append(dir, runEvent(t, time.Now(), events.RunFinished, events.RunFinishedData{Out: "notes/r.md"})); err != nil {
		t.Fatal(err)
	}
	if res, err := Stop(context.Background(), dir, time.Second); err != nil || len(res.Stopped)+len(res.Running) > 0 {
		t.Errorf("after its end: %+v, %v", res, err)
	}
}

func TestStopSurvivor(t *testing.T) {
	testutil.Env(t)
	marker := filepath.Join(t.TempDir(), "signaled")
	pid := sessiontest.Start(t, `trap 'touch "$1"' TERM; echo ready; while :; do sleep 0.05; done`, marker)
	dir := logRun(t, time.Now(), "process", pid)
	check := func(res StopResult) {
		t.Helper()
		wantOuts(t, "stopped", res.Stopped, "")
		wantOuts(t, "running", res.Running, StateRunning, "notes/r.md")
		if !alive(pid) {
			t.Fatal("the process is gone")
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := Stop(ctx, dir, time.Minute)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("already cancelled: error %v", err)
	}
	check(res)
	time.Sleep(200 * time.Millisecond)
	if exists(marker) {
		t.Error("already cancelled: the process was signaled")
	}

	if res, err = Stop(context.Background(), dir, 300*time.Millisecond); err != nil {
		t.Errorf("out of time: error %v", err)
	}
	check(res)
	waitFor(t, "signal", func() bool { return exists(marker) })

	ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if res, err = Stop(ctx, dir, time.Minute); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("cancelled while waiting: error %v", err)
	}
	check(res)
}
