package hook

import (
	"encoding/json"
	"io"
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
	Source           string // SessionStart
	Reason           string // SessionEnd
	Prompt           string // UserPromptSubmit
	StopHookActive   bool   // Stop
	Message          string // Notification
	NotificationType string // Notification
	AgentID          string // set on a subagent's calls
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
