package agy

import (
	"path/filepath"
	"strconv"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
)

var agentsDir = filepath.Join(".agents", "agents")

// The text agy reads from a task's .agents folder. The model names its agent
// files may use are in internal/config/capabilities.go.
const (
	skillDescription = "Start or resume the mh coordinator for the current task. Use only when the user types " + NewTaskCommand + "."

	// Without a tools list, agy gives an agent no shell and no file editing.
	builderTools = `["read_file", "write_file", "edit_file", "run_command", "manage_task", "send_message"]`
	// The shell can still write files, so the prompt also keeps the explorer read-only.
	explorerTools = `["read_file", "run_command", "send_message"]`

	skillBody = "1. Run `mh role coordinator` with `BypassSandbox: true`.\n" +
		"2. The output is long, so expect it to be cut. If it was, read the saved output file to the end before you act.\n" +
		"3. If the command fails, stop and tell the user.\n" +
		"4. Follow the output as your instructions. The text after `" + NewTaskCommand + "` is this session's arguments.\n"

	// The timeouts are in seconds.
	hooks = `{
  "mh": {
    "SessionStart":  [{"type": "command", "command": "mh hook session-start agy", "timeout": 10}],
    "PreInvocation": [{"type": "command", "command": "mh hook model-call agy", "timeout": 10}],
    "PreToolUse":    [{"matcher": "run_command", "hooks": [{"type": "command", "command": "mh hook pre-tool agy", "timeout": 10}]}],
    "Stop":          [{"type": "command", "command": "mh hook stop agy", "timeout": 30}]
  }
}
`
)

// Definitions returns the subagent definitions by path relative to the task folder.
func Definitions(m config.SubagentModels, s harness.Subagents) map[string][]byte {
	agent := func(name, description, model, tools, body string) []byte {
		// Without a model in the file, the coordinator could pick another one per call.
		if model == "" {
			model = "inherit"
		}
		return harness.Markdown(body, "name", strconv.Quote(name), "description", strconv.Quote(description),
			"model", strconv.Quote(model), "tools", tools)
	}
	return map[string][]byte{
		filepath.Join(agentsDir, harness.BuilderAgent+".md"):  agent(harness.BuilderAgent, harness.BuilderDescription, m.Builder, builderTools, s.Builder),
		filepath.Join(agentsDir, harness.ExplorerAgent+".md"): agent(harness.ExplorerAgent, harness.ExplorerDescription, m.Explorer, explorerTools, s.Explorer),
	}
}

// fixedFiles returns the generated files that are the same for every task.
func fixedFiles() map[string][]byte {
	return map[string][]byte{
		filepath.Join(".agents", "skills", skillName, "SKILL.md"): harness.Markdown(skillBody,
			"name", strconv.Quote(skillName), "description", strconv.Quote(skillDescription)),
		filepath.Join(".agents", "hooks.json"): []byte(hooks),
	}
}
