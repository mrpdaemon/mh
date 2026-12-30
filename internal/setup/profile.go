package setup

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
)

const defaultName = "default" // of the profile

// findHarnesses reads the harnesses' models, unless there's a default profile already.
func (w *wizard) findHarnesses(ctx context.Context) error {
	if name, _ := w.base.DefaultProfile(); name != "" {
		return nil
	}
	err := w.roles.Find(ctx)
	if err != nil && ctx.Err() == nil {
		return fmt.Errorf("%w, then run mh init again", err)
	}
	return err
}

func (w *wizard) asksRoles(context.Context) (bool, error) {
	name, _ := w.base.DefaultProfile()
	return name == "", nil
}

// askRoles asks what goes into the default profile, unless a config file names one.
func (w *wizard) askRoles(ctx context.Context) error {
	if name, _ := w.base.DefaultProfile(); name != "" {
		w.notef("the default profile %q decides the roles' harnesses (roles.profile in %s)", name, w.source("roles", "profile"))
		return nil
	}
	if err := w.askProfileName(); err != nil {
		return err
	}
	roles := w.chosen
	if roles == nil {
		w.noteAliases()
		var err error
		if roles, err = w.roles.Propose(ctx); err != nil {
			return err
		}
	}
	roles, err := w.roles.Ask(ctx, roles)
	if err != nil {
		return err
	}
	w.chosen = roles
	return nil
}

func (w *wizard) askProfileName() error {
	files := strings.Join(w.base.ProfileFiles(defaultName), ", ")
	if files == "" {
		w.profile = defaultName
		return nil
	}
	const command = "mh profile default " + defaultName
	if w.Yes {
		return fmt.Errorf("a profile named %s exists already, in %s, but isn't the default one; to make it that, run %s", defaultName, files, command)
	}
	free := w.profile
	if free == "" {
		w.notef("a profile named %s exists already, in %s; to make that one the default, stop here and run %s", defaultName, files, command)
	}
	for i := 2; free == "" || len(w.base.ProfileFiles(free)) > 0; i++ {
		free = fmt.Sprintf("%s-%d", defaultName, i)
	}
	return w.ask("Name of the new default profile", free, func(name string) error {
		if err := w.base.CheckNewProfileName(name); err != nil {
			return err
		}
		w.profile = name
		return nil
	})
}

// noteAliases says which of the config files' aliases counted without a role that
// names them, when mh had roles of its own. An alias of no model only counted if it
// has needs.
func (w *wizard) noteAliases() {
	choose := func(model string) string {
		if w.Yes {
			return fmt.Sprintf("use mh profile set %s --role <role>.model=%s", w.profile, model)
		}
		if model == "<model>" {
			return "change that role below"
		}
		return fmt.Sprintf("change that role below and answer %s for its model", model)
	}
	c := w.base.Config
	for _, alias := range []struct {
		name  string
		roles []string // that it was the model of
	}{{"strongest", []string{coordinator, "builder", "explorer"}}, {reviewer, []string{reviewer}}} {
		m, key := c.Models[alias.name], c.AliasKey(alias.name)
		services := strings.Join(m.Needs, ", ")
		roles := slices.DeleteFunc(alias.roles, func(role string) bool {
			_, _, named := w.existing(role, "model")
			return named
		})
		switch {
		case m.ID != "" && services != "": // only the alias has the needs
			w.notef("%s = %q in %s no longer sets any role's model by itself; to run a role on that model, with the services it needs (%s), %s",
				key, m.ID, w.base.Sources[key], services, choose(alias.name))
		case m.ID != "":
			w.notef("%s = %q in %s no longer sets any role's model by itself; to run a role on that model, %s", key, m.ID, w.base.Sources[key], choose("<model>"))
		case services != "" && len(roles) > 0:
			w.notef("%s = %q in %s no longer applies to a role by itself, so mh doesn't start the services it needs (%s) for the %s; to keep them for a role, %s",
				key, m.ID, w.base.Sources[key], services, strings.Join(roles, ", "), choose(alias.name))
		}
	}
}

// existing returns what the config files set in [roles.<role>], and which file does.
func (w *wizard) existing(role, key string) (value, file string, ok bool) {
	file = w.base.Sources[config.KeyPath("roles", role, key)]
	if file == "" || config.IsDefault(file) {
		return "", "", false
	}
	r := w.base.Config.Role(role)
	value = map[string]string{
		"harness": r.Harness, "model": r.Model, "effort": r.Effort, "run_as": r.RunAs, "permissions": r.Permissions,
	}[key]
	if role == coordinator && key == "harness" && value == "" {
		return "", "", false // it says nothing, as the coordinator follows no other role
	}
	return value, file, true
}

// edit returns what adding the default profile with roles would change.
func (w *wizard) edit(ctx context.Context, roles config.RoleOverrides) (config.ProfileResult, error) {
	return config.EditProfile(ctx, config.ProfileEdit{
		Name: w.profile, Create: true, Set: roles, Default: true, MoveRoleKeys: true,
		DryRun: true, Replace: w.replace(w.settings, w.repos),
	})
}

// check is Roles.Check.
func (w *wizard) check(ctx context.Context, role string, roles config.RoleOverrides) error {
	_, err := w.edit(ctx, roles)
	return withoutLater(err, role)
}

// withoutLater returns EditProfile's error for Roles.Check. A profile on top of the
// default one can need an answer that comes after role's, so errors about the later
// roles in one don't count yet.
func withoutLater(err error, role string) error {
	if err == nil {
		return nil
	}
	later := config.RoleNames[slices.Index(config.RoleNames, role)+1:]
	if inner := errors.Unwrap(err); inner != nil { // without EditProfile's note that nothing was changed
		err = inner
	}
	return dropErrors(err, func(ke *config.KeyError) bool { return slices.Contains(later, ke.ProfileRole) })
}
