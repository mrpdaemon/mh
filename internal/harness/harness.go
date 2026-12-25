// Package harness defines what an interactive harness implements to run a
// task's coordinator (harnesses design §3.3).
package harness

import (
	"context"
	"io"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/transcript"
)

// Launch describes one coordinator launch.
type Launch struct {
	Task, TaskDir string // full name and folder
	Source        string // the initial source; empty resumes from the task's files
	Version       string // mh version, for generated files
	Continue      bool   // reopen the last conversation, with ContinueCommand
}

// Conversation is one session's conversation.
type Conversation struct {
	ID         string
	Transcript string // the path the hooks recorded, or ""
}

// TaskFiles is the outcome of WriteTaskFiles.
type TaskFiles struct {
	Warnings []string // for the user
	// DefinitionsChanged means that a subagent definition which already existed has new content.
	DefinitionsChanged bool
}

// FileWarning is about a file that mh leaves alone, although it would generate it.
type FileWarning struct {
	Text       string
	Unreadable bool // mh can't read the file; otherwise it isn't mh's
}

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
	// Command returns the coordinator's argv.
	Command(l *config.Loaded, in Launch) ([]string, error)
	// ContinueCommand returns the argv that reopens the coordinator's last
	// conversation. earlier are this harness's coordinator sessions that no longer
	// run, latest first. live are the IDs of those of any role that do, which it
	// must not reopen. It runs before Prepare, and writes nothing.
	ContinueCommand(l *config.Loaded, in Launch, earlier []Conversation, live []string) ([]string, error)
	// FindTranscript picks conversation id if given, else the first of earlier
	// that holds a conversation, else what the harness finds in its own files,
	// leaving out skip. The result's Transcript is the file to read. With an id,
	// earlier only tells where id's transcript is.
	FindTranscript(taskDir, id string, earlier []Conversation, skip ...string) (*Conversation, error)
	// Condense reads a transcript and keeps what a later session needs to know.
	Condense(r io.Reader) (*transcript.Transcript, error)
}
