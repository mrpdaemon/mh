// Package hook handles the harness's hook calls, `mh hook <event> [<harness>]`
// (design M1 §8). A hook must never break the session it runs in, so nothing here returns
// an error: failures go to the task's .mh/hooks.log.
package hook

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// maxText caps a block reason or added context, in bytes. Claude Code replaces
// context over 10,000 characters with a preview.
const maxText = 9000

// pipeline is what one event runs. Steps run in order; see run for what they do.
type pipeline struct {
	steps []step
	// unneeded says the steps wouldn't change anything. It sees only the payload
	// and the record, and keeps the hot path from loading the config or locking.
	unneeded func(*run) bool
	// subagents lets calls from a subagent through. They carry the session's ID,
	// but say nothing about its own turn.
	subagents bool
}

type step func(*run) error

// pipelines has the events of `mh hook`, with their steps in M1 §8.3's order.
// A dialect can have more.
var pipelines = map[string]pipeline{
	"session-start": {steps: []step{endStale, startSession, reloadAfterCompact}},
	"session-end":   {steps: []step{endSession}},
	"prompt-submit": {steps: []step{startTurn, remindRoles, remindWindDown, remindFrozen, surfaceEdits}},
	"stop":          {steps: []step{checkFrontmatter, snapshotHistory, blockForRoles, blockForWindDown, remindPhase, endTurn}},
	// permission-request must print nothing: output could answer the prompt.
	"permission-request": {steps: []step{rememberPrompt}, unneeded: notRunning, subagents: true},
	"notification":       {steps: []step{requestPermission}, subagents: true},
	"post-tool":          {steps: []step{resumeTurn}, unneeded: nothingToResume, subagents: true},
	"turn-aborted":       {steps: []step{abortTurn}},
}

// Events returns the events that Claude Code's hooks use, sorted.
func Events() []string { return slices.Sorted(maps.Keys(pipelines)) }

// Input is one hook call.
type Input struct {
	Event string
	// Harness says whose payload and output it is; "" means Claude Code.
	Harness string
	Stdin   io.Reader // the harness's JSON payload
	Stdout  io.Writer // gets nothing, or one JSON object
	Getenv  func(string) string
	PID     int // the hook process's own
	Now     time.Time

	Version string // mh's, for the prompts
}

// run is one call in progress. Steps read the payload and the record, and ask
// for effects with emit, change, block and addContext; commit carries those out
// after the last step, followed by after callbacks outside the session lock.
type run struct {
	in      Input
	dialect dialect
	payload payload
	taskDir string
	managed bool            // taskDir is confirmed to be an active task
	record  *session.Record // as it was before the steps; nil when there's none

	started         *events.Event // a new session's session.started, which goes first
	events          []events.Event
	changes         []change
	saves           []func() error // files to write once the events are logged
	after           []func() error // post-commit actions run outside the session lock
	pendingApproval bool           // fallback if pending-approval marker write failed
	reasons         []string
	context         []string
	errs            []error

	ctx   context.Context // for steps that run commands
	name  string          // see taskName
	proc  *procx.Proc     // see harness
	coord *bool           // see coordinator
	typ   *tasktype.Type  // see taskType
	typed bool            // typ is set, perhaps to nil
	phase string          // the coordinator's, once checkFrontmatter found it valid
}

// change edits the session's current record under the lock; a zero Started
// means it's new. Changes run after all steps, so they know whether the call
// blocks. They may emit events, but not block.
type change func(rec *session.Record) error

// Run handles one hook call.
func Run(ctx context.Context, in Input) {
	r := &run{ctx: ctx, in: in}
	defer func() {
		r.writeLog()
		// The harness may still be writing, and shouldn't get a broken pipe.
		_, _ = io.Copy(io.Discard, in.Stdin)
	}()
	if d := dialects[in.Harness]; d.gate != nil && in.Event == gateEvent {
		r.fail(safely(func() error { return r.gate(d) }))
		return
	}
	if role := in.Getenv("MH_ROLE"); role != "" && role != session.RoleCoordinator {
		return
	}
	r.fail(safely(r.handle))
}

func (r *run) handle() error {
	d, speaks := dialects[cmp.Or(r.in.Harness, config.HarnessClaudeCode)]
	if !speaks {
		d = claudeCode // only to find the task, whose log gets the error
	}
	r.dialect, r.payload = d, d.read(r.in.Stdin)
	if r.findTask(); r.taskDir == "" {
		return nil
	}
	p, known := d.pipeline(r.in.Event, &r.payload)
	usable := session.ValidID(r.payload.SessionID)
	if speaks && known && usable {
		if r.payload.AgentID != "" && !p.subagents {
			return nil
		}
		rec, err := session.Load(r.taskDir, r.payload.SessionID)
		if err == nil {
			r.record = rec
		} else if !errors.Is(err, fs.ErrNotExist) {
			r.fail(err)
		}
		if p.unneeded != nil && p.unneeded(r) {
			return nil
		}
	}
	if !r.managed && !r.confirmTask() {
		return nil
	}
	switch {
	case !speaks:
		return fmt.Errorf("unknown harness %q", r.in.Harness)
	case !known:
		return errors.New("unknown event")
	case !usable:
		return fmt.Errorf("the payload has no usable %s", d.idField)
	}
	if other := r.replacement(r.record); other != nil {
		r.noteReplaced(other)
		return r.print()
	}
	if d.complete != nil {
		r.fail(safely(func() error { return d.complete(r) }))
	}
	for _, s := range p.steps {
		r.fail(safely(func() error { return s(r) }))
	}
	r.commit()
	for _, fn := range r.after {
		r.fail(safely(fn))
	}
	return r.print()
}

// findTask sets taskDir to $MH_TASK_DIR, or else to the closest folder above
// the payload's cwd that looks like a task, which confirmTask must then check.
func (r *run) findTask() {
	if dir := r.in.Getenv("MH_TASK_DIR"); filepath.IsAbs(dir) && task.IsManaged(dir) {
		r.taskDir, r.managed = dir, true
		return
	}
	dir := r.payload.Cwd
	if !filepath.IsAbs(dir) {
		return
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	for !task.IsManaged(dir) {
		parent := filepath.Dir(dir)
		if parent == dir {
			return
		}
		dir = parent
	}
	r.taskDir = dir
}

// loadPaths is a variable so that a test can count the calls.
var loadPaths = config.LoadPaths

// confirmTask checks that taskDir is directly under tasks_dir, which leaves out
// archived tasks. Problems elsewhere in the config don't matter.
func (r *run) confirmTask() bool {
	paths, _ := loadPaths()
	real, err := filepath.EvalSymlinks(r.taskDir)
	if err != nil || !filepath.IsAbs(paths.TasksDir) {
		return false
	}
	dir, ok, err := task.Containing(paths.TasksDir, real)
	r.managed = err == nil && ok && dir == real
	return r.managed
}

func (r *run) emit(typ string, data any) error {
	ev, err := events.New("", typ, data)
	if err == nil {
		r.events = append(r.events, ev)
	}
	return err
}

func (r *run) change(c change) { r.changes = append(r.changes, c) }

// block keeps the turn from ending, for the given reason. Only the
// coordinator's turn is ever blocked, and never twice in a row.
func (r *run) block(reason string) {
	if r.coordinator() && !r.payload.StopHookActive {
		r.reasons = append(r.reasons, reason)
	}
}

func (r *run) blocked() bool { return len(r.reasons) > 0 }

// addContext adds a line to the agent's context. Only session-start,
// prompt-submit and model-call support it, and in fx post-tool.
func (r *run) addContext(line string) { r.context = append(r.context, line) }

func (r *run) fail(err error) {
	if err != nil {
		r.errs = append(r.errs, err)
	}
}

// commit holds the session lock throughout, so that calls running at the same
// time each see the other's record and front-matter snapshot. The events come
// first: a crash then repeats them instead of losing them.
func (r *run) commit() {
	if len(r.changes) == 0 && len(r.events) == 0 && len(r.saves) == 0 {
		return
	}
	r.fail(session.Update(r.taskDir, r.payload.SessionID, func(rec *session.Record, _ bool) (bool, error) {
		if other := r.replacement(rec); other != nil { // since handle read the record
			r.started, r.events, r.changes, r.saves, r.after = nil, nil, nil, nil, nil
			r.reasons, r.context = nil, nil
			r.noteReplaced(other)
			return false, nil
		}
		before := *rec
		for _, c := range r.changes {
			saved, started, logged, saves, added := *rec, r.started, r.events, r.saves, r.context
			if err := safely(func() error { return c(rec) }); err != nil {
				r.fail(err)
				*rec, r.started, r.events, r.saves, r.context = saved, started, logged, saves, added
			}
		}
		if err := r.appendEvents(); err != nil {
			r.fail(err)
		} else {
			for _, save := range r.saves {
				r.fail(save())
			}
		}
		return *rec != before, nil
	}))
}

func (r *run) appendEvents() error {
	if r.started != nil {
		r.events = slices.Insert(r.events, 0, *r.started)
	}
	if len(r.events) == 0 {
		return nil
	}
	name := r.taskName()
	for i := range r.events {
		ev := &r.events[i]
		ev.Task, ev.Session, ev.TS = name, r.payload.SessionID, events.Time{Time: r.in.Now}
	}
	return events.Append(r.taskDir, r.events...)
}

func (r *run) print() error {
	reason := events.Truncate(strings.Join(r.reasons, "\n\n"), maxText)
	added := events.Truncate(strings.Join(r.context, "\n"), maxText)
	if reason == "" && added == "" {
		return nil
	}
	return r.write(r.dialect.encode(&r.payload, reason, added))
}

func (r *run) write(answer any) error {
	if answer == nil {
		return nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(answer); err != nil {
		return err
	}
	_, err := r.in.Stdout.Write(buf.Bytes())
	return err
}

// coordinator reports whether this is the coordinator's session. A session
// without a live record is one if it would claim the role.
func (r *run) coordinator() bool {
	if r.coord != nil {
		return *r.coord
	}
	var is bool
	if r.record != nil && running(r.record) {
		is = r.record.Role == session.RoleCoordinator
	} else {
		rec := r.record
		if rec == nil {
			rec = &session.Record{}
		}
		role, _, err := r.role(rec, "")
		r.fail(err)
		is = role == session.RoleCoordinator
	}
	r.coord = &is
	return is
}

// taskName is the task's full name, for events.
func (r *run) taskName() string {
	if r.name == "" {
		r.name = filepath.Base(r.taskDir)
		if f, err := task.Load(r.taskDir); err != nil {
			r.fail(err)
		} else if f.FullName != "" {
			r.name = f.FullName
		}
	}
	return r.name
}

// taskType is the task's type. It's nil if this mh doesn't know the type: then the steps
// that check something against it do nothing.
func (r *run) taskType() *tasktype.Type {
	if !r.typed {
		r.typ, _ = task.TypeOf(r.taskDir) // taskName reports the error
		r.typed = true
	}
	return r.typ
}

// harness is the process the session runs in, or the zero Proc if unknown.
func (r *run) harness() procx.Proc {
	if r.proc == nil {
		p, err := procx.Harness(r.in.PID)
		r.fail(err)
		r.proc = &p
	}
	return *r.proc
}

// now is the time for records, which hold whole seconds.
func (r *run) now() time.Time { return r.in.Now.UTC().Truncate(time.Second) }

// safely turns a panic in fn into an error.
func safely(fn func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("panic: %v: %s", v, debug.Stack())
		}
	}()
	return fn()
}
