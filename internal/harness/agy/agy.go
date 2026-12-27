// Package agy is the built-in agy harness (harnesses design §7): the
// coordinator's launch command, the files agy reads from the task folder, and
// the transcript reader.
package agy

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
)

const (
	skillName = "mh-new-task"
	// NewTaskCommand runs the generated skill.
	NewTaskCommand = "/" + skillName
)

// Harness runs the coordinator in agy.
type Harness struct{}

var _ harness.Interactive = Harness{}

func (Harness) Name() string { return config.HarnessAgy }

func (Harness) NewTaskCommand() string { return NewTaskCommand }

// Prepare does nothing: all of agy's files are in the task folder.
func (Harness) Prepare(context.Context, *config.Loaded, harness.Launch) error { return nil }

// WriteTaskFiles writes agy's customizations, which it reads from the task
// folder. Other files in .agents are the user's.
func (Harness) WriteTaskFiles(ctx context.Context, l *config.Loaded, in harness.Launch) (harness.TaskFiles, error) {
	defs, warnings, err := renderDefinitions(ctx, l, in)
	res := harness.TaskFiles{Warnings: warnings}
	if err == nil {
		var replaced []string
		var warning string
		replaced, warning, err = harness.WriteFiles(in.TaskDir, defs)
		res.DefinitionsChanged = len(replaced) > 0
		res.Warn(warning)
	}
	if err != nil {
		err = fmt.Errorf("generating agy's subagent definitions: %w", err)
	}
	// Even if the definitions failed, since a running session goes on without them.
	_, warning, fixedErr := harness.WriteFiles(in.TaskDir, fixedFiles())
	res.Warn(warning)
	if fixedErr != nil {
		fixedErr = fmt.Errorf("generating agy's hooks and skill: %w", fixedErr)
	}
	return res, errors.Join(err, fixedErr)
}

// CheckTaskFiles never warns, since every file it checks is mh's.
func (Harness) CheckTaskFiles(ctx context.Context, l *config.Loaded, in harness.Launch) (stale []string, warnings []harness.FileWarning, err error) {
	files := fixedFiles()
	defs, _, err := renderDefinitions(ctx, l, in)
	if err != nil {
		err = fmt.Errorf("checking agy's subagent definitions: %w", err)
	}
	maps.Copy(files, defs)
	return harness.StaleFiles(in.TaskDir, files), nil, err
}

func (Harness) GeneratedFiles(ctx context.Context, l *config.Loaded, in harness.Launch) (map[string][]byte, error) {
	files := fixedFiles()
	for rel := range Definitions(harness.Subagents{Builder: &harness.Subagent{}, Explorer: &harness.Subagent{}}) {
		files[rel] = nil
	}
	defs, _, err := renderDefinitions(ctx, l, in)
	maps.Copy(files, defs)
	return files, err
}

func renderDefinitions(ctx context.Context, l *config.Loaded, in harness.Launch) (files map[string][]byte, warnings []string, err error) {
	agents, warnings, err := harness.LoadSubagents(ctx, l, in)
	if err != nil {
		return nil, warnings, err
	}
	return Definitions(agents), warnings, nil
}

// Command returns the coordinator's argv. -i takes the prompt as its value.
func (Harness) Command(l *config.Loaded, in harness.Launch) ([]string, error) {
	return append(baseCommand(l.Config), "-i", harness.InitialPrompt(NewTaskCommand, in.Source)), nil
}

// ContinueCommand reopens the first of earlier in which the model has replied.
// It checks here, since agy opens an empty conversation for an ID it doesn't know.
func (h Harness) ContinueCommand(l *config.Loaded, in harness.Launch, earlier []harness.Conversation, _ []string) ([]string, error) {
	c, err := h.FirstReplied(in.TaskDir, earlier)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, fmt.Errorf("nothing to continue: mh has no record of an earlier agy conversation in this task with a reply; "+
			"mh task run %s starts a new conversation from the task's files", in.Task)
	}
	return append(baseCommand(l.Config), "--conversation", c.ID), nil
}

// baseCommand is the launch command without a prompt.
func baseCommand(c *config.Config) []string {
	// Under a server that several windows share, mh task stop would end them all.
	argv := []string{"agy", "--no-server"}
	role := c.Roles.Coordinator
	if m := c.ResolveModel(role.Model); m != "" {
		argv = append(argv, "--model", m)
		// agy ignores --effort without --model.
		if role.Effort != "" {
			argv = append(argv, "--effort", role.Effort)
		}
	}
	if h := c.Harnesses[config.HarnessAgy]; h != nil {
		argv = append(argv, h.LaunchArgs...)
	}
	return argv
}
