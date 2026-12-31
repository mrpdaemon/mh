// Package history maintains a task's document history in a bare git repository
// at <taskDir>/.mh/history whose work tree is <taskDir> (design M1 §10).
// Writes and reads serialize on <taskDir>/.mh/history.lock. Only the documents
// of the task's type are tracked, so sibling worktrees and other files in the
// task folder are never committed.
package history

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/tasktype"
)

func trackedPaths(t *tasktype.Type) []string {
	paths := make([]string, 0, len(t.Documents))
	for _, d := range t.Documents {
		paths = append(paths, d.Path)
	}
	return paths
}

func userEditPaths(t *tasktype.Type) []string {
	var paths []string
	for _, d := range t.Documents {
		if d.UserEdits {
			paths = append(paths, d.Path)
		}
	}
	return paths
}

// inFolder reports whether path is one of the type's folders, or in one.
func inFolder(t *tasktype.Type, path string) bool {
	return slices.ContainsFunc(t.Documents, func(d tasktype.Document) bool {
		return d.Dir && (path == d.Path || strings.HasPrefix(path, d.Path+"/"))
	})
}

// ResolveDoc maps a CLI document argument (a selector of the type, the path of one
// of its documents, or a path in one of its folders) to its repo-relative pathspec.
// ok is false for anything else.
func ResolveDoc(t *tasktype.Type, arg string) (path string, ok bool) {
	if arg == "" || filepath.IsAbs(arg) {
		return "", false
	}
	if d, ok := t.Document(arg); ok {
		return d.Path, true
	}
	clean := filepath.ToSlash(filepath.Clean(arg))
	if inFolder(t, clean) || slices.Contains(trackedPaths(t), clean) {
		return clean, true
	}
	return "", false
}
