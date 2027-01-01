package config

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/xdg"
)

// ErrNotConfigFile is wrapped by errors about a path that isn't config.toml or
// a config.d/*.toml file.
var ErrNotConfigFile = errors.New("isn't a config file mh reads")

// SetResult is what Set did.
type SetResult struct {
	Value    Value // its source is the file
	Changed  bool  // false if the file already had the value
	Warnings []Warning
}

// Set sets one key in a config file, keeping the rest of the file's text. raw
// is read as in --set. An empty file means the last one that sets the key; for
// a key of a repo, else the last one that defines the repo; else config.toml.
// It refuses keys of a repo that no config file defines.
// The file is only written if the resulting config files are valid. They may lack a
// default profile only if they did before.
func Set(ctx context.Context, path []string, raw, file string) (SetResult, error) {
	value, err := newValue(path, raw)
	if err != nil {
		return SetResult{}, err
	}
	unchanged := func(err error) (SetResult, error) {
		return SetResult{}, fmt.Errorf("%w (nothing was changed)", err)
	}
	l, err := parse(Options{FilesOnly: true})
	if err != nil {
		return unchanged(err)
	}
	target, err := l.setTarget(path, file)
	if err != nil {
		return unchanged(err)
	}
	res := SetResult{Value: Value{Path: path, Value: value, Source: target}}
	key := res.Value.Key()

	text, err := readOptional(target)
	if err != nil {
		return unchanged(err)
	}
	want := map[string]any{}
	if _, err := toml.Decode(text, &want); err != nil {
		return unchanged(fmt.Errorf("%s: %w", target, err))
	}
	if old, ok := lookupKey(want, path); !ok || !reflect.DeepEqual(old, value) {
		byHand := l.byHand(target)
		text, err = setKey(text, path, res.Value.TOML())
		if errors.Is(err, errIsTable) { // only a model alias can be a table or a value
			return unchanged(fmt.Errorf("%s is a table in %s; set %s instead", key, target, KeyPath(append(slices.Clone(path), "id")...)))
		}
		if err != nil {
			return unchanged(fmt.Errorf("can't set %s in %s: %w; %s", key, target, err, byHand))
		}
		got := map[string]any{}
		_, err = toml.Decode(text, &got)
		if err != nil || !insertKey(want, path, value) || !reflect.DeepEqual(got, want) {
			return unchanged(fmt.Errorf("setting %s in %s didn't work as expected; %s", key, target, byHand))
		}
		candidate, err := Load(ctx, Options{
			Replace: map[string]string{target: text}, FilesOnly: true, AllowNoProfile: l.Config.Roles.Profile == "",
		})
		if CutShort(err) {
			return unchanged(fmt.Errorf("with %s = %s in %s, the config wasn't fully checked:\n%w", key, res.Value.TOML(), target, err))
		}
		if err != nil {
			return unchanged(fmt.Errorf("with %s = %s in %s, the config is invalid:\n%w\nTo change several keys at once, %s",
				key, res.Value.TOML(), target, err, byHand))
		}
		if err := writeConfigFile(target, text); err != nil {
			return SetResult{}, err
		}
		res.Changed, res.Warnings = true, candidate.Warnings
	}
	for _, kv := range envSets() {
		p, _, err := splitSet(kv)
		if err != nil {
			continue
		}
		if slices.Equal(p, path) {
			res.Warnings = append(res.Warnings, Warning{Key: key, Text: fmt.Sprintf("%s also sets %s and overrides %s", SourceEnv, key, target)})
			break
		}
		// The string form of a model alias replaces the table form, and the other way round.
		if path[0] == "models" && (hasPrefix(p, path) || len(p) > 1 && hasPrefix(path, p)) {
			res.Warnings = append(res.Warnings, Warning{Key: key, Text: fmt.Sprintf("%s sets %s, which overrides %s in %s", SourceEnv, KeyPath(p...), key, target)})
			break
		}
	}
	return res, nil
}

// byHand says how to change a config file that mh can't.
func (l *Loaded) byHand(file string) string {
	if file == l.ConfigFile {
		return "use mh config edit"
	}
	return "edit it by hand"
}

func writeConfigFile(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return fsx.WriteFileAtomic(path, []byte(text), 0o644)
}

// newValue reads raw as the value of a known key, as the TOML library decodes
// it from a file.
func newValue(path []string, raw string) (any, error) {
	if r := Renamed(path); r != nil {
		return nil, r
	}
	key := KeyPath(path...)
	t, known, err := schemaType(path)
	switch {
	case err != nil:
		return nil, fmt.Errorf("unknown key %s: %w", key, err)
	case !known:
		return nil, fmt.Errorf("unknown key %s", key)
	case isTable(t):
		return nil, fmt.Errorf("%s is a table; set its keys instead", key)
	}
	value, md, err := typedValue(path, t, strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	if u := md.Undecoded(); len(u) > 0 {
		return nil, fmt.Errorf("unknown key %s", KeyPath(u[0]...))
	}
	if value, err = parseValue(tomlValue(value)); err != nil {
		return nil, fmt.Errorf("%s: can't write %q as TOML: %w", key, raw, err)
	}
	return value, nil
}

// setTarget returns the file to set the key in. It refuses if no file defines the
// key's repo, or if a later file would override the key, which can only happen
// with an explicit file.
func (l *Loaded) setTarget(path []string, file string) (string, error) {
	var definedBy []string // for a repo's key, the files that define the repo
	if path[0] == "repos" {
		if definedBy = l.repoSources[path[1]]; len(definedBy) == 0 {
			return "", fmt.Errorf("no config file defines a repo named %q; register it with mh repo add", path[1])
		}
	}
	setBy := ""        // the last file that sets the key, or replaces a table it's in
	var setAs []string // what that file sets: the key or that table
	for _, ly := range l.files {
		if p := setPath(ly.data, path); p != nil && ly.source != SourceDefault {
			setBy, setAs = ly.source, p
		}
	}
	if file == "" {
		if setBy != "" {
			return setBy, nil
		}
		if n := len(definedBy); n > 0 {
			return definedBy[n-1], nil
		}
		return l.ConfigFile, nil
	}

	target, err := xdg.ExpandHome(file)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(l.configDir(), target)
	}
	target = filepath.Clean(target)
	if !l.reads(target) {
		return "", fmt.Errorf("%s %w; want %s or a .toml file in %s", target, ErrNotConfigFile, l.ConfigFile, filepath.Dir(l.ReposFile))
	}
	// config.toml comes first, then config.d in file-name order.
	if setBy != "" && setBy != l.ConfigFile && (target == l.ConfigFile || setBy > target) {
		if len(setAs) < len(path) {
			return "", fmt.Errorf("%s sets %s to a value that isn't a table, which would override %s in %s; change it there",
				setBy, KeyPath(setAs...), KeyPath(path...), target)
		}
		return "", fmt.Errorf("%s also sets %s and would override %s; set it there", setBy, KeyPath(path...), target)
	}
	return target, nil
}

// lookupKey finds the value at path in nested tables.
func lookupKey(m map[string]any, path []string) (any, bool) {
	for _, seg := range path[:len(path)-1] {
		m, _ = m[seg].(map[string]any)
	}
	v, ok := m[path[len(path)-1]]
	return v, ok
}

// setPath returns path if m sets it, or the part of path where m has something
// other than a table, such as a model alias that's a string, or nil.
func setPath(m map[string]any, path []string) []string {
	for i, seg := range path {
		v, ok := m[seg]
		if !ok {
			return nil
		}
		if m, ok = v.(map[string]any); !ok {
			return path[:i+1]
		}
	}
	return path
}

// insertKey sets the value at path, adding tables as needed. It returns false if
// something other than a table is in the way.
func insertKey(m map[string]any, path []string, value any) bool {
	for _, seg := range path[:len(path)-1] {
		if _, ok := m[seg]; !ok {
			m[seg] = map[string]any{}
		}
		next, ok := m[seg].(map[string]any)
		if !ok {
			return false
		}
		m = next
	}
	m[path[len(path)-1]] = value
	return true
}

// deleteKey removes what's at path, and then each table above it that's empty,
// also if there was nothing at path. It returns whether there was.
func deleteKey(m map[string]any, path []string) bool {
	if len(path) == 1 {
		_, ok := m[path[0]]
		delete(m, path[0])
		return ok
	}
	next, ok := m[path[0]].(map[string]any)
	if !ok {
		return false
	}
	removed := deleteKey(next, path[1:])
	if len(next) == 0 {
		delete(m, path[0])
	}
	return removed
}
