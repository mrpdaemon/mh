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
	// A model only suits its harness, so they are recorded together.
	for _, role := range config.RoleNames {
		r := roles[role]
		_, hasModel := r["model"]
		_, hasHarness := r["harness"]
		if !hasModel || hasHarness {
			continue
		}
		_, given := o.Roles[role]["model"]
		if given || l.Harness(role, roles) == l.FileHarness(role, roles) {
			r["harness"] = l.OwnHarness(role, roles)
			continue
		}
		// The profile chose its model for the harness without MH_SET and --set.
		delete(r, "model")
		if len(r) == 0 {
			delete(roles, role)
		}
	}
	merged, err := l.WithTask(ctx, o.Name, roles)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid roles for the new task (nothing was changed):\n%w", err)
	}
	if err := merged.CheckRunnable(); err != nil {
		return nil, nil, fmt.Errorf("the new task can't start with these roles (nothing was changed):\n%w", err)
	}
	return roles, merged, nil
}

// RoleLine says what a role of a new task runs on.
type RoleLine struct{ Role, Text string }

// changedRoles describes the roles that a new task's profile and --role changed.
// l is the config without them, and merged has them.
func changedRoles(l, merged *config.Loaded) []RoleLine {
	var lines []RoleLine
	for _, role := range config.RoleNames {
		if text := merged.DescribeRole(role); text != l.DescribeRole(role) {
			lines = append(lines, RoleLine{role, text})
		}
	}
	return lines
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
