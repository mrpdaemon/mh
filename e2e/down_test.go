package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// downSetup makes tasks whose coordinators stay in their windows, each recorded as an idle session s-1.
type downSetup struct {
	*testing.T
	e     *testutil.Environment
	sock  string
	app   string // the repo's main checkout
	tasks string
	pids  string // where the stub claude writes its PID and pane
	log   string // the stub claude's
}

func newDownSetup(t *testing.T) *downSetup {
	t.Helper()
	e := testutil.Env(t)
	testutil.SetProfile(t, e, "reviewer.harness=fake")
	d := &downSetup{T: t, e: e, sock: testutil.Tmux(t), app: testutil.Clone(t, testutil.Origin(t)), tasks: filepath.Join(e.Root, "tasks"), pids: filepath.Join(e.Root, "pids"), log: testutil.StubClaude(t)}
	t.Setenv("STUB_STAY", d.pids)
	t.Setenv("PATH", filepath.Dir(mhBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+d.tasks+"\"\n[runner.tmux]\nsocket = \""+d.sock+"\"\n")
	mustMH(t, e.Root, "repo", "add", d.app, "--name", "app")
	return d
}

func (d *downSetup) dir(name string) string { return filepath.Join(d.tasks, name) }

// launched returns the PIDs of the coordinators that ran so far, once there are n.
func (d *downSetup) launched(n int) []int {
	d.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		b, _ := os.ReadFile(d.pids)
		if strings.Count(string(b), "\n") < n {
			continue
		}
		var pids []int
		for line := range strings.Lines(string(b)) {
			var pid int
			if _, err := fmt.Sscan(line, &pid); err != nil {
				d.Fatal(err)
			}
			pids = append(pids, pid)
		}
		return pids
	}
	d.Fatalf("claude never ran %d times", n)
	return nil
}

// start creates the tasks, and returns their coordinators' PIDs.
func (d *downSetup) start(names ...string) []int {
	d.Helper()
	for i, name := range names {
		mustMH(d.T, d.e.Root, "task", "new", name, "--repos", "app")
		pid := d.launched(i + 1)[i]
		sessiontest.Put(d.T, d.dir(name), "s-1", session.RoleCoordinator, pid)
		d.activity(name, session.Idle)
		writeFile(d.T, filepath.Join(d.dir(name), "notes", "b.md"), "Review it.\n")
		writeFile(d.T, filepath.Join(d.dir(name), "progress.md"), "---\nphase: design\nnext: go on with "+name+"\n---\n")
	}
	return d.launched(len(names))
}

func (d *downSetup) activity(name, activity string) {
	d.Helper()
	err := session.Update(d.dir(name), "s-1", func(r *session.Record, _ bool) (bool, error) {
		r.InTurn = activity == session.Working
		r.SetActivity(activity, time.Now().Add(-time.Minute))
		return true, nil
	})
	if err != nil {
		d.Fatal(err)
	}
}

// hook is a hook call of the task's coordinator.
func (d *downSetup) hook(name, event, fields string) string {
	d.Helper()
	return hook(d.T, d.dir(name), []string{"MH_ROLE=coordinator", "MH_TASK_DIR=" + d.dir(name)},
		`{"session_id":"s-1","cwd":"`+d.dir(name)+`",`+fields+"}\n", "hook", event)
}

// review starts mh agent run with a fake reviewer that takes that long, and returns its PID and the agent's child's.
func (d *downSetup) review(name, delay string) (pid, child int) {
	d.Helper()
	childFile := filepath.Join(d.e.Root, name+".child")
	script, err := json.Marshal(map[string]string{"delay": delay, "child_pid_file": childFile})
	if err != nil {
		d.Fatal(err)
	}
	writeFile(d.T, childFile+".json", string(script))
	cmd := exec.Command(mhBin, "agent", "run", "reviewer", "--brief", "notes/b.md", "--out", "notes/r.md")
	cmd.Dir, cmd.Env = d.dir(name), append(os.Environ(), "MH_FAKE_SCRIPT="+childFile+".json")
	if err := cmd.Start(); err != nil {
		d.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	d.Cleanup(func() { _ = cmd.Process.Signal(syscall.SIGTERM); <-ended })
	return cmd.Process.Pid, waitPID(d.T, childFile)
}

// background starts mh, and returns its process, its stderr's file and a function that waits for its end.
func (d *downSetup) background(args ...string) (p *os.Process, stderr string, wait func() result) {
	d.Helper()
	stderr = filepath.Join(d.e.Root, "background.stderr")
	f, err := os.Create(stderr)
	if err != nil {
		d.Fatal(err)
	}
	var out bytes.Buffer
	cmd := exec.Command(mhBin, args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = d.e.Root, &out, f
	if err := cmd.Start(); err != nil {
		d.Fatal(err)
	}
	return cmd.Process, stderr, func() result {
		_ = cmd.Wait()
		f.Close()
		b, _ := os.ReadFile(stderr)
		return result{cmd.ProcessState.ExitCode(), out.String(), string(b)}
	}
}

func TestDown(t *testing.T) {
	d := newDownSetup(t)
	pids := d.start("idle", "review", "turn")
	mustMH(t, d.e.Root, "task", "new", "unused", "--repos", "app", "--no-run")
	d.activity("turn", session.Working)
	run, child := d.review("review", "3s")

	_, stderr, wait := d.background("down")
	waitFile(t, stderr, "mh: turn: waiting for the coordinator's turn to end\n")
	waitFile(t, stderr, "mh: review: waiting for notes/r.md (reviewer)\n")

	// The turn that ends is told, and ends once progress.md is up to date.
	const block = `{"decision":"block","reason":"mh is winding this task down`
	if out := d.hook("turn", "stop", `"hook_event_name":"Stop","stop_hook_active":false`); !strings.HasPrefix(out, block) {
		t.Errorf("the turn's end printed %s", out)
	}
	writeFile(t, filepath.Join(d.dir("turn"), "progress.md"), "---\nphase: design\nnext: ask about the design\n---\n")
	if out := d.hook("turn", "stop", `"hook_event_name":"Stop","stop_hook_active":true`); out != "" {
		t.Errorf("the continued turn's end printed %s", out)
	}
	// The run's end wakes the other one.
	waitGone(t, run)
	if out := d.hook("review", "prompt-submit", `"hook_event_name":"UserPromptSubmit","prompt":"done"`); !strings.Contains(out, "mh is winding this task down") {
		t.Errorf("the wake-up printed %s", out)
	}
	d.hook("review", "stop", `"hook_event_name":"Stop","stop_hook_active":false`)

	r := wait()
	want := `TASK    STATUS   DETAIL
idle    stopped  design; next: go on with idle
review  stopped  design; next: go on with review
turn    stopped  design; next: ask about the design
unused  not running
stopped 3, not running 1
continue them with: mh up --resume
`
	if r.code != 0 || r.stdout != want {
		t.Errorf("down: %+v\nwant:\n%s", r, want)
	}
	for _, pid := range append(pids, run, child) {
		waitGone(t, pid)
	}
	for _, name := range []string{"idle", "review", "turn"} {
		if r := mh(t, d.dir(name), nil, "agent", "run", "reviewer", "--brief", "notes/b.md", "--out", "notes/r2.md"); r.code != 1 || !strings.Contains(r.stderr, name+" is winding down since ") {
			t.Errorf("a run in %s after mh down: %+v", name, r)
		}
	}

	r = mustMH(t, d.e.Root, "up", "--resume")
	if !strings.Contains(r.stdout, "\ncreated 1, restarted 3, already open 0, skipped 0, failed 0\n") {
		t.Errorf("up: %+v", r)
	}
	d.launched(7)
	for _, name := range []string{"idle", "review", "turn"} {
		types := eventTypes(readEvents(t, d.dir(name)))
		if !slices.Contains(types, "winddown.started") || types[len(types)-1] != "winddown.lifted" {
			t.Errorf("events of %s: %q", name, types)
		}
	}
}

func TestDownNow(t *testing.T) {
	d := newDownSetup(t)
	pids := d.start("both", "idle")
	d.activity("both", session.Working)
	run, child := d.review("both", "60s")
	r := mh(t, d.e.Root, nil, "down", "--now")
	want := `TASK  STATUS       DETAIL
both  interrupted  stopped in a turn; notes/r.md (reviewer)
idle  stopped      design; next: go on with idle
stopped 1, interrupted 1
continue them with: mh up --resume
`
	if r.code != 0 || r.stdout != want || r.stderr != "" {
		t.Errorf("down --now: %+v\nwant:\n%s", r, want)
	}
	for _, pid := range append(pids, run, child) {
		waitGone(t, pid)
	}
	if evs := readEvents(t, d.dir("both")); evs[len(evs)-1].Type != "session.ended" || evs[len(evs)-2].Type != "run.failed" {
		t.Errorf("events %q", eventTypes(evs))
	}
}

// TestDownCtrlC ends a wait, and checks that mh down can be run again.
func TestDownCtrlC(t *testing.T) {
	d := newDownSetup(t)
	pid := d.start("t1")[0]
	d.activity("t1", session.Working)
	p, stderr, wait := d.background("down", "t1")
	waitFile(t, stderr, "mh: t1: waiting for the coordinator's turn to end\n")
	if err := p.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	want := `TASK  STATUS        DETAIL
t1    winding down  still running: the coordinator (in a turn)
winding down 1
mh down finishes the wind-down, and mh up calls it off
`
	if r := wait(); r.code != 1 || r.stdout != want {
		t.Errorf("after Ctrl-C: %+v\nwant:\n%s", r, want)
	}
	if !alive(pid) {
		t.Error("the coordinator is gone")
	}

	d.activity("t1", session.Idle)
	want = "TASK  STATUS   DETAIL\nt1    stopped  design; next: go on with t1\nstopped 1\ncontinue each with:\n  mh task run t1\n"
	if r := mustMH(t, d.e.Root, "down", "t1", "--set", "runner.kind=terminal"); r.stdout != want {
		t.Errorf("down with the terminal runner: %+v\nwant:\n%s", r, want)
	}
	waitGone(t, pid)
}
