package agentrun

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func runEvent(t *testing.T, at time.Time, typ string, data any) events.Event {
	t.Helper()
	ev, err := events.New("t1", typ, data)
	if err != nil {
		t.Fatal(err)
	}
	ev.TS = events.Time{Time: at}
	return ev
}

func saveRecord(t *testing.T, taskDir string, r Record) {
	t.Helper()
	path := StatePaths(taskDir, r.Out).Record
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeRecord(path, &r); err != nil {
		t.Fatal(err)
	}
}

func TestRunsStates(t *testing.T) {
	testutil.Env(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "notes", "r.md")
	now := time.Now().UTC().Truncate(time.Millisecond)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	live, _ := testutil.Sleeper(t)
	gone, stop := testutil.Sleeper(t)
	stop()

	started := func(at time.Time, pid int) events.Event {
		return runEvent(t, at, events.RunStarted, events.RunStartedData{Role: "reviewer", Out: out, PID: pid})
	}
	waiting := func(at time.Time, reason string, pid int) events.Event {
		return runEvent(t, at, events.RunWaiting, events.RunWaitingData{Role: "reviewer", Out: out, Service: "llama", Reason: reason, PID: pid})
	}
	counts := &events.Findings{High: 1, Low: 2}
	finished := func(at time.Time) events.Event {
		return runEvent(t, at, events.RunFinished, events.RunFinishedData{Out: out, Findings: counts})
	}
	failed := func(at time.Time, reason string) events.Event {
		return runEvent(t, at, events.RunFailed, events.RunFailedData{Out: out, Reason: reason})
	}
	record := func(at time.Time, failure string) *Record {
		return &Record{Role: "reviewer", Out: out, Finished: at, Failure: failure}
	}

	for _, tc := range []struct {
		name string
		evs  []events.Event
		rec  *Record
		want RunStatus // Out and Role are the same for all
	}{
		{"finished", []events.Event{started(ago(time.Hour), gone), finished(ago(time.Minute))}, nil,
			RunStatus{State: StateFinished, Findings: counts, At: ago(time.Minute)}},
		{"failed", []events.Event{started(ago(time.Hour), gone), failed(ago(time.Minute), "timed out")}, nil,
			RunStatus{State: StateFailed, Reason: "timed out", At: ago(time.Minute)}},
		{"cancelled", []events.Event{started(ago(time.Hour), gone), failed(ago(time.Minute), "cancelled")}, nil,
			RunStatus{State: StateInterrupted, Reason: "cancelled", At: ago(time.Minute)}},
		{"running", []events.Event{started(now, live)}, nil,
			RunStatus{State: StateRunning, At: now}},
		{"running again", []events.Event{started(ago(time.Hour), gone), finished(ago(time.Minute)), started(now, live)},
			record(ago(time.Minute), ""), RunStatus{State: StateRunning, At: now}},
		{"waiting", []events.Event{started(ago(time.Hour), gone), finished(ago(time.Minute)), waiting(now, "place", live)},
			record(ago(time.Minute), ""), RunStatus{State: StateWaiting, Service: "llama", At: now}},
		{"waited", []events.Event{waiting(ago(time.Minute), "place", live), waiting(ago(time.Second), "start", live), started(now, live)}, nil,
			RunStatus{State: StateRunning, At: now}},
		{"interrupted while waiting", []events.Event{waiting(now, "start", gone)}, nil,
			RunStatus{State: StateInterrupted, At: now}},
		{"failed without a start", []events.Event{failed(ago(time.Minute), "llama isn't running")}, record(ago(time.Minute), "llama isn't running"),
			RunStatus{State: StateFailed, Reason: "llama isn't running", At: ago(time.Minute)}},
		{"interrupted", []events.Event{started(now, gone)}, nil,
			RunStatus{State: StateInterrupted, At: now}},
		{"reused PID", []events.Event{started(ago(time.Hour), live)}, nil,
			RunStatus{State: StateInterrupted, At: ago(time.Hour)}},
		{"no PID", []events.Event{started(now, 0)}, nil,
			RunStatus{State: StateInterrupted, At: now}},
		{"only a record", nil, record(ago(time.Hour), ""),
			RunStatus{State: StateFinished, At: ago(time.Hour)}},
		{"only a failed record", nil, record(ago(time.Hour), "exit status 3"),
			RunStatus{State: StateFailed, Reason: "exit status 3", At: ago(time.Hour)}},
		{"record newer than the last event", []events.Event{started(ago(time.Hour), gone)}, record(ago(time.Minute), "exit status 3"),
			RunStatus{State: StateFailed, Reason: "exit status 3", At: ago(time.Minute)}},
		{"only a cancelled record", nil, record(ago(time.Hour), "cancelled"),
			RunStatus{State: StateInterrupted, Reason: "cancelled", At: ago(time.Hour)}},
		{"cancelled record newer than the last event", []events.Event{started(ago(time.Hour), gone)}, record(ago(time.Minute), "cancelled"),
			RunStatus{State: StateInterrupted, Reason: "cancelled", At: ago(time.Minute)}},
		{"record of the same run", []events.Event{started(ago(time.Hour), gone), finished(ago(time.Minute))},
			record(ago(time.Minute).Add(400*time.Microsecond), ""), RunStatus{State: StateFinished, Findings: counts, At: ago(time.Minute)}},
		{"role from the record", []events.Event{finished(ago(time.Minute))}, record(ago(time.Minute), ""),
			RunStatus{State: StateFinished, Findings: counts, At: ago(time.Minute)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.RemoveAll(filepath.Join(dir, task.MetaDir)); err != nil {
				t.Fatal(err)
			}
			if tc.rec != nil {
				saveRecord(t, dir, *tc.rec)
			}
			tc.want.Out, tc.want.Role = "notes/r.md", "reviewer"
			runs, warnings := Runs(dir, tc.evs)
			if len(warnings) > 0 || !reflect.DeepEqual(runs, []RunStatus{tc.want}) {
				t.Errorf("got %+v, warnings %q; want %+v", runs, warnings, tc.want)
			}
		})
	}
}

func TestSubagentRunStates(t *testing.T) {
	testutil.Env(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	live, _ := testutil.Sleeper(t)
	other, _ := testutil.Sleeper(t)
	gone, stop := testutil.Sleeper(t)
	stop()

	type change = func(r *session.Record)
	idle := func(r *session.Record) {
		r.Started, r.Activity, r.SubagentsKnown = now.Add(-time.Hour), session.Idle, true
	}
	and := func(cs ...change) change {
		return func(r *session.Record) {
			for _, c := range cs {
				c(r)
			}
		}
	}
	for _, tc := range []struct {
		name    string
		runAs   string
		pid     int // of the run
		session int // its process, 0 for no session
		change  change
		want    string
	}{
		{"harness gone", "subagent", gone, 0, nil, StateInterrupted},
		{"idle without a subagent", "subagent", live, live, idle, StateInterrupted},
		{"in an extra session", "subagent", live, live, and(idle, func(r *session.Record) { r.Role = session.RoleExtra }), StateInterrupted},
		{"a subagent runs", "subagent", live, live, and(idle, func(r *session.Record) { r.Subagents = 1 }), StateRunning},
		{"unknown count", "subagent", live, live, and(idle, func(r *session.Record) { r.SubagentsKnown = false }), StateRunning},
		{"working", "subagent", live, live, and(idle, func(r *session.Record) { r.Activity, r.InTurn = session.Working, true }), StateRunning},
		{"in a turn", "subagent", live, live, and(idle, func(r *session.Record) { r.InTurn = true }), StateRunning},
		{"at a permission prompt", "subagent", live, live, and(idle, func(r *session.Record) { r.Activity = session.Permission }), StateRunning},
		{"another conversation since", "subagent", live, live, and(idle, func(r *session.Record) { r.Started = now.Add(time.Second) }), StateRunning},
		{"no session", "subagent", live, 0, nil, StateRunning},
		{"another process's session", "subagent", live, other, idle, StateRunning},
		{"ended session", "subagent", live, live, and(idle, func(r *session.Record) { r.Ended = now }), StateRunning},
		{"a process", "process", live, live, idle, StateRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.session != 0 {
				if err := os.Mkdir(filepath.Join(dir, task.MetaDir), 0o755); err != nil {
					t.Fatal(err)
				}
				sessiontest.Put(t, dir, "s1", session.RoleCoordinator, tc.session)
				if err := session.Update(dir, "s1", func(r *session.Record, _ bool) (bool, error) { tc.change(r); return true, nil }); err != nil {
					t.Fatal(err)
				}
			}
			evs := []events.Event{runEvent(t, now, events.RunStarted, events.RunStartedData{Role: "reviewer", RunAs: tc.runAs, Out: filepath.Join(dir, "notes", "r.md"), PID: tc.pid})}
			want := RunStatus{Out: "notes/r.md", Role: "reviewer", State: tc.want, At: now}
			if tc.runAs == "subagent" {
				want.RunAs = "subagent"
			}
			if runs, warnings := Runs(dir, evs); len(warnings) > 0 || !reflect.DeepEqual(runs, []RunStatus{want}) {
				t.Errorf("got %+v, warnings %q; want %+v", runs, warnings, want)
			}
		})
	}
}

// How a run ran and its warnings are those of the last run for the file.
func TestRunsRunAsAndWarnings(t *testing.T) {
	testutil.Env(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	ago := func(min int) time.Time { return now.Add(-time.Duration(min) * time.Minute) }
	live, _ := testutil.Sleeper(t)
	const out = "/t1/notes/r.md"
	started := func(at time.Time, runAs string) events.Event {
		return runEvent(t, at, events.RunStarted, events.RunStartedData{Role: "reviewer", RunAs: runAs, Out: out, PID: live})
	}
	finished := func(at time.Time) events.Event {
		return runEvent(t, at, events.RunFinished, events.RunFinishedData{Out: out})
	}
	failed := runEvent(t, ago(1), events.RunFailed, events.RunFailedData{Out: out, Reason: "llama isn't running"})
	record := func(at time.Time, runAs string) *Record {
		return &Record{Role: "reviewer", RunAs: runAs, Out: out, Finished: at, Warnings: []string{"w"}}
	}
	for _, tc := range []struct {
		name  string
		evs   []events.Event
		rec   *Record
		state string
		runAs string
		warns bool
	}{
		{"finished", []events.Event{started(ago(9), "subagent"), finished(ago(5))}, record(ago(5), "subagent"), StateFinished, "subagent", true},
		{"finished as a process", []events.Event{started(ago(9), "process"), finished(ago(5))}, record(ago(5), ""), StateFinished, "", true},
		{"without a record", []events.Event{started(ago(9), "subagent"), finished(ago(5))}, nil, StateFinished, "subagent", false},
		{"only a record", nil, record(ago(5), "subagent"), StateFinished, "subagent", true},
		{"begun again", []events.Event{started(ago(9), "subagent"), finished(ago(5)), started(now, "subagent")}, record(ago(5), "subagent"), StateRunning, "subagent", false},
		{"a subagent right after a process", []events.Event{started(ago(9), "process"), finished(now), started(now, "subagent")}, record(now, ""), StateRunning, "subagent", false},
		{"a process after a subagent", []events.Event{started(ago(9), "subagent"), finished(ago(5)), started(now, "process")}, record(ago(5), "subagent"), StateRunning, "", false},
		{"an earlier run's record", []events.Event{started(ago(9), ""), finished(ago(8)), started(ago(7), "subagent"), finished(ago(5))}, record(ago(8), ""), StateFinished, "subagent", false},
		{"a process that failed before it started", []events.Event{started(ago(9), "subagent"), failed}, nil, StateFailed, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.rec != nil {
				saveRecord(t, dir, *tc.rec)
			}
			runs, warnings := Runs(dir, tc.evs)
			if len(runs) != 1 || len(warnings) > 0 {
				t.Fatalf("runs %+v, warnings %q", runs, warnings)
			}
			if r := runs[0]; r.State != tc.state || r.RunAs != tc.runAs || tc.warns != reflect.DeepEqual(r.Warnings, []string{"w"}) || !tc.warns && r.Warnings != nil {
				t.Errorf("got %+v, want %s, run as %q, warnings: %v", r, tc.state, tc.runAs, tc.warns)
			}
		})
	}
}

func TestRunsSeveral(t *testing.T) {
	testutil.Env(t)
	root := t.TempDir()
	dir, link := filepath.Join(root, "t1"), filepath.Join(root, "link")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	fin := func(min int, out string) events.Event {
		return runEvent(t, at.Add(time.Duration(min)*time.Minute), events.RunFinished, events.RunFinishedData{Out: out})
	}
	evs := []events.Event{
		fin(1, filepath.Join(dir, "notes", "a.md")),
		fin(2, "/elsewhere/notes/moved.md"),
		runEvent(t, at, events.TurnEnded, nil),
		runEvent(t, at, events.RunFinished, map[string]bool{"truncated": true}),
		fin(3, filepath.Join(link, "notes", "b.md")),
	}
	saveRecord(t, dir, Record{Role: "reviewer", Out: filepath.Join(dir, "notes", "old.md"), Finished: at})
	write(t, filepath.Join(runsDir(dir), "bad.md.toml"), "not toml [")
	write(t, filepath.Join(runsDir(dir), "empty.md.toml"), "")
	write(t, filepath.Join(runsDir(dir), "a.md.log"), "noise")

	runs, warnings := Runs(dir, evs)
	var got []string
	for _, r := range runs {
		got = append(got, r.Out)
	}
	if want := "notes/b.md /elsewhere/notes/moved.md notes/a.md notes/old.md"; strings.Join(got, " ") != want {
		t.Errorf("runs %q, want %s", got, want)
	}
	if len(warnings) != 2 || !strings.HasPrefix(warnings[0], "run record bad.md.toml: ") || !strings.HasPrefix(warnings[1], "run record empty.md.toml: ") {
		t.Errorf("warnings %q", warnings)
	}

	b, err := json.Marshal(runs[3])
	if want := `{"out":"notes/old.md","role":"reviewer","state":"finished","findings":null,"at":"2026-12-20T18:00:00Z"}`; err != nil || string(b) != want {
		t.Errorf("JSON %s, %v; want %s", b, err, want)
	}
	if runs, warnings := Runs(t.TempDir(), nil); runs == nil || len(runs) > 0 || len(warnings) > 0 {
		t.Errorf("no runs: %#v, warnings %q", runs, warnings)
	}
}

func TestRunsAfterRun(t *testing.T) {
	f := newFixture(t, "")
	check := func(want string) {
		t.Helper()
		runs, warnings := Runs(f.taskDir, f.runEvents())
		if len(runs) != 1 || len(warnings) > 0 {
			t.Fatalf("runs %+v, warnings %q", runs, warnings)
		}
		r := runs[0]
		if got := fmt.Sprintln(r.Out, r.Role, r.State, r.Findings, r.Reason); got != want+"\n" {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	f.mustRun(`{"response":"## Summary\n- Findings: 1 high, 2 medium, 0 low\n","session_id":"s-1"}`, false)
	check("notes/review.md reviewer finished &{1 2 0} ")
	f.mustRun(`{"exit_code":3,"response":"no","session_id":"s-1"}`, false)
	check("notes/review.md reviewer failed <nil> exit status 3: no")
}
