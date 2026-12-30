package config

import (
	"errors"
	"slices"
	"strings"
)

// ModelRule turns a role's resolved model into the name the harness's subagents
// take. The error completes the sentence `"<model>" …`. A role without a model has
// the coordinator's, so the rule isn't asked.
type ModelRule func(model string) (string, error)

// InteractiveHarness is the capability entry of a harness mh can launch a
// coordinator in.
type InteractiveHarness struct {
	Rule ModelRule
	// Command is the harness's executable.
	Command string
	// Subagents means the harness can run other roles as the coordinator's subagents.
	Subagents bool
	// SubagentChoices are the models to offer for a subagent, if Rule takes none
	// that the harness lists.
	SubagentChoices []string
	// SubagentEffort means a subagent's definition can set its effort.
	SubagentEffort bool
	// SameModels means a separate process takes the same models as a subagent, so
	// it's no way around Rule.
	SameModels bool
	// ReportsSessions means mh has hooks in the harness that record its sessions.
	// Without them, there's no document history and no gate prompt either.
	ReportsSessions bool
	// NeedsProgress means the harness wakes the coordinator when a subagent's
	// command prints nothing for a while, so mh agent run has to print something.
	NeedsProgress bool
	// What else the hooks record: permission prompts, the end of a session, and
	// a turn that the user interrupts (harnesses design §8.5).
	ReportsPermissions, ReportsEnds, ReportsInterrupts bool
	// HooksOptional means that the four Reports fields hold only if the installed
	// harness applies mh's hooks, which RegisterHookProbe's func tells for a folder.
	HooksOptional bool
	// RestartsInPlace means the harness reports the same end of a session, with the
	// reason "exit", when it quits and when it restarts itself in its own process.
	RestartsInPlace bool
}

var interactive = map[string]InteractiveHarness{
	HarnessClaudeCode: {Rule: claudeSubagentModel, Command: "claude", Subagents: true, SubagentEffort: true,
		ReportsSessions: true, ReportsPermissions: true, ReportsEnds: true, ReportsInterrupts: true},
	HarnessAgy: {Rule: agySubagentModel, Command: "agy", Subagents: true, SubagentChoices: agyTiers, ReportsSessions: true},
	HarnessPi:  {Command: "pi", ReportsSessions: true, ReportsPermissions: true, ReportsEnds: true, ReportsInterrupts: true},
	HarnessFx: {Rule: fxSubagentModel, Command: "fx", Subagents: true, SubagentEffort: true, SameModels: true, NeedsProgress: true,
		ReportsSessions: true, ReportsPermissions: true, ReportsEnds: true, ReportsInterrupts: true, HooksOptional: true, RestartsInPlace: true},
}

// Hooks is what the installed harness does with mh's hooks in a folder.
type Hooks int

const (
	HooksNone      Hooks = iota // it has none, they're off, or mh can't tell
	HooksUntrusted              // it runs none there until the user trusts the folder
	HooksMissing                // it runs none there, since the user's own hook file has none of them
	HooksApply
)

var hookProbes = map[string]func(dir string) Hooks{}

// RegisterHookProbe sets what tells whether the installed harness applies mh's
// hooks in a folder, for one with HooksOptional. It's asked each time, but only when
// that matters. Without a probe, there are none. restore brings back the last one,
// for tests.
func RegisterHookProbe(name string, probe func(dir string) Hooks) (restore func()) {
	before := hookProbes[name]
	hookProbes[name] = probe
	return func() { hookProbes[name] = before }
}

func hooksIn(name, dir string) Hooks {
	if !interactive[name].HooksOptional {
		return HooksApply
	}
	if probe := hookProbes[name]; probe != nil {
		return probe(dir)
	}
	return HooksNone
}

// IsInteractive reports whether mh can run the coordinator in the harness.
func IsInteractive(name string) bool {
	_, ok := interactive[name]
	return ok
}

// HasSubagents reports whether the harness can run roles as the coordinator's subagents.
func HasSubagents(name string) bool { return interactive[name].Subagents }

// SameModels reports whether the harness's subagents take the same models as a
// separate process, so the ones that it lists.
func SameModels(harness string) bool { return interactive[harness].SameModels }

// ReportsSessions reports whether mh knows the harness's sessions in a task's folder,
// going by the installed harness. When it doesn't, having no session records says
// nothing about the coordinator.
func ReportsSessions(name, taskDir string) bool {
	return interactive[name].ReportsSessions && hooksIn(name, taskDir) == HooksApply
}

// HidesSessions reports whether mh can run the coordinator in the installed harness
// without having a record of its sessions in the task's folder.
func HidesSessions(name, taskDir string) bool {
	return IsInteractive(name) && !ReportsSessions(name, taskDir)
}

// NeedsTrust reports whether the harness only hides its sessions in the task's folder
// until the user trusts mh's hooks there.
func NeedsTrust(name, taskDir string) bool { return hooksIn(name, taskDir) == HooksUntrusted }

// MayHideSessions is HidesSessions for a coordinator that may already run: it can
// have started before the harness applied mh's hooks. So it doesn't ask which one
// is installed. A live record still shows that mh knows the coordinator.
func MayHideSessions(name string) bool {
	h, ok := interactive[name]
	return ok && (!h.ReportsSessions || h.HooksOptional)
}

// RestartsInPlace reports whether a session of the harness that ended with the reason
// "exit" may go on in the same process.
func RestartsInPlace(name string) bool { return interactive[name].RestartsInPlace }

// NeedsProgress reports whether mh agent run prints a line now and then for a
// coordinator in the harness.
func NeedsProgress(name string) bool { return interactive[name].NeedsProgress }

// Unreported returns what mh can't know about a coordinator's sessions in the
// installed harness, as plural nouns for a message. It's nil when nothing is missing,
// and for a harness that can't run a coordinator. It's about no task, so hooks that
// only wait for trust count.
func Unreported(harness string) []string {
	h, ok := interactive[harness]
	if !ok {
		return nil
	}
	if h.HooksOptional && hooksIn(harness, ".") == HooksNone {
		h.ReportsSessions, h.ReportsPermissions, h.ReportsEnds, h.ReportsInterrupts = false, false, false, false
	}
	var missing []string
	for _, c := range []struct {
		reported bool
		name     string
	}{
		{h.ReportsSessions, "sessions"},
		{h.ReportsPermissions, "permission prompts"},
		{h.ReportsInterrupts, "interrupts"},
		{h.ReportsEnds || !h.ReportsSessions, "session ends"}, // "sessions" covers them
	} {
		if !c.reported {
			missing = append(missing, c.name)
		}
	}
	return missing
}

// SubagentChoices returns the models to offer for a subagent of the harness, or
// nil if they are the ones it lists that its rule takes.
func SubagentChoices(name string) []string { return slices.Clone(interactive[name].SubagentChoices) }

// CheckSubagentModel returns why the harness's subagents don't take a resolved
// model, if they don't. The error completes a sentence, as ModelRule's.
func CheckSubagentModel(harness, model string) error {
	rule := interactive[harness].Rule
	if rule == nil || model == "" {
		return nil
	}
	_, err := rule(model)
	return err
}

// SubagentEffort reports whether the harness's subagents can have an effort of
// their own.
func SubagentEffort(name string) bool { return interactive[name].SubagentEffort }

// InteractiveCommand returns the executable of an interactive harness.
func InteractiveCommand(name string) string { return interactive[name].Command }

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

// UsesSession reports whether the adapter's argv passes {session}, directly or through a group.
func (h *Headless) UsesSession() bool {
	for _, a := range h.Argv {
		args := []string{a}
		if name, ok := strings.CutPrefix(a, "@"); ok {
			args = h.Groups[name]
		}
		for _, g := range args {
			if strings.Contains(g, "{session}") {
				return true
			}
		}
	}
	return false
}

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

// Claude Code's model aliases that aren't a family.
var claudeAliases = []string{"default", "best", "opusplan"}

// KnownModel reports whether a resolved model, with aliases already replaced,
// is one mh can tell the harness takes. Only Claude Code's names are known: for
// any other harness, and for an empty model, it's always true.
func KnownModel(harness, model string) bool {
	if harness != HarnessClaudeCode || model == "" {
		return true
	}
	// A context window suffix, as in opus[1m].
	if base, rest, ok := strings.Cut(model, "["); ok {
		window, closed := strings.CutSuffix(rest, "]")
		if !closed || window == "" || strings.ContainsAny(window, "[]") {
			return false
		}
		model = base
	}
	_, ok := ClaudeFamily(model)
	return ok || slices.Contains(claudeAliases, model)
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
var (
	agyTiers  = []string{"flash_lite", "flash", "pro"}
	agyModels = append([]string{"inherit"}, agyTiers...)
)

func agySubagentModel(model string) (string, error) {
	if model == "" || slices.Contains(agyModels, model) {
		return model, nil
	}
	return "", errors.New("isn't a model agy subagents take; use " + strings.Join(agyModels, ", ") +
		", or an empty value for the coordinator's model")
}

// fxSubagentModel only refuses the names that a role can have left over from a
// Claude Code or agy coordinator, since mh doesn't know fx's models. That includes
// any bare Claude ID: one with a dot in its version is spelled as fx does, but fx
// lists it with its provider.
func fxSubagentModel(model string) (string, error) {
	claude := model != "" && KnownModel(HarnessClaudeCode, model)
	if claude && strings.Contains(model, ".") && !strings.Contains(model, "[") {
		return "", errors.New("has no provider; write the model with it, as in anthropic/claude-opus-5.5")
	}
	if claude || slices.Contains(agyModels, model) {
		return "", errors.New("is another harness's model name; use an ID from `fx models`, such as <provider>/<model>, " +
			"or an empty value for the coordinator's model")
	}
	return model, nil
}
