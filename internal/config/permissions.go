package config

import (
	"fmt"
	"slices"
)

// Names in argv, after an @, that stand for an adapter's own lists. No group can have them.
const (
	ArgAccess   = "access"
	ArgReadOnly = "read_only"
)

// Group returns the arguments that @name in argv stands for: an adapter's list
// for permissions, its read-only list, or a group.
func (h *Headless) Group(name, permissions string) (args []string, ok bool) {
	switch name {
	case ArgAccess:
		args = h.Access.args(permissions)
		return args, args != nil
	case ArgReadOnly:
		return h.ReadOnly, h.ReadOnly != nil
	}
	args, ok = h.Groups[name]
	return args, ok
}

func (a Access) args(permissions string) []string {
	switch permissions {
	case PermissionsAuto:
		return a.Auto
	case PermissionsFull:
		return a.Full
	}
	return nil
}

// Offers reports whether a process can run with a value of permissions, which
// takes a list for it, maybe an empty one, and @access in argv. Nil-safe.
func (h *Headless) Offers(permissions string) bool {
	return h != nil && h.Access.args(permissions) != nil && h.placesAccess()
}

func (h *Headless) placesAccess() bool { return slices.Contains(h.Argv, "@"+ArgAccess) }

// defaultPermissions returns what a role runs with if permissions is unset: the
// first that its harness offers.
func defaultPermissions(role string) []string {
	if role == roleBuilder {
		return []string{PermissionsFull, PermissionsAuto}
	}
	return []string{PermissionsAuto, PermissionsFull}
}

// UsualPermissions returns what a role runs with if permissions is unset and its
// harness offers every value.
func UsualPermissions(role string) string { return defaultPermissions(role)[0] }

// Permissions returns what a role runs with as a process, and where that's from,
// as in Sources. The value is empty if only the harness's argv decides.
func (l *Loaded) Permissions(role string) (value, source string) {
	if v := l.Config.Role(role).Permissions; v != "" {
		return v, l.Sources[KeyPath("roles", role, "permissions")]
	}
	if h := l.Config.Harnesses[l.Config.RoleHarness(role)]; h != nil {
		for _, v := range defaultPermissions(role) {
			if h.Headless.Offers(v) {
				return v, SourceDefault
			}
		}
	}
	return "", SourceDefault
}

// describePermissions completes DescribeRole for a process.
func (l *Loaded) describePermissions(role string) string {
	value, source := l.Permissions(role)
	usual, harness := UsualPermissions(role), l.Config.RoleHarness(role)
	switch {
	case value == "":
		return "with the permissions that the argv of " + harness + " sets"
	case value != usual && source == SourceDefault:
		return fmt.Sprintf("with %s permissions, since %s doesn't offer %s", value, harness, usual)
	}
	return "with " + value + " permissions"
}

// permissionsFault returns why a role can't be a process with its permissions in
// a headless harness, or "". It leaves out what's an error of the harness itself
// or of the value.
func (l *Loaded) permissionsFault(role, harness string) string {
	h := l.Config.Harnesses[harness].Headless
	value, _ := l.Permissions(role)
	fault := "can't be a separate process"
	switch value {
	case PermissionsAuto, PermissionsFull:
		if h.Offers(value) {
			return ""
		}
		fault += fmt.Sprintf(" with permissions = %q", value)
	case "":
		if role != roleBuilder {
			return ""
		}
		value = PermissionsFull // the one to add
	default:
		return ""
	}

	key := func(k ...string) string { return KeyPath(append([]string{"harnesses", harness, "headless"}, k...)...) }
	hasAny := h.Access.Auto != nil || h.Access.Full != nil
	switch {
	case len(h.Argv) == 0 || h.placesAccess() && !hasAny:
		return ""
	case h.placesAccess():
		return fmt.Sprintf("%s, since %q has no %s", fault, harness, key(ArgAccess, value))
	}
	fault += fmt.Sprintf(", since the argv of %q has no @access; add it to %s", harness, key("argv"))
	if h.Access.args(value) == nil {
		fault += ", and its arguments as " + key(ArgAccess, value)
	}
	return fault
}
