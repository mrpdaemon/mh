package agy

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

// The transcripts here are made up, following the shapes in transcript_full.jsonl of agy 1.6.

type obj = map[string]any

var t0 = time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)

// jsonl writes records as lines, one second apart from t0.
func jsonl(t *testing.T, records ...obj) string {
	t.Helper()
	var b strings.Builder
	for i, r := range records {
		r["step_index"], r["created_at"] = i, t0.Add(time.Duration(i)*time.Second).Format(time.RFC3339)
		line, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(append(line, '\n'))
	}
	return b.String()
}

func typed(text string) obj {
	return obj{"source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE", "content": "<USER_REQUEST>\n" + text +
		"\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: 2026-12-20T10:00:00-08:00.\n</ADDITIONAL_METADATA>\n" +
		"<USER_SETTINGS_CHANGE>\nmade up\n</USER_SETTINGS_CHANGE>"}
}

func reply(content string, calls ...obj) obj {
	r := obj{"source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE", "model": "m", "input_tokens": 1}
	if content != "" {
		r["content"] = content
	}
	if calls != nil {
		r["tool_calls"] = calls
	}
	return r
}

func toolCall(name string, args obj) obj { return obj{"name": name, "args": args} }

func command(line string) obj {
	return toolCall("run_command", obj{"BypassSandbox": true, "CommandLine": line, "WaitMsBeforeAsync": 500, "toolSummary": "x"})
}

func result(status, content string) obj {
	return obj{"source": "MODEL", "type": "GENERIC", "status": status, "content": "Created At: 2026-12-20T10:00:00-08:00\n" + content}
}

func exited(code int) obj {
	r := result("DONE", fmt.Sprintf("Completed At: 2026-12-20T10:00:01-08:00\nCommand exited with code %d.\n\nCommand output:\nx", code))
	r["exit_code"] = code
	return r
}

func running(task, line string) obj {
	return result("RUNNING", "Tool is running as a background task with task id: "+task+"\nTask Description: "+line+"\nTask logs are available at: file:///x")
}

func message(sender, content string) obj {
	return obj{"source": "SYSTEM", "type": "SYSTEM_MESSAGE", "status": "DONE", "content": "The following is a <SYSTEM_MESSAGE> not actually sent by the user.\n\n" +
		"<SYSTEM_MESSAGE>\n[Message] timestamp=2026-12-20T18:00:00Z sender=" + sender + " priority=MESSAGE_PRIORITY_HIGH content=" + content + "\n</SYSTEM_MESSAGE>"}
}

func finished(task, how string) obj {
	return message(task, `Task id "`+task+`" finished with result:`+"\nDuration: 11m0s\n"+how+"\nCommand output:\nCommand exited with code 9.\r\n\nLog: file:///x")
}

func canceled(task string) obj {
	return message(task, `Task id "`+task+`" was canceled with result:`+"\nTool execution was canceled")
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
	thinking := reply("Done.")
	thinking["thinking"] = "hmm"
	onlyThinking := reply("")
	onlyThinking["thinking"] = "hmm"
	for _, tc := range []struct {
		name string
		rec  obj
		want []transcript.Entry
	}{
		{"prompt", typed("Fix ABC-12\nand test it"), []transcript.Entry{{Kind: "prompt", Text: "Fix ABC-12\nand test it"}}},
		{"command", typed("/mh-new-task ABC-12"), []transcript.Entry{{Kind: "prompt", Text: "/mh-new-task ABC-12"}}},
		{"cut prompt", obj{"type": "USER_INPUT", "content": "<USER_REQUEST>\nFix"}, []transcript.Entry{{Kind: "prompt", Text: "Fix"}}},
		{"assistant", thinking, []transcript.Entry{{Kind: "assistant", Text: "Done."}}},
		{"dispatch", reply("", toolCall("invoke_subagent", obj{"Role": "Step 1\nBuilder", "Prompt": long, "TypeName": "mh-builder", "Workspace": "inherit"})),
			[]transcript.Entry{{Kind: "dispatch", Description: "Step 1 Builder", Text: long[:600*len("é")] + "…"}}},
		{"message", reply("", toolCall("send_message", obj{"Recipient": "c-2", "Message": "go on"})),
			[]transcript.Entry{{Kind: "message", To: "c-2", Text: "go on"}}},
		{"text and parallel calls", reply("Two at once.", toolCall("invoke_subagent", obj{"Role": "A", "Prompt": "a"}), command("make test"), command("mh agent run reviewer")),
			[]transcript.Entry{{Kind: "assistant", Text: "Two at once."}, {Kind: "dispatch", Description: "A", Text: "a"}, {Kind: "agent-run", Text: "mh agent run reviewer", Status: "unknown"}}},
		{"compaction", obj{"type": "CHECKPOINT", "status": "DONE", "content": "# Resuming from a compaction"}, []transcript.Entry{{Kind: "marker", Text: "context compacted"}}},

		{"only thinking", onlyThinking, nil},
		{"empty prompt", typed(" "), nil},
		{"input without a request", obj{"type": "USER_INPUT", "content": "<ADDITIONAL_METADATA>x</ADDITIONAL_METADATA>"}, nil},
		{"other tool", reply("", toolCall("read_file", obj{"Path": "/x"})), nil},
		{"other command", reply("", command("grep -rn 'mh agent run' docs")), nil},
		{"subagent's report", message("c-2", "**Status:** done"), nil},
		{"result without a call", exited(1), nil},
		{"unknown type", obj{"type": "NEW_THING", "content": "x"}, nil},
		{"unexpected field types", obj{"type": "PLANNER_RESPONSE", "content": 5, "exit_code": "x", "tool_calls": obj{}}, nil},
		{"unexpected arguments", reply("", toolCall("run_command", obj{"CommandLine": 5}), obj{"name": "send_message", "args": "x"}), nil},
	} {
		tr := condense(t, tc.rec)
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
	const run = "mh agent run reviewer --brief notes/b.md --out notes/r.md"
	background := func() obj { return running("c-1/task-2", run) }
	for _, tc := range []struct {
		name string
		recs []obj
		want string
	}{
		{"success", []obj{exited(0)}, "exit 0"},
		{"failure", []obj{exited(12)}, "exit 12"},
		{"refused", []obj{result("ERROR", "Encountered error in step execution: x")}, "failed"},
		{"interrupted", []obj{result("CANCELED", "x")}, "canceled"},
		{"no result", nil, "unknown"},
		{"no exit code", []obj{result("DONE", "x")}, "unknown"},
		{"interrupted, then another call", []obj{typed("stop"), reply("", command("ls")), exited(3)}, "unknown"},
		{"background", []obj{background()}, "running"},
		{"background success", []obj{background(), reply("Waiting."), finished("c-1/task-2", "Command exited with code 0.\n")}, "exit 0"},
		{"background failure", []obj{background(), finished("c-1/task-2", "Command exited with code 2.\n")}, "exit 2"},
		{"background, no exit code", []obj{background(), finished("c-1/task-2", "")}, "unknown"},
		{"background canceled", []obj{background(), canceled("c-1/task-2")}, "canceled"},
		{"another task canceled", []obj{background(), canceled("c-1/task-3")}, "running"},
		{"still running", []obj{background(), message("c-1/task-2", "Background command is still running after 15s: "+run)}, "running"},
		{"another task", []obj{background(), finished("c-1/task-3", "Command exited with code 2.\n")}, "running"},
		{"a message that quotes one", []obj{background(), message("c-2", "I saw:\n"+finished("c-1/task-2", "Command exited with code 2.\n")["content"].(string))}, "running"},
	} {
		tr := condense(t, append([]obj{reply("", command(run))}, tc.recs...)...)
		if e := tr.Entries[0]; e.Kind != "agent-run" || e.Text != run || e.Status != tc.want {
			t.Errorf("%s: %+v, want status %q", tc.name, e, tc.want)
		}
	}
}

// Results don't name their call: they come in the calls' order, also of calls that make no entry.
func TestCondenseParallelCalls(t *testing.T) {
	tr := condense(t,
		reply("", command("make test"), command("mh agent run a"), toolCall("read_file", obj{"Path": "/x"}), command("mh agent run b"), command("mh agent run c")),
		exited(1), running("c-1/task-2", "mh agent run a"), result("ERROR", "x"), exited(4), running("c-1/task-5", "mh agent run c"),
		finished("c-1/task-5", "Command exited with code 5.\n"), finished("c-1/task-2", "Command exited with code 2.\n"))
	var got []string
	for _, e := range tr.Entries {
		got = append(got, e.Text+": "+e.Status)
	}
	if want := []string{"mh agent run a: exit 2", "mh agent run b: exit 4", "mh agent run c: exit 5"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestCondenseLines(t *testing.T) {
	in := jsonl(t, typed("a"), reply("b")) + "not json\n" + `{"type":"PLANNER_RESPONSE","conte`
	tr, err := Harness{}.Condense(strings.NewReader(in))
	if err != nil || tr.Malformed != 1 || len(tr.Entries) != 2 || !tr.Started.Equal(t0) || !tr.Ended.Equal(t0.Add(time.Second)) {
		t.Errorf("%+v, %v", tr, err)
	}
}

// writeTranscript writes records to path and returns it.
func writeTranscript(t *testing.T, path string, records ...obj) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(jsonl(t, records...)), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// inBrain is a file of conversation id in agy's own folder.
func inBrain(e *testutil.Environment, id, name string) string {
	return filepath.Join(e.Home, ".gemini", "antigravity-cli", "brain", id, ".system_generated", "logs", name)
}

func conv(id, transcript string) harness.Conversation {
	return harness.Conversation{ID: id, Transcript: transcript}
}

func TestFirstRepliedAndFindTranscript(t *testing.T) {
	e := testutil.Env(t)
	const shortened = "transcript.jsonl"
	one := writeTranscript(t, inBrain(e, "c-1", transcriptName), typed("hi"), reply("ok"))
	writeTranscript(t, inBrain(e, "c-1", shortened), typed("hi"), reply("ok"))
	two := writeTranscript(t, inBrain(e, "c-2", transcriptName), typed("hi"), reply("ok"))
	writeTranscript(t, inBrain(e, "c-short", shortened), typed("hi"), reply("ok"))
	cleared := writeTranscript(t, inBrain(e, "c-cleared", transcriptName), typed("/clear"))
	recorded := writeTranscript(t, filepath.Join(e.Root, "elsewhere", transcriptName), typed("hi"), reply("ok"))
	recordedShort := writeTranscript(t, filepath.Join(e.Root, "short", shortened), typed("hi"), reply("ok"))

	for _, tc := range []struct {
		name          string
		conversations []harness.Conversation
		want          harness.Conversation
	}{
		{"first with a reply", []harness.Conversation{conv("c-gone", ""), conv("c-cleared", ""), conv("c-short", ""), conv("c-1", ""), conv("c-2", "")}, conv("c-1", one)},
		{"recorded elsewhere", []harness.Conversation{conv("c-1", recorded)}, conv("c-1", recorded)},
		{"shortened one recorded", []harness.Conversation{conv("c-1", inBrain(e, "c-1", shortened))}, conv("c-1", one)},
		{"only the shortened one where it was recorded", []harness.Conversation{conv("c-1", recordedShort)}, conv("c-1", one)},
		{"recorded, but gone", []harness.Conversation{conv("c-1", filepath.Join(e.Root, "gone", transcriptName))}, conv("c-1", one)},
	} {
		c, err := Harness{}.FirstReplied(e.Root, tc.conversations)
		if err != nil || c == nil || *c != tc.want {
			t.Errorf("%s: %+v, %v; want %+v", tc.name, c, err, tc.want)
		}
	}
	for _, none := range [][]harness.Conversation{nil, {conv("c-gone", ""), conv("c-cleared", "")}} {
		if c, err := (Harness{}).FirstReplied(e.Root, none); c != nil || err != nil {
			t.Errorf("FirstReplied(%v) = %+v, %v", none, c, err)
		}
	}
	for _, tc := range []struct {
		name    string
		c, want harness.Conversation
	}{
		{"by ID", conv("c-2", ""), conv("c-2", two)},
		{"by ID, recorded", conv("c-9", recorded), conv("c-9", recorded)},
		{"by ID, without a reply", conv("c-cleared", ""), conv("c-cleared", cleared)},
	} {
		c, err := Harness{}.FindTranscript(e.Root, tc.c)
		if err != nil || *c != tc.want {
			t.Errorf("%s: %+v, %v; want %+v", tc.name, c, err, tc.want)
		}
	}
	for id, want := range map[string]string{
		"": "no record of an earlier coordinator conversation", "c-gone": "no agy conversation c-gone: ", "c-short": "no agy conversation c-short: ",
	} {
		if c, err := (Harness{}).FindTranscript(e.Root, conv(id, "")); c != nil || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %+v, %v", id, c, err)
		}
	}
}
