package e2e

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func (d *downSetup) windows() []string {
	d.Helper()
	out, err := exec.Command("tmux", "-L", d.sock, "list-windows", "-a", "-F", "#{window_name}").Output()
	if err != nil {
		d.Fatal(err)
	}
	return strings.Fields(string(out))
}

// marks checks which of the two marks the task has.
func (d *downSetup) marks(what, name string, frozen, windingDown bool) {
	d.Helper()
	f, err := task.ReadFrozen(d.dir(name))
	if err != nil || (f != nil) != frozen {
		d.Errorf("%s: frozen %+v, %v; want %v", what, f, err, frozen)
	}
	w, err := task.ReadWindDown(d.dir(name))
	if err != nil || (w != nil) != windingDown {
		d.Errorf("%s: winding down %+v, %v; want %v", what, w, err, windingDown)
	}
}

// TestFreeze takes a task through all of it: frozen in the middle of a turn, left out
// and refused, brought back, and continued with its changes. Then one frozen task is
// archived and another deleted.
func TestFreeze(t *testing.T) {
	d := newDownSetup(t)
	pids := d.start("parser", "other")
	dir := d.dir("parser")
	app, dirty := filepath.Join(dir, "app"), filepath.Join(dir, "app", "dirty.txt")
	mustMH(t, d.e.Root, "task", "add-issue", "parser", "ABC-12")
	head := testutil.Commit(t, app, "work.txt", "work\n", "Work")
	writeFile(t, dirty, "dirty\n")
	d.activity("parser", session.Working)

	_, stderr, wait := d.background("task", "freeze", "parser", "--note", "waits for the API")
	waitFile(t, stderr, "mh: parser: waiting for the coordinator's turn to end\n")
	d.marks("during the turn", "parser", false, true)
	if out := d.hook("parser", "stop", `"hook_event_name":"Stop","stop_hook_active":false`); !strings.HasPrefix(out, `{"decision":"block","reason":"mh is winding this task down`) {
		t.Errorf("the turn's end printed %s", out)
	}
	writeFile(t, filepath.Join(dir, "progress.md"), "---\nphase: implementing\napproved: 2026-12-18\nsteps: [{id: 1, status: done}, {id: 2, status: todo}]\n---\n")
	d.hook("parser", "stop", `"hook_event_name":"Stop","stop_hook_active":true`)
	want := "parser is frozen: " + dir + "\n  note: waits for the API\nbring it back with: mh task unfreeze parser\n"
	if r := wait(); r.code != 0 || r.stdout != want {
		t.Errorf("freeze: %+v\nwant:\n%s", r, want)
	}
	waitGone(t, pids[0])
	d.marks("after freezing", "parser", true, false)
	if got := d.windows(); slices.Contains(got, "parser") || !slices.Contains(got, "other") {
		t.Errorf("windows %q", got)
	}
	if !alive(pids[1]) {
		t.Error("the other task's coordinator is gone")
	}

	before := testutil.Tree(t, dir)
	leavesOut := func(want string, args ...string) {
		t.Helper()
		r := mustMH(t, d.e.Root, args...)
		if !strings.Contains(r.stdout, "\nother ") || !strings.Contains(r.stdout, want) || strings.Contains(r.stdout+r.stderr, "parser") {
			t.Errorf("%q: want %q and not the frozen task: %+v", args, want, r)
		}
	}
	leavesOut("\n1 frozen task (mh task list --frozen)\n", "task", "list")
	leavesOut("already open 1,", "up")
	leavesOut("already open 1,", "up", "--resume")
	leavesOut("\nstopped 1\n", "down")
	leavesOut("restarted 1,", "up", "--resume")
	other := d.launched(3)[2]
	if got := d.windows(); slices.Contains(got, "parser") {
		t.Errorf("windows %q", got)
	}
	for _, flag := range []string{"--frozen", "--all"} {
		r := mustMH(t, d.e.Root, "task", "list", flag)
		if out := columns(r.stdout); !strings.Contains(out, "\nparser implementing 1/2 ") || !strings.HasSuffix(out, " waits for the API") || strings.Contains(r.stdout, "\nother ") != (flag == "--all") {
			t.Errorf("task list %s:\n%s", flag, r.stdout)
		}
	}

	for _, args := range [][]string{{"task", "run", "parser"}, {"task", "run", "--continue", "parser"}} {
		if r := mh(t, d.e.Root, nil, args...); r.code != 1 || r.stdout != "" || !strings.Contains(r.stderr, "`mh task unfreeze parser`") {
			t.Errorf("%q: %+v", args, r)
		}
	}
	if r := mustMH(t, d.e.Root, "cleanup"); strings.Contains(r.stdout, "parser") {
		t.Errorf("cleanup lists the frozen task's branch or worktree:\n%s", r.stdout)
	}
	if r := mh(t, d.e.Root, nil, "cleanup", "delete", "--force", "app:parser"); r.code != 1 || !strings.Contains(r.stderr, "app:parser: belongs to active task parser") {
		t.Errorf("cleanup delete: %+v", r)
	}
	for _, hint := range [][]string{{"parser"}, {"ABC-12"}, nil} {
		from := d.e.Root
		if hint == nil {
			from = app
		}
		if r := mustMH(t, from, append([]string{"task", "resolve"}, hint...)...); !strings.HasPrefix(r.stdout, "found\n") || !strings.Contains(r.stdout, "\nparser\t") {
			t.Errorf("resolve %q in %s: %+v", hint, from, r)
		}
	}
	if !maps.Equal(before, testutil.Tree(t, dir)) {
		t.Error("something changed in the frozen task's folder")
	}

	r := mustMH(t, d.e.Root, "task", "unfreeze", "parser")
	if !strings.Contains(r.stdout, "\n  note: waits for the API\n") || !strings.Contains(columns(r.stdout), "\napp parser 0 (origin/main) 1 ahead, uncommitted changes\ncontinue with: mh task run parser") || r.stderr != "" {
		t.Errorf("unfreeze: %+v", r)
	}
	d.marks("after unfreezing", "parser", false, false)
	types := eventTypes(readEvents(t, dir))
	if want := []string{"session.ended", "task.frozen", "task.unfrozen"}; !slices.Equal(types[max(0, len(types)-len(want)):], want) {
		t.Errorf("events %q, want the end %q", types, want)
	}
	mustMH(t, d.e.Root, "task", "run", "parser")
	parser := d.launched(4)[3]
	if got := d.windows(); !slices.Contains(got, "parser") {
		t.Errorf("windows %q", got)
	}
	if got := testutil.Git(t, app, "rev-parse", "HEAD", "parser"); got != head+"\n"+head {
		t.Errorf("HEAD and the branch are at %q, want %s", got, head)
	}
	if b, err := os.ReadFile(dirty); err != nil || string(b) != "dirty\n" {
		t.Errorf("the uncommitted change: %q, %v", b, err)
	}

	// Freeze both again, each with the coordinator that it has now.
	putCoordinator(t, dir, "s-2", parser)
	putCoordinator(t, d.dir("other"), "s-2", other)
	for name, pid := range map[string]int{"parser": parser, "other": other} {
		mustMH(t, d.e.Root, "task", "freeze", name)
		waitGone(t, pid)
		d.marks("freezing it again", name, true, false)
	}
	if err := os.Remove(dirty); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, app, "push", "--quiet", "origin", "HEAD:main")
	archived := filepath.Join(d.tasks, ".archived-tasks", "parser")
	if r := mustMH(t, d.e.Root, "task", "archive", "parser"); !strings.Contains(r.stdout, "archived to "+archived) || exists(dir) || !exists(archived) {
		t.Errorf("archive: %+v", r)
	}
	if r := mustMH(t, d.e.Root, "task", "delete", "other"); !strings.Contains(r.stdout, "deleted "+d.dir("other")) || exists(d.dir("other")) {
		t.Errorf("delete: %+v", r)
	}
	for _, branch := range []string{"parser", "other"} {
		if branchExists(t, d.app, branch) {
			t.Errorf("branch %s is still there", branch)
		}
	}
	if r := mustMH(t, d.e.Root, "task", "list", "--all", "--json"); strings.TrimSpace(r.stdout) != "[]" {
		t.Errorf("tasks are left: %s", r.stdout)
	}
}

func TestFreezeNow(t *testing.T) {
	d := newDownSetup(t)
	pid := d.start("t1")[0]
	d.activity("t1", session.Working)
	want := "TASK  STATUS       DETAIL\nt1    interrupted  stopped in a turn\n" +
		"t1 is frozen: " + d.dir("t1") + "\nbring it back with: mh task unfreeze t1\n"
	if r := mustMH(t, d.e.Root, "task", "freeze", "t1", "--now"); r.stdout != want || r.stderr != "" {
		t.Errorf("freeze --now: %+v\nwant:\n%s", r, want)
	}
	waitGone(t, pid)
	d.marks("freeze --now", "t1", true, false)
}

// TestFreezeUnfinished ends the wait in each way that leaves the task unfrozen, then
// has another command freeze it meanwhile.
func TestFreezeUnfinished(t *testing.T) {
	d := newDownSetup(t)
	pid := d.start("t1")[0]
	d.activity("t1", session.Working)
	start := func() (*os.Process, func() result) {
		t.Helper()
		p, stderr, wait := d.background("task", "freeze", "t1", "--note", "mine")
		waitFile(t, stderr, "mh: t1: waiting for the coordinator's turn to end\n")
		return p, wait
	}
	unfinished := func(what string, r result, row, why string) {
		t.Helper()
		if r.code != 1 || r.stdout != "TASK  STATUS "+row || !strings.HasSuffix(r.stderr, "\nmh: t1 isn't frozen: "+why+"\n") {
			t.Errorf("%s: %+v", what, r)
		}
		if !alive(pid) || !slices.Contains(d.windows(), "t1") {
			t.Errorf("%s: the coordinator or its window is gone", what)
		}
	}

	p, wait := start()
	if err := p.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	unfinished("Ctrl-C", wait(), "       DETAIL\nt1    winding down  still running: the coordinator (in a turn)\n",
		"the command was cancelled; run mh task freeze t1 again to finish")
	d.marks("Ctrl-C", "t1", false, true)

	_, wait = start()
	mustMH(t, d.e.Root, "up")
	unfinished("called off", wait(), " DETAIL\nt1    started again\n",
		"it was started again meanwhile; run mh task freeze t1 again once that's settled")
	d.marks("called off", "t1", false, false)

	_, wait = start()
	if _, err := task.Freeze(d.dir("t1"), "t1", "another's", time.Now()); err != nil {
		t.Fatal(err)
	}
	if r := wait(); r.code != 0 || !strings.HasPrefix(r.stdout, "t1 is already frozen since ") || !strings.HasSuffix(r.stdout, "\n  note: mine\n") {
		t.Errorf("frozen meanwhile: %+v", r)
	}
}
