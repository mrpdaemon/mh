package hook

import (
	"os"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
)

const frozenNotice = "This task is frozen (`mh task freeze`): the user has set it aside. " +
	"Start nothing: no agent, no review, no worktree, no next step. " +
	"Tell the user that `mh task unfreeze demo-fix-foo` in another terminal brings it back, and end your turn."

func (f *fixture) freeze() {
	f.t.Helper()
	if _, err := task.Freeze(f.dir, "demo-fix-foo", "later", f.now); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) unfreeze() {
	f.t.Helper()
	if m, err := task.Unfreeze(f.dir, "demo-fix-foo"); err != nil || m == nil {
		f.t.Fatalf("unfroze %+v, %v", m, err)
	}
}

func (f *fixture) wantFrozen(when string) {
	f.t.Helper()
	if m, err := task.ReadFrozen(f.dir); m == nil || err != nil {
		f.t.Errorf("%s: mark %+v, %v", when, m, err)
	}
}

func TestFrozenNotice(t *testing.T) {
	f := setup(t)
	f.freeze()
	if out := f.start("startup", recordedID); out != "" {
		t.Errorf("a start printed %s", out)
	}
	f.wantRole(recordedID, session.RoleCoordinator)
	f.wantFrozen("after a coordinator started")
	prompt, stop := f.payload("UserPromptSubmit"), f.payload("Stop")
	for range 2 {
		if out := f.run("prompt-submit", prompt); out != promptContext(frozenNotice) {
			t.Errorf("a prompt printed %s", out)
		}
		f.quiet("stop", stop)
	}
	f.unfreeze()
	f.quiet("prompt-submit", prompt)
}

func TestFrozenNotCoordinator(t *testing.T) {
	for _, role := range []string{session.RoleExtra, ""} {
		f := setup(t)
		f.env["MH_ROLE"] = ""
		f.set(func(r *session.Record) { r.Role = role })
		f.freeze()
		f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
		f.quiet("stop", f.payload("Stop"))
	}
}

func TestFrozenUnreadableMark(t *testing.T) {
	f := setup(t)
	f.log = task.FrozenName
	f.set(func(*session.Record) {})
	write(t, f.meta(task.FrozenName), "since = [")
	if out := f.run("prompt-submit", f.payload("UserPromptSubmit")); out != promptContext(frozenNotice) {
		t.Errorf("a prompt printed %s", out)
	}
}

// What would send the coordinator back to work waits until the task isn't frozen any more.
func TestFrozenHoldsBackReminders(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	prompt, stop := f.payload("UserPromptSubmit"), f.payload("Stop")
	f.load("design", recordedID)
	f.windDown()
	if got := f.blockReason(); got != session.WindDownNotice {
		t.Errorf("reason %q", got)
	}
	f.freeze()
	f.set(rolesChanged)
	f.phase("implementing")
	for range 2 {
		if out := f.run("prompt-submit", prompt); out != promptContext(frozenNotice) {
			t.Errorf("a prompt printed %s", out)
		}
		f.quiet("stop", stop)
	}

	f.unfreeze()
	if out := f.run("prompt-submit", prompt); out != promptContext(session.RolesNotice+"\n"+session.WindDownLiftedNotice) {
		t.Errorf("once unfrozen, a prompt printed %s", out)
	}
	if got := f.blockReason(); !strings.HasPrefix(got, reminder("implementing")) {
		t.Errorf("once unfrozen, the reason %s", got)
	}
}

// Without a wind-down on the session's record, the phase still waits.
func TestFrozenWithPhase(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	f.load("design", recordedID)
	f.phase("implementing")
	f.freeze()
	f.quiet("stop", f.payload("Stop"))
	f.wantReminded("")
	f.unfreeze()
	if got := f.blockReason(); !strings.HasPrefix(got, reminder("implementing")) {
		t.Errorf("once unfrozen, the reason %s", got)
	}
}

// A crash while freezing can leave the wind-down's mark too.
func TestFrozenWindingDown(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	f.freeze()
	f.windDown()
	if out := f.run("prompt-submit", f.payload("UserPromptSubmit")); out != promptContext(frozenNotice) {
		t.Errorf("a prompt printed %s", out)
	}
	f.quiet("stop", f.payload("Stop"))
}

func TestAgyFrozen(t *testing.T) {
	f := setupAgy(t)
	f.freeze()
	for _, input := range []string{agyFirst, "Go on."} {
		if out := f.turn(agyMain, input); out != injected(frozenNotice) {
			t.Errorf("a turn's start printed %s", out)
		}
		f.quiet("PreInvocation-mid-turn", agyFirst, input)
		f.silent(f.stop(agyMain, input))
	}
	f.wantFrozen("after a coordinator started")

	f.quiet("PreInvocation-compact")
	f.quiet("Stop-compact")
	if out := f.turn(agyMain, "Still there?"); out != injected(frozenNotice) {
		t.Errorf("after a compaction: %s", out)
	}
	f.silent(f.stop(agyMain, "Still there?"))
	f.unfreeze()
	if out := f.turn(agyMain, "Now go on."); out != injected(reload) {
		t.Errorf("once unfrozen: %s", out)
	}
}

func TestPiFrozen(t *testing.T) {
	f := setupPi(t)
	f.quiet("session-start-startup")
	f.edit("task.md", "one\n")
	f.quiet("prompt-submit-user")
	f.quiet("stop-completed")
	f.freeze()
	f.wantOut("prompt-submit-user", `{"context":"`+frozenNotice+`"}`)
	f.quiet("stop-completed")

	// The user's edits get the room that the notice leaves.
	f.edit("task.md", strings.Repeat("x", 2*maxText)+"\n")
	out := f.call("prompt-submit-wake")
	if !strings.HasPrefix(out, `{"context":"`+frozenNotice+`\nThe user changed task.md `) ||
		!strings.Contains(out, "mh task diff task --since ") || strings.HasSuffix(out, "…\"}\n") {
		t.Errorf("%d bytes: %.1200s", len(out), out)
	}
}

func TestFxFrozen(t *testing.T) {
	f := setupFx(t)
	f.freeze()
	f.quiet("SessionStart-startup")
	f.wantFrozen("after a coordinator started")
	for range 2 {
		if out := f.call("UserPromptSubmit"); out != fxContext("UserPromptSubmit", frozenNotice) {
			t.Errorf("a prompt printed %s", out)
		}
		f.quiet("Stop")
	}
	f.quiet("PostCompact")
	f.quiet("PreModelRequest-subagent-report")
	f.quiet("PostToolUse")
	if out := f.call("UserPromptSubmit"); out != fxContext("UserPromptSubmit", frozenNotice) {
		t.Errorf("after a compaction, a prompt printed %s", out)
	}
	f.unfreeze()
	if out := f.call("UserPromptSubmit"); out != fxContext("UserPromptSubmit", reload) {
		t.Errorf("once unfrozen, a prompt printed %s", out)
	}
}

// Freezing and starting a session in a frozen task log no lifted wind-down, also
// if a crash left the wind-down's mark.
func TestFrozenEvents(t *testing.T) {
	f := setup(t)
	f.windDown()
	mark, err := os.ReadFile(f.meta(task.WindDownName))
	if err != nil {
		t.Fatal(err)
	}
	f.freeze()
	write(t, f.meta(task.WindDownName), string(mark))
	f.start("startup", recordedID)
	f.wantRole(recordedID, session.RoleCoordinator)
	f.wantFrozen("after a coordinator started")
	f.wantWindDown("after a coordinator started", true)
	l, err := events.Read(f.dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, ev := range l.Events {
		types = append(types, ev.Type)
	}
	want := events.WindDownStarted + " " + events.TaskFrozen + " " + events.SessionStarted + " " + events.SessionClaimed
	if got := strings.Join(types, " "); got != want {
		t.Errorf("events %s, want %s", got, want)
	}
}
