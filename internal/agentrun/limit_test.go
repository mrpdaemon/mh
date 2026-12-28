package agentrun

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/harness/headless"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestUsageLimit runs the built-in agy adapter with a stub agy that prints the headless package's fixtures.
func TestUsageLimit(t *testing.T) {
	const quota = "exit status 3: Individual quota reached. Please upgrade your subscription to increase your limits."
	for _, tc := range []struct {
		fixture, failure string
		in               time.Duration
		line             string // of the failure report, a regular expression
		limit            bool
	}{
		{"agy-limit-refused", quota + " Resets in 36m46s.", 36*time.Minute + 46*time.Second,
			`limit: out of agy usage until ([A-Z][a-z]{2} \d+ )?\d\d:\d\d \(in 37m\)`, true},
		{"agy-limit-no-reset", quota, 0, `limit: out of agy usage, reset time unknown`, true},
		{"agy-error-other", "exit status 3: The model no-such-model isn't available.", 0, "", false},
	} {
		for _, req := range []Request{
			{Role: "reviewer", Out: "notes/r.md"},
			{Role: "builder", Out: "notes/r.md", Worktree: "app"},
		} {
			t.Run(tc.fixture+" "+req.Role, func(t *testing.T) {
				f := newFixture(t, "")
				f.set("roles." + req.Role + ".harness=agy;roles." + req.Role + ".model=m1")
				testutil.StubAgent(t, "agy")
				stdout, err := filepath.Abs(filepath.Join("..", "harness", "headless", "testdata", tc.fixture+".json"))
				if err != nil {
					t.Fatal(err)
				}
				t.Setenv("STUB_RESULT", stdout)
				t.Setenv("STUB_EXIT", "3")
				start := time.Now()
				o := f.mustRunRole(req, "{}")
				end := time.Now()

				if o.Failure != tc.failure || o.Harness != "agy" || (o.Limit != nil) != tc.limit {
					t.Fatalf("outcome %+v", o)
				}
				if tc.limit {
					reset := o.Limit.Reset
					if tc.in == 0 && !reset.IsZero() || tc.in > 0 && (reset.Before(start.Add(tc.in).Truncate(time.Second)) || reset.After(end.Add(tc.in))) {
						t.Errorf("reset %s, want %s after the end of the run", reset, tc.in)
					}
				}

				failed := "REVIEW FAILED: "
				if req.Role == "builder" {
					failed = "RUN FAILED (builder): "
				}
				report := printed(o)
				want := "^" + regexp.QuoteMeta(failed+tc.failure) + "\n"
				if tc.limit {
					want += tc.line + "\n"
				}
				if !regexp.MustCompile(want+"session: ").MatchString(report) || strings.Count(report, "limit: ") > 0 != tc.limit {
					t.Errorf("report:\n%s", report)
				}

				record := StatePaths(f.taskDir, o.Out).Record
				if r := readRecord(t, record); r.Harness != "agy" || r.Model != "m1" || !reflect.DeepEqual(r.Limit, o.Limit) {
					t.Errorf("record %+v, limit %+v", r, r.Limit)
				}
				text := read(t, record)
				if strings.Contains(text, "[limit]\n") != tc.limit || strings.Contains(text, "reset = ") != (tc.in > 0) {
					t.Errorf("record:\n%s", text)
				}

				evs := f.runEvents()
				if len(evs) != 2 || evs[1].Type != events.RunFailed {
					t.Fatalf("events %+v", evs)
				}
				if d := decode[events.RunFailedData](t, evs[1]); d.Harness != "agy" || d.Model != "m1" || !reflect.DeepEqual(d.Limit, o.Limit) {
					t.Errorf("run.failed %s", evs[1].Data)
				}
				if strings.Contains(string(evs[1].Data), `"limit"`) != tc.limit {
					t.Errorf("run.failed %s", evs[1].Data)
				}

				check := func(from string, evs []events.Event) {
					t.Helper()
					runs, warnings := Runs(f.taskDir, evs)
					if len(runs) != 1 || len(warnings) > 0 {
						t.Fatalf("from the %s: runs %+v, warnings %q", from, runs, warnings)
					}
					if r := runs[0]; r.State != StateFailed || r.Harness != "agy" || r.Model != "m1" || !reflect.DeepEqual(r.Limit, o.Limit) {
						t.Errorf("from the %s: %+v", from, r)
					}
				}
				check("record", nil)
				if err := os.Remove(record); err != nil {
					t.Fatal(err)
				}
				check("events", evs[1:])
			})
		}
	}
}

func TestUsageLimitOfResult(t *testing.T) {
	reset := time.Date(2026, 1, 15, 23, 9, 46, 0, time.UTC)
	limited := &headless.Result{ExitCode: 3, Limit: &headless.Limit{Reset: reset}}
	for _, tc := range []struct {
		name, failure string
		res           *headless.Result
		want          *events.Limit
	}{
		{"limit", "exit status 3", limited, &events.Limit{Reset: reset}},
		{"no limit", "exit status 3", &headless.Result{ExitCode: 3}, nil},
		{"cancelled as the harness ended", headless.Cancelled, limited, nil},
		{"never started", "no such file", nil, nil},
	} {
		if got := usageLimit(tc.failure, tc.res); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestLimitText(t *testing.T) {
	at := func(day, hour, minute, sec int) time.Time {
		return time.Date(2026, 1, day, hour, minute, sec, 0, time.Local)
	}
	now := at(15, 22, 32, 14)
	for _, tc := range []struct {
		reset       time.Time
		until, text string
	}{
		{at(15, 23, 9, 0), "until 23:09", "out of agy usage until 23:09 (in 37m)"},
		{at(15, 23, 8, 1), "until 23:09", "out of agy usage until 23:09 (in 36m)"}, // never before the reset
		{at(15, 22, 32, 15), "until 22:33", "out of agy usage until 22:33 (in 1m)"},
		{at(15, 23, 59, 1), "until Jan 16 00:00", "out of agy usage until Jan 16 00:00 (in 1h27m)"},
		{at(16, 1, 9, 0), "until Jan 16 01:09", "out of agy usage until Jan 16 01:09 (in 2h37m)"},
		{at(15, 23, 9, 0).AddDate(1, 0, 0), "until Jan 15 23:09", "out of agy usage until Jan 15 23:09 (in 8760h37m)"},
		{now, "until 22:33", "out of agy usage until 22:33"},
		{time.Time{}, "", "out of agy usage, reset time unknown"},
	} {
		l := events.Limit{Reset: tc.reset}
		if !tc.reset.IsZero() {
			l.Reset = tc.reset.UTC()
		}
		if got := UntilReset(l, now.UTC()); got != tc.until {
			t.Errorf("%s: %q, want %q", tc.reset, got, tc.until)
		}
		if got := limitText("agy", l, now); got != tc.text {
			t.Errorf("%s: %q, want %q", tc.reset, got, tc.text)
		}
	}
}

// Only run.started and run.failed name the harness and the model.
func TestRunsHarness(t *testing.T) {
	testutil.Env(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "notes", "r.md")
	live, _ := testutil.Sleeper(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	ago := func(minutes int) time.Time { return now.Add(-time.Duration(minutes) * time.Minute) }
	started := func(at time.Time, harness, model string) events.Event {
		return runEvent(t, at, events.RunStarted, events.RunStartedData{Role: "reviewer", Harness: harness, Model: model, Out: out, PID: live})
	}
	waiting := runEvent(t, now, events.RunWaiting, events.RunWaitingData{Role: "reviewer", Out: out, Service: "llama", Reason: "place", PID: live})
	finished := runEvent(t, ago(1), events.RunFinished, events.RunFinishedData{Out: out})
	failed := runEvent(t, ago(1), events.RunFailed, events.RunFailedData{Harness: "agy", Out: out, Reason: "exit status 3", Limit: &events.Limit{}})
	oldFailed := runEvent(t, ago(1), events.RunFailed, map[string]string{"out": out, "reason": "exit status 3", "session": ""})
	record := &Record{Role: "reviewer", Harness: "agy", Model: "m1", Out: out, Finished: ago(1)}

	for _, tc := range []struct {
		name                  string
		evs                   []events.Event
		rec                   *Record
		state, harness, model string
		limit                 bool
	}{
		{"finished", []events.Event{started(ago(5), "agy", "m1"), finished}, nil, StateFinished, "agy", "m1", false},
		{"rerun in another harness", []events.Event{started(ago(9), "agy", "m1"), failed, started(now, "fake", "")}, record, StateRunning, "fake", "", false},
		{"waiting after another run", []events.Event{started(ago(5), "agy", "m1"), failed, waiting}, record, StateWaiting, "", "", false},
		{"failed without a model", []events.Event{started(ago(5), "fake", "m2"), failed}, nil, StateFailed, "agy", "", true},
		{"an older failure", []events.Event{started(ago(5), "agy", "m1"), oldFailed}, nil, StateFailed, "agy", "m1", false},
		{"an older failure without a start", []events.Event{oldFailed}, nil, StateFailed, "", "", false},
		{"from the record", []events.Event{finished}, record, StateFinished, "agy", "m1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.RemoveAll(runsDir(dir)); err != nil {
				t.Fatal(err)
			}
			if tc.rec != nil {
				saveRecord(t, dir, *tc.rec)
			}
			runs, warnings := Runs(dir, tc.evs)
			if len(runs) != 1 || len(warnings) > 0 {
				t.Fatalf("runs %+v, warnings %q", runs, warnings)
			}
			if r := runs[0]; r.State != tc.state || r.Harness != tc.harness || r.Model != tc.model || (r.Limit != nil) != tc.limit {
				t.Errorf("%+v", r)
			}
		})
	}
}

func TestLimitEnds(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 1, 15, 22, 0, 0, 0, time.UTC)
	minute := func(n int) time.Time { return base.Add(time.Duration(n) * time.Minute) }
	type run struct {
		out, harness, model string // without a harness, there's no run.started
		typ                 string
		reset               int // minutes after base, 0 if unknown, for a limit
	}
	const limit = "limit"
	var none time.Time
	// Run i ends i minutes after base. a.md is always the first, with a limit in m1.
	for _, tc := range []struct {
		name  string
		reset int
		later []run
		want  time.Time
	}{
		{"its reset", 60, nil, minute(60)},
		{"no reset time", 0, nil, none},
		{"a success", 60, []run{{"b.md", "agy", "m1", events.RunFinished, 0}}, minute(1)},
		{"a success, no reset time", 0, []run{{"b.md", "agy", "m1", events.RunFinished, 0}}, minute(1)},
		{"a success in another model", 60, []run{{"b.md", "agy", "", events.RunFinished, 0}}, minute(60)},
		{"a success in another harness", 60, []run{{"b.md", "pi", "m1", events.RunFinished, 0}}, minute(60)},
		{"a success in an unknown harness", 60, []run{{"b.md", "", "", events.RunFinished, 0}}, minute(60)},
		{"another failure", 60, []run{{"b.md", "agy", "m1", events.RunFailed, 0}}, minute(60)},
		{"a newer limit", 0, []run{{"b.md", "agy", "m1", limit, 50}}, minute(50)},
		{"a newer limit without a reset time", 60, []run{{"b.md", "agy", "m1", limit, 0}}, minute(60)},
		{"a newer limit in another model", 0, []run{{"b.md", "agy", "m2", limit, 50}}, none},
		{"a newer limit in another harness", 0, []run{{"b.md", "pi", "m1", limit, 50}}, none},
		{"a success, then a failed rerun", 0, []run{{"b.md", "agy", "m1", events.RunFinished, 0}, {"b.md", "agy", "m1", events.RunFailed, 0}}, minute(1)},
		{"a newer limit, then a failed rerun", 0, []run{{"b.md", "agy", "m1", limit, 50}, {"b.md", "agy", "m1", events.RunFailed, 0}}, minute(50)},
		{"an older success of the same --out", 0, []run{{"a.md", "agy", "m1", events.RunFinished, 0}, {"a.md", "agy", "m1", limit, 0}}, none},
	} {
		var evs []events.Event
		add := func(at time.Time, typ string, data any) {
			t.Helper()
			ev, err := events.New("t1", typ, data)
			if err != nil {
				t.Fatal(err)
			}
			ev.TS = events.Time{Time: at}
			evs = append(evs, ev)
		}
		for i, r := range append([]run{{"a.md", "agy", "m1", limit, tc.reset}}, tc.later...) {
			out := filepath.Join(dir, "notes", r.out)
			if r.harness != "" {
				add(minute(i).Add(-time.Second), events.RunStarted, events.RunStartedData{Role: "reviewer", Harness: r.harness, Model: r.model, Out: out})
			}
			failed := events.RunFailedData{Harness: r.harness, Model: r.model, Out: out, Reason: "exit status 3"}
			switch r.typ {
			case events.RunFinished:
				add(minute(i), r.typ, events.RunFinishedData{Out: out})
				continue
			case limit:
				failed.Limit = &events.Limit{}
				if r.reset > 0 {
					failed.Limit.Reset = minute(r.reset)
				}
			}
			add(minute(i), events.RunFailed, failed)
		}
		runs, warnings := Runs(dir, evs)
		if len(warnings) > 0 {
			t.Fatalf("%s: warnings %q", tc.name, warnings)
		}
		for _, r := range runs {
			if r.Out == "notes/a.md" && (r.Limit == nil || !r.LimitEnds.Equal(tc.want)) {
				t.Errorf("%s: %+v ends %v, want %v", tc.name, r.Limit, r.LimitEnds, tc.want)
			}
		}
	}
}

// A subagent without a model has the coordinator's, not the default that a process gets.
func TestSubagentReviewAndLimit(t *testing.T) {
	for _, tc := range []struct {
		model, recorded string
		ends            bool
	}{
		{"", "inherit", false},
		{"opus", "opus", true},
	} {
		f := newSubagentFixture(t)
		f.set(asSubagent + ";roles.reviewer.model=" + tc.model)
		failed := runEvent(t, time.Now().Add(-time.Minute), events.RunFailed, events.RunFailedData{
			Harness: "claude-code", Model: tc.model, Out: filepath.Join(f.taskDir, "notes", "explore.md"), Reason: "exit status 1", Limit: &events.Limit{}})
		f.mustBegin()
		f.mustFinish("## Summary\n- Findings: 0 high, 0 medium, 0 low\n")
		runs, warnings := Runs(f.taskDir, append([]events.Event{failed}, f.runEvents()...))
		if len(runs) != 2 || len(warnings) > 0 {
			t.Fatalf("runs %+v, warnings %q", runs, warnings)
		}
		if r := runs[0]; r.Harness != "claude-code" || r.Model != tc.recorded || readRecord(t, f.paths().Record).Model != tc.recorded {
			t.Errorf("model %q: %+v", tc.model, r)
		}
		if ends := !runs[1].LimitEnds.IsZero(); ends != tc.ends {
			t.Errorf("model %q: the limit ends: %v, want %v", tc.model, ends, tc.ends)
		}
	}
}
