package task

import (
	"fmt"
	"path/filepath"

	"github.com/mrpdaemon/mh/internal/events"
)

// LogEvent appends one event for the task named name to taskDir's log; an empty
// name, as from a task.toml without one, falls back to the folder's name.
// Callers turn a failure into a warning, since the action it records already
// happened.
func LogEvent(taskDir, name, typ string, data any) error {
	if name == "" {
		name = filepath.Base(taskDir)
	}
	ev, err := events.New(name, typ, data)
	if err == nil {
		err = events.Append(taskDir, ev)
	}
	if err != nil {
		return fmt.Errorf("couldn't log %s: %w", typ, err)
	}
	return nil
}

// logWarning is LogEvent for call sites that collect warnings.
func logWarning(warnings *[]string, taskDir, name, typ string, data any) {
	if err := LogEvent(taskDir, name, typ, data); err != nil {
		*warnings = append(*warnings, err.Error())
	}
}
