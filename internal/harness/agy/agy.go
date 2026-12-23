// Package agy is the built-in agy harness (harnesses design §7): the
// coordinator's launch command and the files agy reads from the task folder.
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
	c := l.Config
	argv := []string{"agy"}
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
	return append(argv, "-i", harness.InitialPrompt(NewTaskCommand, in.Source)), nil
}

func (Harness) ContinueCommand(_ *config.Loaded, in harness.Launch, _, _ []string) ([]string, error) {
	return nil, fmt.Errorf("mh can't continue agy conversations yet; mh task run %s starts a new one from the task's files", in.Task)
}
