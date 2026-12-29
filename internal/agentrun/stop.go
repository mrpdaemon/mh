package agentrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/procx"
)

const (
	// defaultStopGrace leaves room for the harness's own grace period (headless.DefaultKillGrace) and the run's record.
	defaultStopGrace = 20 * time.Second
	stopPoll         = 100 * time.Millisecond
)

// getProc is a variable so that a test can make the check fail.
var getProc = procx.Get

// StopResult sorts the runs that Stop found active, each with its state afterwards.
// Several of them can be for the same --out file.
type StopResult struct {
	Stopped []RunStatus // ended: interrupted, or finished or failed if the run was faster
	Running []RunStatus // still active: its process outlived the grace period, or couldn't be checked or signaled
}

// Processes returns the runs that Stop would end, one per process. Runs leaves out
// one that a later run for the same --out file has replaced.
func Processes(taskDir string) ([]RunStatus, error) {
	log, err := events.Read(taskDir, 0)
	if err != nil {
		return nil, err
	}
	var runs []RunStatus
	for _, p := range runProcesses(taskDir, log.Events) {
		if p.running() {
			runs = append(runs, p.RunStatus)
		}
	}
	return runs, nil
}

// Stop ends the task's active runs with SIGTERM to each mh agent run, which stops
// its harness and records the run, and waits up to grace for them; 0 means 20
// seconds. It never sends SIGKILL, which would leave the harness running without
// mh. Reviews by subagents are left alone and aren't in the result: their process
// is the coordinator's harness. The result holds even when there's an error.
func Stop(ctx context.Context, taskDir string, grace time.Duration) (StopResult, error) {
	log, err := events.Read(taskDir, 0)
	if err != nil {
		return StopResult{}, err
	}
	// Not from Runs, which has only the last run of each --out file.
	active := slices.DeleteFunc(runProcesses(taskDir, log.Events), func(p runProcess) bool { return !p.running() })
	if len(active) == 0 {
		return StopResult{}, nil
	}
	if err := ctx.Err(); err != nil {
		res := StopResult{}
		for _, p := range active {
			res.Running = append(res.Running, p.RunStatus)
		}
		return res, err
	}

	var errs []error
	var signaled []procx.Proc
	for _, r := range active {
		p, err := getProc(r.pid)
		if err == nil {
			err = syscall.Kill(r.pid, syscall.SIGTERM)
		}
		switch {
		case err == nil:
			signaled = append(signaled, p)
		case !errors.Is(err, procx.ErrGone) && !errors.Is(err, syscall.ESRCH):
			errs = append(errs, fmt.Errorf("stopping the run for %s (process %d): %w", r.Out, r.pid, err))
		}
	}
	if grace == 0 {
		grace = defaultStopGrace
	}
	errs = append(errs, waitGone(ctx, signaled, grace))

	seen := log.Events[len(log.Events)-1].Seq
	if log, err = events.Read(taskDir, 0); err != nil {
		errs = append(errs, err)
		log = &events.Log{}
	}
	res := afterStop(taskDir, active, log.Events, seen)
	return res, errors.Join(errs...)
}

// afterStop sorts the processes that Stop found by whether they still run. evs
// is the log after the stop, and seen the last event from before it.
func afterStop(taskDir string, procs []runProcess, evs []events.Event, seen int64) StopResult {
	last := map[string]RunStatus{}
	runs, _ := Runs(taskDir, evs)
	for _, r := range runs {
		last[filepath.Base(r.Out)] = r
	}
	cancelled := map[string]bool{}
	for _, ev := range evs {
		var d events.RunFailedData
		if ev.Seq > seen && ev.Type == events.RunFailed && json.Unmarshal(ev.Data, &d) == nil && failedState(d.Reason) == StateInterrupted {
			cancelled[filepath.Base(d.Out)] = true
		}
	}
	res := StopResult{}
	for _, p := range procs {
		if procx.RunningSince(p.pid, p.At) {
			res.Running = append(res.Running, p.RunStatus)
			continue
		}
		// The end of a run doesn't say which process it was. If several ran for the
		// file and one was cancelled, they all count as interrupted.
		name := filepath.Base(p.Out)
		r, ok := last[name]
		if !ok || r.Active() || cancelled[name] && r.State != StateInterrupted {
			r = p.RunStatus
			r.State, r.Service = StateInterrupted, ""
		}
		res.Stopped = append(res.Stopped, r)
	}
	return res
}

// runProcess is an mh agent run process, with its run as of when it was logged.
type runProcess struct {
	RunStatus
	pid int
	// mayHaveEnded means that a run for the same --out has ended since. Its event
	// has no PID, so with several at once it can be another's.
	mayHaveEnded bool
}

// runProcesses returns every mh agent run process in the log, running or not.
func runProcesses(taskDir string, evs []events.Event) []runProcess {
	var procs []runProcess
	for _, ev := range evs {
		var d struct {
			events.RunStartedData
			Service string
		}
		state := StateRunning
		switch ev.Type {
		case events.RunWaiting:
			state = StateWaiting
		case events.RunStarted, events.RunFinished, events.RunFailed:
		default:
			continue
		}
		if json.Unmarshal(ev.Data, &d) != nil || d.Out == "" {
			continue
		}
		if ev.Type == events.RunFinished || ev.Type == events.RunFailed {
			for i := range procs {
				if filepath.Base(procs[i].Out) == filepath.Base(d.Out) {
					procs[i].mayHaveEnded = true
				}
			}
			continue
		}
		// A PID's last event is right: it's the same run's, or the PID is another process's now.
		procs = slices.DeleteFunc(procs, func(p runProcess) bool { return p.pid == d.PID })
		if d.RunAs != config.RunSubagent {
			procs = append(procs, runProcess{pid: d.PID, RunStatus: RunStatus{Out: relOut(taskDir, d.Out), Role: d.Role,
				Harness: d.Harness, Model: d.Model, State: state, Service: d.Service, At: ev.TS.Time}})
		}
	}
	return procs
}

// running reports whether the process still runs. One that can't be checked
// does, unless its run may have ended.
func (p runProcess) running() bool {
	if _, err := getProc(p.pid); err != nil {
		return !errors.Is(err, procx.ErrGone) && !p.mayHaveEnded
	}
	return procx.RunningSince(p.pid, p.At)
}

// waitGone waits up to d for the processes to end. It returns an error only if
// ctx is over first.
func waitGone(ctx context.Context, procs []procx.Proc, d time.Duration) error {
	timeout := time.After(d)
	for {
		procs = slices.DeleteFunc(procs, func(p procx.Proc) bool { return !procx.Running(p.PID, p.Start) })
		if len(procs) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout:
			return nil
		case <-time.After(stopPoll):
		}
	}
}
