// Package harness defines what an interactive harness implements to run a
// task's coordinator (harnesses design §3.3).
package harness

import (
	"context"

	"github.com/mrpdaemon/mh/internal/config"
)

// Launch describes one coordinator launch.
type Launch struct {
	Task, TaskDir string // full name and folder
	Source        string // the initial source; empty resumes from the task's files
	Version       string // mh version, for generated files
}

// Interactive is a harness that can run the coordinator in a terminal.
type Interactive interface {
	Name() string
	// Prepare writes the files a launch needs: the Claude Code plugin, or agy's per-task files (§7.2).
	Prepare(ctx context.Context, l *config.Loaded, in Launch) error
	// Command returns the coordinator's argv.
	Command(l *config.Loaded, in Launch) ([]string, error)
}
