// Package fx is the built-in fx harness (design M2.5 §9.2): the coordinator's
// launch command and the files fx reads from the task folder. Only fx's dev channel
// has hooks, so with a stable fx, mh has no record of its sessions. The package tells
// config which of the two is installed.
package fx

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
)

const (
	skillName = "mh-new-task"
	// NewTaskCommand runs the generated skill.
	NewTaskCommand = "$" + skillName
)

// Harness runs the coordinator in fx.
type Harness struct{}

var _ harness.Interactive = Harness{}

func (Harness) Name() string { return config.HarnessFx }

func (Harness) NewTaskCommand() string { return NewTaskCommand }

// Prepare does nothing: all of fx's files are in the task folder.
func (Harness) Prepare(context.Context, *config.Loaded, harness.Launch) error { return nil }

// WriteTaskFiles writes the skill, the agent profiles and the hooks, which fx reads
// from the task folder. Other files in .agents and .fx are the user's.
func (Harness) WriteTaskFiles(ctx context.Context, l *config.Loaded, in harness.Launch) (harness.TaskFiles, error) {
	profiles, warnings, err := renderProfiles(ctx, l, in)
	res := harness.TaskFiles{Warnings: warnings}
	if err == nil {
		var replaced []string
		var warning string
		replaced, warning, err = harness.WriteFiles(in.TaskDir, profiles)
		res.DefinitionsChanged = len(replaced) > 0
		res.Warn(warning)
	}
	if err != nil {
		err = fmt.Errorf("generating fx's subagent profiles: %w", err)
	}
	// Even if the profiles failed, since a running session goes on without them.
	_, warning, fixedErr := harness.WriteFiles(in.TaskDir, fixedFiles())
	res.Warn(warning)
	if fixedErr != nil {
		fixedErr = fmt.Errorf("generating fx's skill and %s profile: %w", RunnerAgent, fixedErr)
	}
	hooksErr := writeHooks(ctx, in, &res)
	if hooksErr != nil {
		hooksErr = fmt.Errorf("generating fx's hooks: %w", hooksErr)
	}
	return res, errors.Join(err, fixedErr, hooksErr)
}

// CheckTaskFiles warns only about the hook file, since the others are all mh's.
func (Harness) CheckTaskFiles(ctx context.Context, l *config.Loaded, in harness.Launch) (stale []string, warnings []harness.FileWarning, err error) {
	files := fixedFiles()
	profiles, _, err := renderProfiles(ctx, l, in)
	if err != nil {
		err = fmt.Errorf("checking fx's subagent profiles: %w", err)
	}
	maps.Copy(files, profiles)
	stale = harness.StaleFiles(in.TaskDir, files)
	if in.InHook { // only fx could say whether it wants the hook file
		return stale, nil, err
	}
	list, c := listHooks(ctx, in.TaskDir), hooksCheck{}
	switch list.state {
	case Unknown:
	case Unsupported:
		c.stale = ownsHooks(in.TaskDir) // WriteTaskFiles removes it
	default:
		c = checkHooks(in.TaskDir)
	}
	if c.warning != "" {
		warnings = append(warnings, harness.FileWarning{Text: c.warning, Unreadable: c.unreadable, Fix: moveHooks})
	}
	if c.stale && list.keep(in, c) == "" {
		stale = append(stale, hooksFile)
		slices.Sort(stale)
	}
	return stale, warnings, err
}

func (Harness) GeneratedFiles(ctx context.Context, l *config.Loaded, in harness.Launch) (map[string][]byte, error) {
	files := fixedFiles()
	for rel := range Profiles(harness.EverySubagent()) {
		files[rel] = nil
	}
	profiles, _, err := renderProfiles(ctx, l, in)
	maps.Copy(files, profiles)
	if in.InHook || ownsHooks(in.TaskDir) || HookState(ctx, in.TaskDir) != Unsupported {
		files[hooksFile] = []byte(hooks)
	}
	return files, err
}

func renderProfiles(ctx context.Context, l *config.Loaded, in harness.Launch) (files map[string][]byte, warnings []string, err error) {
	agents, warnings, err := harness.LoadSubagents(ctx, l, in)
	if err != nil {
		return nil, warnings, err
	}
	return Profiles(agents), warnings, nil
}

// Command returns the coordinator's argv. The effort doesn't depend on a model:
// fx applies it to its default model too.
func (Harness) Command(l *config.Loaded, in harness.Launch) ([]string, error) {
	argv := []string{"fx"}
	role := l.Config.Roles.Coordinator
	if m := l.Config.ResolveModel(role.Model); m != "" {
		argv = append(argv, "--model", m)
	}
	if role.Effort != "" {
		argv = append(argv, "--effort", role.Effort)
	}
	if h := l.Config.Harnesses[config.HarnessFx]; h != nil {
		argv = append(argv, h.LaunchArgs...)
	}
	return append(argv, harness.InitialPrompt(NewTaskCommand, in.Source)), nil
}

// ContinueCommand reopens the first of earlier in which the model has replied,
// unless fx would go on with it before the user has said anything.
func (h Harness) ContinueCommand(l *config.Loaded, in harness.Launch, earlier []harness.Conversation, _ []string) ([]string, error) {
	c, err := h.FirstReplied(in.TaskDir, earlier)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, fmt.Errorf("nothing to continue: mh has no record of an earlier fx conversation in this task with a reply; "+
			"mh task run %s starts a new conversation from the task's files", in.Task)
	}
	why, err := goesOn(c.Transcript)
	if err != nil {
		return nil, err
	}
	if why != "" {
		return nil, harness.StartAfresh(fmt.Sprintf("a new conversation starts from the task's files, since the last one, %s, %s", c.ID, why))
	}
	argv, err := h.Command(l, in)
	if err != nil {
		return nil, err
	}
	return append(argv[:len(argv)-1], "--resume", c.ID), nil // in place of the prompt
}
