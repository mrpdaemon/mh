package config

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const (
	roleCoordinator = "coordinator"
	roleBuilder     = "builder"
	roleExplorer    = "explorer"
	roleReviewer    = "reviewer"
)

// RoleNames lists the configurable roles in display order.
var RoleNames = []string{roleCoordinator, roleBuilder, roleExplorer, roleReviewer}

// RoleOverrides maps role -> key -> value, as in a [roles] table. A map keeps
// an unset key apart from an empty one, and lets Check see unknown keys.
type RoleOverrides map[string]map[string]string

// overridable lists the keys a profile, --role or a task may set per role.
var overridable = map[string][]string{
	roleCoordinator: {"harness", "model", "effort"},
	roleBuilder:     {"harness", "model", "effort", "run_as", "permissions"},
	roleExplorer:    {"harness", "model", "effort", "run_as", "permissions"},
	roleReviewer:    {"harness", "model", "effort", "run_as", "permissions"},
}

// Check returns an error naming the first role or key that can't be overridden.
func (r RoleOverrides) Check() error {
	if bad := r.badKeys(); len(bad) > 0 {
		return fmt.Errorf("%s: %w", KeyPath(bad[0].path...), bad[0].err)
	}
	return nil
}

// badKey is a role or key that can't be overridden.
type badKey struct {
	path []string
	err  error
}

func (r RoleOverrides) badKeys() []badKey {
	var bad []badKey
	for _, role := range sortedKeys(r) {
		allowed, ok := overridable[role]
		if !ok {
			bad = append(bad, badKey{[]string{"roles", role}, fmt.Errorf("unknown role; want one of %s", strings.Join(sortedKeys(overridable), ", "))})
			continue
		}
		for _, key := range sortedKeys(r[role]) {
			if !slices.Contains(allowed, key) {
				bad = append(bad, badKey{[]string{"roles", role, key}, fmt.Errorf("can't be overridden; for the %s, only %s can", role, strings.Join(allowed, ", "))})
			}
		}
	}
	return bad
}

// goodKeys returns r without its badKeys.
func (r RoleOverrides) goodKeys() RoleOverrides {
	good := RoleOverrides{}
	for role, keys := range overridable {
		for _, key := range keys {
			if value, ok := r[role][key]; ok {
				good.Set(role, key, value)
			}
		}
	}
	return good
}

// Set sets one key. r must not be nil.
func (r RoleOverrides) Set(role, key, value string) {
	if r[role] == nil {
		r[role] = map[string]string{}
	}
	r[role][key] = value
}

// ParseRole splits a <role>.<key>=<value> override and checks its key.
func ParseRole(s string) (role, key, value string, err error) {
	path, value, err := splitSet(s)
	if err != nil || len(path) != 2 {
		return "", "", "", errors.New("want <role>.<key>=<value>")
	}
	role, key = path[0], path[1]
	if err := (RoleOverrides{role: {key: value}}).Check(); err != nil {
		return "", "", "", err
	}
	return role, key, value, nil
}

// Override returns base with over applied on top. Where over changes the harness
// a role runs in, base's model for the old one is dropped.
func (l *Loaded) Override(base, over RoleOverrides) RoleOverrides {
	out := RoleOverrides{}
	for role, keys := range base {
		out[role] = maps.Clone(keys)
	}
	layers := slices.Concat(l.base, []layer{{data: base.data()}, {data: over.data()}})
	for _, role := range RoleNames {
		if effectiveHarness(layers, role) != l.FileHarness(role, base) {
			delete(out[role], "model")
		}
	}
	for role, keys := range over {
		for key, value := range keys {
			out.Set(role, key, value)
		}
	}
	maps.DeleteFunc(out, func(_ string, keys map[string]string) bool { return len(keys) == 0 })
	return out
}

// WithTask returns the config with a task's role overrides as a layer between
// the config files and MH_SET, in place of any earlier task layer. Like Load,
// it returns the config along with validation errors, but without those that only
// follow from a default profile that lacks the coordinator's harness, which Load reports.
func (l *Loaded) WithTask(ctx context.Context, name string, roles RoleOverrides) (*Loaded, error) {
	t, err := l.WithRoles(ctx, "task "+name, roles)
	if joined, ok := err.(interface{ Unwrap() []error }); ok && t != nil {
		err = errors.Join(slices.DeleteFunc(slices.Clone(joined.Unwrap()), lacksHarness)...)
	}
	return t, err
}

// WithRoles is WithTask for overrides that errors and Sources call source.
func (l *Loaded) WithRoles(ctx context.Context, source string, roles RoleOverrides) (*Loaded, error) {
	if err := roles.Check(); err != nil {
		return nil, fmt.Errorf("%s: %w", source, err)
	}
	t, err := l.combine(withResets(append(slices.Clone(l.base), layer{source: source, data: roles.data()}), l.sets), l.sets)
	if err != nil {
		return nil, err
	}
	err = errors.Join(t.validate(ctx)...)
	t.Warnings = nil // Load already reported them
	return t, err
}

// DefaultProfile returns the name and roles of the profile that roles.profile
// names, or "" and nil, also if there's no such profile.
func (l *Loaded) DefaultProfile() (name string, roles RoleOverrides) {
	name = l.Config.Roles.Profile
	if p := l.Config.Profiles[name]; name != "" && p != nil {
		return name, p.Roles
	}
	return "", nil
}

// UnknownProfile returns the error for a name that no profile has.
func (c *Config) UnknownProfile(name string) error {
	known := "none are configured"
	if names := sortedKeys(c.Profiles); len(names) > 0 {
		known = "want one of " + strings.Join(names, ", ")
	}
	return fmt.Errorf("no profile named %q; %s", name, known)
}

// ProfileFiles returns the config files that define a profile, in the order mh
// reads them. There are none for one that only MH_SET or --set defines.
func (l *Loaded) ProfileFiles(name string) []string {
	var files []string
	for _, ly := range l.files {
		if v, _ := lookup([]layer{ly}, "profiles", name); v != nil && ly.source != SourceDefault {
			files = append(files, ly.source)
		}
	}
	return files
}

// WithProfile returns the config with a profile on top of the default one, or l
// itself for the default one. Like Load, it returns the config along with
// validation errors, but only those about the profile's roles. As the rest isn't
// validated again, the paths of another profile's config aren't expanded.
func (l *Loaded) WithProfile(name string) (*Loaded, error) {
	if l.Config.Profiles[name] == nil {
		return nil, l.Config.UnknownProfile(name)
	}
	if own, roles := l.DefaultProfile(); own != "" && name == own {
		errs := l.validateDefaultProfile(slices.Concat(l.base, l.sets), name, roles)
		return l, errors.Join(slices.DeleteFunc(errs, lacksHarness)...)
	}
	p, errs := l.layerProfile(l.base, l.sets, name)
	return p, errors.Join(errs...)
}

// layerProfile returns the config that layers, a profile's roles and sets make
// up, along with the errors about these roles.
func (l *Loaded) layerProfile(layers, sets []layer, name string) (*Loaded, []error) {
	roles := l.Config.Profiles[name].Roles
	top := layer{source: profileSource + name, data: roles.goodKeys().data()}
	p, err := l.combine(withResets(append(slices.Clone(layers), top), sets), sets)
	if err != nil {
		return nil, []error{err}
	}
	if bad := roles.badKeys(); len(bad) > 0 {
		return p, []error{profileKeyError(slices.Concat(layers, sets), name, bad[0])}
	}
	defaultName, defaultRoles := l.DefaultProfile()
	missing := missingHarness(slices.Concat(layers, sets), defaultName, defaultRoles)
	v := &validator{l: p, prefix: KeyPath("profiles", name) + ".", missing: missing != nil}
	v.roles()
	if missing == nil {
		return p, v.errs
	}
	errs := slices.DeleteFunc(slices.Clone(v.errs), lacksHarness)
	if len(errs) < len(v.errs) || p.Config.Roles.Coordinator.Harness == "" {
		errs = append(errs, missing)
	}
	return p, errs
}

// missingHarness returns the error about a default profile that doesn't name the
// coordinator's harness, or nil, also if name is empty.
func missingHarness(layers []layer, name string, roles RoleOverrides) *KeyError {
	if name == "" || roles[roleCoordinator]["harness"] != "" {
		return nil
	}
	path := []string{"profiles", name, "roles", roleCoordinator, "harness"}
	_, source := lookup(layers, path...)
	if source == "" {
		_, source = lookup(layers, "profiles", name)
	}
	return &KeyError{Key: KeyPath(path...), Source: source, Role: roleCoordinator,
		Message: fmt.Sprintf("must be set, since %s is the default profile (roles.profile)", name)}
}

// WithDefaultProfile returns l with roles as the default profile's layer, in
// place of the config's own, if it has one. source names it in Sources. As the
// result isn't validated, its paths aren't expanded and it has no Models:
// WithTask on it does that.
func (l *Loaded) WithDefaultProfile(source string, roles RoleOverrides) *Loaded {
	own := roles.goodKeys()
	top := layer{source: source, data: own.data()}
	var base []layer
	for _, ly := range l.files {
		base = append(base, withoutOverridable(ly))
	}
	for _, role := range RoleNames {
		if _, ok := own[role]["model"]; !ok {
			base = append(base, modelReset(role, effectiveHarness([]layer{top}, role)))
		}
	}
	base = append(base, top)

	from := *l
	from.base = base
	t, err := from.combine(withResets(base, l.sets), l.sets)
	if err != nil {
		panic(err) // l has the same layers, but for strings where they're allowed
	}
	return t
}

// withoutOverridable returns the layer without the roles' keys that a profile can set.
func withoutOverridable(ly layer) layer {
	roles, ok := ly.data["roles"].(map[string]any)
	if !ok {
		return ly
	}
	roles = maps.Clone(roles)
	for role, keys := range overridable {
		if t, ok := roles[role].(map[string]any); ok {
			t = maps.Clone(t)
			maps.DeleteFunc(t, func(key string, _ any) bool { return slices.Contains(keys, key) })
			roles[role] = t
		}
	}
	data := maps.Clone(ly.data)
	data["roles"] = roles
	return layer{source: ly.source, data: data}
}

// withResets returns the layers with a model reset before each one that moves a
// role to another harness, since a model never carries over (design M2.5 §5.4).
// That layer and the ones above it can still set a model. sets are the MH_SET and
// --set layers that go on top: they reset nothing, but can set models.reviewer.
func withResets(layers, sets []layer) []layer {
	var out []layer
	below := map[string]string{} // role -> its harness so far
	for i, ly := range layers {
		for _, role := range RoleNames {
			h := effectiveHarness(layers[:i+1], role)
			if h == "" || h == below[role] {
				continue
			}
			if below[role] != "" && (role != roleReviewer || !keepsReviewerAlias(out, slices.Concat(layers[i:], sets))) {
				out = append(out, modelReset(role, h))
			}
			below[role] = h
		}
		out = append(out, ly)
	}
	return out
}

// modelReset returns the layer that gives a role its model in a harness that
// nothing chose one for.
func modelReset(role, harness string) layer {
	model := ""
	if role != roleReviewer {
		model = DefaultModel(harness)
	}
	return layer{source: resetSource + harness, data: RoleOverrides{role: {"model": model}}.data()}
}

// keepsReviewerAlias reports whether the reviewer's model below is the alias
// "reviewer", and one of the layers from the harness change on sets that alias.
// Only the reviewer uses it by default, so it was chosen for the new harness.
func keepsReviewerAlias(below, from []layer) bool {
	model, _ := lookup(below, "roles", roleReviewer, "model")
	alias, _ := lookup(from, "models", roleReviewer)
	if _, ok := alias.(map[string]any); ok { // needs alone don't choose a model
		alias, _ = lookup(from, "models", roleReviewer, "id")
	}
	return model == roleReviewer && alias != nil
}

// Role returns a role's own keys. The coordinator has no run_as, timeout or permissions.
func (c *Config) Role(name string) Role {
	switch name {
	case roleCoordinator:
		r := c.Roles.Coordinator
		return Role{Harness: r.Harness, Model: r.Model, Effort: r.Effort}
	case roleBuilder:
		return c.Roles.Builder
	case roleExplorer:
		return c.Roles.Explorer
	case roleReviewer:
		return c.Roles.Reviewer
	}
	return Role{}
}

// RoleHarness returns the harness a role runs in: its own, or else the coordinator's.
func (c *Config) RoleHarness(role string) string {
	return cmp.Or(c.Role(role).Harness, c.Roles.Coordinator.Harness)
}

// Harness returns the harness a role runs in when roles is the task layer.
func (l *Loaded) Harness(role string, roles RoleOverrides) string {
	return effectiveHarness(l.withLayer(roles), role)
}

// OwnHarness is Harness, but empty for a role that follows the coordinator's.
func (l *Loaded) OwnHarness(role string, roles RoleOverrides) string {
	return ownHarness(l.withLayer(roles), role)
}

// FileHarness is Harness without MH_SET and --set.
func (l *Loaded) FileHarness(role string, roles RoleOverrides) string {
	return effectiveHarness(append(slices.Clone(l.base), layer{data: roles.data()}), role)
}

func (l *Loaded) withLayer(roles RoleOverrides) []layer {
	return slices.Concat(l.base, []layer{{data: roles.data()}}, l.sets)
}

func effectiveHarness(layers []layer, role string) string {
	return cmp.Or(ownHarness(layers, role), ownHarness(layers, roleCoordinator))
}

func ownHarness(layers []layer, role string) string {
	v, _ := lookup(layers, "roles", role, "harness")
	h, _ := v.(string)
	return h
}

// lookup returns a key's value, or a table, from the last layer that has it,
// and that layer's source.
func lookup(layers []layer, path ...string) (value any, source string) {
	for _, ly := range slices.Backward(layers) {
		var v any = ly.data
		for _, seg := range path {
			t, _ := v.(map[string]any)
			v = t[seg]
		}
		if v != nil {
			return v, ly.source
		}
	}
	return nil, ""
}

func (r RoleOverrides) data() map[string]any {
	roles := map[string]any{}
	for role, keys := range r {
		t := map[string]any{}
		for key, value := range keys {
			t[key] = value
		}
		roles[role] = t
	}
	return map[string]any{"roles": roles}
}

// validateProfiles checks the default profile on its own and each other profile
// on top of it, or else of the config files. MH_SET and --set only count where
// they change profiles, so that an unrelated --set can't break one. It returns
// errs, which are validate's, along with its own errors.
func (l *Loaded) validateProfiles(errs []error) []error {
	defaultName, defaultRoles := l.DefaultProfile()
	if name := l.Config.Roles.Profile; name != "" && defaultName == "" {
		v := &validator{l: l}
		v.errorf("roles.profile", "%v", l.Config.UnknownProfile(name))
		return append(errs, v.errs...)
	}
	if len(l.Config.Profiles) == 0 {
		return errs
	}
	layers := slices.Clone(l.base)
	for _, ly := range l.sets {
		if _, ok := ly.data["profiles"]; ok {
			layers = append(layers, ly)
		}
	}
	base, err := l.combine(withResets(layers, nil))
	if err != nil {
		return append(errs, err)
	}
	bv := &validator{l: base}
	bv.roles()
	if defaultName != "" {
		errs = slices.DeleteFunc(errs, func(err error) bool { return repeatsProfile(err, bv.errs) || lacksHarness(err) })
		errs = append(errs, l.movedRoleKeys(defaultName)...)
		own := base.validateDefaultProfile(layers, defaultName, defaultRoles)
		errs = append(errs, own...)
		if len(own) > 0 {
			return errs // the other profiles are on top of it
		}
	}
	if len(bv.errs) > 0 {
		return errs // every profile would repeat these
	}
	for _, name := range sortedKeys(base.Config.Profiles) {
		if name == defaultName {
			continue
		}
		_, own := base.layerProfile(layers, nil, name)
		errs = append(errs, own...)
	}
	return errs
}

// repeatsProfile reports whether err, about the configured roles, is one of
// found, which the default profile has on its own. Timeouts aren't the profile's.
func repeatsProfile(err error, found []error) bool {
	var ke *KeyError
	if !errors.As(err, &ke) || strings.HasSuffix(ke.Key, ".timeout") {
		return false
	}
	return slices.ContainsFunc(found, func(err error) bool {
		var f *KeyError
		return errors.As(err, &f) && f.Key == ke.Key && f.Message == ke.Message
	})
}

// lacksHarness reports whether err is about a model that was reset for no
// harness, since the default profile doesn't name the coordinator's. With one from
// --set or a task, a role can need a model, but validateDefaultProfile reports the cause.
func lacksHarness(err error) bool {
	var ke *KeyError
	return errors.As(err, &ke) && slices.ContainsFunc(ke.Settings, func(s Setting) bool { return s.Source == resetSource })
}

// validateDefaultProfile checks the default profile, whose roles are l's.
// layers are the ones that l is made of, which leave out a --set of its name.
func (l *Loaded) validateDefaultProfile(layers []layer, name string, roles RoleOverrides) []error {
	var errs []error
	for _, bad := range roles.badKeys() {
		ke := profileKeyError(layers, name, bad)
		if role := bad.path[1]; overridable[role] != nil {
			ke.Role = role
		}
		errs = append(errs, ke)
	}
	missing := missingHarness(layers, name, roles)
	if missing != nil {
		errs = append(errs, missing)
	}
	v := &validator{l: l, prefix: KeyPath("profiles", name) + ".", configured: true, missing: missing != nil}
	v.roles()
	return append(errs, v.errs...)
}

// profileKeyError returns the error about a role or key that a profile can't set.
func profileKeyError(layers []layer, name string, bad badKey) *KeyError {
	path := append([]string{"profiles", name}, bad.path...)
	_, source := lookup(layers, path...)
	return &KeyError{Key: KeyPath(path...), Source: source, Message: bad.err.Error()}
}

// movedRoleKeys returns an error for each key in the config files' [roles.<role>]
// that only profiles can set once there's a default one, whose name is profile.
func (l *Loaded) movedRoleKeys(profile string) []error {
	var errs []error
	for _, ly := range l.files {
		if ly.source == SourceDefault {
			continue
		}
		for _, role := range RoleNames {
			for _, key := range overridable[role] {
				path := []string{"roles", role, key}
				if v, _ := lookup([]layer{ly}, path...); v != nil {
					errs = append(errs, &KeyError{Key: KeyPath(path...), Source: ly.source, Role: role, Moved: true,
						Message: "is set in profiles now; move it to " + KeyPath(append([]string{"profiles", profile}, path...)...)})
				}
			}
		}
	}
	return errs
}
