package agentrun

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/harness/headless"
	"github.com/mrpdaemon/mh/internal/procx"
)

// Run states.
const (
	StateWaiting     = "waiting" // for a service, before the harness starts
	StateRunning     = "running"
	StateFinished    = "finished"
	StateFailed      = "failed"
	StateInterrupted = "interrupted" // ended by a signal, or started, never finished, and its process is gone
)

// RunStatus is the last known state of the runs for one --out file.
type RunStatus struct {
	Out      string           `json:"out"` // relative to the task folder when inside it
	Role     string           `json:"role"`
	Harness  string           `json:"harness,omitempty"` // empty when unknown, as while waiting
	Model    string           `json:"model,omitempty"`
	State    string           `json:"state"`
	Service  string           `json:"service,omitempty"` // what a waiting run waits for
	Findings *events.Findings `json:"findings"`          // nil when unknown
	Reason   string           `json:"reason,omitempty"`
	Limit    *events.Limit    `json:"limit,omitempty"` // set if a failed run's harness is out of usage
	At       time.Time        `json:"at"`
	// LimitEnds is when Limit stops counting, zero if unknown: at its reset, or
	// earlier if a newer run of the same harness and model says so.
	LimitEnds time.Time `json:"-"`
}

// Active reports whether the run hasn't ended.
func (r RunStatus) Active() bool { return r.State == StateRunning || r.State == StateWaiting }

// Activity is the state in words, as in "waiting for <service>".
func (r RunStatus) Activity() string {
	if r.State == StateWaiting {
		return "waiting for " + r.Service
	}
	return r.State
}

// Runs returns the last state of each --out file, newest first, from the
// task's events and its run records, whichever is later. Records cover runs
// from before the event log and events that couldn't be appended.
func Runs(taskDir string, evs []events.Event) (runs []RunStatus, warnings []string) {
	// Processes are checked before the records are read, so a run that ends in
	// between shows its record instead of reading as interrupted.
	last, usage := loggedRuns(taskDir, evs)
	recorded, warnings := recordedRuns(taskDir)
	for name, rec := range recorded {
		ev, logged := last[name]
		switch {
		case !logged || rec.At.After(ev.At):
			last[name] = rec
		case ev.Role == "":
			ev.Role = rec.Role
			if ev.Harness == "" {
				ev.Harness, ev.Model = rec.Harness, rec.Model
			}
			last[name] = ev
		}
	}
	runs = make([]RunStatus, 0, len(last))
	for _, r := range last {
		runs = append(runs, r)
	}
	slices.SortFunc(runs, func(a, b RunStatus) int {
		return cmp.Or(b.At.Compare(a.At), strings.Compare(a.Out, b.Out))
	})
	usage = append(usage, runs...)
	for i, r := range runs {
		if r.Limit != nil {
			runs[i].LimitEnds = limitEnd(r, usage)
		}
	}
	return runs, warnings
}

// loggedRuns takes the last run.* event of each --out file, keyed by file
// name like the state files. usage has every run that finished or hit a usage
// limit, also those that a later run of the same --out replaced in last.
func loggedRuns(taskDir string, evs []events.Event) (last map[string]RunStatus, usage []RunStatus) {
	last = map[string]RunStatus{}
	pids := map[string]int{}
	for _, ev := range evs {
		var state string
		switch ev.Type {
		case events.RunWaiting:
			state = StateWaiting
		case events.RunStarted:
			state = StateRunning
		case events.RunFinished:
			state = StateFinished
		case events.RunFailed: // its reason decides, below
		default:
			continue
		}
		var d struct {
			Out, Role, Harness, Model, Service, Reason string
			PID                                        int
			Findings                                   *events.Findings
			Limit                                      *events.Limit
		}
		if err := json.Unmarshal(ev.Data, &d); err != nil || d.Out == "" {
			continue // an oversized event is stored without its data
		}
		switch ev.Type {
		case events.RunFailed:
			state = failedState(d.Reason)
		case events.RunWaiting:
			d.Reason = "" // why it waits, not why it failed
		}
		name := filepath.Base(d.Out)
		// Only run.waiting and run.started have the role.
		role := cmp.Or(d.Role, last[name].Role)
		// run.finished and older run.failed events have no harness. A waiting run's may differ from the last run's.
		if d.Harness == "" && ev.Type != events.RunWaiting {
			d.Harness, d.Model = last[name].Harness, last[name].Model
		}
		last[name] = RunStatus{Out: relOut(taskDir, d.Out), Role: role, Harness: d.Harness, Model: d.Model, State: state,
			Service: d.Service, Findings: d.Findings, Reason: d.Reason, Limit: d.Limit, At: ev.TS.Time}
		pids[name] = d.PID
		if state == StateFinished || d.Limit != nil {
			usage = append(usage, last[name])
		}
	}
	for name, r := range last {
		if r.Active() && !procx.RunningSince(pids[name], r.At) {
			r.State, r.Service = StateInterrupted, ""
			last[name] = r
		}
	}
	return last, usage
}

// failedState is the state of a run that ended with reason.
func failedState(reason string) string {
	if reason == headless.Cancelled {
		return StateInterrupted
	}
	return StateFailed
}

func recordedRuns(taskDir string) (runs map[string]RunStatus, warnings []string) {
	runs = map[string]RunStatus{}
	dir := runsDir(taskDir)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		warnings = append(warnings, "reading the run records: "+err.Error())
	}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), recordExt)
		if !ok {
			continue
		}
		var rec Record
		_, err := toml.DecodeFile(filepath.Join(dir, e.Name()), &rec)
		if err == nil && (rec.Out == "" || rec.Finished.IsZero()) {
			err = errors.New("out or finished is missing")
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("run record %s: %v", e.Name(), err))
			continue
		}
		// Events have milliseconds, and a run's event is logged just after this time.
		r := RunStatus{Out: relOut(taskDir, rec.Out), Role: rec.Role, Harness: rec.Harness, Model: rec.Model, State: StateFinished,
			Limit: rec.Limit, At: rec.Finished.UTC().Truncate(time.Millisecond)}
		if rec.Failure != "" {
			r.State, r.Reason = failedState(rec.Failure), events.Truncate(rec.Failure, maxReason)
		}
		runs[name] = r
	}
	return runs, warnings
}

// relOut returns out relative to the task folder, or as it is when it's elsewhere.
func relOut(taskDir, out string) string {
	if rel, err := filepath.Rel(taskDir, out); err == nil && filepath.IsLocal(rel) {
		return rel
	}
	// The run may have been started through a symlink to the task folder.
	notes := filepath.Dir(out)
	a, errA := os.Stat(taskDir)
	b, errB := os.Stat(filepath.Dir(notes))
	if errA == nil && errB == nil && os.SameFile(a, b) {
		return filepath.Join(filepath.Base(notes), filepath.Base(out))
	}
	return out
}
