package session

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"syscall"
	"time"

	"github.com/mrpdaemon/mh/internal/procx"
)

const (
	defaultGrace = 10 * time.Second
	killWait     = 2 * time.Second
	pollInterval = 100 * time.Millisecond
)

// getProc is a variable so that a test can make the check fail.
var getProc = procx.Get

// StopOptions are Stop's settings. The zero value is ready to use.
type StopOptions struct {
	Grace  time.Duration // between SIGTERM and SIGKILL; 0 means 10 seconds
	Caller int           // PID of the process asking for the stop; 0 means this one
	Force  bool          // mark sessions with an unverified process ended
}

// StopResult sorts the sessions that were live.
type StopResult struct {
	Stopped    []*Record // their process is gone
	Forced     []*Record // marked ended because of Force, without a signal
	Unverified []*Record // not touched: mh can't tell which process they are
	Running    []*Record // still running, despite the signals
}

// Done reports whether every session was stopped, or forced.
func (r *StopResult) Done() bool { return len(r.Unverified) == 0 && len(r.Running) == 0 }

// Stop ends the live sessions of the task with full name task: SIGTERM, then
// SIGKILL after the grace period. It refuses, with a nil result, when the caller
// runs inside one of them. Any other result holds even when there's an error.
func Stop(ctx context.Context, taskDir, task string, o StopOptions) (*StopResult, error) {
	live, err := Live(taskDir)
	if err != nil {
		return nil, err
	}
	if err := refuseOwn(live, o.Caller); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	res := &StopResult{}
	var errs []error
	var waiting, unverified []*Record
	for _, r := range live {
		running, err := verify(r)
		if err != nil {
			unverified = append(unverified, r)
			continue
		}
		if running {
			errs = append(errs, kill(r.PID, syscall.SIGTERM))
		}
		waiting = append(waiting, r)
	}

	grace := o.Grace
	if grace == 0 {
		grace = defaultGrace
	}
	left := waitGone(ctx, waiting, grace)
	if ctx.Err() == nil {
		for _, r := range left {
			if running, err := verify(r); err != nil {
				errs = append(errs, fmt.Errorf("not sending SIGKILL: %w", err))
			} else if running {
				errs = append(errs, kill(r.PID, syscall.SIGKILL))
			}
		}
		left = waitGone(ctx, left, killWait)
	}
	if ctx.Err() != nil { // the wait broke off, some time after its last check
		left = dropGone(left)
	}
	if len(left) > 0 {
		errs = append(errs, ctx.Err())
	}

	for _, r := range waiting {
		if slices.Contains(left, r) {
			res.Running = append(res.Running, r)
			continue
		}
		cur, err := endStopped(taskDir, task, r)
		errs = append(errs, err)
		if cur.Live() { // resumed in another process meanwhile
			res.Running = append(res.Running, cur)
		} else {
			res.Stopped = append(res.Stopped, cur)
		}
	}
	for _, r := range unverified {
		if !o.Force {
			res.Unverified = append(res.Unverified, r)
			continue
		}
		cur, err := endStopped(taskDir, task, r)
		errs = append(errs, err)
		switch {
		case !cur.Live():
			res.Forced = append(res.Forced, cur)
		case cur.runs(r.proc()):
			res.Unverified = append(res.Unverified, cur)
		default: // its process became known, or changed, meanwhile
			res.Running = append(res.Running, cur)
		}
	}
	return res, errors.Join(errs...)
}

// refuseOwn fails when caller runs inside one of the sessions, since stopping
// that one would end the caller halfway.
func refuseOwn(live []*Record, caller int) error {
	r, err := Inside(live, caller)
	if err == nil && r != nil {
		return fmt.Errorf("this command runs inside session %s (process %d), which it would stop; run it from another terminal", r.ID, r.PID)
	}
	return err
}

// Inside returns the live session whose process is caller or an ancestor of it,
// or nil. A caller of 0 is this process. It checks every ancestor, because
// something like make can be in between.
func Inside(live []*Record, caller int) (*Record, error) {
	if len(live) == 0 {
		return nil, nil
	}
	if caller == 0 {
		caller = os.Getpid()
	}
	p, err := getProc(caller)
	for err == nil {
		if r := ByProcess(live, p); r != nil {
			return r, nil
		}
		if p.PPID <= 1 {
			return nil, nil
		}
		p, err = getProc(p.PPID)
	}
	if errors.Is(err, procx.ErrGone) {
		return nil, nil
	}
	return nil, fmt.Errorf("checking which session this command runs in: %w", err)
}

// verify reports whether r's process still runs. Unlike procx.Running, it
// returns an error when it can't tell, so that no other process is signaled.
func verify(r *Record) (bool, error) {
	if r.PID == 0 {
		return false, errors.New("unknown process")
	}
	p, err := getProc(r.PID)
	if errors.Is(err, procx.ErrGone) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return r.runs(p), nil
}

func kill(pid int, sig syscall.Signal) error {
	if err := syscall.Kill(pid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("signaling process %d: %w", pid, err)
	}
	return nil
}

// dropGone removes the records whose process is gone from recs. A failed check
// doesn't count as gone.
func dropGone(recs []*Record) []*Record {
	return slices.DeleteFunc(recs, func(r *Record) bool {
		running, err := verify(r)
		return err == nil && !running
	})
}

// waitGone waits up to d for the processes of recs, and returns the records
// whose process still ran at the last check.
func waitGone(ctx context.Context, recs []*Record, d time.Duration) []*Record {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	left := slices.Clone(recs)
	for {
		left = dropGone(left)
		if len(left) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return left
		case <-time.After(pollInterval):
		}
	}
}

// endStopped ends r's session and returns its current record. It changes
// nothing if its SessionEnd came first, or if it has moved to another process.
func endStopped(taskDir, task string, r *Record) (*Record, error) {
	cur := r
	err := withLock(taskDir, func() error {
		saved, err := read(taskDir, r.ID)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		cur = saved
		ended := !cur.Ended.IsZero() && !cur.Ended.Equal(r.Ended) // r can have been restarted
		if ended || !cur.runs(r.proc()) {
			return nil
		}
		return end(taskDir, task, cur, ReasonStopped)
	})
	return cur, err
}
