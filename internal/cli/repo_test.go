package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRepoAddListRm(t *testing.T) {
	e := testutil.Env(t)
	codeDir := filepath.Join(e.Root, "code")
	writeTestFile(t, e.ConfigFile, "[paths]\ncode_dir = \""+codeDir+"\"\n")
	main := testutil.Clone(t, testutil.Origin(t))

	for _, args := range [][]string{
		{"repo", "add"},
		{"repo", "add", main, "--kind", "svn"},
		{"repo", "add", main, "--delivery", "push"},
		{"repo", "add", main, "--stacking", "graphite"},
		{"repo", "rm"},
		{"repo", "list", "extra"},
	} {
		if code, _, errOut := run(t, args...); code != ExitUsage {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut)
		}
	}

	if code, _, errOut := run(t, "repo", "add", main, "--stacking", "gh-stack"); code != ExitFailure ||
		!strings.Contains(errOut, "stacking gh-stack needs a repo of kind github, and origin is of kind git (nothing was changed)") {
		t.Errorf("gh-stack without GitHub: exit %d, stderr %q", code, errOut)
	}
	code, out, errOut := run(t, "repo", "add", main, "--name", "app", "--label", "App")
	if code != ExitOK || !strings.Contains(out, "added repo app: "+main+" (git, delivery merge)") {
		t.Fatalf("add: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if code, _, errOut := run(t, "repo", "add", main, "--name", "again"); code != ExitFailure || !strings.Contains(errOut, "already registered") {
		t.Errorf("duplicate add: exit %d, stderr %q", code, errOut)
	}

	code, out, _ = run(t, "repo", "list", "--json")
	var infos []map[string]any
	if code != ExitOK || json.Unmarshal([]byte(out), &infos) != nil || len(infos) != 1 ||
		infos[0]["name"] != "app" || infos[0]["default_branch"] != "main" || infos[0]["exists"] != true {
		t.Errorf("list --json: exit %d, %s", code, out)
	}
	code, out, _ = run(t, "repo", "list")
	if code != ExitOK || !strings.Contains(out, "NAME") || !strings.Contains(out, "App") {
		t.Errorf("list: exit %d, %s", code, out)
	}

	// A broken repo entry doesn't stop its own removal.
	if err := os.RemoveAll(filepath.Join(main, ".git")); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := run(t, "repo", "list"); code != ExitFailure {
		t.Errorf("list with an invalid config: exit %d", code)
	}
	code, out, errOut = run(t, "repo", "rm", "app")
	if code != ExitOK || !strings.Contains(out, "removed repo app") || !strings.Contains(errOut, "not a git repository") {
		t.Errorf("rm: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if _, err := os.Stat(main); err != nil {
		t.Error("rm touched the checkout")
	}
	code, out, _ = run(t, "repo", "list", "--json")
	if code != ExitOK || strings.TrimSpace(out) != "[]" {
		t.Errorf("empty list --json: exit %d, %q", code, out)
	}
	if code, _, errOut := run(t, "repo", "rm", "app"); code != ExitFailure || !strings.Contains(errOut, `no repo named "app"`) {
		t.Errorf("rm unknown: exit %d, stderr %q", code, errOut)
	}
}

func TestRepoSync(t *testing.T) {
	e := testutil.Env(t)
	origin := testutil.Origin(t)
	main := testutil.Clone(t, origin)
	reposFile := filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "repos.toml")
	writeTestFile(t, reposFile, "[repos.app]\npath = \""+main+"\"\n")

	code, out, errOut := run(t, "repo", "sync")
	if code != ExitOK || out != "app: pulled main\n" {
		t.Errorf("sync: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, _, errOut = run(t, "repo", "sync", "nope")
	if code != ExitFailure || !strings.Contains(errOut, `no repo named "nope"`) {
		t.Errorf("unknown: exit %d, stderr %q", code, errOut)
	}

	testutil.Commit(t, main, "local.txt", "x\n", "Local")
	pusher := testutil.Clone(t, origin)
	testutil.Commit(t, pusher, "up.txt", "x\n", "Upstream")
	testutil.Git(t, pusher, "push", "--quiet", "origin", "main")
	code, _, errOut = run(t, "repo", "sync", "app")
	if code != ExitFailure || !strings.Contains(errOut, "app: FAILED") || !strings.Contains(errOut, "sync failed for: app") {
		t.Errorf("diverged: exit %d, stderr %q", code, errOut)
	}
}

func TestRepoInit(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	main := testutil.Clone(t, testutil.Origin(t))
	reposFile := filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "repos.toml")
	writeTestFile(t, reposFile, "[repos.app]\npath = \""+main+"\"\ninit = [\"echo hello from init\"]\n")
	taskDir := filepath.Join(tasks, "t1")
	wt := filepath.Join(taskDir, "app")
	testutil.Git(t, main, "worktree", "add", "--quiet", "-b", "t1", wt, "origin/main")
	writeTestFile(t, task.FilePath(taskDir), "schema = 1\nname = \"t1\"\n")

	t.Chdir(wt)
	code, out, errOut := run(t, "repo", "init")
	if code != ExitOK || !strings.Contains(out, "hello from init") {
		t.Errorf("init: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	t.Chdir(main)
	if code, _, errOut := run(t, "repo", "init"); code != ExitFailure || !strings.Contains(errOut, "not inside a task folder") {
		t.Errorf("main checkout: exit %d, stderr %q", code, errOut)
	}
}
