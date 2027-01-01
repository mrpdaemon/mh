package initrun

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/testutil"
)

type fixture struct {
	root, main, taskDir, worktree, hooks, log string
}

func setup(t *testing.T) fixture {
	t.Helper()
	e := testutil.Env(t)
	main := testutil.Clone(t, testutil.Origin(t))
	taskDir := filepath.Join(e.Root, "tasks", "fix-foo")
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(taskDir, "origin")
	testutil.Git(t, main, "worktree", "add", "--quiet", "-b", "fix-foo", wt, "origin/main")
	hooks := filepath.Join(e.Root, "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(taskDir, ".mh", "init-origin.log")
	return fixture{root: e.Root, main: main, taskDir: taskDir, worktree: wt, hooks: hooks, log: log}
}

func (f fixture) spec(out *bytes.Buffer, commands ...string) Spec {
	return Spec{
		Repo: "origin", MainCheckout: f.main, Worktree: f.worktree,
		Task: "fix-foo", TaskDir: f.taskDir, Log: f.log, Commands: commands,
		Hook: filepath.Join(f.hooks, "init-origin"), Out: out,
	}
}

func readLog(t *testing.T, f fixture) string {
	t.Helper()
	b, err := os.ReadFile(f.log)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCommands(t *testing.T) {
	f := setup(t)
	var out bytes.Buffer
	s := f.spec(&out,
		`echo "repo=$MH_REPO main=$MH_MAIN_CHECKOUT wt=$MH_WORKTREE task=$MH_TASK dir=$MH_TASK_DIR"`,
		`pwd; echo to-stderr >&2; touch made-by-init`)
	if err := Run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"repo=origin main=" + f.main + " wt=" + f.worktree + " task=fix-foo dir=" + f.taskDir,
		"\n" + f.worktree + "\n",
		"to-stderr",
		"$ pwd; echo",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if _, err := os.Stat(filepath.Join(f.worktree, "made-by-init")); err != nil {
		t.Error("init didn't run in the worktree")
	}
	log := readLog(t, f)
	if !strings.Contains(log, "to-stderr") || !strings.HasSuffix(log, "== done\n") {
		t.Errorf("log:\n%s", log)
	}

	// A second run appends, and the first failing command stops the run.
	out.Reset()
	err := Run(context.Background(), f.spec(&out, "echo second", "exit 3", "echo never"))
	var ie *Error
	if !errors.As(err, &ie) || ie.Log != f.log || ie.Hint() != "cd "+f.worktree+" && mh repo init" {
		t.Fatalf("err = %#v", err)
	}
	if strings.Contains(out.String(), "never") {
		t.Error("ran a command after a failure")
	}
	log = readLog(t, f)
	if strings.Count(log, "== ") != 4 || !strings.Contains(log, "to-stderr") || !strings.Contains(log, "== failed: exit status 3") {
		t.Errorf("log:\n%s", log)
	}
}

func TestHook(t *testing.T) {
	f := setup(t)
	var out bytes.Buffer
	s := f.spec(&out)
	if err := os.WriteFile(s.Hook, []byte("#!/bin/sh\necho hook ran in $(pwd) for $MH_REPO\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "not executable; skipped") || strings.Contains(out.String(), "hook ran") {
		t.Errorf("non-executable hook: %s", out.String())
	}

	if err := os.Chmod(s.Hook, 0o755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "hook ran in "+f.worktree+" for origin") {
		t.Errorf("hook output: %s", out.String())
	}

	s.Commands = []string{"true"}
	if err := Run(context.Background(), s); err == nil || !strings.Contains(err.Error(), "keep one") {
		t.Errorf("both defined: %v", err)
	}
}

func TestNoSteps(t *testing.T) {
	f := setup(t)
	var out bytes.Buffer
	if err := Run(context.Background(), f.spec(&out)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "no init steps") || !strings.HasSuffix(readLog(t, f), "== done\n") {
		t.Errorf("output %q", out.String())
	}
}

func TestGuards(t *testing.T) {
	f := setup(t)
	var out bytes.Buffer

	s := f.spec(&out, "touch ran")
	s.Worktree = f.main
	if err := Run(context.Background(), s); err == nil || !strings.Contains(err.Error(), "main checkout") {
		t.Errorf("main checkout: %v", err)
	}

	other := testutil.Clone(t, testutil.Origin(t))
	s = f.spec(&out, "touch ran")
	s.MainCheckout = other
	if err := Run(context.Background(), s); err == nil || !strings.Contains(err.Error(), "not of origin's main checkout") {
		t.Errorf("other repo: %v", err)
	}

	s = f.spec(&out, "touch ran")
	s.Worktree = t.TempDir()
	if err := Run(context.Background(), s); err == nil || !strings.Contains(err.Error(), "not a git worktree") {
		t.Errorf("not a worktree: %v", err)
	}

	s = f.spec(&out, "touch ran")
	s.Log = ""
	if err := Run(context.Background(), s); err == nil {
		t.Error("ran without a log path")
	}

	// The worktree is the repo's, but git takes the other checkout for its top level.
	testutil.Git(t, f.main, "config", "extensions.worktreeConfig", "true")
	testutil.Git(t, f.worktree, "config", "--worktree", "core.worktree", other)
	if err := Run(context.Background(), f.spec(&out, "touch ran")); err == nil || !strings.Contains(err.Error(), "not of origin's main checkout") {
		t.Errorf("core.worktree in another repo: %v", err)
	}

	for _, dir := range []string{f.main, f.worktree, other} {
		if _, err := os.Stat(filepath.Join(dir, "ran")); err == nil {
			t.Errorf("init ran in %s despite a failed guard", dir)
		}
	}
	if _, err := os.Stat(f.log); err == nil {
		t.Error("a failed guard wrote a log")
	}
}

func TestGuardErrorsArentStepFailures(t *testing.T) {
	f := setup(t)
	s := f.spec(nil, "true")
	s.Worktree = f.main
	var ie *Error
	if err := Run(context.Background(), s); err == nil || errors.As(err, &ie) {
		t.Errorf("guard failure = %#v, want a plain error", err)
	}
}

func TestSymlinkedPaths(t *testing.T) {
	f := setup(t)
	mainLink := filepath.Join(f.root, "main-link")
	taskLink := filepath.Join(f.root, "task-link")
	for old, link := range map[string]string{f.main: mainLink, f.taskDir: taskLink} {
		if err := os.Symlink(old, link); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	s := f.spec(&out, "touch ran")
	s.MainCheckout = mainLink
	s.Worktree = filepath.Join(taskLink, "origin")
	if err := Run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.worktree, "ran")); err != nil {
		t.Error("init didn't run")
	}

	s.Worktree = mainLink
	if err := Run(context.Background(), s); err == nil || !strings.Contains(err.Error(), "main checkout") {
		t.Errorf("symlinked main checkout as worktree: %v", err)
	}
}

// A builder's process keeps its push block for the init steps that it runs. An mh in the
// session of a review passes on neither that nor the settings that turn off hooks.
func TestAgentSettings(t *testing.T) {
	f := setup(t)
	set := func(vars []string, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		for _, kv := range vars {
			name, value, _ := strings.Cut(kv, "=")
			t.Setenv(name, value)
		}
	}
	prints := func(want string) {
		t.Helper()
		var out bytes.Buffer
		if err := Run(context.Background(), f.spec(&out, `echo "url: $(git config url.blocked.insteadOf), count: ${GIT_CONFIG_COUNT-unset}"`)); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), want+"\n") {
			t.Errorf("output %q, want %q", &out, want)
		}
	}
	t.Setenv("MH_TASK_DIR", f.taskDir)
	set(gitx.AddPushBlock(os.Environ(), []gitx.ConfigEntry{{Key: "url.blocked.insteadOf", Value: "origin"}}))
	prints("url: origin, count: 2")
	set(gitx.AddNoHooks(os.Environ()))
	prints("url: , count: unset")
}
