package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestInit goes from a home folder without a config to a created task.
func TestInit(t *testing.T) {
	e := testutil.Env(t)
	testutil.Unsetenv(t, "MH_CONFIG")
	if err := os.RemoveAll(e.ConfigHome); err != nil {
		t.Fatal(err)
	}
	code := filepath.Join(e.Home, "Code")
	if err := os.Mkdir(code, 0o755); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(code, "app")
	testutil.StubAgent(t, "agy")
	testutil.Git(t, e.Root, "clone", "--quiet", testutil.Origin(t), app)

	// Folders, repos, the coordinator and reviewer, tracker, branch prefix; then a no, another prefix and a yes.
	// agy as the coordinator, since for Claude Code the report also reads its system-wide settings.
	r := mhInput(t, e.Root, nil, "\n\n1\ncoordinator\nagy\nstub-model\nreviewer\nclaude-code\nopus\nhigh\n\nhttps://linear.app/acme/issue/ABC-7/add-search\nother\nn\n4\nwork\ny\n", "init")
	if r.code != 0 || r.stderr != "" {
		t.Fatalf("mh init: %+v", r)
	}
	wizard, report, _ := strings.Cut(r.stdout, "\nChecking the setup:\n\n")
	if !strings.Contains(wizard, "\nNext:\n") || !strings.HasPrefix(report, "config\n") || !strings.Contains(report, "\n  ok    repo app ") ||
		!strings.Contains(report, "\n  fail  claude ") || !strings.HasSuffix(report, " ok\n") { // testutil's claude doesn't work
		t.Errorf("mh init's report:\n%s", r.stdout)
	}
	// testutil's fx and pi don't work, so they aren't choices.
	if !strings.Contains(wizard, "left out fx: fx models --json failed: exit status 1: testutil: the real fx is disabled in tests") ||
		!strings.Contains(wizard, "Coordinator's harness:\n  1) agy\n  2) claude-code\nNumber or name") {
		t.Errorf("mh init:\n%s", wizard)
	}
	for _, want := range []string{
		"\n1/4  Folders and repos\n", "\n2/4  What each role runs on\n", "\n3/4  Issue tracker\n",
		"\nSummary\n\n  Folders   code ~/Code, tasks ~/Code/tasks\n  Repos     app\n",
		"\n  coordinator  agy          stub-model     ", "\n  Tracker   Linear, team ABC, ",
		"\n  Branches  work/<task>, such as work/fix-login\n",
		"\n  Files     ~/.config/mh/config.toml (new)\n            ~/.config/mh/config.d/repos.toml (new)\n",
	} {
		if !strings.Contains(wizard, want) {
			t.Errorf("mh init lacks %q:\n%s", want, wizard)
		}
	}
	if n := strings.Count(wizard, "\nSummary\n"); n != 2 {
		t.Errorf("%d summaries, want 2:\n%s", n, wizard)
	}
	r = mustMH(t, e.Root, "profile", "list")
	if want := "default (default), 0 tasks\n  coordinator  agy stub-model\n  builder      agy\n  explorer     agy\n  reviewer     claude-code opus\n"; !strings.HasPrefix(r.stdout, want) {
		t.Errorf("mh profile list:\n%s\nwant\n%s", r.stdout, want)
	}
	r = mustMH(t, e.Root, "task", "new", "fix-login", "--repos", "app", "--from", "abc-12", "--no-run")
	if !strings.Contains(r.stdout, "app: ready") {
		t.Errorf("task new: %+v", r)
	}
	dir := filepath.Join(code, "tasks", "fix-login")
	if !exists(filepath.Join(dir, "app", ".git")) || !branchExists(t, app, "work/fix-login") {
		t.Error("the worktree or its branch is missing")
	}
	if b, err := os.ReadFile(filepath.Join(dir, ".mh", "task.toml")); err != nil || !strings.Contains(string(b), "ABC-12") {
		t.Errorf("task.toml: %v\n%s", err, b)
	}
}

// TestInitWithGitHub sets up GitHub as the tracker, from an issue's URL.
func TestInitWithGitHub(t *testing.T) {
	e := testutil.Env(t)
	testutil.Unsetenv(t, "MH_CONFIG")
	if err := os.RemoveAll(e.ConfigHome); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(e.Home, "Code"), 0o755); err != nil {
		t.Fatal(err)
	}
	// agy runs every role, since testutil's claude doesn't work, and nor does its tmux without a socket.
	bin := filepath.Join(e.Root, "bin")
	for name, body := range map[string]string{
		"agy":  "case $1 in --version) echo 1.6.4;; models) echo stub-model;; esac",
		"gh":   "exit 1", // doctor doesn't run it
		"tmux": "echo tmux 3.4",
	} {
		writeFile(t, filepath.Join(bin, name), "#!/bin/sh\n"+body+"\n")
		if err := os.Chmod(filepath.Join(bin, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", strings.Join([]string{bin, filepath.Dir(mhBin), os.Getenv("PATH")}, string(os.PathListSeparator)))

	// Folders, the coordinator and reviewer, tracker, branch prefix, and a yes.
	r := mhInput(t, e.Root, nil, "\n\ncoordinator\nagy\n\nreviewer\nagy\n\n\nhttps://github.com/acme/app/issues/12\n\ny\n", "init")
	if r.code != 0 || r.stderr != "" || !strings.Contains(r.stdout, "\n  Tracker   GitHub, issues in acme/app\n") {
		t.Fatalf("mh init: %+v", r)
	}
	b, err := os.ReadFile(filepath.Join(e.ConfigHome, "mh", "config.toml"))
	if err != nil || !strings.Contains(string(b), "\n[tracker]\nkind = \"github\"\ndefault_repo = \"acme/app\"\n\n") {
		t.Errorf("config.toml: %v\n%s", err, b)
	}
	r = mh(t, e.Root, nil, "doctor")
	if r.code != 0 || r.stderr != "" || !strings.Contains(r.stdout, "\n  ok    gh ") || !strings.Contains(r.stdout, "\n0 failures, 0 warnings, ") {
		t.Errorf("mh doctor: %+v", r)
	}
}
