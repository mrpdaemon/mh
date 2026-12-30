// Package down winds tasks down: it marks them, so that mh starts nothing in
// them, waits for what runs, and stops their coordinators.
package down

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/history"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
)

// Tests shorten these.
var (
	pollInterval = time.Second
	// The delays leave the harness time to wake the coordinator with a result that
	// just arrived. A session's record has whole seconds, so idleDelay has one more.
	idleDelay = 3*time.Second + time.Second
	runDelay  = 10 * time.Second
	// paneWait is how long the shell may take to get its pane back.
	paneWait = 2 * time.Second
)

type Options struct {
	// Wait is how long running agents and turns get. 0 stops everything at once.
	Wait time.Duration
	// Tasks are the tasks to wind down, or nil for every managed one.
	Tasks []*task.Entry
	// Progress gets a line whenever a task waits for something else, and the warnings.
	Progress io.Writer
	// Pane looks at the task's coordinator pane.
	Pane func(ctx context.Context, name, taskDir string) (Pane, error)
	// InCoordinator reports whether the task's coordinator, or an agent of it, runs mh,
	// though mh has no session of it.
	InCoordinator func(e *task.Entry) bool
}

// Pane is what the task's recorded coordinator pane shows. The zero value stands
// for a pane that isn't known or was closed.
type Pane struct {
	ID string
	// Use says what runs there, as in "vim is running in the coordinator's pane". It's
	// empty for an idle shell.
	Use string
}

type Outcome string

const (
	Stopped      Outcome = "stopped"     // nothing was cut off that mh knows of
	Interrupted  Outcome = "interrupted" // a turn, an agent or a background command was
	NotRunning   Outcome = "not running" // and not marked either
	NotStopped   Outcome = "not stopped"
	StartedAgain Outcome = "started again" // the mark was lifted meanwhile
	WindingDown  Outcome = "winding down"  // the command was cancelled
)

// Task is what became of one task.
type Task struct {
	Name    string
	Outcome Outcome
	Detail  string
	// Interrupted names what was cut off, also if Outcome is another one.
	Interrupted []string
}

type Result struct {
	Tasks []Task // in the order of Options.Tasks, or by name
}

// OK reports whether every task is down.
func (r *Result) OK() bool {
	return !slices.ContainsFunc(r.Tasks, func(t Task) bool {
		return t.Outcome != Stopped && t.Outcome != Interrupted && t.Outcome != NotRunning
	})
}

type downer struct {
	Options
	mu sync.Mutex // for Progress
}

// target is a task on its way down. Only its own goroutine uses it once it's marked.
type target struct {
	*downer
	e      *task.Entry
	name   string
	hidden string // the coordinator's harness, if it doesn't report its sessions and none is on record
	res    *Task
	said   string // the last thing it waited for, as printed
}

// Run marks the tasks in which something runs or may run, and stops each one's
// sessions once they're idle and no agent runs, or at the time limit. An error
// means that nothing was changed. Once ctx is cancelled, it stops nothing more.
func Run(ctx context.Context, l *config.Loaded, o Options) (*Result, error) {
	entries := o.Tasks
	if entries == nil {
		all, err := task.List(l.Config.Paths.TasksDir)
		if err != nil {
			return nil, err
		}
		entries = slices.DeleteFunc(all, func(e *task.Entry) bool { return !e.Managed() })
	}
	d := &downer{Options: o}
	res := &Result{Tasks: make([]Task, len(entries))}
	var targets []*target
	for i, e := range entries {
		if !e.Managed() {
			return nil, fmt.Errorf("%s isn't managed by mh (no %s/), so mh can't wind it down (nothing was changed)", e.Dir, task.MetaDir)
		}
		if err := d.refuseOwn(e); err != nil {
			return nil, err
		}
		var roles config.RoleOverrides
		if e.File != nil {
			roles = e.File.Roles
		}
		t := &target{downer: d, e: e, name: e.FullName(), res: &res.Tasks[i]}
		live, _ := session.Live(e.Dir) // refuseOwn has reported an error
		if h := l.Harness("coordinator", roles); session.Coordinator(live) == nil && config.HidesSessions(h, e.Dir) {
			t.hidden = h
		}
		t.res.Name, t.res.Outcome = t.name, NotRunning
		targets = append(targets, t)
	}
	targets = slices.DeleteFunc(targets, func(t *target) bool { return !t.mayRun(ctx) })
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// All of them before any is stopped, so that a turn that starts meanwhile is told.
	targets = slices.DeleteFunc(targets, func(t *target) bool {
		mark, err := task.SetWindDown(t.e.Dir, t.name, time.Now())
		if err != nil && !mark.Since.IsZero() {
			t.warn("logging the wind-down: %v", err)
		} else if err != nil {
			t.end(NotStopped, "mh couldn't mark it as winding down: "+err.Error(), nil, nil)
		}
		return mark.Since.IsZero()
	})
	limit, cancel := context.WithTimeout(context.WithoutCancel(ctx), o.Wait)
	defer cancel()
	var wg sync.WaitGroup
	for _, t := range targets {
		wg.Go(func() { t.watch(ctx, limit) })
	}
	wg.Wait()
	return res, nil
}

// refuseOwn fails if mh runs inside a session that it would stop.
func (d *downer) refuseOwn(e *task.Entry) error {
	live, _ := session.Live(e.Dir) // session.Stop fails too then
	own, err := session.Inside(live, 0)
	what := "the coordinator"
	switch {
	case err != nil:
		return fmt.Errorf("%w (nothing was changed)", err)
	case own != nil && own.Role != session.RoleCoordinator:
		what = "session " + own.ID
	case own == nil && !d.InCoordinator(e):
		return nil
	}
	return fmt.Errorf("mh down runs inside %s of %s, which it would stop; run it from another terminal, or name other tasks (nothing was changed)", what, e.FullName())
}

// mayRun reports whether anything of the task runs, or could without mh knowing.
func (t *target) mayRun(ctx context.Context) bool {
	if l := t.look(); l.err != nil || !l.gone() {
		return true
	}
	return t.unrecorded(ctx, 0) != ""
}

// unrecorded says why a coordinator may run that mh has no session of, and what
// the user can do about it, or returns "". It gives a pane that's in use time to get free.
func (t *target) unrecorded(ctx context.Context, wait time.Duration) string {
	deadline := time.Now().Add(wait)
	for {
		p, err := t.Pane(ctx, t.name, t.e.Dir)
		switch {
		case err != nil && t.hidden == "":
			t.warn("looking at the coordinator's pane: %v", err)
			return ""
		case err != nil || t.hidden != "" && p.ID == "":
			why := t.hidden + " doesn't report its sessions, so mh can't tell whether a coordinator runs"
			if err != nil {
				why += " (" + err.Error() + ")"
			}
			return why
		case p.Use == "":
			return ""
		case time.Now().Before(deadline):
			time.Sleep(min(pollInterval, 100*time.Millisecond))
		case t.hidden != "":
			return fmt.Sprintf("%s doesn't report its sessions: quit the coordinator in pane %s", t.hidden, p.ID)
		default:
			return fmt.Sprintf("%s, and mh has no record of a session there: quit it in pane %s", p.Use, p.ID)
		}
	}
}

// watch waits until the task is idle, for as long as limit isn't over, and stops it.
func (t *target) watch(ctx, limit context.Context) {
	for {
		if !t.marked() {
			t.end(StartedAgain, "", nil, nil)
			return
		}
		l := t.look()
		waits := l.waits()
		switch {
		case l.gone() && l.err == nil:
			t.stop(ctx, l, false)
			return
		case ctx.Err() != nil:
			t.end(WindingDown, l.left(), nil, nil)
			return
		case limit.Err() != nil:
			if t.Wait > 0 {
				t.say("the time limit is over, so mh stops it now")
			}
			t.stop(ctx, l, true)
			return
		case len(waits) == 0 && !l.settling(time.Now()):
			t.stop(ctx, l, false)
			return
		}
		if text := list(waits); text != "" && text != t.said {
			t.said = text
			t.say("waiting for " + text)
		}
		select {
		case <-ctx.Done():
		case <-limit.Done():
		case <-time.After(pollInterval):
		}
	}
}

// marked reports whether the task is still winding down. A mark that can't be read counts.
func (t *target) marked() bool {
	w, err := task.ReadWindDown(t.e.Dir)
	return w != nil || err != nil
}

// stop ends what l shows, and says what became of the task. With cut, something
// may still be at work: then the runs go first, since mh ends those cleanly,
// whatever the harness does with its children when it ends.
func (t *target) stop(ctx context.Context, l look, cut bool) {
	var turns, work, runs, problems []string
	stopRuns := func() (problems []string) {
		res, err := agentrun.Stop(ctx, t.e.Dir, 0)
		for _, r := range res.Stopped {
			if r.State == agentrun.StateInterrupted {
				runs = append(runs, runText(r))
			}
		}
		for _, r := range res.Running {
			problems = append(problems, "the run for "+runText(r)+" is still running: run mh down again")
		}
		if err != nil && ctx.Err() == nil {
			problems = append(problems, err.Error())
		}
		return problems
	}
	if cut {
		stopRuns() // what's left gets another try below
		l = t.look()
	}
	// Whoever lifts the mark may have started the coordinator again already.
	if !t.marked() {
		t.end(StartedAgain, "", nil, runs)
		return
	}
	stopped := false
	var ended look // l with only the sessions that were really stopped
	if ctx.Err() == nil {
		res, err := session.Stop(ctx, t.e.Dir, t.name, session.StopOptions{})
		switch {
		case ctx.Err() != nil:
		case res == nil:
			problems = append(problems, err.Error())
		case err != nil:
			t.warn("stopping the sessions: %v", err)
		}
		if res != nil {
			stopped, ended = len(res.Stopped) > 0, l.only(res.Stopped)
			for _, r := range res.Unverified {
				problems = append(problems, fmt.Sprintf("mh can't tell which process session %s is: once it's gone, run mh task stop --force %s", r.ID, t.name))
			}
			if ctx.Err() == nil { // else the look below tells whether they still run
				for _, r := range res.Running {
					problems = append(problems, "session "+r.Label()+" is still running: end it yourself")
				}
			}
		}
	}
	if stopped {
		turns, work = ended.interrupted(t.Wait > 0)
	}
	if ended.coordinatorInTurn() {
		// Only the end of a coordinator's turn takes a snapshot, and this one didn't get
		// there. In any other case, one would hide the user's edits since from the next prompt.
		now := time.Now()
		if _, err := history.Snapshot(context.WithoutCancel(ctx), t.e.Dir, "down "+now.UTC().Format(time.RFC3339), history.SnapshotOptions{Now: now}); err != nil {
			t.warn("saving the documents to the history: %v", err)
		}
	}
	if !t.marked() {
		t.end(StartedAgain, "", turns, append(work, runs...))
		return
	}
	if ctx.Err() == nil {
		// One that started just before the mark, or that another run for its file hid.
		problems = append(problems, stopRuns()...)
	}
	work = append(work, runs...)
	l = t.look()
	if ctx.Err() != nil && !l.gone() {
		t.end(WindingDown, l.left(), turns, work)
		return
	}
	wait := time.Duration(0)
	if stopped {
		wait = paneWait
	}
	if why := t.unrecorded(context.WithoutCancel(ctx), wait); why != "" && len(problems) == 0 {
		problems = append(problems, why)
	}
	switch {
	case len(problems) > 0:
		t.end(NotStopped, strings.Join(problems, "; "), turns, work)
	case len(turns)+len(work) > 0:
		t.end(Interrupted, "", turns, work)
	default:
		t.end(Stopped, l.place(), nil, nil)
	}
}

// end sets the outcome. The turns and the work that were interrupted go into the detail too.
func (t *target) end(o Outcome, detail string, turns, work []string) {
	t.res.Outcome, t.res.Interrupted = o, slices.Concat(turns, work)
	parts := turns
	if len(work) > 0 {
		parts = append(parts, strings.Join(work, ", "))
	}
	if detail != "" {
		if len(parts) > 0 {
			parts[0] = "interrupted: " + parts[0]
		}
		parts = slices.Concat([]string{detail}, parts)
	}
	t.res.Detail = strings.Join(parts, "; ")
	if t.said != "" {
		t.say(string(o))
	}
}

func (t *target) say(text string) { t.print("mh: %s: %s\n", t.name, text) }

func (t *target) warn(format string, args ...any) {
	t.print("mh: warning: %s: %s\n", t.name, fmt.Sprintf(format, args...))
}

func (d *downer) print(format string, args ...any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	fmt.Fprintf(d.Progress, format, args...)
}

func runText(r agentrun.RunStatus) string {
	return r.Out + " (" + cmp.Or(r.Role, "unknown role") + ")"
}

// list joins items as in "a, b and c".
func list(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	last := len(items) - 1
	return strings.Join(items[:last], ", ") + " and " + items[last]
}
