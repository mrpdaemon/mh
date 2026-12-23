package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	registry "github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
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
	header := "session s-1, " + started + " to " + ended[11:] + "\n" + notice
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
	if code, out, _ := run(t, "task", "transcript", "t1", "--session", "s-live"); code != ExitOK || !strings.HasPrefix(out, "session s-live, ") {
		t.Errorf("--session: exit %d, %q", code, out)
	}

	type result struct {
		Task, Session, Transcript, Notice string
		Started, Ended                    time.Time
		Omitted                           *int
		Entries                           []map[string]string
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
	if code != ExitOK || r.Task != "t1" || r.Session != "s-1" || r.Transcript != path || r.Notice+"\n" != notice ||
		local(r.Started.Format(time.RFC3339)) != started || local(r.Ended.Format(time.RFC3339)) != ended ||
		r.Omitted == nil || *r.Omitted != 1 || len(r.Entries) != 1 ||
		r.Entries[0]["kind"] != "assistant" || r.Entries[0]["text"] != "Fixed." || r.Entries[0]["time"] != "2026-12-20T18:00:05Z" {
		t.Errorf("--json: exit %d, %s", code, out)
	}
	if _, out, _ := run(t, "task", "transcript", "t1", "--json"); !strings.Contains(out, `"fix <b> & c"`) {
		t.Errorf("--json escapes HTML: %s", out)
	}

	for _, args := range [][]string{
		{"--max-bytes", "0"}, {"--max-bytes", "-1"}, {"--max-bytes", "x"}, {"--session", ""}, {"--session", "../s-1"}, {"--session", `a\b`}, {"t1", "t2"},
	} {
		if code, _, errOut := run(t, append([]string{"task", "transcript"}, args...)...); code != ExitUsage {
			t.Errorf("%q: exit %d, %q", args, code, errOut)
		}
	}
	if code, out, errOut := run(t, "task", "transcript", "t1", "--session", "s-2"); code != ExitFailure || out != "" || !strings.Contains(errOut, "  s-1  ") {
		t.Errorf("unknown session: exit %d, %q, %q", code, out, errOut)
	}

	// Only the folder matters, so a broken or missing task.toml is fine.
	for _, name := range []string{"broken", "old"} {
		if code, _, errOut := run(t, "task", "transcript", name); code != ExitFailure || !strings.Contains(errOut, "no earlier interactive session in ") {
			t.Errorf("%s without sessions: exit %d, %q", name, code, errOut)
		}
		session(projects, filepath.Join(tasks, name), "s-3", 0, userLine+textLine)
		if code, out, errOut := run(t, "task", "transcript", name); code != ExitOK || !strings.HasPrefix(out, "session s-3, ") {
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
			r.Role, r.Transcript, r.ActivitySince = registry.RoleCoordinator, transcript, active
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	picks := func(want string, args ...string) {
		t.Helper()
		if code, out, errOut := run(t, append([]string{"task", "transcript"}, args...)...); code != ExitOK || !strings.HasPrefix(out, "session "+want+", ") {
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
	picks("s-1", "--session", "s-1")
	if err := os.RemoveAll(filepath.Join(dir, ".mh", "sessions")); err != nil {
		t.Fatal(err)
	}

	moved := filepath.Join(e.Root, "claude")
	t.Setenv("CLAUDE_CONFIG_DIR", moved)
	path = session(filepath.Join(moved, "projects"), dir, "s-4", 0, `{"type":"user"}`+"\n"+`{"type":"assistant"}`+"\nnot json\n")
	code, out, errOut = run(t, "task", "transcript")
	if warning := "mh: warning: skipped 1 malformed line(s) in " + path + "\n"; code != ExitOK || out != "session s-4\n"+notice+"\nno entries\n" || errOut != warning {
		t.Errorf("CLAUDE_CONFIG_DIR: exit %d, %q, %q", code, out, errOut)
	}
	code, out, _ = run(t, "task", "transcript", "--json")
	if code != ExitOK || !strings.Contains(out, `"entries": []`) || strings.Contains(out, `"started"`) {
		t.Errorf("--json without entries: exit %d, %s", code, out)
	}
}
