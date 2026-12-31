package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// runnerConfig keeps archive's tmux lookups on a private server, or uses the
// terminal runner where tmux can't run, so the flow runs either way.
func runnerConfig(t *testing.T) string {
	t.Helper()
	if !testutil.HaveTmux() {
		return "[runner]\nkind = \"terminal\"\n"
	}
	return "[runner.tmux]\nsocket = \"" + testutil.Tmux(t) + "\"\n"
}

func branchExists(t *testing.T, repo, branch string) bool {
	t.Helper()
	cmd := exec.Command("git", "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	cmd.Dir = repo
	return cmd.Run() == nil
}

// loggedEvent is an event as stored in .mh/events.jsonl.
type loggedEvent struct {
	Seq  int64
	Type string
	Task string
	Data json.RawMessage
}

// readEvents reads taskDir's event log directly, checking that every line
// parses and that seqs run from 1 without gaps.
func readEvents(t *testing.T, taskDir string) []loggedEvent {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(taskDir, ".mh", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var evs []loggedEvent
	for i, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		var ev loggedEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil || ev.Seq != int64(i+1) {
			t.Fatalf("line %d of %s's log: %v: %s", i+1, taskDir, err, line)
		}
		evs = append(evs, ev)
	}
	return evs
}

func eventTypes(evs []loggedEvent) []string {
	var types []string
	for _, ev := range evs {
		types = append(types, ev.Type)
	}
	return types
}

// TestLifecycle drives the §14 flow: register repos, create tasks, review,
// land by squash, archive, and refuse then force-delete unpushed work.
func TestLifecycle(t *testing.T) {
	e := testutil.Env(t)
	testutil.SetProfile(t, e, "reviewer.harness=fake")
	codeDir := filepath.Join(e.Root, "code")
	tasks := filepath.Join(codeDir, "tasks")
	writeFile(t, e.ConfigFile, "[paths]\ncode_dir = \""+codeDir+"\"\n"+runnerConfig(t))

	// One repo by path, one by URL (cloned into {code_dir}/lib).
	app := testutil.Clone(t, testutil.Origin(t))
	origin := testutil.Origin(t)
	libOrigin := filepath.Join(filepath.Dir(origin), "lib.git")
	if err := os.Rename(origin, libOrigin); err != nil {
		t.Fatal(err)
	}
	mustMH(t, e.Root, "repo", "add", app, "--name", "app")
	mustMH(t, e.Root, "repo", "add", "file://"+libOrigin)
	lib := filepath.Join(codeDir, "lib")
	var repos []struct{ Name, Path, Kind, Delivery string }
	if err := json.Unmarshal([]byte(mustMH(t, e.Root, "repo", "list", "--json").stdout), &repos); err != nil {
		t.Fatal(err)
	}
	if len(repos) != 2 || repos[0].Name != "app" || repos[0].Path != app || repos[1].Name != "lib" || repos[1].Path != lib ||
		repos[1].Kind != "git" || repos[1].Delivery != "merge" {
		t.Fatalf("repo list: %+v", repos)
	}
	if b, err := os.ReadFile(filepath.Join(e.ConfigHome, "mh", "config.d", "repos.toml")); err != nil ||
		!strings.Contains(string(b), "[repos.lib]") || strings.Contains(string(b), lib) {
		t.Errorf("repos.toml should hold lib without its default path: %v\n%s", err, b)
	}

	t1, t2 := filepath.Join(tasks, "t1"), filepath.Join(tasks, "t2")
	r := mustMH(t, e.Root, "task", "new", "t1", "--repos", "app,lib", "--issue", "abc-12", "--no-run")
	if !strings.Contains(r.stdout, "app: ready") || !strings.Contains(r.stdout, "lib: ready") {
		t.Errorf("task new t1: %+v", r)
	}
	var wt struct{ Dir, Branch, Outcome string }
	if err := json.Unmarshal([]byte(mustMH(t, t1, "task", "add-worktree", "app", "--name", "x", "--json").stdout), &wt); err != nil {
		t.Fatal(err)
	}
	if wt.Dir != "app-x" || wt.Branch != "t1-x" || wt.Outcome != "ready" || !exists(filepath.Join(t1, "app-x", ".git")) {
		t.Errorf("add-worktree: %+v", wt)
	}
	var issues struct {
		Added, Warnings []string
	}
	if err := json.Unmarshal([]byte(mustMH(t, t1, "task", "add-issue", "ABC-13", "abc-12", "--json").stdout), &issues); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(issues.Added, []string{"ABC-13"}) || issues.Warnings == nil || len(issues.Warnings) > 0 {
		t.Errorf("add-issue: %+v", issues)
	}
	mustMH(t, e.Root, "task", "new", "t2", "--repos", "app,lib", "--no-run")

	resolve := func(dir, hint string) (int, string, string, string) {
		t.Helper()
		args := []string{"task", "resolve", "--json"}
		if hint != "" {
			args = append(args, hint)
		}
		r := mh(t, dir, nil, args...)
		var res struct {
			Status  string
			CwdTask string `json:"cwd_task"`
			Matches []struct{ Name string }
		}
		if err := json.Unmarshal([]byte(r.stdout), &res); err != nil {
			t.Fatalf("resolve %q: %v: %+v", hint, err, r)
		}
		name := ""
		if len(res.Matches) == 1 {
			name = res.Matches[0].Name
		}
		return r.code, res.Status, name, res.CwdTask
	}
	for _, c := range []struct{ dir, hint, status, name, cwdTask string }{
		{e.Root, "t1", "found", "t1", ""},
		{e.Root, "ABC-12", "found", "t1", ""},
		{filepath.Join(t1, "app"), "", "found", "t1", "t1"},
		{filepath.Join(t1, "app"), "t2", "conflict", "t2", "t1"},
		{e.Root, "nope", "none", "", ""},
	} {
		code, status, name, cwdTask := resolve(c.dir, c.hint)
		if status != c.status || name != c.name || cwdTask != c.cwdTask || (code == 0) != (c.status == "found") {
			t.Errorf("resolve %q in %s: exit %d, %s %q, cwd_task %q", c.hint, c.dir, code, status, name, cwdTask)
		}
	}

	var list []struct {
		Name      string
		Managed   bool
		Worktrees []struct{ Dir, Branch string }
	}
	if err := json.Unmarshal([]byte(mustMH(t, e.Root, "task", "list", "--json").stdout), &list); err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, task := range list {
		if !task.Managed {
			t.Errorf("task %s isn't managed", task.Name)
		}
		for _, w := range task.Worktrees {
			got[task.Name] = append(got[task.Name], w.Dir+"@"+w.Branch)
		}
		slices.Sort(got[task.Name])
	}
	if want := []string{"app-x@t1-x", "app@t1", "lib@t1"}; !slices.Equal(got["t1"], want) || len(got) != 2 {
		t.Errorf("task list: %v", got)
	}

	// Review t1 with the fake adapter's default findings.
	writeFile(t, filepath.Join(t1, "notes", "brief.md"), "Review the change.\n")
	r = mustMH(t, t1, "agent", "run", "reviewer", "--brief", "notes/brief.md", "--out", "notes/review.md")
	if !strings.Contains(r.stdout, "## Summary") || !exists(filepath.Join(t1, "notes", "review.md")) ||
		!exists(filepath.Join(t1, ".mh", "runs", "review.md.session")) {
		t.Errorf("agent run: %+v", r)
	}

	// A builder commit on app-x merged into t1, then squashed and pushed from the worktree as the deliver
	// playbook does: t1 becomes an ancestor of origin/main, and t1-x is safe only by squash containment.
	work := filepath.Join(t1, "app")
	testutil.Commit(t, filepath.Join(t1, "app-x"), "step.txt", "step\n", "Builder step")
	testutil.Git(t, work, "merge", "--quiet", "--no-ff", "-m", "Merge step", "t1-x")
	testutil.Commit(t, work, "feature.txt", "feature\n", "Add feature")
	testutil.Git(t, work, "reset", "--quiet", "--soft", "origin/main")
	testutil.Git(t, work, "commit", "--quiet", "-m", "Add feature")
	testutil.Git(t, work, "push", "--quiet", "origin", "HEAD:main")
	mustMH(t, e.Root, "repo", "sync", "app")
	if got := testutil.Git(t, app, "log", "-1", "--format=%s"); got != "Add feature" {
		t.Errorf("repo sync: main checkout at %q", got)
	}
	r = mh(t, e.Root, nil, "task", "archive", "t1")
	archived := filepath.Join(tasks, ".archived-tasks", "t1")
	if r.code != 0 || !strings.Contains(r.stdout, "archived to "+archived) || r.stderr != "" {
		t.Fatalf("archive t1: %+v", r)
	}
	for _, p := range []string{filepath.Join(archived, ".mh", "archive.toml"), filepath.Join(archived, "notes", "review.md")} {
		if !exists(p) {
			t.Errorf("%s is missing", p)
		}
	}
	evs := readEvents(t, archived)
	if got, want := eventTypes(evs), []string{"task.created", "worktree.added", "worktree.added", "worktree.added",
		"issues.added", "run.started", "run.finished", "archived"}; !slices.Equal(got, want) {
		t.Errorf("t1's events: %v, want %v", got, want)
	}
	for _, ev := range evs {
		if ev.Task != "t1" {
			t.Errorf("event %d is for task %q", ev.Seq, ev.Task)
		}
	}
	if !strings.Contains(string(evs[0].Data), `"type":"development"`) || !strings.Contains(string(evs[0].Data), `"issues":["ABC-12"]`) || !strings.Contains(string(evs[3].Data), `"dir":"app-x"`) ||
		!strings.Contains(string(evs[4].Data), `"ids":["ABC-13"]`) || !strings.Contains(string(evs[6].Data), `"findings":{`) ||
		!strings.Contains(string(evs[7].Data), `"original_path":"`+t1+`"`) {
		t.Errorf("t1's events: %+v", evs)
	}
	if exists(t1) || exists(filepath.Join(archived, "app")) || exists(filepath.Join(archived, "app-x")) || exists(filepath.Join(archived, "lib")) {
		t.Errorf("t1's worktrees weren't removed")
	}
	for _, b := range []string{"t1", "t1-x"} {
		if branchExists(t, app, b) {
			t.Errorf("branch %s is still in app", b)
		}
	}
	if branchExists(t, lib, "t1") {
		t.Errorf("branch t1 is still in lib")
	}
	for _, repo := range []string{app, lib} {
		if wts := testutil.Git(t, repo, "worktree", "list", "--porcelain"); strings.Contains(wts, "worktree "+t1+"/") {
			t.Errorf("%s still lists t1's worktrees:\n%s", repo, wts)
		}
	}

	// t2 has unpushed work and uncommitted changes: archive refuses, delete --force goes ahead.
	testutil.Commit(t, filepath.Join(t2, "app"), "wip.txt", "wip\n", "WIP")
	writeFile(t, filepath.Join(t2, "lib", "scratch.txt"), "scratch\n")
	r = mh(t, e.Root, nil, "task", "archive", "t2")
	if r.code != 1 || !strings.Contains(r.stderr, "nothing was changed") ||
		!strings.Contains(r.stderr, "app: branch t2 has commits that aren't in origin/main or pushed to origin/t2\n") ||
		!strings.Contains(r.stderr, "lib: uncommitted changes\n") {
		t.Errorf("archive t2: %+v", r)
	}
	if !exists(filepath.Join(t2, "app", "wip.txt")) || !branchExists(t, app, "t2") {
		t.Fatalf("the refused archive changed t2")
	}
	r = mh(t, e.Root, nil, "task", "delete", "--force", "t2")
	if r.code != 0 || !strings.Contains(r.stdout, "deleted "+t2) || !strings.Contains(r.stderr, "going ahead because of --force") {
		t.Errorf("delete --force t2: %+v", r)
	}
	if exists(t2) || branchExists(t, app, "t2") || branchExists(t, lib, "t2") {
		t.Errorf("t2's folder or branches survived delete --force")
	}
	if list := mustMH(t, e.Root, "task", "list", "--json").stdout; strings.TrimSpace(list) != "[]" {
		t.Errorf("task list after teardown: %s", list)
	}
}
