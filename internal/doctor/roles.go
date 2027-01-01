package doctor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
)

// rolesUnknown reports whether there's no default profile, or roles.profile names
// one that doesn't exist. The roles in c.l then have no harness.
func (c *checker) rolesUnknown() bool { return c.keyError("roles.profile") != nil }

func (c *checker) checkRoles(ctx context.Context) {
	if ke := c.keyError("roles.profile"); ke != nil && ke.NoProfile {
		c.warn("roles", c.addProfile(ke), "not checked, since there's no default profile")
		return
	} else if ke != nil {
		c.warn("roles", "correct roles.profile first", "not checked, since roles.profile names no profile")
		return
	}
	none, all := true, true
	for _, role := range config.RoleNames {
		if c.invalidRole(role) {
			all = false
			continue // config reports it
		}
		none = false
		c.report(role, []string{describeRole(c.l, role)}, c.roleProblems(c.l, role))
		c.noteModel(c.l, role, "")
	}
	if none {
		c.warn("roles", "correct the config first", "not checked, since no role is valid")
	} else if all {
		c.checkDefaultProfile()
	}
	c.checkProfiles(ctx)
}

// invalidRole reports whether the config has an error about the role, or about
// the coordinator's harness if it depends on that.
func (c *checker) invalidRole(role string) bool {
	r := c.l.Config.Role(role)
	// Without the coordinator's harness, a role in one with subagents could be one.
	name, roles := c.l.DefaultProfile()
	unclear := name != "" && roles["coordinator"]["harness"] == "" && r.RunAs == "" && config.HasSubagents(r.Harness)
	depends := unclear || role == "builder" || role == "explorer" || r.Harness == "" || r.RunAs == config.RunSubagent
	return slices.ContainsFunc(roleErrors(c.loadErrs...), func(ke *config.KeyError) bool {
		return ke.Role == role || depends && ke.Role == "coordinator" && strings.HasSuffix(ke.Key, ".harness")
	})
}

// problem is what's wrong with a valid role.
type problem struct {
	text    string
	fix     string // a format for the settings to change
	setting string // the key, or several, and where to change it
}

// same reports whether two problems of a role have the same cause.
func (p problem) same(q problem) bool { return p.text == q.text && p.setting == q.setting }

// roleProblems returns the problems of a role in l, which may have a profile's roles.
func (c *checker) roleProblems(l *config.Loaded, role string) []problem {
	var found []problem
	r, harness := l.Config.Role(role), l.Config.RoleHarness(role)
	process := role == "coordinator"
	if role != "coordinator" {
		process = l.RunMode(role).As == config.RunProcess
		key := config.KeyPath("roles", role, "effort")
		if source := l.Sources[key]; r.Effort != "" && !process && !config.SubagentEffort(harness) && !config.IsDefault(source) {
			found = append(found, problem{fmt.Sprintf("effort = %q has no effect for a subagent in %s", r.Effort, harness),
				"remove %s, unless another harness uses it", c.setting(key, source)})
		}
		for _, s := range []struct{ name, value string }{{"permissions", r.Permissions}, {"timeout", r.Timeout}} {
			key := config.KeyPath("roles", role, s.name)
			if source := l.Sources[key]; s.value != "" && !process && !config.IsDefault(source) {
				found = append(found, problem{fmt.Sprintf("%s = %q has no effect for a subagent", s.name, s.value),
					"remove %s, unless the role is a process in some tasks", c.setting(key, source)})
			}
		}
	}
	if model := l.Config.ResolveModel(r.Model); process && !config.KnownModel(harness, model) {
		key := config.KeyPath("roles", role, "model")
		if model != r.Model {
			key = l.Config.AliasKey(r.Model)
		}
		found = append(found, problem{fmt.Sprintf("%q is neither an alias nor a Claude model that mh knows", model),
			"correct %s, unless Claude Code takes it", c.setting(key, l.Sources[key])})
	}
	return found
}

// setting names a key, and where to change it. source is as in the Sources of a
// config that may have a profile's or a task's roles.
func (c *checker) setting(key, source string) string {
	if t, ok := strings.CutPrefix(source, "task "); ok {
		name, _, _ := strings.Cut(t, ", from profile ") // as task.Base words it
		return key + " with mh task roles " + name + " --role " + strings.TrimPrefix(key, "roles.") + "=<value>"
	}
	if profile, ok := strings.CutPrefix(source, "profile "); ok {
		key = config.KeyPath("profiles", profile) + "." + key
		source = c.l.Sources[key]
	}
	return key + " " + c.where(source)
}

// changeable names the settings that aren't built in, any of which may be the
// one to change.
func (c *checker) changeable(settings []config.Setting) string {
	var names []string
	for _, s := range settings {
		if !config.IsDefault(s.Source) {
			names = append(names, c.setting(s.Key, s.Source))
		}
	}
	return strings.Join(unique(names), " or ")
}

// report adds a finding with the parts and problems, a warning if there are any.
func (c *checker) report(name string, parts []string, problems []problem) {
	if len(problems) == 0 {
		c.ok(name, "%s", strings.Join(parts, "; "))
		return
	}
	var texts, fixes []string
	settings := map[string][]string{} // by fix
	for _, p := range problems {
		texts = append(texts, p.text)
		fixes = append(fixes, p.fix)
		settings[p.fix] = append(settings[p.fix], p.setting)
	}
	fixes = unique(fixes)
	for i, fix := range fixes {
		fixes[i] = fmt.Sprintf(fix, list(unique(settings[fix])))
	}
	c.warn(name, strings.Join(fixes, "; "), "%s", strings.Join(append(parts, unique(texts)...), "; "))
}

// checkDefaultProfile only names the default profile, since the configured roles
// are its own. They all have to be valid.
func (c *checker) checkDefaultProfile() {
	if name, _ := c.l.DefaultProfile(); name != "" && !c.invalidProfile(name) {
		c.ok("profile "+name+" (default)", "the roles above run on it")
	}
}

// otherProfiles returns the names of the profiles that go on top of the default
// one. There are none if mh can't tell which that is.
func (c *checker) otherProfiles() []string {
	if c.rolesUnknown() {
		return nil
	}
	name, _ := c.l.DefaultProfile()
	return slices.DeleteFunc(sortedKeys(c.l.Config.Profiles), func(p string) bool { return p == name })
}

// invalidProfile reports whether the config has an error about the profile.
func (c *checker) invalidProfile(name string) bool {
	return c.invalidTable(config.KeyPath("profiles", name))
}

// invalidTable reports whether the config has an error about the table or a key in it.
func (c *checker) invalidTable(key string) bool {
	return slices.ContainsFunc(keyErrors(c.loadErrs...), func(ke *config.KeyError) bool {
		return ke.Key == key || strings.HasPrefix(ke.Key, key+".")
	})
}

func (c *checker) checkProfiles(ctx context.Context) {
	profiles := c.otherProfiles()
	moved := slices.ContainsFunc(keyErrors(c.loadErrs...), func(ke *config.KeyError) bool { return ke.Moved })
	if len(profiles) == 0 || moved { // a moved key changes the default profile, which they're on top of
		return
	}
	if !c.gitWorks() {
		c.warn("profiles", "fix git first", "not checked, since git doesn't work")
		return
	}
	// WithRoles can also run git for each repo, but only its errors about roles count here.
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	for _, name := range profiles {
		c.checkProfile(ctx, name)
	}
}

func (c *checker) checkProfile(ctx context.Context, name string) {
	label, key := "profile "+name, config.KeyPath("profiles", name)
	if c.invalidProfile(name) {
		return // config reports it
	}
	l, err := c.l.WithRoles(ctx, label, c.checkedRoles(name))
	errs := roleErrors(err)
	switch {
	case len(errs) > 0 && len(roleErrors(c.loadErrs...)) > 0:
		return // from the configured roles, which config reports
	case len(errs) > 0: // Load checks profiles without MH_SET and --set
		report := c.warn
		if slices.ContainsFunc(errs, func(ke *config.KeyError) bool { return c.newTasksRun(name, ke.Role) }) {
			report = c.fail
		}
		report(label, "change "+key+", MH_SET or --set", "doesn't work with MH_SET or --set: %s", joinErrors(errs))
		return
	case l == nil: // no task can have the profile, whatever its roles
		report := c.warn
		if c.newTasksRun(name, "coordinator") { // every type has one
			report = c.fail
		}
		report(label, "correct "+key, "%s", oneLine(err))
		return
	}
	var parts []string
	var problems []problem
	for _, role := range config.RoleNames {
		parts = append(parts, role+": "+describeRole(l, role))
		c.noteModel(l, role, label)
		configured := c.roleProblems(c.l, role)
		for _, p := range c.roleProblems(l, role) {
			if !slices.ContainsFunc(configured, p.same) {
				problems = append(problems, p)
			}
		}
	}
	c.report(label, parts, problems)
}

// checkedRoles returns the roles of a profile to check: its own, or what new tasks record of
// them if they get it without --profile. Such a task has none of the profile's models that
// were for a harness that MH_SET or --set replaces.
func (c *checker) checkedRoles(profile string) config.RoleOverrides {
	own := c.l.Config.Profiles[profile].Roles
	if !c.newTasksRun(profile, "coordinator") { // every type has one
		return own
	}
	roles := task.RolesToRecord(c.l, own, nil)
	for role, keys := range roles {
		if _, ok := own[role]["harness"]; !ok && !c.overridden(config.KeyPath("roles", role, "harness")) {
			delete(keys, "harness") // it's what the role has without the profile, and errors should say so
		}
	}
	return roles
}

// describeRole says what a role runs on, and what mh can't see or do for a coordinator there.
func describeRole(l *config.Loaded, role string) string {
	text := l.DescribeRole(role)
	if role != "coordinator" {
		return text
	}
	h := l.Config.RoleHarness(role)
	if missing := config.Unreported(h); len(missing) > 0 {
		text += "; it doesn't report " + list(missing)
		if slices.Contains(missing, "sessions") {
			text += ", so mh keeps no document history and can't have it ask before a landing or a deletion"
		}
	}
	return text
}

// keyErrors returns the KeyErrors that errs wrap.
func keyErrors(errs ...error) []*config.KeyError {
	var found []*config.KeyError
	for _, err := range errs {
		if ke, ok := err.(*config.KeyError); ok { //nolint:errorlint // what wraps several is taken apart below
			found = append(found, ke)
		} else if joined, ok := err.(interface{ Unwrap() []error }); ok {
			found = append(found, keyErrors(joined.Unwrap()...)...)
		} else if inner := errors.Unwrap(err); inner != nil {
			found = append(found, keyErrors(inner)...)
		}
	}
	return found
}

// roleErrors returns the KeyErrors about the configured roles, or a task's.
func roleErrors(errs ...error) []*config.KeyError {
	return slices.DeleteFunc(keyErrors(errs...), func(ke *config.KeyError) bool { return ke.Role == "" })
}

func joinErrors(errs []*config.KeyError) string {
	var texts []string
	for _, err := range errs {
		texts = append(texts, err.Error())
	}
	return strings.Join(texts, "; ")
}

// oneLine puts joined errors on one line.
func oneLine(err error) string { return strings.ReplaceAll(err.Error(), "\n", "; ") }
