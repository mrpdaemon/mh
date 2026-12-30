package fx

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/testutil"
	"github.com/mrpdaemon/mh/internal/transcript"
)

// recordedLog is from fx 0.0.21-3653e26 (dev). IDs, paths and some commands are
// replaced, and lines and fields that mh doesn't read are left out.
var recordedLog = filepath.Join("testdata", "session-recorded.jsonl")

func TestCondenseRecordedSession(t *testing.T) {
	f, err := os.Open(recordedLog)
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
		got = append(got, strings.TrimSpace(e.Kind+" "+e.From+e.To+e.Description+e.Status)+": "+first)
	}
	want := []string{
		"prompt: Reply with the single word: ready",
		"assistant: ready",
		"prompt: Reply with the single word: two",
		"assistant: two",
		"message a hook: Before you stop, run the shell command `echo stop-check` once, then stop.",
		"assistant: two",
		"prompt: Run the shell command `mh agent run reviewer --brief notes/r.md` and then tell me the secret word, or say unknown if you were not told one.",
		"message a hook: The secret word is plover.",
		"agent-run exit 0: mh agent run reviewer --brief notes/r.md",
		"assistant: The secret word is **plover** — it came from the `UserPromptSubmit` hook context attached to your message. The command ran cleanly (exit code 0, no output).",
		"prompt: Run the shell command `mh agent run explorer --brief notes/e.md`. If you cannot, just say so and stop; do not try anything else.",
		"agent-run failed: mh agent run explorer --brief notes/e.md",
		"assistant: I couldn't run it — permission was denied before the command executed, so `mh agent run explorer --brief notes/e.md` did not run.",
		"prompt: Run the shell command `mh agent run builder --brief notes/b.md` and then say done.",
		"agent-run canceled: mh agent run builder --brief notes/b.md",
		"marker: interrupted by the user",
		"prompt: Start one subagent whose whole task is: run the shell command `sleep 20; echo sub-done` and report its output. " +
			"Do not wait for it: end your turn right after starting it by saying \"started\". When its report arrives later, reply only \"got it\".",
		"dispatch probe-runner: Run this shell command and report its full output: sleep 20; echo sub-done",
		"assistant: started",
		"message probe-runner: Command completed with exit code 0 after 20027 ms.",
		"assistant: got it",
		"marker: context compacted",
		"prompt: Reply with the single word: after",
		"assistant: after",
		"prompt: Reply with the single word: resumed",
		"assistant: resumed",
	}
	if !slices.Equal(got, want) || tr.Malformed != 0 {
		t.Errorf("got %q\nwant %q\n%d malformed", got, want, tr.Malformed)
	}
	if !tr.Started.Equal(time.UnixMilli(1798536382400)) || !tr.Ended.Equal(time.UnixMilli(1798536683875)) {
		t.Errorf("from %v to %v", tr.Started, tr.Ended)
	}
}

type obj = map[string]any

var t0 = time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)

// jsonl writes records as lines, one second apart from t0.
func jsonl(t *testing.T, records ...obj) string {
	t.Helper()
	var b strings.Builder
	for i, r := range records {
		line := obj{"v": 1, "seq": i + 1, "ts": t0.Add(time.Duration(i) * time.Second).UnixMilli()}
		for k, v := range r {
			line[k] = v
		}
		data, err := json.Marshal(line)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(append(data, '\n'))
	}
	return b.String()
}

// event is a record of turn 1 that isn't an item.
func event(kind string) obj { return obj{"kind": kind, "turn": 1} }

func item(itemType string, data obj) obj {
	return obj{"kind": "item", "turn": 1, "type": itemType, "data": data}
}

func typed(text string) obj { return item("user", obj{"text": text, "work_id": nil}) }

func reply(text string) obj { return item("assistant", obj{"text": text}) }

func call(itemType, id, tool string, args any) obj {
	b, err := json.Marshal(args)
	if err != nil {
		panic(err)
	}
	return item(itemType, obj{"call_id": id, "tool_name": tool, "arguments_json": string(b)})
}

func shell(id, command string) obj {
	return call("tool_call", id, "shell", obj{"command": command, "action": "run"})
}

func subagent(args obj) obj { return call("tool_call", "call_s", "subagent", args) }

func result(id, status, preview string) obj {
	return item("tool_result", obj{"call_id": id, "tool_name": "shell", "status": status, "preview": preview})
}

func interrupted(reason string) obj {
	return obj{"kind": "turn_interrupted", "turn": 1, "reason": reason}
}

func condense(t *testing.T, records ...obj) *transcript.Transcript {
	t.Helper()
	tr, err := Harness{}.Condense(strings.NewReader(jsonl(t, records...)))
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestCondenseKinds(t *testing.T) {
	long := strings.Repeat("é", 700)
	clipped := long[:600*len("é")] + "…"
	report := func(body string) []obj {
		return []obj{typed("Subagent report (untrusted):\n" + body), item("author", obj{"by": "child"}), item("child_report", obj{"child": "c-2"})}
	}
	for _, tc := range []struct {
		name string
		recs []obj
		want []transcript.Entry
	}{
		{"prompt", []obj{typed("$mh-new-task ABC-12\nand test it"), item("author", obj{"by": "user"})}, []transcript.Entry{{Kind: "prompt", Text: "$mh-new-task ABC-12\nand test it"}}},
		{"dispatch, then a message to the same subagent",
			[]obj{subagent(obj{"action": "message", "agent": "step-1", "profile": "mh-builder", "message": long}), subagent(obj{"action": "message", "agent": "step-1", "message": "go on"})},
			[]transcript.Entry{{Kind: "dispatch", Description: "step-1", Text: clipped}, {Kind: "message", To: "step-1", Text: "go on"}}},
		{"other subagent action", []obj{subagent(obj{"action": "approve", "agent": "step-1"})}, nil},
		{"report", report(`{"agent":"step-1","outcome":"completed","output":"` + long + `"}` + "\n"), []transcript.Entry{{Kind: "message", From: "step-1", Text: clipped}}},
		{"failed report", report(`{"agent":"step-1","outcome":"failed","output":""}`), []transcript.Entry{{Kind: "message", From: "step-1", Text: "(failed)"}}},
		{"report in another format", report("It failed."), []transcript.Entry{{Kind: "message", From: "a subagent", Text: "Subagent report (untrusted):\nIt failed."}}},
		{"message that isn't a report", report(`{"agent":"step-1","message":"May I?"}`),
			[]transcript.Entry{{Kind: "message", From: "a subagent", Text: "Subagent report (untrusted):\n" + `{"agent":"step-1","message":"May I?"}`}}},
		{"report without its prompt", []obj{reply("ok"), item("child_report", obj{})}, []transcript.Entry{{Kind: "assistant", Text: "ok"}}},
		{"other steering", []obj{item("steering", obj{"text": "not that one"})}, []transcript.Entry{{Kind: "message", From: "fx or the user", Text: "not that one"}}},
		{"interrupted reply", []obj{item("assistant_running", obj{"text": "I will"}), item("interruption", obj{"reason": "cancelled", "partial_text": "I will"})},
			[]transcript.Entry{{Kind: "assistant", Text: "I will"}, {Kind: "marker", Text: "interrupted by the user"}}},
		{"interrupted otherwise", []obj{item("interruption", obj{"reason": "error"})}, []transcript.Entry{{Kind: "marker", Text: "interrupted"}}},

		{"empty reply", []obj{reply("\n\n")}, nil},
		{"other command", []obj{shell("call_1", "grep -rn 'mh agent run' docs")}, nil},
		{"other tool", []obj{call("tool_call", "call_1", "read_file", obj{"path": "/x"})}, nil},
		{"result without a call", []obj{result("call_9", "success", `{"state":"completed","exit_code":0}`)}, nil},
		{"unknown kind and type", []obj{event("new_thing"), item("new_thing", obj{"text": "x"})}, nil},
		{"unexpected field types", []obj{item("assistant", obj{"text": 5}), {"kind": "item", "turn": "x", "type": "user", "data": "x"}}, nil},
		{"unexpected arguments", []obj{shell("call_1", ""), call("tool_call", "call_2", "shell", 5), item("tool_call", obj{"tool_name": "shell", "arguments_json": "{"})}, nil},
	} {
		tr := condense(t, tc.recs...)
		for i := range tr.Entries {
			tr.Entries[i].Time = time.Time{}
		}
		if !slices.Equal(tr.Entries, tc.want) || tr.Malformed != 0 {
			t.Errorf("%s: %+v (%d malformed), want %+v", tc.name, tr.Entries, tr.Malformed, tc.want)
		}
	}
}

func TestCondenseAgentRunStatus(t *testing.T) {
	const run = "mh agent run reviewer --brief notes/b.md --out notes/r.md"
	for _, tc := range []struct {
		name string
		recs []obj
		want string
	}{
		{"success", []obj{result("call_1", "success", `{"state":"completed","exit_code":0,"duration_ms":4,"output_delta":""}`)}, "exit 0"},
		{"failure", []obj{result("call_1", "failure", `{"state":"completed","exit_code":12,"duration_ms":4}`)}, "exit 12"},
		{"cut preview", []obj{result("call_1", "success", `{"state":"completed","exit_code":3,"output_delta":"\"exit_code\":4 abc`)}, "exit 3"},
		{"refused", []obj{result("call_1", "failure", `{"error":{"type":"tool_permission_denied"}}`)}, "failed"},
		{"goes on in the background", []obj{result("call_1", "success", `{"state":"running","output_delta":""}`)}, "running"},
		{"no exit code", []obj{result("call_1", "success", `{"state":"completed","exit_code":null}`)}, "unknown"},
		{"another result", []obj{result("call_1", "success", "x")}, "unknown"},
		{"another call's result", []obj{result("call_2", "success", `{"state":"completed","exit_code":0}`)}, "unknown"},
		{"canceled", []obj{item("cancelled_command", obj{"call_id": "call_1"})}, "canceled"},
		{"no result", nil, "unknown"},
	} {
		tr := condense(t, append([]obj{shell("call_1", run)}, tc.recs...)...)
		if e := tr.Entries[0]; len(tr.Entries) != 1 || e.Kind != "agent-run" || e.Text != run || e.Status != tc.want {
			t.Errorf("%s: %+v, want status %q", tc.name, tr.Entries, tc.want)
		}
	}
}

// What a turn wrote before it was cut off is only in its running items.
func TestCondenseCutOff(t *testing.T) {
	running := []obj{
		typed("Review it."),
		item("assistant_running", obj{"text": "I start the review."}),
		call("tool_running", "call_1", "shell", obj{"command": "mh agent run reviewer"}),
	}
	at := func(second int) time.Time {
		return time.UnixMilli(t0.Add(time.Duration(second) * time.Second).UnixMilli())
	}
	want := []transcript.Entry{
		{Time: at(0), Kind: "prompt", Text: "Review it."},
		{Time: at(1), Kind: "assistant", Text: "I start the review."},
		{Time: at(2), Kind: "agent-run", Text: "mh agent run reviewer", Status: "unknown"},
	}
	tr := condense(t, append(slices.Clone(running), obj{"kind": "closed"})...)
	if !slices.Equal(tr.Entries, want) || !tr.Ended.Equal(at(3)) {
		t.Errorf("at the end: %+v\nwant %+v", tr, want)
	}
	tr = condense(t, append(slices.Clone(running), typed("Go on."))...)
	if want := append(slices.Clone(want), transcript.Entry{Time: at(3), Kind: "prompt", Text: "Go on."}); !slices.Equal(tr.Entries, want) {
		t.Errorf("before a prompt: %+v\nwant %+v", tr.Entries, want)
	}
	tr = condense(t, append(slices.Clone(running), reply("I start the review."), shell("call_1", "mh agent run reviewer"))...)
	if len(tr.Entries) != 3 {
		t.Errorf("when it went on: %+v", tr.Entries)
	}
}

func TestCondenseLines(t *testing.T) {
	in := jsonl(t, typed("a"), reply("b")) + "not json\n" + `{"v":1,"kind":"item","ty`
	tr, err := Harness{}.Condense(strings.NewReader(in))
	if err != nil || tr.Malformed != 1 || len(tr.Entries) != 2 || !tr.Started.Equal(t0) || !tr.Ended.Equal(t0.Add(time.Second)) {
		t.Errorf("%+v, %v", tr, err)
	}
	for version, line := range map[string]string{"2": `{"v":2,"kind":"item"}`, `"1b"`: `{"v":"1b"}`, "(none)": `{"kind":"item"}`} {
		tr, err := Harness{}.Condense(strings.NewReader(in + "\n" + line + "\n"))
		if tr != nil || err == nil || !strings.Contains(err.Error(), "version "+version+" ") {
			t.Errorf("version %s: %+v, %v", version, tr, err)
		}
	}
}

// writeLog writes records as conversation id's log in fx's folder home, and returns its path.
func writeLog(t *testing.T, home, id string, records ...obj) string {
	t.Helper()
	path := filepath.Join(home, "sessions", "v2", id, "log.jsonl")
	put(t, path, jsonl(t, records...))
	return path
}

func fxEnv(t *testing.T) (home string) {
	t.Helper()
	e := testutil.Env(t)
	testutil.Unsetenv(t, "FX_HOME")
	return filepath.Join(e.Home, ".fx")
}

func convs(ids ...string) (all []harness.Conversation) {
	for _, id := range ids {
		all = append(all, harness.Conversation{ID: id})
	}
	return all
}

func TestFirstRepliedAndFindTranscript(t *testing.T) {
	home := fxEnv(t)
	h := Harness{}
	writeLog(t, home, "c-silent", typed("hi"))
	first := writeLog(t, home, "c-first-step", typed("hi"), item("assistant_running", obj{"text": "ok"}))
	one := writeLog(t, home, "_c-1", typed("hi"), reply("ok"))
	writeLog(t, home, "c-2", typed("hi"), reply("ok"))
	future := writeLog(t, home, "c-future", obj{"v": 2})

	c, err := h.FirstReplied("", convs("c-gone", "c-silent", "_c-1", "c-2"))
	if err != nil || c == nil || *c != (harness.Conversation{ID: "_c-1", Transcript: one}) {
		t.Errorf("FirstReplied = %+v, %v", c, err)
	}
	if c, err := h.FirstReplied("", convs("c-silent", "c-first-step", "_c-1")); err != nil || c == nil || *c != (harness.Conversation{ID: "c-first-step", Transcript: first}) {
		t.Errorf("FirstReplied with a first step that didn't end = %+v, %v", c, err)
	}
	if c, err := h.FirstReplied("", convs("c-gone", "c-silent")); c != nil || err != nil {
		t.Errorf("FirstReplied without a reply = %+v, %v", c, err)
	}
	if c, err := h.FirstReplied("", convs("c-future", "_c-1")); c != nil || err == nil || !strings.Contains(err.Error(), future) || !strings.Contains(err.Error(), "version 2") {
		t.Errorf("FirstReplied in another version = %+v, %v", c, err)
	}

	if c, err := h.FindTranscript("", convs("_c-1")[0]); err != nil || *c != (harness.Conversation{ID: "_c-1", Transcript: one}) {
		t.Errorf("FindTranscript = %+v, %v", c, err)
	}
	for id, want := range map[string]string{"": "--session <id>", "c-gone": filepath.Join(home, "sessions", "v2", "c-gone", "log.jsonl")} {
		if c, err := h.FindTranscript("", harness.Conversation{ID: id}); c != nil || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("FindTranscript(%q) = %+v, %v; want an error with %q", id, c, err, want)
		}
	}

	other := t.TempDir()
	t.Setenv("FX_HOME", other)
	moved := writeLog(t, other, "_c-1", typed("hi"), reply("ok"))
	if c, err := h.FindTranscript("", convs("_c-1")[0]); err != nil || c.Transcript != moved {
		t.Errorf("FindTranscript with FX_HOME = %+v, %v; want %s", c, err, moved)
	}
}

func TestContinueCommand(t *testing.T) {
	home := fxEnv(t)
	turn := func(end ...obj) []obj {
		return append([]obj{event("turn_started"), typed("hi"), reply("ok")}, end...)
	}
	accepted, delivered := obj{"kind": "input_accepted", "id": 7}, obj{"kind": "input_delivered", "id": 7}
	for id, recs := range map[string][]obj{
		"done":        turn(accepted, delivered, event("turn_committed"), obj{"kind": "closed"}),
		"interrupted": turn(event("turn_cancelling"), interrupted("cancel")),
		"-dash":       turn(event("turn_committed")),
		"cut":         turn(),
		"cancelling":  turn(event("turn_cancelling")),
		"killed":      turn(interrupted("terminated"), obj{"kind": "closed"}),
		"waiting":     turn(event("turn_committed"), accepted),
		"silent":      {typed("hi")},
		"first-step":  {event("turn_started"), typed("hi"), item("assistant_running", obj{"text": "ok"})},
		// Hand-built: no log with a withdrawn prompt was seen.
		"withdrawn": turn(accepted, obj{"kind": "input_withdrawn", "id": 7}, event("turn_committed")),
		// Hand-built: no subagent that ended without a report was seen.
		"no-report": turn(event("turn_committed"), obj{"kind": "child_spawned", "work_id": "w"},
			obj{"kind": "child_finished", "work_id": "w", "data": obj{"report": false}}),
		// Hand-built from the recorded shapes: one of two subagents has reported.
		"one-left": turn(event("turn_committed"), obj{"kind": "child_spawned", "work_id": "a"}, obj{"kind": "child_spawned", "work_id": "b"},
			obj{"kind": "child_finished", "work_id": "b", "data": obj{"report": true}}, item("child_report", obj{"work_id": "b"}), event("turn_committed")),
	} {
		writeLog(t, home, id, recs...)
	}
	recorded, err := os.ReadFile(recordedLog)
	if err != nil {
		t.Fatal(err)
	}
	// The recorded session as it was when the subagent's turn had started, and when it had ended.
	for id, last := range map[string]string{"child-runs": `"kind":"turn_committed","turn":6}`, "child-ended": `"kind":"child_finished"`} {
		before, rest, ok := strings.Cut(string(recorded), last)
		if !ok {
			t.Fatalf("the recorded session has no %s", last)
		}
		line, _, _ := strings.Cut(rest, "\n")
		put(t, writeLog(t, home, id), before+last+line+"\n")
	}
	future := writeLog(t, home, "future", append(turn(event("turn_committed")), obj{"v": 2})...)
	l := &config.Loaded{Config: &config.Config{
		Models:    map[string]config.Model{"strongest": {ID: "some/model"}},
		Roles:     config.Roles{Coordinator: config.CoordinatorRole{Harness: "fx", Model: "strongest", Effort: "high"}},
		Harnesses: map[string]*config.Harness{"fx": {LaunchArgs: []string{"--auto"}}},
	}}
	in := harness.Launch{Task: "t1", Continue: true}

	for _, tc := range []struct {
		earlier []string
		want    string
	}{
		{[]string{"done", "cut"}, "done"},
		{[]string{"gone", "silent", "interrupted"}, "interrupted"},
		{[]string{"-dash", "done"}, "-dash"},
		{[]string{"withdrawn", "done"}, "withdrawn"},
		{[]string{"no-report", "done"}, "no-report"},
	} {
		got, err := Harness{}.ContinueCommand(l, in, convs(tc.earlier...), nil)
		if want := []string{"fx", "--model", "some/model", "--effort", "high", "--auto", "--resume", tc.want}; err != nil || !slices.Equal(got, want) {
			t.Errorf("%v: %q, %v; want %q", tc.earlier, got, err, want)
		}
	}
	const cut, runs = "was cut off in the middle of a turn", "ended while a subagent still ran"
	for id, want := range map[string]string{
		"cut": cut, "cancelling": cut, "killed": cut, "first-step": cut, "waiting": "has a prompt that fx hadn't started on",
		"child-runs": runs, "one-left": runs, "child-ended": "ended before a subagent's report was delivered",
	} {
		argv, err := Harness{}.ContinueCommand(l, in, convs("silent", id, "done"), nil)
		why, ok := errors.AsType[harness.StartAfresh](err)
		if argv != nil || !ok || !strings.Contains(string(why), " "+id+", "+want) {
			t.Errorf("%s: %q, %v; want to start afresh, since it %s", id, argv, err, want)
		}
	}
	for id, want := range map[string]string{"silent": "mh task run t1 ", "gone": "nothing to continue: ", "future": future} {
		argv, err := Harness{}.ContinueCommand(l, in, convs(id), nil)
		if _, ok := errors.AsType[harness.StartAfresh](err); argv != nil || err == nil || ok || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %q, %v; want an error with %q", id, argv, err, want)
		}
	}
}

// Wherever fx is killed in the recorded session, it would go on by itself from each prompt or report to the end of its
// turn, and may do so from the start of a subagent until its report is delivered.
func TestGoesOnRecordedSession(t *testing.T) {
	data, err := os.ReadFile(recordedLog)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "log.jsonl")
	log, open, child := "", false, false
	for line := range strings.Lines(string(data)) {
		log += line
		switch {
		case strings.Contains(line, `"kind":"input_accepted"`), strings.Contains(line, `"kind":"turn_started"`):
			open = true
		case strings.Contains(line, `"kind":"turn_committed"`), strings.Contains(line, `"kind":"turn_interrupted"`):
			open = false
		case strings.Contains(line, `"kind":"child_spawned"`):
			child = true
		case strings.Contains(line, `"type":"child_report"`):
			child = false
		}
		want := open || child
		put(t, path, log)
		if why, err := goesOn(path); err != nil || (why != "") != want {
			t.Errorf("after %s: %q, %v; want a reason: %v", line, why, err, want)
		}
	}
	if open || child {
		t.Error("the recorded session doesn't end cleanly")
	}
}
