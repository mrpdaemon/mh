package agentrun

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// The session IDs in testdata, which holds recorded `claude -p` results with
// IDs, costs and dates replaced, and reviews written for the tests.
const (
	claudeSession       = "11111111-1111-4111-8111-111111111111"
	claudeFailedSession = "22222222-2222-4222-8222-222222222222"
)

// claudeFixture is a fixture whose reviewer is the built-in claude-code adapter, run by a stub claude.
type claudeFixture struct {
	*fixture
	log string
}

func newClaudeFixture(t *testing.T) *claudeFixture {
	t.Helper()
	f := &claudeFixture{fixture: newFixture(t, "")}
	f.log = testutil.StubClaude(t)
	f.set("roles.reviewer.harness=" + config.HarnessClaudeCode + ";roles.reviewer.model=opus")
	return f
}

// review runs the reviewer with claude printing a testdata file, and returns
// claude's logged arguments and stdin.
func (f *claudeFixture) review(result string, resume bool) (o *Outcome, args, stdin string) {
	f.t.Helper()
	path, err := filepath.Abs(filepath.Join("testdata", result))
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Setenv("STUB_RESULT", path)
	if err := os.WriteFile(f.log, nil, 0o644); err != nil {
		f.t.Fatal(err)
	}
	o, err = Run(context.Background(), f.l, Request{
		Role: "reviewer", Brief: "notes/brief.md", Out: "notes/review.md", Resume: resume, Cwd: f.taskDir, Version: "1.2.3-test",
	})
	if err != nil {
		f.t.Fatal(err)
	}
	args, rest, _ := strings.Cut(read(f.t, f.log), "\n")
	if !strings.HasPrefix(rest, "PWD "+f.taskDir+"\n") {
		f.t.Errorf("claude ran elsewhere: %q", rest)
	}
	return o, args, read(f.t, f.log+".stdin")
}

const claudeFlags = " [--tools] [Bash,Read,Grep,Glob] [--permission-mode] [dontAsk] [--allowedTools] [Bash,Read,Grep,Glob]" +
	` [--strict-mcp-config] [--settings] [{"autoMemoryEnabled":false,"verbose":false}]`

func TestClaudeReview(t *testing.T) {
	f := newClaudeFixture(t)
	testutil.SetSSHVars(t)
	t.Setenv("MH_ROLE", "coordinator")
	o, args, stdin := f.review("claude-success.json", false)
	if o.Failure != "" || len(o.Warnings) != 0 || o.Session != claudeSession {
		t.Fatalf("outcome %+v", o)
	}
	if want := "ARGS [-p] [--output-format] [json] [--model] [opus] [--effort] [high]" + claudeFlags; args != want {
		t.Errorf("argv:\n got %s\nwant %s", args, want)
	}
	if log := read(t, f.log); !strings.Contains(log, "\nENV reviewer ") {
		t.Errorf("MH_ROLE isn't the run's role:\n%s", log)
	}
	testutil.CheckSSHVars(t, "claude", read(t, f.log+".env"), true)
	if stdin != read(t, f.paths().Prompt) || !strings.HasPrefix(stdin, "<!-- mh role reviewer, mh 1.2.3-test -->") ||
		!strings.HasSuffix(stdin, "\n\nReview commit abc in app/.\n") {
		t.Errorf("prompt on stdin:\n%s", stdin)
	}
	want := "## Summary\n- Findings: 1 high, 0 medium, 0 low\n\n## Findings\n### 1. [high] The last item is skipped\nThe loop stops one short.\n"
	if got := read(t, f.out()); got != want {
		t.Errorf("findings %q", got)
	}
	if s := read(t, f.paths().Session); s != claudeSession+"\n" {
		t.Errorf("session file %q", s)
	}
	r := readRecord(t, f.paths().Record)
	if r.Harness != "claude-code" || r.Model != "opus" || r.Session != claudeSession || r.ExitCode != 0 || !strings.Contains(r.Usage, `"output_tokens":4`) {
		t.Errorf("record %+v", r)
	}
}

func TestClaudeResume(t *testing.T) {
	f := newClaudeFixture(t)
	f.review("claude-success.json", false)
	// A different saved ID shows that it's the one passed, and that the reported one replaces it.
	write(t, f.paths().Session, "earlier-session\n")
	write(t, filepath.Join(f.taskDir, "notes", "brief.md"), "Re-check fix def.\n")
	o, args, stdin := f.review("claude-resume.json", true)
	if o.Failure != "" || o.Session != claudeSession {
		t.Fatalf("outcome %+v", o)
	}
	if want := "ARGS [-p] [--output-format] [json] [--model] [opus] [--effort] [high] [--resume] [earlier-session]" + claudeFlags; args != want {
		t.Errorf("argv:\n got %s\nwant %s", args, want)
	}
	if !strings.HasPrefix(stdin, "## Follow-up review round\n\nRe-check fix def.\n") {
		t.Errorf("prompt on stdin:\n%s", stdin)
	}
	if got := read(t, f.out()); !strings.HasPrefix(got, "## Summary\n- Findings: 0 high") {
		t.Errorf("findings %q", got)
	}
	if s := read(t, f.paths().Session); s != claudeSession+"\n" {
		t.Errorf("session file %q", s)
	}
}

// An unknown model reports subtype "success" with is_error, so only the exit code shows the failure. The message is in the result.
func TestClaudeFailure(t *testing.T) {
	f := newClaudeFixture(t)
	write(t, f.out(), "old findings\n")
	t.Setenv("STUB_EXIT", "1")
	o, _, _ := f.review("claude-failure.json", false)
	const failure = "exit status 1: There's an issue with the selected model (no-such-model). It may not exist or you may not have access to it. Run --model to pick a different model."
	if o.Failure != failure || o.Session != claudeFailedSession {
		t.Fatalf("outcome %+v", o)
	}
	if got := read(t, f.out()); got != "old findings\n" {
		t.Errorf("--out changed to %q", got)
	}
	if r := readRecord(t, f.paths().Record); r.ExitCode != 1 || r.Failure != o.Failure {
		t.Errorf("record %+v", r)
	}
	var b bytes.Buffer
	PrintFailure(&b, o)
	if !strings.HasPrefix(b.String(), "REVIEW FAILED: "+failure+"\n") {
		t.Errorf("report:\n%s", b.String())
	}
}
