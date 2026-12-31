package task

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// logged returns the events in taskDir's log, failing on malformed lines.
func logged(t *testing.T, taskDir string) []events.Event {
	t.Helper()
	l, err := events.Read(taskDir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if l.Malformed > 0 {
		t.Errorf("%d malformed lines in %s", l.Malformed, taskDir)
	}
	return l.Events
}

func typesOf(evs []events.Event) []string {
	var types []string
	for _, ev := range evs {
		types = append(types, ev.Type)
	}
	return types
}

func dataOf[T any](t *testing.T, ev events.Event) T {
	t.Helper()
	var d T
	if err := json.Unmarshal(ev.Data, &d); err != nil {
		t.Fatalf("%s data %s: %v", ev.Type, ev.Data, err)
	}
	return d
}

func TestNewLogsEvents(t *testing.T) {
	f := newFixture(t, "")
	res := f.new(NewOptions{Name: "t1", Repos: []string{"app", "lib"}, Issues: []string{"ABC-1"}, From: "ABC-2"})
	if len(res.Warnings) > 0 {
		t.Errorf("warnings %q", res.Warnings)
	}
	evs := logged(t, res.Dir)
	if got := typesOf(evs); !slices.Equal(got, []string{events.TaskCreated, events.WorktreeAdded, events.WorktreeAdded}) {
		t.Fatalf("types %v", got)
	}
	for i, ev := range evs {
		if ev.Seq != int64(i+1) || ev.Task != "t1" || ev.Session != "" {
			t.Errorf("envelope %+v", ev)
		}
	}
	if d := dataOf[events.TaskCreatedData](t, evs[0]); d.Source != "ABC-2" || d.Type != "development" || d.Playbook != "coordinated" ||
		!slices.Equal(d.Issues, []string{"ABC-1", "ABC-2"}) {
		t.Errorf("task.created %s", evs[0].Data)
	}
	head := testutil.Git(t, f.app, "rev-parse", "origin/main")
	want := events.WorktreeAddedData{Dir: "app", Repo: "app", Branch: "t1", Base: "origin/main", BaseSHA: head, Outcome: events.OutcomeReady}
	if d := dataOf[events.WorktreeAddedData](t, evs[1]); d != want {
		t.Errorf("worktree.added %s", evs[1].Data)
	}

	// A re-run logs only the new issues; the skipped worktree logs nothing.
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}, Issues: []string{"ABC-1", "ABC-3"}})
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}, Issues: []string{"ABC-3"}})
	evs = logged(t, res.Dir)
	if got := typesOf(evs[3:]); !slices.Equal(got, []string{events.IssuesAdded}) {
		t.Fatalf("re-run types %v", got)
	}
	if d := dataOf[events.IssuesAddedData](t, evs[3]); !slices.Equal(d.IDs, []string{"ABC-3"}) {
		t.Errorf("issues.added %s", evs[3].Data)
	}

	// No issues: an empty list, not null.
	res = f.new(NewOptions{Name: "t2"})
	if evs = logged(t, res.Dir); len(evs) != 1 || !strings.Contains(string(evs[0].Data), `"issues":[]`) {
		t.Errorf("t2: %+v", evs)
	}
}

func TestWorktreeEventOutcomes(t *testing.T) {
	f := newFixture(t, "")
	testutil.Git(t, f.app, "branch", "t1", "HEAD~1")
	dir := filepath.Join(f.tasks, "t1")
	testutil.Git(t, f.lib, "worktree", "add", "--quiet", "-b", "legacy", filepath.Join(dir, "lib"), "origin/main")
	f.new(NewOptions{Name: "t1", Repos: []string{"app", "lib"}})
	evs := logged(t, dir)
	if len(evs) != 3 {
		t.Fatalf("types %v", typesOf(evs))
	}
	if d := dataOf[events.WorktreeAddedData](t, evs[1]); d.Dir != "app" || d.Outcome != events.OutcomeReused || d.Base != "origin/main" {
		t.Errorf("reused: %s", evs[1].Data)
	}
	want := events.WorktreeAddedData{Dir: "lib", Repo: "lib", Branch: "legacy", Outcome: events.OutcomeAdopted}
	if d := dataOf[events.WorktreeAddedData](t, evs[2]); d != want || strings.Contains(string(evs[2].Data), "base") {
		t.Errorf("adopted: %s", evs[2].Data)
	}
}

func TestAddLogsEvents(t *testing.T) {
	f := newFixture(t, "")
	ctx := context.Background()
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	e := f.entry("t1")
	if r, err := AddRepo(ctx, f.c, e, "lib", Stdio{Out: &bytes.Buffer{}}); err != nil || r.Outcome != Ready {
		t.Fatalf("add-repo: %+v, %v", r, err)
	}
	if r, err := AddWorktree(ctx, f.c, e, WorktreeOptions{Repo: "app", Name: "s2"}, Stdio{Out: &bytes.Buffer{}}); err != nil || r.Outcome != Ready {
		t.Fatalf("add-worktree: %+v, %v", r, err)
	}
	added, warnings, err := AddIssues(e, []string{"ABC-1", "ABC-2"})
	if err != nil || len(added) != 2 || len(warnings) > 0 {
		t.Fatalf("add-issue: %v, %q, %v", added, warnings, err)
	}
	if _, _, err := AddIssues(e, []string{"ABC-2"}); err != nil {
		t.Fatal(err)
	}
	evs := logged(t, e.Dir)
	want := []string{events.TaskCreated, events.WorktreeAdded, events.WorktreeAdded, events.WorktreeAdded, events.IssuesAdded}
	if got := typesOf(evs); !slices.Equal(got, want) {
		t.Fatalf("types %v", got)
	}
	if d := dataOf[events.WorktreeAddedData](t, evs[3]); d.Dir != "app-s2" || d.Branch != "t1-s2" || d.Base != "t1" {
		t.Errorf("add-worktree: %s", evs[3].Data)
	}
	if d := dataOf[events.IssuesAddedData](t, evs[4]); !slices.Equal(d.IDs, []string{"ABC-1", "ABC-2"}) {
		t.Errorf("add-issue: %s", evs[4].Data)
	}
}

// A task.toml without a name logs under the folder's name.
func TestAddIssuesUnnamedTask(t *testing.T) {
	f := newFixture(t, "")
	dir := filepath.Join(f.tasks, "t9")
	writeTaskFile(t, dir, "schema = 1\n")
	if _, _, err := AddIssues(f.entry("t9"), []string{"ABC-1"}); err != nil {
		t.Fatal(err)
	}
	if evs := logged(t, dir); len(evs) != 1 || evs[0].Task != "t9" {
		t.Errorf("events %+v", evs)
	}
}

// A task.New re-run and an adopted worktree also log under the folder's name.
func TestNewRerunUnnamedTask(t *testing.T) {
	f := newFixture(t, "")
	dir := filepath.Join(f.tasks, "t9")
	writeTaskFile(t, dir, "schema = 1\n")
	testutil.Git(t, f.lib, "worktree", "add", "--quiet", "-b", "legacy", filepath.Join(dir, "lib"), "origin/main")
	f.new(NewOptions{Name: "t9", Repos: []string{"lib"}, Issues: []string{"ABC-1"}})
	evs := logged(t, dir)
	if got := typesOf(evs); !slices.Equal(got, []string{events.IssuesAdded, events.WorktreeAdded}) {
		t.Fatalf("types %v", got)
	}
	for _, ev := range evs {
		if ev.Task != "t9" {
			t.Errorf("%s task %q", ev.Type, ev.Task)
		}
	}
}

func TestArchiveLogsEvent(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	dir := filepath.Join(f.tasks, "t1")
	res := f.teardown("t1", false, true)
	if len(res.Warnings) > 0 || res.ArchivedTo == "" {
		t.Fatalf("archive: %+v", res)
	}
	evs := logged(t, res.ArchivedTo)
	if got := typesOf(evs); !slices.Equal(got, []string{events.TaskCreated, events.WorktreeAdded, events.Archived}) {
		t.Fatalf("types %v", got)
	}
	want := events.ArchivedData{OriginalPath: dir, Dest: res.ArchivedTo}
	if d := dataOf[events.ArchivedData](t, evs[2]); d != want || evs[2].Task != "t1" {
		t.Errorf("archived: %+v %s", evs[2], evs[2].Data)
	}

	// An unmanaged folder gets no log.
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "v2", filepath.Join(f.tasks, "v2", "app"))
	res = f.teardown("v2", false, true)
	if len(res.Warnings) > 0 || exists(filepath.Join(res.ArchivedTo, MetaDir, events.FileName)) {
		t.Errorf("unmanaged: warnings %q", res.Warnings)
	}
}

// A log that can't be written only warns: events.lock as a folder fails every
// append, even as root.
func TestEventLogFailureWarns(t *testing.T) {
	f := newFixture(t, "")
	dir := filepath.Join(f.tasks, "t1")
	mkdir(t, filepath.Join(dir, MetaDir, events.LockName))
	res := f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	if !res.Created || res.Failed() || !hasLine(res.Warnings, "couldn't log task.created: ") ||
		!hasLine(res.Repos[0].Warnings, "couldn't log worktree.added: ") {
		t.Errorf("new: %+v %+v", res, res.Repos[0])
	}
	added, warnings, err := AddIssues(f.entry("t1"), []string{"ABC-1"})
	if err != nil || len(added) != 1 || !hasLine(warnings, "couldn't log issues.added: ") {
		t.Errorf("add-issue: %v, %q, %v", added, warnings, err)
	}
	if tf, _ := Load(dir); !slices.Equal(tf.Issues, []string{"ABC-1"}) {
		t.Errorf("issues %v", tf.Issues)
	}
	tr := f.teardown("t1", false, true)
	if tr.ArchivedTo == "" || len(tr.Errors) > 0 || !hasLine(tr.Warnings, "couldn't log archived: ") {
		t.Errorf("archive: %+v", tr)
	}
	if _, err := os.Stat(filepath.Join(tr.ArchivedTo, MetaDir, events.FileName)); !os.IsNotExist(err) {
		t.Errorf("events.jsonl: %v", err)
	}
}
