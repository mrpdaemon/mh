package claudecode

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strconv"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/task"
)

const (
	// Deny lists, so that subagents keep MCP servers and skills. An explorer's or
	// reviewer's shell can still write files, so its prompt also keeps it read-only.
	builderDenied  = "Agent"
	readOnlyDenied = "Edit, Write, NotebookEdit, Agent"
)

// DefinitionsChangedNote tells the coordinator what a changed definition needs:
// Claude Code doesn't notice one during a session (design M2 §19).
const DefinitionsChangedNote = "**Subagent definitions changed.** mh has just updated how its subagents are defined, " +
	"and this session may still have the old version. Ask the user to run `/reload-plugins`, and wait until they have, before you start a subagent."

// Definitions returns the subagent definitions by path relative to the task folder.
func Definitions(s harness.Subagents) map[string][]byte {
	files := map[string][]byte{}
	add := func(name, description, denied string, a *harness.Subagent) {
		if a == nil {
			return
		}
		// Only a reviewer can have no model.
		fields := []string{"name", name, "description", strconv.Quote(description), "model", strconv.Quote(cmp.Or(a.Model, "inherit"))}
		if a.Effort != "" {
			fields = append(fields, "effort", strconv.Quote(a.Effort))
		}
		files[filepath.Join(".claude", "agents", name+".md")] = harness.Markdown(a.Prompt, append(fields, "disallowedTools", denied)...)
	}
	add(harness.BuilderAgent, harness.BuilderDescription, builderDenied, s.Builder)
	add(harness.ExplorerAgent, harness.ExplorerDescription, readOnlyDenied, s.Explorer)
	add(harness.ReviewerAgent, harness.ReviewerDescription, readOnlyDenied, s.Reviewer)
	return files
}

// WriteTaskFiles writes the subagent definitions, and the gate rules in
// settings.json. Other files in .claude are the user's or Claude Code's.
func (Harness) WriteTaskFiles(ctx context.Context, l *config.Loaded, in harness.Launch) (harness.TaskFiles, error) {
	defs, warnings, err := renderDefinitions(ctx, l, in)
	res := harness.TaskFiles{Warnings: warnings}
	if err == nil {
		var replaced []string
		var warning string
		replaced, warning, err = harness.WriteFiles(in.TaskDir, defs)
		res.DefinitionsChanged = len(replaced) > 0
		res.Warn(warning)
	}
	if err != nil {
		err = fmt.Errorf("generating Claude Code's subagent definitions: %w", err)
	}
	// Even if the definitions failed, since a running session goes on without them.
	var warning string
	want, settingsErr := wantedSettings(l, in.TaskDir)
	if settingsErr == nil {
		warning, settingsErr = writeSettings(in.TaskDir, want)
	}
	res.Warn(warning)
	if settingsErr != nil {
		settingsErr = fmt.Errorf("generating Claude Code's gate rules: %w", settingsErr)
	}
	return res, errors.Join(err, settingsErr)
}

// CheckTaskFiles warns about a settings.json that isn't as mh last wrote it, or
// that it can't read, with the same text as WriteTaskFiles.
func (Harness) CheckTaskFiles(ctx context.Context, l *config.Loaded, in harness.Launch) (stale []string, warnings []harness.FileWarning, err error) {
	defs, _, err := renderDefinitions(ctx, l, in)
	if err != nil {
		err = fmt.Errorf("checking Claude Code's subagent definitions: %w", err)
	}
	stale = harness.StaleFiles(in.TaskDir, defs)
	want, settingsErr := wantedSettings(l, in.TaskDir)
	if settingsErr != nil {
		return stale, nil, errors.Join(err, fmt.Errorf("checking Claude Code's gate rules: %w", settingsErr))
	}
	c := checkSettings(in.TaskDir, want)
	if c.stale {
		stale = append(stale, filepath.FromSlash(settingsFile)) // sorts after .claude/agents
	}
	if c.warning != "" {
		warnings = append(warnings, harness.FileWarning{Text: c.warning, Unreadable: c.unreadable})
	}
	return stale, warnings, err
}

func (Harness) GeneratedFiles(ctx context.Context, l *config.Loaded, in harness.Launch) (map[string][]byte, error) {
	files := map[string][]byte{}
	for rel := range Definitions(harness.EverySubagent()) {
		files[rel] = nil
	}
	defs, _, err := renderDefinitions(ctx, l, in)
	maps.Copy(files, defs)
	settings, settingsErr := wantedSettings(l, in.TaskDir)
	files[filepath.FromSlash(settingsFile)] = settings
	return files, errors.Join(err, settingsErr)
}

func renderDefinitions(ctx context.Context, l *config.Loaded, in harness.Launch) (files map[string][]byte, warnings []string, err error) {
	agents, warnings, err := harness.LoadSubagents(ctx, l, in)
	if err != nil {
		return nil, warnings, err
	}
	return Definitions(agents), warnings, nil
}

// wantedSettings returns the settings.json for the task's repos.
func wantedSettings(l *config.Loaded, taskDir string) ([]byte, error) {
	f, err := task.Load(taskDir)
	if err != nil {
		return nil, err
	}
	return Settings(gates.GatesPushes(l.Config, f.Worktrees))
}
