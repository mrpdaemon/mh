// Package fx is the built-in fx harness (design M2.5 §9.2): the coordinator's
// launch command and the files fx reads from the task folder. A stable fx has no
// hooks, so mh has no record of its sessions.
package fx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/transcript"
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

// WriteTaskFiles writes the skill and the agent profiles, which fx reads from
// the task folder. Other files in .agents and .fx are the user's.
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
	return res, errors.Join(err, fixedErr)
}

// CheckTaskFiles never warns, since every file it checks is mh's.
func (Harness) CheckTaskFiles(ctx context.Context, l *config.Loaded, in harness.Launch) (stale []string, warnings []harness.FileWarning, err error) {
	files := fixedFiles()
	profiles, _, err := renderProfiles(ctx, l, in)
	if err != nil {
		err = fmt.Errorf("checking fx's subagent profiles: %w", err)
	}
	maps.Copy(files, profiles)
	return harness.StaleFiles(in.TaskDir, files), nil, err
}

func (Harness) GeneratedFiles(ctx context.Context, l *config.Loaded, in harness.Launch) (map[string][]byte, error) {
	files := fixedFiles()
	for rel := range Profiles(harness.EverySubagent()) {
		files[rel] = nil
	}
	profiles, _, err := renderProfiles(ctx, l, in)
	maps.Copy(files, profiles)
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

// ContinueCommand always fails. fx -c isn't an alternative: it goes on with a
// turn that was cut off before the user has said anything.
func (Harness) ContinueCommand(_ *config.Loaded, in harness.Launch, _ []harness.Conversation, _ []string) ([]string, error) {
	return nil, fmt.Errorf("nothing to continue: mh has no record of fx's conversations; "+
		"mh task run %s starts a new conversation from the task's files", in.Task)
}

// FirstReplied finds none, since mh can't read fx's conversations.
func (Harness) FirstReplied(string, []harness.Conversation) (*harness.Conversation, error) {
	return nil, nil
}

var errUnreadable = errors.New("mh can't read fx's conversations; `fx sessions` lists them in the folder they ran in")

func (Harness) FindTranscript(string, harness.Conversation, ...string) (*harness.Conversation, error) {
	return nil, errUnreadable
}

func (Harness) Condense(io.Reader) (*transcript.Transcript, error) { return nil, errUnreadable }
