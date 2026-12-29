package hook

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/frontmatter"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
)

func TestSessionStart(t *testing.T) {
	f := setup(t)
	f.quiet("session-start", f.payload("SessionStart-startup"))
	f.wantEvents(f.started("coordinator", "startup"), claimed)
	p, err := procx.Get(f.h.pid)
	if err != nil {
		t.Fatal(err)
	}
	want := session.Record{
		ID: recordedID, Harness: "claude-code", Role: "coordinator", MHLaunched: true, Started: t0, Source: "startup",
		Transcript: transcriptPath, Cwd: f.dir, PID: f.h.pid, PIDStart: p.Start, TmuxPane: "%12", Activity: session.Idle, ActivitySince: t0,
	}
	if got := f.record(); *got != want {
		t.Errorf("got  %+v\nwant %+v", *got, want)
	}

	// Resumed later by hand, in another process.
	f.set(func(r *session.Record) { r.End("prompt_input_exit", t0); r.RemindedPhase = "design" })
	f.h = startHarness(t)
	f.env["MH_ROLE"], f.env["TMUX_PANE"] = "", "%13"
	f.now = t0.Add(time.Hour)
	f.quiet("session-start", f.payload("SessionStart-resume"))
	r := f.record()
	if !r.Live() || r.EndReason != "" || r.PID != f.h.pid || r.TmuxPane != "%13" || r.Source != "resume" ||
		r.Role != "coordinator" || r.MHLaunched || !r.Started.Equal(t0) || r.RemindedPhase != "design" {
		t.Errorf("resumed: %+v", r)
	}
	f.wantActivity(session.Idle, f.now)
}

func TestSessionStartActivity(t *testing.T) {
	f := setup(t)
	for _, tt := range []struct{ payload, before, want string }{
		{"SessionStart-compact", session.Working, session.Working},
		{"SessionStart-compact", session.Idle, session.Idle},
		{"SessionStart-resume", session.Permission, session.Idle},
		{"SessionStart-clear", session.Working, session.Idle},
	} {
		f.setActivity(tt.before)
		f.run("session-start", f.payload(tt.payload))
		if got := f.record().Activity; got != tt.want {
			t.Errorf("%s: %s became %s, want %s", tt.payload, tt.before, got, tt.want)
		}
	}
	f.wantEvents(f.started("coordinator", "compact"), f.started("coordinator", "compact"),
		f.started("coordinator", "resume"), f.started("coordinator", "clear"))
}

func TestSessionStartEndsStale(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {}) // as if /clear's session-end got lost
	const next = "22222222-2222-4333-8444-555555555555"
	dead := procx.Proc{PID: os.Getpid(), Start: t0.AddDate(-1, 0, 0)}
	err := session.Update(f.dir, "dead", func(r *session.Record, _ bool) (bool, error) {
		r.Started, r.PID, r.PIDStart = t0, dead.PID, dead.Start
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f.quiet("session-start", f.payload("SessionStart-clear", recordedID, next))

	l, err := events.Read(f.dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ev := range l.Events {
		got = append(got, ev.Type+" "+ev.Session)
	}
	want := []string{"session.ended " + recordedID, "session.ended dead", "session.started " + next, "session.claimed " + next}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) || l.Events[2].Type != events.SessionStarted {
		t.Errorf("events %q", got)
	}
	if r := f.record(); r.EndReason != session.ReasonGone {
		t.Errorf("the replaced session: %+v", r)
	}

	// Its own end, arriving late, changes nothing.
	f.quiet("session-end", f.payload("SessionEnd-clear"))
	if r := f.record(); r.EndReason != session.ReasonGone {
		t.Errorf("ended twice: %+v", r)
	}
}

func TestSessionStartWithoutHarness(t *testing.T) {
	f := setup(t)
	f.log = "no such process"
	f.h.stop()
	f.quiet("session-start", f.payload("SessionStart-startup"))
	f.h.pid = 0
	f.wantEvents(f.started("coordinator", "startup"), claimed)
	if r := f.record(); r.PID != 0 || !r.Live() {
		t.Errorf("%+v", r)
	}
}

func TestSessionEnd(t *testing.T) {
	f := setup(t)
	f.quiet("session-end", f.payload("SessionEnd-exit")) // no record: nothing to end
	f.wantEvents()
	f.set(func(*session.Record) {})
	f.quiet("session-end", f.payload("SessionEnd-exit"))
	f.now = t0.Add(time.Minute)
	f.quiet("session-end", f.payload("SessionEnd-clear"))
	f.wantEvents(`session.ended {"reason":"prompt_input_exit"}`)
	if r := f.record(); r.EndReason != "prompt_input_exit" || !r.Ended.Equal(t0) {
		t.Errorf("%+v", r)
	}
}

func TestPromptSubmit(t *testing.T) {
	f := setup(t)
	f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
	f.wantEvents(f.started("coordinator", ""), claimed)
	f.wantActivity(session.Working, t0)

	f.now = t0.Add(time.Minute)
	f.setActivity(session.Idle)
	f.quiet("prompt-submit", f.payload("UserPromptSubmit-background-command-finished"))
	f.wantActivity(session.Working, f.now)
	f.wantEvents()

	// Revived in another process, which the next sweep must find running.
	f.set(func(r *session.Record) { r.End(session.ReasonGone, t0) })
	f.h = startHarness(t)
	f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
	f.wantEvents(f.started("coordinator", ""), claimed)
	if r := f.record(); !r.Live() || r.EndReason != "" || r.PID != f.h.pid || r.Activity != session.Working {
		t.Errorf("revived: %+v", r)
	}
}

func TestNotification(t *testing.T) {
	f := setup(t)
	f.quiet("notification", f.payload("Notification-permission-prompt"))
	f.wantEvents(f.started("coordinator", ""), claimed, asked)
	f.wantActivity(session.Permission, t0)

	f.setActivity(session.Idle)
	f.quiet("notification", f.payload("Notification-permission-prompt", `"permission_prompt"`, `"idle_prompt"`))
	f.wantEvents()
	f.wantActivity(session.Idle, t0)

	// A future version may name the subagent that asks.
	long := strings.Repeat("é", 1000)
	f.quiet("notification", f.payload("Notification-permission-prompt", "Claude needs your permission", long,
		`"prompt_id"`, `"agent_id": "a1", "prompt_id"`))
	f.wantActivity(session.Permission, t0)
	f.wantEvents(`permission.requested {"message":"` + strings.Repeat("é", 510) + `…"}`)
}

func TestPostTool(t *testing.T) {
	f := setup(t)
	f.quiet("post-tool", f.payload("PostToolUse")) // no record: nothing to change
	for i, tt := range []struct{ payload, before, want string }{
		{"PostToolUse", session.Permission, session.Working},
		{"PostToolUse", session.Idle, session.Working},
		{"PostToolUseFailure", session.Permission, session.Working},
		{"PostToolUse-subagent", session.Permission, session.Permission},
		{"PostToolUse-subagent", session.Idle, session.Idle},
	} {
		f.now = t0.Add(time.Duration(i+1) * time.Minute)
		f.setActivity(tt.before)
		f.quiet("post-tool", f.payload(tt.payload))
		if got := f.record().Activity; got != tt.want {
			t.Errorf("%s: %s became %s, want %s", tt.payload, tt.before, got, tt.want)
		}
	}
	f.set(func(r *session.Record) { r.End("other", t0) })
	f.quiet("post-tool", f.payload("PostToolUse"))
	if r := f.record(); r.Ended.IsZero() || r.Activity != session.Idle {
		t.Errorf("a tool call changed an ended session: %+v", r)
	}
	f.wantEvents()
}

func TestTurnAborted(t *testing.T) {
	f := setup(t)
	f.quiet("turn-aborted", f.payload("Interrupt-stop"))
	if _, err := session.Load(f.dir, recordedID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("it created a record: %v", err)
	}
	for payload, before := range map[string]string{
		"Interrupt-stop": session.Working, "Interrupt-permission-denied": session.Permission, "StopFailure": session.Working,
	} {
		f.setActivity(before)
		f.quiet("turn-aborted", f.payload(payload))
		if got := f.record().Activity; got != session.Idle {
			t.Errorf("%s: %s became %s", payload, before, got)
		}
	}
	f.setActivity(session.Working)
	f.quiet("turn-aborted", f.payload("StopFailure", `"prompt_id"`, `"agent_id": "a1", "prompt_id"`))
	if got := f.record().Activity; got != session.Working {
		t.Errorf("a subagent's failure made the session %s", got)
	}
	f.wantEvents()
}

func TestStop(t *testing.T) {
	f := setup(t)
	stop := f.payload("Stop")
	f.quiet("stop", stop) // no progress.md
	f.wantEvents(f.started("coordinator", ""), claimed, turnEnded)
	f.wantActivity(session.Idle, t0)

	f.now = t0.Add(time.Minute)
	f.setActivity(session.Working)
	f.progress("# Progress\n") // an M0 task's
	f.quiet("stop", stop)
	f.wantEvents(turnEnded)
	f.wantActivity(session.Idle, f.now)

	f.progress(validFM)
	f.quiet("stop", stop)
	f.wantEvents(append(slices.Clone(validEvents), turnEnded)...)
	f.quiet("stop", stop)
	f.wantEvents(turnEnded)

	// A change without an event still reaches the snapshot.
	f.progress(strings.Replace(validFM, "---\n# ", "next: land it\n---\n# ", 1))
	f.quiet("stop", stop)
	f.wantEvents(turnEnded)
	if fm, err := frontmatter.LoadSnapshot(f.dir); err != nil || fm.Next != "land it" {
		t.Errorf("snapshot %+v, %v", fm, err)
	}
}

// A session whose start mh missed still logs it before anything else.
func TestStopStartsSessionFirst(t *testing.T) {
	for name, tt := range map[string]struct {
		progress string
		blocks   bool
		want     []string
	}{
		"valid":   {validFM, false, append(slices.Clone(validEvents), turnEnded)},
		"invalid": {"---\nphase: x\n", true, []string{`frontmatter.invalid {"errors":["progress.md front matter has no closing ` + "`---`" + ` line"]}`}},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.progress(tt.progress)
			if out := f.run("stop", f.payload("Stop")); (out != "") != tt.blocks {
				t.Errorf("printed %q", out)
			}
			f.wantEvents(append([]string{f.started("coordinator", ""), claimed}, tt.want...)...)
		})
	}
}

func TestStopWithBrokenSnapshot(t *testing.T) {
	f := setup(t)
	f.log = "frontmatter.json"
	f.set(func(*session.Record) {})
	f.progress(validFM)
	if err := os.Mkdir(f.meta("cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, f.meta("cache", "frontmatter.json"), "{")
	f.quiet("stop", f.payload("Stop"))
	f.wantEvents(append(slices.Clone(validEvents), turnEnded)...)
	f.quiet("stop", f.payload("Stop"))
	f.wantEvents(turnEnded)
}

func TestBlock(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	f.progress(validFM)
	f.quiet("stop", f.payload("Stop"))
	f.wantEvents(append(slices.Clone(validEvents), turnEnded)...)

	f.setActivity(session.Permission)
	f.progress(badFM)
	const (
		err1 = "progress.md front matter, line 2: unknown phase \\\"building\\\"; use one of outline, design, awaiting-approval, implementing, delivering, rollout, done"
		err2 = "progress.md front matter, line 4: unknown step status \\\"ready\\\"; use one of todo, implementing, in-review, fixing, done"
	)
	invalid := `frontmatter.invalid {"errors":["` + err1 + `","` + err2 + `"]}`
	want := `{"decision":"block","reason":"` + err1 + `\n` + err2 + `\nFix the front matter in progress.md, then end your turn."}` + "\n"
	if got := f.run("stop", f.payload("Stop")); got != want {
		t.Errorf("printed\n%swant\n%s", got, want)
	}
	f.wantEvents(invalid)
	if got := f.record().Activity; got != session.Working {
		t.Errorf("a blocked session is %s", got)
	}

	f.quiet("stop", f.payload("Stop-hook-active"))
	f.wantEvents(invalid, turnEnded)
	if got := f.record().Activity; got != session.Idle {
		t.Errorf("an ended turn's session is %s", got)
	}
	if fm, err := frontmatter.LoadSnapshot(f.dir); err != nil || fm.Phase != "implementing" {
		t.Errorf("the snapshot changed: %+v, %v", fm, err)
	}

	f.set(func(r *session.Record) { r.Role = "" })
	f.quiet("stop", f.payload("Stop"))
	f.wantEvents(turnEnded)
}

func TestBlockWithManyErrors(t *testing.T) {
	f := setup(t)
	var steps strings.Builder
	for i := range 300 {
		fmt.Fprintf(&steps, "  - {id: %d, status: bad%d}\n", i+1, i+1)
	}
	f.progress("---\nphase: design\nsteps:\n" + steps.String() + "---\n")
	var out output
	if err := json.Unmarshal([]byte(f.run("stop", f.payload("Stop"))), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Reason) > maxText || !strings.HasSuffix(out.Reason, "…\nFix the front matter in progress.md, then end your turn.") {
		t.Errorf("reason of %d bytes: …%s", len(out.Reason), out.Reason[len(out.Reason)-100:])
	}
	l, err := events.Read(f.dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	var d events.FrontmatterInvalidData
	if len(l.Events) != 3 {
		t.Fatalf("%+v", l.Events)
	}
	if err := json.Unmarshal(l.Events[2].Data, &d); err != nil || len(d.Errors) != 10 || !strings.Contains(d.Errors[9], "bad10") {
		t.Errorf("%+v, %v", d, err)
	}
}
