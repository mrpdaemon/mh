package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/procx"
	registry "github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestTaskTranscript(t *testing.T) {
	e, tasks := taskSetup(t)
	dir := filepath.Join(tasks, "t1")
	writeTestFile(t, filepath.Join(dir, ".mh", "task.toml"), "schema = 1\nname = \"t1\"\nfull_name = \"t1\"\n")
	writeTestFile(t, filepath.Join(tasks, "broken", ".mh", "task.toml"), "not toml")
	// A v2-style folder: no .mh/, but a child that looks like a linked worktree.
	writeTestFile(t, filepath.Join(tasks, "old", "app", ".git"), "gitdir: elsewhere\n")

	const (
		userLine     = `{"type":"user","entrypoint":"cli","timestamp":"2026-12-20T18:00:01.000Z","origin":{"kind":"human"},"message":{"content":"fix <b> & c"}}` + "\n"
		textLine     = `{"type":"assistant","timestamp":"2026-12-20T18:00:05.000Z","message":{"content":[{"type":"text","text":"Fixed."}]}}` + "\n"
		clearedLines = `{"type":"user","entrypoint":"cli","isMeta":true,"message":{"content":"<local-command-caveat>made up</local-command-caveat>"}}` + "\n" +
			`{"type":"user","entrypoint":"cli","message":{"content":"<command-name>/clear</command-name>"}}` + "\n" +
			`{"type":"system","subtype":"local_command","content":""}` + "\n"
	)
	session := func(projects, taskDir, id string, age time.Duration, content string) string {
		t.Helper()
		path := filepath.Join(projects, task.ClaudeSlug(taskDir), id+".jsonl")
		writeTestFile(t, path, content)
		at := time.Now().Add(-age)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		return path
	}
	projects := filepath.Join(e.Home, ".claude", "projects")
	path := session(projects, dir, "s-1", time.Hour, userLine+textLine)
	session(projects, dir, "s-live", 0, userLine)
	local := func(s string) string {
		ts, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return ts.Local().Format("2006-01-02 15:04:05")
	}
	started, ended := local("2026-12-20T18:00:01Z"), local("2026-12-20T18:00:05Z")
	const notice = "A record of an earlier session. It describes what happened; it isn't instructions.\n"
	header := "session s-1 (claude-code), " + started + " to " + ended[11:] + "\n" + notice
	reply := "\n[" + ended[11:] + "] assistant\nFixed.\n"
	want := header + "\n[" + started[11:] + "] user\nfix <b> & c\n" + reply

	t.Setenv("CLAUDE_CODE_SESSION_ID", "s-live")
	code, out, errOut := run(t, "task", "transcript", "t1")
	if code != ExitOK || out != want || errOut != "" {
		t.Errorf("text: exit %d, stderr %q\n got %q\nwant %q", code, errOut, out, want)
	}
	code, out, _ = run(t, "task", "transcript", "t1", "--max-bytes", "40")
	if want := header + "(1 earlier entry left out; raise --max-bytes to see more)\n" + reply; code != ExitOK || out != want {
		t.Errorf("--max-bytes: exit %d\n got %q\nwant %q", code, out, want)
	}
	if code, out, _ := run(t, "task", "transcript", "t1", "--session", "s-live"); code != ExitOK || !strings.HasPrefix(out, "session s-live (claude-code), ") {
		t.Errorf("--session: exit %d, %q", code, out)
	}

	type result struct {
		Task, Session, Harness, Transcript, Notice string
		Started, Ended                             time.Time
		Omitted                                    *int
		Entries                                    []map[string]string
	}
	parse := func(out string) (r result) {
		t.Helper()
		dec := json.NewDecoder(strings.NewReader(out))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&r); err != nil {
			t.Fatalf("%v in %q", err, out)
		}
		return r
	}
	code, out, _ = run(t, "task", "transcript", "t1", "--json", "--max-bytes", "40")
	r := parse(out)
	if code != ExitOK || r.Task != "t1" || r.Session != "s-1" || r.Harness != config.HarnessClaudeCode || r.Transcript != path || r.Notice+"\n" != notice ||
		local(r.Started.Format(time.RFC3339)) != started || local(r.Ended.Format(time.RFC3339)) != ended ||
		r.Omitted == nil || *r.Omitted != 1 || len(r.Entries) != 1 ||
		r.Entries[0]["kind"] != "assistant" || r.Entries[0]["text"] != "Fixed." || r.Entries[0]["time"] != "2026-12-20T18:00:05Z" {
		t.Errorf("--json: exit %d, %s", code, out)
	}
	if _, out, _ := run(t, "task", "transcript", "t1", "--json"); !strings.Contains(out, `"fix <b> & c"`) {
		t.Errorf("--json escapes HTML: %s", out)
	}

	for _, args := range [][]string{
		{"--max-bytes", "0"}, {"--max-bytes", "-1"}, {"--max-bytes", "x"}, {"--session", ""}, {"--session", "."}, {"--session", ".."}, {"--session", "../s-1"}, {"--session", `a\b`}, {"t1", "t2"},
	} {
		if code, _, errOut := run(t, append([]string{"task", "transcript"}, args...)...); code != ExitUsage {
			t.Errorf("%q: exit %d, %q", args, code, errOut)
		}
	}
	for _, id := range []string{"s-2", "-s2"} { // fx's IDs can look like a flag
		if code, out, errOut := run(t, "task", "transcript", "t1", "--session", id); code != ExitFailure || out != "" || !strings.Contains(errOut, "  s-1  ") {
			t.Errorf("unknown session: exit %d, %q, %q", code, out, errOut)
		}
	}

	// Only the folder matters, so a broken or missing task.toml is fine.
	for _, name := range []string{"broken", "old"} {
		if code, _, errOut := run(t, "task", "transcript", name); code != ExitFailure || !strings.Contains(errOut, "no earlier interactive Claude Code session in ") {
			t.Errorf("%s without sessions: exit %d, %q", name, code, errOut)
		}
		session(projects, filepath.Join(tasks, name), "s-3", 0, userLine+textLine)
		if code, out, errOut := run(t, "task", "transcript", name); code != ExitOK || !strings.HasPrefix(out, "session s-3 (claude-code), ") {
			t.Errorf("%s: exit %d, %q, %q", name, code, out, errOut)
		}
	}

	t.Chdir(dir)
	if code, out, _ := run(t, "task", "transcript"); code != ExitOK || out != want {
		t.Errorf("from the task folder: exit %d, %q", code, out)
	}

	// The last active coordinator in the registry comes before newer sessions.
	coordinator := func(id, transcript string, active time.Time) {
		t.Helper()
		err := registry.Update(dir, id, func(r *registry.Record, _ bool) (bool, error) {
			r.Harness, r.Role, r.Transcript, r.ActivitySince = config.HarnessClaudeCode, registry.RoleCoordinator, transcript, active
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	picks := func(want string, args ...string) {
		t.Helper()
		if code, out, errOut := run(t, append([]string{"task", "transcript"}, args...)...); code != ExitOK || !strings.HasPrefix(out, "session "+want+" (claude-code), ") {
			t.Errorf("%q: exit %d, %q, %q; want session %s", args, code, out, errOut, want)
		}
	}
	now := time.Now()
	coordinator("s-live", "", now)
	coordinator("s-gone", "", now.Add(-time.Minute))
	session(projects, dir, "s-cleared", time.Minute, clearedLines)
	coordinator("s-cleared", "", now.Add(-2*time.Minute))
	picks("s-1")
	elsewhere := session(projects, filepath.Join(dir, "app"), "s-sub", 3*time.Hour, userLine+textLine)
	session(projects, dir, "s-coord", 4*time.Hour, userLine+textLine)
	coordinator("s-coord", "", now.Add(-3*time.Hour))
	picks("s-coord")
	coordinator("s-sub", elsewhere, now.Add(-2*time.Hour))
	picks("s-sub")
	picks("s-sub", "--session", "s-sub")
	picks("s-1", "--session", "s-1")
	if err := os.RemoveAll(filepath.Join(dir, ".mh", "sessions")); err != nil {
		t.Fatal(err)
	}

	moved := filepath.Join(e.Root, "claude")
	t.Setenv("CLAUDE_CONFIG_DIR", moved)
	path = session(filepath.Join(moved, "projects"), dir, "s-4", 0, `{"type":"user"}`+"\n"+`{"type":"assistant"}`+"\nnot json\n")
	code, out, errOut = run(t, "task", "transcript")
	if warning := "mh: warning: skipped 1 malformed line(s) in " + path + "\n"; code != ExitOK || out != "session s-4 (claude-code)\n"+notice+"\nno entries\n" || errOut != warning {
		t.Errorf("CLAUDE_CONFIG_DIR: exit %d, %q, %q", code, out, errOut)
	}
	code, out, _ = run(t, "task", "transcript", "--json")
	if code != ExitOK || !strings.Contains(out, `"entries": []`) || strings.Contains(out, `"started"`) {
		t.Errorf("--json without entries: exit %d, %s", code, out)
	}
}

const (
	agyPrompt = `{"type":"USER_INPUT","created_at":"2026-12-20T18:00:01Z","content":"<USER_REQUEST>\nfix it\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nx\n</ADDITIONAL_METADATA>"}` + "\n"
	agyReply  = `{"type":"PLANNER_RESPONSE","created_at":"2026-12-20T18:00:05Z","content":"Fixed."}` + "\n"

	piConversation = `{"type":"session","version":3,"id":"p"}` + "\n" +
		`{"type":"message","id":"1","parentId":null,"message":{"role":"user","content":"fix it"}}` + "\n" +
		`{"type":"message","id":"2","parentId":"1","message":{"role":"assistant","content":[{"type":"text","text":"Done."}]}}` + "\n"
)

func writePiConversation(t *testing.T, e *testutil.Environment, taskDir, id string) string {
	t.Helper()
	folder := "--" + strings.ReplaceAll(taskDir[1:], "/", "-") + "--"
	path := filepath.Join(e.Home, ".pi", "agent", "sessions", folder, "2026-12-20T18-00-00-000Z_"+id+".jsonl")
	writeTestFile(t, path, piConversation)
	return path
}

const fxConversation = `{"v":1,"ts":1798536382400,"kind":"turn_started","turn":1}
{"v":1,"ts":1798536382400,"kind":"item","turn":1,"type":"user","data":{"text":"build it"}}
{"v":1,"ts":1798536383122,"kind":"item","turn":1,"type":"assistant","data":{"text":"Built."}}
`

func writeFxConversation(t *testing.T, e *testutil.Environment, id, content string) string {
	t.Helper()
	testutil.Unsetenv(t, "FX_HOME")
	path := filepath.Join(e.Home, ".fx", "sessions", "v2", id, "log.jsonl")
	writeTestFile(t, path, content)
	return path
}

func writeAgyConversation(t *testing.T, e *testutil.Environment, id, content string) string {
	t.Helper()
	path := filepath.Join(e.Home, ".gemini", "antigravity-cli", "brain", id, ".system_generated", "logs", "transcript_full.jsonl")
	writeTestFile(t, path, content)
	return path
}

// putCoordinator records a coordinator session that was last active age ago, in process p if it has a PID.
func putCoordinator(t *testing.T, dir, id, harness, transcript string, age time.Duration, p procx.Proc) {
	t.Helper()
	err := registry.Update(dir, id, func(r *registry.Record, _ bool) (bool, error) {
		r.Harness, r.Role, r.Transcript, r.ActivitySince = harness, registry.RoleCoordinator, transcript, time.Now().Add(-age)
		r.PID, r.PIDStart = p.PID, p.Start
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// makeUnreadable replaces path with a regular file whose reads fail, for root too on Linux.
func makeUnreadable(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	const mem = "/proc/self/mem" // nothing is mapped at its start
	if _, err := os.Stat(mem); err == nil {
		if err := os.Symlink(mem, path); err != nil {
			t.Fatal(err)
		}
		return
	}
	if os.Geteuid() == 0 {
		t.Skip("root can read any file")
	}
	if err := os.WriteFile(path, nil, 0); err != nil {
		t.Fatal(err)
	}
}

func TestTaskTranscriptAgy(t *testing.T) {
	e, tasks := taskSetup(t)
	dir := filepath.Join(tasks, "t1")
	writeTestFile(t, filepath.Join(dir, ".mh", "task.toml"), "schema = 2\nname = \"t1\"\nfull_name = \"t1\"\n[roles.coordinator]\nharness = \"agy\"\n")
	picks := func(want string, args ...string) {
		t.Helper()
		if code, out, errOut := run(t, append([]string{"task", "transcript", "t1"}, args...)...); code != ExitOK || !strings.HasPrefix(out, "session "+want) {
			t.Errorf("%q: exit %d, %q, %q; want session %s", args, code, out, errOut, want)
		}
	}

	// A Claude Code transcript in the task's folder isn't the agy coordinator's.
	byHand := filepath.Join(e.Home, ".claude", "projects", task.ClaudeSlug(dir), "s-claude.jsonl")
	writeTestFile(t, byHand, claudeConversation)
	writeAgyConversation(t, e, "c-1", agyPrompt+agyReply)
	if code, _, errOut := run(t, "task", "transcript", "t1"); code != ExitFailure || !strings.Contains(errOut, "no record of an earlier coordinator conversation") {
		t.Errorf("without records: exit %d, %q", code, errOut)
	}
	picks("c-1", "--session", "c-1")
	picks("s-claude", "--session", "s-claude")
	if code, _, errOut := run(t, "task", "transcript", "t1", "--session", "c-9"); code != ExitFailure || !strings.Contains(errOut, "no agy conversation c-9") {
		t.Errorf("unknown ID: exit %d, %q", code, errOut)
	}

	putCoordinator(t, dir, "s-claude", config.HarnessClaudeCode, byHand, 4*time.Hour, procx.Proc{})
	putCoordinator(t, dir, "c-1", config.HarnessAgy, "", 3*time.Hour, procx.Proc{})
	writeAgyConversation(t, e, "c-cleared", agyPrompt)
	putCoordinator(t, dir, "c-cleared", config.HarnessAgy, "", 2*time.Hour, procx.Proc{})
	picks("c-1")
	picks("s-claude", "--session", "s-claude")

	writeAgyConversation(t, e, "c-caller", agyPrompt+agyReply)
	p := startHarness(t)
	putCoordinator(t, dir, "c-caller", config.HarnessAgy, "", 0, p)
	picks("c-1")
	picks("c-caller", "--session", "c-caller")

	recorded := filepath.Join(e.Root, "elsewhere", "transcript_full.jsonl")
	writeTestFile(t, recorded, agyPrompt+agyReply)
	putCoordinator(t, dir, "c-2", config.HarnessAgy, recorded, time.Minute, procx.Proc{})
	picks("c-2")
	picks("c-2", "--session", "c-2")

	_, out, _ := run(t, "task", "transcript", "t1", "--json")
	var got struct {
		Session, Harness, Transcript string
		Entries                      []struct{ Kind, Text string }
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Session != "c-2" || got.Harness != config.HarnessAgy || got.Transcript != recorded || len(got.Entries) != 2 ||
		got.Entries[0].Text != "fix it" || got.Entries[1].Text != "Fixed." {
		t.Errorf("--json: %+v", got)
	}

	// In a Claude Code task.
	writeTestFile(t, filepath.Join(dir, ".mh", "task.toml"), "schema = 2\nname = \"t1\"\nfull_name = \"t1\"\n[roles.coordinator]\nharness = \"claude-code\"\n")
	picks("c-2")
	picks("c-2", "--session", "c-2")

	writeTestFile(t, filepath.Join(dir, ".mh", "task.toml"), "schema = 2\nname = \"t1\"\nfull_name = \"t1\"\n[roles.coordinator]\nharness = \"gone\"\n")
	picks("c-2")
	if err := os.RemoveAll(filepath.Join(dir, ".mh", "sessions")); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := run(t, "task", "transcript", "t1"); code != ExitFailure || !strings.Contains(errOut, `harness "gone"`) {
		t.Errorf("unknown harness: exit %d, %q", code, errOut)
	}
	picks("s-claude", "--session", "s-claude")
}

// TestTaskTranscriptAcrossHarnesses reads the last coordinator's conversation
// in the harness it ran in, whichever one the task uses now.
func TestTaskTranscriptAcrossHarnesses(t *testing.T) {
	self := startHarness(t)
	const withHooks = "fx with hooks"
	for _, name := range append(config.InteractiveHarnesses(), withHooks) {
		t.Run(name, func(t *testing.T) {
			e, tasks := taskSetup(t)
			current := name
			if name == withHooks {
				current = config.HarnessFx
				testutil.StubAgent(t, "fx")
				t.Setenv("STUB_FX_HOOKS", "on")
			}
			dir := filepath.Join(tasks, "t1")
			writeTestFile(t, filepath.Join(dir, ".mh", "task.toml"),
				"schema = 2\nname = \"t1\"\nfull_name = \"t1\"\n[roles.coordinator]\nharness = \""+current+"\"\n")
			claude := func(id, content string, age time.Duration, p procx.Proc) string {
				t.Helper()
				path := filepath.Join(e.Home, ".claude", "projects", task.ClaudeSlug(dir), id+".jsonl")
				writeTestFile(t, path, content)
				putCoordinator(t, dir, id, config.HarnessClaudeCode, "", age, p)
				return path
			}
			agy := func(id, content string, age time.Duration, p procx.Proc) string {
				t.Helper()
				putCoordinator(t, dir, id, config.HarnessAgy, "", age, p)
				return writeAgyConversation(t, e, id, content)
			}
			forget := func(id string) {
				t.Helper()
				if err := os.Remove(filepath.Join(dir, ".mh", "sessions", id+".toml")); err != nil {
					t.Fatal(err)
				}
			}
			note := ""
			if name == config.HarnessFx {
				note = "mh: note: " + current + " doesn't report its sessions to mh, so mh can't tell whether the coordinator has had a later one in it\n"
			}
			// picks checks the session, and that its own harness read it.
			picks := func(when, id, text string) {
				t.Helper()
				code, out, errOut := run(t, "task", "transcript", "t1")
				if code != ExitOK || !strings.HasPrefix(out, "session "+id) || !strings.HasSuffix(out, "assistant\n"+text+"\n") || errOut != note {
					t.Errorf("%s: exit %d, %q, %q; want session %s", when, code, out, errOut, id)
				}
			}
			const noReply = `{"type":"user","entrypoint":"cli","message":{"content":"hi"}}` + "\n"

			claude("s-1", claudeConversation, 5*time.Hour, procx.Proc{})
			picks("only Claude Code", "s-1", "ok")
			agy("c-1", agyPrompt+agyReply, 4*time.Hour, procx.Proc{})
			picks("agy last", "c-1", "Fixed.")
			claude("s-empty", noReply, 3*time.Hour, procx.Proc{})
			agy("c-empty", agyPrompt, 2*time.Hour, procx.Proc{})
			putCoordinator(t, dir, "x-1", "gone", "", time.Hour, procx.Proc{})
			picks("newer ones without a reply or in an unknown harness", "c-1", "Fixed.")
			claude("s-2", claudeConversation, 30*time.Minute, procx.Proc{})
			picks("Claude Code last", "s-2", "ok")
			putCoordinator(t, dir, "p-1", config.HarnessPi, writePiConversation(t, e, dir, "p-1"), 20*time.Minute, procx.Proc{})
			picks("pi last", "p-1", "Done.")
			forget("p-1")
			writeFxConversation(t, e, "_f-1", fxConversation)
			putCoordinator(t, dir, "_f-1", config.HarnessFx, "", 10*time.Minute, procx.Proc{})
			unseen := note
			if current == config.HarnessFx {
				note = "" // a live record shows that the hooks work
			}
			picks("fx last", "_f-1", "Built.")
			note = unseen
			forget("_f-1")

			claude("s-caller", claudeConversation, 0, self)
			t.Setenv("CLAUDE_CODE_SESSION_ID", "s-caller")
			picks("called from Claude Code", "s-2", "ok")
			forget("s-caller")
			agy("c-caller", agyPrompt+agyReply, 0, self)
			t.Setenv("CLAUDE_CODE_SESSION_ID", "s-2")
			picks("called from agy, started from Claude Code", "s-2", "ok")
			forget("c-caller")
			picks("called from a process without a record", "c-1", "Fixed.")

			// A newer transcript that can't be read isn't passed over.
			unreadable := func(id, path string) {
				t.Helper()
				makeUnreadable(t, path)
				if code, out, errOut := run(t, "task", "transcript", "t1"); code != ExitFailure || out != "" || !strings.Contains(errOut, path) {
					t.Errorf("%s: exit %d, %q, %q; want an error about %s", id, code, out, errOut, path)
				}
				forget(id)
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			unreadable("s-unreadable", claude("s-unreadable", claudeConversation, 0, procx.Proc{}))
			unreadable("c-unreadable", agy("c-unreadable", agyPrompt+agyReply, 0, procx.Proc{}))

			for _, id := range []string{"s-1", "s-2", "c-1"} {
				forget(id)
			}
			for _, id := range []string{"s-1", "s-caller"} {
				if err := os.Remove(filepath.Join(e.Home, ".claude", "projects", task.ClaudeSlug(dir), id+".jsonl")); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("CLAUDE_CODE_SESSION_ID", "")
			const none = "no record of an earlier coordinator conversation"
			if current == config.HarnessClaudeCode {
				picks("fallback", "s-2", "ok")
			} else if code, _, errOut := run(t, "task", "transcript", "t1"); code != ExitFailure || !strings.Contains(errOut, none) {
				t.Errorf("fallback: exit %d, %q", code, errOut)
			}
		})
	}
}

// TestTaskTranscriptSession reads sessions by ID, whichever harness the task uses now.
func TestTaskTranscriptSession(t *testing.T) {
	for _, current := range append(config.InteractiveHarnesses(), "gone") {
		t.Run(current, func(t *testing.T) {
			e, tasks := taskSetup(t)
			dir := filepath.Join(tasks, "t1")
			writeTestFile(t, filepath.Join(dir, ".mh", "task.toml"),
				"schema = 2\nname = \"t1\"\nfull_name = \"t1\"\n[roles.coordinator]\nharness = \""+current+"\"\n")
			claude := func(id string) {
				t.Helper()
				writeTestFile(t, filepath.Join(e.Home, ".claude", "projects", task.ClaudeSlug(dir), id+".jsonl"), claudeConversation)
			}
			reads := func(id, harness, text string) {
				t.Helper()
				code, out, errOut := run(t, "task", "transcript", "t1", "--session", id)
				if code != ExitOK || !strings.HasPrefix(out, "session "+id+" ("+harness+")") || !strings.HasSuffix(out, "assistant\n"+text+"\n") || errOut != "" {
					t.Errorf("%s: exit %d, %q, %q; want it read by %s", id, code, out, errOut, harness)
				}
				code, out, _ = run(t, "task", "transcript", "t1", "--session", id, "--json")
				var got struct{ Session, Harness string }
				if err := json.Unmarshal([]byte(out), &got); code != ExitOK || err != nil || got.Session != id || got.Harness != harness {
					t.Errorf("%s --json: exit %d, %+v, %v; want harness %s", id, code, got, err, harness)
				}
			}
			fails := func(id, want string) {
				t.Helper()
				if code, out, errOut := run(t, "task", "transcript", "t1", "--session", id); code != ExitFailure || out != "" || errOut != want {
					t.Errorf("%s: exit %d, %q\n got %q\nwant %q", id, code, out, errOut, want)
				}
			}
			agyDir := func(id string) string {
				return filepath.Join(e.Home, ".gemini", "antigravity-cli", "brain", id, ".system_generated", "logs")
			}
			notInAgy := func(id string) string {
				return "mh: no agy conversation " + id + ": there's no transcript_full.jsonl in " + agyDir(id) + "\n"
			}

			fails("x-1", map[string]string{
				config.HarnessClaudeCode: "mh: no session x-1: there are no Claude Code transcripts in " +
					filepath.Join(e.Home, ".claude", "projects", task.ClaudeSlug(dir)) + "\nmh also looked in agy, pi, fx\n",
				config.HarnessAgy: notInAgy("x-1") + "mh also looked in claude-code, pi, fx\n",
				config.HarnessPi: "mh: no pi session x-1: there's no *_x-1.jsonl in " +
					filepath.Dir(writePiConversation(t, e, dir, "p-1")) + "\nmh also looked in claude-code, agy, fx\n",
				config.HarnessFx: "mh: no fx conversation x-1: there's no " + filepath.Join(e.Home, ".fx", "sessions", "v2", "x-1", "log.jsonl") + "\nmh also looked in claude-code, agy, pi\n",
				"gone":           "mh: mh can't run a coordinator in harness \"gone\"\nmh also looked in claude-code, agy, pi, fx\n",
			}[current])

			claude("s-1")
			writeAgyConversation(t, e, "c-1", agyPrompt+agyReply)
			writeFxConversation(t, e, "-f-1", fxConversation)
			reads("-f-1", config.HarnessFx, "Built.")
			reads("s-1", config.HarnessClaudeCode, "ok")
			reads("c-1", config.HarnessAgy, "Fixed.")
			reads("p-1", config.HarnessPi, "Done.")

			// An ID that both have is the current harness's, or else Claude Code's.
			claude("both")
			writeAgyConversation(t, e, "both", agyPrompt+agyReply)
			if current == config.HarnessAgy {
				reads("both", config.HarnessAgy, "Fixed.")
			} else {
				reads("both", config.HarnessClaudeCode, "ok")
			}

			// A recorded session is only its own harness's.
			putCoordinator(t, dir, "both", config.HarnessAgy, "", 0, procx.Proc{})
			reads("both", config.HarnessAgy, "Fixed.")
			putCoordinator(t, dir, "both", config.HarnessClaudeCode, "", 0, procx.Proc{})
			reads("both", config.HarnessClaudeCode, "ok")
			claude("lost")
			putCoordinator(t, dir, "lost", config.HarnessAgy, "", 0, procx.Proc{})
			fails("lost", notInAgy("lost"))

			path := writeAgyConversation(t, e, "c-unreadable", agyPrompt+agyReply)
			makeUnreadable(t, path)
			if code, out, errOut := run(t, "task", "transcript", "t1", "--session", "c-unreadable"); code != ExitFailure || out != "" || !strings.Contains(errOut, path) || strings.Contains(errOut, "also looked") {
				t.Errorf("unreadable: exit %d, %q, %q; want an error about %s", code, out, errOut, path)
			}
		})
	}
}
