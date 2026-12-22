package task

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
)

// newRoles returns the roles to record for a new task, and the config merged
// with them. It changes nothing on disk, and its errors say so.
func newRoles(ctx context.Context, l *config.Loaded, o NewOptions) (config.RoleOverrides, *config.Loaded, error) {
	var profile config.RoleOverrides
	if o.Profile != "" {
		p := l.Config.Profiles[o.Profile]
		if p == nil {
			known := "none are configured"
			if names := slices.Sorted(maps.Keys(l.Config.Profiles)); len(names) > 0 {
				known = "want one of " + strings.Join(names, ", ")
			}
			return nil, nil, fmt.Errorf("no profile named %q; %s (nothing was changed)", o.Profile, known)
		}
		profile = p.Roles
	}
	// The effective harness goes on top of the profile, so that one from --set
	// also drops the profile's models for another harness.
	over := l.Override(o.Roles, nil)
	over.Set("coordinator", "harness", l.Harness("coordinator", l.Override(profile, o.Roles)))
	roles := l.Override(profile, over)
	if r := roles["reviewer"]; r != nil {
		_, hasModel := r["model"]
		_, hasHarness := r["harness"]
		if hasModel && !hasHarness {
			h := l.Harness("reviewer", roles)
			_, given := o.Roles["reviewer"]["model"]
			if given || h == l.FileHarness("reviewer") {
				r["harness"] = h
			} else {
				// The profile chose its model for the config files' harness.
				delete(r, "model")
				if len(r) == 0 {
					delete(roles, "reviewer")
				}
			}
		}
	}
	merged, err := l.WithTask(ctx, o.Name, roles)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid roles for the new task (nothing was changed):\n%w", err)
	}
	return roles, merged, nil
}

// checkRoles returns an error if o gives a profile or roles other than those f
// records. taskDir is only for the message.
func checkRoles(taskDir string, f *File, o NewOptions) error {
	var diffs []string
	if o.Profile != "" && o.Profile != f.Profile {
		recorded := "no profile is recorded"
		if f.Profile != "" {
			recorded = fmt.Sprintf("the recorded profile is %q", f.Profile)
		}
		diffs = append(diffs, fmt.Sprintf("--profile %s: %s", o.Profile, recorded))
	}
	for _, role := range slices.Sorted(maps.Keys(o.Roles)) {
		for _, key := range slices.Sorted(maps.Keys(o.Roles[role])) {
			given := o.Roles[role][key]
			value, ok := f.Roles[role][key]
			if ok && value == given {
				continue
			}
			recorded := "no value is recorded"
			if ok {
				recorded = fmt.Sprintf("the recorded value is %q", value)
			}
			diffs = append(diffs, fmt.Sprintf("--role %s.%s=%s: %s", role, key, given, recorded))
		}
	}
	if len(diffs) == 0 {
		return nil
	}
	return fmt.Errorf("roles are fixed when the task is created, and %s has others (nothing was changed):\n  %s",
		FilePath(taskDir), strings.Join(diffs, "\n  "))
}
