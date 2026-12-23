package claudecode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/task"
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

// ContinueCommand resumes the first of sessions that has a conversation. A
// session has none after /clear, until Claude's first reply. Without any, it takes
// the newest interactive one in the task folder, not `claude --continue`,
// which could pick a headless review.
func (Harness) ContinueCommand(l *config.Loaded, in harness.Launch, sessions, live []string) ([]string, error) {
	plugin, err := PluginDir()
	if err != nil {
		return nil, err
	}
	projects, err := task.ClaudeProjectsDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(projects, task.ClaudeSlug(in.TaskDir))
	var earlier []*Session
	for _, id := range sessions {
		earlier = append(earlier, &Session{ID: id, Path: TranscriptPath(dir, id)})
	}
	s, err := FirstInteractive(earlier)
	if err != nil {
		return nil, err
	}
	if s == nil {
		skip := append(slices.Clone(live), os.Getenv("CLAUDE_CODE_SESSION_ID"))
		if s, err = FindSession(dir, "", skip...); err != nil {
			return nil, fmt.Errorf("nothing to continue: %w; mh task run %s starts a new conversation from the task's files", err, in.Task)
		}
	}
	return append(baseCommand(l.Config, plugin), "--resume", s.ID), nil
}
