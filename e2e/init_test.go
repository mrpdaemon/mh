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

	// Folders, repos, the coordinator, builder, explorer and reviewer, tracker, branch template, confirmation.
	// agy as the coordinator, since for Claude Code the report also reads its system-wide settings.
	r := mhInput(t, e.Root, nil, "\n\n1\nagy\nstub\n1\n\n\n\n\n\nopus\nhigh\nlinear\nabc\n\n\nwork/{task}\ny\n", "init")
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
		!strings.Contains(wizard, "Coordinator's harness:\n  1) agy\n  2) claude-code\nNumber") {
		t.Errorf("mh init:\n%s", wizard)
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
