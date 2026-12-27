package agentrun

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/task"
)

// runEvents returns the events after the fixture's task.created and worktree.added.
func (f *fixture) runEvents() []events.Event {
	f.t.Helper()
	l, err := events.Read(f.taskDir, 2)
	if err != nil {
		f.t.Fatal(err)
	}
	if l.Malformed > 0 {
		f.t.Errorf("%d malformed lines", l.Malformed)
	}
	return l.Events
}

func decode[T any](t *testing.T, ev events.Event) T {
	t.Helper()
	var d T
	if err := json.Unmarshal(ev.Data, &d); err != nil {
		t.Fatalf("%s data %s: %v", ev.Type, ev.Data, err)
	}
	return d
}

func TestRunEvents(t *testing.T) {
	f := newFixture(t, "")
	resp := "## Summary\n- Findings: 1 high, 2 medium, 0 low\n\n## Findings\n### 1. [high] x\n"
	if o := f.mustRun(`{"response":`+jsonString(resp)+`,"session_id":"s-1"}`, false); o.Failure != "" || len(o.Warnings) > 0 {
		t.Fatalf("outcome %+v", o)
	}
	evs := f.runEvents()
	if len(evs) != 2 || evs[0].Type != events.RunStarted || evs[1].Type != events.RunFinished {
		t.Fatalf("events %+v", evs)
	}
	if evs[0].Task != "t1" || evs[0].Seq != 3 || evs[0].Session != "" {
		t.Errorf("envelope %+v", evs[0])
	}
	started := decode[events.RunStartedData](t, evs[0])
	want := events.RunStartedData{Role: "reviewer", RunAs: "process", Harness: "fake", Model: f.l.Config.ResolveModel(f.l.Config.Roles.Reviewer.Model),
		Brief: filepath.Join(f.taskDir, "notes", "brief.md"), Out: f.out(), PID: os.Getpid()}
	if started != want {
		t.Errorf("run.started %+v, want %+v", started, want)
	}
	fin := decode[events.RunFinishedData](t, evs[1])
	if fin.Out != f.out() || fin.Session != "s-1" || fin.DurationS < 0 || fin.Findings == nil ||
		*fin.Findings != (events.Findings{High: 1, Medium: 2}) || !strings.Contains(string(fin.Usage), "input_tokens") {
		t.Errorf("run.finished %s", evs[1].Data)
	}

	// Without a counts line, findings are left out.
	f.mustRun(`{"response":"## Summary\n- Findings: none\n","session_id":"s-2"}`, true)
	evs = f.runEvents()
	if len(evs) != 4 || evs[3].Type != events.RunFinished || strings.Contains(string(evs[3].Data), "findings") {
		t.Errorf("no counts: %+v", evs)
	}
	if d := decode[events.RunStartedData](t, evs[2]); !d.Resume {
		t.Errorf("resumed run.started %s", evs[2].Data)
	}
}

// A task.toml without a name logs under the folder's name.
func TestRunEventsUnnamedTask(t *testing.T) {
	f := newFixture(t, "")
	write(t, task.FilePath(f.taskDir), "schema = 1\n")
	f.mustRun(`{"response":"## Summary\n- ok\n"}`, false)
	evs := f.runEvents()
	if len(evs) != 2 || evs[0].Task != "t1" || evs[1].Task != "t1" {
		t.Errorf("events %+v", evs)
	}
}

func TestRunFailedEvent(t *testing.T) {
	f := newFixture(t, "")
	const failure = "exit status 3: You've hit your usage limit."
	o := f.mustRun(`{"exit_code":3,"response":"You've hit your usage limit.\nTry again later.","session_id":"s-x","stderr":"boom\n"}`, false)
	if o.Failure != failure {
		t.Fatalf("failure %q, want %q", o.Failure, failure)
	}
	evs := f.runEvents()
	if len(evs) != 2 || evs[0].Type != events.RunStarted || evs[1].Type != events.RunFailed {
		t.Fatalf("events %+v", evs)
	}
	d := decode[events.RunFailedData](t, evs[1])
	if d.Out != f.out() || d.Session != "s-x" || d.Reason != failure {
		t.Errorf("run.failed %s", evs[1].Data)
	}

	// A refused run logs nothing.
	if _, err := Run(context.Background(), f.l, Request{Role: "reviewer", Brief: "notes/nope.md", Out: "notes/r.md", Cwd: f.taskDir}); err == nil {
		t.Fatal("expected a refusal")
	}
	if evs := f.runEvents(); len(evs) != 2 {
		t.Errorf("a refused run logged %+v", evs[2:])
	}
}

func TestRunEventLogFailureWarns(t *testing.T) {
	f := newFixture(t, "")
	if err := os.Remove(filepath.Join(f.taskDir, task.MetaDir, events.LockName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(f.taskDir, task.MetaDir, events.LockName), 0o755); err != nil {
		t.Fatal(err)
	}
	o := f.mustRun(`{"response":"## Summary\n- ok\n","session_id":"s-1"}`, false)
	if o.Failure != "" || len(o.Warnings) != 2 || !strings.HasPrefix(o.Warnings[0], "couldn't log run.started: ") ||
		!strings.HasPrefix(o.Warnings[1], "couldn't log run.finished: ") {
		t.Errorf("outcome %+v", o)
	}
	if r := readRecord(t, f.paths().Record); len(r.Warnings) != 2 {
		t.Errorf("record warnings %q", r.Warnings)
	}
}

func TestFindingCounts(t *testing.T) {
	for _, tc := range []struct {
		summary string
		want    *events.Findings
	}{
		{"## Summary\n- Findings: 3 high, 0 medium, 12 low\n- Verdict: x\n", &events.Findings{High: 3, Low: 12}},
		{"## Summary\n- Findings: 0 high, 0 medium, 0 low  \r\n", &events.Findings{}},
		{"## Summary\n- Findings: 1 high\n", nil},
		{"## Summary\n  - Findings: 1 high, 2 medium, 3 low\n", nil},
		{"", nil},
	} {
		got := findingCounts(tc.summary)
		if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
			t.Errorf("findingCounts(%q) = %+v, want %+v", tc.summary, got, tc.want)
		}
	}
}
