package claudecode

import (
	"context"
	"fmt"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
)

// Harness runs the coordinator in Claude Code.
type Harness struct{}

var _ harness.Interactive = Harness{}

func (Harness) Name() string { return config.HarnessClaudeCode }

// Prepare regenerates the plugin if it's out of date.
func (Harness) Prepare(_ context.Context, _ *config.Loaded, in harness.Launch) error {
	dir, err := PluginDir()
	if err != nil {
		return err
	}
	if _, err := EnsurePlugin(dir, in.Version); err != nil {
		return fmt.Errorf("generating the Claude Code plugin: %w", err)
	}
	return nil
}

func (Harness) Command(l *config.Loaded, in harness.Launch) ([]string, error) {
	dir, err := PluginDir()
	if err != nil {
		return nil, err
	}
	return LaunchCommand(l.Config, dir, in.Source), nil
}
