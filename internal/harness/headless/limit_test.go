package headless

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const quotaText = "Individual quota reached. Please upgrade your subscription to increase your limits."

// runStub runs an adapter whose command is a stub that prints a file and exits with code.
func runStub(t *testing.T, h *config.Headless, stdoutFile string, code int) (res *Result, start, end time.Time) {
	t.Helper()
	testutil.StubAgent(t, h.Argv[0])
	path, err := filepath.Abs(stdoutFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUB_RESULT", path)
	t.Setenv("STUB_EXIT", strconv.Itoa(code))
	start = time.Now()
	res, err = Run(context.Background(), h, Invocation{Prompt: "p"})
	if err != nil {
		t.Fatal(err)
	}
	return res, start, time.Now()
}

func checkReset(t *testing.T, name string, l *Limit, in time.Duration, start, end time.Time) {
	t.Helper()
	switch {
	case l == nil:
		t.Errorf("%s: no limit", name)
	case l.Reset.Before(start.Add(in).Truncate(time.Second)) || l.Reset.After(end.Add(in)):
		t.Errorf("%s: reset %s, want %s after the end of the run at %s", name, l.Reset, in, end)
	case l.Reset.Location() != time.UTC || l.Reset.Nanosecond() != 0:
		t.Errorf("%s: reset %s isn't in UTC and whole seconds", name, l.Reset)
	}
}

func TestAgyLimit(t *testing.T) {
	agy := builtins(t)["agy"]
	var runs map[string]struct {
		ExitCode int `toml:"exit_code"`
	}
	if _, err := toml.DecodeFile("testdata/agy-runs.toml", &runs); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		limit  bool
		in     time.Duration // 0 if the reset time is unknown
		reason string
	}{
		{"agy-limit-refused", true, 36*time.Minute + 46*time.Second, quotaText + " Resets in 36m46s."},
		{"agy-limit-cut-off", true, 2*time.Hour + 14*time.Minute + 9*time.Second, quotaText + " Resets in 2h14m9s."},
		{"agy-limit-no-reset", true, 0, quotaText},
		{"agy-error-other", false, 0, "The model no-such-model isn't available."},
		{"agy-overload", false, 0, "Error 429 (RESOURCE_EXHAUSTED): the model is overloaded. Please try again later."},
	} {
		run, ok := runs[tc.name]
		if !ok {
			t.Fatalf("%s isn't in agy-runs.toml", tc.name)
		}
		res, start, end := runStub(t, agy, "testdata/"+tc.name+".json", run.ExitCode)
		if got, want := res.Failure(), "exit status 3: "+tc.reason; got != want {
			t.Errorf("%s: failure %q, want %q", tc.name, got, want)
		}
		if res.Output == nil || res.Output.Session == "" {
			t.Errorf("%s: no session in %+v", tc.name, res.Output)
		}
		switch {
		case !tc.limit:
			if res.Limit != nil {
				t.Errorf("%s: limit %+v", tc.name, res.Limit)
			}
		case tc.in > 0:
			checkReset(t, tc.name, res.Limit, tc.in, start, end)
		case res.Limit == nil || !res.Limit.Reset.IsZero():
			t.Errorf("%s: limit %+v, want one without a reset time", tc.name, res.Limit)
		}
	}
}

// Only the adapter's own error field in a failed run counts.
func TestNoLimit(t *testing.T) {
	adapters := builtins(t)
	bare := *adapters["agy"]
	bare.Output.Limit = config.Limit{}
	const quota = quotaText + " Resets in 36m46s."
	for _, tc := range []struct {
		name   string
		h      *config.Headless
		stdout string
		code   int
		reason string
	}{
		{"claude-code", adapters["claude-code"], `{"subtype":"success","result":"` + quota + `","error":"` + quota + `"}`, 3, "exit status 3: " + quota},
		{"no limit table", &bare, `{"status":"ERROR","response":"","error":"` + quota + `"}`, 3, "exit status 3: " + quota},
		{"quoted in the response", adapters["agy"], `{"status":"ERROR","response":"` + quota + `","error":"Lost the connection."}`, 3, "exit status 3: Lost the connection."},
		{"response without an error", adapters["agy"], `{"status":"ERROR","response":"` + quota + `"}`, 3, "exit status 3: " + quota},
		{"not JSON", adapters["agy"], quota, 3, "exit status 3"},
		{"success", adapters["agy"], `{"status":"SUCCESS","response":"Fine.","error":"` + quota + `"}`, 0, ""},
	} {
		path := filepath.Join(t.TempDir(), "stdout")
		if err := os.WriteFile(path, []byte(tc.stdout), 0o644); err != nil {
			t.Fatal(err)
		}
		res, _, _ := runStub(t, tc.h, path, tc.code)
		if res.Limit != nil || res.Failure() != tc.reason {
			t.Errorf("%s: limit %+v, failure %q, want %q", tc.name, res.Limit, res.Failure(), tc.reason)
		}
	}
}

func TestLimitByEnding(t *testing.T) {
	testutil.Env(t)
	limit := config.Limit{Match: "quota reached", ResetIn: `in ([0-9a-z]+)`}
	jsonOut := config.Output{Format: "json", Response: []string{"response"}, Error: []string{"error"},
		Status: "status", Success: []string{"ok"}, Limit: limit}
	textOut := config.Output{Format: "text", Limit: limit}
	const failed = `echo '{"status":"error","error":"quota reached, resets in 1h"}'`
	for _, tc := range []struct {
		name, script string
		out          config.Output
		timeout      time.Duration
		cancel       bool
		reason       string
		limit        bool
	}{
		{"status", failed, jsonOut, 0, false, `status "error"`, true},
		{"timeout", failed + "; sleep 60", jsonOut, 500 * time.Millisecond, false, "timed out after 500ms", false},
		{"cancelled", failed + "; sleep 60", jsonOut, 0, true, "cancelled", false},
		{"text", "echo Working.; echo quota reached, resets in 1h; exit 1", textOut, 0, false, "exit status 1", true},
		{"text success", "echo quota reached, resets in 1h", textOut, 0, false, "", false},
		{"stderr", "echo quota reached, resets in 1h >&2; exit 1", textOut, 0, false, "exit status 1", false},
	} {
		ctx, stop := context.WithCancel(context.Background())
		if tc.cancel {
			time.AfterFunc(500*time.Millisecond, stop)
		}
		h := &config.Headless{Argv: []string{"sh", "-c", tc.script}, PromptVia: ViaStdin, Output: tc.out}
		start := time.Now()
		res, err := Run(ctx, h, Invocation{Timeout: tc.timeout, KillGrace: time.Second})
		stop()
		if err != nil {
			t.Fatal(err)
		}
		if res.Failure() != tc.reason {
			t.Errorf("%s: failure %q, want %q", tc.name, res.Failure(), tc.reason)
		}
		if tc.limit {
			checkReset(t, tc.name, res.Limit, time.Hour, start, time.Now())
		} else if res.Limit != nil {
			t.Errorf("%s: limit %+v", tc.name, res.Limit)
		}
	}
}

func TestLimitReset(t *testing.T) {
	agy := builtins(t)["agy"].Output.Limit
	anything := config.Limit{Match: "quota", ResetIn: `in (.*)`}
	ended := time.Date(2026, 1, 2, 3, 4, 5, 999, time.FixedZone("", 3600))
	for _, tc := range []struct {
		limit config.Limit
		in    string
		want  time.Duration // negative if unknown
	}{
		{agy, "1d2h3m4s.", 26*time.Hour + 3*time.Minute + 4*time.Second},
		{agy, "1.5d.", 36 * time.Hour},
		{agy, "0.5h", 30 * time.Minute},
		{agy, "59.7s", 59 * time.Second},
		{agy, "0s", 0},
		{agy, "1.2.3h", -1},
		{agy, "500ms", -1},
		{agy, "999999999d", -1},
		{agy, "a while", -1},
		{anything, "", -1},
		{anything, "5", -1},
		{anything, "h", -1},
		{anything, "-5m", -1},
		{anything, "nanm", -1},
		{anything, "2h tomorrow", -1},
		{config.Limit{Match: "quota"}, "5m", -1},
	} {
		l := parseLimit(tc.limit, &Output{Error: quotaText + " Resets in " + tc.in}, ended)
		if l == nil {
			t.Errorf("%q: no limit", tc.in)
			continue
		}
		var want time.Time
		if tc.want >= 0 {
			want = time.Date(2026, 1, 2, 2, 4, 5, 0, time.UTC).Add(tc.want)
		}
		if l.Reset != want {
			t.Errorf("%q: reset %s, want %s", tc.in, l.Reset, want)
		}
	}
}
