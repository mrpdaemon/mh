package claudecode

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/task"
)

const (
	// Deny lists, so that subagents keep MCP servers and skills. The explorer's
	// shell can still write files, so its prompt also keeps it read-only.
	builderDenied  = "Agent"
	explorerDenied = "Edit, Write, NotebookEdit, Agent"
)

// DefinitionsChangedNote tells the coordinator what a changed definition needs:
// Claude Code doesn't notice one during a session (design M2 §19).
const DefinitionsChangedNote = "**Subagent definitions changed.** mh has just updated `" + harness.BuilderAgent + "` or `" + harness.ExplorerAgent +
	"`, and this session may still have the old version. Ask the user to run `/reload-plugins`, and wait until they have, before you start a subagent."

// Definitions returns the subagent definitions by path relative to the task folder.
func Definitions(m config.SubagentModels, s harness.Subagents) map[string][]byte {
	files := map[string][]byte{}
	add := func(name, description, model, denied, body string) {
		files[filepath.Join(".claude", "agents", name+".md")] = harness.Markdown(body, "name", name,
			"description", strconv.Quote(description), "model", strconv.Quote(model), "disallowedTools", denied)
	}
	add(harness.BuilderAgent, harness.BuilderDescription, m.Builder, builderDenied, s.Builder)
	add(harness.ExplorerAgent, harness.ExplorerDescription, m.Explorer, explorerDenied, s.Explorer)
	return files
}

// WriteTaskFiles writes the subagent definitions, and the gate rules in
// settings.json. Other files in .claude are the user's or Claude Code's.
func (Harness) WriteTaskFiles(ctx context.Context, l *config.Loaded, in harness.Launch) (harness.TaskFiles, error) {
	agents, warnings, err := harness.SubagentPrompts(ctx, l, in)
	res := harness.TaskFiles{Warnings: warnings}
	if err == nil {
		var replaced []string
		replaced, err = harness.WriteFiles(in.TaskDir, Definitions(l.DefinitionModels, agents))
		res.DefinitionsChanged = len(replaced) > 0
	}
	if err != nil {
		err = fmt.Errorf("generating Claude Code's subagent definitions: %w", err)
	}
	// Even if the definitions failed, since a running session goes on without them.
	warning, settingsErr := updateSettings(l, in.TaskDir)
	if warning != "" {
		res.Warnings = append(res.Warnings, warning)
	}
	if settingsErr != nil {
		settingsErr = fmt.Errorf("generating Claude Code's gate rules: %w", settingsErr)
	}
	return res, errors.Join(err, settingsErr)
}

func updateSettings(l *config.Loaded, taskDir string) (warning string, err error) {
	f, err := task.Load(taskDir)
	if err != nil {
		return "", err
	}
	want, err := Settings(gates.GatesPushes(l.Config, f.Worktrees))
	if err != nil {
		return "", err
	}
	return writeSettings(taskDir, want)
}
