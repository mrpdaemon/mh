package hook

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/history"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
)

// What the payloads in testdata/agy hold. They were recorded with agy 1.6.4,
// and their paths, IDs and prompts replaced. PreToolUse*.json are put together
// from agy's documentation and what a probe with 1.6.4 saw.
const (
	agyMain  = "11111111-1111-4111-8111-111111111111"
	agySub   = "22222222-2222-4222-8222-222222222222"
	agyNext  = "33333333-3333-4333-8333-333333333333" // the conversation after /clear
	agyCwd   = "/home/user/tasks/demo"
	agyFirst = "Do the first thing." // the prompt in most of them

	agyClaimed = `session.claimed {"role":"coordinator"}`
	replaced   = "This conversation was replaced by a newer one in the same window, which now coordinates the mh task `demo-fix-foo`. " +
		"Only background work has woken it. Start nothing, change nothing, and end your turn."
)

type agyFixture struct{ *fixture }

func setupAgy(t testing.TB) agyFixture { return agyFixture{setup(t)} }

func (f agyFixture) payload(name string, replace ...string) string {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "agy", name+".json"))
	if err != nil {
		f.t.Fatal(err)
	}
	s := strings.TrimSuffix(string(b), "\n")
	for pair := range slices.Chunk(append([]string{agyCwd, f.dir}, replace...), 2) {
		if !strings.Contains(s, pair[0]) {
			f.t.Fatalf("%s has no %s", name, pair[0])
		}
		s = strings.ReplaceAll(s, pair[0], pair[1])
	}
	return s
}

// call sends a recorded payload to the command that hooks.json has for it.
func (f agyFixture) call(name string, replace ...string) string {
	f.t.Helper()
	kind, _, _ := strings.Cut(name, "-")
	event := map[string]string{"SessionStart": "session-start", "PreInvocation": "model-call", "PreToolUse": "pre-tool", "Stop": "stop"}[kind]
	return f.runAs("agy", event, f.payload(name, replace...))
}

func (f agyFixture) quiet(name string, replace ...string) {
	f.t.Helper()
	if out := f.call(name, replace...); out != "" {
		f.t.Errorf("%s printed %s", name, out)
	}
}

// turn sends the first model call of a turn in conversation id, whose last
// typed prompt is input.
func (f agyFixture) turn(id, input string) string {
	f.t.Helper()
	return f.call("PreInvocation-turn-start", agyMain, id, agyFirst, input)
}

func (f agyFixture) stop(id, input string) string {
	f.t.Helper()
	return f.call("Stop-idle", agyMain, id, agyFirst, input)
}

// silent checks that a call printed nothing.
func (f agyFixture) silent(out string) {
	f.t.Helper()
	if out != "" {
		f.t.Errorf("printed %s", out)
	}
}

func (f agyFixture) load(id string) *session.Record {
	f.t.Helper()
	r, err := session.Load(f.dir, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f agyFixture) wantState(id, activity string, inTurn bool) {
	f.t.Helper()
	if r := f.load(id); !running(r) || r.Activity != activity || r.InTurn != inTurn {
		f.t.Errorf("%c: activity %s, in turn %v, ended %v; want %s, %v", id[0], r.Activity, r.InTurn, r.Ended, activity, inTurn)
	}
}

func (f agyFixture) wantEnded(id string) {
	f.t.Helper()
	if r := f.load(id); running(r) || r.EndReason != session.ReasonGone {
		f.t.Errorf("%c hasn't ended as gone: %+v", id[0], r)
	}
}

// wantLog compares the log, "<first character of the session> <type> <data>"
// per event, and empties it.
func (f agyFixture) wantLog(want ...string) {
	f.t.Helper()
	l, err := events.Read(f.dir, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	var got []string
	for _, ev := range l.Events {
		got = append(got, ev.Session[:1]+" "+ev.Type+" "+string(ev.Data))
	}
	if !slices.Equal(got, want) {
		f.t.Errorf("events\n %s\nwant\n %s", strings.Join(got, "\n "), strings.Join(want, "\n "))
	}
	if err := os.Remove(f.meta(events.FileName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		f.t.Fatal(err)
	}
}

func (f agyFixture) started(id string) string {
	return fmt.Sprintf(`%c session.started {"harness":"agy","role":"coordinator","source":"","transcript":%q,"pid":%d,"pane":"%%12"}`,
		id[0], "/home/user/.gemini/antigravity-cli/brain/"+id+"/.system_generated/logs/transcript_full.jsonl", f.h.pid)
}

func injected(text string) string {
	return `{"injectSteps":[{"systemMessage":{"systemMessage":"` + strings.ReplaceAll(text, "\n", `\n`) + `"}}]}` + "\n"
}

const (
	turnEnded1 = "1 " + turnEnded
	turnEnded3 = "3 " + turnEnded
	claimed1   = "1 " + agyClaimed
	claimed3   = "3 " + agyClaimed
	gone1      = `1 session.ended {"reason":"gone"}`
	gone3      = `3 session.ended {"reason":"gone"}`
)

func TestAgySession(t *testing.T) {
	f := setupAgy(t)
	f.quiet("SessionStart-new")
	f.wantLog(f.started(agyMain), claimed1)
	p, err := procx.Get(f.h.pid)
	if err != nil {
		t.Fatal(err)
	}
	want := session.Record{
		ID: agyMain, Harness: "agy", Role: "coordinator", MHLaunched: true, Started: t0,
		Transcript: "/home/user/.gemini/antigravity-cli/brain/" + agyMain + "/.system_generated/logs/transcript_full.jsonl",
		Cwd:        f.dir, PID: f.h.pid, PIDStart: p.Start, TmuxPane: "%12", Activity: session.Idle, ActivitySince: t0,
	}
	if got := f.load(agyMain); *got != want {
		t.Errorf("got  %+v\nwant %+v", *got, want)
	}

	f.quiet("PreInvocation-turn-start")
	f.wantState(agyMain, session.Working, true)
	if err := os.Remove(f.meta("sessions", "lock")); err != nil {
		t.Fatal(err)
	}
	before := tree(t, f.dir)
	f.quiet("PreInvocation-mid-turn")
	if after := tree(t, f.dir); after != before {
		t.Errorf("a call in mid-turn wrote\n%safter\n%s", before, after)
	}
	f.quiet("Stop-idle")
	f.wantState(agyMain, session.Idle, false)
	if r := f.load(agyMain); r.Subagents != 0 || !r.SubagentsKnown {
		t.Errorf("fully idle: %+v", r)
	}
	f.wantLog(turnEnded1)

	f.turn(agyMain, "Do the second thing.")
	for _, name := range []string{"Stop-background-running", "Stop-subagent-running"} {
		f.quiet(name)
		f.wantState(agyMain, session.Idle, false)
		if f.load(agyMain).SubagentsKnown {
			t.Errorf("%s: subagents known", name)
		}
		f.wantLog(turnEnded1)
	}
	f.turn(agyMain, "Do the second thing.")
	f.quiet("PreInvocation-background-wake")
	f.wantState(agyMain, session.Working, true)
	f.wantLog()
}

func TestAgyMissedStart(t *testing.T) {
	for _, name := range []string{"PreInvocation-resumed", "PreInvocation-mid-turn"} {
		f := setupAgy(t)
		f.quiet(name)
		f.wantState(agyMain, session.Working, true)
		f.wantLog(f.started(agyMain), claimed1)
	}

	// Reopened in another process.
	f := setupAgy(t)
	f.quiet("PreInvocation-turn-start")
	f.quiet("Stop-idle")
	old := f.h
	f.h = startHarness(t)
	old.stop()
	f.wantLog(strings.Replace(f.started(agyMain), fmt.Sprint(f.h.pid), fmt.Sprint(old.pid), 1), claimed1, turnEnded1)
	f.quiet("PreInvocation-resumed")
	f.wantState(agyMain, session.Working, true)
	f.wantLog(gone1, f.started(agyMain), claimed1)

	// With the same prompt, since no other conversation replaced it. The old
	// process still runs, so nothing ends.
	f.h = startHarness(t)
	f.quiet("PreInvocation-resumed")
	f.wantState(agyMain, session.Working, true)
	f.wantLog(f.started(agyMain))
	if r := f.load(agyMain); r.PID != f.h.pid {
		t.Errorf("process %d, want %d", r.PID, f.h.pid)
	}
}

func TestAgySubagent(t *testing.T) {
	f := setupAgy(t)
	f.quiet("PreInvocation-turn-start")
	before := tree(t, f.dir)
	f.progress(badFM)
	f.quiet("SessionStart-subagent")
	f.quiet("PreInvocation-subagent")
	f.quiet("Stop-subagent")
	f.quiet("Stop-subagent", "NO_TOOL_CALL", "ERROR")
	if err := os.Remove(filepath.Join(f.dir, "progress.md")); err != nil {
		t.Fatal(err)
	}
	// The task folder's own time changed with progress.md.
	_, before, _ = strings.Cut(before, "\n")
	if _, after, _ := strings.Cut(tree(t, f.dir), "\n"); after != before {
		t.Errorf("a subagent's calls wrote\n%safter\n%s", before, after)
	}
}

func TestAgyWithoutRoot(t *testing.T) {
	f := setupAgy(t)
	f.log = "model-call -: the payload has no usable rootConversationId"
	root := `"rootConversationId":"` + agyMain + `",`
	f.progress(badFM)
	f.quiet("PreInvocation-turn-start", root, "")
	f.quiet("Stop-idle", root, "")
	f.wantLog()
	if _, err := os.Stat(f.meta("sessions")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a session was recorded: %v", err)
	}
}

func TestAgyPaths(t *testing.T) {
	f := setupAgy(t)
	f.quiet("PreInvocation-turn-start", "/home/user/", "~/")
	want := filepath.Join(f.e.Home, ".gemini", "antigravity-cli", "brain", agyMain, ".system_generated", "logs", "transcript_full.jsonl")
	if got := f.load(agyMain).Transcript; got != want {
		t.Errorf("transcript %s, want %s", got, want)
	}
}

func TestAgyBlock(t *testing.T) {
	f := setupAgy(t)
	f.quiet("PreInvocation-turn-start")
	f.wantLog(f.started(agyMain), claimed1)
	f.progress("---\nphase: building\n---\n")
	want := `{"decision":"continue","reason":"progress.md front matter, line 2: unknown phase \"building\"; use one of outline, design, ` +
		`awaiting-approval, implementing, delivering, rollout, done\nFix the front matter in progress.md, then end your turn."}` + "\n"
	if got := f.call("Stop-idle"); got != want {
		t.Errorf("printed\n%swant\n%s", got, want)
	}
	f.wantState(agyMain, session.Working, true)
	before := *f.load(agyMain)
	f.quiet("PreInvocation-after-block")
	if after := f.load(agyMain); *after != before {
		t.Errorf("the continued turn changed the record to %+v", *after)
	}
	f.quiet("Stop-after-block")
	f.wantState(agyMain, session.Idle, false)
	l, err := events.Read(f.dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, ev := range l.Events {
		types = append(types, ev.Type)
	}
	if want := []string{events.FrontmatterInvalid, events.FrontmatterInvalid, events.TurnEnded}; !slices.Equal(types, want) {
		t.Errorf("events %q, want %q", types, want)
	}
}

func TestAgyPhaseReminder(t *testing.T) {
	f := setupAgy(t)
	f.quiet("PreInvocation-turn-start")
	f.fixture.load("design", agyMain)
	f.phase("implementing")
	got := f.call("Stop-idle")
	if !strings.HasPrefix(got, `{"decision":"continue","reason":"`+reminder("implementing")+` Here they are:\n\n<!-- mh role coordinator, mh `) ||
		!strings.HasSuffix(got, "\"}\n") {
		t.Errorf("printed %s", got)
	}
	f.wantLoaded("implementing", agyMain, f.now)
	f.quiet("Stop-after-block")
	f.quiet("Stop-idle")
}

// Neither reason was ever seen: agy's docs list them.
func TestAgyAborted(t *testing.T) {
	for _, reason := range []string{"USER_CANCELED", "ERROR"} {
		f := setupAgy(t)
		f.quiet("PreInvocation-turn-start")
		f.wantLog(f.started(agyMain), claimed1)
		f.progress(badFM)
		f.quiet("Stop-idle", "NO_TOOL_CALL", reason)
		f.wantState(agyMain, session.Idle, false)
		f.wantLog()
	}
}

func (f agyFixture) edit(name, content string) {
	f.t.Helper()
	write(f.t, filepath.Join(f.dir, name), content)
}

func TestAgyUserEdits(t *testing.T) {
	f := setupAgy(t)
	const edited = `1 docs.edited {"files":["task.md"]}`
	f.edit("task.md", "one\n")
	f.quiet("PreInvocation-turn-start")
	f.quiet("Stop-idle")
	f.wantLog(f.started(agyMain), claimed1, turnEnded1)

	f.edit("task.md", "two\n")
	const intro = `{"injectSteps":[{"systemMessage":{"systemMessage":"The user changed task.md since your last completed turn:\n\n`
	if out := f.turn(agyMain, "Go on."); !strings.HasPrefix(out, intro) || !strings.Contains(out, `\n-one\n+two`) || !strings.HasSuffix(out, "\"}}]}\n") {
		t.Errorf("printed %s", out)
	}
	f.wantLog(edited)

	// The coordinator's own edits, even when the user types something in mid-turn.
	f.edit("task.md", "three\n")
	f.quiet("PreInvocation-mid-turn", agyFirst, "Go on.")
	f.quiet("PreInvocation-mid-turn", agyFirst, "And hurry.")
	f.wantLog()

	// Esc runs no hook, so the next turn starts in one that's still open.
	f.now = t0.Add(time.Minute)
	if out := f.call("PreInvocation-after-interrupt"); !strings.Contains(out, `\n-two\n+three`) {
		t.Errorf("after an interrupt: %s", out)
	}
	f.wantState(agyMain, session.Working, true)
	f.wantLog(edited)
}

// Without invocationNum, a turn starts only when the record has none open.
func TestAgyWithoutInvocation(t *testing.T) {
	f := setupAgy(t)
	const num = `"invocationNum":0,`
	f.edit("task.md", "one\n")
	f.quiet("PreInvocation-turn-start", num, "")
	f.wantState(agyMain, session.Working, true)
	f.edit("task.md", "two\n")
	f.quiet("PreInvocation-turn-start", num, "")
	f.quiet("Stop-idle")
	f.edit("task.md", "three\n")
	if out := f.call("PreInvocation-turn-start", num, ""); !strings.Contains(out, `\n-two\n+three`) {
		t.Errorf("printed %s", out)
	}
	f.wantState(agyMain, session.Working, true)
}

func TestAgyExtraSession(t *testing.T) {
	f := setupAgy(t)
	f.quiet("PreInvocation-turn-start")
	other := agyFixture{f.other(true)}
	out := other.turn(agyNext, "Hello.")
	if want := `{"injectSteps":[{"systemMessage":{"systemMessage":"Another coordinator is live for the mh task ` + "`demo-fix-foo`"; !strings.HasPrefix(out, want) {
		t.Errorf("printed %s", out)
	}
	if r := f.load(agyNext); r.Role != session.RoleExtra {
		t.Errorf("role %q", r.Role)
	}
	f.wantState(agyMain, session.Working, true)
}

const (
	oldInput = "Do the second thing."
	newInput = "Start over."
)

// cleared is a window in which /clear left a conversation with work in the
// background, and the new one has a turn open.
func cleared(t *testing.T) agyFixture {
	t.Helper()
	f := setupAgy(t)
	f.quiet("SessionStart-new")
	f.silent(f.turn(agyMain, oldInput))
	f.quiet("Stop-background-running")
	f.wantLog(f.started(agyMain), claimed1, turnEnded1)
	f.now = f.now.Add(time.Minute)
	f.quiet("SessionStart-after-clear")
	f.silent(f.turn(agyNext, newInput))
	f.wantLog(gone1, f.started(agyNext), claimed3)
	f.wantEnded(agyMain)
	f.wantState(agyNext, session.Working, true)
	return f
}

func (f agyFixture) wake(id, input string) {
	f.t.Helper()
	before, err := session.All(f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, num := range []string{"0", "1"} {
		out := f.call("PreInvocation-background-wake", agyMain, id, oldInput, input, `"invocationNum":0`, `"invocationNum":`+num)
		if out != injected(replaced) {
			f.t.Errorf("a wake-up's call %s got %s", num, out)
		}
	}
	// With a broken front matter, which the replaced conversation must not get to hear about.
	progress, readErr := os.ReadFile(filepath.Join(f.dir, "progress.md"))
	f.progress(badFM)
	f.silent(f.stop(id, input))
	f.silent(f.call("Stop-idle", agyMain, id, agyFirst, input, "NO_TOOL_CALL", "ERROR"))
	if readErr == nil {
		f.progress(string(progress))
	} else if err := os.Remove(filepath.Join(f.dir, "progress.md")); err != nil {
		f.t.Fatal(err)
	}
	after, err := session.All(f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	for i := range before {
		if *after[i] != *before[i] {
			f.t.Errorf("a wake-up changed the record from\n%+v to\n%+v", *before[i], *after[i])
		}
	}
	f.wantLog()
}

func TestAgyReplacedWhileNewWorks(t *testing.T) {
	f := cleared(t)
	f.wake(agyMain, oldInput)
	f.silent(f.stop(agyNext, newInput))
	f.wantState(agyNext, session.Idle, false)
	f.silent(f.turn(agyNext, "Next."))
	f.wantState(agyNext, session.Working, true)
	f.silent(f.stop(agyNext, "Next."))
	f.wantLog(turnEnded3, turnEnded3)
	f.wantEnded(agyMain)
}

func TestAgyReplacedWhileNewIsIdle(t *testing.T) {
	f := cleared(t)
	f.silent(f.stop(agyNext, newInput))
	f.wantLog(turnEnded3)
	f.wake(agyMain, oldInput)
	f.wantState(agyNext, session.Idle, false)
	f.silent(f.turn(agyNext, "Next."))
	f.wantState(agyNext, session.Working, true)
	f.wantLog()
}

func TestAgyResume(t *testing.T) {
	f := cleared(t)
	f.silent(f.stop(agyNext, newInput))
	f.wantLog(turnEnded3)

	// The user goes back to the old conversation, and the new one's work ends.
	f.silent(f.turn(agyMain, "Back again."))
	f.wantLog(gone3, f.started(agyMain), claimed1)
	f.wantState(agyMain, session.Working, true)
	f.wantEnded(agyNext)
	f.wake(agyNext, newInput)
	f.silent(f.stop(agyMain, "Back again."))
	f.wantLog(turnEnded1)
	f.wake(agyNext, newInput)

	// And to the new one.
	f.silent(f.turn(agyNext, "/mh-new-task"))
	f.wantLog(gone1, f.started(agyNext), claimed3)
	f.wantState(agyNext, session.Working, true)
	f.wake(agyMain, "Back again.")
	f.silent(f.stop(agyNext, "/mh-new-task"))
	f.silent(f.turn(agyNext, "Next."))
	f.wantState(agyNext, session.Working, true)
	f.wantLog(turnEnded3)
}

// The old conversation's last prompt was typed in the middle of its turn.
func TestAgyReplacedAfterMidTurnPrompt(t *testing.T) {
	const typed = "And hurry."
	for name, stopped := range map[string]bool{"stopped": true, "interrupted": false} {
		t.Run(name, func(t *testing.T) {
			f := setupAgy(t)
			f.quiet("PreInvocation-turn-start")
			f.quiet("PreInvocation-mid-turn", agyFirst, typed)
			if stopped {
				f.silent(f.stop(agyMain, typed))
			}
			f.quiet("SessionStart-after-clear")
			f.silent(f.turn(agyNext, newInput))
			f.wantLog(slices.DeleteFunc([]string{f.started(agyMain), claimed1, turnEnded1, gone1, f.started(agyNext), claimed3},
				func(ev string) bool { return ev == turnEnded1 && !stopped })...)
			f.wake(agyMain, typed)
		})
	}
}

// A wake-up of the old conversation before the new one's first prompt is a turn
// like any other: mh knows of no other conversation.
func TestAgyWakeBeforeNextPrompt(t *testing.T) {
	f := setupAgy(t)
	f.silent(f.turn(agyMain, oldInput))
	f.quiet("Stop-background-running")
	f.quiet("PreInvocation-background-wake")
	f.wantState(agyMain, session.Working, true)
	f.quiet("SessionStart-after-clear")
	f.silent(f.turn(agyNext, newInput))
	f.wantLog(f.started(agyMain), claimed1, turnEnded1, gone1, f.started(agyNext), claimed3)
	f.wake(agyMain, oldInput)
}

// The new conversation starts while a wake-up's call runs: before the steps, or
// after them, when only the check under the lock can notice.
func TestAgyReplacedMeanwhile(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprintf("late %v", late), func(t *testing.T) {
			f := setupAgy(t)
			f.edit("task.md", "one\n")
			f.quiet("PreInvocation-turn-start")
			f.quiet("Stop-background-running")
			f.quiet("PreInvocation-compact")
			f.quiet("Stop-compact")
			f.wantLog(f.started(agyMain), claimed1, turnEnded1)
			if !late { // later, the snapshot is already taken
				f.edit("task.md", "two\n")
			}

			var ended session.Record
			clearWindow := func(*run) error {
				f.quiet("SessionStart-after-clear")
				ended = *f.load(agyMain)
				return nil
			}
			old := agyPipelines["model-call"]
			p := old
			if late {
				p.steps = slices.Concat(old.steps, []step{clearWindow})
			} else {
				p.steps = slices.Concat([]step{clearWindow}, old.steps)
			}
			agyPipelines["model-call"] = p
			t.Cleanup(func() { agyPipelines["model-call"] = old })
			out := f.call("PreInvocation-compact")
			agyPipelines["model-call"] = old

			if out != injected(replaced) {
				t.Errorf("printed %s", out)
			}
			if r := *f.load(agyMain); r != ended || !r.Reload {
				t.Errorf("the ended record became\n%+v, from\n%+v", r, ended)
			}
			f.wantEnded(agyMain)
			f.wantState(agyNext, session.Idle, false)
			f.wantLog(gone1, f.started(agyNext), claimed3)

			out = f.turn(agyNext, newInput)
			if got := strings.Contains(out, `\n-one\n+two`); got == late {
				t.Errorf("the new conversation got the edit: %v, in %s", got, out)
			}
		})
	}
}

// The same for the end of the old conversation's turn.
func TestAgyReplacedDuringStop(t *testing.T) {
	f := setupAgy(t)
	f.quiet("PreInvocation-turn-start")
	f.wantLog(f.started(agyMain), claimed1)
	f.edit("task.md", "one\n")
	f.progress(badFM)
	var ended session.Record
	withPipeline(t, "stop", slices.Concat(pipelines["stop"].steps, []step{func(*run) error {
		f.quiet("SessionStart-after-clear")
		ended = *f.load(agyMain)
		return nil
	}})...)
	f.quiet("Stop-idle")
	if r := *f.load(agyMain); r != ended {
		t.Errorf("the ended record became\n%+v, from\n%+v", r, ended)
	}
	f.wantLog(gone1, f.started(agyNext), claimed3)
	if _, err := os.Stat(f.meta(history.RepoDir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a snapshot was taken: %v", err)
	}
}

// In a window whose session was never the coordinator, nobody is told that
// the other one coordinates.
func TestAgyReplacedWithoutRole(t *testing.T) {
	f := setupAgy(t)
	f.env["MH_ROLE"] = ""
	f.quiet("PreInvocation-turn-start")
	f.quiet("Stop-idle")
	f.quiet("SessionStart-after-clear")
	f.quiet("PreInvocation-turn-start")
	f.wantEnded(agyMain)
	f.wantState(agyNext, session.Idle, false)
}

func TestAgyCompact(t *testing.T) {
	f := setupAgy(t)
	f.quiet("PreInvocation-turn-start")
	f.quiet("Stop-idle")
	f.wantLog(f.started(agyMain), claimed1, turnEnded1)
	f.now = t0.Add(time.Minute)
	f.progress(badFM)
	for _, input := range []string{"/compact", "/compact keep the plan"} {
		f.quiet("PreInvocation-compact", "/compact", input)
		f.wantState(agyMain, session.Idle, false)
		f.quiet("Stop-compact", "/compact", input)
		f.wantState(agyMain, session.Idle, false)
		if r := f.load(agyMain); !r.Reload || !r.ActivitySince.Equal(t0) {
			t.Errorf("%s: %+v", input, r)
		}
	}
	f.wantLog()

	f.edit("task.md", "one\n")
	f.progress(validFM)
	if out := f.turn(agyMain, "Go on."); out != injected(reload) {
		t.Errorf("printed %s", out)
	}
	f.wantState(agyMain, session.Working, true)
	f.silent(f.stop(agyMain, "Go on."))
	f.silent(f.turn(agyMain, "/compactly said, go on."))
	f.wantState(agyMain, session.Working, true)
	if f.load(agyMain).Reload {
		t.Error("reload is still set")
	}
}

// A turn that Esc ended had no Stop, so the count from before it is outdated.
func TestAgyCompactCountsSubagents(t *testing.T) {
	f := setupAgy(t)
	for _, idle := range []bool{true, false} {
		f.quiet("PreInvocation-turn-start")
		f.quiet("Stop-idle")
		if !f.load(agyMain).SubagentsKnown {
			t.Error("unknown count after an idle turn")
		}
		f.call("PreInvocation-turn-start")
		f.quiet("PreInvocation-compact")
		f.quiet("Stop-compact", `"fullyIdle":true`, fmt.Sprintf(`"fullyIdle":%v`, idle))
		if r := f.load(agyMain); r.SubagentsKnown != idle || r.Subagents != 0 {
			t.Errorf("fully idle %v: %d subagents, known: %v", idle, r.Subagents, r.SubagentsKnown)
		}
		f.call("PreInvocation-turn-start") // takes the reminder
	}
}

// Work that ends after /compact wakes the agent with /compact as the last
// prompt, for a turn of its own.
func TestAgyWakeAfterCompact(t *testing.T) {
	f := setupAgy(t)
	f.quiet("PreInvocation-turn-start")
	f.quiet("Stop-background-running")
	f.quiet("PreInvocation-compact")
	f.quiet("Stop-compact")
	f.wantLog(f.started(agyMain), claimed1, turnEnded1)
	if out := f.call("PreInvocation-compact"); out != injected(reload) {
		t.Errorf("printed %s", out)
	}
	f.wantState(agyMain, session.Working, true)
	f.quiet("PreInvocation-compact", `"invocationNum":0`, `"invocationNum":1`)
	f.progress(badFM)
	if out := f.stop(agyMain, "/compact"); !strings.HasPrefix(out, `{"decision":"continue"`) {
		t.Errorf("printed %s", out)
	}
	f.quiet("Stop-after-block", agyFirst, "/compact")
	f.wantState(agyMain, session.Idle, false)

	// A second /compact in a row looks like one until its Stop.
	f.progress(validFM)
	f.quiet("PreInvocation-compact")
	f.quiet("Stop-compact")
	f.wantState(agyMain, session.Idle, false)
	if !f.load(agyMain).Reload {
		t.Error("reload isn't set")
	}
}

// Back in the old conversation, the first thing the user types is /compact.
func TestAgyResumeWithCompact(t *testing.T) {
	f := cleared(t)
	f.silent(f.stop(agyNext, newInput))
	f.quiet("PreInvocation-compact")
	f.wantLog(turnEnded3)
	f.quiet("Stop-compact")
	f.wantLog(gone3, f.started(agyMain), claimed1)
	f.wantState(agyMain, session.Idle, false)
	if out := f.turn(agyMain, "Go on."); out != injected(reload) {
		t.Errorf("printed %s", out)
	}
	f.wake(agyNext, newInput)
}

// The user's edits don't push the reminder out, nor lose their own pointer.
func TestAgyReloadWithLargeEdits(t *testing.T) {
	f := setupAgy(t)
	f.edit("task.md", "one\n")
	f.quiet("PreInvocation-turn-start")
	f.quiet("Stop-idle")
	f.quiet("PreInvocation-compact")
	f.quiet("Stop-compact")
	f.edit("task.md", strings.Repeat("x", 2*maxText)+"\n")
	out := f.turn(agyMain, "Go on.")
	if !strings.HasPrefix(out, `{"injectSteps":[{"systemMessage":{"systemMessage":"`+reload+`\nThe user changed task.md`) ||
		!strings.HasSuffix(out, " for the rest)\"}}]}\n") || len(out) > maxText+200 {
		t.Errorf("printed %d bytes: %s", len(out), out)
	}
}

func BenchmarkModelCallInTurn(b *testing.B) {
	f := setupAgy(b)
	f.quiet("PreInvocation-turn-start")
	stdin := f.payload("PreInvocation-mid-turn")
	for name, env := range map[string]map[string]string{"launched by mh": f.env, "found by cwd": nil} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				Run(b.Context(), Input{
					Event: "model-call", Harness: "agy", Stdin: strings.NewReader(stdin), Stdout: failingWriter{b},
					PID: os.Getpid(), Now: t0, Getenv: func(k string) string { return env[k] },
				})
			}
		})
	}
}
