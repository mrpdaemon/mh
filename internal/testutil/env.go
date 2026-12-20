// Package testutil holds hermetic test helpers. Tests must never touch the
// user's home, config, tmux server or git identity (design §14).
package testutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Fixed git identity used by every test.
const (
	GitName  = "mh test"
	GitEmail = "mh-test@example.com"
)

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
}

// keepVar reports whether an inherited variable may reach tests. Other MH_*,
// GIT_* and Claude Code variables would leak the caller's session, overrides or
// real config into tests.
func keepVar(name string) bool {
	switch {
	case strings.HasPrefix(name, "MH_TEST_"), name == "MH_E2E":
		return true
	case strings.HasPrefix(name, "MH_"), strings.HasPrefix(name, "GIT_"),
		strings.HasPrefix(name, "CLAUDE"), strings.HasPrefix(name, "TMUX"):
		return false
	}
	return true
}

// Env points HOME, XDG dirs, git config and MH_CONFIG at a fresh temp tree for
// the duration of the test. It uses t.Setenv, so tests calling it can't run in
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
	writeFile(t, e.GitConfig, "[init]\n\tdefaultBranch = main\n")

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
	return e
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
