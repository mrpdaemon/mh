// Package status combines what mh knows about a task into one view, for
// `mh task status` and `list` (design M1 §11).
package status

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/frontmatter"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// Status is a task's combined view. Its JSON is a public interface: lists are
// never null, and unknown times are.
type Status struct {
	*task.Info
	FrontMatter    FrontMatter          `json:"front_matter"`
	Coordinator    *Coordinator         `json:"coordinator"` // nil when none is live
	Sessions       []Session            `json:"sessions"`    // newest first
	Runs           []agentrun.RunStatus `json:"runs"`        // newest first
	PRs            []github.PR          `json:"prs"`         // by repo, then the bottom of a stack first
	Attention      Attention            `json:"attention"`
	WindDown       *task.WindDown       `json:"wind_down"` // nil unless the task is winding down
	Frozen         *task.Frozen         `json:"frozen"`    // nil unless the task is frozen
	ReadyToArchive bool                 `json:"ready_to_archive"`
	// ArchiveBlockers say why a task isn't ready to archive that would be if nothing were in
	// the way: one in its type's done phase, or whose pull requests are all closed.
	ArchiveBlockers []string `json:"archive_blockers"`
	// RemovableWorktree is the first worktree in ArchiveBlockers that
	// mh task rm-worktree takes, or "".
	RemovableWorktree string     `json:"-"`
	LastEvent         *LastEvent `json:"last_event"`
	Warnings          []string   `json:"warnings"` // problems reading any of this
	NeedsTrust        bool       `json:"-"`        // no coordinator can be seen until the user trusts mh's hooks
	PRsAsOf           time.Time  `json:"-"`        // when the oldest of PRs was true, if that's longer ago than github.max_age

	prChanged map[prID]time.Time // see inputs
}

// FrontMatter is progress.md's. When it's invalid, the values are the last
// valid ones, if mh has them. It's as without a progress.md if mh doesn't know the
// task's type.
type FrontMatter struct {
	State    frontmatter.State `json:"state"`
	Stale    bool              `json:"stale"` // the values are from the snapshot
	Errors   []string          `json:"errors"`
	Warnings []string          `json:"warnings"`
	frontmatter.FrontMatter
}

// Coordinator is the live coordinator session.
type Coordinator struct {
	Session   string     `json:"session"`
	Activity  string     `json:"activity"`
	Since     *time.Time `json:"since"`
	PID       int        `json:"pid"`
	Pane      string     `json:"pane"`
	Verified  bool       `json:"verified"`  // false when the PID is unknown
	Subagents *int       `json:"subagents"` // running at the end of its last turn; nil when unknown
	Prompt    *Prompt    `json:"prompt"`    // the open permission prompt, when known
}

// Prompt is who asks for permission, and for what.
type Prompt struct {
	Tool  string `json:"tool"`
	Agent string `json:"agent"` // the subagent's type, "" for the coordinator itself
}

// Session is one harness session. Its activity is the last one known, so it
// only means something while the session is live.
type Session struct {
	ID       string     `json:"id"`
	Harness  string     `json:"harness"`
	Role     string     `json:"role"`
	Live     bool       `json:"live"`
	Activity string     `json:"activity"`
	Since    *time.Time `json:"since"`
	Ended    *time.Time `json:"ended"`

	// OwnTurn is set while the session's own turn is open, and not while only a subagent of it asks for permission.
	OwnTurn bool `json:"-"`
	// Subagents is how many ran at the end of its last turn, 0 also when unknown.
	Subagents int `json:"-"`
	// Commands is how many background commands ran then, without agent runs. Only Claude Code tells.
	Commands int `json:"-"`
}

type LastEvent struct {
	Seq  int64       `json:"seq"`
	Type string      `json:"type"`
	TS   events.Time `json:"ts"`
}

// Selection is which tasks List describes.
type Selection int

const (
	SelectActive Selection = iota // the ones that aren't frozen
	SelectFrozen
	SelectAll
)

// Listing is the tasks under tasks_dir, each list sorted by name. The one that
// wasn't selected is empty.
type Listing struct {
	Active, Frozen []*Status
	FrozenCount    int      // of the types asked for, whatever was selected
	Warnings       []string // about tasks that were left out, and about the lookup of pull requests
}

// List describes the selected tasks under tasks_dir as of now, with one lookup of pull
// requests for all of them. Frozen tasks only take part in it with LookupAlways. With
// types, the others are left out, and so are tasks whose type this mh doesn't know.
func List(ctx context.Context, c *config.Config, sel Selection, types []*tasktype.Type, how Lookup, now time.Time) (*Listing, error) {
	entries, err := task.List(c.Paths.TasksDir)
	if err != nil {
		return nil, err
	}
	if len(types) > 0 {
		entries = slices.DeleteFunc(entries, func(e *task.Entry) bool {
			t, err := e.Type()
			return err != nil || !slices.Contains(types, t)
		})
	}
	active, frozen, errs := task.SplitFrozen(entries)
	l := &Listing{FrozenCount: len(frozen)}
	switch sel {
	case SelectActive:
		frozen = nil
		for _, err := range errs { // otherwise, the tasks' own Warnings have them
			l.Warnings = append(l.Warnings, err.Error())
		}
	case SelectFrozen:
		active = nil
	}
	tasks, warnings := describe(ctx, c, active, frozen, how, now)
	l.Active, l.Frozen = tasks[:len(active)], tasks[len(active):]
	l.Warnings = append(l.Warnings, warnings...)
	return l, nil
}

// Describe reads everything about one task, as of now. Whatever can't be read becomes a
// warning. It ends the task's dead sessions, and saves and logs what a lookup of its pull
// requests finds, but changes nothing else.
func Describe(ctx context.Context, c *config.Config, e *task.Entry, how Lookup, now time.Time) *Status {
	tasks, warnings := describe(ctx, c, []*task.Entry{e}, nil, how, now)
	s := tasks[0]
	s.Warnings = append(s.Warnings, warnings...)
	return s
}

// describe describes the active tasks, then the frozen ones. A frozen task that's described
// on its own counts as active here.
func describe(ctx context.Context, c *config.Config, active, frozen []*task.Entry, how Lookup, now time.Time) (tasks []*Status, warnings []string) {
	tasks = []*Status{}
	repos := origins{}
	var facts []*prFacts
	entries := slices.Concat(active, frozen)
	for i, e := range entries {
		s := &Status{Info: task.Describe(ctx, c, e), Sessions: []Session{}, Runs: []agentrun.RunStatus{}, PRs: []github.PR{}, Warnings: []string{}}
		if s.LandingsErr != nil {
			s.warn("%v", s.LandingsErr)
		}
		tasks = append(tasks, s)
		f := newPRFacts(ctx, c, s, repos)
		f.frozen = i >= len(active)
		facts = append(facts, f)
	}
	if w := lookUpPRs(ctx, facts, how, c.GitHub.Limit(), now); w != "" {
		warnings = append(warnings, w)
	}
	for i, e := range entries {
		tasks[i].finish(ctx, e, facts[i].merged, now) // after the lookup, which logs events
	}
	return tasks, warnings
}

// finish fills in what the task's agents do, and what the task needs.
func (s *Status) finish(ctx context.Context, e *task.Entry, known task.KnownPRs, now time.Time) {
	in := inputs{typ: s.TaskType(), unmanaged: !s.Managed, now: now, last: s.readActivity()}
	in.unreported = s.unreported(e)
	in.prs, in.prChanged = s.PRs, s.prChanged

	ready, blockers, err := readyToArchive(ctx, s.Info, &s.FrontMatter, known, nil)
	if err != nil {
		s.warn("checking whether the task has landed: %v", err)
	}
	s.ReadyToArchive, s.ArchiveBlockers = ready, []string{}
	for _, b := range blockers {
		s.ArchiveBlockers = append(s.ArchiveBlockers, b.Text)
		if b.Removable && s.RemovableWorktree == "" {
			s.RemovableWorktree = b.Worktree
		}
	}
	in.ready, in.blockers, in.front, in.coordinator, in.runs = ready, s.ArchiveBlockers, &s.FrontMatter, s.Coordinator, s.Runs
	s.Attention = attention(in)
}

// Activity is Describe without the task's record and worktrees, for a caller that
// looks at the task again and again: it runs no git, looks up no pull requests, and
// doesn't say whether the task is ready to archive.
func Activity(e *task.Entry, now time.Time) *Status {
	s := &Status{Info: &task.Info{Name: e.FullName(), Dir: e.Dir, Managed: e.Managed(), Issues: []string{}, Worktrees: []task.WorktreeInfo{}, Branches: []task.BranchInfo{}},
		Sessions: []Session{}, Runs: []agentrun.RunStatus{}, PRs: []github.PR{}, Warnings: []string{}, ArchiveBlockers: []string{}}
	if e.Err != nil {
		s.Error = e.Err.Error()
	}
	if t, err := e.Type(); err == nil {
		s.Type = t.Name
	}
	last := s.readActivity()
	s.Attention = attention(inputs{typ: s.TaskType(), unmanaged: !s.Managed, unreported: s.unreported(e), now: now, last: last,
		front: &s.FrontMatter, coordinator: s.Coordinator, runs: s.Runs})
	return s
}

// readActivity reads what the task's agents do and the front matter. It returns
// the last active coordinator session, live or not.
func (s *Status) readActivity() (last *session.Record) {
	if s.Managed {
		last = s.readSessions()
		s.readLog() // after the sessions, whose sweep logs events
		var err error
		if s.WindDown, err = task.ReadWindDown(s.Dir); err != nil {
			s.warn("%v", err)
		}
		if s.Frozen, err = task.ReadFrozen(s.Dir); err != nil {
			s.warn("%v", err)
		}
	}
	s.readFrontMatter()
	return last
}

// Ready is Describe's ReadyToArchive on its own, with what the caller knows about pull
// requests: known for a task that finds them by branch, closed for one that finds them by
// number. Both may be nil. Unlike Describe, it looks nothing up and changes nothing.
func Ready(ctx context.Context, c *config.Config, e *task.Entry, known task.KnownPRs, closed ClosedPRs) (bool, error) {
	s := &Status{Info: task.Describe(ctx, c, e)}
	s.readFrontMatter()
	ready, _, err := readyToArchive(ctx, s.Info, &s.FrontMatter, known, closed)
	return ready, err
}

// ClosedPRs reports whether the pull request with that number in a repo, by mh's name for it,
// is known to be merged or closed. If the phase doesn't make the task ready, it's called for
// every one of them, so that a caller can collect what it would have to look up.
type ClosedPRs func(repo string, number int) bool

// all reports whether the task has pull requests, and every one is closed.
func (closed ClosedPRs) all(in *task.Info) bool {
	some, every := false, true
	for _, w := range in.Worktrees {
		if w.PR != 0 {
			some = true
			every = closed != nil && closed(w.Repo, w.PR) && every
		}
	}
	return some && every
}

func (s *Status) warn(format string, args ...any) {
	s.Warnings = append(s.Warnings, fmt.Sprintf(format, args...))
}

// unreported is unreported for a task without a live coordinator, and "" with one:
// then it doesn't matter, and telling can take running the harness.
func (s *Status) unreported(e *task.Entry) (why string) {
	if s.Coordinator == nil {
		why, s.NeedsTrust = unreported(e)
	}
	return why
}

// unreported says why having no live session doesn't mean that no coordinator
// runs, or "" when it does. trust means that the user only has to trust mh's hooks.
func unreported(e *task.Entry) (why string, trust bool) {
	if e.Err != nil {
		return e.Err.Error(), false
	}
	if e.File == nil {
		return "", false
	}
	h := e.File.Roles["coordinator"]["harness"]
	if config.ReportsSessions(h, e.Dir) {
		return "", false
	}
	why = h + " doesn't report its sessions to mh"
	if config.NeedsTrust(h, e.Dir) {
		return why + " until you run fx hook trust in the task folder", true
	}
	return why, false
}

// readSessions returns the last active coordinator session, live or not.
func (s *Status) readSessions() (last *session.Record) {
	recs, err := session.List(s.Dir, s.Name)
	if err != nil {
		s.warn("checking the sessions: %v", err)
	}
	live := session.Coordinator(recs)
	if live != nil {
		s.Coordinator = &Coordinator{Session: live.ID, Activity: live.Activity, Since: known(live.ActivitySince),
			PID: live.PID, Pane: live.TmuxPane, Verified: live.PID != 0}
		if live.SubagentsKnown {
			s.Coordinator.Subagents = &live.Subagents
		}
		if live.Activity == session.Permission && live.PromptTool != "" {
			s.Coordinator.Prompt = &Prompt{Tool: live.PromptTool, Agent: live.PromptAgentType}
		}
	}
	for _, r := range recs {
		runs, ended := r == live || r.Live(), known(r.Ended)
		if runs {
			ended = nil // the harness has only restarted itself
		}
		s.Sessions = append(s.Sessions, Session{ID: r.ID, Harness: r.Harness, Role: r.Role, Live: runs,
			Activity: r.Activity, Since: known(r.ActivitySince), Ended: ended, Subagents: r.Subagents, Commands: r.Commands,
			OwnTurn: r.InTurn || r.Activity == session.Working || r.Activity == session.Permission && !r.SubagentPrompt()})
	}
	if prev := session.Previous(recs, ""); len(prev) > 0 {
		last = prev[0]
	}
	return last
}

func (s *Status) readLog() {
	log, err := events.Read(s.Dir, 0)
	if err != nil {
		s.warn("reading the event log: %v", err)
		log = &events.Log{}
	}
	if log.Malformed > 0 {
		s.warn("skipped %d malformed line(s) in %s", log.Malformed, filepath.Join(s.Dir, task.MetaDir, events.FileName))
	}
	if n := len(log.Events); n > 0 {
		ev := log.Events[n-1]
		s.LastEvent = &LastEvent{Seq: ev.Seq, Type: ev.Type, TS: ev.TS}
	}
	s.prChanged = lastPRChanges(s.PRs, log.Events)
	runs, warnings := agentrun.Runs(s.Dir, log.Events)
	s.Runs = runs
	s.Warnings = append(s.Warnings, warnings...)
}

func (s *Status) readFrontMatter() {
	t := s.TaskType()
	if t == nil { // Error says so, and there's nothing to check the file against
		s.FrontMatter = FrontMatter{State: frontmatter.None, Errors: []string{}, Warnings: []string{},
			FrontMatter: frontmatter.FrontMatter{Steps: []frontmatter.Step{}}}
		return
	}
	res, err := frontmatter.Load(s.Dir, t)
	if err != nil {
		res = &frontmatter.Result{State: frontmatter.Invalid, Errors: []frontmatter.Problem{{Message: "can't be read: " + err.Error()}}}
	}
	var dirs []string
	for _, w := range s.Worktrees {
		dirs = append(dirs, w.Dir)
	}
	fm := FrontMatter{State: res.State, Errors: texts(res.Errors), Warnings: texts(res.Warnings(dirs))}
	values := res.FrontMatter
	if res.State == frontmatter.Invalid {
		if values, err = frontmatter.LoadSnapshot(s.Dir); err != nil {
			s.warn("reading the last valid front matter: %v", err)
		}
		fm.Stale = values != nil
	}
	if values != nil {
		fm.FrontMatter = *values
	}
	if fm.Steps == nil {
		fm.Steps = []frontmatter.Step{}
	}
	s.FrontMatter = fm
}

// readyToArchive says whether the task is ready by its type's rule. With ReadyLanded,
// everything has landed and nothing is left to do; in the done phase, it also says what's
// missing. Without a phase to say so, not even a stale one, the task must have had commits,
// or a fresh one would be ready. With ReadyClosed, it's the done phase or closed, in any phase,
// and in both cases it says what's in the way. A task whose type mh doesn't know is never ready.
func readyToArchive(ctx context.Context, in *task.Info, fm *FrontMatter, known task.KnownPRs, closed ClosedPRs) (ready bool, blockers []task.Blocker, err error) {
	t := in.TaskType()
	if t == nil || t.Ready == tasktype.ReadyNever {
		return false, nil, nil
	}
	switch {
	case fm.Phase == t.DonePhase, t.Ready == tasktype.ReadyClosed && closed.all(in):
		blockers, err := task.Unlanded(ctx, in, known)
		return len(blockers) == 0, blockers, err
	case fm.Phase == "" && t.Ready == tasktype.ReadyLanded:
		// Before Unlanded, since it needs no git for unmanaged folders.
		if past, err := task.PastBase(ctx, in); err != nil || !past {
			return false, nil, err
		}
		unlanded, err := task.Unlanded(ctx, in, known)
		return len(unlanded) == 0, nil, err
	}
	return false, nil, nil
}

func texts(ps []frontmatter.Problem) []string {
	out := []string{}
	for _, p := range ps {
		out = append(out, p.String())
	}
	return out
}

// known returns nil for the zero time.
func known(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
