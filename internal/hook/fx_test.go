package hook

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
)

// What the payloads in testdata/fx hold. They were recorded with fx
// 0.0.21-3653e26 (dev), and their paths, IDs, commands and texts replaced.
// StopFailure.json is put together from Interrupt.json, since no probe saw one.
const (
	fxMain = "111111111111"
	fxNext = "333333333333" // the conversation after /clear
)

// fxEvents maps fx's events to mh's, as in the task's hook file.
var fxEvents = map[string]string{
	"SessionStart": "session-start", "SessionEnd": "session-end", "UserPromptSubmit": "prompt-submit",
	"PreModelRequest": "model-call", "PreToolUse": gateEvent, "PermissionRequest": "permission-request",
	"PostToolUse": "post-tool", "PostToolBatch": "post-tool", "Stop": "stop", "StopFailure": "turn-aborted",
	"Interrupt": "turn-aborted", "PostCompact": "compacted",
}

type fxFixture struct {
	harnessFixture
	stub string // the folder of the stand-in for fx
}

// setupFx has fx list the main session, without subagents.
func setupFx(t testing.TB) fxFixture {
	f := fxFixture{harnessFixture{setup(t), "fx", fxEvent}, t.TempDir()}
	path := filepath.Join(f.stub, "fx")
	write(t, path, "#!/bin/sh\necho \"$PWD $*\" >> '"+f.stub+"/calls'\n. '"+f.stub+"/answer'\n")
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", f.stub+string(os.PathListSeparator)+os.Getenv("PATH"))
	f.agents("")
	return f
}

func fxEvent(name string) string {
	event, _, _ := strings.Cut(name, "-")
	return fxEvents[event]
}

// agents sets the subagents that fx lists for the main session.
func (f fxFixture) agents(list string) {
	f.t.Helper()
	f.answer(`cat <<'EOF'
{"kind":"live_sessions","sessions":[
{"id":"444444444444","state":"working","pid":1,"agents":[{"id":"555555555555","state":"working","agents":[]}]},
{"id":"` + fxMain + `","state":"working","pid":2,"agents":[` + list + `]}]}
EOF
`)
}

// answer sets what fx does, as a shell script.
func (f fxFixture) answer(script string) {
	f.t.Helper()
	write(f.t, filepath.Join(f.stub, "answer"), script)
}

// calls returns fx's calls since the last time.
func (f fxFixture) calls() string {
	f.t.Helper()
	path := filepath.Join(f.stub, "calls")
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	} else if err != nil {
		f.t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func (f fxFixture) started(id, source string) string {
	return fmt.Sprintf(`%c session.started {"harness":"fx","role":"coordinator","source":%q,"transcript":"","pid":%d,"pane":"%%12"}`,
		id[0], source, f.h.pid)
}

func (f fxFixture) wantSubagents(n int, known bool) {
	f.t.Helper()
	if r := f.load(fxMain); r.Subagents != n || r.SubagentsKnown != known {
		f.t.Errorf("%d subagents, known: %v; want %d, %v", r.Subagents, r.SubagentsKnown, n, known)
	}
}

func fxContext(event, text string) string {
	return `{"hookSpecificOutput":{"hookEventName":"` + event + `","additionalContext":"` + text + `"}}` + "\n"
}

func TestFxSession(t *testing.T) {
	f := setupFx(t)
	f.quiet("SessionStart-startup")
	f.wantLog(f.started(fxMain, "startup"), claimed1)
	p, err := procx.Get(f.h.pid)
	if err != nil {
		t.Fatal(err)
	}
	want := session.Record{
		ID: fxMain, Harness: "fx", Role: "coordinator", MHLaunched: true, Started: t0, Source: "startup",
		Cwd: f.dir, PID: f.h.pid, PIDStart: p.Start, TmuxPane: "%12", Activity: session.Idle, ActivitySince: t0,
	}
	if got := f.load(fxMain); *got != want {
		t.Errorf("got  %+v\nwant %+v", *got, want)
	}

	f.quiet("UserPromptSubmit")
	f.wantState(fxMain, session.Working, true)
	if err := os.Remove(f.meta("sessions", "lock")); err != nil {
		t.Fatal(err)
	}
	before := tree(t, f.dir)
	for _, name := range []string{"PreModelRequest", "PreToolUse", "PostToolUse", "PostToolBatch"} {
		f.quiet(name)
	}
	if after := tree(t, f.dir); after != before {
		t.Errorf("calls in mid-turn wrote\n%safter\n%s", after, before)
	}
	if calls := f.calls(); calls != "" {
		t.Errorf("fx was called before the turn's end: %s", calls)
	}
	f.quiet("Stop")
	f.wantState(fxMain, session.Idle, false)
	f.wantSubagents(0, true)
	if got, want := f.calls(), f.dir+" sessions --live --json\n"; got != want {
		t.Errorf("fx's calls: %q, want %q", got, want)
	}
	f.wantLog(turnEnded1)
}

// A turn that a subagent's report starts has no prompt.
func TestFxSubagentReport(t *testing.T) {
	f := setupFx(t)
	f.quiet("SessionStart-startup")
	f.edit("task.md", "one\n")
	f.quiet("UserPromptSubmit")
	f.agents(`{"name":"worker","id":"222222222222","state":"working","agents":[{"id":"666666666666","state":"working","agents":[]}]},
{"name":"done","id":"777777777777","state":"idle","agents":[{"id":"888888888888","state":"working"}]}`)
	f.quiet("Stop")
	f.wantState(fxMain, session.Idle, false)
	f.wantSubagents(3, true)

	f.markRoles()
	f.edit("task.md", "two\n")
	f.quiet("PreModelRequest-subagent-report")
	f.wantState(fxMain, session.Working, true)
	if !f.load(fxMain).RolesChanged {
		t.Error("the notice about the roles was used up by an event that can't carry it")
	}
	f.agents("")
	if out := f.call("Stop"); out != `{"decision":"block","reason":"`+session.RolesNotice+`"}`+"\n" {
		t.Errorf("printed %s", out)
	}
	f.quiet("Stop-after-block")
	f.wantSubagents(0, true)
	f.wantLog(f.started(fxMain, "startup"), claimed1, turnEnded1, turnEnded1)
}

func TestFxPromptContext(t *testing.T) {
	f := setupFx(t)
	f.quiet("SessionStart-startup")
	f.edit("task.md", "one\n")
	f.quiet("UserPromptSubmit")
	f.quiet("Stop")
	f.wantLog(f.started(fxMain, "startup"), claimed1, turnEnded1)

	f.markRoles()
	f.edit("task.md", "two\n")
	out := f.call("UserPromptSubmit")
	want := strings.TrimSuffix(fxContext("UserPromptSubmit", session.RolesNotice+`\nThe user changed task.md since your last completed turn:\n\n`), "\"}}\n")
	if !strings.HasPrefix(out, want) || !strings.Contains(out, `\n-one\n+two`) || !strings.HasSuffix(out, "\"}}\n") {
		t.Errorf("printed %s", out)
	}
	f.wantLog(`1 docs.edited {"files":["task.md"]}`)

	// What changes in mid-turn is the coordinator's own work.
	f.edit("task.md", "three\n")
	f.quiet("UserPromptSubmit")
	f.wantLog()
}

func TestFxSubagentsUnknown(t *testing.T) {
	old := fxTimeout
	t.Cleanup(func() { fxTimeout = old })
	for name, tt := range map[string]struct{ script, log string }{
		"fails":             {"exit 1", "stop " + fxMain + ": asking fx for its live sessions: exit status 1"},
		"hangs":             {"exec sleep 60", "stop " + fxMain + ": asking fx for its live sessions: context deadline exceeded"},
		"not JSON":          {"echo no sessions", "asking fx for its live sessions: invalid character"},
		"other kind":        {`echo '{"kind":"sessions","sessions":[]}'`, "the answer isn't a list of live sessions"},
		"not listed":        {`echo '{"kind":"live_sessions","sessions":[]}'`, ""},
		"other state":       {`echo '{"kind":"live_sessions","sessions":[{"id":"` + fxMain + `","agents":[{"state":"working"},{"state":"waiting"}]}]}'`, ""},
		"other state below": {`echo '{"kind":"live_sessions","sessions":[{"id":"` + fxMain + `","agents":[{"state":"idle","agents":[{"state":"waiting"}]}]}]}'`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := setupFx(t)
			f.quiet("UserPromptSubmit")
			f.quiet("Stop")
			f.wantSubagents(0, true)
			f.quiet("UserPromptSubmit")
			if name == "hangs" {
				fxTimeout = 50 * time.Millisecond
				defer func() { fxTimeout = old }()
			}
			f.log = tt.log
			f.answer(tt.script + "\n")
			f.quiet("Stop")
			f.wantState(fxMain, session.Idle, false)
			f.wantSubagents(0, false)
		})
	}
}

func TestFxBlock(t *testing.T) {
	f := setupFx(t)
	f.quiet("SessionStart-startup")
	f.quiet("UserPromptSubmit")
	f.wantLog(f.started(fxMain, "startup"), claimed1)
	f.progress("---\nphase: building\n---\n")
	const problem = `progress.md front matter, line 2: unknown phase \"building\"; use one of outline, design, ` +
		`awaiting-approval, implementing, delivering, rollout, done`
	const invalid = `1 frontmatter.invalid {"errors":["` + problem + `"]}`
	if out := f.call("Stop"); out != `{"decision":"block","reason":"`+problem+`\nFix the front matter in progress.md, then end your turn."}`+"\n" {
		t.Errorf("printed %s", out)
	}
	f.wantState(fxMain, session.Working, true)
	f.wantLog(invalid)
	f.quiet("PreModelRequest")
	f.quiet("Stop-after-block")
	f.wantState(fxMain, session.Idle, false)
	f.wantLog(invalid, turnEnded1)
}

func TestFxPhaseReminder(t *testing.T) {
	f := setupFx(t)
	f.quiet("SessionStart-startup")
	f.quiet("UserPromptSubmit")
	f.fixture.load("design", fxMain)
	f.phase("implementing")
	if out := f.call("Stop"); !strings.HasPrefix(out, `{"decision":"block","reason":"`+reminder("implementing")+` Here they are:\n\n<!-- mh role coordinator, mh `) {
		t.Errorf("printed %s", out)
	}
	f.wantLoaded("implementing", fxMain, f.now)
	if got, want := f.calls(), f.dir+" sessions --live --json\n"; got != want { // checking the generated files doesn't run fx
		t.Errorf("fx's calls: %q, want %q", got, want)
	}
	f.quiet("Stop-after-block")
}

func TestFxPermissionPrompt(t *testing.T) {
	for name, closing := range map[string][]string{"yes": {"PostToolUse", "PostToolBatch"}, "no": {"PostToolBatch"}} {
		t.Run(name, func(t *testing.T) {
			f := setupFx(t)
			f.quiet("SessionStart-startup")
			f.quiet("UserPromptSubmit")
			f.wantLog(f.started(fxMain, "startup"), claimed1)
			f.quiet("PermissionRequest")
			f.wantState(fxMain, session.Permission, true)
			if r := f.load(fxMain); r.PromptTool != "shell" || r.SubagentPrompt() {
				t.Errorf("the prompt's record: %+v", r)
			}
			f.wantLog(`1 permission.requested {"message":"","tool":"shell"}`)
			for _, name := range closing {
				f.quiet(name)
				f.wantState(fxMain, session.Working, true)
			}
			f.quiet("Stop")
			f.wantLog(turnEnded1)
		})
	}
}

func TestFxAborted(t *testing.T) {
	for _, name := range []string{"Interrupt", "StopFailure"} {
		f := setupFx(t)
		f.quiet("SessionStart-startup")
		f.quiet("UserPromptSubmit")
		f.wantLog(f.started(fxMain, "startup"), claimed1)
		f.progress(badFM)
		f.quiet(name)
		f.wantState(fxMain, session.Idle, false)
		f.wantSubagents(0, false)
		f.wantLog()
	}
}

func TestFxClear(t *testing.T) {
	f := setupFx(t)
	f.quiet("SessionStart-startup")
	f.wantLog(f.started(fxMain, "startup"), claimed1)
	f.env["MH_ROLE"] = "" // the role comes from the process's previous session
	f.now = t0.Add(time.Minute)
	f.quiet("SessionEnd-clear")
	f.quiet("SessionStart-after-clear")
	f.wantState(fxNext, session.Idle, false)
	f.wantLog(`1 session.ended {"reason":"other"}`, f.started(fxNext, "startup"), claimed3)
	f.quiet("SessionEnd-exit")
	f.wantLog(`3 session.ended {"reason":"exit"}`)
}

func TestFxCompact(t *testing.T) {
	f := setupFx(t)
	f.quiet("SessionStart-startup")
	f.quiet("UserPromptSubmit")
	f.quiet("Stop")
	f.wantLog(f.started(fxMain, "startup"), claimed1, turnEnded1)

	f.agents(`{"id":"222222222222","state":"working"}`)
	f.quiet("PostCompact")
	f.wantState(fxMain, session.Idle, false)
	f.wantSubagents(1, true)

	// The turn that the subagent's report starts can't be told if it calls no tool,
	// or if none of its calls succeeds: then only PostToolBatch comes.
	f.quiet("PreModelRequest-subagent-report")
	f.quiet("PostToolUse-subagent")
	f.quiet("PostToolBatch")
	f.quiet("Stop")
	if !f.load(fxMain).Reload {
		t.Error("the reminder is lost")
	}
	if out := f.call("UserPromptSubmit"); out != fxContext("UserPromptSubmit", reload) {
		t.Errorf("printed %s", out)
	}
	f.quiet("Stop")
	f.quiet("UserPromptSubmit")
	f.wantLog(turnEnded1, turnEnded1)
}

// The first tool call that succeeds has the reminder, and nothing else.
func TestFxReloadAfterTool(t *testing.T) {
	f := setupFx(t)
	f.quiet("SessionStart-startup")
	f.edit("task.md", "one\n")
	f.quiet("UserPromptSubmit")
	f.quiet("Stop")
	f.wantLog(f.started(fxMain, "startup"), claimed1, turnEnded1)
	f.quiet("PostCompact")
	f.calls()
	f.quiet("PreModelRequest-subagent-report")
	f.edit("task.md", "two\n")
	f.markRoles()
	loadPaths = func() (config.Paths, error) { t.Error("the config was loaded"); return config.Paths{}, nil }
	t.Cleanup(func() { loadPaths = config.LoadPaths })
	if out := f.call("PostToolUse"); out != fxContext("PostToolUse", reload) {
		t.Errorf("printed %s", out)
	}
	if r := f.load(fxMain); r.Reload || !r.RolesChanged {
		t.Errorf("reload: %v, roles changed: %v", r.Reload, r.RolesChanged)
	}
	f.wantState(fxMain, session.Working, true)

	before := tree(t, f.dir)
	f.quiet("PostToolBatch")
	f.quiet("PostToolUse")
	if after := tree(t, f.dir); after != before {
		t.Errorf("later calls wrote\n%safter\n%s", after, before)
	}
	if calls := f.calls(); calls != "" {
		t.Errorf("fx was called: %s", calls)
	}
	f.wantLog()
}

func TestFxResume(t *testing.T) {
	// A turn that was cut off goes on at once, without a prompt, and as a new start.
	for source, next := range map[string]string{"resume": "UserPromptSubmit", "startup": "PreModelRequest"} {
		f := setupFx(t)
		f.quiet("SessionStart-startup")
		f.quiet("UserPromptSubmit")
		f.wantLog(f.started(fxMain, "startup"), claimed1)
		again := fxFixture{harnessFixture{f.relaunched(), "fx", fxEvent}, f.stub}
		again.quiet("SessionStart-" + source)
		again.wantState(fxMain, session.Idle, false)
		again.quiet(next)
		again.wantState(fxMain, session.Working, true)
		if r := again.load(fxMain); r.PID != again.h.pid || r.Role != session.RoleCoordinator {
			t.Errorf("%s: %+v", source, r)
		}
		again.quiet("Stop")
	}
}

// fx restarts itself for an update, in the same process and conversation. The
// events and their order are from a real session.
func TestFxRestart(t *testing.T) {
	f := setupFx(t)
	restart := func() {
		t.Helper()
		f.quiet("SessionEnd-exit", fxNext, fxMain)
		if r := f.load(fxMain); !r.Restarted() || session.Coordinator([]*session.Record{r}) == nil {
			t.Errorf("not running after a restart: %+v", r)
		}
	}
	const exited = `1 session.ended {"reason":"exit"}`
	f.quiet("SessionStart-startup")
	f.quiet("UserPromptSubmit")
	f.quiet("Stop")
	restart()
	f.wantLog(f.started(fxMain, "startup"), claimed1, turnEnded1, exited)

	// A second session doesn't get the role meanwhile.
	h := f.h
	f.h = startHarness(t)
	if out := f.call("SessionStart-startup", fxMain, "999999999999"); !strings.Contains(out, "Another coordinator is live") {
		t.Errorf("a second session was told %s", out)
	}
	f.h = h
	f.wantLog(`9 session.started {"harness":"fx","role":"extra","source":"startup","transcript":"","pid":` + fmt.Sprint(f.load("999999999999").PID) + `,"pane":"%12"}`)

	// The next prompt reopens the record. The session has kept the role.
	f.quiet("SessionStart-resume")
	f.wantState(fxMain, session.Idle, false)
	f.quiet("UserPromptSubmit")
	f.wantState(fxMain, session.Working, true)
	f.wantLog(f.started(fxMain, "resume"))

	// In the middle of a turn. That it goes on with a model call is a guess.
	restart()
	if r := f.load(fxMain); r.Activity != session.Working {
		t.Errorf("the activity is %s", r.Activity)
	}
	f.quiet("PreModelRequest")
	f.wantState(fxMain, session.Working, true)
	f.quiet("Stop")
	f.wantLog(exited, f.started(fxMain, ""), turnEnded1)

	// Events that don't reopen the record still count. That they can come first is a guess too.
	wantOpen := func(name, activity, tool string, inTurn bool) {
		t.Helper()
		if r := f.load(fxMain); !r.Restarted() || r.Activity != activity || r.PromptTool != tool || r.InTurn != inTurn {
			t.Errorf("after %s: %+v", name, r)
		}
	}
	f.quiet("UserPromptSubmit")
	restart()
	f.quiet("PermissionRequest")
	wantOpen("a permission prompt", session.Permission, "shell", false)
	f.quiet("PostToolUse")
	wantOpen("the answer", session.Working, "", true)
	f.quiet("Interrupt")
	wantOpen("Esc", session.Idle, "", false)
	f.wantSubagents(0, false)
	f.quiet("PreModelRequest-subagent-report")
	f.wantState(fxMain, session.Working, true)
	restart()
	f.quiet("Interrupt")
	wantOpen("Esc at once", session.Idle, "", false)

	// /clear before the next prompt, whether or not fx reports the end again.
	f.quiet("SessionEnd-clear")
	if r := f.load(fxMain); r.Live() {
		t.Errorf("running after /clear: %+v", r)
	}
	f.quiet("SessionStart-resume")
	restart()
	f.quiet("SessionStart-after-clear")
	if r := f.load(fxMain); r.Live() {
		t.Errorf("running next to the conversation that replaced it: %+v", r)
	}
	if r := f.load(fxNext); r.Role != session.RoleCoordinator {
		t.Errorf("%+v", r)
	}
}

// The hooks were trusted when the session already ran.
func TestFxMissedStart(t *testing.T) {
	for _, name := range []string{"UserPromptSubmit", "PreModelRequest-subagent-report"} {
		f := setupFx(t)
		f.quiet(name)
		f.wantState(fxMain, session.Working, true)
		f.wantLog(f.started(fxMain, ""), claimed1)
	}
}

// The user's edits since the last snapshot, here one of an earlier coordinator's.
func TestFxMissedStartWithEdits(t *testing.T) {
	f := setupFx(t)
	f.quiet("SessionStart-startup")
	f.edit("task.md", "one\n")
	f.quiet("UserPromptSubmit")
	f.quiet("Stop")
	next := fxFixture{harnessFixture{f.relaunched(), "fx", fxEvent}, f.stub}
	next.edit("task.md", "two\n")
	if out := next.call("UserPromptSubmit", fxMain, fxNext); !strings.Contains(out, "The user changed task.md since your last completed turn:") || !strings.Contains(out, `\n-one\n+two`) {
		t.Errorf("printed %s", out)
	}
	next.wantState(fxNext, session.Working, true)
}

func TestFxExtraSession(t *testing.T) {
	f := setupFx(t)
	f.quiet("SessionStart-startup")
	const notice = "Another coordinator is live for the mh task `demo-fix-foo`"
	for name, prints := range map[string]bool{"SessionStart-startup": true, "UserPromptSubmit": true, "PreModelRequest": false} {
		other := fxFixture{harnessFixture{f.other(true), "fx", fxEvent}, f.stub}
		out := other.call(name, fxMain, fxNext)
		event, _, _ := strings.Cut(name, "-")
		if want := strings.TrimSuffix(fxContext(event, notice), "\"}}\n"); prints && !strings.HasPrefix(out, want) || !prints && out != "" {
			t.Errorf("%s printed %s", name, out)
		}
		if r := f.load(fxNext); r.Role != session.RoleExtra {
			t.Errorf("%s: role %q", name, r.Role)
		}
		other.quiet("UserPromptSubmit", fxMain, fxNext) // a notice that the first call dropped is lost
		if err := os.Remove(f.meta("sessions", fxNext+".toml")); err != nil {
			t.Fatal(err)
		}
	}
}

// A subagent's calls come from the same process, with an ID of its own.
func TestFxSubagentCalls(t *testing.T) {
	names := []string{"PreModelRequest-subagent", "PermissionRequest-subagent", "PostToolUse-subagent", "PostToolBatch-subagent"}
	f := setupFx(t)
	for _, name := range names { // without any record
		f.quiet(name)
	}
	if _, err := os.Stat(f.meta("sessions")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a session was recorded: %v", err)
	}
	f.quiet("SessionStart-startup")
	f.quiet("UserPromptSubmit")
	f.quiet("PermissionRequest")
	before := tree(t, f.dir)
	for _, name := range names {
		f.quiet(name)
	}
	// fx sends none of these for a subagent, but they would do the most harm.
	for _, name := range []string{"SessionStart-startup", "SessionEnd-clear", "Stop", "Interrupt", "PostCompact"} {
		f.quiet(name, `"fx_surface":"interactive"`, `"fx_surface":"subagent","agent_id":"1"`)
	}
	if after := tree(t, f.dir); after != before {
		t.Errorf("a subagent's calls wrote\n%safter\n%s", after, before)
	}
	if calls := f.calls(); calls != "" {
		t.Errorf("fx was called: %s", calls)
	}
}

func TestFxSessionIDs(t *testing.T) {
	for _, id := range []string{"_1b2C3d4E5f", "-1b2C3d4E5f"} {
		f := setupFx(t)
		for _, name := range []string{"SessionStart-startup", "UserPromptSubmit", "PreModelRequest", "Stop"} {
			f.quiet(name, fxMain, id)
		}
		f.wantState(id, session.Idle, false)
	}
}

func TestFxGate(t *testing.T) {
	f := setupFx(t)
	before := tree(t, f.dir)
	const answer = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"%s","permissionDecisionReason":"%s"}}` + "\n"
	const reason = "mh asks the user before every `mh task land`."
	for _, role := range []string{"coordinator", "", "builder"} {
		f.env["MH_ROLE"] = role
		if out, want := f.call("PreToolUse", "make test", land), fmt.Sprintf(answer, "ask", reason); out != want {
			t.Errorf("printed %s, want %s", out, want)
		}
		want := fmt.Sprintf(answer, "deny", reason+" Only the coordinator runs this, after the user's yes.")
		if out := f.call("PreToolUse-subagent", "make test", land); out != want {
			t.Errorf("a subagent got %s, want %s", out, want)
		}
		want = fmt.Sprintf(answer, "deny", reason+" Nobody can be asked in this run.")
		if out := f.call("PreToolUse-ask", "make test", land); out != want {
			t.Errorf("fx ask got %s, want %s", out, want)
		}
		// Without a surface, it counts as the coordinator's.
		if out, want := f.call("PreToolUse-ask", "make test", land, `"fx_surface":"ask",`, ""), fmt.Sprintf(answer, "ask", reason); out != want {
			t.Errorf("without a surface: %s, want %s", out, want)
		}
		f.quiet("PreToolUse")
		f.quiet("PreToolUse-ask")
		f.quiet("PreToolUse-subagent")
	}
	if after := tree(t, f.dir); after != before {
		t.Errorf("wrote\n%safter\n%s", after, before)
	}
}

// Whatever the action is, a command counts. A call without one is no error,
// which the empty hooks.log checks.
func TestFxGateWithoutCommand(t *testing.T) {
	f := setupFx(t)
	f.quiet("PreToolUse-other-tool", "make test", land)
	f.quiet("PreToolUse-other-tool", `"action":"message"`, `"command":"mh task land"`)
	f.quiet("PreToolUse", `"command":"make test",`, "")
	f.quiet("PreToolUse", `"make test"`, "null")
	f.quiet("PreToolUse", `"command":"make test"`, `"text":"mh task land"`, `"action":"run"`, `"action":"other"`)
	if out := f.call("PreToolUse", "make test", land, `"action":"run"`, `"action":"other"`); !strings.Contains(out, `"ask"`) {
		t.Errorf("printed %q for a command of another action", out)
	}
}
