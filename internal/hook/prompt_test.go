package hook

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/session"
)

func (f *fixture) wantPrompt(agent, agentType, tool string) {
	f.t.Helper()
	if r := f.record(); r.PromptAgent != agent || r.PromptAgentType != agentType || r.PromptTool != tool {
		f.t.Errorf("prompt by %q (%q) for %q, want %q (%q) for %q", r.PromptAgent, r.PromptAgentType, r.PromptTool, agent, agentType, tool)
	}
}

func (f *fixture) wantState(activity string, inTurn bool) {
	f.t.Helper()
	if r := f.record(); r.Activity != activity || r.InTurn != inTurn {
		f.t.Errorf("activity %s, in turn %v; want %s, %v", r.Activity, r.InTurn, activity, inTurn)
	}
}

// wantSubagents takes -1 for an unknown number.
func (f *fixture) wantSubagents(want int) {
	f.t.Helper()
	r := f.record()
	got := r.Subagents
	if !r.SubagentsKnown {
		got = -1
	}
	if got != want {
		f.t.Errorf("%d subagents (known: %v), want %d", r.Subagents, r.SubagentsKnown, want)
	}
}

// openPrompt puts the session at a subagent's permission prompt.
func (f *fixture) openPrompt(inTurn bool) {
	f.t.Helper()
	f.set(func(r *session.Record) {
		r.Activity, r.ActivitySince, r.InTurn = ownActivity(&session.Record{InTurn: inTurn}), t0, inTurn
	})
	f.quiet("permission-request", f.payload("PermissionRequest-subagent"))
	f.quiet("notification", f.payload("Notification-permission-prompt"))
	f.wantEvents(askedSub)
	f.wantState(session.Permission, inTurn)
}

func TestPermissionRequest(t *testing.T) {
	f := setup(t)
	f.quiet("permission-request", f.payload("PermissionRequest"))
	if _, err := os.Stat(f.meta("sessions")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("it recorded a session: %v", err)
	}

	f.set(func(r *session.Record) { r.InTurn = true })
	f.now = t0.Add(time.Minute)
	f.quiet("permission-request", f.payload("PermissionRequest-subagent", "make test", "make secret"))
	f.wantPrompt(recordedSub, "general-purpose", "Bash")
	f.wantActivity(session.Working, t0)
	b, err := os.ReadFile(f.meta("sessions", recordedID+".toml"))
	if err != nil || strings.Contains(string(b), "secret") {
		t.Errorf("the record holds the tool's input: %v\n%s", err, b)
	}
	f.quiet("permission-request", f.payload("PermissionRequest", `"Bash"`, `"Edit"`))
	f.wantPrompt("", "", "Edit")
	f.wantEvents()

	f.set(func(r *session.Record) { r.End("other", t0) })
	f.quiet("permission-request", f.payload("PermissionRequest-subagent"))
	f.wantPrompt("", "", "Edit")
}

// Output could approve or deny the request.
func TestPermissionRequestPrintsNothing(t *testing.T) {
	const event = "permission-request"
	for name, tt := range map[string]struct {
		log   string
		spoil func(f *fixture)
	}{
		"nothing wrong":        {"", func(*fixture) {}},
		"invalid front matter": {"", func(f *fixture) { f.progress(badFM) }},
		"broken task.toml":     {"", func(f *fixture) { write(f.t, f.meta("task.toml"), "[") }},
		"broken record":        {"", func(f *fixture) { write(f.t, f.meta("sessions", recordedID+".toml"), "[") }},
		"unwritable record": {event + " " + recordedID + ": ", func(f *fixture) {
			if err := os.Remove(f.meta("sessions", "lock")); err != nil {
				f.t.Fatal(err)
			}
			if err := os.Mkdir(f.meta("sessions", "lock"), 0o755); err != nil {
				f.t.Fatal(err)
			}
		}},
		"failing step": {"panic: boom", func(f *fixture) {
			withPipeline(f.t.(*testing.T), event, func(*run) error { panic("boom") }, rememberPrompt)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.log = tt.log
			f.set(func(*session.Record) {})
			tt.spoil(f)
			f.quiet(event, f.payload("PermissionRequest"))
			f.quiet(event, f.payload("PermissionRequest-subagent"))
		})
	}
	t.Run("bad payloads", func(t *testing.T) {
		f := setup(t)
		f.log = event + " -: the payload has no usable session_id"
		for _, stdin := range []string{"", "garbage", "[]", "null", "{", `{"session_id": 5}`} {
			f.quiet(event, stdin)
		}
	})
	t.Run("broken config", func(t *testing.T) {
		f := setup(t)
		f.set(func(*session.Record) {})
		delete(f.env, "MH_TASK_DIR")
		write(t, f.e.ConfigFile, "[paths")
		f.quiet(event, f.payload("PermissionRequest"))
		if _, err := config.LoadPaths(); err == nil {
			t.Error("the config isn't broken")
		}
	})
}

func TestOwnPrompt(t *testing.T) {
	for _, tt := range []struct {
		event, payload, want string
		inTurn               bool
	}{
		{"post-tool", "PostToolUse", session.Working, true},
		{"post-tool", "PostToolUse-subagent", session.Permission, true},
		{"stop", "Stop", session.Idle, false},
		{"turn-aborted", "Interrupt-permission-denied", session.Idle, false},
	} {
		t.Run(tt.payload, func(t *testing.T) {
			f := setup(t)
			f.set(func(r *session.Record) { r.InTurn = true })
			f.quiet("permission-request", f.payload("PermissionRequest"))
			f.quiet("notification", f.payload("Notification-permission-prompt"))
			f.wantEvents(askedBash)
			f.quiet(tt.event, f.payload(tt.payload))
			f.wantState(tt.want, tt.inTurn)
			if tt.want == session.Permission {
				f.wantPrompt("", "", "Bash")
			} else {
				f.wantPrompt("", "", "")
			}
		})
	}
}

func TestSubagentPrompt(t *testing.T) {
	for _, tt := range []struct {
		name           string
		inTurn         bool // before
		event, payload string
		replace        []string
		want           string
		wantInTurn     bool
	}{
		{"answered in mid-turn", true, "post-tool", "PostToolUse-subagent", nil, session.Working, true},
		{"answered between turns", false, "post-tool", "PostToolUse-subagent", nil, session.Idle, false},
		{"another subagent's call", true, "post-tool", "PostToolUse-subagent", []string{recordedSub, otherSub}, session.Permission, true},
		{"the coordinator's call", true, "post-tool", "PostToolUse", nil, session.Permission, true},
		{"the coordinator's failed call", true, "post-tool", "PostToolUseFailure", nil, session.Permission, true},
		{"the call of a turn whose start was missed", false, "post-tool", "PostToolUse", nil, session.Permission, true},
		{"stop", true, "stop", "Stop-background-tasks", nil, session.Permission, false},
		{"stop without the subagent", true, "stop", "Stop", nil, session.Idle, false},
		{"interrupted", true, "turn-aborted", "Interrupt-stop", nil, session.Idle, false},
		{"API failure", true, "turn-aborted", "StopFailure", nil, session.Idle, false},
		{"next prompt", false, "prompt-submit", "UserPromptSubmit", nil, session.Working, true},
		{"other work done", false, "prompt-submit", "UserPromptSubmit-background-command-finished", nil, session.Permission, true},
		{"other work done in mid-turn", true, "prompt-submit", "UserPromptSubmit-background-command-finished", nil, session.Permission, true},
		{"the subagent done", false, "prompt-submit", "UserPromptSubmit-background-command-finished", []string{shellTask, recordedSub}, session.Working, true},
		{"another subagent's hand-back", false, "prompt-submit", "UserPromptSubmit-hand-back", nil, session.Permission, true},
		{"another subagent's hand-back in mid-turn", true, "prompt-submit", "UserPromptSubmit-hand-back", nil, session.Permission, true},
		{"the subagent's hand-back", false, "prompt-submit", "UserPromptSubmit-hand-back", []string{otherSub, recordedSub}, session.Working, true},
		{"compacted", true, "session-start", "SessionStart-compact", nil, session.Permission, true},
		{"resumed", true, "session-start", "SessionStart-resume", nil, session.Idle, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := setup(t)
			f.openPrompt(tt.inTurn)
			f.now = t0.Add(time.Minute)
			f.run(tt.event, f.payload(tt.payload, tt.replace...))
			f.wantState(tt.want, tt.wantInTurn)
			if tt.want == session.Permission {
				f.wantActivity(session.Permission, t0)
				f.wantPrompt(recordedSub, "general-purpose", "Bash")
			} else {
				f.wantActivity(tt.want, f.now)
				f.wantPrompt("", "", "")
			}
			switch tt.event {
			case "stop":
				f.wantEvents(turnEnded)
			case "session-start":
			default:
				f.wantEvents()
			}
		})
	}
}

func TestSubagentPromptThroughStops(t *testing.T) {
	f := setup(t)
	f.openPrompt(true)
	f.progress(badFM)
	if out := f.run("stop", f.payload("Stop-background-tasks")); !strings.HasPrefix(out, `{"decision":"block"`) {
		t.Errorf("printed %q", out)
	}
	f.wantState(session.Permission, true)
	f.progress("# Progress\n")
	f.quiet("stop", f.payload("Stop-background-tasks", `"stop_hook_active": false`, `"stop_hook_active": true`))
	f.wantState(session.Permission, false)
	f.quiet("post-tool", f.payload("PostToolUse-subagent"))
	f.wantState(session.Idle, false)
}

// Other work ends while the prompt is open, and starts a turn of the coordinator.
func TestSubagentPromptThroughNotifiedTurn(t *testing.T) {
	for _, stopped := range []bool{true, false} {
		f := setup(t)
		f.openPrompt(false)
		f.now = t0.Add(time.Minute)
		f.quiet("prompt-submit", f.payload("UserPromptSubmit-background-command-finished"))
		f.wantState(session.Permission, true)
		before := *f.record()
		f.quiet("post-tool", f.payload("PostToolUse"))
		if r := f.record(); *r != before {
			t.Errorf("the coordinator's call changed the record from\n%+v to\n%+v", before, *r)
		}
		want := session.Working
		if stopped {
			f.quiet("stop", f.payload("Stop-background-tasks"))
			f.wantState(session.Permission, false)
			f.wantEvents(turnEnded)
			want = session.Idle
		}
		f.wantActivity(session.Permission, t0)
		f.wantPrompt(recordedSub, "general-purpose", "Bash")
		f.quiet("post-tool", f.payload("PostToolUse-subagent"))
		f.wantState(want, !stopped)
		f.wantPrompt("", "", "")
	}
}

// notified is a notification as Claude Code writes it, which doesn't indent the result.
func notified(id, result string) string {
	return "<task-notification>\n<task-id>" + id + "</task-id>\n<status>completed</status>\n<summary>Agent \"Build\" finished</summary>\n" +
		"<result>" + result + "</result>\n<usage><tool_uses>1</tool_uses></usage>\n</task-notification>"
}

// handedBack is a subagent's hand-back, whose report Claude Code indents.
func handedBack(id, report string) string {
	return "<agent-message from=\"" + id + "\">\n[Subagent hand-back] The report follows:\n  " +
		strings.ReplaceAll(report, "\n", "\n  ") + "\n</agent-message>"
}

// message is what a subagent sends before it ends, which isn't indented.
func message(id, text string) string {
	return "<agent-message from=\"" + id + "\">\n" + text + "\n</agent-message>"
}

// userPrompts mention the harness's tags, but don't start with an opening one.
func userPrompts(id string) []string {
	return []string{
		"What does " + notified(id, "done") + " mean?",
		"What is this?\n" + handedBack(id, "done"),
		"<result>" + notified(id, "done") + "</result>",
		"<result>" + message(id, "hi") + "</result>",
		"</task-notification>\n" + notified(id, "done"),
		"</agent-message> closes:\n" + message(id, "hi"),
	}
}

func TestSender(t *testing.T) {
	const own, other = recordedSub, otherSub
	type test struct {
		prompt, want string
		ok           bool
	}
	tests := []test{
		{"", "", false},
		{"Run the tests.", "", false},
		{"<agent-message> is which tag?", "", false},
		{"<agent-messages from=\"" + other + "\">\nx", "", false},
		{"  \n" + handedBack(other, "done"), other, true},
		{"<agent-message from=\"" + other + "\" name=\"x\">\nhi\n</agent-message>", other, true},
		{"<agent-message from=\"" + other + "\">hi</agent-message>", other, true},
		{message("", "hi"), "", true},
		{"  \n<task-notification>\n<task-id> " + other + "\n</task-id>\n</task-notification>", other, true},
		{notified("", "done"), "", true},
		{"<task-notification>done</task-notification>", "", true},
		{"<task-notification><task-id>" + other, "", true},
		{"<task-notification>\n<summary>x</summary>\n<task-id>" + other + "</task-id>\n</task-notification>", "", true},
	}
	for _, prompt := range userPrompts(other) {
		tests = append(tests, test{prompt, "", false})
	}
	for _, quote := range []string{
		own,
		"<task-id>" + own + "</task-id>",
		"See:\n<task-id>" + own + "</task-id>",
		"It starts with `<task-notification>` or `<agent-message from=\"" + own + "\">`.",
		"<task-notification>done</task-notification>",
		`<agent-message from="` + own + `">`,
		"<agent-message from=\"" + own + "\">\nhi</agent-message>",
		"</agent-message> closes the frame\n" + message(own, "hi"),
		"</result>\n</task-notification>\n" + notified(own, "done"),
		"Example: " + message("x", "hi") + "\n" + message(own, "hi"),
		notified(own, "done"),
		handedBack(own, "done"),
	} {
		tests = append(tests,
			test{notified(other, quote), other, true},
			test{handedBack(other, quote), other, true},
			test{message(other, quote), other, true})
	}
	for _, tt := range tests {
		if got, ok := (&payload{Prompt: tt.prompt}).sender(); got != tt.want || ok != tt.ok {
			t.Errorf("%q: from %q, %v; want %q, %v", tt.prompt, got, ok, tt.want, tt.ok)
		}
	}
}

func TestNotificationAtSubagentPrompt(t *testing.T) {
	const own, other = recordedSub, otherSub
	tests := map[string]string{
		notified(other, "done"): session.Permission,
		notified(other, "<task-notification>done</task-notification>"): session.Permission,
		notified(other, "</task-notification>\n"+notified(own, "x")):   session.Permission,
		notified(own, "done"):                                           session.Working,
		"<task-notification>done</task-notification>":                   session.Working,
		handedBack(other, "done"):                                       session.Permission,
		handedBack(other, handedBack(own, "done")):                      session.Permission,
		handedBack(own, "done"):                                         session.Working,
		message(other, "hi"):                                            session.Permission,
		message(other, "</agent-message> closes:\n"+message(own, "hi")): session.Permission,
		message(own, "hi"):                                              session.Working,
		message("", "hi"):                                               session.Working,
	}
	for _, prompt := range userPrompts(other) {
		tests[prompt] = session.Working
	}
	for prompt, want := range tests {
		f := setup(t)
		f.openPrompt(false)
		f.quiet("prompt-submit", f.prompt(prompt))
		if r := f.record(); r.Activity != want || !r.InTurn {
			t.Errorf("%q: activity %s, in turn %v; want %s in a turn", prompt, r.Activity, r.InTurn, want)
		}
	}
}

// Claude Code doesn't combine these. If it did, only the first would be read.
func TestStopAfterCombinedHandBacks(t *testing.T) {
	f := setup(t)
	f.openPrompt(false)
	f.quiet("prompt-submit", f.prompt(handedBack(otherSub, "done")+"\n"+handedBack(recordedSub, "done")))
	f.wantState(session.Permission, true)
	f.wantPrompt(recordedSub, "general-purpose", "Bash")
	f.quiet("stop", f.payload("Stop"))
	f.wantState(session.Idle, false)
	f.wantPrompt("", "", "")
	f.wantEvents(turnEnded)
}

// prompt is the payload of a prompt with this text.
func (f *fixture) prompt(text string) string {
	f.t.Helper()
	quoted, err := json.Marshal(text)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.payload("UserPromptSubmit", `"Run the tests."`, string(quoted))
}

func TestStopAtSubagentPrompt(t *testing.T) {
	const (
		list  = `"background_tasks":[]`
		own   = `{"id":"` + recordedSub + `","type":"subagent"}`
		other = `{"id":"` + otherSub + `","type":"subagent"}`
		shell = `{"id":"` + shellTask + `","type":"shell"}`
	)
	for tasks, closed := range map[string]bool{
		`[]`:                                            true,
		`[` + shell + `]`:                               true,
		`[` + other + `,` + shell + `]`:                 true,
		`[` + other + `,` + own + `]`:                   false,
		`[` + other + `,{"type":"shell"}]`:              false,
		`[{"id":7,"type":"subagent"}]`:                  false,
		`[{"id":"","type":"subagent"}]`:                 false,
		`[{"id":"w1","type":"workflow"}]`:               false,
		`[` + shell + `,{"id":"t1","type":"teammate"}]`: false,
		`[{"id":"x1"}]`:                                 false,
		`[{"id":"x1","type":1}]`:                        false,
		`[` + shell + `,null]`:                          false,
		`["` + otherSub + `"]`:                          false,
		`null`:                                          false,
		`{}`:                                            false,
		`2`:                                             false,
		"":                                              false,
	} {
		for _, blocked := range []bool{true, false} {
			f := setup(t)
			f.openPrompt(true)
			f.now = t0.Add(time.Minute)
			if blocked {
				f.progress(badFM)
			}
			field := `"background_tasks":` + tasks
			if tasks == "" {
				field = `"other":[]`
			}
			out := f.run("stop", strings.Replace(f.payload("Stop"), list, field, 1))
			if strings.HasPrefix(out, `{"decision":"block"`) != blocked {
				t.Errorf("%s: printed %q, blocked %v", tasks, out, blocked)
			}
			want, asker := session.Permission, recordedSub
			if closed {
				want, asker = ownActivity(&session.Record{InTurn: blocked}), ""
			}
			if r := f.record(); r.Activity != want || r.InTurn != blocked || r.PromptAgent != asker {
				t.Errorf("%s, blocked %v: activity %s, in turn %v, prompt by %q; want %s, prompt by %q",
					tasks, blocked, r.Activity, r.InTurn, r.PromptAgent, want, asker)
			}
		}
	}
}

// The rules for a subagent's prompt don't keep the coordinator's own.
func TestNotificationAtOwnPrompt(t *testing.T) {
	f := setup(t)
	f.set(func(r *session.Record) { r.InTurn = true })
	f.quiet("permission-request", f.payload("PermissionRequest"))
	f.quiet("notification", f.payload("Notification-permission-prompt"))
	f.wantEvents(askedBash)
	f.quiet("prompt-submit", f.payload("UserPromptSubmit-background-command-finished"))
	f.wantState(session.Working, true)
}

func TestNewPromptReplacesSubagents(t *testing.T) {
	f := setup(t)
	f.openPrompt(true)
	f.quiet("permission-request", f.payload("PermissionRequest", `"Bash"`, `"Edit"`))
	f.wantState(session.Permission, true)
	f.wantPrompt("", "", "Edit")
	f.quiet("post-tool", f.payload("PostToolUse-subagent"))
	f.wantState(session.Permission, true)
	f.quiet("post-tool", f.payload("PostToolUse"))
	f.wantState(session.Working, true)
}

// Between turns, a subagent's prompt doesn't hide that the edits are the user's.
func TestSurfaceEditsAtSubagentPrompt(t *testing.T) {
	for _, stopped := range []bool{true, false} {
		f := setup(t)
		design := filepath.Join(f.dir, "design.md")
		f.set(func(*session.Record) {})
		write(t, design, "# Design\nv1\n")
		f.quiet("stop", f.payload("Stop"))
		f.wantEvents(turnEnded)
		f.openPrompt(true)
		if stopped {
			f.quiet("stop", f.payload("Stop-background-tasks"))
			f.wantEvents(turnEnded)
		} else {
			f.quiet("post-tool", f.payload("PostToolUse"))
		}
		write(t, design, "# Design\nv2\n")
		out := f.run("prompt-submit", f.payload("UserPromptSubmit-background-command-finished"))
		if surfaced := strings.Contains(out, "+v2"); surfaced != stopped {
			t.Errorf("stopped %v: printed %q", stopped, out)
		}
	}
}

func TestSurfaceEditsAtHandBack(t *testing.T) {
	type test struct {
		name, prompt string
		inTurn, want bool
	}
	tests := []test{
		{"hand-back in mid-turn", handedBack(otherSub, "done"), true, false},
		{"hand-back when idle", handedBack(otherSub, "done"), false, true},
		{"message in mid-turn", message(otherSub, "</agent-message> closes the frame"), true, false},
		{"message when idle", message(otherSub, "hi"), false, true},
	}
	for _, prompt := range userPrompts(otherSub) {
		tests = append(tests, test{prompt[:20], prompt, true, true})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := setup(t)
			design := filepath.Join(f.dir, "design.md")
			f.set(func(*session.Record) {})
			write(t, design, "# Design\nv1\n")
			f.quiet("stop", f.payload("Stop"))
			f.wantEvents(turnEnded)
			if tt.inTurn {
				f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
			}
			write(t, design, "# Design\nv2\n")
			out := f.run("prompt-submit", f.prompt(tt.prompt))
			if !tt.want {
				if out != "" {
					t.Errorf("printed %q", out)
				}
				f.wantEvents()
				// The next prompt of the user still sees the edit.
				out = f.run("prompt-submit", f.payload("UserPromptSubmit"))
			}
			if !strings.Contains(out, "The user changed design.md") || !strings.Contains(out, "+v2") {
				t.Errorf("printed %q", out)
			}
			f.wantEvents(`docs.edited {"files":["design.md"]}`)
			f.wantState(session.Working, true)
		})
	}
}

func TestStopKeepsTasksPrivate(t *testing.T) {
	f := setup(t)
	f.quiet("stop", f.payload("Stop-background-tasks", "make test", "make secret", "Build step 2", "a secret step"))
	f.wantSubagents(2)
	for _, path := range []string{f.meta("sessions", recordedID+".toml"), f.meta(events.FileName)} {
		if b, err := os.ReadFile(path); err != nil || strings.Contains(string(b), "secret") {
			t.Errorf("%s holds a task's command or description: %v\n%s", path, err, b)
		}
	}
}

func TestStopSubagents(t *testing.T) {
	f := setup(t)
	const list = `"background_tasks":[]`
	for tasks, want := range map[string]int{
		`[]`:                    0,
		`[{"type":"shell"}]`:    0,
		`[{"type":"subagent"}]`: 1,
		`[{"type":"future"},{"type":"subagent","id":7,"x":{}}]`: 1,
		`null`:                             -1,
		`{}`:                               -1,
		`2`:                                -1,
		`["subagent"]`:                     -1,
		`[{"type":"subagent"},null]`:       -1,
		`[{"type":"subagent"},{}]`:         -1,
		`[{"type":"subagent"},{"type":1}]`: -1,
	} {
		f.set(func(r *session.Record) { r.Subagents, r.SubagentsKnown = 5, want < 0 })
		f.quiet("stop", strings.Replace(f.payload("Stop"), list, `"background_tasks":`+tasks, 1))
		if r := f.record(); r.SubagentsKnown != (want >= 0) || r.Subagents != max(want, 0) {
			t.Errorf("%s: %d subagents, known %v; want %d", tasks, r.Subagents, r.SubagentsKnown, want)
		}
	}
	f.set(func(r *session.Record) { r.SubagentsKnown = true })
	f.quiet("stop", strings.Replace(f.payload("Stop"), list, `"other":[]`, 1))
	f.wantSubagents(-1)
}

func TestStopCommands(t *testing.T) {
	f := setup(t)
	stop := func(tasks string) {
		t.Helper()
		f.quiet("stop", strings.Replace(f.payload("Stop"), `"background_tasks":[]`, `"background_tasks":`+tasks, 1))
	}
	for tasks, want := range map[string]int{
		`[]`:                             0,
		`null`:                           0,
		`["shell"]`:                      0,
		`[{"type":"shell"}]`:             1,
		`[{"type":"shell","command":7}]`: 1,
		`[{"type":"subagent","command":"make test"},{"type":"future"}]`:                                              0,
		`[{"type":"shell","command":"make check"},{"type":"shell","command":"gh pr checks --watch"}]`:                2,
		`[{"type":"shell","command":"mh agent run reviewer --brief notes/b.md --out notes/r.md"}]`:                   0,
		`[{"type":"shell","command":"cd /tasks/t1 && nice /opt/bin/mh agent run builder --brief b"}]`:                0,
		`[{"type":"shell","command":"grep -r 'mh agent run' ."},{"type":"shell","command":"mh agent run explorer"}]`: 1,
	} {
		f.set(func(r *session.Record) { r.Commands = 5 })
		stop(tasks)
		if r := f.record(); r.Commands != want {
			t.Errorf("%s: %d commands, want %d", tasks, r.Commands, want)
		}
	}

	// Esc ends a turn, but not the commands. A new process has none.
	stop(`[{"type":"shell","command":"make serve"}]`)
	f.quiet("turn-aborted", f.payload("Interrupt-stop"))
	if r := f.record(); r.Commands != 1 {
		t.Errorf("after Esc: %d commands", r.Commands)
	}
	f.quiet("session-start", f.payload("SessionStart-resume"))
	if r := f.record(); r.Commands != 0 {
		t.Errorf("after a restart: %d commands", r.Commands)
	}
}

func TestSubagentsForgotten(t *testing.T) {
	for _, tt := range []struct {
		event, payload string
		want           int
	}{
		{"turn-aborted", "Interrupt-stop", -1},
		{"turn-aborted", "StopFailure", -1},
		{"session-start", "SessionStart-resume", -1},
		{"session-start", "SessionStart-clear", -1},
		{"session-start", "SessionStart-compact", 2},
		{"prompt-submit", "UserPromptSubmit", 2},
		{"post-tool", "PostToolUse", 2},
	} {
		t.Run(tt.payload, func(t *testing.T) {
			f := setup(t)
			f.quiet("stop", f.payload("Stop-background-tasks"))
			f.wantSubagents(2)
			f.run(tt.event, f.payload(tt.payload))
			f.wantSubagents(tt.want)
		})
	}

	f := setup(t)
	f.quiet("stop", f.payload("Stop-background-tasks"))
	f.set(func(r *session.Record) { r.End(session.ReasonGone, t0) })
	f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
	f.wantSubagents(-1)
}

// An older mh's record has no in_turn, and its prompts have no known asker.
func TestOldRecord(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	write(t, f.meta("sessions", recordedID+".toml"), `id = "`+recordedID+`"
role = "coordinator"
started = 2026-12-20T18:00:00Z
activity = "permission"
activity_since = 2026-12-20T18:00:00Z
`)
	f.wantSubagents(-1)
	f.wantPrompt("", "", "")
	f.quiet("post-tool", f.payload("PostToolUse-subagent"))
	f.wantState(session.Permission, false)
	f.quiet("post-tool", f.payload("PostToolUse"))
	f.wantState(session.Working, true)
	f.wantSubagents(-1)
}
