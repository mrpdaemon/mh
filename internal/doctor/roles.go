package doctor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
)

// roleNames are in the order of the report.
var roleNames = []string{"coordinator", "builder", "explorer", "reviewer"}

func (c *checker) checkRoles(ctx context.Context) {
	none := true
	for _, role := range roleNames {
		if c.invalidRole(role) {
			continue // config reports it
		}
		none = false
		text, unknown := describeRole(c.l, role)
		if unknown == "" {
			c.ok(role, "%s", text)
			continue
		}
		c.warn(role, "correct "+c.modelSetting(c.l, role, "")+", unless Claude Code takes it", "%s; %s", text, unknownModel(unknown))
	}
	if none {
		c.warn("roles", "correct the config first", "not checked, since no role is valid")
	}
	c.checkProfiles(ctx)
}

// invalidRole reports whether the config has an error about what describeRole shows.
func (c *checker) invalidRole(role string) bool {
	keys := []string{config.KeyPath("roles", role, "harness"), config.KeyPath("roles", role, "model")}
	if role == "builder" || role == "explorer" {
		keys = append(keys, config.KeyPath("roles", "coordinator", "harness"))
	}
	return slices.ContainsFunc(keys, func(key string) bool { return c.keyError(key) != nil })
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
	own := func(ke *config.KeyError) bool { return strings.HasPrefix(ke.Key, key+".") }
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
	var parts, unknown, settings []string
	for _, role := range roleNames {
		text, model := describeRole(l, role)
		parts = append(parts, role+": "+text)
		if _, configured := describeRole(c.l, role); model != configured && model != "" {
			unknown = append(unknown, unknownModel(model))
			settings = append(settings, c.modelSetting(l, role, name))
		}
	}
	if len(unknown) > 0 {
		c.warn(label, "correct "+list(unique(settings))+", unless Claude Code takes it", "%s", strings.Join(append(parts, unique(unknown)...), "; "))
		return
	}
	c.ok(label, "%s", strings.Join(parts, "; "))
}

// modelSetting names the setting that a coordinator's or reviewer's model comes
// from, and where to change it. l has the roles of profile, if that isn't "".
func (c *checker) modelSetting(l *config.Loaded, role, profile string) string {
	model := l.Config.Roles.Coordinator.Model
	if role == "reviewer" {
		model = l.Config.Roles.Reviewer.Model
	}
	key := config.KeyPath("roles", role, "model")
	switch {
	case l.Config.ResolveModel(model) != model:
		key = config.KeyPath("models", model)
	case profile != "" && l.Sources[key] == "profile "+profile:
		key = config.KeyPath("profiles", profile, "roles", role, "model")
	}
	return key + " " + c.where(c.l.Sources[key])
}

// describeRole says what a role runs on. unknown is its model if that's
// probably not one that Claude Code takes.
func describeRole(l *config.Loaded, role string) (text, unknown string) {
	roles := l.Config.Roles
	r := roles.Coordinator
	switch role {
	case "builder":
		return "subagent in " + r.Harness + ", " + modelText(l, roles.Builder.Model, "the coordinator's model"), ""
	case "explorer":
		return "subagent in " + r.Harness + ", " + modelText(l, roles.Explorer.Model, "the coordinator's model"), ""
	case "reviewer":
		r = roles.Reviewer
	}
	text = r.Harness + ", " + modelText(l, r.Model, "its default model")
	if r.Effort != "" {
		text += ", effort " + r.Effort
	}
	if missing := config.Unreported(r.Harness); role == "coordinator" && len(missing) > 0 {
		text += "; it doesn't report " + list(missing)
	}
	if model := l.Config.ResolveModel(r.Model); !config.KnownModel(r.Harness, model) {
		unknown = model
	}
	return text, unknown
}

func modelText(l *config.Loaded, model, none string) string {
	switch resolved := l.Config.ResolveModel(model); resolved {
	case "":
		return none
	case model:
		return "model " + model
	default:
		return fmt.Sprintf("model %s (alias %s)", resolved, model)
	}
}

func unknownModel(model string) string {
	return fmt.Sprintf("%q is neither an alias nor a Claude model that mh knows", model)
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
	return slices.DeleteFunc(keyErrors(errs...), func(ke *config.KeyError) bool { return !strings.HasPrefix(ke.Key, "roles.") })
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
