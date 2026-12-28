package hook

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
)

// What the payloads in testdata/pi hold. They're recorded from pi 1.12.0 with
// scripts/pi-check, with neutral paths, IDs and times put in, and named
// <event of mh hook>-<case>.json.
const (
	piMain = "11111111-1111-7111-8111-111111111111"
	piNext = "33333333-3333-7333-8333-333333333333" // the session after /new, /resume or /fork
)

const (
	piUnchecked = `{"ask":"mh asks the user, since it couldn't check this push: its config or the task's can't be loaded."}`
	piUnread    = `{"ask":"mh asks the user, since it couldn't check this command."}`
)

type piFixture struct{ harnessFixture }

func setupPi(t testing.TB) piFixture { return piIn(setup(t)) }

// piIn sends the extension's payloads for f's task and process.
func piIn(f *fixture) piFixture { return piFixture{harnessFixture{f, "pi", piEvent}} }

func piEvent(name string) string {
	for event := range pipelines {
		if strings.HasPrefix(name, event+"-") {
			return event
		}
	}
	return gateEvent
}

func piTranscript(id string) string {
	stamp := map[string]string{piMain: "2026-12-20T18-00-00-000Z", piNext: "2026-12-20T18-05-00-000Z"}[id]
	return "/home/user/.pi/agent/sessions/--home-user-tasks-demo--/" + stamp + "_" + id + ".jsonl"
}

func (f piFixture) started(id, role, source string) string {
	return fmt.Sprintf(`%c session.started {"harness":"pi","role":%q,"source":%q,"transcript":%q,"pid":%d,"pane":"%%12"}`,
		id[0], role, source, piTranscript(id), f.h.pid)
}

func (f piFixture) wantOut(name, want string) {
	f.t.Helper()
	if out := f.call(name); out != want+"\n" {
		f.t.Errorf("%s printed\n%swant\n%s", name, out, want)
	}
}

func TestPiSession(t *testing.T) {
	f := setupPi(t)
	f.quiet("session-start-startup")
	f.wantLog(f.started(piMain, "coordinator", "startup"), claimed1)
	p, err := procx.Get(f.h.pid)
	if err != nil {
		t.Fatal(err)
	}
	want := session.Record{
		ID: piMain, Harness: "pi", Role: "coordinator", MHLaunched: true, Started: t0, Source: "startup",
		Transcript: piTranscript(piMain), Cwd: f.dir, PID: f.h.pid, PIDStart: p.Start, TmuxPane: "%12",
		Activity: session.Idle, ActivitySince: t0,
	}
	if got := f.load(piMain); *got != want {
		t.Errorf("got  %+v\nwant %+v", *got, want)
	}

	// A prompt, and then a run's output that wakes pi.
	for _, prompt := range []string{"prompt-submit-user", "prompt-submit-wake"} {
		f.quiet(prompt)
		f.wantState(piMain, session.Working, true)
		before := tree(t, f.dir)
		f.quiet("post-tool-agent-start")
		if after := tree(t, f.dir); after != before {
			t.Errorf("a model run in the turn wrote\n%safter\n%s", after, before)
		}
		f.quiet("stop-completed")
		f.wantState(piMain, session.Idle, false)
		if r := f.load(piMain); r.Subagents != 0 || !r.SubagentsKnown {
			t.Errorf("idle: %+v", r)
		}
		f.wantLog(turnEnded1)
	}

	// pi goes on by itself with a message that was queued.
	f.quiet("post-tool-agent-start")
	f.wantState(piMain, session.Working, true)
	f.quiet("stop-completed")
	f.wantLog(turnEnded1)

	f.quiet("session-end-quit")
	if r := f.load(piMain); running(r) || r.EndReason != "quit" {
		t.Errorf("after the end: %+v", r)
	}
	f.wantLog(`1 session.ended {"reason":"quit"}`)
}

func TestPiTranscriptPath(t *testing.T) {
	for given, want := range map[string]string{
		".pi/sessions/s.jsonl": "<task>/.pi/sessions/s.jsonl", // with a relative sessionDir
		"../s.jsonl":           "<tasks>/s.jsonl",
		"":                     "", // with --no-session
	} {
		f := setupPi(t)
		want = strings.NewReplacer("<task>", f.dir, "<tasks>", filepath.Dir(f.dir)).Replace(want)
		f.quiet("session-start-startup", piTranscript(piMain), given)
		if got := f.load(piMain).Transcript; got != want {
			t.Errorf("%q was recorded as %q, want %q", given, got, want)
		}
		f.wantLog(strings.Replace(f.started(piMain, "coordinator", "startup"), piTranscript(piMain), want, 1), claimed1)
	}
}

// /new, /resume and /fork end the session, and go on with another one in the
// same process.
func TestPiNextSession(t *testing.T) {
	for name, source := range map[string]string{"new": "clear", "resume": "resume", "fork": "resume"} {
		t.Run(name, func(t *testing.T) {
			f := setupPi(t)
			f.quiet("session-start-startup")
			f.wantLog(f.started(piMain, "coordinator", "startup"), claimed1)
			f.env["MH_ROLE"] = "" // the role comes from the process's previous session
			f.now = t0.Add(time.Minute)
			f.quiet("session-end-new", `"reason":"new"`, `"reason":"`+name+`"`)
			f.quiet("session-start-" + name)
			f.wantLog(`1 session.ended {"reason":"`+name+`"}`, f.started(piNext, "coordinator", source), claimed3)
			f.wantState(piNext, session.Idle, false)
		})
	}
}

func TestPiReload(t *testing.T) {
	f := setupPi(t)
	f.quiet("session-start-startup")
	f.quiet("prompt-submit-user")
	f.quiet("stop-completed")
	before := tree(t, f.dir)
	f.now = t0.Add(time.Minute)
	f.quiet("session-end-reload")
	f.quiet("session-start-reload")
	if after := tree(t, f.dir); after != before {
		t.Errorf("wrote\n%safter\n%s", after, before)
	}
}

func TestPiCompact(t *testing.T) {
	f := setupPi(t)
	f.quiet("session-start-startup")
	f.wantLog(f.started(piMain, "coordinator", "startup"), claimed1)
	for _, inTurn := range []bool{false, true} { // /compact, and an automatic compaction
		activity := session.Idle
		if inTurn {
			activity = session.Working
			f.quiet("prompt-submit-user")
		}
		f.wantOut("session-start-compact", `{"context":"`+reload+`"}`)
		f.wantState(piMain, activity, inTurn)
		f.wantLog(f.started(piMain, "coordinator", "compact"))
	}
}

func TestPiExtraSession(t *testing.T) {
	f := setupPi(t)
	f.quiet("session-start-startup")
	other := piIn(f.other(true))
	const notice = `{"context":"Another coordinator is live for the mh task ` + "`demo-fix-foo`"
	if out := other.call("session-start-startup", piMain, piNext); !strings.HasPrefix(out, notice) || !strings.HasSuffix(out, "\"}\n") {
		t.Errorf("printed %s", out)
	}
	if r := f.load(piNext); r.Role != session.RoleExtra {
		t.Errorf("role %q", r.Role)
	}
}

func TestPiPromptContext(t *testing.T) {
	f := setupPi(t)
	f.quiet("session-start-startup")
	f.edit("task.md", "one\n")
	f.quiet("prompt-submit-user")
	f.quiet("stop-completed")
	f.wantLog(f.started(piMain, "coordinator", "startup"), claimed1, turnEnded1)

	f.markRoles()
	f.edit("task.md", "two\n")
	out := f.call("prompt-submit-wake")
	if want := `{"context":"` + session.RolesNotice + `\nThe user changed task.md since your last completed turn:\n\n`; !strings.HasPrefix(out, want) ||
		!strings.Contains(out, `\n-one\n+two`) || !strings.HasSuffix(out, "\"}\n") {
		t.Errorf("printed %s", out)
	}
	f.wantLog(`1 docs.edited {"files":["task.md"]}`)
}

func TestPiBlock(t *testing.T) {
	f := setupPi(t)
	f.quiet("session-start-startup")
	f.quiet("prompt-submit-user")
	f.wantLog(f.started(piMain, "coordinator", "startup"), claimed1)
	f.progress("---\nphase: building\n---\n")
	const problem = `progress.md front matter, line 2: unknown phase \"building\"; use one of outline, design, ` +
		`awaiting-approval, implementing, delivering, rollout, done`
	const invalid = `1 frontmatter.invalid {"errors":["` + problem + `"]}`
	f.wantOut("stop-completed", `{"block":"`+problem+`\nFix the front matter in progress.md, then end your turn."}`)
	f.wantState(piMain, session.Working, true)
	f.wantLog(invalid)
	f.quiet("post-tool-agent-start")
	f.quiet("stop-continued")
	f.wantState(piMain, session.Idle, false)
	f.wantLog(invalid, turnEnded1)
}

func TestPiPhaseReminder(t *testing.T) {
	f := setupPi(t)
	f.quiet("session-start-startup")
	f.quiet("prompt-submit-user")
	f.fixture.load("design", piMain)
	f.phase("implementing")
	if out := f.call("stop-completed"); !strings.HasPrefix(out, `{"block":"`+reminder("implementing")+` Here they are:\n\n<!-- mh role coordinator, mh `) {
		t.Errorf("printed %s", out)
	}
	f.wantLoaded("implementing", piMain, f.now)
	f.quiet("stop-continued")
}

func TestPiAborted(t *testing.T) {
	for _, name := range []string{"stop-error", "turn-aborted-esc"} {
		f := setupPi(t)
		f.quiet("session-start-startup")
		f.quiet("prompt-submit-user")
		f.wantLog(f.started(piMain, "coordinator", "startup"), claimed1)
		f.progress(badFM)
		f.quiet(name)
		f.wantState(piMain, session.Idle, false)
		f.wantLog()
	}
}

func TestPiGateDialog(t *testing.T) {
	f := setupPi(t)
	f.quiet("session-start-startup")
	f.quiet("prompt-submit-user")
	f.wantLog(f.started(piMain, "coordinator", "startup"), claimed1)
	before := tree(t, f.dir)
	f.wantOut("pre-tool-gated", "{\"ask\":\"mh asks the user before every `mh task land`.\"}")
	f.wantOut("pre-tool-push", "{\"ask\":\"mh asks the user before every `git push`.\"}")
	f.quiet("pre-tool-not-gated")
	if after := tree(t, f.dir); after != before {
		t.Errorf("wrote\n%safter\n%s", after, before)
	}

	f.quiet("notification-dialog-open")
	f.wantState(piMain, session.Permission, true)
	if r := f.load(piMain); r.PromptTool != "bash" || r.SubagentPrompt() {
		t.Errorf("the prompt's record: %+v", r)
	}
	f.wantLog("1 permission.requested {\"message\":\"mh asks the user before every `mh task land`.\",\"tool\":\"bash\"}")
	f.quiet("post-tool-dialog-closed")
	f.wantState(piMain, session.Working, true)
	if r := f.load(piMain); r.PromptTool != "" {
		t.Errorf("the closed prompt's record: %+v", r)
	}
	f.wantLog()
}

func TestPiUncheckedPush(t *testing.T) {
	f := setupPi(t)
	f.wantOut("pre-tool-push-unchecked", "{\"ask\":\"mh asks the user before every `git push`.\"}")
	f.log = "pre-tool " + piMain + ": "
	write(t, f.e.ConfigFile, "[paths")
	f.wantOut("pre-tool-push-unchecked", piUnchecked)
	f.quiet("pre-tool-not-gated")
}

func TestPiEmptyCommand(t *testing.T) {
	f := setupPi(t)
	f.quiet("pre-tool-not-gated", "make test", "")
}

func TestPiWithoutSession(t *testing.T) {
	f := setupPi(t)
	f.log = "stop -: the payload has no usable session_id"
	f.quiet("stop-completed", `"session_id":"`+piMain+`",`, "")
	if _, err := os.Stat(f.meta("sessions")); !os.IsNotExist(err) {
		t.Errorf("a session was recorded: %v", err)
	}
}
