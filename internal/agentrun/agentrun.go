// Package agentrun is `mh agent run` (design §13.3): it runs a role through
// its headless harness against a brief, and turns the response into a
// findings file next to the brief in the task's notes/ folder.
package agentrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/harness/headless"
	"github.com/mrpdaemon/mh/internal/prompt"
	"github.com/mrpdaemon/mh/internal/service"
	"github.com/mrpdaemon/mh/internal/task"
)

// NotesDir is the task subfolder findings files must live in.
const NotesDir = "notes"

const (
	recordExt = ".toml"
	maxReason = 1024 // bytes of a failure kept in run.failed and RunStatus
)

// Request is one `mh agent run`. Brief and Out are resolved against Cwd.
type Request struct {
	Role, Brief, Out string
	Resume           bool
	Cwd, Version     string
	// Progress, if set, gets a line for each step of a wait for a service.
	Progress func(line string)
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
	Out      string // absolute findings path
	Session  string
	Warnings []string
	Summary  string // the findings' ## Summary section, on success
	Failure  string
	Service  string   // the service that the run failed on, if its harness never started because of one
	Log      string   // the harness's stderr log, or "" if the run ended before the harness's turn
	LogTail  []string // the last lines of Log or of Service's output, ANSI codes stripped, on failure
}

// Paths are a run's state files in <task>/.mh/runs/, keyed by the findings file name.
type Paths struct{ Session, JSON, Log, Prompt, Record string }

// StatePaths returns the state files for findings file out of the task in taskDir.
func StatePaths(taskDir, out string) Paths {
	base := filepath.Join(runsDir(taskDir), filepath.Base(out))
	return Paths{
		Session: base + ".session",
		JSON:    base + ".json",
		Log:     base + ".log",
		Prompt:  base + ".prompt.md",
		Record:  base + recordExt,
	}
}

func runsDir(taskDir string) string { return filepath.Join(taskDir, task.MetaDir, "runs") }

// Record is the run record in <out-basename>.toml.
type Record struct {
	Role     string    `toml:"role"`
	Harness  string    `toml:"harness"`
	Model    string    `toml:"model"`
	Effort   string    `toml:"effort"`
	Resume   bool      `toml:"resume"`
	Brief    string    `toml:"brief"`
	Out      string    `toml:"out"`
	Session  string    `toml:"session"`
	Started  time.Time `toml:"started"`
	Finished time.Time `toml:"finished"`
	Duration string    `toml:"duration"`
	ExitCode int       `toml:"exit_code"`
	Failure  string    `toml:"failure,omitempty"`
	Warnings []string  `toml:"warnings,omitempty"`
	Usage    string    `toml:"usage,omitempty"` // raw JSON as the harness reported it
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
	harnessName           string
	adapter               *config.Headless
	unsetEnv              []string
	config                *config.Config // with the task's roles
	needs                 []string       // services
	model, effort         string
	timeout               time.Duration
	paths                 Paths
	taskName              string // the event log envelope's task
	session               string // the session to resume
	briefText, promptText string
}

// Run validates the request, waits for the services it needs, runs the harness
// and writes the findings. It returns an error when the run couldn't start: bad
// arguments, config or state. Otherwise it returns an Outcome, failed or not,
// also if a service failed.
func Run(ctx context.Context, l *config.Loaded, req Request) (*Outcome, error) {
	r, err := validate(ctx, l, req)
	if err != nil {
		return nil, err
	}
	o := &Outcome{Out: r.out, Log: r.paths.Log}
	if err := r.buildPrompt(ctx, l, o); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(r.paths.Session), 0o755); err != nil {
		return nil, err
	}
	if r.adapter.PromptVia != headless.ViaFile {
		if err := fsx.WriteFileAtomic(r.paths.Prompt, []byte(r.promptText), 0o600); err != nil {
			return nil, err
		}
	}

	release, waitErr := r.waitForServices(ctx, o)
	defer release()

	rec := &Record{Role: req.Role, Harness: r.harnessName, Model: r.model, Effort: r.effort,
		Resume: req.Resume, Brief: r.brief, Out: r.out, Started: time.Now().UTC()}
	if waitErr != nil {
		rec.Finished, rec.Duration, rec.ExitCode = rec.Started, "0s", -1
		o.Failure = failureReason(ctx.Err(), nil, waitErr)
		o.Log = "" // an earlier run's
		var se *service.Error
		if errors.As(waitErr, &se) {
			o.Service, o.LogTail = se.Service, se.Output
		}
		r.finish(o, rec)
		return o, nil
	}
	before, outBefore := snapshot(ctx, r.taskDir), fileState(r.out)
	rec.Worktrees = before.heads()
	r.logEvent(o, events.RunStarted, events.RunStartedData{Role: req.Role, Harness: r.harnessName, Model: r.model,
		Brief: r.brief, Out: r.out, Resume: req.Resume, PID: os.Getpid()})
	res, runErr := r.invoke(ctx)
	// A cancelled run still gets its second snapshot.
	if changed := before.changed(snapshot(context.WithoutCancel(ctx), r.taskDir)); len(changed) > 0 {
		o.Warnings = append(o.Warnings, "HEAD or status changed during the run in: "+strings.Join(changed, ", "))
	}
	if fileState(r.out) != outBefore {
		o.Warnings = append(o.Warnings, r.out+" was modified during the run")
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
		if err := r.saveSession(o.Session); err != nil {
			o.Warnings = append(o.Warnings, "couldn't save the session: "+err.Error())
		}
	}
	o.Failure = failureReason(ctx.Err(), res, runErr)
	if o.Failure == "" {
		findings, ok := Findings(res.Output.Response)
		if !ok {
			o.Warnings = append(o.Warnings, "the response has no \"## Summary\" line; saved the whole response")
		}
		if err := fsx.WriteFileAtomic(r.out, []byte(findings), 0o644); err != nil {
			o.Failure = "writing the findings: " + err.Error()
		} else {
			o.Summary = Summary(findings)
		}
	}
	if o.Failure != "" {
		o.LogTail = fsx.TailFile(r.paths.Log, 15)
	}
	r.finish(o, rec)
	return o, nil
}

// waitForServices takes a place in each service that the run needs and brings
// them up. The places are the run's until release, which is never nil.
func (r *run) waitForServices(ctx context.Context, o *Outcome) (release func(), err error) {
	release = func() {}
	if len(r.needs) == 0 {
		return release, nil
	}
	m, err := service.New(r.config, r.req.Debug)
	if err != nil {
		return release, err
	}
	m.Progress, m.Interval = r.req.Progress, r.req.ServiceInterval
	waiting := func(name, reason string) {
		r.logEvent(o, events.RunWaiting, events.RunWaitingData{Role: r.req.Role, Out: r.out, Service: name, Reason: reason, PID: os.Getpid()})
	}
	places, err := m.Acquire(ctx, r.needs, func(name string) { waiting(name, events.WaitPlace) })
	if err != nil {
		return release, err
	}
	for _, name := range r.needs {
		if err := m.Up(ctx, name, func() { waiting(name, events.WaitStart) }); err != nil {
			return places, err
		}
	}
	return places, nil
}

// finish logs how the run ended and saves its record.
func (r *run) finish(o *Outcome, rec *Record) {
	if o.Failure == "" {
		d := events.RunFinishedData{Out: r.out, Session: o.Session, DurationS: int64(rec.Finished.Sub(rec.Started) / time.Second),
			Findings: findingCounts(o.Summary)}
		if rec.Usage != "" && json.Valid([]byte(rec.Usage)) {
			d.Usage = json.RawMessage(rec.Usage)
		}
		r.logEvent(o, events.RunFinished, d)
	} else {
		r.logEvent(o, events.RunFailed, events.RunFailedData{Out: r.out, Reason: events.Truncate(o.Failure, maxReason), Session: o.Session})
	}
	rec.Session, rec.Failure, rec.Warnings = o.Session, o.Failure, o.Warnings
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
// older conversation; a run that never started leaves it alone.
func (r *run) saveSession(session string) error {
	if session != "" {
		return fsx.WriteFileAtomic(r.paths.Session, []byte(session+"\n"), 0o644)
	}
	if r.req.Resume {
		return nil
	}
	if err := os.Remove(r.paths.Session); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func validate(ctx context.Context, l *config.Loaded, req Request) (*run, error) {
	r := &run{req: req}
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
	r.taskName = f.FullName
	if l, err = task.Config(ctx, l, r.taskDir, f); err != nil {
		return nil, err
	}

	c := l.Config
	if r.harnessName, r.adapter, err = roleHarness(c, req.Role); err != nil {
		return nil, err
	}
	r.unsetEnv = c.Harnesses[r.harnessName].UnsetEnv
	role := c.Roles.Reviewer
	r.model, r.effort = c.ResolveModel(role.Model), role.Effort
	r.config, r.needs = c, c.Needs(r.harnessName, role.Model)
	// Load validates the reviewer's timeout as positive; an empty one would mean none.
	if role.Timeout != "" {
		if r.timeout, err = time.ParseDuration(role.Timeout); err != nil {
			return nil, fmt.Errorf("roles.%s.timeout: %w", req.Role, err)
		}
	}

	r.brief = abs(req.Cwd, req.Brief)
	if fi, err := os.Stat(r.brief); err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("--brief %s: no such file", req.Brief)
	}
	b, err := os.ReadFile(r.brief)
	if err != nil {
		return nil, err
	}
	r.briefText = string(b)

	if req.Resume {
		if !usesSession(r.adapter) {
			return nil, fmt.Errorf("--resume: harness %q never passes {session}, so it can't resume a run", r.harnessName)
		}
		s, err := os.ReadFile(r.paths.Session)
		if err == nil {
			r.session = strings.TrimSpace(string(s))
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if r.session == "" {
			return nil, fmt.Errorf("--resume: no saved session for %s (the earlier run may have failed); run again without --resume", filepath.Base(r.out))
		}
	}
	return r, nil
}

// roleHarness returns the headless adapter a role runs with.
func roleHarness(c *config.Config, role string) (string, *config.Headless, error) {
	switch role {
	case prompt.RoleCoordinator:
		return "", nil, errors.New("the coordinator runs interactively, not through mh agent run")
	case prompt.RoleBuilder, prompt.RoleExplorer:
		return "", nil, errors.New(config.ProcessPending(role))
	case prompt.RoleTaskSummary, prompt.RoleFindTaskRepos:
		return "", nil, fmt.Errorf("%s runs in the session that asks for it, not through mh agent run", role)
	case prompt.RoleReviewer:
	default:
		return "", nil, fmt.Errorf("unknown role %q", role)
	}
	name := c.RoleHarness(role)
	h := c.Harnesses[name]
	if !h.IsHeadless() {
		return "", nil, fmt.Errorf("the %s's harness %q isn't headless, so mh agent run can't run it (roles.%s.harness)", role, name, role)
	}
	return name, h.Headless, nil
}

// usesSession reports whether the adapter's argv passes {session}, directly or through a group.
func usesSession(h *config.Headless) bool {
	for _, a := range h.Argv {
		args := []string{a}
		if name, ok := strings.CutPrefix(a, "@"); ok {
			args = h.Groups[name]
		}
		for _, g := range args {
			if strings.Contains(g, "{session}") {
				return true
			}
		}
	}
	return false
}

func abs(cwd, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(cwd, p)
}

func (r *run) buildPrompt(ctx context.Context, l *config.Loaded, o *Outcome) error {
	var b strings.Builder
	if r.req.Resume {
		fmt.Fprintf(&b, "## Follow-up review round\n\n%s\n\nReply with the complete current findings; they replace `%s`.\n",
			strings.TrimSpace(r.briefText), r.out)
		r.promptText = b.String()
		return nil
	}
	d, warnings, err := prompt.Build(ctx, l, prompt.Request{
		Role: r.req.Role, Version: r.req.Version, TaskDir: r.taskDir, Cwd: r.req.Cwd,
	})
	if err != nil {
		return err
	}
	o.Warnings = append(o.Warnings, warnings...)
	if err := prompt.Render(&b, d); err != nil {
		return err
	}
	fmt.Fprintf(&b, "\n\n## Brief\n\n- Task folder: %s\n- Findings file, which mh writes from your final response: %s\n\n%s\n",
		r.taskDir, r.out, strings.TrimSpace(r.briefText))
	r.promptText = b.String()
	return nil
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
	// The coordinator's shell passes on its own MH_ROLE, and mh's hooks would
	// take the harness for a second coordinator.
	env := append([]string{"MH_ROLE=" + r.req.Role}, r.req.Env...)
	return headless.Run(ctx, r.adapter, headless.Invocation{
		Prompt: r.promptText, Model: r.model, Effort: r.effort, Session: r.session,
		PromptFile: r.paths.Prompt, MH: r.req.MH, Dir: r.taskDir,
		UnsetEnv: r.unsetEnv, Env: env,
		Timeout: r.timeout, KillGrace: r.req.KillGrace, Stdout: stdout, Stderr: stderr,
	})
}

func writeRecord(path string, rec *Record) error {
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	enc.Indent = ""
	if err := enc.Encode(rec); err != nil {
		return err
	}
	return fsx.WriteFileAtomic(path, buf.Bytes(), 0o644)
}
