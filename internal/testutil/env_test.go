package testutil

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnv(t *testing.T) {
	t.Setenv("TMUX", "/tmp/tmux-1000/default,1,0")
	t.Setenv("MH_SET", "runner.kind=terminal")
	t.Setenv("MH_WORKTREE", "/somewhere")
	t.Setenv("GIT_DIR", "/somewhere/.git")
	t.Setenv("CLAUDE_CONFIG_DIR", "/somewhere/.claude")
	t.Setenv("PI_CODING_AGENT_DIR", "/somewhere/.pi")
	t.Setenv("FX_HOME", "/somewhere/.fx")
	t.Setenv("GH_TOKEN", "not-a-token")
	t.Setenv("GH_CONFIG_DIR", "/somewhere/gh")
	t.Setenv("GITHUB_TOKEN", "not-a-token")
	t.Setenv("MH_TEST_TMUX", "0")
	t.Setenv("COLUMNS", "80")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/tmp/bus")
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	e := Env(t)

	for k, want := range map[string]string{
		"HOME":                    e.Home,
		"XDG_CONFIG_HOME":         e.ConfigHome,
		"XDG_DATA_HOME":           e.DataHome,
		"MH_CONFIG":               e.ConfigFile,
		"GIT_CONFIG_GLOBAL":       e.GitConfig,
		"GIT_CEILING_DIRECTORIES": filepath.Dir(e.Root),
	} {
		if got := os.Getenv(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if got := os.Getenv("MH_TEST_TMUX"); got != "0" {
		t.Errorf("MH_TEST_TMUX = %q, want it kept", got)
	}
	for _, k := range []string{"TMUX", "MH_SET", "MH_WORKTREE", "GIT_DIR", "CLAUDE_CONFIG_DIR", "PI_CODING_AGENT_DIR", "FX_HOME", "GH_TOKEN", "GH_CONFIG_DIR", "GITHUB_TOKEN", "COLUMNS", "DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR"} {
		if v, ok := os.LookupEnv(k); ok {
			t.Errorf("%s still set to %q", k, v)
		}
	}
	if !strings.HasPrefix(e.Home, e.Root) {
		t.Errorf("home %q outside root %q", e.Home, e.Root)
	}
	if _, err := os.Stat(e.ConfigFile); err != nil {
		t.Errorf("config file: %v", err)
	}
}

func TestEnvGitIsolated(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	e := Env(t)
	for key, want := range map[string]string{
		"init.defaultBranch": "main",
		"maintenance.auto":   "false",
		"gc.auto":            "0",
		"receive.autogc":     "false",
		"user.name":          "",
	} {
		cmd := exec.Command("git", "config", "--get", key)
		cmd.Dir = e.Root
		out, _ := cmd.Output()
		if got := strings.TrimSpace(string(out)); got != want {
			t.Errorf("git config %s = %q, want %q", key, got, want)
		}
	}
	repo := filepath.Join(e.Root, "repo")
	Git(t, e.Root, "init", "--quiet", repo)
	if _, err := os.Stat(filepath.Join(repo, ".git", "hooks")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a new repo has a hooks folder: %v", err)
	}
	cmd := exec.Command("git", "var", "GIT_AUTHOR_IDENT")
	cmd.Dir = e.Root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git var: %v", err)
	}
	if !strings.HasPrefix(string(out), GitName+" <"+GitEmail+">") {
		t.Errorf("author ident %q", out)
	}
}

func TestEnvGitTrace(t *testing.T) {
	RequireGit(t)
	// run counts the files that three git processes leave in dir.
	run := func(t *testing.T, dir string) int {
		e := Env(t)
		Git(t, e.Root, "version")
		Git(t, e.Root, "-c", "alias.v=!git version", "v") // starts another git
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		return len(files)
	}
	t.Run("set", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "trace")
		t.Setenv(gitTraceVar, dir)
		if n := run(t, filepath.Join(dir, filepath.Base(os.Args[0]))); n != 3 {
			t.Errorf("%d files, want 3", n)
		}
	})
	t.Run("unset", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv(gitTraceVar, "")
		t.Setenv("GIT_TRACE2_EVENT", dir)
		if n := run(t, dir); n != 0 {
			t.Errorf("%d files, want none", n)
		}
	})
}

func TestGuards(t *testing.T) {
	Env(t)
	for _, argv := range [][]string{
		{"tmux", "ls"}, {"tmux", "-L", "other", "ls"}, {"tmux", "-L", "mh-test-x", "-S", "/tmp/elsewhere", "ls"},
		{"tmux", "-L", "mh-test-x"}, {"tmux", "-L", "mh-test-x", "-u"}, {"tmux", "-u", "ls"}, {"tmux", "-L", "other", "-u", "ls"},
		{"tmux", "-L", "mh-test-x", "-u", "-L", "other", "ls"}, {"tmux", "-L", "mh-test-x", "-u", "-S", "/tmp/elsewhere", "ls"},
		{"tmux", "-L", "mh-test-x", "-uS/tmp/elsewhere", "ls"}, {"tmux", "-L", "mh-test-x", "-u", "-u", "-Lother", "ls"},
		{"claude", "--version"}, {"agy", "--version"}, {"fx", "ask", "hi"}, {"pi", "--version"}, {"gh", "--version"},
	} {
		out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
		if err == nil || !strings.Contains(string(out), "testutil:") {
			t.Errorf("%v wasn't refused: %v, %q", argv, err, out)
		}
	}
}

func TestGuardPassesTestSocket(t *testing.T) {
	Env(t)
	Tmux(t)
	for _, args := range [][]string{{"-L", "mh-test-x", "-V"}, {"-L", "mh-test-x", "-u", "-V"}} {
		out, err := exec.Command("tmux", args...).Output()
		if err != nil || !strings.HasPrefix(string(out), "tmux ") {
			t.Errorf("tmux %v through the guard: %v, %q", args, err, out)
		}
	}
}
