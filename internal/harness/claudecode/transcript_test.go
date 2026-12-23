package claudecode

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// The transcripts here are made up, following the shapes probe P9 found.

type obj = map[string]any

var t0 = time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)

// jsonl writes records as lines, one second apart from t0 unless they have their own timestamp.
func jsonl(t *testing.T, records ...obj) string {
	t.Helper()
	var b strings.Builder
	for i, r := range records {
		if _, ok := r["timestamp"]; !ok {
			r["timestamp"] = t0.Add(time.Duration(i) * time.Second).Format("2006-01-02T15:04:05.000Z")
		}
		line, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(append(line, '\n'))
	}
	return b.String()
}

// with returns r with extra keys set.
func with(r obj, kv ...any) obj {
	for i := 0; i < len(kv); i += 2 {
		r[kv[i].(string)] = kv[i+1]
	}
	return r
}

func user(content any) obj {
	return obj{"type": "user", "entrypoint": "cli", "message": obj{"role": "user", "content": content}}
}

func typed(content any) obj { return with(user(content), "origin", obj{"kind": "human"}) }

func text(s string) []any { return []any{obj{"type": "text", "text": s}} }

func assistant(blocks ...any) obj {
	return obj{"type": "assistant", "message": obj{"role": "assistant", "content": blocks}}
}

func reply() obj { return assistant(text("ok")...) }

// cleared is what Claude Code writes to the new session's transcript on /clear.
func cleared() []obj {
	return []obj{
		with(user("<local-command-caveat>made up</local-command-caveat>"), "isMeta", true),
		user("<command-name>/clear</command-name>\n<command-message>clear</command-message>\n<command-args></command-args>"),
		{"type": "system", "subtype": "local_command", "content": "<local-command-stdout></local-command-stdout>"},
	}
}

func toolUse(id, name string, input obj) obj {
	return assistant(obj{"type": "tool_use", "id": id, "name": name, "input": input})
}

func bash(id, command string) obj { return toolUse(id, "Bash", obj{"command": command}) }

func result(id string, isError bool, content any, toolUseResult any) obj {
	return with(user([]any{obj{"type": "tool_result", "tool_use_id": id, "is_error": isError, "content": content}}),
		"toolUseResult", toolUseResult)
}

func queued(mode, originKind, prompt string) obj {
	a := obj{"type": "queued_command", "commandMode": mode, "prompt": prompt}
	if originKind != "" {
		a["origin"] = obj{"kind": originKind}
	}
	return obj{"type": "attachment", "attachment": a}
}

func notice(id, status, summary string) string {
	return "<task-notification>\n<task-id>b1</task-id>\n<tool-use-id>" + id + "</tool-use-id>\n<output-file>/tmp/b1</output-file>\n" +
		"<status>" + status + "</status>\n<summary>" + summary + "</summary>\n</task-notification>"
}

func condense(t *testing.T, records ...obj) *Transcript {
	t.Helper()
	tr, err := Condense(strings.NewReader(jsonl(t, records...)))
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func writeSession(t *testing.T, dir, id string, age time.Duration, records ...obj) {
	t.Helper()
	path := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(path, []byte(jsonl(t, records...)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, time.Time{}, t0.Add(-age)); err != nil {
		t.Fatal(err)
	}
}

func TestInteractive(t *testing.T) {
	dir := t.TempDir()
	headless := func() obj { return with(user("review"), "entrypoint", "sdk-cli") }
	for name, tc := range map[string]struct {
		records []obj
		want    bool
	}{
		"replied":                {[]obj{typed("hi"), reply()}, true},
		"no reply":               {[]obj{typed("hi")}, false},
		"only a sidechain reply": {[]obj{typed("hi"), with(reply(), "isSidechain", true)}, false},
		"cleared":                {cleared(), false},
		"cleared, then replied":  {append(cleared(), typed("hi"), reply()), true},
		"headless":               {[]obj{headless(), reply(), typed("hi"), reply()}, false},
		"reply before headless":  {[]obj{reply(), headless()}, false},
		"later headless prompt":  {[]obj{typed("hi"), headless(), reply()}, true},
	} {
		writeSession(t, dir, "s", 0, tc.records...)
		if got, err := interactive(TranscriptPath(dir, "s")); err != nil || got != tc.want {
			t.Errorf("%s: %v, %v; want %v", name, got, err, tc.want)
		}
	}
}

func TestFindSession(t *testing.T) {
	dir := t.TempDir()
	mode := obj{"type": "mode", "mode": "default"}
	writeSession(t, dir, "s-caller", 0, mode, typed("live"), reply())
	writeSession(t, dir, "s-headless", time.Minute, mode, with(user("review"), "entrypoint", "sdk-cli"), reply(), user("later"))
	writeSession(t, dir, "s-empty", 2*time.Minute, mode)
	writeSession(t, dir, "s-new", 3*time.Minute, mode, typed("hi"), reply(), with(user("x"), "entrypoint", "sdk-cli"))
	noEntrypoint := typed("old")
	delete(noEntrypoint, "entrypoint")
	writeSession(t, dir, "s-old", 4*time.Minute, noEntrypoint, reply())
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "s-dir.jsonl"), 0o755); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ id, caller, want string }{
		{"", "s-caller", "s-new"},
		{"", "", "s-caller"},
		{"", "s-elsewhere", "s-caller"},
		{"s-old", "s-caller", "s-old"},
		{"s-caller", "s-caller", "s-caller"},
		{"s-headless", "", "s-headless"},
		{"s-empty", "", "s-empty"},
	} {
		s, err := FindSession(dir, tc.id, tc.caller)
		if err != nil || s.ID != tc.want || s.Path != filepath.Join(dir, tc.want+".jsonl") {
			t.Errorf("FindSession(%q, caller %q) = %+v, %v; want %s", tc.id, tc.caller, s, err, tc.want)
		}
	}

	_, err := FindSession(dir, "s-nope", "")
	if err == nil {
		t.Fatal("no error for an unknown session")
	}
	var listed []string
	for _, line := range strings.Split(err.Error(), "\n")[1:] {
		listed = append(listed, strings.Fields(line)[0])
	}
	if want := []string{"s-caller", "s-headless", "s-empty", "s-new", "s-old"}; !strings.Contains(err.Error(), "no session s-nope") || !slices.Equal(listed, want) {
		t.Errorf("unknown session: %v\nlisted %q, want %q", err, listed, want)
	}

	if err := os.Remove(filepath.Join(dir, "s-old.jsonl")); err != nil {
		t.Fatal(err)
	}
	if s, err := FindSession(dir, "", "s-new"); err != nil || s.ID != "s-caller" {
		t.Errorf("skipping s-new: %+v, %v", s, err)
	}
	if err := os.Remove(filepath.Join(dir, "s-new.jsonl")); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing")
	for d, id := range map[string]string{dir: "", missing: "", missing + "2": "s-1"} {
		if _, err := FindSession(d, id, "s-caller"); err == nil || !strings.Contains(err.Error(), d) || !strings.Contains(err.Error(), "Claude Code transcripts") {
			t.Errorf("FindSession(%s, %q) error: %v", d, id, err)
		}
	}
}

func TestCondenseKinds(t *testing.T) {
	long := strings.Repeat("é", 700)
	for _, tc := range []struct {
		name string
		rec  obj
		want []Entry
	}{
		{"typed prompt", typed(" Fix ABC-12 \n"), []Entry{{Kind: "prompt", Text: "Fix ABC-12"}}},
		{"typed prompt with an image", typed([]any{obj{"type": "image"}, obj{"type": "text", "text": "look"}}), []Entry{{Kind: "prompt", Text: "look"}}},
		{"typed prompt that quotes a tag", typed("<system-reminder> is a tag"), []Entry{{Kind: "prompt", Text: "<system-reminder> is a tag"}}},
		{"prompt without an origin", user("Fix it"), []Entry{{Kind: "prompt", Text: "Fix it"}}},
		{"prompt without an origin, in blocks", user(text("Fix it")), []Entry{{Kind: "prompt", Text: "Fix it"}}},
		{"mid-turn prompt", queued("prompt", "human", "also this"), []Entry{{Kind: "prompt", Text: "also this"}}},
		{"plugin command", typed("<command-message>mh:new-task</command-message>\n<command-name>/mh:new-task</command-name>\n<command-args>ABC-12 \"b\"</command-args>"),
			[]Entry{{Kind: "prompt", Text: `/mh:new-task ABC-12 "b"`}}},
		{"built-in command", user("<command-name>/clear</command-name>\n    <command-message>clear</command-message>\n    <command-args></command-args>"),
			[]Entry{{Kind: "prompt", Text: "/clear"}}},
		{"shell command", user("<bash-input> ls -l</bash-input>"), []Entry{{Kind: "prompt", Text: "! ls -l"}}},
		{"assistant", assistant(obj{"type": "thinking", "thinking": "hmm"}, obj{"type": "text", "text": "Done."}), []Entry{{Kind: "assistant", Text: "Done."}}},
		{"progress update", with(assistant(
			obj{"type": "text", "text": "a"}, obj{"type": "thinking", "thinking": "Checking the config next.\n", "signature": "x"}, obj{"type": "text", "text": "b"}),
			"thinkingDisplay", "updates"),
			[]Entry{{Kind: "assistant", Text: "a"}, {Kind: "assistant", Text: "Checking the config next."}, {Kind: "assistant", Text: "b"}}},
		{"dispatch", toolUse("t1", "Agent", obj{"description": "Build\nstep 1", "prompt": long, "model": "x"}),
			[]Entry{{Kind: "dispatch", Description: "Build step 1", Text: long[:600*len("é")] + "…"}}},
		{"dispatch, older name", toolUse("t1", "Task", obj{"description": "Look", "prompt": long[:600*len("é")]}),
			[]Entry{{Kind: "dispatch", Description: "Look", Text: long[:600*len("é")]}}},
		{"message", toolUse("t1", "SendMessage", obj{"to": "builder", "message": "go on", "summary": "s", "recipient": "builder", "content": "go on"}),
			[]Entry{{Kind: "message", To: "builder", Text: "go on"}}},
		{"structured message", toolUse("t1", "SendMessage", obj{"to": "builder", "message": obj{"type": "stop"}}),
			[]Entry{{Kind: "message", To: "builder", Text: `{"type":"stop"}`}}},
		{"interrupt", with(user(text("[Request interrupted by user]")), "interruptedMessageId", "m1"), []Entry{{Kind: "marker", Text: "interrupted by the user"}}},
		{"interrupted tool use", user(text("[Request interrupted by user for tool use]")), []Entry{{Kind: "marker", Text: "interrupted by the user"}}},
		{"compaction", obj{"type": "system", "subtype": "compact_boundary", "content": "Conversation compacted"}, []Entry{{Kind: "marker", Text: "context compacted"}}},
		{"control characters", assistant(obj{"type": "text", "text": "\x1b[1;31mred\x1b[0m\tx\r\n\x1b]0;title\x07y\x00\x7f\u009b2Jz \x1b]open"}),
			[]Entry{{Kind: "assistant", Text: "red\tx\nyz open"}}},

		{"sidechain", with(typed("x"), "isSidechain", true), nil},
		{"command expansion", with(user(text("Expanded")), "isMeta", true), nil},
		{"meta assistant", with(assistant(obj{"type": "text", "text": "x"}), "isMeta", true), nil},
		{"subagent hand-back", with(user("report"), "origin", obj{"kind": "peer"}), nil},
		{"task notification", with(user(notice("t9", "completed", "x")), "origin", obj{"kind": "task-notification"}), nil},
		{"mid-turn notification", queued("task-notification", "", notice("t9", "completed", "x")), nil},
		{"mid-turn prompt from an agent", queued("prompt", "peer", "x"), nil},
		{"other attachment", obj{"type": "attachment", "attachment": obj{"type": "file", "prompt": "x"}}, nil},
		{"tool result", result("t9", false, "out", obj{"stdout": "out"}), nil},
		{"compaction summary", with(user("This session is being continued"), "isCompactSummary", true), nil},
		{"command output", user("<local-command-stdout>x</local-command-stdout>"), nil},
		{"shell output", user("<bash-stdout>x</bash-stdout><bash-stderr></bash-stderr>"), nil},
		{"shell errors", user("<bash-stderr>x</bash-stderr>"), nil},
		{"notification without an origin", user(notice("t9", "completed", "x")), nil},
		{"reminder", user("\n<system-reminder>x</system-reminder>"), nil},
		{"empty prompt", typed(" "), nil},
		{"thinking", assistant(obj{"type": "thinking", "thinking": "hmm"}), nil},
		{"thinking, displayed otherwise", with(assistant(obj{"type": "thinking", "thinking": "hmm"}), "thinkingDisplay", "summarized"), nil},
		{"empty progress update", with(assistant(obj{"type": "thinking", "thinking": "", "signature": "x"}), "thinkingDisplay", "updates"), nil},
		{"other tool", toolUse("t1", "Read", obj{"file_path": "/x"}), nil},
		{"other shell command", bash("t1", "make test"), nil},
		{"other system record", obj{"type": "system", "subtype": "local_command", "content": "x"}, nil},
		{"bookkeeping", obj{"type": "last-prompt", "prompt": "x", "message": "x"}, nil},
		{"unexpected field types", obj{"type": "user", "isMeta": "no", "origin": []any{}, "message": 5, "attachment": "x"}, nil},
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
	call := bash("t1", run)
	background := result("t1", false, "Command running in background", obj{"backgroundTaskId": "b1"})
	arrives := func(text string) obj { return with(user(text), "origin", obj{"kind": "task-notification"}) }
	for _, tc := range []struct {
		name string
		recs []obj
		want string
	}{
		{"success", []obj{result("t1", false, "ok", obj{"stdout": "ok"})}, "exit 0"},
		{"success, in blocks", []obj{result("t1", false, text("Exit code 3 was seen"), []any{})}, "exit 0"},
		{"failure", []obj{result("t1", true, "Exit code 12\nREVIEW FAILED", "Error: Exit code 12")}, "exit 12"},
		{"failure, in blocks", []obj{result("t1", true, text("Exit code 1"), "Error")}, "exit 1"},
		{"denied", []obj{result("t1", true, "Permission denied", "Error")}, "failed"},
		{"no result", nil, "unknown"},
		{"another call's result", []obj{result("t2", false, "ok", obj{})}, "unknown"},
		{"background", []obj{background}, "running"},
		{"background success", []obj{background, arrives(notice("t1", "completed", `Background command "exit code 7" completed (exit code 0)`))}, "exit 0"},
		{"background failure, mid-turn", []obj{background,
			queued("task-notification", "", notice("t1", "failed", `Background command "Review" failed with exit code 2`))}, "exit 2"},
		{"mid-turn with an origin", []obj{background,
			queued("task-notification", "task-notification", notice("t1", "failed", `failed with exit code 2`))}, "exit 2"},
		{"background killed", []obj{background, arrives(notice("t1", "killed", `Background command "Review" was stopped`))}, "killed"},
		{"background killed, with an exit code in its description",
			[]obj{background, arrives(notice("t1", "killed", `Background command "retry on exit code 1" was stopped`))}, "killed"},
		{"another call's notification", []obj{background, arrives(notice("t2", "completed", "(exit code 0)"))}, "running"},
		{"a typed notification", []obj{background, typed(notice("t1", "completed", "(exit code 0)"))}, "running"},
		{"a notification without an origin", []obj{background, user(notice("t1", "completed", "(exit code 0)"))}, "running"},
		{"a mid-turn notification from an agent", []obj{background, queued("task-notification", "peer", notice("t1", "completed", "(exit code 0)"))}, "running"},
	} {
		tr := condense(t, append([]obj{call}, tc.recs...)...)
		if e := tr.Entries[0]; e.Kind != "agent-run" || e.Text != run || e.Status != tc.want {
			t.Errorf("%s: %+v, want status %q", tc.name, e, tc.want)
		}
	}
}

func TestCondenseAgentRunWithoutID(t *testing.T) {
	tr := condense(t, bash("", "mh agent run reviewer"),
		result("", true, "Exit code 1", "Error"),
		with(user(notice("", "completed", "(exit code 0)")), "origin", obj{"kind": "task-notification"}))
	if len(tr.Entries) != 1 || tr.Entries[0].Status != "unknown" {
		t.Errorf("a run without a tool-use ID took another call's status: %+v", tr.Entries)
	}
}

// An `mh agent run` that's only inside an escape sequence makes no entry, so its status must go nowhere.
func TestCondenseAgentRunInEscapeSequence(t *testing.T) {
	hidden := func() obj { return bash("t1", "\x1b]0;;mh agent run \x07") }
	arrives := func(text string) obj { return with(user(text), "origin", obj{"kind": "task-notification"}) }
	for name, status := range map[string]func() obj{
		"result":                func() obj { return result("t1", true, "Exit code 3", "Error") },
		"background result":     func() obj { return result("t1", false, "Running", obj{"backgroundTaskId": "b1"}) },
		"notification":          func() obj { return arrives(notice("t1", "failed", "failed with exit code 3")) },
		"notification, no code": func() obj { return arrives(notice("t1", "killed", "was stopped")) },
		"mid-turn notification": func() obj { return queued("task-notification", "", notice("t1", "failed", "exit code 3")) },
	} {
		if tr := condense(t, hidden(), status()); len(tr.Entries) != 0 {
			t.Errorf("%s: %+v, want no entries", name, tr.Entries)
		}
		tr := condense(t, bash("t0", "mh agent run explorer"), hidden(), typed("next"), bash("t2", "mh agent run reviewer"),
			status(), result("t2", true, "Exit code 4", "Error"))
		var got []string
		for _, e := range tr.Entries {
			got = append(got, e.Kind+" "+e.Status)
		}
		if want := []string{"agent-run unknown", "prompt ", "agent-run exit 4"}; !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

func TestAgentRunLines(t *testing.T) {
	for command, want := range map[string]string{
		"mh agent run reviewer":                                    "mh agent run reviewer",
		"cd /x\n  mh agent run reviewer --resume\necho done":       "mh agent run reviewer --resume",
		"cd /x && mh agent run reviewer; echo $?":                  "cd /x && mh agent run reviewer; echo $?",
		"out=$(mh agent run reviewer)":                             "out=$(mh agent run reviewer)",
		`MH_DEBUG=1 A="b c" nice -n10 ./bin/mh agent run reviewer`: `MH_DEBUG=1 A="b c" nice -n10 ./bin/mh agent run reviewer`,
		`nice -n 10 "$HOME/bin/mh" agent run reviewer`:             `nice -n 10 "$HOME/bin/mh" agent run reviewer`,
		"nice mh agent run reviewer":                               "nice mh agent run reviewer",
		"nice \\\n  mh agent run reviewer \\\n  --brief b":         "nice    mh agent run reviewer    --brief b",
		"mh agent run reviewer --out a &\nmh agent run explorer &": "mh agent run reviewer --out a &\nmh agent run explorer &",
		"grep -rn 'mh agent run' docs":                             "",
		"echo mh agent run reviewer":                               "",
		"git log --grep 'the mh agent run reviewer'":               "",
		"mh agent running":                                         "",
		"mh agent runs; mh task list":                              "",
		"xmh agent run reviewer":                                   "",
		"mh task list | grep x":                                    "",
		"\x1b]0;;mh agent run \x07":                                "",
		"\x1b[1mmh agent run reviewer\x1b[0m\r\n":                  "mh agent run reviewer",
	} {
		if got := agentRunLines(command); got != want {
			t.Errorf("agentRunLines(%q) = %q, want %q", command, got, want)
		}
	}
}

// Text that a command only writes or passes on runs nothing. In these, `mh agent run fake` never runs.
func TestAgentRunLinesInText(t *testing.T) {
	const fake, real = "mh agent run fake\n", "mh agent run reviewer"
	for name, tc := range map[string]struct{ command, want string }{
		"heredoc":                     {"cat > notes.md <<E\n" + fake + "E", ""},
		"single-quoted end":           {"cat > notes.md <<'E'\nit's\n" + fake + "E\n" + real, real},
		"double-quoted end":           {"cat <<\"END OF IT\"\n" + fake + "END OF IT\n" + real, real},
		"escaped end":                 {"cat <<\\E\n" + fake + "E\n" + real, real},
		"space before the end word":   {"cat << 'E' > notes.md\n" + fake + "E\n" + real, real},
		"tab-indented end":            {"cat <<-E\n\t" + fake + "\t\tE\n" + real, real},
		"tab-indented, but not <<-":   {"cat <<E\n\tE\n" + fake + "E\n" + real, real},
		"end word inside a line":      {"cat <<E\nE x\n E\n" + fake + "E\n" + real, real},
		"two on a line":               {"diff <(cat <<A) <(cat <<-'B')\n" + fake + "B\n" + fake + "A\n" + fake + "\tB\n" + real, real},
		"one after another":           {"cat <<A\n" + fake + "A\ncat <<B\n" + fake + "B\n" + real, real},
		"never ends":                  {"cat <<E\n" + fake + "E2\n" + fake, ""},
		"never ends, after a run":     {real + " <<E\n" + fake, real + " <<E"},
		"run on the opening line":     {"cat <<E | " + real + "\n" + fake + "E", "cat <<E | " + real},
		"body ends in a backslash":    {"cat <<'E'\n" + fake + "a \\\nE\n" + real, real},
		"in a quoted substitution":    {"git commit -m \"$(cat <<'E'\nDon't \"\n" + fake + "E\n)\" && " + real, ")\" && " + real},
		"here-string":                 {"cat <<<E\n" + real, real},
		"here-string without a space": {"cat <<<'E'; " + real + "\n", "cat <<<'E'; " + real},
		"shift":                       {"echo $((1 << (2<<n))) $((1<<n))\n" + real, real},
		"shift in (( ))":              {"((n = 1<<n))\n" + real, real},
		"double-quoted lines":         {"git commit -m \"Title\n\n" + fake + "\\\"" + "\n" + fake + "it's\"\n" + real, real},
		"single-quoted lines":         {"python3 -c '\nx = 1 << n\n" + fake + "\"\\'\n" + real, real},
		"$'…' lines":                  {"printf $'it\\'s\n" + fake + "'\n" + real, real},
		"quoted separators":           {"grep -E 'a|mh agent run fake' x; grep \"(mh agent run fake)\" x", ""},
		"quoted substitution":         {"out=\"$(" + real + ")\"", "out=\"$(" + real + ")\""},
		"quotes in a substitution":    {"echo \"$(echo \"a\n" + fake + "\")\n" + fake + "\"\n" + real, real},
		"unclosed quote":              {real + "\necho 'a\n" + fake, real},
		"comment":                     {"# don't; mh agent run fake\n" + real + " # it's\n" + real, real + " # it's\n" + real},
		"not a comment":               {"echo ${#a} a#'\n" + fake + "'\n" + real, real},
		"escaped quote":               {"echo it\\'s\n" + real, real},
		"twice on a line":             {real + "; " + real, real + "; " + real},
		"unterminated escape":         {"echo \x1b]0;\n" + real + "\necho \a", real},
		"blank lines before":          {"echo a;\n\n" + real, real},
	} {
		if got := agentRunLines(tc.command); got != tc.want {
			t.Errorf("%s: agentRunLines(%q) = %q, want %q", name, tc.command, got, tc.want)
		}
	}
}

func TestCondenseAgentRunLength(t *testing.T) {
	const start = "mh agent run reviewer "
	fits := start + strings.Repeat("é", 600-len(start))
	for command, want := range map[string]string{fits: fits, fits + "é": strings.TrimSuffix(fits, "é") + "…"} {
		if got := condense(t, bash("t1", command)).Entries[0].Text; got != want {
			t.Errorf("%d characters: got %d, %q", utf8.RuneCountInString(command), utf8.RuneCountInString(got), got)
		}
	}
}

func TestCondenseLines(t *testing.T) {
	big := strings.Repeat("x", 3<<20)
	first := obj{"type": "mode", "timestamp": "2026-12-20T17:59:00Z"}
	noTime := assistant(obj{"type": "text", "text": "b"})
	noTime["timestamp"] = "?"
	last := obj{"type": "mode", "timestamp": "2026-12-20T19:42:10Z"}
	in := jsonl(t, first, typed(big), noTime) + "not json\n\n{\"type\":\n" + jsonl(t, last)
	for _, tail := range []string{"", `{"type":"user","mess`} {
		tr, err := Condense(strings.NewReader(in + tail))
		if err != nil {
			t.Fatal(err)
		}
		if tr.Malformed != 2 || len(tr.Entries) != 2 || tr.Entries[0].Text != big || !tr.Entries[1].Time.Equal(tr.Entries[0].Time) {
			t.Errorf("unterminated %q: %d malformed, %d entries", tail, tr.Malformed, len(tr.Entries))
		}
		if tr.Started.Format(time.RFC3339) != first["timestamp"] || tr.Ended.Format(time.RFC3339) != last["timestamp"] {
			t.Errorf("from %v to %v", tr.Started, tr.Ended)
		}
	}
	// A complete last line counts, even without its newline.
	tr, err := Condense(strings.NewReader(strings.TrimSuffix(jsonl(t, typed("a"), typed("b")), "\n")))
	if err != nil || len(tr.Entries) != 2 {
		t.Errorf("unterminated but complete: %+v, %v", tr, err)
	}
	if tr, err := Condense(strings.NewReader("")); err != nil || len(tr.Entries) != 0 || !tr.Started.IsZero() {
		t.Errorf("empty file: %+v, %v", tr, err)
	}
}

func TestRender(t *testing.T) {
	day := time.Date(2026, 12, 20, 18, 0, 0, 0, time.Local)
	entries := []Entry{
		{Time: day, Kind: KindPrompt, Text: "/mh:new-task ABC-12"},
		{Time: day.Add(time.Minute), Kind: KindDispatch, Description: "Build step 1", Text: "First run"},
		{Time: day.Add(7 * time.Hour), Kind: KindMessage, To: "builder", Text: "go on"},
		{Time: day.Add(8 * time.Hour), Kind: KindAgentRun, Status: "exit 0", Text: "mh agent run reviewer"},
		{Time: day.Add(9 * time.Hour), Kind: KindMarker, Text: "context compacted"},
		{Time: day.Add(10 * time.Hour), Kind: KindAssistant, Text: "a\nb"},
	}
	want := `[18:00:00] user
/mh:new-task ABC-12

[18:01:00] subagent: Build step 1
First run

[2026-12-21 01:00:00] message to builder
go on

[02:00:00] agent run (exit 0)
mh agent run reviewer

[03:00:00] context compacted

[04:00:00] assistant
a
b
`
	if got := Render(entries, day); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderWithoutTime(t *testing.T) {
	prompt, marker := user("hi"), obj{"type": "system", "subtype": "compact_boundary"}
	prompt["timestamp"], marker["timestamp"] = "", ""
	tr := condense(t, prompt, marker, typed("later"))
	want := "user\nhi\n\ncontext compacted\n\n[" + tr.Started.Local().Format(time.TimeOnly) + "] user\nlater\n"
	if got := Render(tr.Entries, tr.Started); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if kept, omitted := Tail(tr.Entries, tr.Started, len(want)); len(kept) != 3 || omitted != 0 {
		t.Errorf("exact fit: kept %d, omitted %d", len(kept), omitted)
	}
	if kept, omitted := Tail(tr.Entries, tr.Started, len(want)-1); len(kept) != 2 || omitted != 1 {
		t.Errorf("one byte less: kept %d, omitted %d", len(kept), omitted)
	}
	b, err := json.Marshal(tr.Entries[0])
	if err != nil || string(b) != `{"kind":"prompt","text":"hi"}` {
		t.Errorf("JSON: %s, %v", b, err)
	}
}

func TestTail(t *testing.T) {
	var entries []Entry
	for i := range 6 {
		entries = append(entries, Entry{Time: t0.Add(time.Duration(i) * 9 * time.Hour), Kind: KindAssistant, Text: fmt.Sprintf("entry %d é", i)})
	}
	for n := 1; n <= len(entries); n++ {
		size := len(Render(entries[len(entries)-n:], t0))
		if kept, omitted := Tail(entries, t0, size); len(kept) != n || omitted != len(entries)-n {
			t.Errorf("exact fit of %d: kept %d, omitted %d", n, len(kept), omitted)
		}
		if n == 1 {
			continue
		}
		if kept, omitted := Tail(entries, t0, size-1); len(kept) != n-1 || omitted != len(entries)-n+1 {
			t.Errorf("one byte less than %d: kept %d, omitted %d", n, len(kept), omitted)
		}
	}

	newest := entries[5:]
	newest[0].Text = strings.Repeat("aé€😀", 50)
	full := len(Render(newest, t0))
	overhead := full - len(newest[0].Text)
	for maxBytes := overhead + len("…"); maxBytes < full; maxBytes++ {
		kept, omitted := Tail(entries, t0, maxBytes)
		got := Render(kept, t0)
		rest, marked := strings.CutPrefix(kept[0].Text, "…")
		if len(kept) != 1 || omitted != 5 || !marked || !utf8.ValidString(got) || !strings.HasSuffix(newest[0].Text, rest) ||
			len(got) > maxBytes || len(got) < maxBytes-3 {
			t.Fatalf("oversized newest entry at %d bytes: %d bytes, omitted %d, %q", maxBytes, len(got), omitted, kept[0].Text)
		}
	}
	if kept, _ := Tail(entries, t0, 1); len(kept) != 1 || kept[0].Text != "…" {
		t.Errorf("no room for any text: %+v", kept)
	}
	if kept, omitted := Tail(nil, t0, 1); len(kept) != 0 || omitted != 0 {
		t.Errorf("no entries: %+v, %d", kept, omitted)
	}
}
