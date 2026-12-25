package claudecode

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestPluginCurrent(t *testing.T) {
	e := testutil.Env(t)
	dir := filepath.Join(e.Root, "plugin")
	check := func(name, version string, wantExists, wantCurrent bool) {
		t.Helper()
		before := testutil.Tree(t, e.Root)
		if exists, current, err := PluginCurrent(dir, version); err != nil || exists != wantExists || current != wantCurrent {
			t.Errorf("%s: exists %v, current %v, %v; want %v, %v", name, exists, current, err, wantExists, wantCurrent)
		}
		if !maps.Equal(before, testutil.Tree(t, e.Root)) {
			t.Errorf("%s: something was written", name)
		}
	}
	generate := func() {
		t.Helper()
		if _, err := EnsurePlugin(dir, "1.2.3"); err != nil {
			t.Fatal(err)
		}
	}
	check("missing", "1.2.3", false, false)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	check("empty", "1.2.3", true, false)
	generate()
	check("generated", "1.2.3", true, true)
	check("another version", "1.2.4", true, false)

	writeTo(t, filepath.Join(dir, ".orphaned_at"), "1")
	writeTo(t, filepath.Join(dir, ".in_use", "123"), "")
	check("with Claude Code's own files", "1.2.3", true, true)
	// They aren't read, so one that can't be is no problem.
	for _, rel := range []string{".broken", filepath.Join(".in_use", "broken")} {
		if err := os.Symlink("gone", filepath.Join(dir, rel)); err != nil {
			t.Fatal(err)
		}
	}
	check("with unreadable files of Claude Code's", "1.2.3", true, true)

	plugin := dir
	dir = filepath.Join(e.Root, "link")
	if err := os.Symlink(plugin, dir); err != nil {
		t.Fatal(err)
	}
	check("a symlink", "1.2.3", true, true)
	check("a symlink, another version", "1.2.4", true, false)
	dir = filepath.Join(e.Root, "broken")
	if err := os.Symlink("gone", dir); err != nil {
		t.Fatal(err)
	}
	check("a broken symlink", "1.2.3", false, false)
	dir = filepath.Join(plugin, ".orphaned_at")
	check("a file", "1.2.3", true, false)
	dir = plugin

	files, err := Files("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	for rel := range files {
		writeTo(t, filepath.Join(dir, rel), "changed")
		check("changed "+rel, "1.2.3", true, false)
		generate()
		if err := os.Remove(filepath.Join(dir, rel)); err != nil {
			t.Fatal(err)
		}
		check("deleted "+rel, "1.2.3", true, false)
		generate()
	}
	for _, rel := range []string{"extra.md", filepath.Join("commands", ".hidden"), filepath.Join(".claude-plugin", "extra.json")} {
		writeTo(t, filepath.Join(dir, rel), "x")
		check("with "+rel, "1.2.3", true, false)
		generate()
	}

	if err := os.Symlink("gone", filepath.Join(dir, "commands", "broken")); err != nil {
		t.Fatal(err)
	}
	if exists, current, err := PluginCurrent(dir, "1.2.3"); err == nil || !exists || current {
		t.Errorf("unreadable: exists %v, current %v, %v", exists, current, err)
	}
}

func TestGlobalPlugin(t *testing.T) {
	const install = `{"scope": "user", "installPath": "/plugins/mh", "version": "1.2.3", "installedAt": "2026-01-01T00:00:00Z"}`
	const inProject = `{"scope": "project", "projectPath": "/code/app", "installPath": "/plugins/other", "version": "1.0.0"}`
	for _, tt := range []struct {
		name, content string // "" for no file
		found         bool
		err           string
	}{
		{"no file", "", false, ""},
		{"installed", `{"version": 2, "plugins": {"mh@mh": [` + install + `]}}`, true, ""},
		{"also in a project", `{"version": 2, "plugins": {"mh@mh": [` + inProject + `, ` + install + `]}}`, true, ""},
		{"only in a project", `{"version": 2, "plugins": {"mh@mh": [` + inProject + `]}}`, false, ""},
		{"others only", `{"version": 2, "plugins": {"x@mh": 3, "mh@other": [` + install + `]}}`, false, ""},
		{"none", `{"version": 2, "plugins": {}}`, false, ""},
		{"not JSON", `{`, false, "unexpected end"},
		{"an older format", `{"version": 1, "plugins": {"mh@mh": ` + install + `}}`, false, "(version 1)"},
		{"a newer format", `{"version": 3, "plugins": {"mh@mh": [` + install + `]}}`, false, "(version 3)"},
		{"no plugins", `{"version": 2}`, false, "format that mh doesn't know"},
		{"not a list", `{"version": 2, "plugins": {"mh@mh": ` + install + `}}`, false, "mh@mh: "},
		{"no path", `{"version": 2, "plugins": {"mh@mh": [{"scope": "user", "version": "1.2.3"}]}}`, false, "installPath"},
	} {
		e := testutil.Env(t)
		file := filepath.Join(e.Home, ".claude", "plugins", "installed_plugins.json")
		if tt.content != "" {
			writeTo(t, file, tt.content)
		}
		path, version, found, err := GlobalPlugin()
		wantPath, wantVersion := "", ""
		if tt.found {
			wantPath, wantVersion = "/plugins/mh", "1.2.3"
		}
		if path != wantPath || version != wantVersion || found != tt.found {
			t.Errorf("%s: %q, %q, %v", tt.name, path, version, found)
		}
		if tt.err == "" && err != nil || tt.err != "" && (err == nil || !strings.Contains(err.Error(), tt.err) || !strings.Contains(err.Error(), file)) {
			t.Errorf("%s: error %v, want %q and the file", tt.name, err, tt.err)
		}
	}

	e := testutil.Env(t)
	put := func(dir, version string) {
		t.Helper()
		writeTo(t, filepath.Join(dir, "installed_plugins.json"),
			`{"version": 2, "plugins": {"mh@mh": [{"scope": "user", "installPath": "/p", "version": "`+version+`"}]}}`)
	}
	config, cache := filepath.Join(e.Root, "claude"), filepath.Join(e.Root, "cache")
	put(filepath.Join(e.Home, ".claude", "plugins"), "home")
	put(filepath.Join(config, "plugins"), "config")
	put(cache, "cache")
	for _, tt := range []struct{ key, value, want string }{
		{"", "", "home"}, {"CLAUDE_CONFIG_DIR", config, "config"}, {"CLAUDE_CODE_PLUGIN_CACHE_DIR", cache, "cache"},
	} {
		if tt.key != "" {
			t.Setenv(tt.key, tt.value)
		}
		if _, version, _, err := GlobalPlugin(); err != nil || version != tt.want {
			t.Errorf("%s: found %q, %v; want %q", tt.key, version, err, tt.want)
		}
	}
}

func TestHooksOff(t *testing.T) {
	const (
		managed = "managed/managed-settings.json"
		dropIns = "managed/managed-settings.d/"
		user    = "home/.claude/settings.json"
		shared1 = "tasks/t1/.claude/settings.json"
		local1  = "tasks/t1/.claude/settings.local.json"
		shared2 = "tasks/t2/.claude/settings.json"

		off, on     = `{"disableAllHooks": true}`, `{"disableAllHooks": false}`
		all         = "disableAllHooks is true in "
		managedOnly = "allowManagedHooksOnly is true in "
		plugin      = `enabledPlugins["mh@inline"] is false in `
		pluginOff   = `{"enabledPlugins": {"mh@inline": false, "x@y": ["1.0"]}}`
		pluginOn    = `{"enabledPlugins": {"mh@inline": true}}`
	)
	both := []string{"t1", "t2"}
	for _, tt := range []struct {
		name  string
		files map[string]string
		tasks []string
		want  []string // each ends with the file
	}{
		{"no files", nil, both, nil},
		{"nothing relevant", map[string]string{user: `{"model": "opus", "disableallhooks": true}`, shared1: `{"permissions": {}}`, managed: " \n"}, both, nil},
		{"the user's, reported once", map[string]string{user: off}, both, []string{all + user}},
		{"the user's, without tasks", map[string]string{user: off}, nil, []string{all + user}},
		{"one task's", map[string]string{shared1: off}, both, []string{all + shared1}},
		{"one task's, not asked for", map[string]string{shared1: off}, []string{"t2"}, nil},
		{"one per task", map[string]string{local1: off, shared2: off}, both, []string{all + local1, all + shared2}},
		{"local over shared", map[string]string{local1: on, shared1: off}, both, nil},
		{"shared over the user's", map[string]string{shared1: on, user: off}, []string{"t1"}, nil},
		{"only in one task over the user's", map[string]string{shared1: on, user: off}, both, []string{all + user}},
		{"null sets nothing", map[string]string{local1: `{"disableAllHooks": null}`, shared1: off}, both, []string{all + shared1}},
		{"managed over all", map[string]string{managed: on, local1: off, shared2: off, user: off}, both, nil},
		{"managed", map[string]string{managed: off, local1: on, user: on}, both, []string{all + managed}},
		{"the last drop-in wins", map[string]string{managed: off, dropIns + "10-a.json": on, dropIns + "20-b.json": off}, both, []string{all + dropIns + "20-b.json"}},
		{"a drop-in over the main file", map[string]string{managed: off, dropIns + "10-a.json": on}, both, nil},
		{"ignored drop-ins", map[string]string{dropIns + ".x.json": off, dropIns + "x.txt": off, dropIns + "x.json/y": off}, both, nil},
		{"managed hooks only", map[string]string{managed: `{"allowManagedHooksOnly": true}`}, both, []string{managedOnly + managed}},
		{"managed hooks only, undone", map[string]string{managed: `{"allowManagedHooksOnly": true}`, dropIns + "a.json": `{"allowManagedHooksOnly": false}`}, both, nil},
		{"managed hooks only, outside managed settings", map[string]string{user: `{"allowManagedHooksOnly": true}`, shared1: `{"allowManagedHooksOnly": true}`}, both, nil},
		{"the plugin", map[string]string{user: pluginOff}, both, []string{plugin + user}},
		{"the plugin, turned on again", map[string]string{user: pluginOff, shared1: pluginOn}, []string{"t1"}, nil},
		{"the plugin in one task", map[string]string{user: pluginOn, local1: pluginOff}, both, []string{plugin + local1}},
		{"another plugin", map[string]string{user: `{"enabledPlugins": {"mh@mh": false}}`}, both, nil},
		{"everything", map[string]string{managed: `{"allowManagedHooksOnly": true}`, user: `{"disableAllHooks": true, "enabledPlugins": {"mh@inline": false}}`}, nil,
			[]string{managedOnly + managed, all + user, plugin + user}},
	} {
		e := testutil.Env(t)
		got, err := HooksOff(filepath.Join(e.Root, "managed"), hookFiles(t, e, tt.files, tt.tasks))
		if err != nil || !slices.Equal(relativeTo(e.Root, got), tt.want) {
			t.Errorf("%s: %q, %v\nwant %q", tt.name, got, err, tt.want)
		}
	}

	// A broken file hides neither the others nor its own valid keys.
	for _, tt := range []struct{ name, file, content string }{
		{"not JSON", shared1, `{"disableAllHooks": true`},
		{"not an object", managed, `[]`},
		{"a drop-in", dropIns + "a.json", `x`},
		{"a string for a Boolean", local1, `{"disableAllHooks": "true"}`},
		{"a string for the plugin", local1, `{"enabledPlugins": {"mh@inline": "false"}}`},
		{"a list of plugins", local1, `{"enabledPlugins": ["mh@inline"]}`},
		{"a folder", shared1 + "/x", ``},
	} {
		e := testutil.Env(t)
		dirs := hookFiles(t, e, map[string]string{user: off, tt.file: tt.content}, both)
		got, err := HooksOff(filepath.Join(e.Root, "managed"), dirs)
		file := filepath.Join(e.Root, strings.TrimSuffix(tt.file, "/x"))
		if err == nil || strings.Count(err.Error(), file) != 1 || !slices.Equal(relativeTo(e.Root, got), []string{all + user}) {
			t.Errorf("%s: %q, %v; want an error that names %s", tt.name, got, err, file)
		}
	}

	e := testutil.Env(t)
	writeTo(t, filepath.Join(e.Root, "moved", "settings.json"), off)
	writeTo(t, filepath.Join(e.Root, user), pluginOff)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(e.Root, "moved"))
	before := testutil.Tree(t, e.Root)
	got, err := HooksOff(filepath.Join(e.Root, "managed"), nil)
	if want := []string{all + "moved/settings.json"}; err != nil || !slices.Equal(relativeTo(e.Root, got), want) {
		t.Errorf("with CLAUDE_CONFIG_DIR: %q, %v; want %q", got, err, want)
	}
	if !maps.Equal(before, testutil.Tree(t, e.Root)) {
		t.Error("something was written")
	}
}

func TestSystemManagedDir(t *testing.T) {
	for goos, want := range map[string]string{"linux": "/etc/claude-code", "darwin": "/Library/Application Support/ClaudeCode"} {
		if got := systemManagedDir(goos); got != want {
			t.Errorf("%s: %q, want %q", goos, got, want)
		}
	}
}

// hookFiles writes files, by path relative to the test's root, and returns the task folders.
func hookFiles(t *testing.T, e *testutil.Environment, files map[string]string, tasks []string) []string {
	t.Helper()
	for rel, content := range files {
		writeTo(t, filepath.Join(e.Root, rel), content)
	}
	var dirs []string
	for _, name := range tasks {
		dirs = append(dirs, filepath.Join(e.Root, "tasks", name))
	}
	return dirs
}

func relativeTo(root string, texts []string) []string {
	var rel []string
	for _, s := range texts {
		rel = append(rel, strings.Replace(s, root+string(filepath.Separator), "", 1))
	}
	return rel
}
