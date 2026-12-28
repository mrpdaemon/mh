// Package pi is the built-in pi harness for the coordinator (design M2.5 §8.2):
// its launch command, mh's extension for pi, and the reader of pi's session files.
package pi

import (
	"context"
	"fmt"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
)

// NewTaskCommand is a command of mh's extension.
const NewTaskCommand = "/mh-new-task"

// Harness runs the coordinator in pi.
type Harness struct{}

var _ harness.Interactive = Harness{}

func (Harness) Name() string { return config.HarnessPi }

func (Harness) NewTaskCommand() string { return NewTaskCommand }

// Prepare writes the extension if it's out of date.
func (Harness) Prepare(context.Context, *config.Loaded, harness.Launch) error {
	path, err := ExtensionPath()
	if err != nil {
		return err
	}
	if err := EnsureExtension(path); err != nil {
		return fmt.Errorf("generating pi's extension: %w", err)
	}
	return nil
}

// WriteTaskFiles does nothing: pi has no files in the task folder.
func (Harness) WriteTaskFiles(context.Context, *config.Loaded, harness.Launch) (harness.TaskFiles, error) {
	return harness.TaskFiles{}, nil
}

func (Harness) CheckTaskFiles(context.Context, *config.Loaded, harness.Launch) (stale []string, warnings []harness.FileWarning, err error) {
	return nil, nil, nil
}

func (Harness) GeneratedFiles(context.Context, *config.Loaded, harness.Launch) (map[string][]byte, error) {
	return nil, nil
}

func (Harness) Command(l *config.Loaded, in harness.Launch) ([]string, error) {
	argv, err := baseCommand(l.Config)
	if err != nil {
		return nil, err
	}
	return append(argv, harness.InitialPrompt(NewTaskCommand, in.Source)), nil
}

// ContinueCommand reopens the first of earlier in which the model has replied.
// It passes the file, since pi searches for an ID, and may ask whether to fork.
func (h Harness) ContinueCommand(l *config.Loaded, in harness.Launch, earlier []harness.Conversation, _ []string) ([]string, error) {
	argv, err := baseCommand(l.Config)
	if err != nil {
		return nil, err
	}
	c, err := h.FirstReplied(in.TaskDir, earlier)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, fmt.Errorf("nothing to continue: mh has no record of an earlier pi conversation in this task with a reply; "+
			"mh task run %s starts a new conversation from the task's files", in.Task)
	}
	return append(argv, "--session", c.Transcript), nil
}

// baseCommand ends with -e, which takes one value, so launch_args that end in a flag can't swallow a prompt.
func baseCommand(c *config.Config) ([]string, error) {
	extension, err := ExtensionPath()
	if err != nil {
		return nil, err
	}
	argv := []string{"pi"}
	role := c.Roles.Coordinator
	if m := c.ResolveModel(role.Model); m != "" {
		argv = append(argv, "--model", m)
	}
	if role.Effort != "" {
		argv = append(argv, "--thinking", role.Effort)
	}
	// Otherwise pi may ask about trust before the prompt, for example if a parent folder has .agents/skills.
	argv = append(argv, "--no-approve")
	if h := c.Harnesses[config.HarnessPi]; h != nil {
		argv = append(argv, h.LaunchArgs...)
	}
	return append(argv, "-e", extension), nil
}
