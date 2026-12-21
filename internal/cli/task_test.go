package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// taskSetup registers repos app and lib and returns tasks_dir.
func taskSetup(t *testing.T) (e *testutil.Environment, tasks string) {
	t.Helper()
	e = testutil.Env(t)
	tasks = filepath.Join(e.Root, "tasks")
	app := testutil.Clone(t, testutil.Origin(t))
	lib := testutil.Clone(t, testutil.Origin(t))
	writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n"+
		"[repos.app]\npath = \""+app+"\"\n[repos.lib]\npath = \""+lib+"\"\nslow_init = true\n")
	t.Chdir(e.Root)
	return e, tasks
}

func TestTaskNew(t *testing.T) {
	_, tasks := taskSetup(t)
	for _, args := range [][]string{
		{"task", "new"},
		{"task", "new", "Bad", "--repos", "app"},
		{"task", "new", "t1", "--repos", "app", "--issue", "nope"},
		{"task", "new", "t1", "--base", "", "--repos", "app"},
		{"task", "new", "t1"}, // no --repos and no terminal
	} {
		if code, _, errOut := run(t, args...); code != ExitUsage {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut)
		}
	}
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app,3"); code != ExitFailure || !strings.Contains(errOut, "no repo number 3") {
		t.Errorf("bad repo number: exit %d, stderr %q", code, errOut)
	}
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app,zzz"); code != ExitFailure || !strings.Contains(errOut, `no repo named "zzz"`) {
		t.Errorf("unknown repo: exit %d, stderr %q", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(tasks, "t1")); !os.IsNotExist(err) {
		t.Error("a refused task new created the folder")
	}
	code, out, _ := run(t, "__complete", "task", "new", "t1", "--repos", "app,")
	if code != ExitOK || !strings.Contains(out, "app,lib\n") || strings.Contains(out, "app,app") {
		t.Errorf("--repos completion: %q", out)
	}

	code, out, errOut := run(t, "task", "new", "t1", "--repos", "app,2", "--issue", "abc-1", "--from", "ABC-2")
	if code != ExitOK || !strings.Contains(out, "app: ready, new branch t1 from origin/main") || !strings.Contains(out, "lib: ready") ||
		!strings.Contains(out, "issues added: ABC-1, ABC-2") ||
		!strings.Contains(errOut, "mh: warning: tmux runner: ") || !strings.Contains(errOut, "start it later with: mh task run t1") {
		t.Fatalf("new: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, out, errOut = run(t, "task", "new", "t1", "--repos", "app", "--no-run")
	if code != ExitOK || !strings.Contains(out, "app: skipped: already set up") || errOut != "" {
		t.Errorf("re-run: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, out, _ = run(t, "task", "new", "t2", "--repos", "app", "--base", "nope", "--no-run")
	if code != ExitFailure || !strings.Contains(out, "app: FAILED: base nope not found") {
		t.Errorf("bad base: exit %d, stdout %q", code, out)
	}
	code, _, errOut = run(t, "task", "new", "t2", "--repos", "app", "--base", "nope")
	if code != ExitFailure || !strings.Contains(errOut, "not starting the coordinator; fix the failures, then run: mh task run t2") {
		t.Errorf("failed repo with launch: exit %d, stderr %q", code, errOut)
	}

	t.Chdir(filepath.Join(tasks, "t1", "app"))
	code, out, _ = run(t, "task", "add-issue", "ABC-3", "abc-1")
	if code != ExitOK || !strings.Contains(out, "ABC-3: added to t1") || !strings.Contains(out, "ABC-1: already recorded") {
		t.Errorf("add-issue from cwd: exit %d, %q", code, out)
	}
	code, out, _ = run(t, "task", "add-issue", "t2", "ABC-4", "--json")
	var added struct{ Added, Warnings []string }
	if code != ExitOK || json.Unmarshal([]byte(out), &added) != nil || len(added.Added) != 1 || added.Warnings == nil || len(added.Warnings) > 0 {
		t.Errorf("add-issue t2: exit %d, %q", code, out)
	}
	if code, _, _ := run(t, "task", "add-issue", "t2"); code != ExitUsage {
		t.Errorf("add-issue without IDs: exit %d", code)
	}

	code, out, _ = run(t, "task", "resolve", "--json")
	if code != ExitOK || !strings.Contains(out, `"cwd_task": "t1"`) {
		t.Errorf("resolve from cwd: exit %d, %q", code, out)
	}
	if code, out, _ = run(t, "task", "resolve", "t2"); code != ExitFailure || !strings.HasPrefix(out, "conflict\n") {
		t.Errorf("resolve conflict: exit %d, %q", code, out)
	}
	if code, out, _ = run(t, "task", "resolve", "zzz", "--json"); code != ExitOK || !strings.Contains(out, `"status": "found"`) {
		// An unmatched hint falls back to the current directory.
		t.Errorf("resolve unmatched hint: exit %d, %q", code, out)
	}
	run(t, "task", "add-issue", "t2", "ABC-1")
	t.Chdir(tasks)
	if code, out, _ = run(t, "task", "resolve", "ABC-1"); code != ExitFailure || !strings.HasPrefix(out, "ambiguous\n") {
		t.Errorf("resolve ambiguous: exit %d, %q", code, out)
	}
	if code, out, _ = run(t, "task", "resolve", "zzz"); code != ExitFailure || out != "none\n" {
		t.Errorf("resolve none: exit %d, %q", code, out)
	}
	t.Chdir(filepath.Join(tasks, "t1", "app"))
	code, out, _ = run(t, "task", "show")
	if code != ExitOK || !strings.Contains(out, "issues:   ABC-1, ABC-2, ABC-3") || !strings.Contains(out, "state:  clean, +0 -0 vs origin/main") {
		t.Errorf("show: exit %d, %q", code, out)
	}
}

func TestTaskWorktreesAndList(t *testing.T) {
	_, tasks := taskSetup(t)
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("new: %s", errOut)
	}
	code, out, errOut := run(t, "task", "add-repo", "t1", "lib")
	if code != ExitOK || !strings.Contains(out, "lib: ready") {
		t.Errorf("add-repo: exit %d, %q, %q", code, out, errOut)
	}
	if code, _, _ := run(t, "task", "add-worktree", "t1", "app"); code != ExitUsage {
		t.Errorf("add-worktree without --name: exit %d", code)
	}
	if code, _, errOut := run(t, "task", "add-worktree", "t1", "lib", "--name", "s1"); code != ExitFailure || !strings.Contains(errOut, "slow_init") {
		t.Errorf("slow_init: exit %d, %q", code, errOut)
	}
	code, out, errOut = run(t, "task", "add-worktree", "t1", "app", "--name", "s1", "--json")
	var r map[string]any
	if code != ExitOK || json.Unmarshal([]byte(out), &r) != nil || r["outcome"] != "ready" || r["branch"] != "t1-s1" || r["base"] != "t1" {
		t.Errorf("add-worktree --json: exit %d, %q, %q", code, out, errOut)
	}
	if code, _, errOut := run(t, "task", "show"); code != ExitFailure || !strings.Contains(errOut, "not inside a task folder") {
		t.Errorf("show outside a task: exit %d, %q", code, errOut)
	}

	code, out, _ = run(t, "task", "show", "t1", "--json")
	var shown struct {
		Name      string
		Managed   bool
		Worktrees []struct{ Dir, Upstream string }
	}
	if code != ExitOK || json.Unmarshal([]byte(out), &shown) != nil || !shown.Managed || len(shown.Worktrees) != 3 || shown.Worktrees[0].Upstream != "origin/main" {
		t.Errorf("show --json: exit %d, %s", code, out)
	}

	code, out, _ = run(t, "task", "list", "--json")
	var infos []struct {
		Name      string
		Worktrees []struct{ Dir, Branch string }
	}
	if code != ExitOK || json.Unmarshal([]byte(out), &infos) != nil || len(infos) != 1 || len(infos[0].Worktrees) != 3 {
		t.Errorf("list --json: exit %d, %s", code, out)
	}
	code, out, _ = run(t, "task", "list")
	if code != ExitOK || !strings.Contains(out, "app-s1") || !strings.Contains(out, "t1-s1") {
		t.Errorf("list: exit %d, %s", code, out)
	}

	writeTestFile(t, filepath.Join(tasks, "zz", ".mh", "task.toml"), "not toml")
	if code, _, _ := run(t, "task", "show", "zz", "--json"); code != ExitFailure {
		t.Errorf("show --json of a broken task: exit %d", code)
	}
	code, out, errOut = run(t, "task", "list")
	if code != ExitOK || !strings.Contains(out, "zz (broken)") || !strings.Contains(errOut, "warning") {
		t.Errorf("list with a broken task: exit %d, %q, %q", code, out, errOut)
	}

	code, out, _ = run(t, "__complete", "task", "show", "")
	if code != ExitOK || !strings.Contains(out, "t1\n") {
		t.Errorf("task completion: %q", out)
	}
	code, out, _ = run(t, "__complete", "role", "coordinator", "--task", "")
	if code != ExitOK || !strings.Contains(out, "t1\n") {
		t.Errorf("role --task completion: %q", out)
	}
	code, out, _ = run(t, "__complete", "task", "add-repo", "t1", "")
	if code != ExitOK || !strings.Contains(out, "app\nlib\n") {
		t.Errorf("repo completion: %q", out)
	}
}
