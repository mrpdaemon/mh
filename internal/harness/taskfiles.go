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

// Subagent is what a role's definition is made of. Model and Effort are as
// configured, with aliases resolved, and may be empty.
type Subagent struct{ Model, Effort, Prompt string }

type Subagents struct{ Builder, Explorer Subagent }

// LoadSubagents returns the task's subagents with their full prompts
// (design M2 §8.1), and warnings for the user. l has the task's roles.
func LoadSubagents(ctx context.Context, l *config.Loaded, in Launch) (Subagents, []string, error) {
	var warnings []string
	render := func(role string) (string, error) {
		d, ws, err := prompt.Build(ctx, l, prompt.Request{Role: role, Version: in.Version, TaskDir: in.TaskDir, HasRoles: true, Definition: true})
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
	roles := l.Config.Roles
	s := Subagents{
		Builder:  Subagent{Model: l.DefinitionModels.Builder, Effort: roles.Builder.Effort},
		Explorer: Subagent{Model: l.DefinitionModels.Explorer, Effort: roles.Explorer.Effort},
	}
	var err error
	if s.Builder.Prompt, err = render(prompt.RoleBuilder); err == nil {
		s.Explorer.Prompt, err = render(prompt.RoleExplorer)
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

// WriteFiles writes the StaleFiles, and records all files as generated. It
// returns the ones that existed with other content, also along with an error,
// and a warning if it couldn't record them.
func WriteFiles(taskDir string, files map[string][]byte) (replaced []string, warning string, err error) {
	current := maps.Clone(files)
	for _, rel := range StaleFiles(taskDir, files) {
		if err == nil {
			var existed bool
			if existed, err = writeFile(filepath.Join(taskDir, rel), files[rel]); err == nil {
				if existed {
					replaced = append(replaced, rel)
				}
				continue
			}
		}
		delete(current, rel)
	}
	return replaced, RecordGenerated(taskDir, current), err
}

func writeFile(path string, content []byte) (existed bool, err error) {
	_, readErr := os.ReadFile(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	return readErr == nil, fsx.WriteFileAtomic(path, content, 0o644)
}
