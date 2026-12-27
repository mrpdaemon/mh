package hook

import (
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
)

func rolesChanged(r *session.Record) { r.RolesChanged = true }

func (f *fixture) wantRolesChanged(want bool) {
	f.t.Helper()
	if got := f.record().RolesChanged; got != want {
		f.t.Errorf("roles_changed %v, want %v", got, want)
	}
}

func TestRolesChanged(t *testing.T) {
	f := setup(t)
	prompt, stop, continued := f.payload("UserPromptSubmit"), f.payload("Stop"), f.payload("Stop-hook-active")
	told := `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"` + session.RolesNotice + `"}}` + "\n"
	f.set(rolesChanged)
	if out := f.run("prompt-submit", prompt); out != told {
		t.Errorf("a prompt printed %s", out)
	}
	f.wantRolesChanged(false)
	f.quiet("stop", stop)
	f.quiet("prompt-submit", prompt)
	f.wantEvents(turnEnded)

	f.set(rolesChanged)
	if got := f.blockReason(); got != session.RolesNotice {
		t.Errorf("reason %q", got)
	}
	f.wantRolesChanged(false)
	if r := f.record(); !r.InTurn || r.Activity != session.Working {
		t.Errorf("a blocked turn's record: %+v", r)
	}
	f.wantEvents()
	f.quiet("stop", continued)
	f.wantEvents(turnEnded)

	// A turn that a hook continued can end, which leaves it to the next prompt.
	f.set(rolesChanged)
	f.quiet("stop", continued)
	f.wantRolesChanged(true)
	if out := f.run("prompt-submit", prompt); out != told {
		t.Errorf("the next prompt printed %s", out)
	}
	f.wantRolesChanged(false)
}

func TestRolesChangedNotCoordinator(t *testing.T) {
	for _, role := range []string{session.RoleExtra, ""} {
		f := setup(t)
		f.env["MH_ROLE"] = ""
		f.set(func(r *session.Record) { r.Role, r.RolesChanged = role, true })
		f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
		f.quiet("stop", f.payload("Stop"))
	}
}

// All the instructions include the phase's, so the turn isn't also blocked for those.
func TestRolesChangedWithPhase(t *testing.T) {
	f := setup(t)
	f.set(rolesChanged)
	f.load("design", recordedID)
	f.phase("implementing")
	if got := f.blockReason(); got != session.RolesNotice {
		t.Errorf("reason %q", got)
	}
	f.wantLoaded("design", recordedID, t0)
	f.wantReminded("")
	f.quiet("stop", f.payload("Stop-hook-active"))
	if got := f.blockReason(); !strings.HasPrefix(got, reminder("implementing")) {
		t.Errorf("the next turn's reason %s", got)
	}
}

func TestRolesChangedWithInvalid(t *testing.T) {
	f := setup(t)
	f.set(rolesChanged)
	f.progress("---\nphase: " + strings.Repeat("x", 2*maxText) + "\n---\n")
	const fix = "…\nFix the front matter in progress.md, then end your turn.\n\n"
	if got := f.blockReason(); len(got) > maxText || !strings.HasSuffix(got, fix+session.RolesNotice) {
		t.Errorf("reason of %d bytes: %s", len(got), got[max(0, len(got)-300):])
	}
	f.wantRolesChanged(false)
}

func TestAgyRolesChanged(t *testing.T) {
	f := setupAgy(t)
	f.quiet("PreInvocation-turn-start")
	mark := func() {
		t.Helper()
		if c, _, err := session.MarkRolesChanged(f.dir, procx.Proc{}); err != nil || c == nil || c.ID != agyMain {
			t.Fatalf("marked %+v, %v", c, err)
		}
	}
	mark()
	f.quiet("PreInvocation-mid-turn")
	if !f.load(agyMain).RolesChanged {
		t.Error("a call in mid-turn cleared the mark")
	}
	if out := f.stop(agyMain, agyFirst); out != `{"decision":"continue","reason":"`+session.RolesNotice+`"}`+"\n" {
		t.Errorf("stop printed %s", out)
	}
	f.wantState(agyMain, session.Working, true)
	f.quiet("Stop-after-block")
	f.wantState(agyMain, session.Idle, false)

	f.now = t0.Add(time.Minute)
	mark()
	if out := f.turn(agyMain, "Go on."); out != injected(session.RolesNotice) {
		t.Errorf("a turn's start printed %s", out)
	}
	f.silent(f.stop(agyMain, "Go on."))

	// After a compaction, it gets both lines.
	f.quiet("PreInvocation-compact")
	f.quiet("Stop-compact")
	mark()
	if out := f.turn(agyMain, "Go on again."); out != injected(reload+"\n"+session.RolesNotice) {
		t.Errorf("after a compaction: %s", out)
	}
	f.silent(f.stop(agyMain, "Go on again."))
}

// markRoles does what mh task roles does, run from the user's own shell.
func (f *fixture) markRoles() {
	f.t.Helper()
	if _, _, err := session.MarkRolesChanged(f.dir, procx.Proc{}); err != nil {
		f.t.Fatal(err)
	}
}

// relaunched is the task's next coordinator, after the one in f has ended.
func (f *fixture) relaunched() *fixture {
	f.t.Helper()
	f.h.stop()
	o := f.other(true)
	o.now = f.now.Add(time.Minute)
	return o
}

// The task's coordinator goes from Claude Code to agy and back, and the roles
// change in between, so --continue reopens the older conversation.
func TestReopenedRolesChanged(t *testing.T) {
	prompted := func(f *fixture, id string) string {
		t.Helper()
		return f.run("prompt-submit", f.payload("UserPromptSubmit", recordedID, id))
	}
	told := `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"` + session.RolesNotice + `"}}` + "\n"

	f := setup(t)
	f.start("startup", recordedID)
	f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
	f.quiet("stop", f.payload("Stop"))
	f.end("SessionEnd-exit", recordedID)

	inAgy := agyFixture{f.relaunched()}
	inAgy.silent(inAgy.turn(agyMain, agyFirst))
	inAgy.silent(inAgy.stop(agyMain, agyFirst))
	inAgy.h.stop() // agy doesn't report its end
	f.markRoles()

	f = inAgy.relaunched()
	if out := f.start("resume", recordedID); out != "" {
		t.Errorf("reopening printed %s", out)
	}
	f.wantRolesChanged(true)
	if out := prompted(f, recordedID); out != told {
		t.Errorf("the first prompt printed %s", out)
	}
	f.wantRolesChanged(false)
	f.quiet("stop", f.payload("Stop"))
	if out := prompted(f, recordedID); out != "" {
		t.Errorf("the second prompt printed %s", out)
	}
	f.end("SessionEnd-exit", recordedID)

	// The agy conversation is told too, though its first prompt is its last one again.
	inAgy = agyFixture{f.relaunched()}
	if out := inAgy.turn(agyMain, agyFirst); out != injected(session.RolesNotice) {
		t.Errorf("agy's first turn printed %s", out)
	}
	inAgy.silent(inAgy.stop(agyMain, agyFirst))
	inAgy.silent(inAgy.turn(agyMain, "Go on."))
	inAgy.silent(inAgy.stop(agyMain, "Go on."))

	// New sessions aren't told.
	f.markRoles()
	inAgy = agyFixture{inAgy.relaunched()}
	inAgy.silent(inAgy.turn(agyNext, "Hello."))
	inAgy.silent(inAgy.stop(agyNext, "Hello."))
	f = inAgy.relaunched()
	f.start("startup", "new")
	if out := prompted(f, "new"); out != "" {
		t.Errorf("a new session's prompt printed %s", out)
	}
}

// Without the session-start hook, the first prompt starts the session.
func TestReopenedRolesChangedMissedStart(t *testing.T) {
	f := setup(t)
	f.start("startup", recordedID)
	f.end("SessionEnd-exit", recordedID)
	f.markRoles()
	f = f.relaunched()
	if out := f.run("prompt-submit", f.payload("UserPromptSubmit")); !strings.Contains(out, session.RolesNotice) {
		t.Errorf("printed %s", out)
	}
	f.wantRolesChanged(false)
}

// Background work that wakes a replaced conversation leaves the mark for when
// the user comes back to it.
func TestAgyReplacedRolesChanged(t *testing.T) {
	f := cleared(t)
	f.markRoles()
	if out := f.turn(agyMain, oldInput); out != injected(replaced) {
		t.Errorf("the wake-up printed %s", out)
	}
	f.silent(f.stop(agyMain, oldInput))
	if !f.load(agyMain).RolesChanged {
		t.Error("the wake-up cleared the mark")
	}
	if out := f.turn(agyMain, "Go on."); out != injected(session.RolesNotice) {
		t.Errorf("the user's prompt printed %s", out)
	}
	f.wantState(agyMain, session.Working, true)
}
