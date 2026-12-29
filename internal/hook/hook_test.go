package hook

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const (
	helperVar = "HOOK_TEST_HELPER"

	// What the payloads in testdata hold. They were recorded with Claude Code
	// 2.1.357, and their paths, IDs and texts replaced. PermissionRequest*.json,
	// Stop-background-tasks.json and UserPromptSubmit-hand-back.json are put
	// together from what 2.1.358 sends.
	recordedID  = "11111111-2222-4333-8444-555555555555"
	recordedCwd = "/home/user/tasks/fix-foo"
	recordedSub = "a0123456789abcdef"
	otherSub    = "afedcba9876543210" // listed beside recordedSub in Stop-background-tasks.json, and in UserPromptSubmit-hand-back.json
	shellTask   = "b01234567"         // there too, and in UserPromptSubmit-background-command-finished.json
)

var (
	t0             = time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	transcriptPath = "/home/user/.claude/projects/-home-user-tasks-fix-foo/" + recordedID + ".jsonl"
)

// TestMain lets the test binary stand in for the harness: it starts a child,
// which stands in for the hook process, prints its PID, and lives until stdin
// closes.
func TestMain(m *testing.M) {
	if os.Getenv(helperVar) != "1" {
		os.Exit(m.Run())
	}
	hook := exec.Command("sleep", "600")
	if err := hook.Start(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	fmt.Println(hook.Process.Pid)
	_, _ = io.Copy(io.Discard, os.Stdin)
	_ = hook.Process.Kill()
	_ = hook.Wait()
	os.Exit(0)
}

// fakeHarness is a stand-in harness process, and a hook process under it.
type fakeHarness struct {
	pid, hook int
	stop      func()
}

func startHarness(t testing.TB) fakeHarness {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), helperVar+"=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() { _ = in.Close(); _ = cmd.Wait() })
	t.Cleanup(stop)
	line, _ := bufio.NewReader(out).ReadString('\n')
	hook, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("the helper printed %q", line)
	}
	return fakeHarness{cmd.Process.Pid, hook, stop}
}

type fixture struct {
	t   testing.TB
	e   *testutil.Environment
	dir string // the task's folder
	h   fakeHarness
	env map[string]string
	now time.Time
	log string // what hooks.log should mention at the end; "" for no log
}

// setup makes the task fix-foo, whose full name is demo-fix-foo, with a
// coordinator session launched by mh.
func setup(t testing.TB) *fixture {
	t.Helper()
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	write(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	f := &fixture{t: t, e: e, dir: filepath.Join(tasks, "fix-foo"), now: t0}
	f.addTask(f.dir)
	f.h = startHarness(t)
	f.env = map[string]string{"MH_TASK_DIR": f.dir, "MH_ROLE": "coordinator", "TMUX_PANE": "%12"}
	t.Cleanup(func() {
		b, err := os.ReadFile(f.meta(logName))
		if f.log == "" && !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("unexpected hooks.log: %v\n%s", err, b)
		} else if !strings.Contains(string(b), f.log) {
			t.Errorf("hooks.log lacks %q:\n%s", f.log, b)
		}
	})
	return f
}

func (f *fixture) addTask(dir string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".mh"), 0o755); err != nil {
		f.t.Fatal(err)
	}
	name := filepath.Base(dir)
	err := task.Save(dir, &task.File{
		Name: name, FullName: "demo-" + name, Created: t0,
		Roles: config.RoleOverrides{"coordinator": {"harness": config.HarnessClaudeCode}},
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) meta(path ...string) string {
	return filepath.Join(append([]string{f.dir, ".mh"}, path...)...)
}

func write(t testing.TB, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// payload returns a recorded payload as Claude Code sends it, on one line, for
// a session in the task's folder. replace holds pairs of old and new text.
func (f *fixture) payload(name string, replace ...string) string {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	if err != nil {
		f.t.Fatal(err)
	}
	s := string(b)
	for pair := range slices.Chunk(append([]string{`"cwd": "` + recordedCwd + `"`, `"cwd": "` + f.dir + `"`}, replace...), 2) {
		if !strings.Contains(s, pair[0]) {
			f.t.Fatalf("%s has no %s", name, pair[0])
		}
		s = strings.ReplaceAll(s, pair[0], pair[1])
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(s)); err != nil {
		f.t.Fatal(err)
	}
	return buf.String() + "\n"
}

// run handles one call and returns what it printed.
func (f *fixture) run(event, stdin string) string {
	f.t.Helper()
	in := strings.NewReader(stdin)
	var out bytes.Buffer
	Run(f.t.Context(), Input{
		Event: event, Stdin: in, Stdout: &out, Getenv: func(k string) string { return f.env[k] }, PID: f.h.hook, Now: f.now,
		Version: "1.2.3-test",
	})
	if in.Len() > 0 {
		f.t.Errorf("%s left %d bytes of stdin unread", event, in.Len())
	}
	return out.String()
}

// quiet is run for calls that must print nothing.
func (f *fixture) quiet(event, stdin string) {
	f.t.Helper()
	if out := f.run(event, stdin); out != "" {
		f.t.Errorf("%s printed %s", event, out)
	}
}

func (f *fixture) record() *session.Record {
	f.t.Helper()
	r, err := session.Load(f.dir, recordedID)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// set puts the session into a state without logging anything.
func (f *fixture) set(change func(r *session.Record)) {
	f.t.Helper()
	p, err := procx.Get(f.h.pid)
	if err != nil {
		f.t.Fatal(err)
	}
	err = session.Update(f.dir, recordedID, func(r *session.Record, exists bool) (bool, error) {
		if !exists {
			*r = session.Record{Started: t0, Role: f.env["MH_ROLE"], PID: p.PID, PIDStart: p.Start, Activity: session.Working, ActivitySince: t0}
		}
		change(r)
		return true, nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) setActivity(a string) { f.set(func(r *session.Record) { r.Activity = a }) }

// wantEvents compares the log, one "<type> <data>" per event, and empties it.
func (f *fixture) wantEvents(want ...string) {
	f.t.Helper()
	l, err := events.Read(f.dir, 0)
	if err != nil || l.Malformed > 0 {
		f.t.Fatalf("%v, %d malformed lines", err, l.Malformed)
	}
	var got []string
	for _, ev := range l.Events {
		if ev.Task != "demo-fix-foo" || ev.Session != recordedID {
			f.t.Errorf("%s has task %q, session %q", ev.Type, ev.Task, ev.Session)
		}
		got = append(got, ev.Type+" "+string(ev.Data))
	}
	if !slices.Equal(got, want) {
		f.t.Errorf("events\n %s\nwant\n %s", strings.Join(got, "\n "), strings.Join(want, "\n "))
	}
	if err := os.Remove(f.meta(events.FileName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		f.t.Fatal(err)
	}
}

func (f *fixture) started(role, source string) string {
	return fmt.Sprintf(`session.started {"harness":"claude-code","role":%q,"source":%q,"transcript":%q,"pid":%d,"pane":"%%12"}`,
		role, source, transcriptPath, f.h.pid)
}

func (f *fixture) wantActivity(activity string, since time.Time) {
	f.t.Helper()
	if r := f.record(); r.Activity != activity || !r.ActivitySince.Equal(since) {
		f.t.Errorf("activity %s since %v, want %s since %v", r.Activity, r.ActivitySince, activity, since)
	}
}

const (
	validFM = "---\nphase: implementing\napproved: 2026-12-18\nsteps:\n  - {id: 1, worktree: mh, status: done}\n---\n# Progress\n"
	badFM   = "---\nphase: building\nsteps:\n  - {id: 1, status: ready}\n---\n# Progress\n"

	turnEnded = "turn.ended {}"
	claimed   = `session.claimed {"role":"coordinator"}`
	asked     = `permission.requested {"message":"Claude needs your permission"}`
	askedBash = `permission.requested {"message":"Claude needs your permission","tool":"Bash"}`
	askedSub  = `permission.requested {"message":"Claude needs your permission","tool":"Bash","agent_type":"general-purpose"}`
)

var validEvents = []string{
	`phase.changed {"from":"","to":"implementing"}`,
	`approval.recorded {"date":"2026-12-18"}`,
	`step.changed {"id":1,"worktree":"mh","from":"","to":"done"}`,
}

func (f *fixture) progress(content string) { write(f.t, filepath.Join(f.dir, "progress.md"), content) }
