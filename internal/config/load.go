package config

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/adapters"
	"github.com/mrpdaemon/mh/internal/xdg"
)

// Sources of config values other than files.
const (
	SourceDefault = "default"
	SourceEnv     = "MH_SET"
	SourceFlag    = "--set"

	resetSource   = SourceDefault + " for " // and the harness, for a model that was reset
	profileSource = "profile "              // and the name, for a profile's roles
)

// IsDefault reports whether a source is mh itself, a model reset included.
func IsDefault(source string) bool {
	return source == SourceDefault || strings.HasPrefix(source, resetSource)
}

// Options are the inputs to Load that don't come from the environment.
type Options struct {
	Sets []string // --set key=value, in order
	// Replace maps absolute paths of config files, which may not exist yet, to
	// the text to read instead of what's on disk.
	Replace      map[string]string
	FilesOnly    bool // leave out MH_SET and Sets
	AllowMissing bool // accept an $MH_CONFIG file that doesn't exist
	// AllowNoProfile accepts a config that names no default profile, for what
	// repairs one.
	AllowNoProfile bool
}

// Loaded is the effective config plus where each value came from.
type Loaded struct {
	Config *Config
	// Sources maps dotted keys (as in KeyPath) to a file path or a Source* constant.
	Sources    map[string]string
	Warnings   []Warning
	ConfigFile string // config.toml, or $MH_CONFIG; may not exist
	ReposFile  string // config.d/repos.toml next to ConfigFile
	// Models holds the builder's and explorer's models as the coordinator's
	// harness names them, or as configured for one that runs as a process. Empty
	// means the coordinator's model, or a process's harness's default.
	Models SubagentModels
	// DefinitionModels holds them, and the reviewer's, as configured, with aliases
	// resolved, for the generated subagent definitions, which also take full model IDs.
	DefinitionModels SubagentModels

	repoSources map[string][]string // repo name -> sources that define it
	// The parsed layers, for merging again with a task layer in between.
	files, sets []layer
	// What role merging uses in place of files: them without the roles' keys that belong
	// in a profile, and the default profile, if there is one.
	base []layer
}

// SubagentModels are the models of the roles that can be subagents. The
// reviewer's is only in Loaded.DefinitionModels.
type SubagentModels struct{ Builder, Explorer, Reviewer string }

// ResolveModel returns the model an alias names, or m itself if it isn't an alias.
func (c *Config) ResolveModel(m string) string {
	if v, ok := c.Models[m]; ok {
		return v.ID
	}
	return m
}

// AliasKey returns the dotted key that holds the model an alias names, which
// depends on how the alias is written.
func (c *Config) AliasKey(alias string) string {
	if c.Models[alias].table {
		return KeyPath("models", alias, "id")
	}
	return KeyPath("models", alias)
}

// Needs returns the names of the services that a harness and a model as
// configured, so maybe an alias, need: sorted, each once.
func (c *Config) Needs(harness, model string) []string {
	needs := slices.Clone(c.Models[model].Needs)
	if h := c.Harnesses[harness]; h != nil {
		needs = append(needs, h.Needs...)
	}
	slices.Sort(needs)
	return slices.Compact(needs)
}

// CoordinatorNeeds is Needs for the coordinator and those of the task's roles that run
// as its subagents. For a role that's a process, mh agent run starts the services.
func (l *Loaded) CoordinatorNeeds(roles []string) []string {
	c := l.Config
	var needs []string
	for _, role := range roles {
		if role == roleCoordinator || l.RunMode(role).As == RunSubagent {
			needs = append(needs, c.Needs(c.RoleHarness(role), c.Role(role).Model)...)
		}
	}
	slices.Sort(needs)
	return slices.Compact(needs)
}

type layer struct {
	source string
	data   map[string]any
}

// Load reads and validates the layered config. It reads MH_CONFIG and MH_SET
// from the environment. When parsing succeeds but validation fails, it returns
// the Loaded config together with the joined validation errors.
func Load(ctx context.Context, opts Options) (*Loaded, error) {
	l, err := parse(opts)
	if err != nil {
		return nil, err
	}
	return l, errors.Join(l.validateProfiles(l.validate(ctx, l.noProfileError() != nil), opts.AllowNoProfile)...)
}

// LoadPaths returns the paths that Load would, without checking the rest of the
// config, which can run git for each repo. Like Load, it returns them along with
// their validation errors; a path that isn't valid is left as written.
func LoadPaths() (Paths, error) {
	l, err := parse(Options{})
	if err != nil {
		return Paths{}, err
	}
	v := &validator{l: l}
	v.paths()
	return l.Config.Paths, errors.Join(v.errs...)
}

// Files returns the paths of config.toml, or $MH_CONFIG, and config.d/repos.toml
// without reading them. Only an $MH_CONFIG file has to exist.
func Files() (configFile, reposFile string, err error) {
	l := &Loaded{}
	if err := l.locate(false); err != nil {
		return "", "", err
	}
	return l.ConfigFile, l.ReposFile, nil
}

// parse reads and merges the layers. The result isn't validated, and its paths
// aren't expanded.
func parse(opts Options) (*Loaded, error) {
	parsed := &Loaded{}
	if err := parsed.locate(opts.AllowMissing); err != nil {
		return nil, err
	}
	if err := parsed.readLayers(opts); err != nil {
		return nil, err
	}
	parsed.base = parsed.files
	l, err := parsed.combine(withResets(parsed.base), parsed.sets)
	if err != nil {
		return nil, err
	}
	if name, roles := l.DefaultProfile(); name != "" {
		l = l.WithDefaultProfile(profileSource+name, roles)
	} else {
		l.base = profileless(l.files)
	}
	l.Warnings = parsed.Warnings
	return l, nil
}

// combine merges the layers, in order, into a new unvalidated Loaded.
func (l *Loaded) combine(layers ...[]layer) (*Loaded, error) {
	l = &Loaded{
		Sources: map[string]string{}, ConfigFile: l.ConfigFile, ReposFile: l.ReposFile,
		repoSources: map[string][]string{}, files: l.files, sets: l.sets, base: l.base,
	}
	merged := map[string]any{}
	for _, ly := range slices.Concat(layers...) {
		l.merge(merged, ly.data, nil, ly.source)
		if repos, ok := ly.data["repos"].(map[string]any); ok {
			for name := range repos {
				if !slices.Contains(l.repoSources[name], ly.source) {
					l.repoSources[name] = append(l.repoSources[name], ly.source)
				}
			}
		}
	}
	l.fillDefaults(merged)

	var buf strings.Builder
	if err := toml.NewEncoder(&buf).Encode(merged); err != nil {
		return nil, fmt.Errorf("encoding merged config: %w", err)
	}
	l.Config = &Config{}
	if _, err := toml.Decode(buf.String(), l.Config); err != nil {
		return nil, fmt.Errorf("merged config: %w", err)
	}
	return l, nil
}

func (l *Loaded) locate(allowMissing bool) error {
	if f := os.Getenv("MH_CONFIG"); f != "" {
		f, err := xdg.ExpandHome(f)
		if err != nil {
			return err
		}
		if f, err = filepath.Abs(f); err != nil {
			return err
		}
		if _, err := os.Stat(f); err != nil && (!allowMissing || !errors.Is(err, fs.ErrNotExist)) {
			return fmt.Errorf("MH_CONFIG: %w", err)
		}
		l.ConfigFile = f
	} else {
		dir, err := xdg.ConfigDir()
		if err != nil {
			return err
		}
		l.ConfigFile = filepath.Join(dir, "config.toml")
	}
	l.ReposFile = filepath.Join(l.configDir(), "config.d", "repos.toml")
	return nil
}

// configDir is the folder holding config.toml, config.d/ and, by default, hooks/ and roles/.
func (l *Loaded) configDir() string { return filepath.Dir(l.ConfigFile) }

// reads reports whether f is config.toml or a config.d/*.toml file, which may
// not exist.
func (l *Loaded) reads(f string) bool {
	return f == l.ConfigFile || filepath.Dir(f) == filepath.Dir(l.ReposFile) && filepath.Ext(f) == ".toml"
}

// readLayers parses the defaults and config files into l.files, and MH_SET and
// --set into l.sets unless opts.FilesOnly.
func (l *Loaded) readLayers(opts Options) error {
	add := func(source, text string) error {
		ly, err := l.parseFile(source, text)
		if err != nil {
			return err
		}
		l.files = append(l.files, ly)
		return nil
	}
	if err := add(SourceDefault, defaultsTOML); err != nil {
		return err
	}
	names, err := fs.Glob(adapters.FS, "*.toml")
	if err != nil {
		return err
	}
	for _, n := range names {
		b, err := fs.ReadFile(adapters.FS, n)
		if err != nil {
			return err
		}
		if err := add(SourceDefault, string(b)); err != nil {
			return fmt.Errorf("built-in adapter %s: %w", n, err)
		}
	}

	files := []string{l.ConfigFile}
	more, err := filepath.Glob(filepath.Join(filepath.Dir(l.ReposFile), "*.toml"))
	if err != nil {
		return err
	}
	for f := range opts.Replace {
		if !l.reads(f) {
			return fmt.Errorf("%s %w", f, ErrNotConfigFile)
		}
		if f != l.ConfigFile && !slices.Contains(more, f) {
			more = append(more, f)
		}
	}
	slices.Sort(more)
	for _, f := range append(files, more...) {
		if text, ok := opts.Replace[f]; ok {
			if err := add(f, text); err != nil {
				return err
			}
			continue
		}
		b, err := os.ReadFile(f)
		if errors.Is(err, fs.ErrNotExist) && f == l.ConfigFile {
			continue
		}
		if err != nil {
			return err
		}
		if err := add(f, string(b)); err != nil {
			return err
		}
	}

	if opts.FilesOnly {
		return nil
	}
	for _, set := range []struct {
		source string
		pairs  []string
	}{{SourceEnv, envSets()}, {SourceFlag, opts.Sets}} {
		for _, kv := range set.pairs {
			ly, err := l.parseSet(set.source, kv)
			if err != nil {
				return err
			}
			l.sets = append(l.sets, ly)
		}
	}
	return nil
}

// envSets returns the key=value pairs in MH_SET.
func envSets() []string {
	var sets []string
	for _, s := range strings.Split(os.Getenv("MH_SET"), ";") {
		if s = strings.TrimSpace(s); s != "" {
			sets = append(sets, s)
		}
	}
	return sets
}

// parseFile decodes one TOML file, warning about keys the schema doesn't know.
func (l *Loaded) parseFile(source, text string) (layer, error) {
	md, err := toml.Decode(text, &Config{})
	if err != nil {
		return layer{}, fmt.Errorf("%s: %w", source, err)
	}
	l.warnUnknown(source, md)
	data := map[string]any{}
	if _, err := toml.Decode(text, &data); err != nil {
		return layer{}, fmt.Errorf("%s: %w", source, err)
	}
	l.warnUnknownAliasKeys(source, data)
	return layer{source: source, data: data}, nil
}

// warnUnknownAliasKeys covers what the metadata can't: the TOML library takes
// every key below an Unmarshaler such as Model for decoded.
func (l *Loaded) warnUnknownAliasKeys(source string, data map[string]any) {
	models, _ := data["models"].(map[string]any)
	for _, alias := range sortedKeys(models) {
		t, _ := models[alias].(map[string]any)
		for _, k := range sortedKeys(t) {
			if _, ok := fieldByTag(reflect.TypeFor[Model](), k); !ok {
				l.warnUnknownKey(source, []string{"models", alias, k})
			}
		}
	}
}

func (l *Loaded) warnUnknown(source string, md toml.MetaData) {
	for _, k := range md.Undecoded() {
		l.warnUnknownKey(source, k)
	}
}

func (l *Loaded) warnUnknownKey(source string, path []string) {
	if r := Renamed(path); r != nil {
		w := Warning{Key: r.Old, Text: fmt.Sprintf("%s: %v; the old name has no effect", source, r), Renamed: true}
		// The TOML library reports a [[table]] once per entry and once per key in it.
		if !slices.Contains(l.Warnings, w) {
			l.Warnings = append(l.Warnings, w)
		}
		return
	}
	key := KeyPath(path...)
	l.Warnings = append(l.Warnings, Warning{Key: key, Text: fmt.Sprintf("%s: unknown key %s", source, key)})
}

// parseSet turns one key=value pair into a layer. String keys take the raw
// text; other known keys parse it as a TOML value; unknown keys try TOML and
// fall back to a string.
func (l *Loaded) parseSet(source, kv string) (layer, error) {
	path, raw, err := splitSet(kv)
	if err != nil {
		return layer{}, fmt.Errorf("%s %q: %w", source, kv, err)
	}
	name := KeyPath(path...)
	var value any
	t, known, err := schemaType(path)
	if err != nil {
		return layer{}, fmt.Errorf("%s %s: %w", source, name, err)
	}
	switch {
	case !known:
		l.warnUnknownKey(source, path)
		if value, err = parseValue(raw); err != nil {
			value = raw
		}
	case isTable(t):
		return layer{}, fmt.Errorf("%s %s: is a table; set its keys instead", source, name)
	default:
		var md toml.MetaData
		if value, md, err = typedValue(path, t, raw); err != nil {
			return layer{}, fmt.Errorf("%s %s: %w", source, name, err)
		}
		l.warnUnknown(source, md)
	}
	data := map[string]any{}
	m := data
	for _, seg := range path[:len(path)-1] {
		next := map[string]any{}
		m[seg] = next
		m = next
	}
	m[path[len(path)-1]] = value
	return layer{source: source, data: data}, nil
}

// typedValue reads the text of a value for a key of type t. The metadata tells
// which keys inside it the schema doesn't know.
func typedValue(path []string, t reflect.Type, raw string) (value any, md toml.MetaData, err error) {
	if t.Kind() == reflect.String {
		return raw, md, nil
	}
	if value, err = parseValue(raw); err == nil {
		md, err = toml.Decode(KeyPath(path...)+" = "+raw, &Config{})
	}
	if err != nil {
		return nil, md, fmt.Errorf("%q is not a valid %s", raw, typeName(t))
	}
	return value, md, nil
}

func isTable(t reflect.Type) bool { return t.Kind() == reflect.Struct || t.Kind() == reflect.Map }

// CheckSet reports whether kv has the key=value shape --set needs, with a valid key.
func CheckSet(kv string) error {
	_, _, err := splitSet(kv)
	return err
}

func splitSet(kv string) (path []string, raw string, err error) {
	key, raw, ok := strings.Cut(kv, "=")
	if !ok {
		return nil, "", errors.New("want key=value")
	}
	if path, err = SplitKey(key); err != nil {
		return nil, "", err
	}
	return path, strings.TrimSpace(raw), nil
}

func parseValue(raw string) (any, error) {
	var m map[string]any
	if _, err := toml.Decode("v = "+raw, &m); err != nil {
		return nil, err
	}
	if len(m) != 1 {
		return nil, errors.New("not a single value")
	}
	return m["v"], nil
}

// schemaType returns the Go type a dotted key decodes into. known is false
// when the schema lacks the key; err is set when the key goes through a value
// that isn't a table. A model alias counts as a string, though it can be a table.
func schemaType(path []string) (t reflect.Type, known bool, err error) {
	t = reflect.TypeFor[Config]()
	for i, seg := range path {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		switch t.Kind() {
		case reflect.Struct:
			f, ok := fieldByTag(t, seg)
			if !ok {
				return nil, false, nil
			}
			t = f.Type
		case reflect.Map:
			t = t.Elem()
		default:
			return nil, false, fmt.Errorf("%s is not a table", KeyPath(path[:i]...))
		}
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == reflect.TypeFor[Model]() {
		t = reflect.TypeFor[string]()
	}
	return t, true, nil
}

func fieldByTag(t reflect.Type, name string) (reflect.StructField, bool) {
	for i := range t.NumField() {
		if f := t.Field(i); f.IsExported() && tomlName(f) == name {
			return f, true
		}
	}
	return reflect.StructField{}, false
}

func tomlName(f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("toml"), ",")
	return name
}

func typeName(t reflect.Type) string {
	switch t.Kind() {
	case reflect.Bool:
		return "boolean"
	case reflect.Int:
		return "integer"
	case reflect.Slice:
		return "array of " + typeName(t.Elem()) + "s"
	case reflect.Struct:
		return "table"
	}
	return t.Kind().String()
}

// merge applies src onto dst: tables merge recursively, other values replace.
func (l *Loaded) merge(dst, src map[string]any, prefix []string, source string) {
	for k, v := range src {
		path := append(slices.Clone(prefix), k)
		key := KeyPath(path...)
		if sv, ok := v.(map[string]any); ok {
			dv, ok := dst[k].(map[string]any)
			if !ok {
				l.clearSources(key)
				dv = map[string]any{}
				dst[k] = dv
			}
			l.merge(dv, sv, path, source)
			continue
		}
		l.clearSources(key)
		dst[k] = v
		l.Sources[key] = source
	}
}

func (l *Loaded) clearSources(key string) {
	delete(l.Sources, key)
	for k := range l.Sources {
		if strings.HasPrefix(k, key+".") {
			delete(l.Sources, k)
		}
	}
}

// fillDefaults adds defaults that depend on other values: hooks_dir and
// roles_dir, the per-repo, per-tracker and per-service defaults, and
// max_arg_bytes for headless harnesses.
func (l *Loaded) fillDefaults(merged map[string]any) {
	set := func(m map[string]any, path []string, v any) {
		if _, ok := m[path[len(path)-1]]; !ok {
			m[path[len(path)-1]] = v
			l.Sources[KeyPath(path...)] = SourceDefault
		}
	}
	table := func(m map[string]any, k string) map[string]any {
		t, ok := m[k].(map[string]any)
		if !ok {
			t = map[string]any{}
			m[k] = t
		}
		return t
	}
	set(table(merged, "paths"), []string{"paths", "hooks_dir"}, filepath.Join(l.configDir(), "hooks"))
	set(table(merged, "paths"), []string{"paths", "roles_dir"}, filepath.Join(l.configDir(), "roles"))

	repos, _ := merged["repos"].(map[string]any)
	for name, v := range repos {
		r, ok := v.(map[string]any)
		if !ok {
			continue // reported when decoding
		}
		p := func(k string) []string { return []string{"repos", name, k} }
		set(r, p("path"), "{code_dir}/"+name)
		set(r, p("label"), name)
		set(r, p("kind"), "git")
		delivery := "merge"
		if r["kind"] == "github" {
			delivery = "pr"
		}
		set(r, p("delivery"), delivery)
		set(r, p("final_review"), r["delivery"] == "merge")
		set(r, p("merge_style"), "squash")
		set(r, p("stacking"), StackingManual)
		set(r, p("default_branch"), "")
		set(r, p("init"), []any{})
		set(r, p("slow_init"), false)
		set(r, p("scoping"), true)
		set(r, p("branch_template"), "")
		set(r, p("tracker"), "")
	}

	builtin, _ := l.files[0].data["tracker"].(map[string]any) // of defaults.toml
	trackers, _ := merged["trackers"].(map[string]any)
	for name, v := range trackers {
		if t, ok := v.(map[string]any); ok {
			for k, def := range builtin {
				set(t, []string{"trackers", name, k}, def)
			}
		}
	}

	services, _ := merged["services"].(map[string]any)
	for name, v := range services {
		if s, ok := v.(map[string]any); ok {
			set(s, []string{"services", name, "ready_timeout"}, "2m")
			set(s, []string{"services", name, "max_parallel"}, int64(1))
		}
	}

	harnesses, _ := merged["harnesses"].(map[string]any)
	for name, v := range harnesses {
		if h, ok := v.(map[string]any); ok {
			if hl, ok := h["headless"].(map[string]any); ok {
				set(hl, []string{"harnesses", name, "headless", "max_arg_bytes"}, int64(100000))
			}
		}
	}
}
