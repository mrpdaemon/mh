// Package history maintains a task's document history in a bare git repository
// at <taskDir>/.mh/history whose work tree is <taskDir> (design M1 §10).
// Writes and reads serialize on <taskDir>/.mh/history.lock. Only task.md,
// design.md, progress.md and notes/ are tracked, so sibling worktrees and
// other files in the task folder are never committed.
package history

import (
	"path/filepath"
	"strings"
)

var (
	trackedPaths  = []string{"task.md", "design.md", "progress.md", "notes"}
	userEditPaths = []string{"task.md", "design.md"}
)

// ResolveDoc maps a CLI document selector ("task", "design", "progress",
// "notes", or a path to one of those four locations) to its repo-relative
// pathspec. ok is false for anything else.
func ResolveDoc(arg string) (path string, ok bool) {
	if arg == "" || filepath.IsAbs(arg) {
		return "", false
	}
	switch arg {
	case "task", "task.md":
		return "task.md", true
	case "design", "design.md":
		return "design.md", true
	case "progress", "progress.md":
		return "progress.md", true
	case "notes":
		return "notes", true
	}
	clean := filepath.ToSlash(filepath.Clean(arg))
	switch clean {
	case "task.md", "design.md", "progress.md", "notes":
		return clean, true
	}
	if strings.HasPrefix(clean, "notes/") {
		return clean, true
	}
	return "", false
}
