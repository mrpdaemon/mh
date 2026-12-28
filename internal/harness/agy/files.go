package agy

import (
	"path/filepath"
	"strconv"

	"github.com/mrpdaemon/mh/internal/harness"
)

var agentsDir = filepath.Join(".agents", "agents")

// The text agy reads from a task's .agents folder. The model names its agent
// files may use are in internal/config/capabilities.go.
const (
	skillDescription = "Start or resume the mh coordinator for the current task. Use only when the user types " + NewTaskCommand + "."

	// Without a tools list, agy gives an agent no shell and no file editing.
	builderTools = `["read_file", "write_file", "edit_file", "run_command", "manage_task", "send_message"]`
	// Also the reviewer's. The shell can still write files, so their prompts also
	// keep them read-only.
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
// They have no effort, since agy ignores one there.
func Definitions(s harness.Subagents) map[string][]byte {
	files := map[string][]byte{}
	add := func(name, description, tools string, a *harness.Subagent) {
		if a == nil {
			return
		}
		model := a.Model
		// Without a model in the file, the coordinator could pick another one per call.
		if model == "" {
			model = "inherit"
		}
		files[filepath.Join(agentsDir, name+".md")] = harness.Markdown(a.Prompt, "name", strconv.Quote(name), "description", strconv.Quote(description),
			"model", strconv.Quote(model), "tools", tools)
	}
	add(harness.BuilderAgent, harness.BuilderDescription, builderTools, s.Builder)
	add(harness.ExplorerAgent, harness.ExplorerDescription, explorerTools, s.Explorer)
	add(harness.ReviewerAgent, harness.ReviewerDescription, explorerTools, s.Reviewer)
	return files
}

// fixedFiles returns the generated files that are the same for every task.
func fixedFiles() map[string][]byte {
	return map[string][]byte{
		filepath.Join(".agents", "skills", skillName, "SKILL.md"): harness.Markdown(skillBody,
			"name", strconv.Quote(skillName), "description", strconv.Quote(skillDescription)),
		filepath.Join(".agents", "hooks.json"): []byte(hooks),
	}
}
