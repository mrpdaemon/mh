package hook

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
)

// other returns a fixture for a session in another process, launched by mh or
// started by hand.
func (f *fixture) other(launched bool) *fixture {
	f.t.Helper()
	o := *f
	o.h = startHarness(f.t)
	o.env = map[string]string{"MH_TASK_DIR": f.dir, "TMUX_PANE": "%14"}
	if launched {
		o.env["MH_ROLE"] = "coordinator"
	}
	return &o
}

// start sends a session-start for session id, a minute after the last call.
func (f *fixture) start(source, id string) string {
	f.t.Helper()
	f.now = f.now.Add(time.Minute)
	return f.run("session-start", f.payload("SessionStart-"+source, recordedID, id))
}

func (f *fixture) end(payload, id string) {
	f.t.Helper()
	f.quiet("session-end", f.payload(payload, recordedID, id))
}

func (f *fixture) wantRole(id, want string) {
	f.t.Helper()
	r, err := session.Load(f.dir, id)
	if err != nil {
		f.t.Fatal(err)
	}
	if r.Role != want {
		f.t.Errorf("%s has role %q, want %q", id, r.Role, want)
	}
}

// claims lists the sessions that logged session.claimed, in order.
func (f *fixture) claims() []string {
	f.t.Helper()
	l, err := events.Read(f.dir, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	var ids []string
	for _, ev := range l.Events {
		if ev.Type == events.SessionClaimed {
			ids = append(ids, ev.Session)
		}
	}
	return ids
}

func (f *fixture) wantClaims(want ...string) {
	f.t.Helper()
	if got := f.claims(); !slices.Equal(got, want) {
		f.t.Errorf("claimed by %q, want %q", got, want)
	}
}

func (f *fixture) claim(id string) {
	f.t.Helper()
	if holder, err := session.Claim(f.dir, "demo-fix-foo", id); err != nil || holder != nil {
		f.t.Fatalf("claim: %+v, %v", holder, err)
	}
}

func (f *fixture) wantNotice(out, event string) {
	f.t.Helper()
	want := fmt.Sprintf(`{"hookSpecificOutput":{"hookEventName":%q,"additionalContext":"Another coordinator is live for the mh task `+
		"`demo-fix-foo` (process %d, tmux pane %%12). ", event, f.h.pid)
	if !strings.HasPrefix(out, want) {
		f.t.Errorf("printed %q, want %q…", out, want)
	}
}

func TestSecondSessionIsExtra(t *testing.T) {
	for _, launched := range []bool{true, false} {
		t.Run(fmt.Sprintf("launched %v", launched), func(t *testing.T) {
			f := setup(t)
			if out := f.start("startup", "a"); out != "" {
				t.Errorf("the coordinator got %s", out)
			}
			b := f.other(launched)
			f.wantNotice(b.start("startup", "b"), "SessionStart")
			f.wantRole("a", "coordinator")
			b.wantRole("b", "extra")
			if out := b.start("compact", "b"); out == "" {
				t.Error("no notice after compact")
			}
			b.wantRole("b", "extra")

			// An extra session's turns end whatever the front matter says.
			b.progress(badFM)
			b.quiet("stop", b.payload("Stop", recordedID, "b"))
			f.wantClaims("a")
		})
	}
}

func TestExtraSessionWithMissedStart(t *testing.T) {
	f := setup(t)
	f.start("startup", "a")
	f.progress(badFM)
	b := f.other(true)
	b.quiet("stop", b.payload("Stop", recordedID, "b"))
	b.wantRole("b", "extra")
	c := f.other(true)
	c.quiet("notification", c.payload("Notification-permission-prompt", recordedID, "c"))
	c.wantRole("c", "extra")
	d := f.other(true)
	f.wantNotice(d.run("prompt-submit", d.payload("UserPromptSubmit", recordedID, "d")), "UserPromptSubmit")
	d.wantRole("d", "extra")
	f.wantClaims("a")
}

func TestClearKeepsRole(t *testing.T) {
	for _, launched := range []bool{true, false} {
		t.Run(fmt.Sprintf("launched %v", launched), func(t *testing.T) {
			f := setup(t)
			if !launched {
				f.env["MH_ROLE"] = ""
			}
			f.start("startup", "a")
			if !launched {
				f.wantRole("a", "")
				f.claim("a")
			}
			f.end("SessionEnd-clear", "a")
			f.start("clear", "b")
			f.wantRole("b", "coordinator")

			// Both hooks of a later /clear got lost.
			f.quiet("prompt-submit", f.payload("UserPromptSubmit", recordedID, "c"))
			f.wantRole("c", "coordinator")
			f.wantClaims("a", "b", "c")
		})
	}
}

// The role comes from the session the process ran last, which isn't the one
// that started last when an older conversation was resumed.
func TestClearAfterResume(t *testing.T) {
	f := setup(t)
	f.env["MH_ROLE"] = ""
	f.start("startup", "a")
	f.claim("a")
	f.end("SessionEnd-exit", "a")
	b := f.other(false)
	b.now = f.now
	b.start("startup", "b")
	b.wantRole("b", "")
	b.end("SessionEnd-clear", "b")
	b.start("resume", "a")
	b.wantRole("a", "coordinator")
	b.end("SessionEnd-clear", "a")
	b.start("clear", "c")
	b.wantRole("c", "coordinator")
	b.wantClaims("a", "a", "c")
}

func TestClearWithoutRole(t *testing.T) {
	f := setup(t)
	f.env["MH_ROLE"] = ""
	f.start("startup", "a")
	f.end("SessionEnd-clear", "a")
	if out := f.start("clear", "b"); out != "" {
		t.Errorf("printed %s", out)
	}
	f.wantRole("b", "")
	f.wantClaims()
}

func TestCompactKeepsRole(t *testing.T) {
	f := setup(t)
	f.env["MH_ROLE"] = ""
	f.start("startup", "a")
	f.claim("a")
	if out := f.start("compact", "a"); out != "" {
		t.Errorf("printed %s", out)
	}
	f.wantRole("a", "coordinator")

	// An extra session stays one, even when the coordinator has ended.
	b := f.other(true)
	b.start("startup", "b")
	f.end("SessionEnd-exit", "a")
	if out := b.start("compact", "b"); !strings.Contains(out, "has ended since") {
		t.Errorf("printed %q", out)
	}
	b.wantRole("b", "extra")
	b.wantClaims("a")

	b.end("SessionEnd-clear", "b")
	if out := b.start("clear", "c"); out != "" {
		t.Errorf("printed %s", out)
	}
	b.wantRole("c", "coordinator")
	b.wantClaims("a", "c")
}

func TestTwoCoordinatorsKeepRole(t *testing.T) {
	f := setup(t)
	f.start("startup", "a")
	b := f.other(true)
	b.start("startup", "b")
	err := session.Update(f.dir, "b", func(r *session.Record, _ bool) (bool, error) {
		r.Role = session.RoleCoordinator // as recorded by an older mh
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	b.start("compact", "b")
	f.wantRole("a", "coordinator")
	b.wantRole("b", "coordinator")
}

func TestDeadCoordinatorIsReplaced(t *testing.T) {
	f := setup(t)
	f.start("startup", "a")
	f.h.stop()
	b := f.other(true)
	if out := b.start("startup", "b"); out != "" {
		t.Errorf("printed %s", out)
	}
	b.wantRole("b", "coordinator")

	// Resuming the old one loses to it.
	c := f.other(true)
	if out := c.start("resume", "a"); !strings.Contains(out, "Another coordinator is live") {
		t.Errorf("printed %q", out)
	}
	c.wantRole("a", "extra")
	b.wantClaims("a", "b")
}

func TestConcurrentStarts(t *testing.T) {
	f := setup(t)
	const n = 6
	outs := make([]string, n)
	var wg sync.WaitGroup
	for i := range n {
		o := f.other(true)
		stdin := o.payload("SessionStart-startup", recordedID, fmt.Sprintf("s%d", i))
		wg.Go(func() { outs[i] = o.run("session-start", stdin) })
	}
	wg.Wait()
	ids := f.claims()
	if len(ids) != 1 {
		t.Fatalf("claimed by %q", ids)
	}
	for i, out := range outs {
		id, role := fmt.Sprintf("s%d", i), "extra"
		if id == ids[0] {
			role = "coordinator"
		}
		f.wantRole(id, role)
		if (out == "") != (role == "coordinator") {
			t.Errorf("%s, %s, got %q", id, role, out)
		}
	}
}

func TestFailedStartRollsBack(t *testing.T) {
	f := setup(t)
	f.log = "failed change"
	f.start("startup", "a")
	b := f.other(true)
	withPipeline(t, "session-start", func(r *run) error {
		_ = r.emit(events.WaitingCleared, nil)
		r.change(func(rec *session.Record) error {
			return errors.Join(r.start(rec, r.payload.Source), errors.New("failed change"))
		})
		return nil
	})
	if out := b.start("startup", "b"); out != "" {
		t.Errorf("a failed start printed %s", out)
	}

	f.end("SessionEnd-exit", "a")
	b.start("startup", "b") // now with a claim ahead of the emitted event
	l, err := events.Read(f.dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ev := range l.Events {
		got = append(got, ev.Type+" "+ev.Session)
	}
	want := []string{"session.started a", "session.claimed a", "waiting.cleared b", "session.ended a", "waiting.cleared b"}
	if !slices.Equal(got, want) {
		t.Errorf("events %q, want %q", got, want)
	}
}

// The harness process is unknown, so the role can only come from MH_ROLE.
func TestStartWithoutHarnessHolds(t *testing.T) {
	f := setup(t)
	f.log = procx.ErrGone.Error()
	f.h.stop()
	f.start("startup", "a")
	f.wantRole("a", "coordinator")
	b := f.other(true)
	if out := b.start("startup", "b"); !strings.Contains(out, "for the mh task `demo-fix-foo` (tmux pane %12).") {
		t.Errorf("printed %q", out)
	}
	b.wantRole("b", "extra")
}
