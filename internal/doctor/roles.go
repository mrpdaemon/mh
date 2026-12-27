package doctor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
)

func (c *checker) checkRoles(ctx context.Context) {
	none := true
	for _, role := range config.RoleNames {
		if c.invalidRole(role) {
			continue // config reports it
		}
		none = false
		c.report(role, []string{describeRole(c.l, role)}, c.roleProblems(c.l, role))
	}
	if none {
		c.warn("roles", "correct the config first", "not checked, since no role is valid")
	}
	c.checkProfiles(ctx)
}

// invalidRole reports whether the config has an error about the role, or about
// the coordinator's harness if it depends on that.
func (c *checker) invalidRole(role string) bool {
	r := c.l.Config.Role(role)
	depends := role == "builder" || role == "explorer" || r.Harness == "" || r.RunAs == config.RunSubagent
	return slices.ContainsFunc(roleErrors(c.loadErrs...), func(ke *config.KeyError) bool {
		return ke.Role == role || depends && ke.Role == "coordinator"
	})
}

// problem is what's wrong with a valid role.
type problem struct {
	status  Status
	text    string
	fix     string // a format for the settings to change
	setting string // the key, or several, and where to change it
	own     string // setting without the coordinator's harness, if that's one of several
}

// same reports whether two problems of a role have the same cause. What the role
// itself sets counts, whatever harness the coordinator has besides.
func (p problem) same(q problem) bool {
	return p.text == q.text && cmp.Or(p.own, p.setting) == cmp.Or(q.own, q.setting)
}

// roleProblems returns the problems of a role in l, which may have a profile's roles.
func (c *checker) roleProblems(l *config.Loaded, role string) []problem {
	var found []problem
	r, harness := l.Config.Role(role), l.Config.RoleHarness(role)
	process := role == "coordinator"
	if role != "coordinator" {
		process = l.RunMode(role).As == config.RunProcess
		key := config.KeyPath("roles", role, "effort")
		if source := l.Sources[key]; r.Effort != "" && !process && !config.SubagentEffort(harness) && !config.IsDefault(source) {
			found = append(found, problem{Warn, fmt.Sprintf("effort = %q has no effect for a subagent in %s", r.Effort, harness),
				"remove %s, unless another harness uses it", c.setting(key, source), ""})
		}
		if ke := l.PendingError(role); ke != nil {
			own := slices.DeleteFunc(slices.Clone(ke.Settings), func(s config.Setting) bool { return s.Key == "roles.coordinator.harness" })
			found = append(found, problem{Fail, ke.Message, "change %s", c.changeable(ke.Settings), c.changeable(own)})
		}
		if r.Permissions != "" { // until processes follow it (design M2.5 §6.2)
			key := config.KeyPath("roles", role, "permissions")
			found = append(found, problem{Warn, fmt.Sprintf("permissions = %q has no effect yet", r.Permissions), "remove %s", c.setting(key, l.Sources[key]), ""})
		}
	}
	if model := l.Config.ResolveModel(r.Model); process && !config.KnownModel(harness, model) {
		key := config.KeyPath("roles", role, "model")
		if model != r.Model {
			key = config.KeyPath("models", r.Model)
		}
		found = append(found, problem{Warn, fmt.Sprintf("%q is neither an alias nor a Claude model that mh knows", model),
			"correct %s, unless Claude Code takes it", c.setting(key, l.Sources[key]), ""})
	}
	return found
}

// setting names a key, and where to change it. source is as in the Sources of a
// config that may have a profile's roles.
func (c *checker) setting(key, source string) string {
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
	return strings.Join(names, " or ")
}

// report adds a finding with the parts and problems, as severe as the worst of those.
func (c *checker) report(name string, parts []string, problems []problem) {
	if len(problems) == 0 {
		c.ok(name, "%s", strings.Join(parts, "; "))
		return
	}
	status := Warn
	var texts, fixes []string
	settings := map[string][]string{} // by fix
	for _, p := range problems {
		if p.status == Fail {
			status = Fail
		}
		texts = append(texts, p.text)
		fixes = append(fixes, p.fix)
		settings[p.fix] = append(settings[p.fix], p.setting)
	}
	fixes = unique(fixes)
	for i, fix := range fixes {
		fixes[i] = fmt.Sprintf(fix, list(unique(settings[fix])))
	}
	c.add(Finding{Name: name, Status: status, Message: strings.Join(append(parts, unique(texts)...), "; "), Fix: strings.Join(fixes, "; ")})
}

func (c *checker) checkProfiles(ctx context.Context) {
	profiles := c.l.Config.Profiles
	if len(profiles) == 0 {
		return
	}
	if !c.gitWorks() {
		c.warn("profiles", "fix git first", "not checked, since git doesn't work")
		return
	}
	// WithRoles also runs git for each repo, but only its errors about roles count here.
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	for _, name := range sortedKeys(profiles) {
		c.checkProfile(ctx, name)
	}
}

func (c *checker) checkProfile(ctx context.Context, name string) {
	label, key := "profile "+name, config.KeyPath("profiles", name)
	own := func(ke *config.KeyError) bool { return ke.Key == key || strings.HasPrefix(ke.Key, key+".") }
	if slices.ContainsFunc(keyErrors(c.loadErrs...), own) {
		return // config reports it
	}
	l, err := c.l.WithRoles(ctx, label, c.l.Config.Profiles[name].Roles)
	errs := roleErrors(err)
	switch {
	case len(errs) > 0 && len(roleErrors(c.loadErrs...)) > 0:
		return // from the configured roles, which config reports
	case len(errs) > 0: // Load checks profiles without MH_SET and --set
		c.warn(label, "change "+key+", MH_SET or --set", "doesn't work with MH_SET or --set: %s", joinErrors(errs))
		return
	case l == nil:
		c.warn(label, "correct "+key, "%s", oneLine(err))
		return
	}
	var parts []string
	var problems []problem
	for _, role := range config.RoleNames {
		parts = append(parts, role+": "+describeRole(l, role))
		configured := c.roleProblems(c.l, role)
		for _, p := range c.roleProblems(l, role) {
			if !slices.ContainsFunc(configured, p.same) {
				p.status = Warn // nothing runs with it unless a task takes it
				problems = append(problems, p)
			}
		}
	}
	c.report(label, parts, problems)
}

// describeRole says what a role runs on, and what mh can't see of a coordinator there.
func describeRole(l *config.Loaded, role string) string {
	text := l.DescribeRole(role)
	if missing := config.Unreported(l.Config.RoleHarness(role)); role == "coordinator" && len(missing) > 0 {
		text += "; it doesn't report " + list(missing)
	}
	return text
}

// keyErrors returns the KeyErrors that errs wrap.
func keyErrors(errs ...error) []*config.KeyError {
	var found []*config.KeyError
	for _, err := range errs {
		var ke *config.KeyError
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			found = append(found, keyErrors(joined.Unwrap()...)...)
		} else if inner := errors.Unwrap(err); inner != nil {
			found = append(found, keyErrors(inner)...)
		} else if errors.As(err, &ke) {
			found = append(found, ke)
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
