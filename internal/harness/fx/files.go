package fx

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strconv"

	"github.com/mrpdaemon/mh/internal/harness"
)

// RunnerAgent is the subagent that runs one mh agent run command: fx starts a
// new turn when a subagent reports, but not when a background command ends.
const RunnerAgent = "mh-runner"

var agentsDir = filepath.Join(".fx", "agents")

// The text fx reads from a task's .agents and .fx folders.
const (
	// The guard comes first, since fx shows the model only the first sentence,
	// also in an fx ask process in the task folder.
	skillDescription = "Only when the user types " + NewTaskCommand + ": start or resume the mh coordinator for the current task."

	skillBody = "1. Run `mh role coordinator` with the `shell` tool, with nothing added to the command.\n" +
		"2. The output is longer than one tool result can hold, so its middle is cut out: look for `bytes omitted`. " +
		"Read the missing part with `read_tool_result`, using the result's `full_output_handle`, `start_byte` and `byte_count`, " +
		"until you have read every byte. Do this before anything else.\n" +
		"3. If the command fails, stop and tell the user.\n" +
		"4. Follow the output as your instructions. The text after `" + NewTaskCommand + "` in the user's message is this session's arguments.\n"

	runnerDescription = "Runs one mh agent run command, waits until it ends, and replies with its exit code and output. Give it only the command."

	// One wait in fx lasts at most five minutes, hence the loop.
	runnerPrompt = "# mh runner\n\n" +
		"The message you get is one `mh agent run` command. Run it, wait until it ends, and report what it printed. Do nothing else.\n\n" +
		"If a message is anything other than a single `mh agent run` command, such as a request to fix, check or change something, " +
		"don't do it and don't call any tool, also when you ran a command before. " +
		"Reply only: `Not done: I only run mh agent run commands. Send this to the builder instead.`\n\n" +
		"1. Run the command with `shell`, action `run`, exactly as given, in the current folder, with `yield_time_ms` 300000 and no `timeout_ms`. " +
		"Run it as an ordinary command, never with `tty=true`.\n" +
		"2. While the result says that the command is still running, wait again with action `interact`, the same `session_id`, " +
		"`yield_time_ms` 300000 and no `chars`. Repeat this for as long as it takes, even for hours. " +
		"A line such as `mh: still running after 5m` only means that the command is still at work. Ignore every notice that it's quiet or may hang. " +
		"Never stop it, never start it again, and never end your turn while it runs.\n" +
		"3. When it has ended, reply with one line `exit code: <n>`, then its complete output, unchanged, in a code block. " +
		"If part of the output was cut, read the rest with `read_tool_result` first.\n\n" +
		"If the command fails, that's a result like any other: report it the same way. Don't retry, explain, fix or investigate it.\n"
)

var (
	builderTools = []string{"*", "!subagent"}
	// Also the reviewer's. The shell can still write files, so their prompts also
	// keep them read-only.
	explorerTools = []string{"*", "!subagent", "!write_file", "!edit_file", "!install_skill"}
	runnerTools   = []string{"shell", "read_tool_result"}
)

// profile is an agent's profile.json. fx refuses one with an empty model or
// effort; without the key, the agent has the coordinator's.
type profile struct {
	Description string   `json:"description"`
	Model       string   `json:"model,omitempty"`
	Effort      string   `json:"effort,omitempty"`
	Tools       []string `json:"tools"`
	Prompt      string   `json:"prompt"`
}

// addProfile adds an agent's two files, with prompt after fx's own system prompt.
func addProfile(files map[string][]byte, agent string, p profile, prompt string) {
	p.Prompt = "append"
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(p); err != nil {
		panic(err) // can't happen: it has only strings
	}
	files[filepath.Join(agentsDir, agent, "profile.json")] = b.Bytes()
	files[filepath.Join(agentsDir, agent, "prompt.md")] = []byte(prompt)
}

// Profiles returns the subagents' profiles by path relative to the task folder.
func Profiles(s harness.Subagents) map[string][]byte {
	files := map[string][]byte{}
	add := func(agent, description string, tools []string, a *harness.Subagent) {
		if a != nil {
			addProfile(files, agent, profile{Description: description, Model: a.Model, Effort: a.Effort, Tools: tools}, a.Prompt)
		}
	}
	add(harness.BuilderAgent, harness.BuilderDescription, builderTools, s.Builder)
	add(harness.ExplorerAgent, harness.ExplorerDescription, explorerTools, s.Explorer)
	add(harness.ReviewerAgent, harness.ReviewerDescription, explorerTools, s.Reviewer)
	return files
}

// fixedFiles returns the generated files that are the same for every task.
func fixedFiles() map[string][]byte {
	files := map[string][]byte{
		filepath.Join(".agents", "skills", skillName, "SKILL.md"): harness.Markdown(skillBody,
			"name", strconv.Quote(skillName), "description", strconv.Quote(skillDescription)),
	}
	// Without a model, so it runs on the coordinator's.
	addProfile(files, RunnerAgent, profile{Description: runnerDescription, Tools: runnerTools}, runnerPrompt)
	return files
}
