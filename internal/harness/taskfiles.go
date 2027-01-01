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
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/task"
)

// The generated subagents' names and descriptions.
const (
	BuilderAgent        = "mh-builder"
	ExplorerAgent       = "mh-explorer"
	ReviewerAgent       = "mh-reviewer"
	BuilderDescription  = "Implements one step of an mh task's design in the task's worktrees."
	ExplorerDescription = "Answers one research question for an mh task. Read-only: never edits files."
	ReviewerDescription = "Reviews one change of an mh task and hands the findings to mh. Read-only: never edits files."
)

// Subagent is what a role's definition is made of. Model and Effort are as
// configured, with aliases resolved, and may be empty.
type Subagent struct{ Model, Effort, Prompt string }

// Subagents are the roles that run as the coordinator's subagents. One that's a
// process is nil, since a definition may not be able to name its model, and so is one
// that the task's type doesn't have.
type Subagents struct{ Builder, Explorer, Reviewer *Subagent }

// EverySubagent returns an empty subagent for each role that can be one, for the
// paths of all definitions. Unkeyed, so that a new role can't be left out.
func EverySubagent() Subagents { return Subagents{&Subagent{}, &Subagent{}, &Subagent{}} }

// LoadSubagents returns the task's subagents with their full prompts
// (design M2 §8.1), and warnings for the user. l has the task's roles.
func LoadSubagents(ctx context.Context, l *config.Loaded, in Launch) (Subagents, []string, error) {
	t, err := task.TypeOf(in.TaskDir)
	if err != nil {
		return Subagents{}, nil, err
	}
	var warnings []string
	var repos []repo.Info // the same for each role
	load := func(role, model, effort string) (*Subagent, error) {
		if !t.HasRole(role) || l.RunMode(role).As != config.RunSubagent {
			return nil, nil
		}
		if repos == nil {
			repos = repo.List(ctx, l.Config)
		}
		d, ws, err := prompt.Build(ctx, l, prompt.Request{Role: role, Version: in.Version, TaskDir: in.TaskDir, HasRoles: true, Definition: true, Repos: repos})
		if err != nil {
			return nil, err
		}
		for _, w := range ws {
			if !slices.Contains(warnings, w) {
				warnings = append(warnings, w)
			}
		}
		var b strings.Builder
		err = prompt.Render(&b, d)
		return &Subagent{Model: model, Effort: effort, Prompt: b.String()}, err
	}
	var s Subagents
	roles, models := l.Config.Roles, l.DefinitionModels
	if s.Builder, err = load(prompt.RoleBuilder, models.Builder, roles.Builder.Effort); err != nil {
		return s, warnings, err
	}
	if s.Explorer, err = load(prompt.RoleExplorer, models.Explorer, roles.Explorer.Effort); err != nil {
		return s, warnings, err
	}
	s.Reviewer, err = load(prompt.RoleReviewer, models.Reviewer, roles.Reviewer.Effort)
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
