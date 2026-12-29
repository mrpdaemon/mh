package testutil

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ProfileName is the default profile that Env gives the config.
const ProfileName = "test"

// profileRoles is also the order in the file.
var profileRoles = []string{"coordinator", "builder", "explorer", "reviewer"}

// baseProfile holds the default profile that Env writes, table -> key -> value,
// with the aliases that it uses.
func baseProfile() map[string]map[string]string {
	return map[string]map[string]string{
		"models":      {"strongest": "opus", "reviewer": ""},
		"coordinator": {"harness": "claude-code", "model": "strongest", "effort": "high"},
		"builder":     {"model": "strongest"},
		"explorer":    {"model": "strongest"},
		"reviewer":    {"harness": "agy", "model": "reviewer", "effort": "high"},
	}
}

// ProfileFile returns the config.d file with the test's default profile. mh reads
// it after config.toml, whose own roles.profile, [profiles.test] and aliases of
// the same names it hides, and before the config.d files that tests write.
func ProfileFile(e *Environment) string {
	return filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "00-test-profile.toml")
}

// SetProfile changes the test's default profile, on top of earlier calls. Each
// setting is <role>.<key>=<value>, or models.<alias>=<value> for an alias. A role
// that this moves to another harness loses its model, unless a setting gives one.
func SetProfile(t testing.TB, e *Environment, settings ...string) {
	t.Helper()
	if e.profile == nil {
		e.profile = baseProfile()
	}
	harness := func(role string) string {
		return cmp.Or(e.profile[role]["harness"], e.profile["coordinator"]["harness"])
	}
	before := map[string]string{}
	for _, role := range profileRoles {
		before[role] = harness(role)
	}
	given := map[string]bool{}
	for _, s := range settings {
		path, value, ok := strings.Cut(s, "=")
		table, key, dotted := strings.Cut(path, ".")
		if !ok || !dotted || e.profile[table] == nil {
			t.Fatalf("testutil.SetProfile: %q: want <role>.<key>=<value> or models.<alias>=<value>", s)
		}
		e.profile[table][key] = value
		given[path] = true
	}
	for _, role := range profileRoles {
		if harness(role) != before[role] && !given[role+".model"] {
			delete(e.profile[role], "model")
		}
	}
	writeProfile(t, e)
}

// NoProfile removes the test's default profile and its aliases, for a test that
// brings its own, or whose subject is a config without one.
func NoProfile(t testing.TB, e *Environment) {
	t.Helper()
	e.profile = nil
	if err := os.Remove(ProfileFile(e)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Dir(ProfileFile(e))) // unless it has other files
}

func writeProfile(t testing.TB, e *Environment) {
	t.Helper()
	var b strings.Builder
	table := func(header, name string) {
		fmt.Fprintf(&b, "\n[%s]\n", header)
		for _, key := range slices.Sorted(maps.Keys(e.profile[name])) {
			fmt.Fprintf(&b, "%s = %q\n", key, e.profile[name][key])
		}
	}
	fmt.Fprintf(&b, "[roles]\nprofile = %q\n", ProfileName)
	table("models", "models")
	for _, role := range profileRoles {
		table("profiles."+ProfileName+".roles."+role, role)
	}
	if err := os.MkdirAll(filepath.Dir(ProfileFile(e)), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, ProfileFile(e), b.String())
}
