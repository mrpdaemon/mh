// Package up opens the tmux windows that are missing: the pinned ones and one
// per active task (M1 design §14.3), but none for a frozen one. It also ends the
// tasks' wind-downs, and restarts the coordinators that mh down stopped.
package up

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/frontmatter"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/launch"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/runner/tmux"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
)

type Options struct {
	// Resume runs the coordinators' launch commands instead of only typing them.
	Resume bool
	// DryRun reports what would be created and changes nothing.
	DryRun bool
	// Version is mh's own, for the generated plugin.
	Version string
	// ByAgent reports whether one of the task's agents runs mh, which can't end the
	// task's wind-down. Only called for a task that has one. nil means that none does.
	ByAgent func(name, taskDir string) (bool, error)
}

// keptReason is the reason for a task whose wind-down doesn't end, so that mh
// starts no coordinator: its session would end the wind-down.
const keptReason = "still winding down"

type Outcome string

const (
	Created     Outcome = "created"
	WouldCreate Outcome = "would create"
	// Restarted: the coordinator that mh down stopped has its command in the open window again.
	Restarted    Outcome = "restarted"
	WouldRestart Outcome = "would restart"
	Open         Outcome = "open"
	Skipped      Outcome = "skipped"
	Failed       Outcome = "failed"
)

// Window is the outcome for one target.
type Window struct {
	Name string
	// Session is where the window is or would go; empty when unknown.
	Session string
	Outcome Outcome
	// Reason is set for Skipped and Failed, for a task whose window is idle, and for Open
	// if mh would have restarted the coordinator there.
	Reason string
	// idle is set for a task in one of its type's IdlePhases: no coordinator is started.
	idle bool
	// HiddenIn is the harness of a coordinator that Run typed or started, if mh
	// can't tell whether another one was running there already.
	HiddenIn string
}

type Result struct {
	Windows []Window
	// Warnings are problems that kept no window from opening.
	Warnings []string
	// Notes are what the launches had to say that isn't a problem.
	Notes []string
	// CommandTyped is set when a coordinator command was typed into a window.
	CommandTyped bool
	// Lifted are the tasks whose wind-down ended, or would without DryRun, and Kept
	// those where one of the task's agents runs mh, so that it didn't.
	Lifted, Kept []string
	// Attach is the session to attach to: the one for standalone tasks if a
	// window is open there, else the first that has one, else empty.
	Attach string
}

type upper struct {
	l        *config.Loaded
	r        *tmux.Runner
	o        Options
	res      *Result
	windDown map[string]*windDown // by task folder, only for marked tasks
}

type windDown struct {
	kept bool  // it doesn't end
	err  error // why mh can't tell whether it may end; then it's kept
}

// Run ends the tasks' wind-downs and opens every missing window. It leaves an
// existing one alone, unless mh down stopped the coordinator there: then it
// restarts it. One failure doesn't stop the rest. It returns an error when tmux
// can't be queried, along with the outcomes so far, and with the terminal runner.
// Frozen tasks are left alone.
func Run(ctx context.Context, l *config.Loaded, r *tmux.Runner, o Options) (*Result, error) {
	rc := l.Config.Runner
	entries, err := task.List(l.Config.Paths.TasksDir)
	if err != nil {
		return nil, err
	}
	entries, _, errs := task.SplitFrozen(entries)
	slices.SortStableFunc(entries, compareTasks)
	res := &Result{}
	u := &upper{l: l, r: r, o: o, res: res, windDown: map[string]*windDown{}}
	for _, err := range errs {
		u.warn("%v", err)
	}
	u.endWindDowns(entries)
	if rc.InTerminal() {
		return res, noWindows(rc.Kind, entries)
	}

	add := func(w Window, err error) error {
		if err != nil {
			return err
		}
		res.Windows = append(res.Windows, w)
		open := w.Outcome == Created || w.Outcome == Restarted || w.Outcome == Open
		if open && (res.Attach == "" || w.Session == rc.Tmux.TaskSession("")) {
			res.Attach = w.Session
		}
		return nil
	}
	for _, p := range rc.Tmux.Pinned {
		if err := add(u.pinned(ctx, p)); err != nil {
			return res, err
		}
	}
	for _, e := range entries {
		w, err := u.task(ctx, e)
		if err := add(w, err); err != nil {
			return res, err
		}
		// Any other outcome means that mh couldn't get to the coordinator. The task
		// stays marked then, so that the next run tries to restart it again.
		if wd := u.windDown[e.Dir]; wd != nil && !wd.kept && (w.Outcome == Created || w.Outcome == WouldCreate ||
			w.Outcome == Restarted || w.Outcome == WouldRestart || w.Outcome == Open) {
			u.lift(e)
		}
		res.CommandTyped = res.CommandTyped || e.File != nil && (w.Outcome == Created && !w.idle || w.Outcome == Restarted)
	}
	return res, nil
}

// endWindDowns finds the marked tasks and whether their wind-down ends. Where
// Run won't start a coordinator, it lifts the mark at once, so that nothing that
// fails later keeps a running one winding down.
func (u *upper) endWindDowns(entries []*task.Entry) {
	for _, e := range entries {
		if e.File == nil {
			continue
		}
		if w, err := task.ReadWindDown(e.Dir); w == nil && err == nil {
			continue
		}
		var byAgent bool
		var err error
		if u.o.ByAgent != nil {
			byAgent, err = u.o.ByAgent(e.FullName(), e.Dir)
		}
		switch {
		case byAgent:
			err = nil // it doesn't matter then
			u.res.Kept = append(u.res.Kept, e.FullName())
		case err != nil:
			u.warn("not ending the wind-down of %s, since mh can't tell whether one of its agents runs this command: %v", e.FullName(), err)
		}
		u.windDown[e.Dir] = &windDown{kept: byAgent || err != nil, err: err}
		if u.windDown[e.Dir].kept {
			continue
		}
		recs, _ := session.Live(e.Dir) // task reports the error
		if u.l.Config.Runner.InTerminal() || session.Coordinator(recs) != nil {
			u.lift(e)
		}
	}
}

func (u *upper) lift(e *task.Entry) {
	if u.o.DryRun {
		if !slices.Contains(u.res.Lifted, e.FullName()) {
			u.res.Lifted = append(u.res.Lifted, e.FullName())
		}
		return
	}
	lifted, err := task.LiftWindDown(e.Dir, e.FullName(), events.LiftedByUp)
	if lifted {
		u.res.Lifted = append(u.res.Lifted, e.FullName())
	}
	if err != nil {
		u.warn("ending the wind-down of %s: %v", e.FullName(), err)
	}
}

func (u *upper) warn(format string, args ...any) {
	u.res.Warnings = append(u.res.Warnings, fmt.Sprintf(format, args...))
}

// noWindows is the error for the terminal runner. It names the tasks without a
// live coordinator whose windows wouldn't be idle, in the order of entries.
func noWindows(kind string, entries []*task.Entry) error {
	var tasks strings.Builder
	for _, e := range entries {
		if e.File == nil || idlePhase(e) != "" {
			continue
		}
		// If the sessions can't be read, list the task: mh task run looks at them again.
		if recs, _ := session.Live(e.Dir); session.Coordinator(recs) != nil {
			continue
		}
		tasks.WriteString("\n  " + runner.Quote([]string{"mh", "task", "run", e.FullName()}))
	}
	list := "There's no task to resume."
	if tasks.Len() > 0 {
		list = "Tasks you can resume, each in its own terminal:" + tasks.String()
	}
	return fmt.Errorf("mh up opens tmux windows, but runner.kind is %q. %s", kind, list)
}

// compareTasks puts managed tasks first, oldest first, then broken ones, whose
// age is unknown, then unmanaged folders.
func compareTasks(a, b *task.Entry) int {
	rank := func(e *task.Entry) int {
		switch {
		case e.File != nil:
			return 0
		case e.Err != nil:
			return 1
		}
		return 2
	}
	if c := cmp.Compare(rank(a), rank(b)); c != 0 || a.File == nil {
		return c
	}
	return a.File.Created.Compare(b.File.Created)
}

func (u *upper) pinned(ctx context.Context, p config.Pinned) (Window, error) {
	w := Window{Name: p.Name, Session: p.Session}
	if _, found, err := u.r.FindIn(ctx, p.Session, p.Name); err != nil || found {
		return w.with(Open, ""), err
	}
	fi, err := os.Stat(p.Dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return w.with(Skipped, p.Dir+" does not exist"), nil
	case err != nil:
		return w.with(Failed, err.Error()), nil
	case !fi.IsDir():
		return w.with(Skipped, p.Dir+" is not a folder"), nil
	}
	if u.o.DryRun {
		return w.with(WouldCreate, ""), nil
	}
	spec := tmux.WindowSpec{Session: p.Session, Name: p.Name, Dir: p.Dir}
	for _, keys := range p.Panes {
		spec.Panes = append(spec.Panes, tmux.Pane{Keys: keys, Submit: true})
	}
	return w.created(u.r.OpenWindow(ctx, spec)), nil
}

func (u *upper) task(ctx context.Context, e *task.Entry) (Window, error) {
	w := Window{Name: e.FullName()}
	if e.Err != nil {
		return w.with(Failed, e.Err.Error()), nil
	}
	rc := u.l.Config.Runner
	project := ""
	if e.File != nil {
		project = e.File.Project
	}
	w.Session = rc.Tmux.TaskSession(project)
	// Find searches every session, so it would take the pinned window for the task's.
	if slices.ContainsFunc(rc.Tmux.Pinned, func(p config.Pinned) bool { return p.Name == w.Name }) {
		return w.with(Skipped, "a pinned window has the same name; rename it in runner.tmux.pinned"), nil
	}
	if e.File != nil {
		if phase := idlePhase(e); phase != "" {
			w.idle, w.Reason = true, "phase "+phase
		}
	}
	h, found, err := u.r.Find(ctx, w.Name, e.Dir)
	if err != nil {
		return w, err
	}
	if found {
		w.Session = h.Session
		switch wd := u.windDown[e.Dir]; {
		case wd == nil:
		case wd.err != nil:
			// A live coordinator needs no start, so there nothing failed.
			if recs, err := u.sessions(e.Dir, w.Name); err != nil || session.Coordinator(recs) == nil {
				return w.with(Failed, keptReason+": "+cmp.Or(err, wd.err).Error()), nil
			}
			return w.with(Open, keptReason), nil
		case wd.kept:
			return w.with(Open, keptReason), nil
		case !w.idle:
			return u.restart(ctx, e, h, w), nil
		}
		return w.with(Open, w.Reason), nil
	}

	if e.File == nil {
		if u.o.DryRun {
			return w.with(WouldCreate, ""), nil
		}
		return w.created(u.r.OpenWindow(ctx, tmux.WindowSpec{
			Session: w.Session, Name: w.Name, Dir: e.Dir, Panes: []tmux.Pane{{}, {}},
			Stacked: rc.Tmux.Split == config.SplitStacked,
		})), nil
	}
	recs, err := u.sessions(e.Dir, w.Name)
	if err != nil {
		return w.with(Failed, err.Error()), nil
	}
	if c := session.Coordinator(recs); c != nil {
		return w.with(Skipped, "its coordinator is running ("+c.Process()+")"), nil
	}
	if wd := u.windDown[e.Dir]; wd != nil && wd.err != nil {
		return w.with(Failed, keptReason+": "+wd.err.Error()), nil
	} else if wd != nil && wd.kept {
		return w.with(Skipped, keptReason), nil
	}
	if u.o.DryRun {
		if err := u.check(ctx, e, w.idle); err != nil {
			return w.with(Failed, err.Error()), nil
		}
		return w.with(WouldCreate, w.Reason), nil
	}
	var spec runner.SessionSpec
	if w.idle {
		spec, err = launch.Idle(ctx, u.l, u.launch(e))
	} else {
		spec, err = u.coordinator(ctx, e)
	}
	if err != nil {
		return w.with(Failed, err.Error()), nil
	}
	w = w.created(u.r.Open(ctx, spec))
	if w.Outcome == Created && !w.idle {
		w.HiddenIn = u.hiddenIn(e)
	}
	return w, nil
}

// errPaneFree keeps the relaunch of a dry run from starting anything.
var errPaneFree = errors.New("the coordinator's pane is free")

// restart puts the coordinator that mh down stopped back into its open window h,
// if none is live and its pane is free. If the pane isn't free, the task stays
// marked, so that the next run tries again, unless what's there may be the
// coordinator, in a harness that doesn't report its sessions.
func (u *upper) restart(ctx context.Context, e *task.Entry, h runner.Handle, w Window) Window {
	recs, err := u.sessions(e.Dir, w.Name)
	if err != nil {
		return w.with(Failed, err.Error())
	}
	if session.Coordinator(recs) != nil {
		return w.with(Open, "")
	}
	res, err := u.r.Relaunch(ctx, h, e.Dir, func() (runner.SessionSpec, error) {
		if !u.o.DryRun {
			return u.coordinator(ctx, e)
		}
		return runner.SessionSpec{}, cmp.Or(u.check(ctx, e, false), errPaneFree)
	})
	if errors.Is(err, errPaneFree) {
		return w.with(WouldRestart, "")
	}
	if err != nil {
		return w.with(Failed, err.Error())
	}
	notFree := func(reason string) Window {
		if u.hiddenIn(e) == "" {
			u.windDown[e.Dir].kept = true
			reason = keptReason + ": " + reason
		}
		return w.with(Open, reason)
	}
	switch res.Outcome {
	case runner.PaneReused:
		return w.with(Restarted, "")
	case runner.PaneReplaced:
		w.HiddenIn = u.hiddenIn(e)
		return w.with(Restarted, "")
	case runner.PaneOwn:
		return w.with(Open, "mh up itself runs in the coordinator's pane; to start it there: "+runner.Quote([]string{"mh", "task", "run", w.Name}))
	case runner.PaneBusy:
		return notFree(res.Command + " is running in the coordinator's pane")
	case runner.PaneLaunching:
		return notFree("the coordinator is still starting in its pane")
	case runner.PaneUnknown:
		return notFree("mh doesn't know which pane is the coordinator's; if none is running there, close the window and run mh up again")
	}
	return w.with(Failed, fmt.Sprintf("unknown relaunch outcome %q", res.Outcome))
}

func (u *upper) launch(e *task.Entry) harness.Launch {
	return harness.Launch{Task: e.FullName(), TaskDir: e.Dir, Version: u.o.Version}
}

// check returns why a task's window or coordinator couldn't be started, as far as that can
// be told without writing the harness's files, as launch.Coordinator does.
func (u *upper) check(ctx context.Context, e *task.Entry, idle bool) error {
	l, err := task.Config(ctx, u.l, e.Dir, e.File)
	if err != nil || idle {
		return err
	}
	return launch.CheckTree(ctx, l.Config, e.Dir, e.File)
}

// coordinator prepares the task's coordinator session.
func (u *upper) coordinator(ctx context.Context, e *task.Entry) (runner.SessionSpec, error) {
	spec, msgs, err := launch.Coordinator(ctx, u.l, u.launch(e), u.o.Resume)
	// The same customizations and harness settings apply to every task.
	u.res.Warnings = appendNew(u.res.Warnings, msgs.Warnings)
	u.res.Notes = appendNew(u.res.Notes, msgs.Notes)
	return spec, err
}

// appendNew adds the items that list lacks.
func appendNew(list, items []string) []string {
	for _, item := range items {
		if !slices.Contains(list, item) {
			list = append(list, item)
		}
	}
	return list
}

// hiddenIn returns the coordinator's harness if it doesn't report its sessions, else "".
func (u *upper) hiddenIn(e *task.Entry) string {
	if h := u.l.Harness("coordinator", e.File.Roles); config.HidesSessions(h, e.Dir) {
		return h
	}
	return ""
}

// sessions reads a task's sessions. Except in a dry run, it ends the dead ones,
// and failing to do so is only a warning.
func (u *upper) sessions(taskDir, name string) ([]*session.Record, error) {
	if u.o.DryRun {
		return session.Live(taskDir)
	}
	recs, err := session.List(taskDir, name)
	if err != nil && recs != nil {
		u.warn("checking the sessions of %s: %v", name, err)
		err = nil
	}
	return recs, err
}

// idlePhase returns the task's phase if its window is idle in it, else "". The front matter
// has to be valid. Whether a finished task's work has landed isn't checked.
func idlePhase(e *task.Entry) string {
	t, err := e.Type()
	if err != nil {
		return ""
	}
	res, err := frontmatter.Load(e.Dir, t)
	if err != nil || res.State != frontmatter.OK || !slices.Contains(t.IdlePhases, res.FrontMatter.Phase) {
		return ""
	}
	return res.FrontMatter.Phase
}

func (w Window) with(o Outcome, reason string) Window {
	w.Outcome, w.Reason = o, reason
	return w
}

// created is the outcome of opening the window.
func (w Window) created(_ runner.Handle, err error) Window {
	if err != nil {
		return w.with(Failed, err.Error())
	}
	return w.with(Created, w.Reason)
}
