package agentrun

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// piReadOnly is what the adapter's read_only adds to argv.
const piReadOnly = " [--tools] [+grep,+find,+ls,-edit,-write]"

// piFixture is a fixture whose roles run in the built-in pi adapter, by a stub
// pi. testdata has what pi 1.12.0 printed with a fake model server, with the
// session ID replaced, and a follow-up review written for the tests.
type piFixture struct {
	*fixture
	log string
}

func newPiFixture(t *testing.T) *piFixture {
	t.Helper()
	f := &piFixture{fixture: newFixture(t, "")}
	f.log = testutil.StubAgent(t, "pi")
	f.set("roles.reviewer.harness=pi;roles.reviewer.model=local/m1;roles.builder.harness=pi;roles.builder.model=")
	return f
}

// run runs a role with pi printing the file stdout, and returns pi's logged arguments and stdin.
func (f *piFixture) run(req Request, stdout string) (o *Outcome, args, stdin string) {
	f.t.Helper()
	f.t.Setenv("STUB_RESULT", stdout)
	write(f.t, f.log, "")
	req.Brief, req.Cwd, req.Version = "notes/brief.md", f.taskDir, "1.2.3-test"
	o, err := Run(context.Background(), f.l, req)
	if err != nil {
		f.t.Fatal(err)
	}
	args, rest, _ := strings.Cut(read(f.t, f.log), "\n")
	if !strings.HasPrefix(rest, "PWD "+f.taskDir+"\n") {
		f.t.Errorf("pi ran elsewhere: %q", rest)
	}
	return o, args, read(f.t, f.log+".stdin")
}

func piReview(resume bool) Request {
	return Request{Role: "reviewer", Out: "notes/review.md", Resume: resume}
}

func testdata(t *testing.T, name string) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPiReview(t *testing.T) {
	f := newPiFixture(t)
	argv := func(session string) string {
		return "ARGS [-p] [--no-approve]" + piReadOnly + " [--model] [local/m1] [--thinking] [high] [--session-id] [" + session + "]"
	}
	o, args, stdin := f.run(piReview(false), testdata(t, "pi-success.txt"))
	if o.Failure != "" || len(o.Warnings) != 0 || !uuid4.MatchString(o.Session) {
		t.Fatalf("outcome %+v", o)
	}
	session := o.Session
	if args != argv(session) {
		t.Errorf("argv:\n got %s\nwant %s", args, argv(session))
	}
	if stdin != read(t, f.paths().Prompt) || !strings.HasPrefix(stdin, "<!-- mh role reviewer, mh 1.2.3-test -->") ||
		!strings.HasSuffix(stdin, "\n\nReview commit abc in app/.\n") {
		t.Errorf("prompt on stdin:\n%s", stdin)
	}
	want := "## Summary\n- Findings: 1 high, 0 medium, 0 low\n\n## Findings\n### 1. [high] The last item is skipped\nThe loop stops one short.\n"
	if got := read(t, f.out()); got != want {
		t.Errorf("findings %q", got)
	}
	if s := read(t, f.paths().Session); s != session+"\n" {
		t.Errorf("session file %q, want %s", s, session)
	}
	r := readRecord(t, f.paths().Record)
	if r.Harness != "pi" || r.Model != "local/m1" || r.Effort != "high" || r.Permissions != "full" || r.Session != session || r.ExitCode != 0 || r.Usage != "" {
		t.Errorf("record %+v", r)
	}

	write(t, filepath.Join(f.taskDir, "notes", "brief.md"), "Re-check fix def.\n")
	o, args, stdin = f.run(piReview(true), testdata(t, "pi-resume.txt"))
	if o.Failure != "" || o.Session != session {
		t.Fatalf("resumed: outcome %+v, want session %s", o, session)
	}
	if args != argv(session) {
		t.Errorf("resumed: argv:\n got %s\nwant %s", args, argv(session))
	}
	if !strings.HasPrefix(stdin, "## Follow-up review round\n\nRe-check fix def.\n") {
		t.Errorf("resumed: prompt on stdin:\n%s", stdin)
	}
	if got := read(t, f.out()); got != "## Summary\n- Findings: 0 high, 0 medium, 0 low\n" {
		t.Errorf("resumed: findings %q", got)
	}
}

// A builder keeps every tool, and without a model or effort pi uses its own.
func TestPiBuilder(t *testing.T) {
	f := newPiFixture(t)
	o, args, stdin := f.run(Request{Role: "builder", Out: "notes/report.md", Worktree: "app"}, testdata(t, "pi-success.txt"))
	if o.Failure != "" || len(o.Warnings) != 0 {
		t.Fatalf("outcome %+v", o)
	}
	if want := "ARGS [-p] [--no-approve] [--session-id] [" + o.Session + "]"; args != want {
		t.Errorf("argv:\n got %s\nwant %s", args, want)
	}
	if !strings.HasPrefix(stdin, "<!-- mh role builder, ") {
		t.Errorf("prompt on stdin:\n%s", stdin)
	}
	if got := read(t, filepath.Join(f.taskDir, "notes", "report.md")); !strings.HasPrefix(got, "Notes before the summary.\n") {
		t.Errorf("report %q", got)
	}
}

func TestPiFailure(t *testing.T) {
	f := newPiFixture(t)
	write(t, f.out(), "old findings\n")
	partial := filepath.Join(f.root, "partial.txt")
	write(t, partial, "## Summary\n- Find\n")
	for _, tc := range []struct {
		name, stdout, stderr, exit, failure string
	}{
		{"the server fails", os.DevNull, "pi-failure.stderr.txt", "1", "exit status 1"},
		{"a response cut off at the token limit", partial, "pi-cut-off.stderr.txt", "1", "exit status 1"},
		// As with a full context, when pi has nothing to compact.
		{"no response", os.DevNull, "", "0", "empty response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("STUB_EXIT", tc.exit)
			var logged string
			if tc.stderr != "" {
				path := testdata(t, tc.stderr)
				t.Setenv("STUB_STDERR", path)
				logged = read(t, path)
			}
			o, _, _ := f.run(piReview(false), tc.stdout)
			if o.Failure != tc.failure {
				t.Fatalf("outcome %+v, want failure %q", o, tc.failure)
			}
			if got := read(t, f.out()); got != "old findings\n" {
				t.Errorf("--out changed to %q", got)
			}
			if s := read(t, f.paths().Session); s != o.Session+"\n" {
				t.Errorf("session file %q, session %q", s, o.Session)
			}
			var b bytes.Buffer
			PrintFailure(&b, o)
			if got := b.String(); !strings.HasPrefix(got, "REVIEW FAILED: "+tc.failure+"\nsession: "+o.Session+"\n") {
				t.Errorf("report:\n%s", got)
			}
			for _, line := range strings.Split(strings.TrimSpace(logged), "\n") {
				if !strings.Contains(b.String(), line) {
					t.Errorf("the report lacks %q:\n%s", line, b.String())
				}
			}
		})
	}
}
