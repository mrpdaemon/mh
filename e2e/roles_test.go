package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestSwitchHarness moves a task from a Claude Code to an agy coordinator, to pi,
// and back. The stubs keep running, and the test records their sessions, as the hooks would.
func TestSwitchHarness(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	testutil.StubClaude(t)
	testutil.StubAgent(t, "agy")
	log := testutil.StubAgent(t, "pi") // all write to this one
	pids := filepath.Join(e.Root, "pids")
	t.Setenv("STUB_STAY", pids)
	tasks := terminalSetup(t, e, "tmux.socket = \""+sock+"\"")
	dir := filepath.Join(tasks, "t1")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	plain := taskFiles(t, dir)

	files := map[string][]string{
		"claude-code": {".claude/agents/mh-builder.md", ".claude/agents/mh-explorer.md", ".claude/settings.json"},
		"agy":         {".agents/agents/mh-builder.md", ".agents/agents/mh-explorer.md", ".agents/agents/mh-reviewer.md", ".agents/hooks.json", ".agents/skills/mh-new-task/SKILL.md"},
		"pi":          nil,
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
		{"agy", "pi", "[/mh-new-task]"},
		{"pi", "claude-code", "[/mh-new-task]"},
		{"claude-code", "pi", "[/mh:new-task]"},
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
		pid := recordStub(t, dir, tc.harness, waitLines(t, pids, i+1)[i])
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
	if len(changes) != 8 || !strings.HasPrefix(changes[1], `{"from":{"profile":"","roles":{"coordinator":{"harness":"claude-code"},`) {
		t.Errorf("events: %q", changes)
	}
}

// TestSwitchHarnessWithoutRecords moves a task from a Claude Code to an fx
// coordinator and back. The fx stub keeps running, and mh has no record of it.
func TestSwitchHarnessWithoutRecords(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	testutil.StubClaude(t)
	log := testutil.StubAgent(t, "fx") // both write to this one
	pids := filepath.Join(e.Root, "pids")
	t.Setenv("STUB_STAY", pids)
	dir := filepath.Join(terminalSetup(t, e, "tmux.socket = \""+sock+"\""), "t1")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	generated := func(when string, want ...string) {
		t.Helper()
		got := slices.DeleteFunc(taskFiles(t, dir), func(f string) bool {
			return !strings.HasPrefix(f, ".claude/") && !strings.HasPrefix(f, ".agents/") && !strings.HasPrefix(f, ".fx/")
		})
		if !slices.Equal(got, want) {
			t.Errorf("%s, the task has %q\nwant %q", when, got, want)
		}
	}
	noFolders := func(when string) {
		t.Helper()
		generated(when)
		for _, folder := range []string{".claude", ".agents", ".fx"} {
			if exists(filepath.Join(dir, folder)) {
				t.Errorf("%s, the task still has %s", when, folder)
			}
		}
	}
	start := func(command string, started int) (line string) {
		t.Helper()
		if r := mustMH(t, e.Root, "task", "run", "t1"); !strings.HasPrefix(r.stdout, "coordinator started in tmux session home, window t1\n") {
			t.Fatalf("run: %+v", r)
		}
		line = waitLines(t, pids, started)[started-1]
		if b, err := os.ReadFile(log); err != nil || !strings.HasSuffix(string(b), " ["+command+"]\nPWD "+dir+"\nENV coordinator t1\n") {
			t.Errorf("log = %q, %v", b, err)
		}
		return line
	}
	change := func(set string) []string { return []string{"task", "roles", "t1", "--role", set} }
	claudeFiles := []string{".claude/agents/mh-builder.md", ".claude/agents/mh-explorer.md", ".claude/settings.json"}
	const skill = ".agents/skills/mh-new-task/SKILL.md"
	agent := func(name string) []string {
		return []string{".fx/agents/" + name + "/profile.json", ".fx/agents/" + name + "/prompt.md"}
	}

	recordStub(t, dir, "claude-code", start("/mh:new-task", 1))
	generated("in claude-code", claudeFiles...)
	mustMH(t, e.Root, "task", "stop", "t1")
	waitShell(t, sock, "=home:t1.1")
	if r := mustMH(t, e.Root, change("coordinator.harness=fx")...); !strings.HasPrefix(r.stdout, "coordinator: claude-code, ") {
		t.Errorf("change to fx: %+v", r)
	}
	noFolders("after the change to fx")

	var pid int
	if _, err := fmt.Sscan(start("$mh-new-task", 2), &pid); err != nil {
		t.Fatal(err)
	}
	generated("in fx", slices.Concat([]string{skill}, agent("mh-builder"), agent("mh-explorer"), agent("mh-runner"))...)
	back := change("coordinator.harness=claude-code")
	refused := func(when string) {
		t.Helper()
		if r := mh(t, e.Root, nil, back...); r.code != 1 || !strings.Contains(r.stderr, " is running in the coordinator's pane, so ") {
			t.Errorf("%s: %+v", when, r)
		}
	}
	refused("while fx runs")
	if r := mustMH(t, e.Root, "task", "stop", "t1"); !strings.Contains(r.stderr, "mh: note: fx doesn't report its sessions to mh, so mh can't end a coordinator that runs in it") {
		t.Errorf("task stop: %+v", r)
	}
	refused("after task stop")

	// The user has to tell fx about another role's change. Its files follow once it loads its instructions.
	if r := mustMH(t, e.Root, change("builder.run_as=process")...); !strings.Contains(r.stdout, "tell it to load its instructions again (mh role coordinator)") {
		t.Errorf("change of the builder: %+v", r)
	}
	if r := mh(t, dir, []string{"MH_ROLE=coordinator", "MH_TASK_DIR=" + dir}, "role", "coordinator"); r.code != 0 || !strings.Contains(r.stdout, "`mh-runner`") {
		t.Errorf("role coordinator: %+v", r)
	}
	generated("with the builder as a process", slices.Concat([]string{skill}, agent("mh-explorer"), agent("mh-runner"))...)

	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waitShell(t, sock, "=home:t1.1")
	r := mustMH(t, e.Root, back...)
	if !strings.HasPrefix(r.stdout, "coordinator: fx, ") || strings.Contains(r.stderr, "warning") ||
		!strings.Contains(r.stderr, "nothing runs in t1's coordinator pane, but fx doesn't report its sessions to mh") {
		t.Errorf("change to claude-code: %+v", r)
	}
	noFolders("after the change to claude-code")
	start("/mh:new-task", 3)
	generated("back in claude-code", ".claude/agents/mh-explorer.md", ".claude/settings.json")

	if recs, err := session.All(dir); err != nil || len(recs) != 1 || recs[0].Harness != "claude-code" {
		t.Errorf("session records: %+v, %v", recs, err)
	}
}

// recordStub records the session of a coordinator stub, as its hooks would, from
// the line that it added to $STUB_STAY.
func recordStub(t *testing.T, dir, harness, line string) (pid int) {
	t.Helper()
	if _, err := fmt.Sscan(line, &pid); err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprintf("s-%d", pid)
	sessiontest.Put(t, dir, id, session.RoleCoordinator, pid)
	if err := session.Update(dir, id, func(r *session.Record, _ bool) (bool, error) { r.Harness = harness; return true, nil }); err != nil {
		t.Fatal(err)
	}
	return pid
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

// TestRunWithProfile moves a stopped task to a profile with another coordinator
// harness and a run_as, and starts it there, with one command.
func TestRunWithProfile(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	testutil.StubClaude(t)
	log := testutil.StubAgent(t, "agy") // both write to this one
	pids := filepath.Join(e.Root, "pids")
	t.Setenv("STUB_STAY", pids)
	// Without the run_as, the builder would be a subagent.
	dir := filepath.Join(terminalSetup(t, e, "tmux.socket = \""+sock+"\"\n[profiles.other.roles]\ncoordinator.harness = \"agy\"\nbuilder.run_as = \"process\""), "t1")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app")
	recordStub(t, dir, "claude-code", waitLines(t, pids, 1)[0])
	run := []string{"task", "run", "t1", "--profile", "other"}
	if r := mh(t, e.Root, nil, run...); r.code != 1 || r.stdout != "" || !strings.Contains(r.stderr, "; run mh task stop t1, then this command again (nothing was changed)\n") {
		t.Errorf("while claude-code runs: %+v", r)
	}
	mustMH(t, e.Root, "task", "stop", "t1")
	waitShell(t, sock, "=home:t1.1")

	r := mustMH(t, e.Root, run...)
	if !strings.HasPrefix(r.stdout, "coordinator: claude-code, ") || !strings.Contains(r.stdout, "\ncoordinator started in tmux session home, window t1\n") || strings.Contains(r.stderr, "warning") {
		t.Errorf("task run: %+v", r)
	}
	pane := tmuxOut(t, sock, "display-message", "-p", "-t", "=home:t1.1", "#{pane_id}")
	if line := waitLines(t, pids, 2)[1]; !strings.HasSuffix(line, " "+pane+"\n") {
		t.Errorf("the coordinator started as %q, want pane %s", line, pane)
	}
	if b, err := os.ReadFile(log); err != nil || !strings.HasSuffix(string(b), " [/mh-new-task]\nPWD "+dir+"\nENV coordinator t1\n") {
		t.Errorf("log = %q, %v", b, err)
	}
	if exists(filepath.Join(dir, ".claude")) || !exists(filepath.Join(dir, ".agents", "hooks.json")) {
		t.Errorf("the task has %q", taskFiles(t, dir))
	}

	var got struct {
		Profile string
		Roles   map[string]struct {
			Harness string
			RunAs   string `json:"run_as"`
		}
	}
	if err := json.Unmarshal([]byte(mustMH(t, e.Root, "task", "roles", "t1", "--json").stdout), &got); err != nil {
		t.Fatal(err)
	}
	if b := got.Roles["builder"]; got.Profile != "other" || got.Roles["coordinator"].Harness != "agy" || b.Harness != "agy" || b.RunAs != "process" || got.Roles["explorer"].RunAs != "subagent" {
		t.Errorf("task roles: %+v", got)
	}
	changes := slices.DeleteFunc(eventTypes(readEvents(t, dir)), func(s string) bool { return s != "roles.changed" })
	if len(changes) != 1 {
		t.Errorf("%d changes logged", len(changes))
	}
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

// TestChangeDefaultProfile names another default profile between two tasks, and then
// edits that one: each task keeps running on what it was created with.
func TestChangeDefaultProfile(t *testing.T) {
	e := testutil.Env(t)
	testutil.NoProfile(t, e)
	tasks := terminalSetup(t, e, `kind = "tmux"
[roles]
profile = "main"
[profiles.main.roles]
coordinator = { harness = "claude-code", model = "sonnet", effort = "low" }
reviewer = { harness = "agy", effort = "medium" }
[profiles.next.roles.coordinator]
harness = "agy"
model = "pro"
effort = "high"
[profiles.next.roles.reviewer]
harness = "claude-code"
model = "opus"`)

	type role struct {
		Harness, Model, Effort string
		Sources                map[string]string
	}
	check := func(when, name, profile string, coordinator, reviewer role) {
		t.Helper()
		var got struct {
			Profile        string
			DefaultProfile struct{ Name string } `json:"default_profile"`
			Roles          map[string]role
		}
		if err := json.Unmarshal([]byte(mustMH(t, e.Root, "task", "roles", name, "--json").stdout), &got); err != nil {
			t.Fatal(err)
		}
		if got.Profile != "" || got.DefaultProfile.Name != profile {
			t.Errorf("%s, %s has profile %q and default profile %q, want none and %q", when, name, got.Profile, got.DefaultProfile.Name, profile)
		}
		for r, want := range map[string]role{"coordinator": coordinator, "reviewer": reviewer} {
			g := got.Roles[r]
			if g.Harness != want.Harness || g.Model != want.Model || g.Effort != want.Effort {
				t.Errorf("%s, %s's %s is %+v, want %+v", when, name, r, g, want)
			}
			key := map[string]string{"coordinator": "model", "reviewer": "harness"}[r] // the coordinator's harness is recorded as the task's own
			if want := "task " + name + ", from profile " + profile; g.Sources[key] != want {
				t.Errorf("%s, the source of %s's %s.%s is %q, want %q", when, name, r, key, g.Sources[key], want)
			}
		}
	}
	mainCoordinator, mainReviewer := role{Harness: "claude-code", Model: "sonnet", Effort: "low"}, role{Harness: "agy", Effort: "medium"}

	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	check("at first", "t1", "main", mainCoordinator, mainReviewer)

	mustMH(t, e.Root, "config", "set", "roles.profile", "next")
	mustMH(t, e.Root, "task", "new", "t2", "--repos", "app", "--no-run")
	check("after the change", "t1", "main", mainCoordinator, mainReviewer)
	check("after the change", "t2", "next", role{Harness: "agy", Model: "pro", Effort: "high"}, role{Harness: "claude-code", Model: "opus"})

	mustMH(t, e.Root, "config", "set", "profiles.next.roles.coordinator.effort", "low")
	check("after the edit", "t2", "next", role{Harness: "agy", Model: "pro", Effort: "high"}, role{Harness: "claude-code", Model: "opus"})

	// The coordinators start on it too.
	mustMH(t, e.Root, "config", "set", "runner.tmux.socket", testutil.Tmux(t))
	testutil.StubClaude(t)
	log := testutil.StubAgent(t, "agy") // both write to this one
	for _, tt := range []struct{ name, args string }{
		{"t1", "ARGS [--model] [sonnet] [--effort] [low] "},
		{"t2", "ARGS [--no-server] [--model] [pro] [--effort] [high] "},
	} {
		mustMH(t, e.Root, "task", "run", tt.name)
		if got := waitFile(t, log, "ENV coordinator "+tt.name+"\n"); !strings.HasPrefix(got, tt.args) || !strings.Contains(got, "\nPWD "+filepath.Join(tasks, tt.name)+"\n") {
			t.Errorf("%s started with %q, want %q", tt.name, got, tt.args)
		}
		if err := os.Remove(log); err != nil {
			t.Fatal(err)
		}
	}
}
