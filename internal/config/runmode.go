package config

import (
	"fmt"
	"slices"
	"strings"
)

// RunMode is how a builder, explorer or reviewer runs (design M2.5 §5.2).
type RunMode struct {
	As  string // RunSubagent or RunProcess; any other value of run_as is an error
	Why string // completes "as a subagent (…)"
}

func (m RunMode) String() string {
	as := "as a subagent"
	if m.As == RunProcess {
		as = "as a separate process"
	}
	return as + " (" + m.Why + ")"
}

// RunModeOf returns the run mode of a role other than the coordinator from its
// run_as, the harness it runs in, and the coordinator's.
func RunModeOf(runAs, harness, coordinator string) RunMode {
	switch {
	case runAs != "":
		return RunMode{As: runAs, Why: "set by run_as"}
	case harness != coordinator:
		return RunMode{As: RunProcess, Why: "another harness than the coordinator's"}
	case !interactive[coordinator].Subagents:
		return RunMode{As: RunProcess, Why: coordinator + " has no subagents"}
	}
	return RunMode{As: RunSubagent, Why: "the coordinator's harness"}
}

// RunMode returns how a role other than the coordinator runs.
func (l *Loaded) RunMode(role string) RunMode {
	c := l.Config
	return RunModeOf(c.Role(role).RunAs, c.RoleHarness(role), c.Roles.Coordinator.Harness)
}

// RunModeWith is RunMode when roles is the task layer.
func (l *Loaded) RunModeWith(role string, roles RoleOverrides) RunMode {
	layers := l.withLayer(roles)
	runAs, _ := lookup(layers, "roles", role, "run_as")
	s, _ := runAs.(string)
	return RunModeOf(s, effectiveHarness(layers, role), effectiveHarness(layers, roleCoordinator))
}

// roleFault returns why a role can't run as configured, if it can't, with the
// settings that lead to that. It leaves out invalid harnesses, also a
// coordinator's that the role follows, which are errors of their own. prefix goes
// before the key of a role that the message says to set, as in validator.
func (l *Loaded) roleFault(role, prefix string) *KeyError {
	c := l.Config
	r, mode := c.Role(role), l.RunMode(role)
	harness, coordinator := c.RoleHarness(role), c.Roles.Coordinator.Harness
	ch, ok := interactive[coordinator]

	setting := func(value string, path ...string) Setting {
		key := KeyPath(path...)
		return Setting{key, value, l.Sources[key]}
	}
	own, runAs := setting(r.Harness, "roles", role, "harness"), setting(r.RunAs, "roles", role, "run_as")
	coordinators := setting(coordinator, "roles", roleCoordinator, "harness")
	fault := func(message string, settings ...Setting) *KeyError {
		settings = slices.DeleteFunc(settings, func(s Setting) bool { return s.Source == "" })
		return &KeyError{Key: KeyPath("roles", role), Message: message, Role: role, Settings: settings}
	}

	switch {
	case c.Harnesses[harness] == nil && !IsInteractive(harness) || !ok && r.Harness == "":
		return nil
	case mode.As == RunProcess:
		settings := []Setting{own, runAs}
		if r.Harness == "" || r.RunAs == "" && harness != coordinator {
			settings = append(settings, coordinators)
		}
		if !c.Harnesses[harness].IsHeadless() {
			return fault(fmt.Sprintf("can't be a separate process, since %q isn't headless", harness), settings...)
		}
		if message := l.permissionsFault(role, harness); message != "" {
			settings = append([]Setting{setting(r.Permissions, "roles", role, "permissions")}, settings...)
			return fault(message, settings...)
		}
	case mode.As != RunSubagent || !ok:
		return nil
	case harness != coordinator:
		return fault(fmt.Sprintf("can't be a subagent, since it runs in %q and the coordinator in %q", harness, coordinator), own, runAs, coordinators)
	case !ch.Subagents:
		return fault(fmt.Sprintf("can't be a subagent, since %q has none", harness), own, runAs, coordinators)
	default:
		model := c.ResolveModel(r.Model)
		if model == "" {
			break // the coordinator's
		}
		if _, err := ch.Rule(model); err != nil {
			alias := c.AliasKey(r.Model)
			message := fmt.Sprintf("can't be a subagent, since its model %q %v", model, err)
			if c.Harnesses[harness].IsHeadless() && !ch.SameModels {
				message += fmt.Sprintf("; for another model, set %s = %q", prefix+KeyPath("roles", role, "run_as"), RunProcess)
			}
			return fault(message,
				setting(r.Model, "roles", role, "model"), Setting{alias, model, l.Sources[alias]}, own, runAs, coordinators)
		}
	}
	return nil
}

// DescribeRole says which harness, model and effort a role runs with, how, and a
// process's permissions.
func (l *Loaded) DescribeRole(role string) string {
	r := l.Config.Role(role)
	model, mode := "its default model", ""
	if role != roleCoordinator {
		m := l.RunMode(role)
		mode = m.String()
		if m.As == RunSubagent {
			model = "the coordinator's model"
		} else {
			mode += ", " + l.describePermissions(role)
		}
	}
	if resolved := l.Config.ResolveModel(r.Model); resolved != "" {
		model = "model " + resolved
		if resolved != r.Model {
			model += " (alias " + r.Model + ")"
		}
	} else if l.Config.Models[r.Model].table { // it can still have needs
		model += " (alias " + r.Model + ")"
	}
	harness := l.Config.RoleHarness(role)
	if harness == "" { // an invalid config
		return "no harness"
	}
	parts := []string{harness, model}
	if r.Effort != "" {
		parts = append(parts, "effort "+r.Effort)
	}
	if mode != "" {
		parts = append(parts, mode)
	}
	return strings.Join(parts, ", ")
}
