package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// RunMode is how a builder, explorer or reviewer runs (design M2.5 §5.2).
type RunMode struct {
	As  string // RunSubagent or RunProcess; any other value of run_as is an error
	Why string // completes "as a subagent (…)"
	// Pending says what mh can't do yet for this mode. It's empty if the role can run.
	Pending string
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
func RunModeOf(role, runAs, harness, coordinator string) RunMode {
	return notYet(role, runAs, deriveRunMode(runAs, harness, coordinator))
}

func deriveRunMode(runAs, harness, coordinator string) RunMode {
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

// notYet adapts a run mode to what mh can do so far. Builders and explorers as
// processes come with design M2.5's item AI, reviewers as subagents with AJ.
func notYet(role, runAs string, mode RunMode) RunMode {
	switch {
	case pendingAllowed:
	case role != roleReviewer && mode.As == RunProcess:
		mode.Pending = ProcessPending(role)
	case role == roleReviewer && runAs == RunSubagent:
		mode.Pending = "mh can't run the reviewer as a subagent yet"
	case role == roleReviewer && mode.As == RunSubagent:
		return RunMode{As: RunProcess, Why: "mh can't run reviewers as subagents yet"}
	}
	return mode
}

// ProcessPending says that a builder or explorer can't be a process yet.
func ProcessPending(role string) string {
	return fmt.Sprintf("mh can't run the %s as a separate process yet", role)
}

var pendingAllowed bool

// AllowPending makes mh take every run mode as one it can do, and returns a
// function that ends that. For tests.
func AllowPending() (restore func()) {
	pendingAllowed = true
	return func() { pendingAllowed = false }
}

// RunMode returns how a role other than the coordinator runs.
func (l *Loaded) RunMode(role string) RunMode {
	c := l.Config
	return RunModeOf(role, c.Role(role).RunAs, c.RoleHarness(role), c.Roles.Coordinator.Harness)
}

// RunModeWith is RunMode when roles is the task layer.
func (l *Loaded) RunModeWith(role string, roles RoleOverrides) RunMode {
	layers := l.withLayer(roles)
	runAs, _ := lookup(layers, "roles", role, "run_as")
	s, _ := runAs.(string)
	return RunModeOf(role, s, effectiveHarness(layers, role), effectiveHarness(layers, roleCoordinator))
}

// CheckRunnable returns an error for each role that's configured to run in a way
// that mh can't do yet. The config is valid all the same, so only what starts a
// coordinator needs this.
func (l *Loaded) CheckRunnable() error {
	var errs []error
	for _, role := range RoleNames[1:] {
		if err := l.PendingError(role); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// PendingError returns CheckRunnable's error for one role, or nil.
func (l *Loaded) PendingError(role string) *KeyError {
	if ke, pending := l.roleFault(role); pending {
		return ke
	}
	return nil
}

// roleFault returns why a role can't run as configured, if it can't, with the
// settings that lead to that. pending means that the config is valid, but mh
// can't do it yet. It leaves out invalid harnesses, also a coordinator's that the
// role follows, which are errors of their own.
func (l *Loaded) roleFault(role string) (ke *KeyError, pending bool) {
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
		return nil, false
	case mode.As == RunProcess:
		if !c.Harnesses[harness].IsHeadless() {
			settings := []Setting{own, runAs}
			if r.Harness == "" || r.RunAs == "" && harness != coordinator {
				settings = append(settings, coordinators)
			}
			return fault(fmt.Sprintf("can't be a separate process, since %q isn't headless", harness), settings...), false
		}
	case mode.As != RunSubagent || !ok:
		return nil, false
	case harness != coordinator:
		return fault(fmt.Sprintf("can't be a subagent, since it runs in %q and the coordinator in %q", harness, coordinator), own, runAs, coordinators), false
	case !ch.Subagents:
		return fault(fmt.Sprintf("can't be a subagent, since %q has none", harness), own, runAs, coordinators), false
	default:
		model := c.ResolveModel(r.Model)
		if model == "" && role == roleReviewer {
			break // a reviewer's model is optional
		}
		if _, err := ch.Rule(model); err != nil {
			alias := c.AliasKey(r.Model)
			return fault(fmt.Sprintf("can't be a subagent, since its model %q %v", model, err),
				setting(r.Model, "roles", role, "model"), Setting{alias, model, l.Sources[alias]}, own, runAs, coordinators), false
		}
	}
	if mode.Pending == "" {
		return nil, false
	}
	if harness == coordinator && ch.Subagents {
		return fault(mode.Pending, runAs), true
	}
	return fault(mode.Pending, own, runAs, coordinators), true
}

// DescribeRole says which harness, model and effort a role runs with, and how.
func (l *Loaded) DescribeRole(role string) string {
	r := l.Config.Role(role)
	model, mode := "its default model", ""
	if role != roleCoordinator {
		m := l.RunMode(role)
		mode = m.String()
		if m.As == RunSubagent {
			model = "the coordinator's model"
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
	parts := []string{l.Config.RoleHarness(role), model}
	if r.Effort != "" {
		parts = append(parts, "effort "+r.Effort)
	}
	if mode != "" {
		parts = append(parts, mode)
	}
	return strings.Join(parts, ", ")
}
