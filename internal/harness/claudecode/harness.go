package claudecode

import (
	"cmp"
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

func (Harness) NewTaskCommand() string { return NewTaskCommand }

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

// ContinueCommand resumes the first of earlier that has a conversation. A
// session has none after /clear, until Claude's first reply. Without any, it takes
// the newest interactive one in the task folder, not `claude --continue`,
// which could pick a headless review. It ignores recorded paths, since
// `claude --resume` finds only sessions of the task folder.
func (h Harness) ContinueCommand(l *config.Loaded, in harness.Launch, earlier []harness.Conversation, live []string) ([]string, error) {
	plugin, err := PluginDir()
	if err != nil {
		return nil, err
	}
	var inTask []harness.Conversation
	for _, c := range earlier {
		inTask = append(inTask, harness.Conversation{ID: c.ID})
	}
	c, err := h.FirstReplied(in.TaskDir, inTask)
	if err != nil {
		return nil, err
	}
	if c == nil {
		skip := append(slices.Clone(live), os.Getenv("CLAUDE_CODE_SESSION_ID"))
		if c, err = h.FindTranscript(in.TaskDir, harness.Conversation{}, skip...); err != nil {
			return nil, fmt.Errorf("nothing to continue: %w; mh task run %s starts a new conversation from the task's files", err, in.Task)
		}
	}
	return append(baseCommand(l.Config, plugin), "--resume", c.ID), nil
}

// FirstReplied reads each transcript where it was recorded, or in the task
// folder's transcripts if it has no recorded path. It passes over headless sessions.
func (Harness) FirstReplied(taskDir string, conversations []harness.Conversation) (*harness.Conversation, error) {
	dir, err := transcriptDir(taskDir)
	if err != nil {
		return nil, err
	}
	var sessions []*Session
	for _, c := range conversations {
		sessions = append(sessions, &Session{ID: c.ID, Path: cmp.Or(c.Transcript, TranscriptPath(dir, c.ID))})
	}
	s, err := FirstInteractive(sessions)
	if err != nil || s == nil {
		return nil, err
	}
	return &harness.Conversation{ID: s.ID, Transcript: s.Path}, nil
}

// FindTranscript looks for c at its recorded path, then in the task folder's
// transcripts. Without an ID, it takes the newest interactive one there.
func (Harness) FindTranscript(taskDir string, c harness.Conversation, skip ...string) (*harness.Conversation, error) {
	if c.ID != "" && c.Transcript != "" {
		if fi, err := os.Stat(c.Transcript); err == nil && fi.Mode().IsRegular() {
			return &c, nil
		}
	}
	dir, err := transcriptDir(taskDir)
	if err != nil {
		return nil, err
	}
	s, err := FindSession(dir, c.ID, skip...)
	if err != nil {
		return nil, err
	}
	return &harness.Conversation{ID: s.ID, Transcript: s.Path}, nil
}

// transcriptDir is where Claude Code keeps the transcripts of sessions started in the task folder.
func transcriptDir(taskDir string) (string, error) {
	projects, err := task.ClaudeProjectsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(projects, task.ClaudeSlug(taskDir)), nil
}
