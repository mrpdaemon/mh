package agentrun

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestRecordHeads(t *testing.T) {
	f := newFixture(t, "")
	app, dirty, gone := filepath.Join(f.taskDir, "app"), filepath.Join(f.taskDir, "app-dirty"), filepath.Join(f.taskDir, "app-gone")
	testutil.Git(t, f.app, "worktree", "add", "-b", "dirty", dirty)
	write(t, filepath.Join(dirty, "new.txt"), "x")
	testutil.Git(t, f.app, "worktree", "add", "-b", "gone", gone)
	if err := task.Update(f.taskDir, func(tf *task.File) error {
		tf.Worktrees = append(tf.Worktrees, task.Worktree{Dir: "app-gone", Repo: "app", Branch: "gone"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, f.app, "worktree", "remove", gone)

	head := testutil.Git(t, app, "rev-parse", "HEAD")
	check := func(want map[string]WorktreeHead) {
		t.Helper()
		if got := readRecord(t, f.paths().Record).Worktrees; !reflect.DeepEqual(got, want) {
			t.Errorf("worktrees %+v, want %+v", got, want)
		}
	}
	// The state before the run counts, not what the reviewer leaves behind.
	f.mustRun(`{"session_id":"s-1","touch":["`+filepath.Join(app, "stray.txt")+`"]}`, false)
	check(map[string]WorktreeHead{"app": {Head: head}, "app-dirty": {Head: head, Dirty: true}})
	if s := read(t, f.paths().Record); !strings.Contains(s, "\n[worktrees.app]\nhead = \""+head+"\"\ndirty = false\n") {
		t.Errorf("record:\n%s", s)
	}

	if err := os.Remove(filepath.Join(app, "stray.txt")); err != nil {
		t.Fatal(err)
	}
	fixed := testutil.Commit(t, app, "fix.txt", "fix", "Fix")
	f.mustRun(`{}`, true)
	check(map[string]WorktreeHead{"app": {Head: fixed}, "app-dirty": {Head: head, Dirty: true}})
}

func TestFinalReview(t *testing.T) {
	testutil.Env(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	ago := func(min int) time.Time { return now.Add(-time.Duration(min) * time.Minute) }
	live, _ := testutil.Sleeper(t)
	gone, stop := testutil.Sleeper(t)
	stop()

	const final, second = "final-review.md", "final-review-2.md"
	heads := map[string]WorktreeHead{"app": {Head: "abc"}}
	dir := t.TempDir()
	out := func(name string) string { return filepath.Join(dir, "notes", name) }
	started := func(at time.Time, name string, pid int) events.Event {
		return runEvent(t, at, events.RunStarted, events.RunStartedData{Role: "reviewer", Out: out(name), PID: pid})
	}
	waiting := func(at time.Time, name string, pid int) events.Event {
		return runEvent(t, at, events.RunWaiting, events.RunWaitingData{Role: "reviewer", Out: out(name), Service: "llama", Reason: events.WaitPlace, PID: pid})
	}
	finished := func(at time.Time, name string) events.Event {
		return runEvent(t, at, events.RunFinished, events.RunFinishedData{Out: out(name)})
	}
	failed := func(at time.Time, name, reason string) events.Event {
		return runEvent(t, at, events.RunFailed, events.RunFailedData{Out: out(name), Reason: reason})
	}
	record := func(at time.Time, name, failure string) Record {
		return Record{Role: "reviewer", Out: out(name), Finished: at, Failure: failure, Warnings: []string{"w"}, Worktrees: heads}
	}
	old := record(ago(50), final, "")
	old.Worktrees = nil
	builder := record(ago(1), second, "")
	builder.Role = "builder"

	for _, tc := range []struct {
		name  string
		evs   []events.Event
		recs  []Record
		out   string // "" for no final review
		state string
		heads bool
		warns bool
	}{
		{name: "none"},
		{name: "only other reviews", recs: []Record{record(ago(1), "step-1-review.md", ""), record(ago(1), "my-final-review.md", "")}},
		{name: "another role", recs: []Record{builder}},
		{"finished", []events.Event{started(ago(60), final, gone), finished(ago(50), final)}, []Record{record(ago(50), final, "")},
			final, StateFinished, true, true},
		{"only a record", nil, []Record{record(ago(50), final, "")}, final, StateFinished, true, true},
		{"before heads were recorded", nil, []Record{old}, final, StateFinished, false, true},
		{"several, the last one decides", nil, []Record{record(ago(50), final, ""), record(ago(40), second, "exit status 1"), record(ago(1), "step-2-review.md", "")},
			second, StateFailed, false, true},
		{"several, the unnumbered one is last", nil, []Record{record(ago(40), final, ""), record(ago(50), second, "exit status 1")},
			final, StateFinished, true, true},
		{"running", []events.Event{started(ago(60), final, gone), finished(ago(50), final), started(now, final, live)},
			[]Record{record(ago(50), final, "")}, final, StateRunning, false, false},
		{"waiting", []events.Event{started(ago(60), final, gone), finished(ago(50), final), waiting(now, final, live)},
			[]Record{record(ago(50), final, "")}, final, StateWaiting, false, false},
		{"failed while waiting, with a stale record", []events.Event{started(ago(60), final, gone), finished(ago(50), final), waiting(ago(40), final, gone), failed(ago(30), final, "llama ended")},
			[]Record{record(ago(50), final, "")}, final, StateFailed, false, false},
		{"another file running", []events.Event{started(ago(60), final, gone), finished(ago(50), final), started(now, second, live)},
			[]Record{record(ago(50), final, "")}, second, StateRunning, false, false},
		{"failed", []events.Event{started(ago(60), final, gone), failed(ago(50), final, "timed out")},
			[]Record{record(ago(50), final, "timed out")}, final, StateFailed, false, true},
		{"cancelled", []events.Event{started(ago(60), final, gone), failed(ago(50), final, "cancelled")},
			[]Record{record(ago(50), final, "cancelled")}, final, StateInterrupted, false, true},
		{"interrupted", []events.Event{started(ago(60), final, gone), finished(ago(50), final), started(ago(40), final, gone)},
			[]Record{record(ago(50), final, "")}, final, StateInterrupted, false, false},
		{"stale record", []events.Event{started(ago(60), final, gone), finished(ago(50), final), started(ago(40), final, gone), finished(ago(30), final)},
			[]Record{record(ago(50), final, "")}, final, StateFinished, false, false},
		{"no record", []events.Event{started(ago(60), final, gone), finished(ago(50), final)}, nil, final, StateFinished, false, false},
		{"unknown role", []events.Event{finished(ago(30), second)}, []Record{record(ago(50), final, "")}, second, StateFinished, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.RemoveAll(filepath.Join(dir, task.MetaDir)); err != nil {
				t.Fatal(err)
			}
			for _, r := range tc.recs {
				saveRecord(t, dir, r)
			}
			rv, err := FinalReview(dir, tc.evs)
			if err != nil {
				t.Fatal(err)
			}
			if tc.out == "" {
				if rv != nil {
					t.Errorf("got %+v, want none", rv)
				}
				return
			}
			if rv == nil {
				t.Fatal("got none")
			}
			if rv.Out != "notes/"+tc.out || rv.State != tc.state {
				t.Errorf("got %s %s, want %s %s", rv.Out, rv.State, tc.out, tc.state)
			}
			if tc.heads != reflect.DeepEqual(rv.Heads, heads) || !tc.heads && rv.Heads != nil {
				t.Errorf("heads %+v, want them: %v", rv.Heads, tc.heads)
			}
			if tc.warns != (len(rv.Warnings) == 1) {
				t.Errorf("warnings %q, want them: %v", rv.Warnings, tc.warns)
			}
		})
	}

	write(t, StatePaths(dir, final).Record, "not toml [")
	if _, err := FinalReview(dir, []events.Event{finished(ago(50), final)}); err == nil || !strings.Contains(err.Error(), "final-review.md.toml") {
		t.Errorf("malformed record: %v", err)
	}
}

func TestFinalReviewAfterRun(t *testing.T) {
	f := newFixture(t, "")
	run := func(script string) *Review {
		t.Helper()
		scriptFile := filepath.Join(f.root, "script.json")
		write(t, scriptFile, script)
		if _, err := Run(t.Context(), f.l, Request{
			Role: "reviewer", Brief: "notes/brief.md", Out: "notes/final-review.md", Cwd: f.taskDir,
			Env: []string{"MH_TEST_FAKEAGENT=1", "MH_FAKE_SCRIPT=" + scriptFile},
		}); err != nil {
			t.Fatal(err)
		}
		rv, err := FinalReview(f.taskDir, f.runEvents())
		if err != nil || rv == nil {
			t.Fatalf("review %+v, %v", rv, err)
		}
		return rv
	}
	want := WorktreeHead{Head: testutil.Git(t, filepath.Join(f.taskDir, "app"), "rev-parse", "HEAD")}
	if rv := run(`{}`); rv.State != StateFinished || rv.Heads["app"] != want {
		t.Errorf("finished: %+v, want %+v", rv, want)
	}
	if rv := run(`{"exit_code":3,"response":"no"}`); rv.State != StateFailed || rv.Heads != nil {
		t.Errorf("failed: %+v", rv)
	}
}
