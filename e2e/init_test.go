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
	testutil.Git(t, e.Root, "clone", "--quiet", testutil.Origin(t), app)

	// Folders, repos, harnesses, tracker, branch template, confirmation.
	// agy as the coordinator, since for Claude Code the report also reads its system-wide settings.
	r := mhInput(t, e.Root, nil, "\n\n1\nagy\n\n\n\nlinear\nabc\n\n\nwork/{task}\ny\n", "init")
	if r.code != 0 || r.stderr != "" {
		t.Fatalf("mh init: %+v", r)
	}
	wizard, report, _ := strings.Cut(r.stdout, "\nChecking the setup:\n\n")
	if !strings.Contains(wizard, "\nNext:\n") || !strings.HasPrefix(report, "config\n") || !strings.Contains(report, "\n  ok    repo app ") ||
		!strings.Contains(report, "\n  fail  agy ") || !strings.HasSuffix(report, " ok\n") { // testutil's agy doesn't work
		t.Errorf("mh init's report:\n%s", r.stdout)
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
