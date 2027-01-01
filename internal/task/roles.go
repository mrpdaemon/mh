package task

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// newRoles returns what to record about roles for a new task of the type, in a File with nothing
// else, and the config merged with it. It changes nothing on disk, and its errors
// say so.
func newRoles(ctx context.Context, l *config.Loaded, t *tasktype.Type, o NewOptions) (*File, *config.Loaded, error) {
	name, profile, err := profileRoles(l, cmp.Or(o.Profile, l.Config.TypeProfile(t)))
	if err != nil {
		return nil, nil, fmt.Errorf("%w (nothing was changed)", err)
	}
	roles := RolesToRecord(l, profile, o.Roles)
	merged, err := withRoles(ctx, l, o.Name, t, roles)
	if config.CutShort(err) {
		return nil, nil, fmt.Errorf("the roles for the new task weren't fully checked (nothing was changed):\n%w", err)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("invalid roles for the new task (nothing was changed):\n%w", err)
	}
	return &File{Profile: name, DefaultProfile: copyDefault(l), Roles: roles}, merged, nil
}

// RolesToRecord returns what a new task records of a profile's roles with the given ones on
// top. It doesn't check the result.
func RolesToRecord(l *config.Loaded, profile, given config.RoleOverrides) config.RoleOverrides {
	// The effective harness goes on top of the profile, so that one from --set
	// also drops the profile's models for another harness.
	over := l.Override(given, nil)
	over.Set("coordinator", "harness", l.Harness("coordinator", l.Override(profile, given)))
	roles := l.Override(profile, over)
	recordHarnesses(l, roles, given)
	return roles
}

// copyDefault returns a copy of the config's default profile.
func copyDefault(l *config.Loaded) *DefaultProfile {
	name, roles := l.DefaultProfile()
	return &DefaultProfile{Name: name, Roles: l.Override(roles, nil)}
}

// profileRoles returns the overrides of the named profile, and the name to record
// for them. Both are empty without a name, and for the default profile.
func profileRoles(l *config.Loaded, name string) (string, config.RoleOverrides, error) {
	if own, _ := l.DefaultProfile(); name == "" || name == own {
		return "", nil, nil
	}
	if p := l.Config.Profiles[name]; p != nil {
		return name, p.Roles, nil
	}
	return "", nil, l.Config.UnknownProfile(name)
}

// recordHarnesses adds the harness to each role in roles that has only a model,
// since a model only suits its harness. The models are those given on the command
// line, or else a profile's. roles must have the coordinator's harness.
func recordHarnesses(l *config.Loaded, roles, given config.RoleOverrides) {
	for _, role := range config.RoleNames {
		r := roles[role]
		_, hasModel := r["model"]
		_, hasHarness := r["harness"]
		if !hasModel || hasHarness {
			continue
		}
		_, isGiven := given[role]["model"]
		own := l.OwnHarness(role, roles)
		// The profile chose its model for the harness without MH_SET and --set. A
		// role that follows the coordinator goes by the harness recorded for that.
		if isGiven || cmp.Or(own, roles["coordinator"]["harness"]) == l.FileHarness(role, roles) {
			r["harness"] = own
			continue
		}
		delete(r, "model")
		if len(r) == 0 {
			delete(roles, role)
		}
	}
}

// sharedHarness returns the harness that the coordinator and the reviewer both
// run in, or "" if they run in different ones or the type has no reviewer.
func sharedHarness(l *config.Loaded, t *tasktype.Type) string {
	if h := l.Config.Roles.Coordinator.Harness; t.HasRole("reviewer") && h == l.Config.RoleHarness("reviewer") {
		return h
	}
	return ""
}

// RoleLine says what a role of a new task runs on.
type RoleLine struct{ Role, Text string }

// changedRoles describes the roles of the type that a new task's profile and --role
// changed. l is the config without them, and merged has them.
func changedRoles(l, merged *config.Loaded, t *tasktype.Type) []RoleLine {
	var lines []RoleLine
	for _, role := range t.Roles {
		if text := merged.DescribeRole(role); text != l.DescribeRole(role) {
			lines = append(lines, RoleLine{role, text})
		}
	}
	return lines
}

// ChangeOptions are the inputs of `mh task roles` (design M2.5 §12), and of `mh
// task run` with role flags. They apply in the order of the fields.
type ChangeOptions struct {
	Profile string   // replaces what's recorded, the default profile too; "" keeps it
	Reset   []string // roles that go back to the task's default profile, or else the config's
	Roles   config.RoleOverrides
	// CheckHarness is called before the coordinator's recorded harness changes.
	// An error from it refuses the change.
	CheckHarness func() error
	// CheckLaunch, if set, is called with the config that has the new roles, once
	// they're checked and before they're saved. An error from it refuses the change.
	CheckLaunch func(merged *config.Loaded) error
}

// RoleChange says what a role ran on before a change, and what it runs on now.
type RoleChange struct{ Role, Old, New string }

// ChangeResult is the outcome of ChangeRoles.
type ChangeResult struct {
	File    *File // what's recorded now
	Changed bool  // false if that was recorded already; then the fields below aren't set
	// Old has the config with the roles from before, also if they weren't valid.
	Old, New *config.Loaded
	// OldHarness is the coordinator's harness from before, if it changed.
	OldHarness string
	// Roles has the roles of the task's type whose description changed, which can be none.
	Roles         []RoleChange
	SharedHarness string // as in NewResult
	Warnings      []string
}

// CoordinatorChanged reports whether the coordinator's description changed.
func (r *ChangeResult) CoordinatorChanged() bool {
	return slices.ContainsFunc(r.Roles, func(c RoleChange) bool { return c.Role == "coordinator" })
}

// OthersChanged reports whether the description of a role other than the
// coordinator changed.
func (r *ChangeResult) OthersChanged() bool {
	return slices.ContainsFunc(r.Roles, func(c RoleChange) bool { return c.Role != "coordinator" })
}

var errUnchanged = errors.New("unchanged")

// ChangeRoles changes the roles that a managed task records. The roles recorded
// so far may be invalid. After an error, nothing has changed.
func ChangeRoles(ctx context.Context, l *config.Loaded, taskDir string, o ChangeOptions) (*ChangeResult, error) {
	res := &ChangeResult{}
	var from events.RecordedRoles
	err := Update(taskDir, func(f *File) error {
		res.File = f
		from = recordedRoles(f)
		changed, err := changedOverrides(l, taskDir, f, o)
		if err != nil {
			return err
		}
		if sameRoles(l, f, changed) {
			return errUnchanged
		}
		if res.New, err = withRoles(ctx, Base(l, taskDir, changed), f.nameIn(taskDir), f.TaskType(), changed.Roles); config.CutShort(err) {
			return fmt.Errorf("the roles for %s weren't fully checked:\n%w", f.nameIn(taskDir), err)
		} else if err != nil {
			return fmt.Errorf("invalid roles for %s:\n%w", f.nameIn(taskDir), err)
		}
		if res.Old, _ = Config(ctx, l, taskDir, f); res.Old == nil {
			res.Old = l
		}
		if old := f.Roles["coordinator"]["harness"]; old != changed.Roles["coordinator"]["harness"] {
			res.OldHarness = old
			if err := o.CheckHarness(); err != nil {
				return err
			}
		}
		if o.CheckLaunch != nil {
			if err := o.CheckLaunch(res.New); err != nil {
				return err
			}
		}
		*f = *changed
		return nil
	})
	if errors.Is(err, errUnchanged) {
		return res, nil
	} else if err != nil {
		return nil, err
	}
	res.Changed = true
	t := res.File.TaskType()
	for _, role := range t.Roles {
		if before, after := res.Old.DescribeRole(role), res.New.DescribeRole(role); before != after {
			res.Roles = append(res.Roles, RoleChange{role, before, after})
		}
	}
	res.SharedHarness = sharedHarness(res.New, t)
	logWarning(&res.Warnings, taskDir, res.File.FullName, events.RolesChanged,
		events.RolesChangedData{From: from, To: recordedRoles(res.File)})
	return res, nil
}

func recordedRoles(f *File) events.RecordedRoles {
	r := events.RecordedRoles{Profile: f.Profile, Roles: f.Roles}
	if d := f.DefaultProfile; d != nil {
		r.DefaultProfile = &events.RecordedProfile{Name: d.Name, Roles: d.Roles}
	}
	return r
}

// sameRoles reports whether two versions of a task.toml record the same about roles.
func sameRoles(l *config.Loaded, a, b *File) bool {
	same := func(a, b config.RoleOverrides) bool {
		return maps.EqualFunc(l.Override(a, nil), l.Override(b, nil), maps.Equal)
	}
	da, db := a.DefaultProfile, b.DefaultProfile
	if (da == nil) != (db == nil) || da != nil && (da.Name != db.Name || !same(da.Roles, db.Roles)) {
		return false
	}
	return a.Profile == b.Profile && same(a.Roles, b.Roles)
}

// changedOverrides returns a copy of f, taskDir's task.toml, that records other
// roles. It doesn't check the result.
func changedOverrides(l *config.Loaded, taskDir string, f *File, o ChangeOptions) (*File, error) {
	base, profile, defaultProfile := f.Roles, f.Profile, f.DefaultProfile
	if o.Profile == "" {
		l = Base(l, taskDir, f)
	} else {
		var err error
		if profile, base, err = profileRoles(l, o.Profile); err != nil {
			return nil, err
		}
		defaultProfile = copyDefault(l)
		if profile == "" { // the default profile, which names the harness itself
			base = config.RoleOverrides{"coordinator": {"harness": defaultProfile.Roles["coordinator"]["harness"]}}
		}
	}
	baseHarness, named := base["coordinator"]["harness"]
	configHarness := l.Harness("coordinator", nil)

	kept, over := l.Override(base, nil), l.Override(o.Roles, nil)
	for _, role := range o.Reset {
		delete(kept, role)
	}
	reset := slices.Contains(o.Reset, "coordinator")
	if reset && named {
		// The other roles' models were chosen for this one, so Override has to compare with it.
		kept.Set("coordinator", "harness", baseHarness)
	}
	if _, given := over["coordinator"]["harness"]; !given && (reset || !named) {
		over.Set("coordinator", "harness", configHarness)
	}
	roles := l.Override(kept, over)

	if o.Profile != "" {
		recordHarnesses(l, roles, o.Roles)
	} else {
		// Only for the models given now: the rest stays as it was recorded.
		for role, keys := range o.Roles {
			_, hasModel := keys["model"]
			if _, hasHarness := roles[role]["harness"]; hasModel && !hasHarness {
				roles.Set(role, "harness", l.OwnHarness(role, roles))
			}
		}
	}

	if onlyHarness(roles) {
		// Unless that's all the profile has, nothing is left of it.
		if !named {
			baseHarness = configHarness
		}
		if !onlyHarness(base) || roles["coordinator"]["harness"] != baseHarness {
			profile = ""
		}
	}
	changed := *f
	changed.Profile, changed.DefaultProfile, changed.Roles = profile, defaultProfile, roles
	return &changed, nil
}

// onlyHarness reports whether roles has nothing but the coordinator's harness.
func onlyHarness(roles config.RoleOverrides) bool {
	for role, keys := range roles {
		for key := range keys {
			if role != "coordinator" || key != "harness" {
				return false
			}
		}
	}
	return true
}

// checkRoles returns an error if o gives a profile or roles other than those f
// records. taskDir is only for the message.
func checkRoles(taskDir string, f *File, o NewOptions) error {
	var diffs []string
	recordedProfile, recorded := f.Profile, "no profile is recorded"
	if f.Profile != "" {
		recorded = fmt.Sprintf("the recorded profile is %q", f.Profile)
	} else if d := f.DefaultProfile; d != nil {
		recordedProfile, recorded = d.Name, fmt.Sprintf("only the default profile, %q, is recorded", d.Name)
	}
	if o.Profile != "" && o.Profile != recordedProfile {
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
	return fmt.Errorf("%s has other roles; mh task roles %s changes them (nothing was changed):\n  %s",
		FilePath(taskDir), f.nameIn(taskDir), strings.Join(diffs, "\n  "))
}
