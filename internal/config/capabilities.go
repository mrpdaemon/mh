package config

import (
	"errors"
	"slices"
	"strings"
)

// ModelRule turns a resolved builder or explorer model into the name the
// harness's subagents take. The error completes the sentence `"<model>" …`.
type ModelRule func(model string) (string, error)

// InteractiveHarness is the capability entry of a harness mh can launch a
// coordinator in.
type InteractiveHarness struct {
	Rule ModelRule
	// Command is the harness's executable.
	Command string
	// DefaultModel is for roles moved to this harness without a model. Empty
	// means the harness's own default.
	DefaultModel string
	// ReportsSessions means mh has hooks in the harness that record its sessions.
	ReportsSessions bool
}

var interactive = map[string]InteractiveHarness{
	HarnessClaudeCode: {Rule: claudeSubagentModel, Command: "claude", DefaultModel: "opus", ReportsSessions: true},
	HarnessAgy:        {Rule: agySubagentModel, Command: "agy", ReportsSessions: true},
}

// IsInteractive reports whether mh can run the coordinator in the harness.
func IsInteractive(name string) bool {
	_, ok := interactive[name]
	return ok
}

// ReportsSessions reports whether mh knows the harness's sessions. When it
// doesn't, having no session records says nothing about the coordinator.
func ReportsSessions(name string) bool { return interactive[name].ReportsSessions }

// InteractiveCommand returns the executable of an interactive harness.
func InteractiveCommand(name string) string { return interactive[name].Command }

// DefaultModel returns the model for roles moved to an interactive harness.
// Empty means the harness's own default.
func DefaultModel(harness string) string { return interactive[harness].DefaultModel }

// InteractiveHarnesses returns the interactive harnesses' names, sorted.
func InteractiveHarnesses() []string { return sortedKeys(interactive) }

// RegisterInteractive adds an interactive harness and returns a function that
// removes it. For tests.
func RegisterInteractive(name string, h InteractiveHarness) (remove func()) {
	if IsInteractive(name) {
		panic("config: interactive harness " + name + " is already registered")
	}
	interactive[name] = h
	return func() { delete(interactive, name) }
}

// IsHeadless reports whether the harness has a headless table. Nil-safe.
func (h *Harness) IsHeadless() bool { return h != nil && h.Headless != nil }

// Claude model families, the only model names Claude Code subagents accept.
var claudeFamilies = []string{"opus", "sonnet", "haiku", "fable"}

// ClaudeFamily reduces a family name or a claude-<family>-… model ID to its
// family. It reports false for anything else.
func ClaudeFamily(model string) (string, bool) {
	if slices.Contains(claudeFamilies, model) {
		return model, true
	}
	rest, ok := strings.CutPrefix(model, "claude-")
	if !ok {
		return "", false
	}
	family, version, ok := strings.Cut(rest, "-")
	if !ok || version == "" || !slices.Contains(claudeFamilies, family) {
		return "", false
	}
	return family, true
}

func claudeSubagentModel(model string) (string, error) {
	family, ok := ClaudeFamily(model)
	if !ok {
		return "", errors.New("isn't a Claude model; Claude Code subagents take " +
			strings.Join(claudeFamilies, ", ") + ", or an ID like claude-<family>-…")
	}
	return family, nil
}

// Models an agy agent file may name. agy silently drops an agent whose file
// names anything else, gemini-… IDs included.
var agyModels = []string{"inherit", "flash_lite", "flash", "pro"}

func agySubagentModel(model string) (string, error) {
	if model == "" || slices.Contains(agyModels, model) {
		return model, nil
	}
	return "", errors.New("isn't a model agy subagents take; use " + strings.Join(agyModels, ", ") +
		", or an empty value for the coordinator's model")
}
