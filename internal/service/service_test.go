package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/runner/tmux"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const holdVar = "SERVICE_TEST_HOLD"

// TestMain lets the test binary stand in for mh internal run-service, and for a
// run that holds a place in "a" until it's killed.
func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == "internal" && os.Args[2] == "run-service" {
		fmt.Fprintln(os.Stderr, "mh:", RunProcess(os.Args[3]))
		os.Exit(1)
	}
	if dir := os.Getenv(holdVar); dir != "" {
		m := &Manager{Dir: dir, Services: map[string]*config.Service{"a": {MaxParallel: 1}}}
		_, err := m.Acquire(context.Background(), []string{"a"}, nil)
		fmt.Println("held", err)
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fixture has a stub service "a". Its processes add their PID to the file starts.
type fixture struct {
	*testing.T
	*Manager
	stub   string // the folder with the stub's files
	socket string // empty with the background launcher

	mu    sync.Mutex
	lines []string // of Progress
}

// check passes while the process in the file up runs.
const check = `read -r pid < "$STUB/up" && kill -0 "$pid"`

// script returns a start command that runs body between recording its PID and sleeping.
func script(body string) string {
	return "echo $$ >> \"$STUB/starts\"\n" + body + "\nexec sleep 100"
}

const ready = `echo loading; sleep 0.3; echo $$ > "$STUB/up"`

func newFixture(t *testing.T, launcher string, s config.Service) *fixture {
	t.Helper()
	e := testutil.Env(t)
	f := &fixture{T: t, stub: filepath.Join(e.Root, "stub")}
	if err := os.Mkdir(f.stub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUB", f.stub)
	c := &config.Config{Services: map[string]*config.Service{"a": &s}}
	if launcher == "tmux" {
		f.socket = testutil.Tmux(t)
		c.Runner = config.Runner{Kind: "tmux", Tmux: config.TmuxRunner{Socket: f.socket, HomeSession: "home"}}
	}
	if s.Check == "" {
		s.Check = check
	}
	if s.ReadyTimeout == "" {
		s.ReadyTimeout = "20s"
	}
	f.Manager = f.manager(c)
	t.Cleanup(f.killAll)
	return f
}

func (f *fixture) manager(c *config.Config) *Manager {
	f.Helper()
	m, err := New(c, nil)
	if err != nil {
		f.Fatal(err)
	}
	m.Interval = 50 * time.Millisecond
	m.Progress = func(line string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.lines = append(f.lines, line)
	}
	return m
}

func (f *fixture) killAll() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := f.settle(ctx, "a"); err != nil {
		f.Error(err)
	}
	pids := f.starts()
	if p, ok := readProcess(f.dir("a")); ok && p.running() {
		pids = append(pids, p.PID)
	}
	for _, pid := range pids {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	for _, pid := range pids {
		for deadline := time.Now().Add(5 * time.Second); alive(pid); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				f.Errorf("PID %d is still running", pid)
				break
			}
		}
	}
}

func alive(pid int) bool {
	_, err := procx.Get(pid)
	return !errors.Is(err, procx.ErrGone)
}

// starts returns the PIDs of the stub's processes.
func (f *fixture) starts() []int {
	b, _ := os.ReadFile(filepath.Join(f.stub, "starts"))
	var pids []int
	for s := range strings.FieldsSeq(string(b)) {
		if pid, err := strconv.Atoi(s); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

func (f *fixture) wantStarts(n int) []int {
	f.Helper()
	pids := f.starts()
	if len(pids) != n {
		f.Fatalf("started %d processes, want %d", len(pids), n)
	}
	return pids
}

func (f *fixture) up() {
	f.Helper()
	if err := f.Up(context.Background(), "a", nil); err != nil {
		f.Fatal(err)
	}
}

// upFails returns the error's reason and output.
func (f *fixture) upFails() (reason, output string) {
	f.Helper()
	err := f.Up(context.Background(), "a", nil)
	var e *Error
	if !errors.As(err, &e) || e.Service != "a" {
		f.Fatalf("Up = %v, want an *Error for a", err)
	}
	return e.Reason, strings.Join(e.Output, "\n")
}

func (f *fixture) wantStatus(state State, pid int) {
	f.Helper()
	st, err := f.Status(context.Background(), "a")
	if err != nil || st.State != state || st.PID != pid || (st.Failure == "") != (state == StateUp) {
		f.Errorf("Status = %+v, %v; want %s, PID %d", st, err, state, pid)
	}
}

func (f *fixture) progressed(part string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Contains(strings.Join(f.lines, "\n"), part)
}

func (f *fixture) waitFor(what string, ok func() bool) {
	f.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			f.Fatalf("no %s", what)
		}
	}
}

func contains(t *testing.T, got string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(got, p) {
			t.Errorf("got %q, want it to contain %q", got, p)
		}
	}
}

func eachLauncher(t *testing.T, test func(t *testing.T, launcher string)) {
	for _, l := range []string{"tmux", "background"} {
		t.Run(l, func(t *testing.T) { test(t, l) })
	}
}

func TestAlreadyUp(t *testing.T) {
	f := newFixture(t, "background", config.Service{Check: "true", Start: script("")})
	if err := f.Up(context.Background(), "a", func() { t.Error("starting called") }); err != nil {
		t.Fatal(err)
	}
	f.wantStarts(0)
	f.wantStatus(StateUp, 0)
}

func TestStart(t *testing.T) {
	eachLauncher(t, func(t *testing.T, launcher string) {
		env := `echo "${MH_TASK-unset} ${MH_TASK_DIR-unset} ${MH_ROLE-unset} ${GIT_CONFIG_COUNT-unset} $PWD" > "$STUB/env"; `
		f := newFixture(t, launcher, config.Service{Start: script(env + ready)})
		t.Setenv("MH_TASK", "t")
		t.Setenv("MH_TASK_DIR", "/t")
		t.Setenv("MH_ROLE", "coordinator")
		vars, err := gitx.AddNoHooks(nil) // as in the session of a review
		if err != nil {
			t.Fatal(err)
		}
		for _, kv := range vars {
			name, value, _ := strings.Cut(kv, "=")
			t.Setenv(name, value)
		}
		f.wantStatus(StateDown, 0)
		calls := 0
		if err := f.Up(context.Background(), "a", func() { calls++ }); err != nil {
			t.Fatal(err)
		}
		if calls != 1 {
			t.Errorf("starting called %d times", calls)
		}
		pid := f.wantStarts(1)[0]
		f.wantStatus(StateUp, pid)
		if b, _ := os.ReadFile(filepath.Join(f.stub, "env")); string(b) != "unset unset unset unset "+os.Getenv("HOME")+"\n" {
			t.Errorf("the service's variables and folder: %q", b)
		}
		where := map[string]string{"tmux": "tmux session home, window a", "background": "~/.local/state/mh/services/a/log"}[launcher]
		if !f.progressed("starting a; its output is in "+where) || !f.progressed("a is up after ") {
			t.Errorf("progress = %q", f.lines)
		}
		f.up()
		f.wantStarts(1)
	})
}

func TestNoStart(t *testing.T) {
	f := newFixture(t, "background", config.Service{Check: "echo no answer; echo; exit 7", Start: " "})
	reason, _ := f.upFails()
	if want := "a isn't running: its check failed (exit status 7: no answer), and it has no start command, so start it yourself"; reason != want {
		t.Errorf("got %q, want %q", reason, want)
	}
	if _, err := f.Status(context.Background(), "b"); err == nil || err.Error() != `unknown service "b"` {
		t.Errorf("unknown service: %v", err)
	}
}

func TestCheckTimeout(t *testing.T) {
	// The background process holds the output open.
	f := newFixture(t, "background", config.Service{Check: `echo $$ >> "$STUB/starts"; sleep 100 & sleep 100`})
	f.CheckTimeout = 200 * time.Millisecond
	begin := time.Now()
	reason, _ := f.upFails()
	contains(t, reason, "no result within 200ms")
	if d := time.Since(begin); d > 5*time.Second {
		t.Errorf("took %s", d)
	}
	group := f.wantStarts(1)[0]
	f.waitFor("end of the check's processes", func() bool { return errors.Is(syscall.Kill(-group, 0), syscall.ESRCH) })
}

func TestNeverReady(t *testing.T) {
	eachLauncher(t, func(t *testing.T, launcher string) {
		f := newFixture(t, launcher, config.Service{ReadyTimeout: "1s", Start: script(`seq 100 130; while ! [ -f "$STUB/go" ]; do sleep 0.05; done; ` + ready)})
		reason, output := f.upFails()
		contains(t, reason, "a isn't ready after 1s", "It keeps running; mh service stop a ends it")
		contains(t, output, "129\n130")
		if n := strings.Count(output, "\n") + 1; n != tailLines {
			t.Errorf("%d lines of output", n)
		}
		pid := f.wantStarts(1)[0]
		f.wantStatus(StateStarting, pid)

		// The next wait goes on with the same process.
		if err := os.WriteFile(filepath.Join(f.stub, "go"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		f.Services["a"].ReadyTimeout = "20s"
		f.up()
		f.wantStarts(1)
		f.wantStatus(StateUp, pid)
		if !f.progressed(fmt.Sprintf("a is already starting (PID %d)", pid)) {
			t.Errorf("progress = %q", f.lines)
		}
	})
}

func TestEndedEarly(t *testing.T) {
	eachLauncher(t, func(t *testing.T, launcher string) {
		f := newFixture(t, launcher, config.Service{Start: `echo $$ >> "$STUB/starts"; echo "attempt $(($(wc -l < "$STUB/starts")))"; echo no such model; exit 3`})
		for _, attempt := range []string{"attempt 1", "attempt 2"} {
			reason, output := f.upFails()
			contains(t, reason, "a ended before it was ready", "Its output is in")
			contains(t, output, attempt, "no such model")
			if attempt == "attempt 2" && strings.Contains(output, "attempt 1") {
				t.Errorf("the output of an earlier start is in %q", output)
			}
		}
		f.wantStarts(2)
		f.wantStatus(StateDown, 0)
	})
}

// TestDetached has a service that puts itself in the background, which works if
// its check passes as soon as the first process has ended.
func TestDetached(t *testing.T) {
	f := newFixture(t, "background", config.Service{Start: `echo $$ >> "$STUB/starts"; sleep 100 & echo $! > "$STUB/up"`})
	f.up()
	f.wantStatus(StateUp, 0)
}

func TestLaunchesAtOnce(t *testing.T) {
	eachLauncher(t, func(t *testing.T, launcher string) {
		f := newFixture(t, launcher, config.Service{Start: script(ready)})
		errs := make(chan error)
		for range 4 {
			m := *f.Manager
			go func() { errs <- m.Up(context.Background(), "a", nil) }()
		}
		for range 4 {
			if err := <-errs; err != nil {
				t.Error(err)
			}
		}
		f.wantStarts(1)
	})
}

func TestCancel(t *testing.T) {
	eachLauncher(t, func(t *testing.T, launcher string) {
		f := newFixture(t, launcher, config.Service{Start: script("")})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		first := make(chan error, 1)
		go func() { first <- f.Up(ctx, "a", nil) }()
		f.waitFor("start", func() bool { return len(f.starts()) == 1 })

		// These wait for the lock.
		for name, wait := range map[string]func(context.Context) error{
			"Up": func(ctx context.Context) error { return f.Up(ctx, "a", nil) },
			"lock": func(ctx context.Context) error {
				_, err := f.lock(ctx, "a", lockFile, time.Millisecond, nil)
				return err
			},
		} {
			short, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			if err := wait(short); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("%s while the lock is taken = %v", name, err)
			}
			cancel()
		}
		if !f.progressed("another mh is starting or stopping a") {
			t.Errorf("progress = %q", f.lines)
		}

		cancel()
		if err := <-first; !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled Up = %v", err)
		}
		pid := f.wantStarts(1)[0]
		f.wantStatus(StateStarting, pid)
	})
}

func TestCancelCheck(t *testing.T) {
	f := newFixture(t, "background", config.Service{Check: "sleep 100"})
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	begin := time.Now()
	if err := f.Up(ctx, "a", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Up = %v", err)
	}
	if d := time.Since(begin); d > 3*time.Second {
		t.Errorf("took %s", d)
	}
}

func TestStop(t *testing.T) {
	eachLauncher(t, func(t *testing.T, launcher string) {
		// The child has to end with the shell.
		f := newFixture(t, launcher, config.Service{Start: `echo $$ >> "$STUB/starts"; sleep 100 & echo $! > "$STUB/child"; echo $$ > "$STUB/up"; echo bye; wait`})
		f.up()
		pid := f.wantStarts(1)[0]
		if stopped, err := f.Stop(context.Background(), "a"); err != nil || !stopped {
			t.Fatalf("Stop = %v, %v", stopped, err)
		}
		b, _ := os.ReadFile(filepath.Join(f.stub, "child"))
		child, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		if child == 0 || alive(pid) || alive(child) {
			t.Errorf("PID %d or its child %d still runs", pid, child)
		}
		f.wantStatus(StateDown, 0)
		if _, lines := f.Launcher.Tail(context.Background(), "a", f.dir("a")); !strings.Contains(strings.Join(lines, "\n"), "bye") {
			t.Errorf("output after Stop = %q", lines)
		}
		if stopped, err := f.Stop(context.Background(), "a"); err != nil || stopped {
			t.Errorf("second Stop = %v, %v", stopped, err)
		}
		f.up()
		f.wantStarts(2)
	})
}

func TestStopKills(t *testing.T) {
	f := newFixture(t, "background", config.Service{Start: `trap "" TERM; ` + script(ready)})
	f.KillGrace = 200 * time.Millisecond
	f.up()
	if stopped, err := f.Stop(context.Background(), "a"); err != nil || !stopped {
		t.Errorf("Stop = %v, %v", stopped, err)
	}
	if alive(f.wantStarts(1)[0]) {
		t.Error("still running")
	}
}

func TestStopRefuses(t *testing.T) {
	for name, stale := range map[string]bool{"started by hand": false, "reused PID": true} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, "background", config.Service{Check: "true"})
			pid, _ := testutil.Sleeper(t)
			if stale {
				p, err := procx.Get(pid)
				if err != nil {
					t.Fatal(err)
				}
				f.record(pid, p.Start.Add(-time.Hour))
			}
			stopped, err := f.Stop(context.Background(), "a")
			if err == nil || stopped || err.Error() != "a is running, but mh didn't start it, so stop it yourself" {
				t.Errorf("Stop = %v, %v", stopped, err)
			}
			if !alive(pid) {
				t.Error("ended a process that mh didn't start")
			}
			f.wantStatus(StateUp, 0)
			f.Services["a"].Check = "false"
			if stopped, err := f.Stop(context.Background(), "a"); err != nil || stopped {
				t.Errorf("Stop of a service that's down = %v, %v", stopped, err)
			}
		})
	}
}

func (f *fixture) record(pid int, started time.Time) {
	f.Helper()
	if err := os.MkdirAll(f.dir("a"), 0o700); err != nil {
		f.Fatal(err)
	}
	state := fmt.Sprintf("pid = %d\nstarted = %s\n", pid, started.Format(time.RFC3339Nano))
	if err := os.WriteFile(filepath.Join(f.dir("a"), stateFile), []byte(state), 0o600); err != nil {
		f.Fatal(err)
	}
}

func TestStaleStateStarts(t *testing.T) {
	f := newFixture(t, "background", config.Service{Start: script(ready)})
	pid, _ := testutil.Sleeper(t)
	f.record(pid, time.Now().Add(-time.Hour))
	f.up()
	f.wantStarts(1)
}

// TestStopWhileStarting stops a service that another mh waits for.
func TestStopWhileStarting(t *testing.T) {
	eachLauncher(t, func(t *testing.T, launcher string) {
		f := newFixture(t, launcher, config.Service{Start: script("echo loading"), ReadyTimeout: "1h"})
		up := make(chan error, 1)
		go func() { up <- f.Up(context.Background(), "a", nil) }()
		f.waitFor("lock", func() bool {
			lock, ok, err := f.tryLock("a", lockFile)
			if ok {
				lock.Close()
			}
			return err == nil && !ok
		})
		// Usually the process isn't recorded yet, so this waits for that first.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if stopped, err := f.Stop(ctx, "a"); err != nil || !stopped {
			t.Fatalf("Stop = %v, %v", stopped, err)
		}
		select {
		case err := <-up:
			var e *Error
			if !errors.As(err, &e) || !strings.Contains(e.Reason, "a ended before it was ready") {
				t.Errorf("Up = %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Up still waits")
		}
		if _, ok := readProcess(f.dir("a")); !ok {
			t.Error("state.toml is gone")
		}
		f.wantStatus(StateDown, 0)
		for _, pid := range f.starts() {
			if alive(pid) {
				t.Errorf("PID %d still runs", pid)
			}
		}
	})
}

// lostLauncher never runs the command, like a shell that waits for something else.
type lostLauncher struct{ argv []string }

func (l *lostLauncher) Launch(_ context.Context, _, _ string, argv []string) (string, error) {
	l.argv = argv
	return "nowhere", nil
}

func (l *lostLauncher) Tail(context.Context, string, string) (string, []string) { return "", nil }

func TestCommandNeverRuns(t *testing.T) {
	f := newFixture(t, "background", config.Service{Start: script(ready), ReadyTimeout: "100ms"})
	lost := &lostLauncher{}
	f.Launcher = lost
	reason, _ := f.upFails()
	contains(t, reason, "a didn't start within 100ms")
	// Run late, the command finds nothing to start.
	if err := RunProcess(lost.argv[3]); err == nil || !strings.Contains(err.Error(), "use mh service start a") {
		t.Errorf("RunProcess = %v", err)
	}
	f.wantStarts(0)
}

func (f *fixture) startFiles() []string {
	f.Helper()
	files, err := filepath.Glob(filepath.Join(f.dir("a"), startPrefix+"*"))
	if err != nil {
		f.Fatal(err)
	}
	return files
}

func TestCancelWithdrawsCommand(t *testing.T) {
	f := newFixture(t, "background", config.Service{Start: script(ready)})
	lost := &lostLauncher{}
	f.Launcher = lost
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	up := make(chan error, 1)
	go func() { up <- f.Up(ctx, "a", nil) }()
	f.waitFor("start command", func() bool { return len(f.startFiles()) == 1 })

	// Nothing is recorded, so Stop goes on waiting for the lock.
	short, cancelStop := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancelStop()
	if stopped, err := f.Stop(short, "a"); stopped || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Stop = %v, %v", stopped, err)
	}

	cancel()
	if err := <-up; !errors.Is(err, context.Canceled) {
		t.Errorf("Up = %v", err)
	}
	if files := f.startFiles(); len(files) != 0 {
		t.Errorf("still there: %q", files)
	}
	if err := RunProcess(lost.argv[3]); err == nil {
		t.Error("the cancelled command ran")
	}
}

// TestLeftoverCommand has the command of an mh that was killed, whose process runs only now.
func TestLeftoverCommand(t *testing.T) {
	f := newFixture(t, "background", config.Service{Start: script(ready)})
	if err := os.MkdirAll(f.dir("a"), 0o700); err != nil {
		t.Fatal(err)
	}
	old, err := writeStart(f.dir("a"), script("echo old"))
	if err != nil {
		t.Fatal(err)
	}
	lost := &lostLauncher{}
	background := f.Launcher
	f.Launcher = launcherFunc(func(ctx context.Context, name, dir string, argv []string) (string, error) {
		if err := RunProcess(old); err == nil || !strings.Contains(err.Error(), "use mh service start a") {
			t.Errorf("the old command: %v", err)
		}
		_, _ = lost.Launch(ctx, name, dir, argv)
		return background.Launch(ctx, name, dir, argv)
	})
	f.up()
	f.wantStarts(1)
	if lost.argv[3] == old {
		t.Error("two launches have the same file")
	}
	if files := f.startFiles(); len(files) != 0 {
		t.Errorf("still there: %q", files)
	}
}

type launcherFunc func(ctx context.Context, name, dir string, argv []string) (string, error)

func (l launcherFunc) Launch(ctx context.Context, name, dir string, argv []string) (string, error) {
	return l(ctx, name, dir, argv)
}

func (launcherFunc) Tail(context.Context, string, string) (string, []string) { return "", nil }

// TestClaimedButNotRecorded has an earlier launch's process between its two steps.
func TestClaimedButNotRecorded(t *testing.T) {
	f := newFixture(t, "background", config.Service{Start: script(ready), ReadyTimeout: "100ms"})
	claim, ok, err := f.tryLock("a", claimFile)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	defer claim.Close()
	short, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := f.Up(short, "a", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Up = %v", err)
	}
	up := make(chan error, 1)
	go func() { up <- f.Up(context.Background(), "a", nil) }()
	pid, _ := testutil.Sleeper(t)
	p, err := procx.Get(pid)
	if err != nil {
		t.Fatal(err)
	}
	f.record(pid, p.Start)
	claim.Close()
	if err := <-up; err == nil || !strings.Contains(err.Error(), "It keeps running") {
		t.Errorf("Up = %v", err)
	}
	f.wantStarts(0)
	f.wantStatus(StateStarting, pid)
	// Not a process group of its own, so the cleanup can't end it.
	if err := os.Remove(filepath.Join(f.dir("a"), stateFile)); err != nil {
		t.Fatal(err)
	}
}

func TestTmuxUnusable(t *testing.T) {
	f := newFixture(t, "background", config.Service{Start: script(ready)})
	// The guard that testutil.Env puts on PATH refuses this socket.
	f.Launcher = &Tmux{Runner: &tmux.Runner{Socket: "refused"}, Session: "home"}
	reason, _ := f.upFails()
	contains(t, reason, "a can't be started", "mh service start a")
	f.wantStarts(0)
	if files := f.startFiles(); len(files) != 0 {
		t.Errorf("still there: %q", files)
	}
}

func TestStartFileIsPrivate(t *testing.T) {
	f := newFixture(t, "background", config.Service{Start: "secret"})
	f.Launcher = &lostLauncher{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = f.Up(ctx, "a", nil) }()
	defer func() { cancel(); <-done }()
	f.waitFor("start command", func() bool { return len(f.startFiles()) == 1 })
	if fi, err := os.Stat(f.startFiles()[0]); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", fi.Mode(), err)
	}
	if fi, err := os.Stat(f.dir("a")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("folder mode %v, %v", fi.Mode(), err)
	}
}

func TestNew(t *testing.T) {
	testutil.Env(t)
	for _, tt := range []struct {
		runner  config.Runner
		session string // empty: in the background
	}{
		{config.Runner{Kind: config.RunnerTmux, Tmux: config.TmuxRunner{Layout: config.LayoutSingle, Session: "mh"}}, "mh"},
		{config.Runner{Kind: config.RunnerTmux, Tmux: config.TmuxRunner{Session: "mh", HomeSession: "home"}}, "home"},
		{config.Runner{Kind: config.RunnerTerminal, Tmux: config.TmuxRunner{Session: "mh", HomeSession: "home"}}, ""},
		{config.Runner{Kind: config.RunnerForeground, Tmux: config.TmuxRunner{Session: "mh", HomeSession: "home"}}, ""},
	} {
		m, err := New(&config.Config{Runner: tt.runner}, nil)
		if err != nil {
			t.Fatal(err)
		}
		session := ""
		if l, ok := m.Launcher.(*Tmux); ok {
			session = l.Session
		}
		if session != tt.session {
			t.Errorf("%+v: session %q, want %q", tt.runner, session, tt.session)
		}
	}
}

func TestInterval(t *testing.T) {
	saved := DefaultInterval
	t.Cleanup(func() { DefaultInterval = saved })
	if got := (&Manager{}).interval(); got != time.Second {
		t.Errorf("default interval %s", got)
	}
	for value, want := range map[string]time.Duration{"20ms": 20 * time.Millisecond, "": time.Second, "20": time.Second, "0s": time.Second, "-1s": time.Second} {
		DefaultInterval = value
		if got := (&Manager{}).interval(); got != want {
			t.Errorf("DefaultInterval %q: %s, want %s", value, got, want)
		}
		if got := (&Manager{Interval: time.Minute}).interval(); got != time.Minute {
			t.Errorf("DefaultInterval %q replaced Interval: %s", value, got)
		}
	}
}
