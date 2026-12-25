package agy

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
)

// The text agy reads from a task's .agents folder. The model names its agent
// files may use are in internal/config/capabilities.go.
const (
	builderDescription  = "Implements one step of an mh task's design in the task's worktrees."
	explorerDescription = "Answers one research question for an mh task. Read-only: never edits files."
	skillDescription    = "Start or resume the mh coordinator for the current task. Use only when the user types " + NewTaskCommand + "."

	agentBody = "Your brief starts with an `mh role …` command. Run it first, with `BypassSandbox: true`. " +
		"If its output is cut, read the saved file in full. Then follow it.\n"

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
    "Stop":          [{"type": "command", "command": "mh hook stop agy", "timeout": 30}]
  }
}
`
)

// Files returns the generated files by path relative to the task folder.
func Files(m config.SubagentModels) map[string][]byte {
	agent := func(name, description, model, tools string) []byte {
		// Without a model in the file, the coordinator could pick another one per call.
		if model == "" {
			model = "inherit"
		}
		return markdown(agentBody, "name", strconv.Quote(name), "description", strconv.Quote(description),
			"model", strconv.Quote(model), "tools", tools)
	}
	return map[string][]byte{
		filepath.Join(".agents", "agents", "mh-builder.md"):  agent("mh-builder", builderDescription, m.Builder, builderTools),
		filepath.Join(".agents", "agents", "mh-explorer.md"): agent("mh-explorer", explorerDescription, m.Explorer, explorerTools),
		filepath.Join(".agents", "skills", skillName, "SKILL.md"): markdown(skillBody,
			"name", strconv.Quote(skillName), "description", strconv.Quote(skillDescription)),
		filepath.Join(".agents", "hooks.json"): []byte(hooks),
	}
}

// markdown returns body under frontmatter made of key, YAML value pairs.
func markdown(body string, fields ...string) []byte {
	var b strings.Builder
	b.WriteString("---\n")
	for i := 0; i < len(fields); i += 2 {
		b.WriteString(fields[i] + ": " + fields[i+1] + "\n")
	}
	b.WriteString("---\n\n" + body)
	return []byte(b.String())
}
