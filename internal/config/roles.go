package config

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const (
	roleCoordinator = "coordinator"
	roleReviewer    = "reviewer"
)

// RoleOverrides maps role -> key -> value, as in a [roles] table. A map keeps
// an unset key apart from an empty one, and lets Check see unknown keys.
type RoleOverrides map[string]map[string]string

// overridable lists the keys a profile, --role or a task may set per role.
var overridable = map[string][]string{
	roleCoordinator: {"harness", "model", "effort"},
	"builder":       {"model"},
	"explorer":      {"model"},
	roleReviewer:    {"harness", "model", "effort"},
}

// harnessModels lists the roles whose models are named for a role's harness.
var harnessModels = map[string][]string{
	roleCoordinator: {roleCoordinator, "builder", "explorer"},
	roleReviewer:    {roleReviewer},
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

// Override returns base with over applied on top. Where over changes a role's
// harness, base's models for the old harness are dropped.
func (l *Loaded) Override(base, over RoleOverrides) RoleOverrides {
	out := RoleOverrides{}
	for role, keys := range base {
		out[role] = maps.Clone(keys)
	}
	for role, models := range harnessModels {
		h, ok := over[role]["harness"]
		if !ok {
			continue
		}
		below, ok := base[role]["harness"]
		if !ok {
			below = l.FileHarness(role)
		}
		if h == below {
			continue
		}
		for _, m := range models {
			delete(out[m], "model")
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
	t, err := l.combine(l.files, l.roleLayers(source, roles), l.sets)
	if err != nil {
		return nil, err
	}
	err = errors.Join(t.validate(ctx)...)
	t.Warnings = nil // Load already reported them
	return t, err
}

// roleLayers returns the layers for a set of overrides. A model never carries
// over to another harness, so a role moved to one starts from its default.
func (l *Loaded) roleLayers(source string, roles RoleOverrides) []layer {
	var layers []layer
	for role, models := range harnessModels {
		h, ok := roles[role]["harness"]
		if !ok || h == l.FileHarness(role) {
			continue
		}
		model := ""
		if role == roleCoordinator {
			if !IsInteractive(h) {
				continue // reported by validation
			}
			model = interactive[h].DefaultModel
		}
		defaults := RoleOverrides{}
		for _, m := range models {
			defaults.Set(m, "model", model)
		}
		layers = append(layers, layer{source: "default for " + h, data: defaults.data()})
	}
	return append(layers, layer{source: source, data: roles.data()})
}

// Harness returns the harness a role gets when roles is the task layer.
func (l *Loaded) Harness(role string, roles RoleOverrides) string {
	v, _ := lookup(slices.Concat(l.files, []layer{{data: roles.data()}}, l.sets), "roles", role, "harness")
	h, _ := v.(string)
	return h
}

// FileHarness is a role's harness according to the defaults and config files.
func (l *Loaded) FileHarness(role string) string {
	v, _ := lookup(l.files, "roles", role, "harness")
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
	base, err := l.combine(layers)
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
		p, err := base.combine(layers, base.roleLayers("profile "+name, roles))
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
