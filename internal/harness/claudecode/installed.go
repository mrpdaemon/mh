package claudecode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/task"
)

// PluginCurrent reports whether dir exists, and whether it holds exactly the
// plugin that this version of mh generates. It ignores hidden files and folders
// at the top level that aren't the plugin's, without reading them, since Claude
// Code keeps its own there in an installed copy, such as .orphaned_at. dir may
// be a symlink.
func PluginCurrent(dir, version string) (exists, current bool, err error) {
	want, err := Files(version)
	if err != nil {
		return false, false, err
	}
	fi, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	} else if err != nil {
		return false, false, err
	}
	if !fi.IsDir() {
		return true, false, nil
	}
	// The walk doesn't follow a symlink, not even for its root.
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return true, false, err
	}
	ours := map[string]bool{".": true}
	for rel := range want {
		first, _, _ := strings.Cut(rel, string(filepath.Separator))
		ours[first] = true
	}
	have, err := readTree(dir, func(rel string) bool {
		topLevel := !strings.ContainsRune(rel, filepath.Separator)
		return topLevel && strings.HasPrefix(rel, ".") && !ours[rel]
	})
	if err != nil {
		return true, false, err
	}
	return true, maps.EqualFunc(have, want, bytes.Equal), nil
}

// configDir is Claude Code's folder for the user's settings and data.
func configDir() (string, error) {
	projects, err := task.ClaudeProjectsDir()
	return filepath.Dir(projects), err
}

// GlobalPlugin returns the folder and version of the plugin that `mh install
// claude-code --global` installed for the user, as Claude Code recorded them.
// found is false if it isn't installed; installs for a single project don't
// count. An error means that mh can't tell, for example because the record has
// an unknown format. The folder may be gone.
func GlobalPlugin() (path, version string, found bool, err error) {
	dir := os.Getenv("CLAUDE_CODE_PLUGIN_CACHE_DIR") // despite its name, the plugins folder
	if dir == "" {
		config, err := configDir()
		if err != nil {
			return "", "", false, err
		}
		dir = filepath.Join(config, "plugins")
	}
	file := filepath.Join(dir, "installed_plugins.json")
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", "", false, nil
	} else if err != nil {
		return "", "", false, err
	}
	var installed struct {
		Version int
		Plugins map[string]json.RawMessage
	}
	if err := json.Unmarshal(b, &installed); err != nil {
		return "", "", false, fmt.Errorf("%s: %w", file, err)
	}
	if installed.Version != 2 || installed.Plugins == nil {
		return "", "", false, fmt.Errorf("%s has a format that mh doesn't know (version %d)", file, installed.Version)
	}
	id := PluginName + "@" + MarketplaceName
	entry, ok := installed.Plugins[id]
	if !ok {
		return "", "", false, nil
	}
	var installs []struct{ Scope, InstallPath, Version string }
	if err := json.Unmarshal(entry, &installs); err != nil {
		return "", "", false, fmt.Errorf("%s: %s: %w", file, id, err)
	}
	for _, in := range installs {
		if in.Scope != "user" {
			continue
		}
		if !filepath.IsAbs(in.InstallPath) {
			return "", "", false, fmt.Errorf("%s: %s has no absolute installPath", file, id)
		}
		return in.InstallPath, in.Version, true, nil
	}
	return "", "", false, nil
}

// hookSettings are the keys of one settings file that can turn mh's hooks off.
// nil means not set.
type hookSettings struct {
	path                            string
	disableAll, managedOnly, inline *bool
}

// HooksOff returns each Claude Code setting that turns mh's hooks off in at
// least one of the task folders, with the file that sets it, as a phrase for a
// message. Without task folders, it looks at what applies everywhere. The value
// that counts is the one from the highest file that sets the key: managed
// settings, the task's settings.local.json and settings.json, then the user's
// settings.json.
//
// managedDir holds the managed settings files; "" means the system's folder.
// Policies from a server or MDM, and claude's --settings flag, aren't seen. A
// missing file is normal. One that can't be read or parsed is an error that
// names it, and the result is still valid for the other files.
func HooksOff(managedDir string, taskDirs []string) ([]string, error) {
	if managedDir == "" {
		managedDir = systemManagedDir(runtime.GOOS)
	}
	var errs []error
	read := func(paths ...string) []hookSettings {
		var files []hookSettings
		for _, p := range paths {
			s, err := readHookSettings(p)
			if err != nil {
				errs = append(errs, err)
			}
			files = append(files, s)
		}
		return files
	}

	paths, err := managedFiles(managedDir)
	if err != nil {
		errs = append(errs, err)
	}
	managed := read(paths...)
	var user []hookSettings
	if dir, err := configDir(); err != nil {
		errs = append(errs, err)
	} else {
		user = read(filepath.Join(dir, "settings.json"))
	}

	var off []string
	// check looks for a key that has the value bad in the first of files that sets it.
	check := func(files []hookSettings, name string, bad bool, key func(hookSettings) *bool) {
		i := slices.IndexFunc(files, func(s hookSettings) bool { return key(s) != nil })
		if i < 0 || *key(files[i]) != bad {
			return
		}
		if text := fmt.Sprintf("%s is %v in %s", name, bad, files[i].path); !slices.Contains(off, text) {
			off = append(off, text)
		}
	}
	check(managed, "allowManagedHooksOnly", true, func(s hookSettings) *bool { return s.managedOnly })
	checkAll := func(folder []hookSettings) {
		files := slices.Concat(managed, folder, user)
		check(files, "disableAllHooks", true, func(s hookSettings) *bool { return s.disableAll })
		check(files, `enabledPlugins["`+inlinePlugin+`"]`, false, func(s hookSettings) *bool { return s.inline })
	}
	if len(taskDirs) == 0 {
		checkAll(nil)
	}
	for _, dir := range taskDirs {
		dir = filepath.Join(dir, ".claude")
		checkAll(read(filepath.Join(dir, "settings.local.json"), filepath.Join(dir, "settings.json")))
	}
	return off, errors.Join(errs...)
}

// inlinePlugin is Claude Code's ID for the plugin that mh passes with --plugin-dir.
const inlinePlugin = PluginName + "@inline"

func systemManagedDir(goos string) string {
	if goos == "darwin" {
		return "/Library/Application Support/ClaudeCode"
	}
	return "/etc/claude-code"
}

// managedFiles returns the managed settings files, the highest first: Claude
// Code merges managed-settings.json, then the drop-ins by name, and the last wins.
func managedFiles(dir string) ([]string, error) {
	files := []string{filepath.Join(dir, "managed-settings.json")}
	dropIns := filepath.Join(dir, "managed-settings.d")
	entries, err := os.ReadDir(dropIns) // sorted
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	for _, e := range entries {
		if n := e.Name(); !e.IsDir() && filepath.Ext(n) == ".json" && !strings.HasPrefix(n, ".") {
			files = append(files, filepath.Join(dropIns, n))
		}
	}
	slices.Reverse(files)
	return files, err
}

// readHookSettings reads one settings file. A missing or empty one sets nothing.
func readHookSettings(path string) (hookSettings, error) {
	s := hookSettings{path: path}
	var errs []error
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(bytes.TrimSpace(b)) == 0 {
		return s, nil
	} else if err != nil {
		return s, err
	}
	// Maps, since a struct's keys would match in any case.
	var keys, plugins map[string]json.RawMessage
	if err := json.Unmarshal(b, &keys); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	if raw, ok := keys["enabledPlugins"]; ok {
		if err := json.Unmarshal(raw, &plugins); err != nil {
			errs = append(errs, fmt.Errorf("%s: enabledPlugins: %w", path, err))
		}
	}
	flag := func(raw json.RawMessage, name string) *bool {
		if raw == nil {
			return nil
		}
		var v *bool // stays nil for null, which sets nothing
		if err := json.Unmarshal(raw, &v); err != nil {
			errs = append(errs, fmt.Errorf("%s: %s: %w", path, name, err))
			return nil
		}
		return v
	}
	s.disableAll = flag(keys["disableAllHooks"], "disableAllHooks")
	s.managedOnly = flag(keys["allowManagedHooksOnly"], "allowManagedHooksOnly")
	s.inline = flag(plugins[inlinePlugin], inlinePlugin)
	return s, errors.Join(errs...)
}
