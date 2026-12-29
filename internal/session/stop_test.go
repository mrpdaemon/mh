package session

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const (
	obedient = `echo ready; exec sleep 60`
	stubborn = `trap "" TERM; echo ready; exec sleep 60`
	// Outlives SIGTERM too, but says when it arrives.
	reporting = `trap "echo term" TERM; echo ready; while :; do sleep 0.05; done`
)

type child struct {
	procx.Proc
	cmd *exec.Cmd
	out *bufio.Reader
}

// start runs a shell script in its own process group, and returns once it
// prints "ready". The group is killed when the test ends.
func start(t *testing.T, script string) *child {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := &child{cmd: cmd, out: bufio.NewReader(out)}
	t.Cleanup(func() {
		if cmd.ProcessState == nil { // not reaped, so its PID can't be another's
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Wait()
		}
	})
	if got := c.line(t); got != "ready" {
		t.Fatalf("the child printed %q", got)
	}
	if c.Proc, err = procx.Get(cmd.Process.Pid); err != nil {
		t.Fatal(err)
	}
	return c
}

func (c *child) line(t *testing.T) string {
	t.Helper()
	s, err := c.out.ReadString('\n')
	if err != nil && err != io.EOF {
		t.Error(err)
	}
	return s[:max(len(s)-1, 0)]
}

// killedBy reaps the child, which must have been stopped, and returns the signal.
func (c *child) killedBy(t *testing.T) syscall.Signal {
	t.Helper()
	if c.running() {
		t.Fatalf("process %d still runs", c.PID)
	}
	_ = c.cmd.Wait()
	return c.cmd.ProcessState.Sys().(syscall.WaitStatus).Signal()
}

func (c *child) running() bool { return procx.Running(c.PID, c.Start) }

// Outcomes of Stop's process check.
type check func(procx.Proc, error) (procx.Proc, error)

var errCheck = errors.New("can't tell")

func passes(p procx.Proc, err error) (procx.Proc, error) { return p, err }

func fails(procx.Proc, error) (procx.Proc, error) { return procx.Proc{}, errCheck }

// reused finds another process under the PID.
func reused(p procx.Proc, err error) (procx.Proc, error) {
	p.Start = t0.AddDate(-1, 0, 0)
	return p, err
}

// stubChecks sets the outcomes of Stop's checks of pid, in order. The last one
// repeats. With a grace period under pollInterval, the checks are: before
// SIGTERM, once while waiting, before SIGKILL, and then while waiting again.
func stubChecks(t *testing.T, pid int, checks ...check) {
	t.Helper()
	t.Cleanup(func() { getProc = procx.Get })
	getProc = func(p int) (procx.Proc, error) {
		if p != pid {
			return procx.Get(p)
		}
		c := checks[0]
		if len(checks) > 1 {
			checks = checks[1:]
		}
		return c(procx.Get(p))
	}
}

func stop(t *testing.T, dir string, o StopOptions) *StopResult {
	t.Helper()
	res, err := Stop(t.Context(), dir, "fix-foo", o)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func wantResult(t *testing.T, res *StopResult, stopped, forced, unverified, running string) {
	t.Helper()
	got := [4]string{ids(res.Stopped), ids(res.Forced), ids(res.Unverified), ids(res.Running)}
	if want := [4]string{stopped, forced, unverified, running}; got != want {
		t.Errorf("stopped, forced, unverified, running: %q, want %q", got, want)
	}
}

func TestStop(t *testing.T) {
	testutil.Env(t)
	dir := newTask(t)
	a, b := start(t, obedient), start(t, stubborn)
	put(t, dir, "a", t0.Add(time.Hour), a.Proc)
	put(t, dir, "b", t0, b.Proc)
	put(t, dir, "dead", t0, procx.Proc{})
	const grace = 300 * time.Millisecond
	began := time.Now()
	res := stop(t, dir, StopOptions{Grace: grace})
	if d := time.Since(began); d < grace {
		t.Errorf("SIGKILL after %v", d)
	}
	wantResult(t, res, "a b", "", "", "")
	if sig := a.killedBy(t); sig != syscall.SIGTERM {
		t.Errorf("a: %v", sig)
	}
	if sig := b.killedBy(t); sig != syscall.SIGKILL {
		t.Errorf("b: %v", sig)
	}
	for _, r := range append(res.Stopped, load(t, dir, "a"), load(t, dir, "b")) {
		if r.EndReason != ReasonStopped || time.Since(r.Ended).Abs() > time.Minute {
			t.Errorf("%+v", r)
		}
	}
	wantLogged(t, dir, `session.ended a {"reason":"stopped"}`, `session.ended b {"reason":"stopped"}`)

	wantResult(t, stop(t, dir, StopOptions{}), "", "", "", "")
}

func TestStopNeverSignalsAnotherProcess(t *testing.T) {
	testutil.Env(t)
	dir := newTask(t)
	c := start(t, obedient)
	put(t, dir, "s", t0, procx.Proc{PID: c.PID, Start: c.Start.Add(-time.Hour)})
	wantResult(t, stop(t, dir, StopOptions{Force: true}), "", "", "", "")

	if !c.running() {
		t.Error("it was signaled")
	}
	wantLogged(t, dir)
}

func TestStopPIDReusedMeanwhile(t *testing.T) {
	testutil.Env(t)
	for _, tt := range []struct {
		name, script string
		checks       []check
	}{
		{"before SIGTERM", obedient, []check{reused}},
		{"while waiting", stubborn, []check{passes, reused}},
		{"before SIGKILL", stubborn, []check{passes, passes, reused}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := newTask(t)
			c := start(t, tt.script)
			put(t, dir, "s", t0, c.Proc)
			stubChecks(t, c.PID, tt.checks...)
			wantResult(t, stop(t, dir, StopOptions{Grace: time.Millisecond}), "s", "", "", "")
			time.Sleep(50 * time.Millisecond) // for a wrong signal to arrive
			if !c.running() {
				t.Error("it was signaled")
			}
			wantLogged(t, dir, `session.ended s {"reason":"stopped"}`)
		})
	}
}

func TestStopCheckFailsBeforeSIGKILL(t *testing.T) {
	testutil.Env(t)
	dir := newTask(t)
	c := start(t, stubborn)
	put(t, dir, "s", t0, c.Proc)
	stubChecks(t, c.PID, passes, fails, fails, reused) // the last one ends the wait
	res, err := Stop(t.Context(), dir, "fix-foo", StopOptions{Grace: time.Millisecond})
	if !errors.Is(err, errCheck) {
		t.Errorf("got %v, want the failed check", err)
	}
	wantResult(t, res, "s", "", "", "")
	if !c.running() {
		t.Error("it was killed")
	}
}

func TestStopUnverified(t *testing.T) {
	testutil.Env(t)
	dir := newTask(t)
	c := start(t, obedient)
	stubChecks(t, c.PID, fails)
	put(t, dir, "failing", t0, c.Proc)
	raw(t, dir, "unknown", "started = 2026-12-20T17:00:00Z\n")

	wantResult(t, stop(t, dir, StopOptions{}), "", "", "failing unknown", "")
	wantLogged(t, dir)
	wantResult(t, stop(t, dir, StopOptions{Force: true}), "", "failing unknown", "", "")
	wantResult(t, stop(t, dir, StopOptions{Force: true}), "", "", "", "")
	if !c.running() {
		t.Error("it was signaled")
	}
	if r := load(t, dir, "unknown"); r.EndReason != ReasonStopped {
		t.Errorf("%+v", r)
	}
	wantLogged(t, dir, `session.ended failing {"reason":"stopped"}`, `session.ended unknown {"reason":"stopped"}`)
}

// The SessionEnd hook runs while Stop waits, so Stop can't hold the lock then.
func TestStopAfterSessionEnd(t *testing.T) {
	testutil.Env(t)
	dir := newTask(t)
	c := start(t, reporting)
	put(t, dir, "s", t0, c.Proc)
	done := make(chan error)
	go func() {
		c.line(t)
		err := Update(dir, "s", func(r *Record, _ bool) (bool, error) { return r.End("other", time.Now()), nil })
		done <- errors.Join(err, c.cmd.Process.Kill())
	}()
	res := stop(t, dir, StopOptions{})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	wantResult(t, res, "s", "", "", "")
	if r := res.Stopped[0]; r.EndReason != "other" {
		t.Errorf("%+v", r)
	}
	wantLogged(t, dir)
}

func TestStopSessionResumedMeanwhile(t *testing.T) {
	testutil.Env(t)
	dir := newTask(t)
	c, next := start(t, reporting), start(t, obedient)
	put(t, dir, "s", t0, c.Proc)
	done := make(chan error)
	go func() {
		c.line(t)
		err := Update(dir, "s", func(r *Record, _ bool) (bool, error) {
			r.PID, r.PIDStart = next.PID, next.Start
			return true, nil
		})
		done <- errors.Join(err, c.cmd.Process.Kill())
	}()
	res := stop(t, dir, StopOptions{})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	wantResult(t, res, "", "", "", "s")
	if r := load(t, dir, "s"); !r.Live() || !next.running() {
		t.Errorf("the resumed session was ended: %+v", r)
	}
	wantLogged(t, dir)
}

// A hook records the PID of an unverified session while Stop waits for another.
func TestStopForceSessionIdentifiedMeanwhile(t *testing.T) {
	testutil.Env(t)
	dir := newTask(t)
	c, found := start(t, reporting), start(t, obedient)
	put(t, dir, "known", t0, c.Proc)
	raw(t, dir, "unknown", "started = 2026-12-20T17:00:00Z\n")
	done := make(chan error)
	go func() {
		c.line(t)
		err := Update(dir, "unknown", func(r *Record, _ bool) (bool, error) {
			r.PID, r.PIDStart = found.PID, found.Start
			return true, nil
		})
		done <- errors.Join(err, c.cmd.Process.Kill())
	}()
	res := stop(t, dir, StopOptions{Force: true})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	wantResult(t, res, "known", "", "", "unknown")
	if !found.running() {
		t.Error("it was signaled")
	}
	wantLogged(t, dir, `session.ended known {"reason":"stopped"}`)
}

func TestStopFromInside(t *testing.T) {
	testutil.Env(t)
	dir := newTask(t)
	c, other := start(t, `sleep 60 & echo ready; echo $!; wait`), start(t, obedient)
	put(t, dir, "own", t0, c.Proc)
	put(t, dir, "other", t0.Add(time.Hour), other.Proc)
	inner, err := strconv.Atoi(c.line(t))
	if err != nil {
		t.Fatal(err)
	}
	live, err := Live(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := Inside(live, inner); err != nil || r == nil || r.ID != "own" {
		t.Errorf("inside %+v, %v", r, err)
	}
	if r, err := Inside(live, 0); err != nil || r != nil {
		t.Errorf("the test runs inside %+v, %v", r, err)
	}
	for _, force := range []bool{false, true} {
		if res, err := Stop(t.Context(), dir, "fix-foo", StopOptions{Caller: inner, Force: force}); err == nil || res != nil {
			t.Errorf("force %v: got %+v, %v", force, res, err)
		}
	}
	if !c.running() || !other.running() {
		t.Error("something was signaled")
	}
	wantLogged(t, dir)
}

func TestStopCanceled(t *testing.T) {
	testutil.Env(t)
	dir := newTask(t)
	c := start(t, reporting)
	put(t, dir, "s", t0, c.Proc)
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		c.line(t)
		cancel()
	}()
	res, err := Stop(ctx, dir, "fix-foo", StopOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	wantResult(t, res, "", "", "", "s")
	if res, err := Stop(ctx, dir, "fix-foo", StopOptions{}); !errors.Is(err, context.Canceled) || res != nil {
		t.Errorf("canceled before: %+v, %v", res, err)
	}
	if !c.running() {
		t.Error("it was killed")
	}
	wantLogged(t, dir)
}
