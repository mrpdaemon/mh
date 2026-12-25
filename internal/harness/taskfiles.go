package harness

import (
	"bytes"
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/prompt"
)

// The generated subagents' names and descriptions.
const (
	BuilderAgent        = "mh-builder"
	ExplorerAgent       = "mh-explorer"
	BuilderDescription  = "Implements one step of an mh task's design in the task's worktrees."
	ExplorerDescription = "Answers one research question for an mh task. Read-only: never edits files."
)

// Subagents are the bodies of the subagent definitions.
type Subagents struct{ Builder, Explorer string }

// SubagentPrompts renders the full prompts for the task's subagent definitions
// (design M2 §8.1), and returns warnings for the user.
func SubagentPrompts(ctx context.Context, l *config.Loaded, in Launch) (Subagents, []string, error) {
	var warnings []string
	render := func(role string) (string, error) {
		d, ws, err := prompt.Build(ctx, l, prompt.Request{Role: role, Version: in.Version, TaskDir: in.TaskDir, Definition: true})
		if err != nil {
			return "", err
		}
		for _, w := range ws {
			if !slices.Contains(warnings, w) {
				warnings = append(warnings, w)
			}
		}
		var b strings.Builder
		err = prompt.Render(&b, d)
		return b.String(), err
	}
	var s Subagents
	var err error
	if s.Builder, err = render(prompt.RoleBuilder); err == nil {
		s.Explorer, err = render(prompt.RoleExplorer)
	}
	return s, warnings, err
}

// Markdown returns body under front matter made of key, YAML value pairs.
func Markdown(body string, fields ...string) []byte {
	var b strings.Builder
	b.WriteString("---\n")
	for i := 0; i < len(fields); i += 2 {
		b.WriteString(fields[i] + ": " + fields[i+1] + "\n")
	}
	b.WriteString("---\n\n" + body)
	return []byte(b.String())
}

// StaleFiles returns the sorted paths of those of files, keyed by path relative
// to dir, that are missing, unreadable or out of date. It writes nothing.
func StaleFiles(dir string, files map[string][]byte) []string {
	var stale []string
	for _, rel := range slices.Sorted(maps.Keys(files)) {
		if have, err := os.ReadFile(filepath.Join(dir, rel)); err != nil || !bytes.Equal(have, files[rel]) {
			stale = append(stale, rel)
		}
	}
	return stale
}

// WriteFiles writes the StaleFiles. It returns the ones that existed with other
// content, also along with an error.
func WriteFiles(dir string, files map[string][]byte) (replaced []string, err error) {
	for _, rel := range StaleFiles(dir, files) {
		path := filepath.Join(dir, rel)
		_, readErr := os.ReadFile(path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return replaced, err
		}
		if err := fsx.WriteFileAtomic(path, files[rel], 0o644); err != nil {
			return replaced, err
		}
		if readErr == nil {
			replaced = append(replaced, rel)
		}
	}
	return replaced, nil
}
