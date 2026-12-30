package hook

import (
	"encoding/json"
	"io"
	"regexp"
	"strings"

	"github.com/mrpdaemon/mh/internal/transcript"
)

// maxPayload caps how much of the payload is parsed. A tool_response can be
// larger.
const maxPayload = 1 << 20

// payload has the fields mh uses.
type payload struct {
	SessionID        string
	Transcript       string
	Cwd              string
	HookEventName    string
	Source           string   // SessionStart
	Reason           string   // SessionEnd; agy's and pi's Stop
	Prompt           string   // UserPromptSubmit
	StopHookActive   bool     // Stop
	Message          string   // Notification
	NotificationType string   // Notification
	AgentID          string   // set on a subagent's calls
	AgentType        string   // set on a subagent's calls
	ToolName         string   // PermissionRequest, PostToolUse, PostToolUseFailure
	BackgroundTasks  taskList // Stop
	CommandLine      string   // for the gate, which Claude Code doesn't have
	HasCommand       bool     // CommandLine could be read
	NoCommand        bool     // the tool call surely has none; only from fx
	Unattended       bool     // nobody can answer a question in this run; only from fx

	// From agy only.
	LastInput string // of the last prompt the user typed, which work that wakes the agent repeats
	Compact   bool   // that prompt was /compact

	// From agy and fx.
	MidTurn bool // the model call isn't the first of its turn, as far as the payload tells
}

// Types of background tasks.
const (
	taskShell    = "shell"
	taskSubagent = "subagent"
)

// taskList is background_tasks, or nil if it's missing or can't be read.
type taskList []backgroundTask

type backgroundTask struct {
	ID      any // a string, but another type doesn't spoil the list
	Type    string
	Command any // a shell's, likewise
}

func (l *taskList) UnmarshalJSON(b []byte) error {
	type plain taskList
	var tasks plain
	if err := json.Unmarshal(b, &tasks); err != nil {
		return err // without the entries before the bad one
	}
	*l = taskList(tasks)
	return nil
}

// subagents counts the running subagents, if the list tells.
func (l taskList) subagents() (n int, known bool) {
	for _, t := range l {
		switch t.Type {
		case "":
			return 0, false
		case taskSubagent:
			n++
		}
	}
	return n, l != nil
}

// commands counts the background commands, without those that run mh agent run:
// mh has a record of these.
func (l taskList) commands() (n int) {
	for _, t := range l {
		if command, _ := t.Command.(string); t.Type == taskShell && transcript.AgentRunLines(command) == "" {
			n++
		}
	}
	return n
}

// lacks reports whether the subagent surely isn't running. Agents of other
// types may ask for permission under an ID that isn't listed.
func (l taskList) lacks(agent string) bool {
	for _, t := range l {
		id, _ := t.ID.(string)
		if id == "" || id == agent || t.Type != taskShell && t.Type != taskSubagent {
			return false
		}
	}
	return l != nil
}

// Claude Code sends each notification and each agent's message as a prompt of
// its own. Only its opening is read, since the rest can quote anything.
var (
	notificationStart = regexp.MustCompile(`^<task-notification>(?:\s*<task-id>([^<]*)</task-id>)?`)
	messageStart      = regexp.MustCompile(`^<agent-message from="([^"\n]*)"[^>\n]*>`)
)

// sender returns the ID of the task or agent that the prompt is from, "" if it
// can't be read. ok is false for a user prompt. A subagent's ID is its agent_id.
func (p *payload) sender() (id string, ok bool) {
	prompt := strings.TrimSpace(p.Prompt)
	for _, start := range []*regexp.Regexp{notificationStart, messageStart} {
		if m := start.FindStringSubmatch(prompt); m != nil {
			return strings.TrimSpace(m[1]), true
		}
	}
	return "", false
}

// fromOther reports whether the prompt is from background work or an agent, and
// surely not from this agent.
func (p *payload) fromOther(agent string) bool {
	id, ok := p.sender()
	return ok && id != "" && id != agent
}

// readFields decodes the top-level fields one by one, and keeps those before
// the point where the input is cut off or stops being JSON. fields has a
// pointer for each name.
func readFields(in io.Reader, fields map[string]any) {
	dec := json.NewDecoder(io.LimitReader(in, maxPayload))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return
	}
	for dec.More() {
		name, err := dec.Token()
		if err != nil {
			break
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			break
		}
		if s, ok := name.(string); ok && fields[s] != nil {
			_ = json.Unmarshal(value, fields[s]) // a value of another type is as good as none
		}
	}
}
