// Package up opens the tmux windows that are missing: the pinned ones and one
// per active task (M1 design §14.3).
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
}

// doneReason is the reason given for the window of a task in phase done. Whether
// its work has landed isn't checked.
const doneReason = "phase done"

type Outcome string

const (
	Created     Outcome = "created"
	WouldCreate Outcome = "would create"
	Open        Outcome = "open"
	Skipped     Outcome = "skipped"
	Failed      Outcome = "failed"
)

// Window is the outcome for one target.
type Window struct {
	Name string
	// Session is where the window is or would go; empty when unknown.
	Session string
	Outcome Outcome
	// Reason is set for Skipped and Failed, and for a task in phase done.
	Reason string
	// HiddenIn is the harness of a coordinator that Run typed or started, if mh
	// can't tell whether another one was running there already.
	HiddenIn string
}

type Result struct {
	Windows []Window
	// Warnings are problems that kept no window from opening.
	Warnings []string
	// CommandTyped is set when a window with a coordinator command was created.
	CommandTyped bool
	// Attach is the session to attach to: the one for standalone tasks if a
	// window is open there, else the first that has one, else empty.
	Attach string
}

type upper struct {
	l        *config.Loaded
	r        *tmux.Runner
	o        Options
	warnings []string
}

// Run opens every missing window. It never touches an existing one, and one
// failure doesn't stop the rest. It returns an error when tmux can't be
// queried, along with the outcomes so far, and with the terminal runner.
func Run(ctx context.Context, l *config.Loaded, r *tmux.Runner, o Options) (*Result, error) {
	rc := l.Config.Runner
	entries, err := task.List(l.Config.Paths.TasksDir)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(entries, compareTasks)
	if rc.InTerminal() {
		return nil, noWindows(rc.Kind, entries)
	}

	u := &upper{l: l, r: r, o: o}
	res := &Result{}
	add := func(w Window, err error) error {
		if err != nil {
			return err
		}
		res.Windows = append(res.Windows, w)
		if (w.Outcome == Created || w.Outcome == Open) && (res.Attach == "" || w.Session == rc.Tmux.TaskSession("")) {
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
		res.Warnings = u.warnings
		if err := add(w, err); err != nil {
			return res, err
		}
		res.CommandTyped = res.CommandTyped || e.File != nil && w.Outcome == Created && w.Reason != doneReason
	}
	return res, nil
}

// noWindows is the error for the terminal runner. It names the tasks without a
// live coordinator that aren't done, in the order of entries.
func noWindows(kind string, entries []*task.Entry) error {
	var tasks strings.Builder
	for _, e := range entries {
		if e.File == nil || phaseDone(e.Dir) {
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
	if e.File != nil && phaseDone(e.Dir) {
		w.Reason = doneReason
	}
	h, found, err := u.r.Find(ctx, w.Name, e.Dir)
	if err != nil {
		return w, err
	}
	if found {
		w.Session = h.Session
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
	if u.o.DryRun {
		// launch.Coordinator would write the harness's files, so only check the config.
		if _, err := task.Config(ctx, u.l, e.Dir, e.File); err != nil {
			return w.with(Failed, err.Error()), nil
		}
		return w.with(WouldCreate, w.Reason), nil
	}
	in := harness.Launch{Task: w.Name, TaskDir: e.Dir, Version: u.o.Version}
	var spec runner.SessionSpec
	if w.Reason == doneReason {
		spec, err = launch.Idle(ctx, u.l, in)
	} else {
		var warnings []string
		spec, warnings, err = launch.Coordinator(ctx, u.l, in, u.o.Resume)
		for _, w := range warnings {
			// The same customizations apply to every task.
			if !slices.Contains(u.warnings, w) {
				u.warnings = append(u.warnings, w)
			}
		}
	}
	if err != nil {
		return w.with(Failed, err.Error()), nil
	}
	w = w.created(u.r.Open(ctx, spec))
	if h := u.l.Harness("coordinator", e.File.Roles); w.Outcome == Created && w.Reason != doneReason && config.HidesSessions(h) {
		w.HiddenIn = h
	}
	return w, nil
}

// sessions reads a task's sessions. Except in a dry run, it ends the dead ones,
// and failing to do so is only a warning.
func (u *upper) sessions(taskDir, name string) ([]*session.Record, error) {
	if u.o.DryRun {
		return session.Live(taskDir)
	}
	recs, err := session.List(taskDir, name)
	if err != nil && recs != nil {
		u.warnings = append(u.warnings, fmt.Sprintf("checking the sessions of %s: %v", name, err))
		err = nil
	}
	return recs, err
}

// phaseDone says whether the task's front matter is valid and in phase done.
func phaseDone(taskDir string) bool {
	res, err := frontmatter.Load(taskDir)
	return err == nil && res.State == frontmatter.OK && res.FrontMatter.Phase == frontmatter.PhaseDone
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
