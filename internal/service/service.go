// Package service starts what models and harnesses need running first, such as
// a local model server, and shares it between runs (design M2.5 §10).
package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/runner/tmux"
	"github.com/mrpdaemon/mh/internal/xdg"
)

// Files in a service's state folder. A place is a file too: place-0, place-1, ….
const (
	lockFile    = "lock"       // flock, held while starting or stopping
	startPrefix = "start-"     // then a random part: one launch's start command, until its process claims it
	claimFile   = "claim"      // flock, held from claiming a start command until the process is recorded
	stateFile   = "state.toml" // the process that mh started
	logFile     = "log"        // the output of a background process
)

// tailLines is how many lines of output an Error has.
const tailLines = 15

// DefaultInterval is a string so that a test build can shorten it with
// -ldflags -X. Users have no setting for it.
var DefaultInterval = "1s"

// Manager checks, starts and stops services. New makes one for the config.
type Manager struct {
	Services map[string]*config.Service
	Launcher Launcher
	// Dir has a state folder for each service.
	Dir string
	// MH is the binary that becomes the service; empty means the running one.
	MH string
	// Progress, if set, gets a line for each thing worth telling the user.
	Progress func(line string)

	// Zero values mean the defaults: 5 seconds for a check, DefaultInterval
	// between two tries of anything, and 10 seconds from SIGTERM to SIGKILL.
	CheckTimeout, Interval, KillGrace time.Duration
}

// New returns a manager for the config's services that starts them the way
// runner.kind asks for: in a tmux window, or in the background. debug receives
// tmux command lines when MH_DEBUG=1.
func New(c *config.Config, debug io.Writer) (*Manager, error) {
	state, err := xdg.StateDir()
	if err != nil {
		return nil, err
	}
	m := &Manager{Services: c.Services, Dir: filepath.Join(state, "services"), Launcher: Background{}}
	if c.Runner.Kind == config.RunnerTmux {
		m.Launcher = &Tmux{Runner: &tmux.Runner{Socket: c.Runner.Tmux.Socket, DebugOut: debug}, Session: c.Runner.Tmux.TaskSession("")}
	}
	return m, nil
}

// Error is a service that isn't running, or that mh couldn't stop.
type Error struct {
	Service string
	// Reason is one line, for the user.
	Reason string
	// Output has the last lines that the service printed, if mh started it.
	Output []string
}

// Error returns only the reason. The caller prints Output.
func (e *Error) Error() string { return e.Reason }

func fail(name, format string, a ...any) *Error {
	return &Error{Service: name, Reason: name + " " + fmt.Sprintf(format, a...)}
}

func (m *Manager) service(name string) (*config.Service, error) {
	if s := m.Services[name]; s != nil {
		return s, nil
	}
	return nil, fmt.Errorf("unknown service %q", name)
}

func (m *Manager) dir(name string) string { return filepath.Join(m.Dir, name) }

func (m *Manager) progress(format string, a ...any) {
	if m.Progress != nil {
		m.Progress(fmt.Sprintf(format, a...))
	}
}

func (m *Manager) interval() time.Duration { return cmp.Or(m.Interval, defaultInterval()) }

func defaultInterval() time.Duration {
	if d, err := time.ParseDuration(DefaultInterval); err == nil && d > 0 {
		return d
	}
	return time.Second
}

// Up returns once the service's check passes, and starts the service if needed.
// It calls starting, if set, when it's about to wait for that. If the service
// doesn't get ready, the error is an *Error.
func (m *Manager) Up(ctx context.Context, name string, starting func()) error {
	s, err := m.service(name)
	if err != nil {
		return err
	}
	timeout, err := time.ParseDuration(s.ReadyTimeout)
	if err != nil {
		return fmt.Errorf("services.%s.ready_timeout: %w", name, err)
	}
	failure, err := m.check(ctx, name, s)
	if err != nil || failure == "" {
		return err
	}
	if strings.TrimSpace(s.Start) == "" {
		return fail(name, "isn't running: its check failed (%s), and it has no start command, so start it yourself", failure)
	}
	if starting != nil {
		starting()
	}
	unlock, err := m.lock(ctx, name, lockFile, m.interval(), func() {
		m.progress("another mh is starting or stopping %s; waiting for it", name)
	})
	if err != nil {
		return err
	}
	defer unlock()
	if failure, err = m.check(ctx, name, s); err != nil || failure == "" {
		return err
	}
	if err := m.settle(ctx, name); err != nil {
		return err
	}
	// Whatever ends the wait, a command that hasn't run by then never will.
	defer m.withdraw(name)

	// A process that still runs is loading: an earlier wait for it was interrupted or timed out.
	if p, ok := readProcess(m.dir(name)); ok && p.running() {
		m.progress("%s is already starting (PID %d)", name, p.PID)
	} else if err := m.launch(ctx, name, s.Start); err != nil {
		return err
	}
	return m.await(ctx, name, s, timeout)
}

func (m *Manager) launch(ctx context.Context, name, start string) error {
	mh := m.MH
	if mh == "" {
		var err error
		if mh, err = os.Executable(); err != nil {
			return err
		}
	}
	dir := m.dir(name)
	if err := remove(filepath.Join(dir, stateFile)); err != nil {
		return err
	}
	command, err := writeStart(dir, start)
	if err != nil {
		return err
	}
	where, err := m.Launcher.Launch(ctx, name, dir, []string{mh, "internal", "run-service", command})
	if err != nil {
		if ctx.Err() != nil {
			return interrupted(ctx, name)
		}
		return fail(name, "can't be started: %v", err)
	}
	m.progress("starting %s; its output is in %s", name, where)
	return nil
}

// writeStart saves the start command for one launch, readable only by the user.
func writeStart(dir, start string) (path string, err error) {
	f, err := os.CreateTemp(dir, startPrefix+"*")
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(start)
	return f.Name(), errors.Join(err, f.Close())
}

// withdraw removes start commands that no process has claimed, so that they never run.
func (m *Manager) withdraw(name string) (withdrawn bool) {
	entries, _ := os.ReadDir(m.dir(name))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), startPrefix) && os.Remove(filepath.Join(m.dir(name), e.Name())) == nil {
			withdrawn = true
		}
	}
	return withdrawn
}

// settle ends what an earlier launch left behind: its start command is
// withdrawn, or its process is recorded. The caller holds the lock.
func (m *Manager) settle(ctx context.Context, name string) error {
	unlock, err := m.lock(ctx, name, claimFile, 10*time.Millisecond, nil)
	if err != nil {
		return err
	}
	defer unlock()
	m.withdraw(name)
	return nil
}

// await waits until the check passes. The caller holds the lock.
func (m *Manager) await(ctx context.Context, name string, s *config.Service, timeout time.Duration) error {
	begin, dir := time.Now(), m.dir(name)
	for {
		if err := sleep(ctx, min(m.interval(), max(0, timeout-time.Since(begin)))); err != nil {
			return interrupted(ctx, name)
		}
		// Looked at before the check, so that a service that puts itself in the
		// background gets one check after its first process ended.
		p, launched := readProcess(dir)
		ended := launched && !p.running()
		late := time.Since(begin) >= timeout
		failure, err := m.check(ctx, name, s)
		if err != nil {
			return err
		}
		if failure == "" {
			m.progress("%s is up after %s", name, time.Since(begin).Round(time.Second))
			return nil
		}
		if !ended && !late {
			continue
		}

		where, output := m.Launcher.Tail(ctx, name, dir)
		e := &Error{Service: name, Output: output}
		switch {
		case ended:
			e.Reason = fmt.Sprintf("%s ended before it was ready: its check failed (%s)", name, failure)
		case m.withdraw(name):
			e.Reason = fmt.Sprintf("%s didn't start within %s: the command that starts it never ran", name, timeout)
		default:
			e.Reason = fmt.Sprintf("%s isn't ready after %s: its check failed (%s). It keeps running; mh service stop %s ends it", name, timeout, failure, name)
		}
		if where != "" {
			e.Reason += ". Its output is in " + where
		}
		return e
	}
}

// tryLock takes a lock file in the service's folder, which it creates, if nobody has it.
func (m *Manager) tryLock(name, file string) (lock *os.File, ok bool, err error) {
	dir := m.dir(name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, err
	}
	return fsx.TryLock(filepath.Join(dir, file))
}

// lock tries a lock file until it's free. It calls taken, if set, once if it has to wait.
func (m *Manager) lock(ctx context.Context, name, file string, every time.Duration, taken func()) (unlock func(), err error) {
	for {
		f, ok, err := m.tryLock(name, file)
		if err != nil {
			return nil, err
		}
		if ok {
			return func() { f.Close() }, nil
		}
		if taken != nil {
			taken()
			taken = nil
		}
		if sleep(ctx, every) != nil {
			return nil, interrupted(ctx, name)
		}
	}
}

// Acquire takes a place in each of the named services and returns a function
// that gives them back. It calls waiting, if set, once for each service whose
// places are all taken. The places are also free once this process is gone.
func (m *Manager) Acquire(ctx context.Context, names []string, waiting func(name string)) (release func(), err error) {
	var places []*os.File
	giveBack := func() {
		for _, f := range places {
			f.Close()
		}
	}
	defer func() {
		if err != nil {
			giveBack()
		}
	}()
	// In the order of their names, so that two runs can't block each other.
	names = slices.Clone(names)
	slices.Sort(names)
	names = slices.Compact(names)
	for _, name := range names {
		if _, err := m.service(name); err != nil {
			return nil, err
		}
	}
	for _, name := range names {
		limit := m.Services[name].MaxParallel
		if limit == 0 {
			continue
		}
		f, err := m.place(ctx, name, limit, waiting)
		if err != nil {
			return nil, err
		}
		places = append(places, f)
	}
	return giveBack, nil
}

func (m *Manager) place(ctx context.Context, name string, places int, waiting func(string)) (*os.File, error) {
	for waited := false; ; waited = true {
		for i := range places {
			f, ok, err := m.tryLock(name, fmt.Sprintf("place-%d", i))
			if err != nil {
				return nil, err
			}
			if ok {
				return f, nil
			}
		}
		if !waited {
			m.progress("%s is in use; waiting for a place", name)
			if waiting != nil {
				waiting(name)
			}
		}
		if sleep(ctx, m.interval()) != nil {
			return nil, interrupted(ctx, name)
		}
	}
}

// State is whether a service can be used.
type State string

const (
	StateUp       State = "up"       // its check passes
	StateStarting State = "starting" // mh started it, and its check doesn't pass yet
	StateDown     State = "down"
)

// Status is what Manager.Status found.
type Status struct {
	State State
	// PID is the process that mh started, or 0 if mh didn't start the service.
	PID int
	// Failure says why the check failed, on one line. Empty if it passed.
	Failure string
}

// Status runs the service's check. It takes no lock and changes nothing.
func (m *Manager) Status(ctx context.Context, name string) (Status, error) {
	s, err := m.service(name)
	if err != nil {
		return Status{}, err
	}
	failure, err := m.check(ctx, name, s)
	if err != nil {
		return Status{}, err
	}
	st := Status{State: StateUp, Failure: failure}
	if failure != "" {
		st.State = StateDown
	}
	if p, ok := readProcess(m.dir(name)); ok && p.running() {
		st.PID = p.PID
		if st.State == StateDown {
			st.State = StateStarting
		}
	}
	return st, nil
}

// Result is the status of one service, or why it couldn't be found out.
type Result struct {
	Name string
	Status
	Err error
}

// StatusAll is Status for every service, in the order of their names. The checks
// run at the same time.
func (m *Manager) StatusAll(ctx context.Context) []Result {
	results := make([]Result, len(m.Services))
	var wg sync.WaitGroup
	for i, name := range slices.Sorted(maps.Keys(m.Services)) {
		wg.Go(func() {
			st, err := m.Status(ctx, name)
			results[i] = Result{Name: name, Status: st, Err: err}
		})
	}
	wg.Wait()
	return results
}

func interrupted(ctx context.Context, name string) error {
	return fmt.Errorf("waiting for %s: %w", name, ctx.Err())
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return ctx.Err()
	}
}

func remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
