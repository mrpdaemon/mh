// Package harness defines what an interactive harness implements to run a
// task's coordinator (harnesses design §3.3).
package harness

import (
	"context"
	"io"
	"slices"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/transcript"
)

// Launch describes one coordinator launch.
type Launch struct {
	Task, TaskDir string // full name and folder
	Source        string // the initial source; empty resumes from the task's files
	Version       string // mh version, for generated files
	Continue      bool   // reopen the last conversation, with ContinueCommand
	InHook        bool   // mh hook asks, so the harness's program mustn't run
	Refresh       bool   // during a session, not for a launch
}

// Conversation is one session's conversation.
type Conversation struct {
	ID         string
	Transcript string // the path the hooks recorded, or ""
}

// TaskFiles is the outcome of WriteTaskFiles.
type TaskFiles struct {
	Warnings []string // for the user
	Notes    []string // also for the user, about what isn't a problem
	// LaunchNotes are Notes that only a launch shows, not a refresh during a session.
	LaunchNotes []string
	// DefinitionsChanged means that a subagent definition which already existed has new content.
	DefinitionsChanged bool
}

// Warn adds a warning, unless it's empty or already there.
func (f *TaskFiles) Warn(text string) {
	if text != "" && !slices.Contains(f.Warnings, text) {
		f.Warnings = append(f.Warnings, text)
	}
}

// FileWarning is about a file that mh leaves alone, although it would generate it.
type FileWarning struct {
	Text       string
	Unreadable bool // mh can't read the file; otherwise it isn't mh's
	// Unused means that mh would remove the file rather than generate it, since
	// it's the definition of a role that isn't a subagent any more.
	Unused bool
	// Fix is what to do about a file that isn't mh's, if that's special to the file.
	Fix string
}

// StartAfresh is ContinueCommand's error for a last conversation that mustn't be
// reopened. It says why a new one starts instead, for the user.
type StartAfresh string

func (e StartAfresh) Error() string { return string(e) }

// Interactive is a harness that can run the coordinator in a terminal.
type Interactive interface {
	Name() string
	// NewTaskCommand is what the user types to load the coordinator's prompt.
	NewTaskCommand() string
	// Prepare writes the files a launch needs outside the task folder, such as the Claude Code plugin.
	Prepare(ctx context.Context, l *config.Loaded, in Launch) error
	// WriteTaskFiles writes the generated files in the task folder that are
	// missing or out of date (design M2 §8). l has the task's roles. It also runs
	// during a session. The result is valid along with an error, for what was
	// done before it.
	WriteTaskFiles(ctx context.Context, l *config.Loaded, in Launch) (TaskFiles, error)
	// CheckTaskFiles returns the files that WriteTaskFiles would write, as sorted
	// paths relative to the task folder, and a warning for each one it would leave
	// alone. Unlike WriteTaskFiles, it doesn't report
	// problems with the user's customizations. It writes nothing. The result is
	// valid along with an error, for what could be checked.
	CheckTaskFiles(ctx context.Context, l *config.Loaded, in Launch) (stale []string, warnings []FileWarning, err error)
	// GeneratedFiles returns every file that WriteTaskFiles can write, by path
	// relative to the task folder, with the content it would write now. That's nil
	// for a file it can't render, and the error says why, and for the definition of a
	// role that's a process now. The paths are valid along with an error. It uses the roles in l, not those in task.toml, and writes nothing.
	GeneratedFiles(ctx context.Context, l *config.Loaded, in Launch) (map[string][]byte, error)
	// Command returns the coordinator's argv.
	Command(l *config.Loaded, in Launch) ([]string, error)
	// ContinueCommand returns the argv that reopens the coordinator's last
	// conversation. earlier are this harness's coordinator sessions that no longer
	// run, latest first. live are the IDs of those of any role that do, which it
	// must not reopen. It runs before Prepare, and writes nothing. With a
	// StartAfresh error, the launch goes on with Command instead.
	ContinueCommand(l *config.Loaded, in Launch, earlier []Conversation, live []string) ([]string, error)
	// FirstReplied returns the first of conversations in which the agent has
	// replied, or nil. The result's Transcript is the file to read.
	FirstReplied(taskDir string, conversations []Conversation) (*Conversation, error)
	// FindTranscript finds the file to read for c, at its recorded path or in the
	// harness's own files. If c has no ID, it picks a conversation of the task from
	// those files, leaving out the IDs in skip.
	FindTranscript(taskDir string, c Conversation, skip ...string) (*Conversation, error)
	// Condense reads a transcript and keeps what a later session needs to know.
	Condense(r io.Reader) (*transcript.Transcript, error)
}
