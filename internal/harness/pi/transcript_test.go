package pi

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/testutil"
	"github.com/mrpdaemon/mh/internal/transcript"
)

func TestCondenseSession(t *testing.T) {
	f, err := os.Open(filepath.Join("testdata", "session-handmade.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tr, err := Harness{}.Condense(f)
	if err != nil {
		t.Fatal(err)
	}
	at := func(minute, second int) time.Time { return time.Date(2026, 12, 20, 18, minute, second, 0, time.UTC) }
	want := []transcript.Entry{
		{Time: at(0, 1), Kind: "prompt", Text: "/mh-new-task ABC-12"},
		{Time: at(0, 5), Kind: "assistant", Text: "I'll look at the task."},
		{Time: at(0, 10), Kind: "assistant", Text: "Shall I start?"},
		{Time: at(2, 5), Kind: "prompt", Text: "Yes, as in this picture:"},
		{Time: at(2, 10), Kind: "assistant", Text: "Two reviews at once."},
		{Time: at(2, 10), Kind: "agent-run", Text: "mh agent run reviewer --brief 'notes/a b.md' --out notes/r1.md", Status: "running"},
		{Time: at(2, 10), Kind: "agent-run", Text: "mh agent run reviewer --out notes/r2.md", Status: "exit 1"},
		{Time: at(2, 20), Kind: "assistant", Text: "Both run."},
		{Time: at(2, 21), Kind: "message", From: "mh", Text: "Update progress.md first."},
		{Time: at(2, 30), Kind: "assistant", Text: "Updated."},
		{Time: at(6, 0), Kind: "marker", Text: "context compacted"},
		{Time: at(6, 1), Kind: "message", From: "mh", Text: "Load the instructions again."},
	}
	if !slices.Equal(tr.Entries, want) || tr.Malformed != 0 || !tr.Started.Equal(at(0, 0)) || !tr.Ended.Equal(at(6, 2)) {
		t.Errorf("got %+v\nwant entries %+v", tr, want)
	}
}

// The session is recorded from pi 1.12.0 with scripts/pi-check. Its paths and
// ID are replaced, and pi's system prompt and most of mh's are left out.
func TestCondenseRecordedSession(t *testing.T) {
	f, err := os.Open(filepath.Join("testdata", "session-recorded.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tr, err := Harness{}.Condense(f)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range tr.Entries {
		first, _, _ := strings.Cut(e.Text, "\n")
		got = append(got, strings.TrimSpace(e.Kind+" "+e.From+e.Status)+": "+first)
	}
	want := []string{
		"prompt: /mh-new-task the pi check",
		"assistant: OK.",
		"prompt: Explore the app first.",
		"assistant: I will have the app explored.",
		"agent-run exit 0: mh agent run explorer --brief notes/app-brief.md --out notes/app-report.md",
		"assistant: The explorer is running.",
		"assistant: The report is in. Shall I land it?",
		"prompt: Yes.",
		"assistant: You said no, so I will wait.",
		"prompt: Run the tests.",
		"assistant: There is no Makefile.",
		"prompt: Push it.",
		"assistant: Not pushed.",
		"prompt: Push the app.",
		"assistant: Not pushed either.",
		"prompt: Note the phase.",
		"assistant: Done.",
		`message mh: progress.md front matter, line 2: unknown phase "building"; use one of outline, design, awaiting-approval, implementing, delivering, rollout, done`,
		"assistant: I can not fix it now.",
		"prompt: This request fails.",
		"prompt: This one is stopped.",
		"marker: context compacted",
		"message mh: Your context was compacted. Run `mh role coordinator` to load your instructions again before you go on.",
		"prompt: Go on.",
		"assistant: OK.",
		"prompt: Build it.",
		"agent-run exit 0: mh agent run builder --worktree app --brief notes/app-brief.md --out notes/app-build.md",
		"assistant: The builder is running.",
		"assistant: It is built.",
	}
	if !slices.Equal(got, want) || tr.Malformed != 0 {
		t.Errorf("got %q\nwant %q\n%d malformed", got, want, tr.Malformed)
	}
}

type obj = map[string]any

var t0 = time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)

// jsonl writes a header and entries as lines, one second apart from t0. Each
// has its index as its ID and the one before as its parent, unless they're set.
func jsonl(t *testing.T, entries ...obj) string {
	t.Helper()
	lines := []string{`{"type":"session","version":3,"id":"s-1","timestamp":"2026-12-20T17:00:00.000Z","cwd":"/x"}` + "\n"}
	var parent any
	for i, e := range entries {
		e["timestamp"] = t0.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano)
		if _, ok := e["id"]; !ok {
			e["id"] = fmt.Sprint(i)
		}
		if _, ok := e["parentId"]; !ok {
			e["parentId"] = parent
		}
		parent = e["id"]
		line, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(line)+"\n")
	}
	return strings.Join(lines, "")
}

func message(role string, content any) obj {
	return obj{"type": "message", "message": obj{"role": role, "content": content}}
}

func typed(text string) obj { return message("user", text) }

func text(s string) obj { return obj{"type": "text", "text": s} }

func reply(blocks ...obj) obj { return message("assistant", blocks) }

func toolCall(id, name string, args any) obj {
	return obj{"type": "toolCall", "id": id, "name": name, "arguments": args}
}

func bash(id, command string) obj { return toolCall(id, "bash", obj{"command": command}) }

func result(id, tool, content string, isError bool, details any) obj {
	r := message("toolResult", []obj{text(content)})
	m := r["message"].(obj)
	m["toolCallId"], m["toolName"], m["isError"], m["details"] = id, tool, isError, details
	return r
}

func custom(customType string, content, details any) obj {
	return obj{"type": "custom_message", "customType": customType, "content": content, "display": true, "details": details}
}

// at sets an entry's ID and parent.
func at(id string, parent any, e obj) obj {
	e["id"], e["parentId"] = id, parent
	return e
}

func condense(t *testing.T, in string) *transcript.Transcript {
	t.Helper()
	tr, err := Harness{}.Condense(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestCondenseKinds(t *testing.T) {
	for _, tc := range []struct {
		name  string
		entry obj
		want  []transcript.Entry
	}{
		{"prompt", typed("Fix ABC-12\nand test it"), []transcript.Entry{{Kind: "prompt", Text: "Fix ABC-12\nand test it"}}},
		{"shell command", obj{"type": "message", "message": obj{"role": "bashExecution", "command": "make test", "output": "ok", "exitCode": 0}},
			[]transcript.Entry{{Kind: "prompt", Text: "! make test"}}},
		{"skill", typed(`<skill name="review-style" location="/x/SKILL.md">` + "\nReferences are relative to /x.\n\n# Style\n</skill>\n\ncheck step 2\n\nand 3"), []transcript.Entry{{Kind: "prompt", Text: "/skill:review-style check step 2\n\nand 3"}}},
		{"skill without arguments", typed(`<skill name="review-style" location="/x/SKILL.md">` + "\nReferences are relative to /x.\n\n# Style\n</skill>"), []transcript.Entry{{Kind: "prompt", Text: "/skill:review-style"}}},
		{"skill block after other text", typed("See " + `<skill name="review-style" location="/x/SKILL.md">` + "\nReferences are relative to /x.\n\n# Style\n</skill>"), []transcript.Entry{{Kind: "prompt", Text: "See " + `<skill name="review-style" location="/x/SKILL.md">` + "\nReferences are relative to /x.\n\n# Style\n</skill>"}}},
		{"role without arguments", custom("mh-role", "instructions", obj{"command": "mh-new-task", "args": ""}), []transcript.Entry{{Kind: "prompt", Text: "/mh-new-task"}}},
		{"role with a slash", custom("mh-role", "instructions", obj{"command": "/mh-task-summary", "args": " a b "}), []transcript.Entry{{Kind: "prompt", Text: "/mh-task-summary  a b"}}},
		{"text around calls", reply(text("One."), bash("c-1", "make test"), bash("c-2", "mh agent run reviewer"), text("Two.")),
			[]transcript.Entry{{Kind: "assistant", Text: "One."}, {Kind: "agent-run", Text: "mh agent run reviewer", Status: "unknown"}, {Kind: "assistant", Text: "Two."}}},
		{"quoted run arguments", reply(toolCall("c-1", "mh_agent_run", obj{"args": []string{"explorer", "--note", "it's; done"}})),
			[]transcript.Entry{{Kind: "agent-run", Text: `mh agent run explorer --note 'it'\''s; done'`, Status: "unknown"}}},
		{"run arguments that aren't strings", reply(toolCall("c-1", "mh_agent_run", obj{"args": []any{"builder", "--step", 2, true}})),
			[]transcript.Entry{{Kind: "agent-run", Text: "mh agent run builder --step 2 true", Status: "unknown"}}},
		{"run arguments in one string", reply(toolCall("c-1", "mh_agent_run", obj{"args": "builder --step 2"})),
			[]transcript.Entry{{Kind: "agent-run", Text: "mh agent run 'builder --step 2'", Status: "unknown"}}},

		{"role without its command", custom("mh-role", "instructions", nil), nil},
		{"only thinking", reply(obj{"type": "thinking", "thinking": "hmm"}), nil},
		{"empty prompt", typed(" "), nil},
		{"only an image", message("user", []obj{{"type": "image", "data": "AAAA"}}), nil},
		{"other command", reply(bash("c-1", "grep -rn 'mh agent run' docs")), nil},
		{"other tool", reply(toolCall("c-1", "read", obj{"path": "/x", "command": "mh agent run x"})), nil},
		{"system prompt", message("system", "You are an assistant."), nil},
		{"end of an unknown run", custom("mh-agent-run", "x", obj{"id": "r-1", "code": 0}), nil},
		{"other extension's state", obj{"type": "custom", "customType": "mh-stop", "data": obj{}}, nil},
		{"unknown type", obj{"type": "new_thing", "content": "x"}, nil},
		{"unexpected field types", obj{"type": "message", "message": obj{"role": "assistant", "content": 5, "isError": "x", "details": "x"}, "details": []int{1}}, nil},
		{"unexpected arguments", reply(bash("c-1", "ls"), toolCall("c-2", "bash", "x"), toolCall("c-3", "bash", obj{"command": 5})), nil},
	} {
		tr := condense(t, jsonl(t, tc.entry))
		for i := range tr.Entries {
			if !tr.Entries[i].Time.Equal(t0) {
				t.Errorf("%s: time %v", tc.name, tr.Entries[i].Time)
			}
			tr.Entries[i].Time = time.Time{}
		}
		if !slices.Equal(tr.Entries, tc.want) || tr.Malformed != 0 {
			t.Errorf("%s: %+v (%d malformed), want %+v", tc.name, tr.Entries, tr.Malformed, tc.want)
		}
	}
}

func TestCondenseAgentRunStatus(t *testing.T) {
	const run = "mh agent run reviewer --out r.md"
	inShell := func(content string, isError bool) []obj {
		return []obj{reply(bash("c-1", run)), result("c-1", "bash", content, isError, nil)}
	}
	started := func(more ...obj) []obj {
		return append([]obj{
			reply(toolCall("c-1", "mh_agent_run", obj{"args": []string{"reviewer", "--out", "r.md"}})),
			result("c-1", "mh_agent_run", "Started.", false, obj{"id": "r-1"}),
		}, more...)
	}
	ended := func(id string, code any) obj {
		return custom("mh-agent-run", "Command exited with code 9", obj{"id": id, "args": []string{"reviewer"}, "code": code})
	}
	for _, tc := range []struct {
		name    string
		entries []obj
		want    string
	}{
		{"shell, success", inShell("Command exited with code 3", false), "exit 0"},
		{"shell, failure", inShell("Command exited with code 3\n\nCommand exited with code 12", true), "exit 12"},
		{"shell, failure without output", inShell("Command exited with code 1", true), "exit 1"},
		{"shell, timeout", inShell("x\n\nCommand timed out after 5 seconds", true), "failed"},
		{"shell, another call's result", []obj{reply(bash("c-1", run)), result("c-2", "bash", "", false, nil)}, "unknown"},
		{"tool, running", started(), "running"},
		{"tool, success", started(reply(text("Waiting.")), ended("r-1", 0)), "exit 0"},
		{"tool, failure", started(ended("r-1", 2)), "exit 2"},
		{"tool, no exit code", started(ended("r-1", nil)), "unknown"},
		{"tool, another run", started(ended("r-2", 0)), "running"},
		{"tool, ended on an abandoned branch", started(ended("r-1", 0), reply(text("Done.")), at("back", "1", typed("Go on."))), "exit 0"},
		{"tool, neither ID given", []obj{started()[0], result("c-1", "mh_agent_run", "Started.", false, nil), ended("", 0)}, "running"},
		{"tool, not started", []obj{started()[0], result("c-1", "mh_agent_run", "mh isn't on PATH", true, nil)}, "failed"},
	} {
		tr := condense(t, jsonl(t, tc.entries...))
		if e := tr.Entries[0]; e.Kind != "agent-run" || e.Text != run || e.Status != tc.want {
			t.Errorf("%s: %+v, want status %q", tc.name, e, tc.want)
		}
	}
}

func TestCondenseBranches(t *testing.T) {
	for _, tc := range []struct {
		name    string
		entries []obj
		want    string
	}{
		{"abandoned twice", []obj{typed("a"), typed("b"), typed("c"), at("d", "1", typed("d")), typed("e"), at("f", "0", typed("f"))}, "a f"},
		{"back on the first branch", []obj{typed("a"), typed("b"), at("c", "0", typed("c")), at("d", "1", typed("d"))}, "a b d"},
		{"a second root", []obj{typed("a"), typed("b"), at("c", nil, typed("c")), typed("d")}, "c d"},
		{"ends with an entry that isn't shown", []obj{typed("a"), typed("b"), at("c", "0", obj{"type": "label", "targetId": "1"})}, "a"},
		{"unknown parent", []obj{typed("a"), typed("b"), at("c", "lost", typed("c"))}, "a b c"},
		{"its own parent", []obj{typed("a"), at("b", "b", typed("b"))}, "a b"},
	} {
		var got []string
		for _, e := range condense(t, jsonl(t, tc.entries...)).Entries {
			got = append(got, e.Text)
		}
		if s := strings.Join(got, " "); s != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, s, tc.want)
		}
	}
}

func TestCondenseLines(t *testing.T) {
	lines := strings.SplitAfter(jsonl(t, typed("a"), typed("lost"), reply(text("b"))), "\n")
	lines[2] = lines[2][:20] + "\n"
	tr := condense(t, strings.Join(lines, "")+`{"type":"message","mess`)
	if tr.Malformed != 1 || len(tr.Entries) != 2 || !tr.Started.Equal(t0) || !tr.Ended.Equal(t0.Add(2*time.Second)) {
		t.Errorf("%+v", tr)
	}
}

func writeSession(t *testing.T, path string, entries ...obj) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(jsonl(t, entries...)), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func conv(id, transcript string) harness.Conversation {
	return harness.Conversation{ID: id, Transcript: transcript}
}

const started = "2026-12-20T18-00-00-000Z_"

func TestFirstReplied(t *testing.T) {
	e := testutil.Env(t)
	dir := filepath.Join(e.Root, "sessions")
	path := func(id string) string { return filepath.Join(dir, started+id+".jsonl") }
	one := conv("s-1", writeSession(t, path("s-1"), typed("hi"), reply(text("ok"))))
	two := conv("s-2", writeSession(t, path("s-2"), typed("hi"), reply(bash("c-1", "ls"))))
	noReply := conv("s-typed", writeSession(t, path("s-typed"), typed("hi")))
	gone, unrecorded := conv("s-gone", path("s-gone")), conv("s-1", "")

	for _, tc := range []struct {
		name          string
		conversations []harness.Conversation
		want          *harness.Conversation
	}{
		{"first with a reply", []harness.Conversation{gone, unrecorded, noReply, two, one}, &two},
		{"relative path", []harness.Conversation{gone, conv("s-1", filepath.Join("sessions", started+"s-1.jsonl"))}, &one},
		{"none with a reply", []harness.Conversation{gone, noReply}, nil},
		{"no conversations", nil, nil},
	} {
		c, err := Harness{}.FirstReplied(e.Root, tc.conversations)
		if err != nil || (c == nil) != (tc.want == nil) || c != nil && *c != *tc.want {
			t.Errorf("%s: %+v, %v; want %+v", tc.name, c, err, tc.want)
		}
	}
	if c, err := (Harness{}).FirstReplied(e.Root, []harness.Conversation{conv("s-dir", dir), one}); c != nil || err == nil || !strings.Contains(err.Error(), dir) {
		t.Errorf("unreadable: %+v, %v", c, err)
	}
}

func TestFindTranscript(t *testing.T) {
	e := testutil.Env(t)
	taskDir := filepath.Join(e.Root, "tasks", "a.b:c_d")
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(e.Root, "link")
	if err := os.Symlink(taskDir, link); err != nil {
		t.Fatal(err)
	}
	slug := "--" + strings.ReplaceAll(e.Root[1:], "/", "-") + "-tasks-a.b-c_d--"
	agentDir := filepath.Join(e.Home, ".pi", "agent")
	const name = started + "s_1.jsonl"
	recorded := writeSession(t, filepath.Join(e.Root, "elsewhere", name), typed("hi"))
	inHome := writeSession(t, filepath.Join(agentDir, "sessions", slug, name), typed("hi"))
	writeSession(t, filepath.Join(agentDir, "sessions", "--other--", started+"s-other.jsonl"), typed("hi"))

	const agentVar, sessionVar = "PI_CODING_AGENT_DIR", "PI_CODING_AGENT_SESSION_DIR"
	for _, tc := range []struct {
		name    string
		env     map[string]string
		taskDir string
		c       harness.Conversation
		want    string
	}{
		{"recorded", nil, taskDir, conv("s_1", recorded), recorded},
		{"recorded with a relative path", nil, taskDir, conv("s_1", filepath.Join("..", "..", "elsewhere", name)), recorded},
		{"not recorded", nil, taskDir, conv("s_1", ""), inHome},
		{"recorded, but gone", nil, taskDir, conv("s_1", filepath.Join(e.Root, "gone.jsonl")), inHome},
		{"through a symlink", nil, link, conv("s_1", ""), inHome},
		{"agent folder", map[string]string{agentVar: filepath.Join(e.Root, "agent")}, taskDir, conv("s_1", ""), filepath.Join(e.Root, "agent", "sessions", slug, name)},
		{"agent folder in the home folder", map[string]string{agentVar: "~/agent"}, taskDir, conv("s_1", ""), filepath.Join(e.Home, "agent", "sessions", slug, name)},
		{"relative agent folder", map[string]string{agentVar: "agent"}, taskDir, conv("s_1", ""), filepath.Join(taskDir, "agent", "sessions", slug, name)},
		{"session folder", map[string]string{agentVar: "~/agent", sessionVar: "~/sessions"}, taskDir, conv("s_1", ""), filepath.Join(e.Home, "sessions", name)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if tc.env != nil {
				writeSession(t, tc.want, typed("hi"))
			}
			c, err := Harness{}.FindTranscript(tc.taskDir, tc.c)
			if err != nil || *c != conv("s_1", tc.want) {
				t.Errorf("%+v, %v; want %s", c, err, tc.want)
			}
		})
	}

	for id, want := range map[string]string{
		"":        "no record of an earlier coordinator conversation",
		"s-gone":  "no pi session s-gone: there's no *_s-gone.jsonl in " + filepath.Dir(inHome),
		"s-other": "no pi session s-other: ",
		"1":       "no pi session 1: ",
		"*":       "no pi session *: ",
	} {
		if c, err := (Harness{}).FindTranscript(taskDir, conv(id, "")); c != nil || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %+v, %v", id, c, err)
		}
	}
	if c, err := (Harness{}).FindTranscript(filepath.Join(e.Root, "tasks", "new"), conv("s-1", "")); c != nil || err == nil || !strings.Contains(err.Error(), "no pi session s-1: ") {
		t.Errorf("no session folder: %+v, %v", c, err)
	}
}
