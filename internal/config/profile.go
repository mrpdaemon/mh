package config

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// ProfileEdit is one change to a profile in the config files.
type ProfileEdit struct {
	Name   string
	Create bool          // the profile must not exist yet; else it must
	Remove bool          // remove the profile; Unset and Set don't count
	Unset  RoleOverrides // keys to remove, also unknown ones; a role with no keys means all of it
	Set    RoleOverrides // keys to set, after Unset
}

// ProfileResult is what EditProfile did.
type ProfileResult struct {
	Files    []string      // the files it wrote, in the order mh reads them; none if nothing changed
	Skipped  []string      // <role>.<key> or <role> of Unset that the profile didn't set
	Roles    RoleOverrides // the profile's own keys afterwards
	Default  bool          // it's the config files' default profile
	Warnings []Warning
}

// EditProfile creates, changes or removes a profile in the config files, keeping
// the rest of their text. A key is set in the last file that sets it; else in the
// last one that has the role in this profile; else in the last one that defines
// the profile; else in config.toml. What's removed is removed from every file. A
// profile that loses its last role stays, without roles.
// Files are only written if the resulting config files are valid.
func EditProfile(ctx context.Context, e ProfileEdit) (ProfileResult, error) {
	unchanged := func(err error) (ProfileResult, error) {
		return ProfileResult{}, fmt.Errorf("%w (nothing was changed)", err)
	}
	l, err := parse(Options{FilesOnly: true})
	if err != nil {
		return unchanged(err)
	}
	if err := l.checkProfileEdit(e); err != nil {
		return unchanged(err)
	}

	texts := map[string]string{}
	var files []string
	defining := l.ProfileFiles(e.Name) // those that still do
	edits := l.profileFileEdits(e)
	for i, fe := range edits {
		old, err := readOptional(fe.file)
		if err != nil {
			return unchanged(err)
		}
		text, defined, err := fe.apply(old, false)
		if err == nil && !defined {
			defining = slices.DeleteFunc(defining, func(f string) bool { return f == fe.file })
			if i == len(edits)-1 && len(defining) == 0 && !e.Remove {
				text, _, err = fe.apply(old, true)
			}
		}
		if err != nil {
			return unchanged(fmt.Errorf("%w; %s", err, l.byHand(fe.file)))
		}
		if text != old {
			texts[fe.file] = text
			files = append(files, fe.file)
		}
	}

	after := l
	res := ProfileResult{Files: files, Default: l.Config.Roles.Profile == e.Name}
	if !e.Remove {
		res.Skipped = l.notSet(e)
	}
	if len(files) > 0 {
		if after, err = Load(ctx, Options{Replace: texts, FilesOnly: true}); err != nil {
			return ProfileResult{}, fmt.Errorf("with this change, the config is invalid (nothing was changed):\n%w", err)
		}
		res.Warnings = after.Warnings
	}
	if p := after.Config.Profiles[e.Name]; p != nil {
		res.Roles = p.Roles
	}
	for i, f := range files {
		if err := writeConfigFile(f, texts[f]); err != nil {
			if i == 0 {
				return unchanged(err)
			}
			return ProfileResult{}, fmt.Errorf("%w (already changed: %s)", err, strings.Join(files[:i], ", "))
		}
	}
	res.Warnings = append(res.Warnings, envProfileWarnings(e.Name)...)
	return res, nil
}

func (l *Loaded) checkProfileEdit(e ProfileEdit) error {
	if err := e.Set.Check(); err != nil && !e.Remove {
		return err
	}
	files := l.ProfileFiles(e.Name)
	switch {
	case e.Create && !bareKey.MatchString(e.Name):
		return fmt.Errorf("invalid profile name %q; use letters, digits, '-' and '_'", e.Name)
	case e.Create && len(files) > 0:
		return fmt.Errorf("profile %q already exists, in %s; change it with mh profile set", e.Name, strings.Join(files, ", "))
	case !e.Create && len(files) == 0:
		return l.Config.UnknownProfile(e.Name)
	case e.Remove && l.Config.Roles.Profile == e.Name:
		return fmt.Errorf("%s is the default profile; make another one the default first, with mh profile default <name>", e.Name)
	}
	return nil
}

// withOthers returns known, and then the other keys of m.
func withOthers[V any](known []string, m map[string]V) []string {
	others := slices.DeleteFunc(sortedKeys(m), func(k string) bool { return slices.Contains(known, k) })
	return slices.Concat(known, others)
}

// keys returns the keys that r has for a role, in display order.
func (r RoleOverrides) keys(role string) []string {
	var keys []string
	for _, key := range withOthers(overridable[role], r[role]) {
		if _, ok := r[role][key]; ok {
			keys = append(keys, key)
		}
	}
	return keys
}

// notSet lists what e unsets that the profile doesn't have.
func (l *Loaded) notSet(e ProfileEdit) []string {
	var missing []string
	for _, role := range withOthers(RoleNames, e.Unset) {
		keys, ok := e.Unset[role]
		if !ok {
			continue
		}
		path := profilePath(e.Name, role)
		if v, _ := lookup(l.files, path...); v == nil && len(keys) == 0 {
			missing = append(missing, KeyPath(role))
		}
		for _, key := range e.Unset.keys(role) {
			if v, _ := lookup(l.files, append(path, key)...); v == nil {
				missing = append(missing, KeyPath(role, key))
			}
		}
	}
	return missing
}

// profilePath returns the path of a profile's roles, or of what's below them.
func profilePath(name string, below ...string) []string {
	return slices.Concat([]string{"profiles", name, "roles"}, below)
}

// profileKeyFile returns the file to set a key of a profile in. mh merges the
// files in order, so no later one can override the key.
func (l *Loaded) profileKeyFile(name, role, key string) string {
	for _, path := range [][]string{profilePath(name, role, key), profilePath(name, role), {"profiles", name}} {
		if v, file := lookup(l.files, path...); v != nil {
			return file
		}
	}
	return l.ConfigFile
}

// profileFileEdit is the part of a ProfileEdit for one file.
type profileFileEdit struct {
	name, file string
	set        RoleOverrides
	unset      [][]string // the profile, or roles and keys that aren't in set
}

// profileFileEdits returns the edits for the files that e changes, in the order
// mh reads them.
func (l *Loaded) profileFileEdits(e ProfileEdit) []profileFileEdit {
	layers := slices.DeleteFunc(slices.Clone(l.files), func(ly layer) bool { return ly.source == SourceDefault })
	if len(layers) == 0 || layers[0].source != l.ConfigFile {
		layers = slices.Insert(layers, 0, layer{source: l.ConfigFile}) // it doesn't exist yet
	}
	var edits []profileFileEdit
	for _, ly := range layers {
		fe := profileFileEdit{name: e.Name, file: ly.source, set: RoleOverrides{}}
		if e.Remove {
			if slices.Contains(l.ProfileFiles(e.Name), ly.source) {
				fe.unset = [][]string{{"profiles", e.Name}}
			}
		} else {
			for _, role := range withOthers(RoleNames, e.Unset) {
				fe.planRole(l, ly, e, role)
			}
		}
		if len(fe.set) > 0 || len(fe.unset) > 0 || e.Create && ly.source == l.ConfigFile {
			edits = append(edits, fe)
		}
	}
	return edits
}

// planRole adds what e changes for a role in the file of ly.
func (fe *profileFileEdit) planRole(l *Loaded, ly layer, e ProfileEdit, role string) {
	path := profilePath(e.Name, role)
	v, _ := lookup([]layer{ly}, path...)
	current, has := v.(map[string]any)
	var here []string // the keys to set that belong in this file
	for _, key := range e.Set.keys(role) {
		if l.profileKeyFile(e.Name, role, key) != fe.file {
			continue
		}
		here = append(here, key)
		if value := e.Set[role][key]; current[key] != value {
			fe.set.Set(role, key, value)
		}
	}
	unset, ok := e.Unset[role]
	if !ok || !has {
		return
	}
	if len(unset) == 0 && len(here) == 0 {
		fe.unset = append(fe.unset, path)
		return
	}
	for _, key := range sortedKeys(current) {
		_, named := unset[key]
		if (named || len(unset) == 0) && !slices.Contains(here, key) {
			fe.unset = append(fe.unset, append(slices.Clone(path), key))
		}
	}
}

// apply changes the text of the file, and checks that the result decodes to what
// was meant. With keep, the profile stays defined there also without roles.
// defined is whether it is afterwards.
func (fe profileFileEdit) apply(text string, keep bool) (out string, defined bool, err error) {
	want := map[string]any{}
	if _, err := toml.Decode(text, &want); err != nil {
		return "", false, fmt.Errorf("%s: %w", fe.file, err)
	}
	out, err = fe.edit(text, want, keep)
	if err != nil {
		return "", false, fmt.Errorf("can't change profile %s in %s: %w", fe.name, fe.file, err)
	}
	got := map[string]any{}
	_, err = toml.Decode(out, &got)
	_, defined = lookupKey(got, []string{"profiles", fe.name})

	ok := err == nil && (defined || !keep)
	for role, keys := range fe.set {
		for key, value := range keys {
			ok = insertKey(want, profilePath(fe.name, role, key), value) && ok
		}
	}
	// This also drops the empty tables that an edit can leave above the path.
	for _, path := range fe.unset {
		deleteKey(want, path)
		ok = !deleteKey(got, path) && ok
	}
	if keep {
		for _, m := range []map[string]any{want, got} {
			if _, has := lookupKey(m, []string{"profiles", fe.name}); !has {
				insertKey(m, profilePath(fe.name), map[string]any{})
			}
		}
	}
	if !ok || !reflect.DeepEqual(got, want) {
		return "", false, fmt.Errorf("changing profile %s in %s didn't work as expected", fe.name, fe.file)
	}
	return out, defined, nil
}

// edit sets before it unsets, so that a role whose keys are all replaced stays
// where it is. data is what text decodes to.
func (fe profileFileEdit) edit(text string, data map[string]any, keep bool) (string, error) {
	var err error
	for _, role := range RoleNames {
		keys := fe.set.keys(role)
		if len(keys) == 0 {
			continue
		}
		path := profilePath(fe.name, role)
		if _, has := lookupKey(data, path); !has {
			if text, err = addRole(text, fe.name, role, fe.set); err != nil {
				return "", err
			}
			continue
		}
		for _, key := range keys {
			if text, err = setKey(text, append(slices.Clone(path), key), tomlValue(fe.set[role][key])); err != nil {
				return "", err
			}
		}
	}
	if keep {
		if text, err = addRolesHeader(text, fe.name); err != nil {
			return "", err
		}
	}
	for _, path := range fe.unset {
		isRole := len(path) == len(profilePath(fe.name))+1
		if text, _, err = unsetKey(text, path, keep && isRole); err != nil {
			return "", err
		}
	}
	if keep {
		return keepProfile(text, fe.name)
	}
	return text, nil
}

// addRole adds a role that the text's profile doesn't have yet, in the profile's
// style. If that's a header per role, it gets one too. Else it's an inline table,
// below a new [profiles.<name>.roles] if there's nothing to add it to.
func addRole(text, name, role string, roles RoleOverrides) (string, error) {
	stmts, err := scanTOML(text)
	if err != nil {
		return "", err
	}
	var fields []string
	for _, key := range roles.keys(role) {
		fields = append(fields, key+" = "+tomlValue(roles[role][key]))
	}
	path := profilePath(name)
	var last *statement
	for i, s := range stmts {
		if !hasPrefix(s.path, path) {
			continue
		}
		if len(s.table) <= len(path) {
			last = nil
			break
		}
		last = &stmts[i]
	}
	if last != nil {
		return insertAfter(text, *last, append([]string{"", headerLine(append(path, role))}, fields...)...), nil
	}
	return setKey(text, append(path, role), "{ "+strings.Join(fields, ", ")+" }")
}

// addRolesHeader puts [profiles.<name>.roles] above the first header of a role,
// so that it takes the role's place and comments when that's removed. It does
// nothing if the header is there or no role has one.
func addRolesHeader(text, name string) (string, error) {
	stmts, err := scanTOML(text)
	if err != nil {
		return "", err
	}
	path := profilePath(name)
	first := -1
	for _, s := range stmts {
		if s.kind != stmtTable || !hasPrefix(s.path, path) {
			continue
		}
		if len(s.path) == len(path) {
			return text, nil
		}
		if first < 0 {
			first = s.start
		}
	}
	if first < 0 {
		return text, nil
	}
	return text[:first] + indentAt(text, first) + headerLine(path) + lineEnding(text) + text[first:], nil
}

// keepProfile adds an empty profile at the end of text if it isn't defined.
func keepProfile(text, name string) (string, error) {
	data := map[string]any{}
	if _, err := toml.Decode(text, &data); err != nil {
		return "", err
	}
	if _, has := lookupKey(data, []string{"profiles", name}); has {
		return text, nil
	}
	stmts, err := scanTOML(text)
	if err != nil {
		return "", err
	}
	path := profilePath(name)
	if slices.ContainsFunc(stmts, func(s statement) bool { return s.kind == stmtKey && slices.Equal(s.path, path[:1]) }) {
		return setKey(text, path, "{}") // profiles is an inline table
	}
	return appendTable(text, path), nil
}

// envProfileWarnings warns about the keys of a profile that MH_SET sets.
func envProfileWarnings(name string) []Warning {
	var warnings []Warning
	for _, kv := range envSets() {
		p, _, err := splitSet(kv)
		if err != nil || !hasPrefix(p, []string{"profiles", name}) {
			continue
		}
		key := KeyPath(p...)
		w := Warning{Key: key, Text: fmt.Sprintf("%s also sets %s and overrides the config files", SourceEnv, key)}
		if !slices.Contains(warnings, w) {
			warnings = append(warnings, w)
		}
	}
	return warnings
}
