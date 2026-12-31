package cli

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/history"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func freeze(t *testing.T, tasks, name, note string) {
	t.Helper()
	if _, err := task.Freeze(filepath.Join(tasks, name), name, note, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestFrozenRefusals(t *testing.T) {
	_, tasks := taskSetup(t)
	log := testutil.StubClaude(t)
	execs := countExecs(t)
	setTerminal(t, true)
	dir := filepath.Join(tasks, "t1")
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatal(errOut)
	}
	head := testutil.Commit(t, filepath.Join(dir, "app"), "work.txt", "one\n", "Work")
	freeze(t, tasks, "t1", "")
	// The session that runs mh would become the coordinator.
	p := startHarness(t)
	err := session.Update(dir, "me", func(r *session.Record, _ bool) (bool, error) {
		*r = session.Record{Started: time.Now(), PID: p.PID, PIDStart: p.Start}
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	refusal := task.CheckFrozen(dir, "t1")
	if refusal == nil || !strings.Contains(refusal.Error(), "`mh task unfreeze t1`") {
		t.Fatalf("refusal %v", refusal)
	}
	before := testutil.Tree(t, dir)
	for _, args := range [][]string{
		{"task", "run", "t1"},
		{"task", "run", "t1", "--here"},
		{"task", "run", "t1", "--continue"},
		{"task", "run", "t1", "--set", "runner.kind=terminal"},
		{"task", "run", "t1", "--role", "reviewer.model=sonnet"},
		{"task", "run", "t1", "--reviewer", "claude-code,sonnet"},
		{"task", "run", "t1", "--profile", "test"},
		{"task", "land", "t1", "--repo", "app", "--approved", head, "--unreviewed"},
		{"task", "new", "t1", "--repos", "lib"},
		{"role", "coordinator", "--task", "t1"},
		{"role", "coordinator", "--task", "t1", "--phase", "design"},
	} {
		if code, out, errOut := run(t, args...); code != ExitFailure || out != "" || errOut != "mh: "+refusal.Error()+"\n" {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
	}
	for _, args := range [][]string{{"coordinator", "--sections"}, {"builder"}, {"task-summary"}} {
		if code, out, errOut := run(t, append([]string{"role", "--task", "t1"}, args...)...); code != ExitOK || out == "" {
			t.Errorf("role %q: exit %d, stderr %q", args, code, errOut)
		}
	}
	if !maps.Equal(before, testutil.Tree(t, dir)) {
		t.Error("a refused command changed the task folder")
	}
	if b, err := os.ReadFile(log); err == nil || *execs != 0 {
		t.Errorf("claude was started: %d times here, and in tmux: %s", *execs, b)
	}
}

func TestFrozenStatus(t *testing.T) {
	_, tasks := taskSetup(t)
	for _, name := range []string{"t1", "t2"} {
		if code, _, errOut := run(t, "task", "new", name, "--repos", "app", "--no-run"); code != ExitOK {
			t.Fatal(errOut)
		}
	}
	if _, out, _ := run(t, "task", "status", "t1"); strings.Contains(out, "frozen:") {
		t.Errorf("a task that isn't frozen:\n%s", out)
	}
	freeze(t, tasks, "t1", "waits for\x1b the API")
	freeze(t, tasks, "t2", "")
	// As a crash while freezing leaves it.
	windDown(t, filepath.Join(tasks, "t1"))
	for name, note := range map[string]string{"t1": ": waits for  the API", "t2": ""} {
		m, err := task.ReadFrozen(filepath.Join(tasks, name))
		if err != nil {
			t.Fatal(err)
		}
		want := "\nfrozen:       since " + m.SinceText(time.Now()) + " (mh task freeze)" + note + "; mh task unfreeze " + name + " brings it back\n"
		code, out, errOut := run(t, "task", "status", name)
		_, attention, _ := strings.Cut(out, "\nattention:")
		if _, after, _ := strings.Cut(attention, "\n"); code != ExitOK || errOut != "" || !strings.HasPrefix("\n"+after, want) || strings.Contains(out, "winding down:") {
			t.Errorf("exit %d, stderr %q, want %q in:\n%s", code, errOut, want, out)
		}
		var s struct{ Frozen map[string]any }
		_, out, _ = run(t, "task", "status", name, "--json")
		if err := json.Unmarshal([]byte(out), &s); err != nil || len(s.Frozen) != 2 || s.Frozen["note"] != m.Note || s.Frozen["since"] != m.Since.Format(time.RFC3339Nano) {
			t.Errorf("%v, frozen %v, want %+v", err, s.Frozen, m)
		}
	}
}

// TestFrozenAllowed runs the commands that start nothing.
func TestFrozenAllowed(t *testing.T) {
	e, tasks := taskSetup(t)
	for _, name := range []string{"t1", "t2"} {
		if code, _, errOut := run(t, "task", "new", name, "--repos", "app", "--issue", "ABC-1"+name[1:], "--no-run"); code != ExitOK {
			t.Fatal(errOut)
		}
		freeze(t, tasks, name, "")
	}
	dir := filepath.Join(tasks, "t1")
	writeTestFile(t, filepath.Join(dir, "task.md"), "# Task\n")
	if _, err := history.Snapshot(t.Context(), dir, tasktype.Development, "turn", history.SnapshotOptions{Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "task.md"), "# Task\nmore\n")
	pid, _ := testutil.Sleeper(t)
	recordCoordinator(t, dir, pid, "")
	works := func(want string, args ...string) {
		t.Helper()
		if code, out, errOut := run(t, append([]string{"task"}, args...)...); code != ExitOK || !strings.Contains(out, want) {
			t.Errorf("%q: exit %d, stderr %q, want %q in:\n%s", args, code, errOut, want, out)
		}
	}
	works("", "events", "t1", "--type", "task.frozen")
	works("+more\n", "diff", "t1")
	const conversation = "444444444444"
	writeFxConversation(t, e, conversation, fxConversation)
	works("Built.", "transcript", "t1", "--session", conversation)
	works("app:\n", "preview", "t1")
	works("found\n", "resolve", "t1")
	works("found\nt1\t", "resolve", "ABC-11")
	works("ABC-2: added to t1", "add-issue", "t1", "ABC-2")
	works("stopped session coord ", "stop", "t1")
	t.Chdir(filepath.Join(dir, "app"))
	works("found\n", "resolve")
	t.Chdir(tasks)
	if m, err := task.ReadFrozen(dir); m == nil || err != nil {
		t.Errorf("mark %+v, %v", m, err)
	}

	works("archived to ", "archive", "t1")
	works("deleted "+filepath.Join(tasks, "t2"), "delete", "t2")
}

// frozenSetup makes tasks t1 to t4. t2 is frozen with a note, t3 without one, and t4 has a mark
// that can't be read.
func frozenSetup(t *testing.T) (tasks string) {
	t.Helper()
	_, tasks = taskSetup(t)
	for _, name := range []string{"t1", "t2", "t3", "t4"} {
		if code, _, errOut := run(t, "task", "new", name, "--repos", "app", "--no-run"); code != ExitOK {
			t.Fatal(errOut)
		}
	}
	for name, note := range map[string]string{"t2": "waits for\x1b the API", "t3": ""} {
		if _, err := task.Freeze(filepath.Join(tasks, name), name, note, time.Now().Add(-49*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, filepath.Join(tasks, "t2", "progress.md"), "---\nphase: implementing\napproved: 2026-12-18\nsteps: [{id: 1, status: done}, {id: 2, status: todo}]\n---\n")
	writeTestFile(t, filepath.Join(tasks, "t4", ".mh", task.FrozenName), "broken")
	return tasks
}

func TestFrozenList(t *testing.T) {
	tasks := frozenSetup(t)
	unreadable := "reading " + filepath.Join(tasks, "t4", ".mh", task.FrozenName) + ": "
	list := func(want, wantErr string, args ...string) {
		t.Helper()
		code, out, errOut := run(t, append([]string{"task", "list"}, args...)...)
		if code != ExitOK || out != want || !strings.HasPrefix(errOut, wantErr) || (errOut == "") != (wantErr == "") || strings.Count(errOut, "mh: ") > 1 {
			t.Errorf("%q: exit %d, stderr %q, stdout:\n%s\nwant:\n%s", args, code, errOut, out, want)
		}
	}
	const (
		active = "TASK  PHASE  STEPS  LAST  ATTENTION\nt1    -      -      <1m   stopped: never started\n"
		frozen = "TASK  PHASE         STEPS  FROZEN  NOTE\n" +
			"t2    implementing  1/2    2d      waits for  the API\n" +
			"t3    -             -      2d      -\n" +
			"t4    -             -      -       -\n"
		worktree = "TASK  WORKTREE  BRANCH  STATE\n"
		clean    = "clean, +0 -0 vs origin/main\n"
		t1       = worktree + "t1    app       t1      " + clean
		others   = worktree + "t2    app       t2      " + clean + "t3    app       t3      " + clean + "t4    app       t4      " + clean
		count    = "3 frozen tasks (mh task list --frozen)\n"
	)
	hidden, listed := "mh: warning: t4 counts as frozen: "+unreadable, "mh: warning: t4: "+unreadable
	list(active+count, hidden)
	list(frozen, listed, "--frozen")
	list(active+"\nfrozen:\n"+frozen, listed, "--all")
	list(t1+count, hidden, "--verbose")
	list(others, listed, "--verbose", "--frozen")
	list(t1+"\nfrozen:\n"+others, listed, "--verbose", "--all")

	inJSON := func(want []string, args ...string) {
		t.Helper()
		_, out, _ := run(t, append([]string{"task", "list", "--json"}, args...)...)
		var tasks []struct {
			Name   string
			Frozen *task.Frozen
		}
		if err := json.Unmarshal([]byte(out), &tasks); err != nil {
			t.Fatalf("%q: %v:\n%s", args, err, out)
		}
		got := []string{}
		for _, s := range tasks {
			if s.Frozen != nil {
				s.Name += ": " + s.Frozen.Note
			}
			got = append(got, s.Name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("--json %q: %q, want %q", args, got, want)
		}
	}
	inJSON([]string{"t1"})
	inJSON([]string{"t2: waits for\x1b the API", "t3: ", "t4"}, "--frozen")
	inJSON([]string{"t1", "t2: waits for\x1b the API", "t3: ", "t4"}, "--all")

	if code, _, errOut := run(t, "task", "list", "--frozen", "--all"); code != ExitUsage || !strings.HasPrefix(errOut, "mh: --frozen and --all can't be used together\n") {
		t.Errorf("--frozen --all: exit %d, stderr %q", code, errOut)
	}

	remove := func(names ...string) {
		for _, name := range names {
			if err := os.RemoveAll(filepath.Join(tasks, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	const one = "TASK  PHASE  STEPS  FROZEN  NOTE\nt3    -      -      2d      -\n"
	remove("t1", "t2", "t4")
	list("no active tasks in "+tasks+"\n1 frozen task (mh task list --frozen)\n", "")
	list("no active tasks in "+tasks+"\n\nfrozen:\n"+one, "", "--all")
	list("[]\n", "", "--json")
	remove("t3")
	list("no active tasks in "+tasks+"\n", "")
	list("no active tasks in "+tasks+"\n", "", "--all")
	list("no frozen tasks in "+tasks+"\n", "", "--frozen")
	list("[]\n", "", "--json", "--frozen")
}

func TestFrozenDown(t *testing.T) {
	tasks := frozenSetup(t)
	t.Setenv("MH_SET", "runner.kind=terminal")
	unreadable := "mh: warning: t4 counts as frozen: reading " + filepath.Join(tasks, "t4", ".mh", task.FrozenName) + ": "
	note := func(name string) string { return "mh: " + name + " is frozen, so there's nothing to wind down\n" }
	const t1 = "TASK  STATUS  DETAIL\nt1    not running\nnot running 1\n"
	down := func(want, wantErr string, args ...string) {
		t.Helper()
		if code, out, errOut := run(t, append([]string{"down"}, args...)...); code != ExitOK || out != want || errOut != wantErr {
			t.Errorf("%q: exit %d, stdout %q, stderr %q; want %q, %q", args, code, out, errOut, want, wantErr)
		}
	}
	down("", note("t2"), "t2")
	down("", note("t2")+note("t3"), "t2", "t3", "t2")
	down(t1, note("t2"), "t2", "t1")
	if code, out, errOut := run(t, "down"); code != ExitOK || out != t1 || !strings.HasPrefix(errOut, unreadable) {
		t.Errorf("without names: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if code, out, errOut := run(t, "down", "t4"); code != ExitOK || out != "" || !strings.HasPrefix(errOut, unreadable) || !strings.HasSuffix(errOut, "\n"+note("t4")) {
		t.Errorf("an unreadable mark: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestFrozenCompletion(t *testing.T) {
	frozenSetup(t)
	for want, commands := range map[string][][]string{
		"t1\n": {{"task", "run"}, {"down"}, {"down", "t1"}, {"task", "freeze"}, {"task", "land"}, {"task", "add-repo"}},
		// Without <task>, it's the one of the current directory.
		"t1\napp\nlib\n":   {{"task", "add-worktree"}, {"task", "add-branch"}},
		"t2\nt3\nt4\n":     {{"task", "unfreeze"}},
		"t1\nt2\nt3\nt4\n": {{"task", "status"}, {"task", "archive"}, {"task", "delete"}, {"task", "stop"}, {"task", "resolve"}, {"task", "roles"}},
	} {
		for _, args := range commands {
			completes(t, want+":4\n", append(args, "")...)
		}
	}
}

// TestFrozenInUse runs the commands that must not take a frozen task for a leftover.
func TestFrozenInUse(t *testing.T) {
	_, tasks := taskSetup(t)
	noManagedSettings(t)
	dir := filepath.Join(tasks, "t1")
	for _, args := range [][]string{{"profile", "new", "quick", "--from", "test"}, {"task", "new", "t1", "--repos", "app", "--profile", "quick", "--no-run"}} {
		if code, _, errOut := run(t, args...); code != ExitOK {
			t.Fatal(errOut)
		}
	}
	freeze(t, tasks, "t1", "")
	if code, out, errOut := run(t, "cleanup"); code != ExitOK || out != "nothing to clean up: app, lib\n" {
		t.Errorf("cleanup: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, _, errOut := run(t, "cleanup", "delete", "app:t1", "--worktree", filepath.Join(dir, "app"), "--force")
	if code != ExitFailure || !strings.Contains(errOut, "app:t1: belongs to active task t1\n") || !strings.Contains(errOut, ": in the folder of active task t1\n") {
		t.Errorf("cleanup delete: exit %d, stderr %q", code, errOut)
	}
	if _, out, _ := run(t, "doctor"); !strings.Contains(out, "task t1 ") || !strings.Contains(out, "its generated files aren't checked while it's frozen\n") {
		t.Errorf("doctor doesn't name the task, or checks its files:\n%s", out)
	}
	if code, out, errOut := run(t, "profile", "rm", "quick"); code != ExitOK || !strings.Contains(out, "\n1 active task records it and keeps running on what it recorded: t1\n") {
		t.Errorf("profile rm: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}
