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
	if want := `"changes":[{"field":"state","from":"open","to":"closed"}],"reviews":[]}`; !strings.HasSuffix(last, want) {
		t.Errorf("logged %s, want %s", last, want)
	}
}

// deliver puts a task into the phase in which its PRs decide what it needs.
func deliver(t *testing.T, taskDir string) {
	t.Helper()
	writeFile(t, filepath.Join(taskDir, "progress.md"), "---\nphase: delivering\napproved: 2026-01-15\n---\n")
}

func TestNewReviews(t *testing.T) {
	hub, tasks := prTasks(t, 1)
	dir := filepath.Join(tasks, "t0")
	deliver(t, dir)
	hub.SetReview(1, "REVIEW_REQUIRED")
	const waiting = "in-review PR #1: waiting for review"
	logged := 0 // events with reviews
	// check looks twice, and wants an event with the reviews at urls from the first look only.
	check := func(when, want string, urls ...string) {
		t.Helper()
		for range 2 {
			var s struct {
				Attention struct{ State, Summary string }
			}
			if err := json.Unmarshal([]byte(mustMH(t, dir, "task", "status", "--refresh", "--json").stdout), &s); err != nil {
				t.Fatal(err)
			}
			if got := s.Attention.State + " " + s.Attention.Summary; got != want {
				t.Errorf("%s: %s, want %s", when, got, want)
			}
		}
		var got [][]string
		for _, data := range prChanges(t, dir) {
			var d struct{ Reviews []struct{ URL string } }
			if err := json.Unmarshal([]byte(data), &d); err != nil {
				t.Fatal(err)
			}
			if len(d.Reviews) == 0 {
				continue
			}
			var urls []string
			for _, r := range d.Reviews {
				urls = append(urls, r.URL)
			}
			got = append(got, urls)
		}
		var wantNew [][]string
		if len(urls) > 0 {
			wantNew = [][]string{urls}
		}
		if news := got[min(logged, len(got)):]; !slices.EqualFunc(news, wantNew, slices.Equal[[]string]) {
			t.Errorf("%s: logged the reviews %q, want %q", when, news, wantNew)
		}
		logged = len(got)
	}
	push := func(content string) {
		t.Helper()
		app := filepath.Join(dir, "app")
		testutil.Commit(t, app, "t0.txt", content, "Change t0")
		hub.Push(app, "t0")
	}
	check("at first", waiting)

	bot := hub.AddReview(1, "review-bot", "COMMENTED", 2)
	check("a bot's review", "needs-you PR #1: review by review-bot, 2 comments", bot)
	push("two\n")
	check("after a push", waiting)

	person := hub.AddReview(1, "octocat", "COMMENTED", 3)
	check("a person's review", "needs-you PR #1: review by octocat, 3 comments", person)
	bot = hub.AddReview(1, "review-bot", "COMMENTED", 1)
	check("a second review", "needs-you PR #1: reviews by octocat and review-bot, 4 comments", bot)
	push("three\n")
	check("after another push", waiting)

	hub.AddComment(1, fakegh.DefaultLogin)
	check("the user's own comment", waiting)
	comment := hub.AddComment(1, "octocat")
	check("a comment", "needs-you PR #1: comment by octocat", comment)
	hub.AddComment(1, fakegh.DefaultLogin)
	check("the user's answer", waiting)
	hub.Edit(1, func(pr *fakegh.PR) { pr.Open = 2 })
	check("open threads", waiting+", 2 open threads")
}

func TestListNewReviews(t *testing.T) {
	hub, tasks := prTasks(t, 10)
	for i := range 10 {
		deliver(t, filepath.Join(tasks, fmt.Sprintf("t%d", i)))
		hub.SetReview(i+1, "REVIEW_REQUIRED")
		hub.AddReview(i+1, "octocat", "COMMENTED", i+2)
	}
	check := func(when string, requests int, stderr string, args ...string) {
		t.Helper()
		r := mustMH(t, tasks, append([]string{"task", "list"}, args...)...)
		if n := len(hub.Requests()); n != requests || r.stderr != stderr {
			t.Errorf("%s: %d requests so far, want %d; stderr %q, want %q", when, n, requests, r.stderr, stderr)
		}
		for i := range 10 {
			if want := fmt.Sprintf(": PR #%d: review by octocat, %d comments\n", i+1, i+2); !strings.Contains(r.stdout, want) {
				t.Errorf("%s: no %q in:\n%s", when, want, r.stdout)
			}
		}
	}
	check("at first", 1, "")
	check("within max_age", 1, "")
	hub.Offline()
	check("offline", 2, "mh: warning: pull requests: error connecting to api.github.com; showing what was known <1m ago\n", "--refresh")
}

func TestHookLooksNothingUp(t *testing.T) {
	hub, tasks := prTasks(t, 1)
	dir := filepath.Join(tasks, "t0")
	deliver(t, dir)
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
