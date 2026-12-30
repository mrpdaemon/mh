package hook

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
)

func (f *fixture) windDown() {
	f.t.Helper()
	if _, err := task.SetWindDown(f.dir, "demo-fix-foo", f.now); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) wantWindDown(when string, want bool) {
	f.t.Helper()
	if w, err := task.ReadWindDown(f.dir); err != nil || (w != nil) != want {
		f.t.Errorf("%s: mark %+v, %v; want one: %v", when, w, err, want)
	}
}

func TestNewCoordinatorLiftsWindDown(t *testing.T) {
	f := setup(t)
	f.start("startup", "a")
	f.windDown()
	f.start("compact", "a")
	f.run("prompt-submit", f.payload("UserPromptSubmit", recordedID, "a"))
	f.run("stop", f.payload("Stop", recordedID, "a"))
	f.wantWindDown("while the coordinator goes on", true)
	f.other(true).start("startup", "b")
	f.wantWindDown("after an extra session started", true)

	f.end("SessionEnd-clear", "a")
	f.wantWindDown("after the coordinator ended", true)
	f.start("clear", "c")
	f.wantWindDown("after /clear", false)

	f.windDown()
	f.end("SessionEnd-exit", "c")
	f.start("resume", "c")
	f.wantWindDown("after the coordinator was resumed", false)

	l, err := events.Read(f.dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, ev := range l.Events {
		types = append(types, ev.Type)
	}
	want := []string{events.SessionStarted, events.SessionClaimed, events.WindDownLifted}
	if n := len(types); n < 3 || !slices.Equal(types[n-3:], want) {
		t.Errorf("events %q don't end in %q", types, want)
	}
	if last := l.Events[len(l.Events)-1]; string(last.Data) != `{"by":"session"}` || last.Task != "demo-fix-foo" {
		t.Errorf("event %+v, data %s", last, last.Data)
	}
}

func (f *fixture) liftWindDown() {
	f.t.Helper()
	if lifted, err := task.LiftWindDown(f.dir, "demo-fix-foo", events.LiftedByUp); err != nil || !lifted {
		f.t.Fatalf("lifted %v, %v", lifted, err)
	}
}

// wantTold checks which mark's time the session's record has.
func (f *fixture) wantTold(want time.Time) {
	f.t.Helper()
	if got := f.record().WindDown; !got.Equal(want) {
		f.t.Errorf("wind_down %v, want %v", got, want)
	}
}

// jsonText is text as in a JSON string.
func jsonText(text string) string {
	return strings.NewReplacer(`"`, `\"`, "\n", `\n`).Replace(text)
}

// promptContext is what Claude Code gets as added context at a prompt.
func promptContext(text string) string {
	return `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"` + jsonText(text) + `"}}` + "\n"
}

func TestWindDownNotice(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	prompt, stop, continued := f.payload("UserPromptSubmit"), f.payload("Stop"), f.payload("Stop-hook-active")
	f.now = t0.Add(1234 * time.Millisecond)
	first := f.now
	f.windDown()
	if got := f.blockReason(); got != session.WindDownNotice {
		t.Errorf("reason %q", got)
	}
	f.wantTold(first)
	if r := f.record(); !r.InTurn || r.Activity != session.Working {
		t.Errorf("a blocked turn's record: %+v", r)
	}
	f.quiet("stop", continued)
	f.quiet("prompt-submit", prompt)
	f.quiet("stop", stop)

	// Called off. The turn's end leaves that to the next prompt.
	f.liftWindDown()
	f.quiet("stop", stop)
	f.wantTold(first)
	if out := f.run("prompt-submit", prompt); out != promptContext(session.WindDownLiftedNotice) {
		t.Errorf("after the call-off, a prompt printed %s", out)
	}
	f.wantTold(time.Time{})
	f.quiet("stop", stop)
	f.quiet("prompt-submit", prompt)

	// A turn that a hook continued can end, which leaves it to the next prompt.
	f.now = t0.Add(time.Hour)
	f.windDown()
	f.quiet("stop", continued)
	f.wantTold(time.Time{})
	if out := f.run("prompt-submit", prompt); out != promptContext(session.WindDownNotice) {
		t.Errorf("a prompt printed %s", out)
	}
	f.wantTold(f.now)
	f.quiet("stop", stop)

	// Another wind-down before the coordinator heard that this one was called off.
	f.liftWindDown()
	f.now = t0.Add(2 * time.Hour)
	f.windDown()
	if out := f.run("prompt-submit", prompt); out != promptContext(session.WindDownNotice) {
		t.Errorf("after another mark, a prompt printed %s", out)
	}
	f.wantTold(f.now)
}

func TestWindDownNotCoordinator(t *testing.T) {
	for _, role := range []string{session.RoleExtra, ""} {
		f := setup(t)
		f.env["MH_ROLE"] = ""
		f.set(func(r *session.Record) { r.Role = role })
		f.windDown()
		f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
		f.quiet("stop", f.payload("Stop"))
		f.wantTold(time.Time{})
	}
}

// The call that starts a coordinator also lifts the mark, so it says nothing of a
// wind-down, but tells a conversation that heard of one that it's over.
func TestWindDownNewCoordinator(t *testing.T) {
	for _, event := range []string{"prompt-submit", "stop"} {
		f := setup(t)
		f.windDown()
		f.quiet(event, f.payload(map[string]string{"prompt-submit": "UserPromptSubmit", "stop": "Stop"}[event]))
		f.wantTold(time.Time{})
		f.wantWindDown("after a missed start, at "+event, false)
	}

	for _, missedStart := range []bool{false, true} {
		f := setup(t)
		f.start("startup", recordedID)
		f.windDown()
		f.blockReason()
		f.end("SessionEnd-exit", recordedID)
		f = f.relaunched()
		if !missedStart {
			if out := f.start("resume", recordedID); out != "" {
				t.Errorf("reopening printed %s", out)
			}
		}
		if out := f.run("prompt-submit", f.payload("UserPromptSubmit")); out != promptContext(session.WindDownLiftedNotice) {
			t.Errorf("missed start %v: the first prompt printed %s", missedStart, out)
		}
		f.wantTold(time.Time{})
		f.wantWindDown("after the conversation was reopened", false)
		f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
	}
}

// The next phase's instructions wait until the coordinator hears that the wind-down is off.
func TestWindDownWithPhase(t *testing.T) {
	for _, atPrompt := range []bool{false, true} {
		f := setup(t)
		f.set(func(*session.Record) {})
		prompt, stop := f.payload("UserPromptSubmit"), f.payload("Stop")
		f.load("design", recordedID)
		f.windDown()
		if atPrompt {
			if out := f.run("prompt-submit", prompt); out != promptContext(session.WindDownNotice) {
				t.Errorf("a prompt printed %s", out)
			}
			f.phase("implementing")
		} else {
			f.phase("implementing")
			if got := f.blockReason(); got != session.WindDownNotice {
				t.Errorf("reason %q", got)
			}
			f.quiet("stop", f.payload("Stop-hook-active"))
		}
		f.quiet("stop", stop)
		f.quiet("prompt-submit", prompt)
		f.quiet("stop", stop)
		f.wantReminded("")
		f.wantLoaded("design", recordedID, t0)

		f.liftWindDown()
		f.quiet("stop", stop) // it doesn't know yet
		if out := f.run("prompt-submit", prompt); out != promptContext(session.WindDownLiftedNotice) {
			t.Errorf("after the call-off, a prompt printed %s", out)
		}
		if got := f.blockReason(); !strings.HasPrefix(got, reminder("implementing")) {
			t.Errorf("told at a prompt %v: after the call-off, the reason %s", atPrompt, got)
		}
	}
}

func TestWindDownWithInvalid(t *testing.T) {
	f := setup(t)
	f.set(rolesChanged)
	f.windDown()
	f.progress("---\nphase: " + strings.Repeat("x", 2*maxText) + "\n---\n")
	const want = "…\nFix the front matter in progress.md, then end your turn.\n\n" + session.RolesNotice + "\n\n" + session.WindDownNotice
	if got := f.blockReason(); len(got) > maxText || !strings.HasSuffix(got, want) {
		t.Errorf("reason of %d bytes: %s", len(got), got[max(0, len(got)-1500):])
	}
	f.wantTold(f.now)
}

func TestWindDownUnreadableMark(t *testing.T) {
	f := setup(t)
	f.log = task.WindDownName
	f.set(func(*session.Record) {})
	f.windDown()
	f.blockReason()
	write(t, f.meta(task.WindDownName), "since = [")
	f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
	f.quiet("stop", f.payload("Stop"))
	f.wantTold(f.now)
}

func TestAgyWindDown(t *testing.T) {
	f := setupAgy(t)
	f.windDown()
	f.quiet("PreInvocation-turn-start") // starts the session
	f.wantWindDown("after the first model call", false)

	f.windDown()
	f.quiet("PreInvocation-mid-turn")
	if out, want := f.stop(agyMain, agyFirst), `{"decision":"continue","reason":"`+jsonText(session.WindDownNotice)+`"}`+"\n"; out != want {
		t.Errorf("stop printed %s", out)
	}
	f.wantState(agyMain, session.Working, true)
	f.quiet("PreInvocation-after-block")
	f.quiet("Stop-after-block")
	f.wantState(agyMain, session.Idle, false)

	f.liftWindDown()
	if out := f.turn(agyMain, "Go on."); out != injected(session.WindDownLiftedNotice) {
		t.Errorf("after the call-off: %s", out)
	}
	f.silent(f.stop(agyMain, "Go on."))

	f.now = t0.Add(time.Minute)
	f.windDown()
	f.markRoles()
	if out := f.turn(agyMain, "Go on again."); out != injected(jsonText(session.RolesNotice+"\n"+session.WindDownNotice)) {
		t.Errorf("a turn's start printed %s", out)
	}
	f.silent(f.stop(agyMain, "Go on again."))

	// Reopened in a new process. Its first call starts the session again.
	old := f.h
	f.h = startHarness(t)
	old.stop()
	if out := f.turn(agyMain, "Good morning."); out != injected(session.WindDownLiftedNotice) {
		t.Errorf("reopened: %s", out)
	}
	f.wantWindDown("after the conversation was reopened", false)
}

func TestPiWindDown(t *testing.T) {
	f := setupPi(t)
	f.quiet("session-start-startup")
	f.edit("task.md", "one\n")
	f.quiet("prompt-submit-user")
	f.windDown()
	f.wantOut("stop-completed", `{"block":"`+jsonText(session.WindDownNotice)+`"}`)
	f.quiet("post-tool-agent-start")
	f.quiet("stop-continued")
	f.wantState(piMain, session.Idle, false)
	f.quiet("prompt-submit-wake")
	f.quiet("stop-completed")

	f.liftWindDown()
	f.wantOut("prompt-submit-user", `{"context":"`+session.WindDownLiftedNotice+`"}`)
	f.quiet("stop-completed")

	// The user's edits get the room that the notice leaves.
	f.now = t0.Add(time.Minute)
	f.windDown()
	f.edit("task.md", strings.Repeat("x", 2*maxText)+"\n")
	out := f.call("prompt-submit-wake")
	if !strings.HasPrefix(out, `{"context":"`+jsonText(session.WindDownNotice+"\nThe user changed task.md ")) ||
		!strings.Contains(out, "mh task diff task --since ") || strings.HasSuffix(out, "…\"}\n") {
		t.Errorf("%d bytes: %.1200s", len(out), out)
	}
}

// A compaction leaves the notice only in a summary, so the coordinator gets it again.
func TestWindDownAfterCompact(t *testing.T) {
	f := setup(t)
	f.start("startup", recordedID)
	compacted := func(when, want string) {
		t.Helper()
		if want != "" {
			want = "\n" + want
		}
		want = `{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"` + jsonText(reload+want) + `"}}` + "\n"
		if out := f.start("compact", recordedID); out != want {
			t.Errorf("%s, a compaction printed %s", when, out)
		}
	}
	f.windDown()
	first := f.now
	compacted("before the coordinator was told", session.WindDownNotice)
	f.wantTold(first)
	f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
	f.quiet("stop", f.payload("Stop"))
	for range 2 {
		compacted("once told", session.WindDownNotice)
		f.wantTold(first)
	}
	f.wantWindDown("after the compactions", true)
	f.quiet("stop", f.payload("Stop"))

	// The next prompt has the call-off, as without a compaction.
	f.liftWindDown()
	compacted("after the call-off", "")
	f.wantTold(first)
	if out := f.run("prompt-submit", f.payload("UserPromptSubmit")); out != promptContext(session.WindDownLiftedNotice) {
		t.Errorf("after the call-off, a prompt printed %s", out)
	}
	compacted("once told of the call-off", "")

	f.windDown()
	if out := f.other(true).start("compact", "b"); strings.Contains(out, jsonText(session.WindDownNotice)) {
		t.Errorf("an extra session got %s", out)
	}
}

func TestAgyWindDownAfterCompact(t *testing.T) {
	f := setupAgy(t)
	f.quiet("PreInvocation-turn-start")
	f.silent(f.stop(agyMain, agyFirst))
	compact := func() {
		t.Helper()
		f.quiet("PreInvocation-compact")
		f.quiet("Stop-compact")
	}
	f.windDown()
	for _, when := range []string{"before the coordinator was told", "once told"} {
		compact()
		if out := f.turn(agyMain, when); out != injected(jsonText(reload+"\n"+session.WindDownNotice)) {
			t.Errorf("%s, the turn after a compaction printed %s", when, out)
		}
		f.silent(f.stop(agyMain, when))
	}
	f.silent(f.turn(agyMain, "Go on."))
	f.silent(f.stop(agyMain, "Go on."))

	compact()
	f.liftWindDown()
	if out := f.turn(agyMain, "Good morning."); out != injected(reload+"\n"+session.WindDownLiftedNotice) {
		t.Errorf("after the call-off, the turn after a compaction printed %s", out)
	}
	f.silent(f.stop(agyMain, "Good morning."))
	compact()
	if out := f.turn(agyMain, "Go on again."); out != injected(reload) {
		t.Errorf("once told of the call-off, the turn after a compaction printed %s", out)
	}
}

func TestPiWindDownAfterCompact(t *testing.T) {
	f := setupPi(t)
	f.quiet("session-start-startup")
	f.quiet("prompt-submit-user")
	f.windDown()
	f.wantOut("stop-completed", `{"block":"`+jsonText(session.WindDownNotice)+`"}`)
	f.wantOut("session-start-compact", `{"context":"`+jsonText(reload+"\n"+session.WindDownNotice)+`"}`)
	f.quiet("stop-continued")
}

func TestFxWindDown(t *testing.T) {
	f := setupFx(t)
	f.quiet("SessionStart-startup")
	f.windDown()
	if out := f.call("UserPromptSubmit"); out != fxContext("UserPromptSubmit", jsonText(session.WindDownNotice)) {
		t.Errorf("a prompt printed %s", out)
	}
	f.quiet("Stop")

	f.liftWindDown()
	if out := f.call("UserPromptSubmit"); out != fxContext("UserPromptSubmit", session.WindDownLiftedNotice) {
		t.Errorf("after the call-off: %s", out)
	}
	f.now = t0.Add(time.Minute)
	f.windDown()
	if out, want := f.call("Stop"), `{"decision":"block","reason":"`+jsonText(session.WindDownNotice)+`"}`+"\n"; out != want {
		t.Errorf("stop printed %s", out)
	}
	f.quiet("Stop-after-block")

	// In a turn that a subagent's report starts after /compact, a tool call repeats it.
	f.quiet("PreModelRequest-subagent-report")
	f.quiet("PostToolUse")
	f.quiet("Stop")
	f.quiet("PostCompact")
	f.quiet("PreModelRequest-subagent-report")
	if out := f.call("PostToolUse"); out != fxContext("PostToolUse", reload+`\n`+jsonText(session.WindDownNotice)) {
		t.Errorf("after /compact, a tool call printed %s", out)
	}
	f.quiet("PostToolUse")
}

// A restart for an update isn't a new coordinator, so it doesn't call the wind-down off.
func TestFxRestartInWindDown(t *testing.T) {
	for _, first := range []string{"SessionStart-resume", "UserPromptSubmit", "PreModelRequest-subagent-report"} {
		f := setupFx(t)
		f.quiet("SessionStart-startup")
		f.quiet("UserPromptSubmit")
		f.windDown()
		if out := f.call("Stop"); !strings.Contains(out, jsonText(session.WindDownNotice)) {
			t.Errorf("stop printed %s", out)
		}
		f.quiet("Stop-after-block")
		f.quiet("SessionEnd-exit", fxNext, fxMain)
		f.quiet(first)
		f.wantWindDown("after a restart and "+first, true)
		if r := f.load(fxMain); !running(r) || !r.WindDown.Equal(f.now) {
			t.Errorf("%s: %+v", first, r)
		}
		f.quiet("SessionEnd-exit", fxNext, fxMain)

		// The same conversation in a new process is a new start.
		old := f.h
		f.h = startHarness(t)
		old.stop()
		f.call("SessionStart-resume")
		f.wantWindDown("after "+first+" and a new process", false)
	}
}
