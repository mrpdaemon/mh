// Package testutil holds hermetic test helpers. Tests must never touch the
// user's home, config, tmux server or git identity (design §14).
package testutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Fixed git identity used by every test.
const (
	GitName  = "mh test"
	GitEmail = "mh-test@example.com"
)

// gitConfig starts no maintenance after commits, fetches and pushes, which costs
// processes and can change a repo behind a test, and gives new repos no sample
// hooks, and so no hooks folder.
const gitConfig = `[init]
	defaultBranch = main
	templateDir =
[maintenance]
	auto = false
[gc]
	auto = 0
[receive]
	autogc = false
`

// Environment describes the temp directories Env set up.
type Environment struct {
	Root       string // parent of everything below
	Home       string
	ConfigHome string // XDG_CONFIG_HOME
	DataHome   string // XDG_DATA_HOME
	StateHome  string // XDG_STATE_HOME
	CacheHome  string // XDG_CACHE_HOME
	ConfigFile string // MH_CONFIG; exists and is empty
	GitConfig  string // GIT_CONFIG_GLOBAL

	profile map[string]map[string]string // what SetProfile has set; nil without a profile
}

// keepVar reports whether an inherited variable may reach tests. Other MH_*,
// GIT_*, Claude Code, Anthropic API, pi, fx and gh variables would leak the
// caller's session, overrides, GitHub token or real config into tests, and COLUMNS
// would leak the caller's terminal width into tests that assert on command output.
// DBUS_SESSION_BUS_ADDRESS and XDG_RUNTIME_DIR would let tests' tmux servers reach
// the user's systemd session.
func keepVar(name string) bool {
	switch {
	case strings.HasPrefix(name, "MH_TEST_"), name == "MH_E2E":
		return true
	case name == "COLUMNS", name == "DBUS_SESSION_BUS_ADDRESS", name == "XDG_RUNTIME_DIR", name == "GITHUB_TOKEN",
		strings.HasPrefix(name, "MH_"), strings.HasPrefix(name, "GH_"), strings.HasPrefix(name, "GIT_"),
		strings.HasPrefix(name, "CLAUDE"), strings.HasPrefix(name, "ANTHROPIC_"), strings.HasPrefix(name, "PI_"), strings.HasPrefix(name, "FX_"), strings.HasPrefix(name, "TMUX"):
		return false
	}
	return true
}

// Env points HOME, XDG dirs, git config and MH_CONFIG at a fresh temp tree for
// the duration of the test, and gives the config a default profile, which
// SetProfile changes and NoProfile removes. It uses t.Setenv, so tests calling it can't run in
// parallel. Commands that might pick up repo-local state, such as git, should
// run with their Dir inside Root.
func Env(t testing.TB) *Environment {
	t.Helper()
	// Resolve symlinks (macOS /var -> /private/var) so path comparisons are stable.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &Environment{
		Root:       root,
		Home:       filepath.Join(root, "home"),
		ConfigHome: filepath.Join(root, "home", ".config"),
		DataHome:   filepath.Join(root, "home", ".local", "share"),
		StateHome:  filepath.Join(root, "home", ".local", "state"),
		CacheHome:  filepath.Join(root, "home", ".cache"),
		GitConfig:  filepath.Join(root, "gitconfig"),
	}
	e.ConfigFile = filepath.Join(e.ConfigHome, "mh", "config.toml")
	for _, d := range []string{e.Home, e.DataHome, e.StateHome, e.CacheHome, filepath.Dir(e.ConfigFile)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, e.ConfigFile, "")
	SetProfile(t, e)
	writeFile(t, e.GitConfig, gitConfig)

	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); !keepVar(name) {
			Unsetenv(t, name)
		}
	}
	for k, v := range map[string]string{
		"HOME":                e.Home,
		"XDG_CONFIG_HOME":     e.ConfigHome,
		"XDG_DATA_HOME":       e.DataHome,
		"XDG_STATE_HOME":      e.StateHome,
		"XDG_CACHE_HOME":      e.CacheHome,
		"MH_CONFIG":           e.ConfigFile,
		"GIT_CONFIG_GLOBAL":   e.GitConfig,
		"GIT_CONFIG_NOSYSTEM": "1",
		// Stop repo discovery above the test's temp dirs, in case TMPDIR is in a checkout.
		"GIT_CEILING_DIRECTORIES": filepath.Dir(root),
		"GIT_AUTHOR_NAME":         GitName,
		"GIT_AUTHOR_EMAIL":        GitEmail,
		"GIT_COMMITTER_NAME":      GitName,
		"GIT_COMMITTER_EMAIL":     GitEmail,
		"GIT_TERMINAL_PROMPT":     "0",
		"GIT_EDITOR":              "true",
	} {
		t.Setenv(k, v)
	}
	traceGit(t)
	installGuards(t, filepath.Join(root, guardDir))
	return e
}

// gitTraceVar names a folder for counting git processes. AGENTS.md says how.
const gitTraceVar = "MH_TEST_GIT_TRACE"

// traceGit makes every git process, also one that git starts, write a file to the
// test binary's own subfolder of gitTraceVar's folder, if that's set.
func traceGit(t testing.TB) {
	t.Helper()
	dir := os.Getenv(gitTraceVar)
	if dir == "" {
		return
	}
	// git would ignore a relative path, with a warning on stderr.
	if !filepath.IsAbs(dir) {
		t.Fatalf("%s must be an absolute path, not %q", gitTraceVar, dir)
	}
	dir = filepath.Join(dir, filepath.Base(os.Args[0]))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_TRACE2_EVENT", dir)
}

// guardDir is the folder in Environment.Root that installGuards fills.
const guardDir = "guard-bin"

// installGuards puts scripts first on PATH that keep tests off the user's tmux
// server and away from real, paid agent CLIs and from GitHub. tmux ignores an
// unusable TMUX_TMPDIR and falls back to the default socket, so only a PATH guard
// works.
func installGuards(t testing.TB, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	tmux := "echo 'testutil: tmux needs a private socket from testutil.Tmux' >&2; exit 1\n"
	if real, err := exec.LookPath("tmux"); err == nil {
		// Only "-L mh-test-… [-u] <command>": any other flag, such as -S, could pick another server.
		real = "'" + strings.ReplaceAll(real, "'", `'\''`) + "'"
		tmux = `[ "$1" = -L ] && case "$2" in mh-test-*) cmd=$3; [ "$3" = -u ] && cmd=$4; case "$cmd" in -V | [!-]*) exec ` + real + ` "$@" ;; esac ;; esac` + "\n" + tmux
	}
	writeFile(t, filepath.Join(dir, "tmux"), "#!/bin/sh\n"+tmux)
	for _, name := range []string{"claude", "agy", "fx", "pi", "gh"} {
		writeFile(t, filepath.Join(dir, name), "#!/bin/sh\necho 'testutil: the real "+name+" is disabled in tests' >&2\nexit 1\n")
	}
	for _, name := range []string{"tmux", "claude", "agy", "fx", "pi", "gh"} {
		if err := os.Chmod(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// Unsetenv removes an environment variable for the duration of the test.
func Unsetenv(t testing.TB, key string) {
	t.Helper()
	t.Setenv(key, "") // registers restoration of the original value
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t testing.TB, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
