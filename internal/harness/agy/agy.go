// Package agy is the built-in agy harness (harnesses design §7): the
// coordinator's launch command, the files agy reads from the task folder, and
// the transcript reader.
package agy

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/fsx"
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

// Prepare writes the generated files that are missing or out of date. Other
// files in .agents are the user's.
func (Harness) Prepare(_ context.Context, l *config.Loaded, in harness.Launch) error {
	for rel, want := range Files(l.Models) {
		if err := ensureFile(filepath.Join(in.TaskDir, rel), want); err != nil {
			return fmt.Errorf("generating agy's task files: %w", err)
		}
	}
	return nil
}

func ensureFile(path string, want []byte) error {
	if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, want) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return fsx.WriteFileAtomic(path, want, 0o644)
}

// Command returns the coordinator's argv. -i takes the prompt as its value.
func (Harness) Command(l *config.Loaded, in harness.Launch) ([]string, error) {
	return append(baseCommand(l.Config), "-i", harness.InitialPrompt(NewTaskCommand, in.Source)), nil
}

// ContinueCommand reopens the first of earlier in which the model has replied.
// It checks here, since agy opens an empty conversation for an ID it doesn't know.
func (Harness) ContinueCommand(l *config.Loaded, in harness.Launch, earlier []harness.Conversation, _ []string) ([]string, error) {
	c, err := firstReplied(earlier)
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
