package hook

import (
	"encoding/json"
	"io"
	"regexp"
	"strings"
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
	Reason           string   // SessionEnd
	Prompt           string   // UserPromptSubmit
	StopHookActive   bool     // Stop
	Message          string   // Notification
	NotificationType string   // Notification
	AgentID          string   // set on a subagent's calls
	AgentType        string   // set on a subagent's calls
	ToolName         string   // PermissionRequest, PostToolUse, PostToolUseFailure
	BackgroundTasks  taskList // Stop
}

// Types of background tasks.
const (
	taskShell    = "shell"
	taskSubagent = "subagent"
)

// taskList is background_tasks, or nil if it's missing or can't be read.
type taskList []struct {
	ID   any // a string, but another type doesn't spoil the list
	Type string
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

// readPayload decodes the top-level fields one by one, and keeps those before
// the point where the input is cut off or stops being JSON.
func readPayload(in io.Reader) payload {
	var p payload
	fields := map[string]any{
		"session_id":        &p.SessionID,
		"transcript_path":   &p.Transcript,
		"cwd":               &p.Cwd,
		"hook_event_name":   &p.HookEventName,
		"source":            &p.Source,
		"reason":            &p.Reason,
		"prompt":            &p.Prompt,
		"stop_hook_active":  &p.StopHookActive,
		"message":           &p.Message,
		"notification_type": &p.NotificationType,
		"agent_id":          &p.AgentID,
		"agent_type":        &p.AgentType,
		"tool_name":         &p.ToolName,
		"background_tasks":  &p.BackgroundTasks,
	}
	dec := json.NewDecoder(io.LimitReader(in, maxPayload))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return p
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
	return p
}
