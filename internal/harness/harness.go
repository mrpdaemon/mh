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

// Interactive is a harness that can run the coordinator in a terminal.
type Interactive interface {
	Name() string
	// NewTaskCommand is what the user types to load the coordinator's prompt.
	NewTaskCommand() string
	// Prepare writes the files a launch needs: the Claude Code plugin, or agy's per-task files (§7.2).
	Prepare(ctx context.Context, l *config.Loaded, in Launch) error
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
