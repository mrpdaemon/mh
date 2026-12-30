package e2e

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestWindDownRefusals marks a task as winding down, and lifts that with mh task run.
func TestWindDownRefusals(t *testing.T) {
	e := testutil.Env(t)
	testutil.SetProfile(t, e, "reviewer.harness=fake")
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	t.Setenv("PATH", filepath.Dir(mhBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	tasks := filepath.Join(e.Root, "tasks")
	dir := filepath.Join(tasks, "t1")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[runner.tmux]\nsocket = \""+sock+"\"\n")
	mustMH(t, e.Root, "repo", "add", testutil.Clone(t, testutil.Origin(t)), "--name", "app")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	writeFile(t, filepath.Join(dir, "notes", "b.md"), "Review it.\n")
	commands := [][]string{
		{"agent", "run", "reviewer", "--brief", "notes/b.md", "--out", "notes/r.md"},
		{"task", "add-worktree", "app", "--name", "step-2"},
	}

	if _, err := task.SetWindDown(dir, "t1", time.Now()); err != nil {
		t.Fatal(err)
	}
	refusal := task.CheckWindDown(dir, "t1")
	if refusal == nil {
		t.Fatal("the task isn't winding down")
	}
	want := "mh: " + refusal.Error() + "\n"
	for _, args := range commands {
		if r := mh(t, dir, nil, args...); r.code != 1 || r.stdout != "" || r.stderr != want {
			t.Errorf("%q: %+v, want stderr %q", args, r, want)
		}
	}
	if r := mustMH(t, dir, "task", "status"); !strings.Contains(r.stdout, "\nwinding down: since ") {
		t.Errorf("task status:\n%s", r.stdout)
	}

	r := mustMH(t, e.Root, "task", "run", "t1")
	if r.stderr != "mh: t1 is no longer winding down, so agents can start in it again\n" {
		t.Errorf("task run: %+v", r)
	}
	waitFile(t, log, "ENV coordinator t1\n")
	for _, args := range commands {
		mustMH(t, dir, args...)
	}
	if r := mustMH(t, dir, "task", "status"); strings.Contains(r.stdout, "winding down") {
		t.Errorf("task status after task run:\n%s", r.stdout)
	}
	wantTypes := []string{"task.created", "worktree.added", "winddown.started", "winddown.lifted", "run.started", "run.finished", "worktree.added"}
	if got := eventTypes(readEvents(t, dir)); !slices.Equal(got, wantTypes) {
		t.Errorf("events %q, want %q", got, wantTypes)
	}
}

// TestFrozenRefusals checks that mh starts nothing in a frozen task, and that a
// refused command leaves it as it was.
func TestFrozenRefusals(t *testing.T) {
	e := testutil.Env(t)
	testutil.SetProfile(t, e, "reviewer.harness=fake")
	log := testutil.StubClaude(t)
	tasks := filepath.Join(e.Root, "tasks")
	dir := filepath.Join(tasks, "t1")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[runner]\nkind = \"terminal\"\n")
	for _, repo := range []string{"app", "lib"} {
		mustMH(t, e.Root, "repo", "add", testutil.Clone(t, testutil.Origin(t)), "--name", repo)
	}
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	writeFile(t, filepath.Join(dir, "notes", "b.md"), "Review it.\n")
	if _, err := task.Freeze(dir, "t1", "later", time.Now()); err != nil {
		t.Fatal(err)
	}
	refusal := task.CheckFrozen(dir, "t1")
	if refusal == nil {
		t.Fatal("the task isn't frozen")
	}

	before := testutil.Tree(t, dir)
	want := "mh: " + refusal.Error() + "\n"
	for _, args := range [][]string{
		{"agent", "run", "reviewer", "--brief", "notes/b.md", "--out", "notes/r.md"},
		{"task", "add-worktree", "app", "--name", "step-2"},
		{"task", "add-repo", "t1", "lib"},
		{"task", "new", "t1", "--repos", "lib"},
		{"task", "run", "t1"},
		{"role", "coordinator"},
	} {
		if r := mh(t, dir, nil, args...); r.code != 1 || r.stdout != "" || r.stderr != want {
			t.Errorf("%q: %+v, want stderr %q", args, r, want)
		}
	}
	if !maps.Equal(before, testutil.Tree(t, dir)) {
		t.Error("a refused command changed the task folder")
	}
	if exists(log) {
		t.Error("claude was started")
	}
	if r := mustMH(t, dir, "task", "status"); !strings.Contains(r.stdout, "\nfrozen:       since ") || !strings.Contains(r.stdout, ": later; mh task unfreeze t1 brings it back\n") {
		t.Errorf("task status:\n%s", r.stdout)
	}
}
