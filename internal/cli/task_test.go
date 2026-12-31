package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/task"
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
	if code != ExitOK || !strings.Contains(out, "issues:       ABC-1, ABC-2, ABC-3") || !strings.Contains(out, "state:  clean, +0 -0 vs origin/main") {
		t.Errorf("show: exit %d, %q", code, out)
	}
}

func TestTaskGitHubIssues(t *testing.T) {
	e, tasks := taskSetup(t)
	b, err := os.ReadFile(e.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, e.ConfigFile, string(b)+"[tracker]\nurl_template = \"https://tracker.example/issue/{id}\"\n")

	if code, _, errOut := run(t, "task", "new", "bad", "--repos", "app", "--issue", "https://github.com/acme/widgets/pull/12", "--no-run"); code != ExitUsage ||
		!strings.Contains(errOut, "is not an issue: use an ID matching tracker.id_pattern") || !strings.Contains(errOut, "owner/repo#12 or its URL") {
		t.Errorf("bad --issue: exit %d, stderr %q", code, errOut)
	}
	code, out, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run",
		"--issue", "Acme/Widgets#12", "--issue", "https://github.com/acme/widgets/issues/12",
		"--issue", "https://github.com/Other/Repo/issues/7", "--issue", "https://tracker.example/issue/abc-1")
	if code != ExitOK || !strings.Contains(out, "issues added: Acme/Widgets#12, Other/Repo#7, ABC-1") {
		t.Fatalf("task new: exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	t.Chdir(filepath.Join(tasks, "t1", "app"))
	code, out, _ = run(t, "task", "add-issue", "acme/widgets#12")
	if code != ExitOK || !strings.Contains(out, "acme/widgets#12: already recorded") {
		t.Errorf("add-issue already recorded: exit %d, %q", code, out)
	}
	code, out, _ = run(t, "task", "add-issue", "https://github.com/New/One/issues/3")
	if code != ExitOK || !strings.Contains(out, "New/One#3: added to t1") {
		t.Errorf("add-issue from cwd: exit %d, %q", code, out)
	}

	t.Chdir(e.Root)
	code, out, _ = run(t, "task", "add-issue", "t1", "https://github.com/Other/Repo/issues/7", "https://github.com/New/One/issues/3", "--json")
	var res struct {
		Added           []string
		AlreadyRecorded []string `json:"already_recorded"`
	}
	if code != ExitOK || json.Unmarshal([]byte(out), &res) != nil || len(res.Added) != 0 || len(res.AlreadyRecorded) != 2 {
		t.Errorf("add-issue --json: exit %d, %q", code, out)
	}
	code, out, _ = run(t, "task", "add-issue", "t1", "https://github.com/New/One/issues/4", "--json")
	if code != ExitOK || json.Unmarshal([]byte(out), &res) != nil || len(res.Added) != 1 || res.Added[0] != "New/One#4" {
		t.Errorf("add-issue new --json: exit %d, %q", code, out)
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

func TestTaskAddBranch(t *testing.T) {
	_, tasks := taskSetup(t)
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "lib", "--no-run"); code != ExitOK {
		t.Fatal(errOut)
	}
	wt := filepath.Join(tasks, "t1", "lib")
	for _, args := range [][]string{{"t1", "lib"}, {"t1", "lib", "--name", "Bad"}, {"t1", "lib", "--name", "x", "--base", ""}, {"--name", "x"}} {
		if code, _, errOut := run(t, append([]string{"task", "add-branch"}, args...)...); code != ExitUsage {
			t.Errorf("%v: exit %d, %q", args, code, errOut)
		}
	}
	sha := testutil.Git(t, wt, "rev-parse", "HEAD")
	code, out, errOut := run(t, "task", "add-branch", "t1", "lib", "--name", "api")
	if want := "lib: on new branch t1-api from t1 (" + sha[:12] + ")\n"; code != ExitOK || out != want || errOut != "" {
		t.Errorf("exit %d, %q, %q; want %q", code, out, errOut, want)
	}
	testutil.Git(t, wt, "branch", "t1-old")
	if code, out, _ = run(t, "task", "add-branch", "t1", "lib", "--name", "old"); code != ExitOK || !strings.HasPrefix(out, "lib: on existing branch t1-old from t1-api (") {
		t.Errorf("an existing branch: exit %d, %q", code, out)
	}
	t.Chdir(wt) // which names the task, and may be the worktree itself
	code, out, errOut = run(t, "task", "add-branch", "lib", "--name", "ui", "--base", "t1-api", "--json")
	var added map[string]any
	if code != ExitOK || errOut != "" || json.Unmarshal([]byte(out), &added) != nil {
		t.Fatalf("--json: exit %d, %q, %q", code, out, errOut)
	}
	if _, err := time.Parse(time.RFC3339, added["created"].(string)); err != nil {
		t.Error(err)
	}
	delete(added, "created")
	if want := map[string]any{"repo": "lib", "dir": "lib", "path": wt, "branch": "t1-ui", "base": "t1-api", "base_sha": sha}; !reflect.DeepEqual(added, want) {
		t.Errorf("--json: %v, want %v", added, want)
	}
	writeTestFile(t, filepath.Join(wt, "x.txt"), "x\n")
	if code, out, errOut = run(t, "task", "add-branch", "lib", "--name", "more"); code != ExitFailure || out != "" ||
		errOut != "mh: lib has uncommitted changes; commit them first (nothing was changed)\n" {
		t.Errorf("a refusal: exit %d, %q, %q", code, out, errOut)
	}

	testutil.Git(t, wt, "branch", "--quiet", "-D", "t1-old")
	short := sha[:12]
	want := "    also has: t1-api from t1 (" + short + ")\n" +
		"              t1-old from t1-api (" + short + "), deleted\n" +
		"              t1-ui from t1-api (" + short + "), checked out\n"
	if code, out, _ = run(t, "task", "status"); code != ExitOK || !strings.HasSuffix(out, want) {
		t.Errorf("status: exit %d\n%s\nwant at the end:\n%s", code, out, want)
	}

	dir := filepath.Join(tasks, "t1")
	if err := task.Update(dir, func(f *task.File) error { f.Worktrees = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	if err := os.RemoveAll(wt); err != nil {
		t.Fatal(err)
	}
	want = "worktrees:\n  lib (no worktree)\n    has: t1-api from t1 (" + short + ")\n" +
		"         t1-old from t1-api (" + short + "), deleted\n" +
		"         t1-ui from t1-api (" + short + ")\n"
	if code, out, _ = run(t, "task", "status"); code != ExitOK || !strings.HasSuffix(out, want) {
		t.Errorf("status without the worktree: exit %d\n%s\nwant at the end:\n%s", code, out, want)
	}
}

func TestTaskRmWorktree(t *testing.T) {
	_, tasks := taskSetup(t)
	for _, args := range [][]string{
		{"task", "new", "t1", "--repos", "app", "--no-run"},
		{"task", "add-worktree", "t1", "app", "--name", "s1"},
		{"task", "add-worktree", "t1", "app", "--name", "s2"},
		{"task", "add-worktree", "t1", "app", "--name", "s3"},
	} {
		if code, _, errOut := run(t, args...); code != ExitOK {
			t.Fatalf("%v: %s", args, errOut)
		}
	}
	dir := filepath.Join(tasks, "t1")
	for _, args := range [][]string{{}, {""}, {"", "app-s1"}, {"t1", ""}, {"t1", "app-s1", "x"}} {
		if code, _, errOut := run(t, append([]string{"task", "rm-worktree"}, args...)...); code != ExitUsage {
			t.Errorf("%q: exit %d, stderr %q", args, code, errOut)
		}
	}
	if code, _, errOut := run(t, "task", "rm-worktree", "app-s1"); code != ExitFailure || !strings.Contains(errOut, "not inside a task folder") {
		t.Errorf("outside a task: exit %d, %q", code, errOut)
	}
	if _, out, _ := run(t, "__complete", "task", "rm-worktree", "t1", ""); !strings.HasPrefix(out, "app-s1\napp-s2\napp-s3\n:") {
		t.Errorf("<dir> completion: %q", out)
	}
	t.Chdir(dir)
	if _, out, _ := run(t, "__complete", "task", "rm-worktree", ""); !strings.HasPrefix(out, "t1\napp-s1\napp-s2\napp-s3\n:") {
		t.Errorf("first argument's completion: %q", out)
	}

	writeTestFile(t, filepath.Join(dir, "app-s1", ".gitignore"), "bin/\n.env\ntmp\n")
	testutil.Git(t, filepath.Join(dir, "app-s1"), "add", ".gitignore")
	for _, f := range []string{".env", "bin/x", "src/tmp", "src/bin/x"} {
		writeTestFile(t, filepath.Join(dir, "app-s1", f), "x\n")
	}
	tip := testutil.Commit(t, filepath.Join(dir, "app-s1"), "src/a.go", "x\n", "A")
	code, out, errOut := run(t, "task", "rm-worktree", "app-s1/")
	if want := "mh: app-s1: branch t1-s1 has 1 commit that isn't in another branch of the task, landed or pushed\n" +
		"nothing was changed; --force removes the worktree and deletes the branch anyway\n"; code != ExitFailure || out != "" || errOut != want {
		t.Errorf("refused: exit %d, stdout %q, stderr:\n%swant:\n%s", code, out, errOut, want)
	}
	code, out, errOut = run(t, "task", "rm-worktree", "--force", "app-s1/")
	if want := "removed worktree app-s1 and branch t1-s1 (was " + tip[:12] + ")\nignored files that went with it: .env, bin/, src/\n"; code != ExitOK || out != want || errOut != "" {
		t.Errorf("--force: exit %d, stdout:\n%swant:\n%sstderr %q", code, out, want, errOut)
	}

	writeTestFile(t, filepath.Join(tasks, "elsewhere", "x"), "")
	t.Chdir(filepath.Join(tasks, "elsewhere"))
	base := testutil.Git(t, filepath.Join(dir, "app-s2"), "rev-parse", "HEAD")
	code, out, errOut = run(t, "task", "rm-worktree", "t1", "app-s2", "--json")
	want := map[string]any{"dir": "app-s2", "repo": "app", "branches": []any{map[string]any{"name": "t1-s2", "sha": base}}, "ignored": []any{}, "forced": false,
		"tracker": map[string]any{"name": "default", "kind": "none", "from": "default", "mixed": []any{}, "unknown": ""}}
	var got map[string]any
	if code != ExitOK || json.Unmarshal([]byte(out), &got) != nil || !reflect.DeepEqual(got, want) || errOut != "" {
		t.Errorf("--json: exit %d, %s, stderr %q", code, out, errOut)
	}

	if err := os.RemoveAll(filepath.Join(dir, "app-s3")); err != nil {
		t.Fatal(err)
	}
	code, out, _ = run(t, "task", "rm-worktree", "t1", "app-s3")
	if want := "removed worktree app-s3, whose folder was already gone, and branch t1-s3 (was " + base[:12] + ")\n"; code != ExitOK || out != want {
		t.Errorf("missing folder: exit %d, %q, want %q", code, out, want)
	}
}

func TestTaskRmWorktreeOutput(t *testing.T) {
	_, tasks := taskSetup(t)
	for _, args := range [][]string{
		{"task", "new", "t1", "--repos", "app", "--no-run"},
		{"task", "add-worktree", "t1", "app", "--name", "s1"},
		{"task", "add-worktree", "t1", "app", "--name", "s2"},
	} {
		if code, _, errOut := run(t, args...); code != ExitOK {
			t.Fatalf("%v: %s", args, errOut)
		}
	}
	dir := filepath.Join(tasks, "t1")
	s1 := filepath.Join(dir, "app-s1")
	head := testutil.Git(t, s1, "rev-parse", "HEAD")

	odd := filepath.Join(s1, "a\x1b[31m\nb")
	writeTestFile(t, odd, "x\n")
	code, _, errOut := run(t, "task", "rm-worktree", "t1", "app-s1")
	if want := "mh: app-s1: uncommitted changes or untracked files: \"a\\x1b[31m\\nb\"; commit or remove them first (nothing was changed)\n"; code != ExitFailure || errOut != want {
		t.Errorf("an odd file name: exit %d, stderr %q, want %q", code, errOut, want)
	}
	if err := os.Remove(odd); err != nil {
		t.Fatal(err)
	}

	// The folder goes, but the branch can't be deleted.
	lock := filepath.Join(testutil.Git(t, s1, "rev-parse", "--path-format=absolute", "--git-common-dir"), "refs", "heads", "t1-s1.lock")
	testutil.Git(t, s1, "switch", "--quiet", "--detach")
	writeTestFile(t, lock, "")
	code, out, errOut := run(t, "task", "rm-worktree", "t1", "app-s1", "--json")
	if code != ExitFailure || out != "" || !strings.HasPrefix(errOut, "mh: removed worktree app-s1 (detached HEAD was "+head[:12]+")\nmh: app-s1: ") ||
		!strings.HasSuffix(errOut, "\nthe task still records the worktree; fix this and run the command again\n") {
		t.Errorf("a locked branch: exit %d, stdout %q, stderr:\n%s", code, out, errOut)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := run(t, "task", "rm-worktree", "t1", "app-s1"); code != ExitOK {
		t.Errorf("rerun: exit %d, %q", code, errOut)
	}

	testutil.Git(t, filepath.Join(dir, "app"), "switch", "--quiet", "-c", "aside")
	testutil.Git(t, filepath.Join(dir, "app-s2"), "switch", "--quiet", "t1")
	code, out, errOut = run(t, "task", "rm-worktree", "t1", "app-s2", "--json")
	if want := "app-s2: keeping branch t1, which the task records for app\n"; code != ExitOK || !json.Valid([]byte(out)) || errOut != want {
		t.Errorf("a kept branch: exit %d, stdout %q, stderr %q, want %q", code, out, errOut, want)
	}
}

func TestRemovedWorktree(t *testing.T) {
	a, b, c := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	ab := []events.DeletedBranch{{Name: "a", SHA: a}, {Name: "b", SHA: b}}
	for _, tc := range []struct {
		r    task.RemovedWorktree
		want string
	}{
		{task.RemovedWorktree{Dir: "app-x"}, "removed worktree app-x"},
		{task.RemovedWorktree{Dir: "app-x", FolderGone: true}, "removed worktree app-x, whose folder was already gone"},
		{task.RemovedWorktree{Dir: "app-x", Branches: ab}, "removed worktree app-x and branches a (was aaaaaaaaaaaa), b (was bbbbbbbbbbbb)"},
		{task.RemovedWorktree{Dir: "app-x", DetachedHead: c, Branches: ab[:1]},
			"removed worktree app-x (detached HEAD was cccccccccccc) and branch a (was aaaaaaaaaaaa)"},
		{task.RemovedWorktree{Dir: "app-x", DetachedHead: c, Partial: true}, "removed part of worktree app-x (detached HEAD was cccccccccccc)"},
		{task.RemovedWorktree{Dir: "app-x", DetachedHead: c, FolderGone: true, Autostash: b, Branches: ab[:1]},
			"removed worktree app-x (detached HEAD was cccccccccccc), whose folder was already gone, and branch a (was aaaaaaaaaaaa)\n" +
				"an unfinished rebase had set changes aside; to get them back: git stash apply " + b},
	} {
		if got := strings.Join(removedWorktree(&tc.r), "\n"); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestTaskNewRoles(t *testing.T) {
	e, tasks := taskSetup(t)
	registerStub(t, stubHarness{})
	b, err := os.ReadFile(e.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, e.ConfigFile, string(b)+"[profiles.quick.roles.reviewer]\nharness = \"fake\"\n[profiles.slow.roles.coordinator]\neffort = \"max\"\n")
	newTask := func(args ...string) (int, string, string) {
		return run(t, append([]string{"task", "new", "t1", "--repos", "app", "--no-run"}, args...)...)
	}

	for _, args := range [][]string{
		{"--profile", ""},
		{"--role", "reviewer.model"},
		{"--role", "model=opus"},
		{"--role", "builder.timeout=1h"},
		{"--role", "boss.model=opus"},
	} {
		if code, _, errOut := newTask(args...); code != ExitUsage || !strings.Contains(errOut, args[0]) {
			t.Errorf("%q: exit %d, stderr %q", args, code, errOut)
		}
	}
	for _, args := range [][]string{{"--profile", "nope"}, {"--role", "reviewer.harness=gone"}} {
		if code, _, errOut := newTask(args...); code != ExitFailure || !strings.Contains(errOut, "nothing was changed") {
			t.Errorf("%q: exit %d, stderr %q", args, code, errOut)
		}
	}
	if _, err := os.Stat(filepath.Join(tasks, "t1")); !os.IsNotExist(err) {
		t.Error("a refused task new created the folder")
	}
	if code, out, _ := run(t, "__complete", "task", "new", "t1", "--profile", ""); code != ExitOK || !strings.HasPrefix(out, "quick\nslow\n") {
		t.Errorf("--profile completion: %q", out)
	}

	flags := []string{"--profile", "quick", "--role", "reviewer.model=m1", "--role", "coordinator.harness=stub",
		"--role", "reviewer.model=m2", "--role", "coordinator.model="}
	const changed = "(created)\n  role coordinator: stub, its default model, effort high\n" +
		"  role builder: stub, the coordinator's model, as a subagent (the coordinator's harness)\n" +
		"  role explorer: stub, the coordinator's model, as a subagent (the coordinator's harness)\n" +
		"  role reviewer: fake, model m2, effort high, as a separate process (another harness than the coordinator's), with auto permissions\n  app: ready"
	for _, state := range []string{changed, "(existing task)\n  app: "} {
		if code, out, errOut := newTask(flags...); code != ExitOK || !strings.Contains(out, state) || errOut != "" {
			t.Fatalf("%s: exit %d, stdout %q, stderr %q", state, code, out, errOut)
		}
	}
	if code, _, errOut := newTask("--profile", "slow"); code != ExitFailure || !strings.Contains(errOut, `the recorded profile is "quick"`) {
		t.Errorf("another profile: exit %d, stderr %q", code, errOut)
	}

	want := "profile:      quick, default profile test\nroles:        coordinator.harness=stub\n              coordinator.model=\n" +
		"              reviewer.harness=fake\n              reviewer.model=m2\n"
	if code, out, _ := run(t, "task", "show", "t1"); code != ExitOK || !strings.Contains(out, want) {
		t.Errorf("show: exit %d\n%s", code, out)
	}
	var in struct {
		Profile string
		Roles   map[string]map[string]string
	}
	code, out, _ := run(t, "task", "show", "t1", "--json")
	if code != ExitOK || json.Unmarshal([]byte(out), &in) != nil || in.Profile != "quick" ||
		!reflect.DeepEqual(in.Roles, map[string]map[string]string{
			"coordinator": {"harness": "stub", "model": ""},
			"reviewer":    {"harness": "fake", "model": "m2"},
		}) {
		t.Errorf("show --json: exit %d\n%s", code, out)
	}

	writeTestFile(t, filepath.Join(tasks, "v2", "app", ".git"), "gitdir: /nonexistent\n")
	if _, out, _ := run(t, "task", "show", "v2", "--json"); strings.Contains(out, `"roles"`) || strings.Contains(out, `"profile"`) {
		t.Errorf("unmanaged show --json:\n%s", out)
	}
	if _, out, _ := run(t, "task", "show", "v2"); strings.Contains(out, "roles:") || strings.Contains(out, "profile:") {
		t.Errorf("unmanaged show:\n%s", out)
	}
}

func TestTaskNewTypeProfile(t *testing.T) {
	e, tasks := taskSetup(t)
	b, err := os.ReadFile(e.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, e.ConfigFile, string(b)+"[profiles.quick.roles.reviewer]\nharness = \"fake\"\n[types.development]\nprofile = \"quick\"\n")
	for _, tt := range []struct {
		args    []string
		state   string
		profile string
	}{
		{[]string{"t1"}, "(created)\n  role reviewer: fake", "quick"},
		{[]string{"t1", "--issue", "ABC-1"}, "(existing task)\n  issues added: ABC-1\n  app: ", "quick"},
		{[]string{"t2", "--profile", "test"}, "(created)\n  app: ready", ""},
		{[]string{"t2", "--issue", "ABC-1"}, "(existing task)\n  issues added: ABC-1\n  app: ", ""},
	} {
		code, out, errOut := run(t, append([]string{"task", "new", "--repos", "app", "--no-run"}, tt.args...)...)
		if code != ExitOK || !strings.Contains(out, tt.state) {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", tt.args, code, out, errOut)
		}
		if f, err := task.Load(filepath.Join(tasks, tt.args[0])); err != nil || f.Profile != tt.profile {
			t.Errorf("%q: %+v, %v", tt.args, f, err)
		}
	}
}

func TestTaskNewPerRoleFlags(t *testing.T) {
	_, tasks := taskSetup(t)
	addConfig(t, quickProfile)
	newTask := func(name string, flags ...string) (code int, out, errOut string) {
		return run(t, append([]string{"task", "new", name, "--repos", "app", "--no-run", "--profile", "quick"}, flags...)...)
	}
	short := []string{"--role", "coordinator.model=opus", "--coordinator", "claude-code,haiku,low", "--reviewer", "agy,,high"}
	long := []string{"--role", "coordinator.harness=claude-code", "--role", "coordinator.model=opus", "--role", "coordinator.effort=low",
		"--role", "reviewer.harness=agy", "--role", "reviewer.effort=high"}
	recorded := map[string]config.RoleOverrides{}
	for name, flags := range map[string][]string{"short": short, "long": long} {
		if code, _, errOut := newTask(name, flags...); code != ExitOK {
			t.Fatalf("%s: exit %d, stderr %q", name, code, errOut)
		}
		f, err := task.Load(filepath.Join(tasks, name))
		if err != nil {
			t.Fatal(err)
		}
		recorded[name] = f.Roles
	}
	if c := recorded["short"]["coordinator"]; !reflect.DeepEqual(recorded["short"], recorded["long"]) || c["model"] != "opus" || c["effort"] != "low" {
		t.Errorf("recorded %v, want %v", recorded["short"], recorded["long"])
	}

	// For an existing task, the values are compared.
	for _, flags := range [][]string{short, long} {
		if code, out, errOut := newTask("short", flags...); code != ExitOK || !strings.Contains(out, "(existing task)") {
			t.Errorf("again, %q: exit %d, stdout %q, stderr %q", flags, code, out, errOut)
		}
	}
	if code, _, errOut := newTask("short", "--reviewer", "agy,,low"); code != ExitFailure || !strings.Contains(errOut, `--role reviewer.effort=low: the recorded value is "high"`) {
		t.Errorf("another value: exit %d, stderr %q", code, errOut)
	}

	for _, tc := range []struct {
		flag, value string
		code        int
		want        string
	}{
		{"--explorer", ",", ExitUsage, `--explorer ",": want <harness>`},
		{"--explorer", "a,b,c,d", ExitUsage, `--explorer "a,b,c,d": want <harness>`},
		{"--explorer", "gone", ExitFailure, `no harness named "gone"`},
	} {
		if code, _, errOut := newTask("refused", tc.flag, tc.value); code != tc.code || !strings.Contains(errOut, tc.want) {
			t.Errorf("%s %q: exit %d, stderr %q", tc.flag, tc.value, code, errOut)
		}
	}
	if _, err := os.Stat(filepath.Join(tasks, "refused")); !os.IsNotExist(err) {
		t.Error("a refused task new created the folder")
	}
}

func TestTaskNewSharedHarnessNote(t *testing.T) {
	taskSetup(t)
	t.Cleanup(config.RegisterInteractive("fake", config.InteractiveHarness{
		Rule:      func(m string) (string, error) { return m, nil },
		Subagents: true,
	}))
	args := []string{"task", "new", "t1", "--repos", "app", "--no-run", "--role", "coordinator.harness=fake", "--role", "reviewer.harness=fake"}
	const note = "mh: note: the coordinator and the reviewer both run in fake, so this task's reviews aren't independent\n"
	for _, want := range []string{note, ""} {
		if code, _, errOut := run(t, args...); code != ExitOK || errOut != want {
			t.Errorf("exit %d, stderr %q, want %q", code, errOut, want)
		}
	}
}
