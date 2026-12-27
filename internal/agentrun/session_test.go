package agentrun

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/fakeagent"
)

// given is a harness that takes its session ID from mh and prints only text.
const given = `[harnesses.given.headless]
argv = ["{mh}", "internal", "fake-agent", "--session", "{session}"]
prompt_via = "stdin"
session = "given"
output.format = "text"
`

var uuid4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestGivenSession(t *testing.T) {
	f := newFixture(t, given)
	f.set("roles.reviewer.harness=given")
	args := filepath.Join(f.root, "args.txt")
	t.Setenv(fakeagent.EnvArgs, args)
	// run returns the session, after checking that it's the same everywhere.
	run := func(script string, resume bool, failure string) string {
		t.Helper()
		o := f.mustRun(script, resume)
		if o.Failure != failure || !uuid4.MatchString(o.Session) {
			t.Fatalf("outcome %+v, want failure %q", o, failure)
		}
		if got := read(t, args); got != "--session "+o.Session+"\n" {
			t.Errorf("arguments %q, session %s", got, o.Session)
		}
		if got := read(t, f.paths().Session); got != o.Session+"\n" {
			t.Errorf("session file %q, session %s", got, o.Session)
		}
		if r := readRecord(t, f.paths().Record); r.Session != o.Session {
			t.Errorf("record %+v, session %s", r, o.Session)
		}
		evs := f.runEvents()
		if d := string(evs[len(evs)-1].Data); !strings.Contains(d, `"session":"`+o.Session+`"`) {
			t.Errorf("last event %s, session %s", d, o.Session)
		}
		return o.Session
	}

	if _, err := f.run("{}", true); err == nil || !strings.Contains(err.Error(), "no saved session for review.md") {
		t.Errorf("resume without a session: %v", err)
	}

	const ok = `{"stdout":"## Summary\n- Findings: none\n","commands":["cat .mh/runs/review.md.session"]}`
	first := run(ok, false, "")
	if got := read(t, f.paths().Log); got != first+"\n" {
		t.Errorf("session file during the run: %q, want %s", got, first)
	}
	if got := run(ok, true, ""); got != first {
		t.Errorf("resumed %s, want %s", got, first)
	}
	second := run(ok, false, "")
	if second == first {
		t.Error("a second fresh run got the same session")
	}

	failed := run(`{"stdout":"","exit_code":3}`, false, "exit status 3")
	if failed == second {
		t.Error("the failed run got the session of the one before")
	}
	if got := run(ok, true, ""); got != failed {
		t.Errorf("resumed %s after a failure, want %s", got, failed)
	}
	f.set("roles.reviewer.harness=given;roles.reviewer.timeout=1s")
	timedOut := run(`{"delay":"60s"}`, false, "timed out after 1s")
	f.set("roles.reviewer.harness=given")
	if got := run(ok, true, ""); got != timedOut {
		t.Errorf("resumed %s after a timeout, want %s", got, timedOut)
	}
}

func TestGivenSessionStartFailure(t *testing.T) {
	f := newFixture(t, given)
	f.set("roles.reviewer.harness=given")
	saved := f.mustRun("{}", false).Session

	f.set(`roles.reviewer.harness=given;harnesses.given.headless.argv=["/nonexistent/harness", "{session}"]`)
	start := func(resume bool) {
		t.Helper()
		if o := f.mustRun("{}", resume); !strings.HasPrefix(o.Failure, "starting /nonexistent/harness") || o.Session != "" {
			t.Fatalf("outcome %+v", o)
		}
	}
	start(true)
	if got := read(t, f.paths().Session); got != saved+"\n" {
		t.Errorf("session file %q after a resume that didn't start, want %s", got, saved)
	}
	start(false)
	if _, err := os.Stat(f.paths().Session); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a fresh run that didn't start left a session: %v", err)
	}
}
