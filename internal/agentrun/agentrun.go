// Package agentrun is `mh agent run` (design §13.3): it runs a role through
// its headless harness against a brief, and turns the response into a report or
// findings file next to the brief in the task's notes/ folder.
package agentrun

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/harness/headless"
	"github.com/mrpdaemon/mh/internal/prompt"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/service"
	"github.com/mrpdaemon/mh/internal/task"
)

// NotesDir is the task subfolder that --out must be in.
const NotesDir = "notes"

const (
	recordExt = ".toml"
	maxReason = 1024 // bytes of a failure kept in run.failed and RunStatus
)

// Request is one `mh agent run`. Brief, Out and Worktree are resolved against Cwd.
type Request struct {
	Role, Brief, Out string
	Review           string // for Finish only: the ID from Begin
	Worktree         string // for a builder only
	Step             int    // for a builder only: a step of design.md, or 0
	Resume           bool
	Cwd, Version     string
	// Progress, if set, gets a line for each step of a wait for a service.
	Progress func(line string)
	// Heartbeat is how often Progress also gets a line that the run goes on, if the
	// coordinator's harness needs that. Zero means never.
	Heartbeat time.Duration
	// Debug receives tmux command lines when MH_DEBUG=1.
	Debug io.Writer

	// For tests: the {mh} binary, extra harness environment, the
	// SIGTERM-to-SIGKILL grace period, and how often a wait for a service looks
	// again. Zero values use the defaults.
	MH              string
	Env             []string
	KillGrace       time.Duration
	ServiceInterval time.Duration
}

// Outcome is what a run that started produced. Failure is "" on success.
type Outcome struct {
	Role         string
	Harness      string
	RunAs        string // config.RunSubagent, or "" for a process
	Out          string // absolute path of the findings or report
	Session      string
	Warnings     []string
	Summary      string        // a reviewer's ## Summary section, on success
	Report       string        // another role's whole response, on success
	Worktree     string        // a builder's, by folder name
	Commits      []gitx.Commit // a builder's, oldest first
	CommitsKnown bool          // false if mh can't tell, which is a warning
	Failure      string
	Limit        *events.Limit // set if the run failed because Harness is out of usage
	Service      string        // the service that the run failed on, if its harness never started because of one
	Log          string        // the harness's stderr log, or "" if the run ended before the harness's turn
	LogTail      []string      // the last lines of Log or of Service's output, ANSI codes stripped, on failure
}

// Paths are a run's state files in <task>/.mh/runs/, keyed by the name of --out.
type Paths struct{ Session, JSON, Log, Prompt, Record, Begin string }

// StatePaths returns the state files for --out of the task in taskDir.
func StatePaths(taskDir, out string) Paths {
	base := filepath.Join(runsDir(taskDir), filepath.Base(out))
	return Paths{
		Session: base + ".session",
		JSON:    base + ".json",
		Log:     base + ".log",
		Prompt:  base + ".prompt.md",
		Record:  base + recordExt,
		Begin:   base + ".begin", // without recordExt, which would make it a run record
	}
}

func runsDir(taskDir string) string { return filepath.Join(taskDir, task.MetaDir, "runs") }

// Record is the run record in <out-basename>.toml.
type Record struct {
	Role        string    `toml:"role"`
	RunAs       string    `toml:"run_as,omitempty"` // config.RunSubagent, or empty for a process
	Harness     string    `toml:"harness"`
	Model       string    `toml:"model"`
	Effort      string    `toml:"effort"`
	Permissions string    `toml:"permissions"`        // empty for a subagent, or if only the harness's argv decided
	Worktree    string    `toml:"worktree,omitempty"` // a builder's
	Step        int       `toml:"step,omitzero"`
	Resume      bool      `toml:"resume"`
	Brief       string    `toml:"brief"`
	Out         string    `toml:"out"`
	Session     string    `toml:"session"`
	Started     time.Time `toml:"started"`
	Finished    time.Time `toml:"finished"`
	Duration    string    `toml:"duration"`
	ExitCode    int       `toml:"exit_code"`
	Failure     string    `toml:"failure,omitempty"`
	// Limit is an empty table if the reset time is unknown.
	Limit    *events.Limit `toml:"limit,omitempty"`
	Warnings []string      `toml:"warnings,omitempty"`
	Commits  *int          `toml:"commits,omitempty"` // a builder's; nil if mh couldn't tell
	Usage    string        `toml:"usage,omitempty"`   // raw JSON as the harness reported it
	// Worktrees has each readable worktree as it was before the run, by folder name.
	Worktrees map[string]WorktreeHead `toml:"worktrees,omitempty"`
}

// WorktreeHead is the commit a run started from. Dirty means that the worktree had uncommitted changes too.
type WorktreeHead struct {
	Head  string `toml:"head"`
	Dirty bool   `toml:"dirty"`
}

// run is a validated request.
type run struct {
	req                   Request
	brief, out, taskDir   string
	worktree              string // a builder's, by folder name
	harnessName           string
	adapter               *config.Headless
	unsetEnv, env         []string
	config                *config.Config // with the task's roles
	needs                 []string       // services
	model, effort         string
	access                string // the value of permissions, or "" if only argv decides
	timeout               time.Duration
	paths                 Paths
	taskName              string // the event log envelope's task
	session               string // the session to resume, or a fresh run's given one
	briefText, promptText string
	progressMu            sync.Mutex
}

// Run validates the request, waits for the services it needs, runs the harness
// and writes the findings or report. It returns an error when the run couldn't
// start: bad arguments, config or state. Otherwise it returns an Outcome, failed
// or not, also if a service failed.
func Run(ctx context.Context, l *config.Loaded, req Request) (*Outcome, error) {
	r, err := validate(ctx, l, req)
	if err != nil {
		return nil, err
	}
	unlock, err := r.lockWorktree()
	if err != nil {
		return nil, err
	}
	defer unlock()
	last, err := findLastRun(r.taskDir, r.out)
	if err != nil {
		return nil, err
	}
	if err := r.checkLastRun(last); err != nil {
		return nil, err
	}
	if r.givesNewSession() {
		r.session = newSessionID()
	}
	if r.env, err = r.environ(ctx); err != nil {
		return nil, err
	}
	o := &Outcome{Role: req.Role, Harness: r.harnessName, Out: r.out, Worktree: r.worktree, Log: r.paths.Log}
	if err := r.buildPrompt(ctx, l, o); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(r.paths.Session), 0o755); err != nil {
		return nil, err
	}
	// A late mh agent finish mustn't replace this run's findings.
	if err := removeFile(r.paths.Begin); err != nil {
		return nil, err
	}
	if r.adapter.PromptVia != headless.ViaFile {
		if err := fsx.WriteFileAtomic(r.paths.Prompt, []byte(r.promptText), 0o600); err != nil {
			return nil, err
		}
	}
	if !last.sameSession(r) {
		// The record is about to name this harness and worktree, which the old session doesn't fit.
		if err := r.removeSession(); err != nil {
			return nil, err
		}
	}

	if req.Heartbeat > 0 && config.NeedsProgress(r.config.Roles.Coordinator.Harness) {
		defer heartbeat(req.Heartbeat, r.progress)()
	}
	release, waitErr := r.waitForServices(ctx, o)
	defer release()

	rec := &Record{Role: req.Role, Harness: r.harnessName, Model: r.model, Effort: r.effort, Permissions: r.access,
		Worktree: r.worktree, Step: req.Step, Resume: req.Resume, Brief: r.brief, Out: r.out, Started: time.Now().UTC()}
	notStarted := func(err error) (*Outcome, error) {
		rec.Finished, rec.ExitCode = time.Now().UTC(), -1
		rec.Duration = rec.Finished.Sub(rec.Started).Round(time.Second).String()
		o.Failure = failureReason(ctx.Err(), nil, err)
		o.Log = "" // an earlier run's
		var se *service.Error
		if errors.As(err, &se) {
			o.Service, o.LogTail = se.Service, se.Output
		}
		r.finish(o, rec)
		return o, nil
	}
	if waitErr != nil {
		return notStarted(waitErr)
	}
	before, outBefore := snapshot(ctx, r.taskDir, r.worktree), fileState(r.out)
	r.logEvent(o, events.RunStarted, events.RunStartedData{Role: req.Role, RunAs: config.RunProcess, Harness: r.harnessName, Model: r.model,
		Brief: r.brief, Out: r.out, Resume: req.Resume, Worktree: r.worktree, Step: req.Step, PID: os.Getpid()})
	// mh down sets the mark before it reads the log, so it sees this run or this sees the mark.
	if err := task.CheckWindDown(r.taskDir, r.taskName); err != nil {
		return notStarted(err)
	}
	rec.Worktrees = before.heads()
	res, runErr := r.invoke(ctx)
	// A cancelled run still gets its second snapshot.
	after := snapshot(context.WithoutCancel(ctx), r.taskDir, r.worktree)
	r.checkUntouched(o, before, after, outBefore)
	if req.Role == prompt.RoleBuilder {
		r.checkWork(context.WithoutCancel(ctx), o, rec, before[r.worktree], after[r.worktree])
	}
	rec.Finished = time.Now().UTC()
	rec.Duration = rec.Finished.Sub(rec.Started).Round(time.Second).String()

	switch {
	case runErr != nil:
		rec.ExitCode = -1
	default:
		rec.ExitCode = res.ExitCode
		if res.WriteErr != nil {
			o.Warnings = append(o.Warnings, "couldn't save the harness output in "+filepath.Dir(r.paths.Log)+": "+res.WriteErr.Error())
		}
		if res.Output != nil {
			rec.Usage = string(res.Output.Usage)
			o.Session = res.Output.Session
		}
		if r.adapter.Session == config.SessionGiven {
			o.Session = r.session
		}
		if err := r.saveSession(o.Session); err != nil {
			o.Warnings = append(o.Warnings, "couldn't save the session: "+err.Error())
		}
	}
	o.Failure = failureReason(ctx.Err(), res, runErr)
	o.Limit = usageLimit(o.Failure, res)
	if o.Failure == "" {
		r.save(o, res.Output.Response)
	}
	if o.Failure != "" {
		o.LogTail = fsx.TailFile(r.paths.Log, 15)
	}
	r.finish(o, rec)
	return o, nil
}

// checkUntouched warns about changes since before that no agent should have made:
// to a worktree that isn't a builder's own, or to --out.
func (r *run) checkUntouched(o *Outcome, before, after state, outBefore string) {
	changed := slices.DeleteFunc(before.changed(after), func(dir string) bool { return dir == r.worktree })
	if len(changed) > 0 {
		o.Warnings = append(o.Warnings, "HEAD or status changed during the run in: "+strings.Join(changed, ", "))
	}
	if fileState(r.out) != outBefore {
		o.Warnings = append(o.Warnings, r.out+" was modified during the run")
	}
}

// save writes the response, or only the findings in a reviewer's, to --out.
func (r *run) save(o *Outcome, response string) {
	if r.req.Role != prompt.RoleReviewer {
		report := strings.TrimRight(response, "\n") + "\n"
		if err := fsx.WriteFileAtomic(r.out, []byte(report), 0o644); err != nil {
			o.Failure = "writing the report: " + err.Error()
			return
		}
		o.Report = report
		return
	}
	findings, ok := Findings(response)
	if !ok {
		o.Warnings = append(o.Warnings, "the response has no \"## Summary\" line; saved the whole response")
	}
	if err := fsx.WriteFileAtomic(r.out, []byte(findings), 0o644); err != nil {
		o.Failure = "writing the findings: " + err.Error()
		return
	}
	o.Summary = Summary(findings)
}

// progress passes a line on. The heartbeat calls it from a goroutine of its own.
func (r *run) progress(line string) {
	if r.req.Progress == nil {
		return
	}
	r.progressMu.Lock()
	defer r.progressMu.Unlock()
	r.req.Progress(line)
}

// waitForServices takes a place in each service that the run needs and brings
// them up. The places are the run's until release, which is never nil. If the
// task begins to wind down, the wait ends with an error.
func (r *run) waitForServices(ctx context.Context, o *Outcome) (release func(), err error) {
	release = func() {}
	if len(r.needs) == 0 {
		return release, nil
	}
	m, err := service.New(r.config, r.req.Debug)
	if err != nil {
		return release, err
	}
	m.Progress, m.Interval = r.progress, r.req.ServiceInterval
	waiting := func(name, reason string) {
		r.logEvent(o, events.RunWaiting, events.RunWaitingData{Role: r.req.Role, Out: r.out, Service: name, Reason: reason, PID: os.Getpid()})
	}
	parent := ctx
	ctx, cancel := context.WithCancelCause(parent)
	go r.watchWindDown(ctx, cancel)
	defer func() {
		if cause := context.Cause(ctx); cause != nil && parent.Err() == nil {
			err = cause
		}
		cancel(nil)
	}()
	places, err := m.Acquire(ctx, r.needs, func(name string) { waiting(name, events.WaitPlace) })
	if err != nil {
		return release, err
	}
	for _, name := range r.needs {
		if err := task.CheckWindDown(r.taskDir, r.taskName); err != nil {
			return places, err
		}
		if err := m.Up(ctx, name, func() { waiting(name, events.WaitStart) }); err != nil {
			return places, err
		}
	}
	return places, nil
}

// watchWindDown cancels ctx once the task is winding down, with the refusal as the cause.
func (r *run) watchWindDown(ctx context.Context, cancel context.CancelCauseFunc) {
	tick := time.NewTicker(cmp.Or(r.req.ServiceInterval, time.Second))
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := task.CheckWindDown(r.taskDir, r.taskName); err != nil {
				cancel(err)
				return
			}
		}
	}
}

// finish logs how the run ended and saves its record.
func (r *run) finish(o *Outcome, rec *Record) {
	if o.Failure == "" {
		d := events.RunFinishedData{Out: r.out, Session: o.Session, DurationS: int64(rec.Finished.Sub(rec.Started) / time.Second),
			Findings: findingCounts(o.Summary), Commits: rec.Commits}
		if rec.Usage != "" && json.Valid([]byte(rec.Usage)) {
			d.Usage = json.RawMessage(rec.Usage)
		}
		r.logEvent(o, events.RunFinished, d)
	} else {
		r.logEvent(o, events.RunFailed, events.RunFailedData{Harness: rec.Harness, Model: rec.Model, Out: r.out,
			Reason: events.Truncate(o.Failure, maxReason), Session: o.Session, Limit: o.Limit})
	}
	rec.Session, rec.Failure, rec.Limit, rec.Warnings = o.Session, o.Failure, o.Limit, o.Warnings
	if err := writeRecord(r.paths.Record, rec); err != nil {
		o.Warnings = append(o.Warnings, "couldn't save the run record: "+err.Error())
	}
}

// failureReason returns why a run failed, or "". A shutdown can end the harness before mh sees its own signal.
func failureReason(ctxErr error, res *headless.Result, runErr error) string {
	var reason string
	if runErr != nil {
		reason = runErr.Error()
	} else {
		reason = res.Failure()
	}
	timedOut := res != nil && res.TimedOut
	if reason != "" && !timedOut && ctxErr != nil {
		return headless.Cancelled
	}
	return reason
}

// logEvent appends to the task's event log; a failure is only a warning.
func (r *run) logEvent(o *Outcome, typ string, data any) {
	if err := task.LogEvent(r.taskDir, r.taskName, typ, data); err != nil {
		o.Warnings = append(o.Warnings, err.Error())
	}
}

// saveSession records the session of a run whose harness started. A fresh
// run without one drops the old session, so --resume never continues an
// older conversation; a run that never started leaves it alone, unless mh had
// already replaced it with a given one.
func (r *run) saveSession(session string) error {
	if session != "" {
		return fsx.WriteFileAtomic(r.paths.Session, []byte(session+"\n"), 0o644)
	}
	if r.req.Resume {
		return nil
	}
	return r.removeSession()
}

func (r *run) removeSession() error { return removeFile(r.paths.Session) }

func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// givesNewSession reports whether mh picks the session ID of this run.
func (r *run) givesNewSession() bool {
	return r.adapter.Session == config.SessionGiven && !r.req.Resume
}

// newSessionID returns a random version-4 UUID.
func newSessionID() string {
	var b [16]byte
	rand.Read(b[:]) // never fails
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// open checks --out, and that the task has the role that command is for. It returns the
// config with the task's roles.
func (r *run) open(ctx context.Context, l *config.Loaded, command, role string) (*config.Loaded, error) {
	req := r.req
	r.out = abs(req.Cwd, req.Out)
	notes := filepath.Dir(r.out)
	r.taskDir = filepath.Dir(notes)
	if filepath.Base(notes) != NotesDir || !task.IsManaged(r.taskDir) {
		return nil, fmt.Errorf("--out %s must be in the %s/ folder of a task made with mh task new (one with %s)",
			req.Out, NotesDir, filepath.Join(task.MetaDir, task.FileName))
	}
	if fi, err := os.Stat(notes); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("--out %s: %s is not a folder", req.Out, notes)
	}
	if fi, err := os.Stat(r.out); err == nil && !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("--out %s exists and isn't a regular file", req.Out)
	}
	r.paths = StatePaths(r.taskDir, r.out)
	f, err := task.Load(r.taskDir)
	if err != nil {
		return nil, err
	}
	if err := task.CheckRole(&task.Entry{Name: filepath.Base(r.taskDir), Dir: r.taskDir, File: f}, command, role); err != nil {
		return nil, err
	}
	r.taskName = f.FullName
	return task.Config(ctx, l, r.taskDir, f)
}

func (r *run) readBrief() error {
	r.brief = abs(r.req.Cwd, r.req.Brief)
	if fi, err := os.Stat(r.brief); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("--brief %s: no such file", r.req.Brief)
	}
	b, err := os.ReadFile(r.brief)
	r.briefText = string(b)
	return err
}

func validate(ctx context.Context, l *config.Loaded, req Request) (*run, error) {
	r := &run{req: req}
	l, err := r.open(ctx, l, "mh agent run "+req.Role, req.Role)
	if err != nil {
		return nil, err
	}
	if err := task.CheckWindDown(r.taskDir, r.taskName); err != nil {
		return nil, err
	}
	c := l.Config
	if r.harnessName, r.adapter, err = roleHarness(l, req.Role); err != nil {
		return nil, err
	}
	r.unsetEnv = c.Harnesses[r.harnessName].UnsetEnv
	role := c.Role(req.Role)
	r.model, r.effort = c.ResolveModel(role.Model), role.Effort
	r.access, _ = l.Permissions(req.Role)
	r.config, r.needs = c, c.Needs(r.harnessName, role.Model)
	// Load validates the timeouts as positive; an empty one would mean none.
	if role.Timeout != "" {
		if r.timeout, err = time.ParseDuration(role.Timeout); err != nil {
			return nil, fmt.Errorf("roles.%s.timeout: %w", req.Role, err)
		}
	}
	if req.Role == prompt.RoleBuilder {
		if r.worktree, err = findWorktree(r.taskDir, abs(req.Cwd, req.Worktree)); err != nil {
			return nil, fmt.Errorf("--worktree %s %w", req.Worktree, err)
		}
	}

	if err := r.readBrief(); err != nil {
		return nil, err
	}
	return r, nil
}

// roleHarness returns the headless adapter a role runs with.
func roleHarness(l *config.Loaded, role string) (string, *config.Headless, error) {
	c := l.Config
	switch role {
	case prompt.RoleCoordinator:
		return "", nil, errors.New("the coordinator runs interactively, not through mh agent run")
	case prompt.RoleBuilder, prompt.RoleExplorer, prompt.RoleReviewer:
		if mode := l.RunMode(role); mode.As != config.RunProcess {
			why := fmt.Sprintf("the %s runs %s, so the coordinator starts it, not mh agent run; roles.%s.run_as = %q makes it a separate process",
				role, mode, role, config.RunProcess)
			if role == prompt.RoleReviewer {
				// It may have become a subagent since the coordinator loaded its instructions.
				why += "; if your instructions say to run this command, load them again with mh role coordinator"
			}
			return "", nil, errors.New(why)
		}
	default:
		if prompt.InAnySession(role) {
			return "", nil, fmt.Errorf("%s runs in the session that asks for it, not through mh agent run", role)
		}
		return "", nil, fmt.Errorf("unknown role %q", role)
	}
	name := c.RoleHarness(role)
	h := c.Harnesses[name]
	if !h.IsHeadless() {
		return "", nil, fmt.Errorf("the %s's harness %q isn't headless, so mh agent run can't run it (roles.%s.harness)", role, name, role)
	}
	return name, h.Headless, nil
}

func abs(cwd, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(cwd, p)
}

func (r *run) buildPrompt(ctx context.Context, l *config.Loaded, o *Outcome) error {
	brief := strings.TrimSpace(r.briefText)
	worktree := ""
	if r.worktree != "" {
		worktree = "- Worktree: " + filepath.Join(r.taskDir, r.worktree) + "\n"
	}
	if r.req.Resume {
		if r.req.Role == prompt.RoleReviewer {
			r.promptText = fmt.Sprintf("## Follow-up review round\n\n%s\n\nReply with the complete current findings; they replace `%s`.\n", brief, r.out)
			return nil
		}
		if worktree != "" {
			worktree += "\n"
		}
		r.promptText = fmt.Sprintf("## Follow-up\n\n%s%s\n\nEnd with a complete report, as before; it replaces `%s`.\n", worktree, brief, r.out)
		return nil
	}
	d, warnings, err := prompt.Build(ctx, l, prompt.Request{
		Role: r.req.Role, Version: r.req.Version, Step: r.req.Step, Process: true, TaskDir: r.taskDir, Cwd: r.req.Cwd,
	})
	if err != nil {
		return err
	}
	o.Warnings = append(o.Warnings, warnings...)
	var b strings.Builder
	if err := prompt.Render(&b, d); err != nil {
		return err
	}
	file := "Report"
	if r.req.Role == prompt.RoleReviewer {
		file = "Findings file"
	}
	fmt.Fprintf(&b, "\n\n## Brief\n\n- Task folder: %s\n%s- %s, which mh writes from your final response: %s\n\n%s\n",
		r.taskDir, worktree, file, r.out, brief)
	r.promptText = b.String()
	return nil
}

// environ returns the harness's environment.
func (r *run) environ(ctx context.Context) ([]string, error) {
	f, err := task.Load(r.taskDir)
	if err != nil {
		return nil, err
	}
	// mh may run under an agent of another task, whose git settings don't belong here.
	env := runner.Unset(gitx.StripConfig(os.Environ()), r.unsetEnv)
	// The coordinator's shell passes on its own MH_ROLE, and mh's hooks would
	// take the harness for a second coordinator.
	env = append(append(env, "MH_ROLE="+r.req.Role), r.req.Env...)
	if gates.Untrusted(f) {
		return gates.TreeEnv(ctx, r.config, r.taskDir, env)
	}
	block, err := gates.PushBlock(ctx, r.config, r.taskDir, env)
	return append(env, block...), err
}

func (r *run) invoke(ctx context.Context) (*headless.Result, error) {
	stdout, err := os.Create(r.paths.JSON)
	if err != nil {
		return nil, err
	}
	defer stdout.Close()
	stderr, err := os.Create(r.paths.Log)
	if err != nil {
		return nil, err
	}
	defer stderr.Close()
	if r.givesNewSession() {
		// Saved now, so that a run that's killed can still be resumed.
		if err := r.saveSession(r.session); err != nil {
			return nil, fmt.Errorf("saving the session: %w", err)
		}
	}
	res, err := headless.Run(ctx, r.adapter, headless.Invocation{
		Prompt: r.promptText, Model: r.model, Effort: r.effort, Session: r.session,
		Access: r.access, ReadOnly: r.req.Role != prompt.RoleBuilder,
		PromptFile: r.paths.Prompt, MH: r.req.MH, Dir: r.taskDir,
		Env:     r.env,
		Timeout: r.timeout, KillGrace: r.req.KillGrace, Stdout: stdout, Stderr: stderr,
	})
	if err != nil && r.givesNewSession() {
		err = errors.Join(err, r.removeSession())
	}
	return res, err
}

func writeRecord(path string, rec any) error {
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	enc.Indent = ""
	if err := enc.Encode(rec); err != nil {
		return err
	}
	return fsx.WriteFileAtomic(path, buf.Bytes(), 0o644)
}
