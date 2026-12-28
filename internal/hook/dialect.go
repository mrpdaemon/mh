package hook

import (
	"io"

	"github.com/mrpdaemon/mh/internal/config"
)

// dialect is how one harness talks to its hooks.
type dialect struct {
	harness      string // for the record and session.started
	idField      string // names the payload's session ID in errors
	commandField string // names the gate's command in errors
	read         func(io.Reader) payload
	// pipeline picks what an event runs, or returns false for an unknown one.
	pipeline func(event string, p *payload) (pipeline, bool)
	// encode returns the JSON to print. Either text can be "", but not both.
	encode func(p *payload, reason, added string) any
	// gate returns the gate's answer: to ask the user for the reason, or no opinion
	// if it's "". nil prints nothing. Without the func, the harness has no gate.
	gate func(reason string) any
	// asksUnchecked has the gate also ask when mh can't check a command, such as a
	// push if the config can't be loaded.
	asksUnchecked bool
}

// dialects has the harnesses that `mh hook` takes as its second argument.
var dialects = map[string]dialect{config.HarnessClaudeCode: claudeCode, config.HarnessAgy: agy, config.HarnessPi: pi}

var claudeCode = dialect{
	harness: config.HarnessClaudeCode,
	idField: "session_id",
	read:    readClaudeCode,
	pipeline: func(event string, _ *payload) (pipeline, bool) {
		p, ok := pipelines[event]
		return p, ok
	},
	encode: encodeClaudeCode,
}

func readClaudeCode(in io.Reader) payload {
	var p payload
	readFields(in, map[string]any{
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
	})
	return p
}

type output struct {
	Decision string          `json:"decision,omitempty"`
	Reason   string          `json:"reason,omitempty"`
	Specific *specificOutput `json:"hookSpecificOutput,omitempty"`
}

type specificOutput struct {
	HookEventName     string `json:"hookEventName"`
	AdditionalContext string `json:"additionalContext"`
}

func encodeClaudeCode(p *payload, reason, added string) any {
	var out output
	if reason != "" {
		out.Decision, out.Reason = "block", reason
	}
	if added != "" {
		out.Specific = &specificOutput{p.HookEventName, added}
	}
	return out
}
