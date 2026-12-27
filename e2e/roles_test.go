package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestSwitchHarness moves a task from a Claude Code to an agy coordinator and
// back. The stubs keep running, and the test records their sessions, as the hooks would.
func TestSwitchHarness(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	testutil.StubClaude(t)
	log := testutil.StubAgent(t, "agy") // both write to this one
	pids := filepath.Join(e.Root, "pids")
	t.Setenv("STUB_STAY", pids)
	tasks := terminalSetup(t, e, "tmux.socket = \""+sock+"\"")
	dir := filepath.Join(tasks, "t1")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	plain := taskFiles(t, dir)

	files := map[string][]string{
		"claude-code": {".claude/agents/mh-builder.md", ".claude/agents/mh-explorer.md", ".claude/settings.json"},
		"agy":         {".agents/agents/mh-builder.md", ".agents/agents/mh-explorer.md", ".agents/hooks.json", ".agents/skills/mh-new-task/SKILL.md"},
	}
	// generated returns the task's files in .claude and .agents.
	generated := func() []string {
		return slices.DeleteFunc(taskFiles(t, dir), func(f string) bool {
			return slices.Contains(plain, f) || !strings.HasPrefix(f, ".claude/") && !strings.HasPrefix(f, ".agents/")
		})
	}
	change := []string{"task", "roles", "t1", "--role"}
	for i, tc := range []struct{ harness, other, command string }{
		{"claude-code", "agy", "[/mh:new-task]"},
		{"agy", "claude-code", "[/mh-new-task]"},
		{"claude-code", "agy", "[/mh:new-task]"},
	} {
		if r := mustMH(t, e.Root, "task", "run", "t1"); !strings.HasPrefix(r.stdout, "coordinator started in tmux session home, window t1\n") {
			t.Fatalf("run in %s: %+v", tc.harness, r)
		}
		waitLines(t, pids, i+1)
		if b, err := os.ReadFile(log); err != nil || !strings.HasSuffix(string(b), " "+tc.command+"\nPWD "+dir+"\nENV coordinator t1\n") {
			t.Errorf("run in %s: log = %q, %v", tc.harness, b, err)
		}
		if got := generated(); !slices.Equal(got, files[tc.harness]) {
			t.Errorf("in %s, the task has %q\nwant %q", tc.harness, got, files[tc.harness])
		}

		// Before a session is recorded, the program in the pane is in the way.
		to := append(slices.Clone(change), "coordinator.harness="+tc.other)
		if r := mh(t, e.Root, nil, to...); r.code != 1 || !strings.Contains(r.stderr, " is running in the coordinator's pane, so ") {
			t.Errorf("without a record of %s: %+v", tc.harness, r)
		}
		var pid int
		lines := waitLines(t, pids, i+1)
		if _, err := fmt.Sscan(lines[i], &pid); err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("s-%d", i)
		sessiontest.Put(t, dir, id, session.RoleCoordinator, pid)
		if err := session.Update(dir, id, func(r *session.Record, _ bool) (bool, error) { r.Harness = tc.harness; return true, nil }); err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("mh: the coordinator of t1 is running in %s (process %d), so its harness can't change; ", tc.harness, pid)
		if r := mh(t, e.Root, nil, to...); r.code != 1 || !strings.HasPrefix(r.stderr, want) {
			t.Errorf("while %s runs: %+v", tc.harness, r)
		}
		mustMH(t, e.Root, append(slices.Clone(change), "reviewer.effort="+[]string{"low", "high"}[i%2])...)
		if got := generated(); !slices.Equal(got, files[tc.harness]) {
			t.Errorf("after a refused change, the task has %q", got)
		}

		mustMH(t, e.Root, "task", "stop", "t1")
		waitShell(t, sock, "=home:t1.1")
		if r := mustMH(t, e.Root, to...); !strings.HasPrefix(r.stdout, "coordinator: "+tc.harness+", ") || strings.Contains(r.stderr, "warning") {
			t.Errorf("change to %s: %+v", tc.other, r)
		}
		if got := generated(); len(got) > 0 || exists(filepath.Join(dir, ".claude")) || exists(filepath.Join(dir, ".agents")) {
			t.Errorf("after the change to %s, the task has %q", tc.other, got)
		}
	}
	var changes []string
	for _, ev := range readEvents(t, dir) {
		if ev.Type == "roles.changed" {
			changes = append(changes, string(ev.Data))
		}
	}
	if len(changes) != 6 || !strings.HasPrefix(changes[1], `{"from":{"profile":"","roles":{"coordinator":{"harness":"claude-code"},`) {
		t.Errorf("events: %q", changes)
	}
}

// waitLines waits until path has n lines and returns them.
func waitLines(t *testing.T, path string, n int) []string {
	t.Helper()
	var lines []string
	for deadline := time.Now().Add(10 * time.Second); len(lines) < n; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s has %d lines, want %d", path, len(lines), n)
		}
		b, _ := os.ReadFile(path)
		lines = strings.SplitAfter(string(b), "\n")
		lines = lines[:len(lines)-1] // empty, or still being written
	}
	return lines
}

// TestSwitchHarnessInOwnPane changes the harness from the coordinator's own
// pane: you can, but not a harness that mh has no record of.
func TestSwitchHarnessInOwnPane(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	terminalSetup(t, e, "tmux.socket = \""+sock+"\"")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app")
	waitFile(t, log, "ENV coordinator t1\n")
	p := &pane{sock: sock, id: tmuxOut(t, sock, "display-message", "-p", "-t", "=home:t1.1", "#{pane_id}")}
	waitShell(t, sock, p.id)
	command := "mh task roles t1 --role coordinator.harness=agy"
	stub := harnessBinary(t, t.TempDir(), "agy")
	if screen, code := p.run(t, harnessVar+"='"+command+"; exit $?' "+stub); code != 1 || !strings.Contains(screen, "mh: agy is running in the coordinator's pane, so ") {
		t.Errorf("under agy: exit %d:\n%s", code, screen)
	}
	if screen, code := p.run(t, command+" > /dev/null"); code != 0 {
		t.Errorf("at the shell: exit %d:\n%s", code, screen)
	}
}
