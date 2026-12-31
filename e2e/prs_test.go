package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// prTasks makes n tasks, t0 and on, each with an open PR in acme/app.
func prTasks(t *testing.T, n int) (hub *fakegh.Hub, tasks string) {
	t.Helper()
	e := testutil.Env(t)
	hub, tasks = testutil.FakeGH(t), filepath.Join(e.Root, "tasks")
	origin := testutil.OriginFor(t, "acme", "app")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+testutil.Clone(t, origin)+"\"\nkind = \"github\"\n")
	for i := range n {
		name := fmt.Sprintf("t%d", i)
		mustMH(t, e.Root, "task", "new", name, "--repos", "app", "--no-run")
		app := filepath.Join(tasks, name, "app")
		testutil.Commit(t, app, name+".txt", "one\n", "Add "+name)
		hub.Push(app, name)
		hub.Open(origin, name, "main")
	}
	return hub, tasks
}

func prChanges(t *testing.T, taskDir string) (data []string) {
	t.Helper()
	for _, ev := range readEvents(t, taskDir) {
		if ev.Type == events.PRChanged {
			data = append(data, string(ev.Data))
		}
	}
	return data
}

func TestListPRs(t *testing.T) {
	hub, tasks := prTasks(t, 10)
	r := mustMH(t, tasks, "task", "list", "--json")
	var list []struct {
		Name string
		PRs  []struct{ Branch, State string }
	}
	if err := json.Unmarshal([]byte(r.stdout), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 10 || r.stderr != "" {
		t.Errorf("%d tasks, stderr %q", len(list), r.stderr)
	}
	for _, s := range list {
		if len(s.PRs) != 1 || s.PRs[0].Branch != s.Name || s.PRs[0].State != "open" {
			t.Errorf("%s: PRs %+v", s.Name, s.PRs)
		}
	}
	if n := len(hub.Requests()); n != 1 {
		t.Errorf("%d requests for ten tasks, want 1", n)
	}

	want := mustMH(t, tasks, "task", "list", "--cached")
	hub.Offline()
	got := mustMH(t, tasks, "task", "list", "--refresh")
	if got.stdout != want.stdout || got.stderr != "mh: warning: pull requests: error connecting to api.github.com; showing what was known <1m ago\n" {
		t.Errorf("offline: stderr %q, stdout:\n%s\nwant:\n%s", got.stderr, got.stdout, want.stdout)
	}
	// A broken task still decides the exit code.
	writeFile(t, filepath.Join(tasks, "t0", ".mh", "task.toml"), "not toml [")
	if code := mh(t, tasks, nil, "task", "status", "t0", "--refresh").code; code != 1 {
		t.Errorf("offline, a broken task: exit %d", code)
	}
}

// However many layers a task has, each command asks GitHub at most once, and a preview
// changes nothing about when the next status does.
func TestLayerRequests(t *testing.T) {
	hub, tasks := prTasks(t, 1)
	dir := filepath.Join(tasks, "t0")
	app := filepath.Join(dir, "app")
	origin := testutil.Git(t, app, "remote", "get-url", "origin")
	for _, l := range []struct{ name, base string }{{"api", "t0"}, {"ui", "t0-api"}} {
		mustMH(t, tasks, "task", "add-branch", "t0", "app", "--name", l.name)
		testutil.Commit(t, app, l.name+".txt", "one\n", "Add "+l.name)
		hub.Push(app, "t0-"+l.name)
		hub.Open(origin, "t0-"+l.name, l.base)
	}
	for _, tc := range []struct {
		args string
		want int
	}{
		{"status t0 --cached", 0},
		{"preview t0", 1},
		{"status t0", 1}, // the preview saved no answer
		{"status t0", 0},
		{"list", 0},
		{"preview t0 --json", 1},
		{"status t0", 0},
		{"list --refresh", 1},
		{"status t0 --refresh", 1},
		{"list --cached", 0},
	} {
		before := len(hub.Requests())
		r := mustMH(t, tasks, append([]string{"task"}, strings.Fields(tc.args)...)...)
		if n := len(hub.Requests()) - before; n != tc.want || r.stderr != "" {
			t.Errorf("mh task %s: %d requests, want %d; stderr %q", tc.args, n, tc.want, r.stderr)
		}
	}
	var s struct{ PRs []struct{ Branch string } }
	if err := json.Unmarshal([]byte(mustMH(t, tasks, "task", "status", "t0", "--json").stdout), &s); err != nil || len(s.PRs) != 3 {
		t.Errorf("%v, PRs %+v", err, s.PRs)
	}
}

// Whichever of two concurrent lookups comes first logs a change, and the other doesn't.
func TestPRChangedOnce(t *testing.T) {
	hub, tasks := prTasks(t, 1)
	dir := filepath.Join(tasks, "t0")
	twice := func() {
		t.Helper()
		var cmds []*exec.Cmd
		for range 2 {
			cmd := exec.Command(mhBin, "task", "status", "--refresh")
			cmd.Dir = dir
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			cmds = append(cmds, cmd)
		}
		for _, cmd := range cmds {
			if err := cmd.Wait(); err != nil {
				t.Error(err)
			}
		}
	}
	for i, change := range []func(){func() {}, func() { hub.SetReview(1, "APPROVED") }, func() { hub.SetChecks(1, "SUCCESS") }, func() { hub.Close(1) }} {
		change()
		before := len(hub.Requests())
		twice()
		if n := len(hub.Requests()) - before; n != 2 {
			t.Errorf("%d requests, want 2", n)
		}
		if got := prChanges(t, dir); len(got) != i+1 {
			t.Errorf("%d changes were logged as %q", i+1, got)
		}
	}
	last := prChanges(t, dir)[3]
	if want := `"changes":[{"field":"state","from":"open","to":"closed"}]}`; !strings.HasSuffix(last, want) {
		t.Errorf("logged %s, want %s", last, want)
	}
}

func TestHookLooksNothingUp(t *testing.T) {
	hub, tasks := prTasks(t, 1)
	dir := filepath.Join(tasks, "t0")
	writeFile(t, filepath.Join(dir, "progress.md"), "---\nphase: delivering\napproved: 2026-01-15\n---\n")
	env := []string{"MH_ROLE=coordinator", "MH_TASK_DIR=" + dir}
	for _, call := range [][2]string{
		{"session-start", `"hook_event_name":"SessionStart","source":"startup"`},
		{"prompt-submit", `"hook_event_name":"UserPromptSubmit","prompt":"hi"`},
		{"post-tool", `"hook_event_name":"PostToolUse","tool_name":"Bash"`},
		{"stop", `"hook_event_name":"Stop","stop_hook_active":true`},
		{"session-end", `"hook_event_name":"SessionEnd","reason":"other"`},
	} {
		hook(t, dir, env, `{"session_id":"s-1","cwd":"`+dir+`",`+call[1]+"}\n", "hook", call[0])
	}
	if types := eventTypes(readEvents(t, dir)); !slices.Contains(types, events.PhaseChanged) || slices.Contains(types, events.PRChanged) {
		t.Errorf("events %q", types)
	}
	if n := len(hub.Requests()); n != 0 {
		t.Errorf("hooks made %d requests", n)
	}
	if _, err := os.Stat(filepath.Join(dir, ".mh", "cache", "prs.json")); !os.IsNotExist(err) {
		t.Errorf("hooks saved PRs: %v", err)
	}
}
