package agentrun

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// The session IDs in testdata, which holds recorded `fx ask --json` results with
// IDs, dates and paths replaced, tool calls cut, and reviews written for the tests.
const (
	fxSession       = "AAAAAAAAAAAA"
	fxFailedSession = "BBBBBBBBBBBB"
)

// fxFixture is a fixture whose reviewer and builder are the built-in fx adapter, run by a stub fx.
type fxFixture struct {
	*fixture
	log string
}

func newFxFixture(t *testing.T) *fxFixture {
	t.Helper()
	f := &fxFixture{fixture: newFixture(t, "")}
	f.log = testutil.StubAgent(t, "fx")
	f.set("roles.reviewer.harness=fx;roles.reviewer.model=any/model;roles.builder.harness=fx;roles.builder.model=")
	return f
}

// run runs a role with fx printing a result file, and returns fx's logged arguments and stdin.
func (f *fxFixture) run(req Request, result string) (o *Outcome, args, stdin string) {
	f.t.Helper()
	path, err := filepath.Abs(result)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Setenv("STUB_RESULT", path)
	write(f.t, f.log, "")
	req.Brief, req.Cwd, req.Version = "notes/brief.md", f.taskDir, "1.2.3-test"
	if o, err = Run(context.Background(), f.l, req); err != nil {
		f.t.Fatal(err)
	}
	args, rest, _ := strings.Cut(read(f.t, f.log), "\n")
	if !strings.HasPrefix(rest, "PWD "+f.taskDir+"\n") {
		f.t.Errorf("fx ran elsewhere: %q", rest)
	}
	return o, args, read(f.t, f.log+".stdin")
}

func (f *fxFixture) review(result string, resume bool) (o *Outcome, args, stdin string) {
	f.t.Helper()
	return f.run(Request{Role: "reviewer", Out: "notes/review.md", Resume: resume}, result)
}

const (
	fxReviewArgs = "ARGS [ask] [--json] [--no-color] [--auto] [--model] [any/model] [--effort] [high]"
	fxFindings   = "## Summary\n- Findings: 1 high, 0 medium, 0 low\n\n## Findings\n### 1. [high] The last item is skipped\n"
)

func TestFxReview(t *testing.T) {
	f := newFxFixture(t)
	o, args, stdin := f.review("testdata/fx-success.json", false)
	if o.Failure != "" || len(o.Warnings) != 0 || o.Session != fxSession {
		t.Fatalf("outcome %+v", o)
	}
	if args != fxReviewArgs {
		t.Errorf("argv:\n got %s\nwant %s", args, fxReviewArgs)
	}
	if log := read(t, f.log); !strings.Contains(log, "\nENV reviewer ") {
		t.Errorf("MH_ROLE isn't the run's role:\n%s", log)
	}
	if stdin != read(t, f.paths().Prompt) || !strings.HasPrefix(stdin, "<!-- mh role reviewer, mh 1.2.3-test -->") ||
		!strings.HasSuffix(stdin, "\n\nReview commit abc in app/.\n") {
		t.Errorf("prompt on stdin:\n%s", stdin)
	}
	// Without backticks, unlike output: this is final_output.
	if got := read(t, f.out()); got != fxFindings+"The loop in a.go stops one short.\n" {
		t.Errorf("findings %q", got)
	}
	if s := read(t, f.paths().Session); s != fxSession+"\n" {
		t.Errorf("session file %q", s)
	}
	r := readRecord(t, f.paths().Record)
	if r.Harness != "fx" || r.Model != "any/model" || r.Permissions != "auto" || r.Session != fxSession || r.ExitCode != 0 ||
		!strings.Contains(r.Usage, `"output_tokens":659`) {
		t.Errorf("record %+v", r)
	}
}

// derive writes a recorded result with some fields changed, and returns its path.
func (f *fxFixture) derive(recorded string, fields map[string]any) string {
	f.t.Helper()
	var result map[string]any
	if err := json.Unmarshal([]byte(read(f.t, recorded)), &result); err != nil {
		f.t.Fatal(err)
	}
	maps.Copy(result, fields)
	b, err := json.Marshal(result)
	if err != nil {
		f.t.Fatal(err)
	}
	path := filepath.Join(f.root, "result.json")
	write(f.t, path, string(b))
	return path
}

// Derived from the recorded success: a run without a completed final response.
func TestFxFallsBackToOutput(t *testing.T) {
	f := newFxFixture(t)
	path := f.derive("testdata/fx-success.json", map[string]any{"final_output": ""})
	o, _, _ := f.review(path, false)
	if got := read(t, f.out()); o.Failure != "" || got != fxFindings+"The loop in `a.go` stops one short.\n" {
		t.Errorf("%+v, findings %q", o, got)
	}
}

func TestFxResume(t *testing.T) {
	f := newFxFixture(t)
	f.review("testdata/fx-success.json", false)
	// A different saved ID shows that it's the one passed, and that the reported one replaces it.
	write(t, f.paths().Session, "earlier-session\n")
	write(t, filepath.Join(f.taskDir, "notes", "brief.md"), "Re-check fix def.\n")
	o, args, stdin := f.review("testdata/fx-resume.json", true)
	if o.Failure != "" || o.Session != fxSession {
		t.Fatalf("outcome %+v", o)
	}
	if want := fxReviewArgs + " [--resume] [earlier-session]"; args != want {
		t.Errorf("argv:\n got %s\nwant %s", args, want)
	}
	if !strings.HasPrefix(stdin, "## Follow-up review round\n\nRe-check fix def.\n") {
		t.Errorf("prompt on stdin:\n%s", stdin)
	}
	want := "## Summary\n- Findings: 0 high, 0 medium, 0 low\n\n## Findings\nNone. The fix in `a.go`:\n\n```go\nfor i := range items {\n```\n"
	if got := read(t, f.out()); got != want {
		t.Errorf("findings %q", got)
	}
	if s := read(t, f.paths().Session); s != fxSession+"\n" {
		t.Errorf("session file %q", s)
	}
}

// An error from the model provider is in output, and one from fx itself in error.
func TestFxFailure(t *testing.T) {
	for _, tc := range []struct {
		result, exit, failure, session string
		code                           int
	}{
		{"fx-failure.json", "1", "exit status 1: API request failed · HTTP 404 · model_not_found: Model 'no-such/model' not found", fxFailedSession, 1},
		{"fx-failure-effort.json", "2", "exit status 2: UnavailableReasoningEffort", "", 2},
	} {
		t.Run(tc.result, func(t *testing.T) {
			f := newFxFixture(t)
			write(t, f.out(), "old findings\n")
			t.Setenv("STUB_EXIT", tc.exit)
			o, _, _ := f.review(filepath.Join("testdata", tc.result), false)
			if o.Failure != tc.failure || o.Session != tc.session {
				t.Fatalf("outcome %+v", o)
			}
			if got := read(t, f.out()); got != "old findings\n" {
				t.Errorf("--out changed to %q", got)
			}
			if r := readRecord(t, f.paths().Record); r.ExitCode != tc.code || r.Failure != tc.failure {
				t.Errorf("record %+v", r)
			}
			var b bytes.Buffer
			PrintFailure(&b, o)
			if !strings.HasPrefix(b.String(), "REVIEW FAILED: "+tc.failure+"\n") {
				t.Errorf("report:\n%s", b.String())
			}
		})
	}
}

// Derived from the recorded failure, not recorded: a request that fails after the agent has
// said something. partial and recovery are only known from fx's docs, and the message is made up.
func TestFxFailureMidRun(t *testing.T) {
	for _, tc := range []struct {
		name     string
		recovery map[string]any
		failure  string
	}{
		{"message", map[string]any{"state": "failed", "cause": "rate_limited", "message": "Rate limited by the provider"}, "exit status 1: Rate limited by the provider"},
		{"no message", map[string]any{"state": "failed", "cause": "rate_limited"}, "exit status 1: rate_limited"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFxFixture(t)
			t.Setenv("STUB_EXIT", "1")
			path := f.derive("testdata/fx-failure.json", map[string]any{
				"output": "I'll read the commit first.\n\nThe loop in `a.go` looks wrong.", "final_output": "",
				"partial": true, "recovery": tc.recovery,
			})
			o, _, _ := f.review(path, false)
			if o.Failure != tc.failure || o.Session != fxFailedSession {
				t.Errorf("outcome %+v", o)
			}
			if r := readRecord(t, f.paths().Record); r.ExitCode != 1 || r.Failure != tc.failure {
				t.Errorf("record %+v", r)
			}
		})
	}
}

func TestFxBuilder(t *testing.T) {
	f := newFxFixture(t)
	req := Request{Role: "builder", Out: "notes/b.md", Worktree: "app"}
	o, args, _ := f.run(req, "testdata/fx-success.json")
	if want := "ARGS [ask] [--json] [--no-color] [--full-access]"; o.Failure != "" || args != want {
		t.Errorf("%+v, argv:\n got %s\nwant %s", o, args, want)
	}
	report := "I ran git log, but no tests.\n\n" + fxFindings + "The loop in a.go stops one short.\n"
	if got := read(t, filepath.Join(f.taskDir, "notes", "b.md")); got != report {
		t.Errorf("report %q", got)
	}

	t.Setenv("STUB_EXIT", "1")
	o, _, _ = f.run(req, "testdata/fx-failure.json")
	if got := printed(o); !strings.HasPrefix(got, "RUN FAILED (builder): exit status 1: API request failed") {
		t.Errorf("stderr:\n%s", got)
	}
}
