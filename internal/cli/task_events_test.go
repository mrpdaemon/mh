package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
)

func TestTaskEvents(t *testing.T) {
	_, tasks := taskSetup(t)
	dir := filepath.Join(tasks, "t1")
	writeTestFile(t, filepath.Join(dir, ".mh", "task.toml"), "schema = 1\nname = \"t1\"\nfull_name = \"t1\"\n")
	// A v2-style folder: no .mh/, but a child that looks like a linked worktree.
	writeTestFile(t, filepath.Join(tasks, "old", "app", ".git"), "gitdir: elsewhere\n")

	code, out, errOut := run(t, "task", "events", "t1")
	if code != ExitOK || out != "no events\n" || errOut != "" {
		t.Errorf("empty log: exit %d, %q, %q", code, out, errOut)
	}
	if code, out, _ := run(t, "task", "events", "t1", "--json"); code != ExitOK || out != "" {
		t.Errorf("empty log --json: exit %d, %q", code, out)
	}

	ts := time.Date(2026, 12, 20, 18, 4, 5, 123e6, time.UTC)
	mk := func(typ string, data any) events.Event {
		ev, err := events.New("t1", typ, data)
		if err != nil {
			t.Fatal(err)
		}
		ev.TS = events.Time{Time: ts}
		return ev
	}
	run1 := mk(events.RunStarted, events.RunStartedData{Role: "reviewer", Brief: "a <b> & c", PID: 42})
	run1.Session = "s-1"
	if err := events.Append(dir,
		mk(events.TaskCreated, events.TaskCreatedData{Source: "ABC-1", Issues: []string{"ABC-1"}}),
		mk(events.IssuesAdded, events.IssuesAddedData{IDs: []string{"ABC-2"}}),
		run1,
		mk(events.Archived, nil),
	); err != nil {
		t.Fatal(err)
	}
	stored, err := os.ReadFile(filepath.Join(dir, ".mh", events.FileName))
	if err != nil {
		t.Fatal(err)
	}

	local := ts.Local().Format("2006-01-02 15:04:05")
	code, out, errOut = run(t, "task", "events", "t1")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if code != ExitOK || errOut != "" || len(lines) != 4 ||
		lines[0] != "1  "+local+`  task.created  {"source":"ABC-1","issues":["ABC-1"],"playbook":""}` ||
		!strings.HasPrefix(lines[2], "3  "+local+`  run.started  {"role":"reviewer",`) || !strings.HasSuffix(lines[2], "}  session=s-1") ||
		lines[3] != "4  "+local+"  archived  {}" {
		t.Errorf("text: exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	code, out, _ = run(t, "task", "events", "t1", "--json")
	if code != ExitOK || out != string(stored) {
		t.Errorf("--json isn't the stored lines: exit %d\n got %q\nwant %q", code, out, stored)
	}

	code, out, _ = run(t, "task", "events", "t1", "--since", "2", "--json")
	var seqs []int64
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		var ev events.Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("--since --json line %q: %v", line, err)
		}
		seqs = append(seqs, ev.Seq)
	}
	if code != ExitOK || len(seqs) != 2 || seqs[0] != 3 || seqs[1] != 4 {
		t.Errorf("--since 2: exit %d, seqs %v", code, seqs)
	}
	if code, out, _ := run(t, "task", "events", "t1", "--since", "4"); code != ExitOK || out != "no events\n" {
		t.Errorf("--since past the end: exit %d, %q", code, out)
	}

	code, out, _ = run(t, "task", "events", "t1", "--type", "archived", "--type", "issues.added")
	if code != ExitOK || !strings.HasPrefix(out, "2  ") || !strings.Contains(out, "\n4  ") || strings.Count(out, "\n") != 2 {
		t.Errorf("--type twice: exit %d, %q", code, out)
	}
	if code, out, _ := run(t, "task", "events", "t1", "--type", "issues"); code != ExitOK || out != "no events\n" {
		t.Errorf("--type is an exact match: exit %d, %q", code, out)
	}

	t.Chdir(dir)
	if code, out, _ := run(t, "task", "events", "--since", "3", "--type", "archived"); code != ExitOK || !strings.HasPrefix(out, "4  ") {
		t.Errorf("from the task folder: exit %d, %q", code, out)
	}
	if code, _, errOut := run(t, "task", "events", "--since", "-1"); code != ExitUsage {
		t.Errorf("--since -1: exit %d, %q", code, errOut)
	}
	if code, _, errOut := run(t, "task", "events", "old"); code != ExitFailure || !strings.Contains(errOut, "isn't managed by mh") {
		t.Errorf("unmanaged task: exit %d, %q", code, errOut)
	}

	f, err := os.OpenFile(filepath.Join(dir, ".mh", events.FileName), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("not json\n{\"seq\":5,\"type\":\"x\"\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	want := "mh: warning: skipped 2 malformed line(s) in " + filepath.Join(dir, ".mh", events.FileName) + "\n"
	for _, args := range [][]string{{"task", "events"}, {"task", "events", "--json"}} {
		code, out, errOut := run(t, args...)
		if code != ExitOK || errOut != want || strings.Count(out, "\n") != 4 {
			t.Errorf("%v with malformed lines: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
	}

	code, out, _ = run(t, "__complete", "task", "events", "")
	if code != ExitOK || !strings.Contains(out, "t1\n") {
		t.Errorf("completion: %q", out)
	}
}
