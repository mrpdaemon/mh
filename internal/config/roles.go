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
	if path, err := r.badKey(); err != nil {
		return fmt.Errorf("%s: %w", KeyPath(path...), err)
	}
	return nil
}

func (r RoleOverrides) badKey() (path []string, err error) {
	for _, role := range sortedKeys(r) {
		allowed, ok := overridable[role]
		if !ok {
			return []string{"roles", role}, fmt.Errorf("unknown role; want one of %s", strings.Join(sortedKeys(overridable), ", "))
		}
		for _, key := range sortedKeys(r[role]) {
			if !slices.Contains(allowed, key) {
				return []string{"roles", role, key}, fmt.Errorf("can't be overridden; for the %s, only %s can", role, strings.Join(allowed, ", "))
			}
		}
	}
	return nil, nil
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
	layers := slices.Concat(l.files, []layer{{data: base.data()}, {data: over.data()}})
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
// it returns the config along with validation errors.
func (l *Loaded) WithTask(ctx context.Context, name string, roles RoleOverrides) (*Loaded, error) {
	return l.WithRoles(ctx, "task "+name, roles)
}

// WithRoles is WithTask for overrides that errors and Sources call source.
func (l *Loaded) WithRoles(ctx context.Context, source string, roles RoleOverrides) (*Loaded, error) {
	if err := roles.Check(); err != nil {
		return nil, fmt.Errorf("%s: %w", source, err)
	}
	t, err := l.combine(withResets(append(slices.Clone(l.files), layer{source: source, data: roles.data()}), l.sets), l.sets)
	if err != nil {
		return nil, err
	}
	err = errors.Join(t.validate(ctx)...)
	t.Warnings = nil // Load already reported them
	return t, err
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
				model := ""
				if role != roleReviewer {
					model = DefaultModel(h)
				}
				out = append(out, layer{source: resetSource + h, data: RoleOverrides{role: {"model": model}}.data()})
			}
			below[role] = h
		}
		out = append(out, ly)
	}
	return out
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
	return effectiveHarness(append(slices.Clone(l.files), layer{data: roles.data()}), role)
}

func (l *Loaded) withLayer(roles RoleOverrides) []layer {
	return slices.Concat(l.files, []layer{{data: roles.data()}}, l.sets)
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

// validateProfiles checks each profile, as MH_SET and --set leave it, over the
// config files alone, so that an unrelated --set can't break a profile.
func (l *Loaded) validateProfiles() []error {
	if len(l.Config.Profiles) == 0 {
		return nil
	}
	layers := slices.Clone(l.files)
	for _, ly := range l.sets {
		if _, ok := ly.data["profiles"]; ok {
			layers = append(layers, ly)
		}
	}
	base, err := l.combine(withResets(layers, nil))
	if err != nil {
		return []error{err}
	}
	bv := &validator{l: base}
	if bv.roles(); len(bv.errs) > 0 {
		return nil // every profile would repeat these
	}
	var errs []error
	for _, name := range sortedKeys(base.Config.Profiles) {
		roles := base.Config.Profiles[name].Roles
		if path, err := roles.badKey(); err != nil {
			path = append([]string{"profiles", name}, path...)
			_, source := lookup(layers, path...)
			errs = append(errs, &KeyError{Key: KeyPath(path...), Source: source, Message: err.Error()})
			continue
		}
		p, err := base.combine(withResets(append(slices.Clone(layers), layer{source: "profile " + name, data: roles.data()}), nil))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		v := &validator{l: p, prefix: KeyPath("profiles", name) + "."}
		v.roles()
		errs = append(errs, v.errs...)
	}
	return errs
}
