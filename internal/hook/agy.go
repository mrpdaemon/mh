package hook

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/xdg"
)

// The reasons in agy's Stop payload that matter to mh.
const (
	agyCanceled  = "USER_CANCELED"
	agyError     = "ERROR"
	agyCompacted = "TERMINAL_CUSTOM_HOOK" // together with /compact as the last input
)

var agy = dialect{
	harness:      config.HarnessAgy,
	idField:      "rootConversationId",
	commandField: "toolCall.args.CommandLine",
	read:         readAgy,
	pipeline:     agyPipeline,
	encode:       encodeAgy,
	gate:         gateAgy,
}

func readAgy(in io.Reader) payload {
	var p payload
	var conversation, input string
	var invocation *int
	var idle bool
	var tool struct{ Args struct{ CommandLine string } }
	readFields(in, map[string]any{
		"rootConversationId": &p.SessionID,
		"conversationId":     &conversation,
		"transcriptPath":     &p.Transcript,
		"cwd":                &p.Cwd,
		"hookEventName":      &p.HookEventName,
		"lastUserInput":      &input,
		"invocationNum":      &invocation,
		"continuationActive": &p.StopHookActive,
		"terminationReason":  &p.Reason,
		"fullyIdle":          &idle,
		"toolCall":           &tool,
	})
	p.CommandLine, p.HasCommand = tool.Args.CommandLine, tool.Args.CommandLine != ""
	if conversation != p.SessionID {
		p.AgentID = conversation
	}
	for _, path := range []*string{&p.Transcript, &p.Cwd} {
		if full, err := xdg.ExpandHome(*path); err == nil {
			*path = full
		}
	}
	if input != "" {
		sum := sha256.Sum256([]byte(input))
		p.LastInput = hex.EncodeToString(sum[:])
	}
	if words := strings.Fields(input); len(words) > 0 {
		p.Compact = words[0] == "/compact"
	}
	// Without a number, only the record can tell whether a turn starts.
	p.MidTurn = invocation == nil || *invocation > 0
	if idle {
		p.BackgroundTasks = taskList{}
	}
	return p
}

// agyPipelines has what agy does differently. It has no prompt-submit, but
// reports each model call.
var agyPipelines = map[string]pipeline{
	"model-call": {steps: []step{replaceStale, startTurn, remindReload, remindRoles, remindWindDown, remindFrozen, surfaceEdits}, unneeded: startsNoTurn},
	"compacted":  {steps: []step{replaceStale, noteCompaction}},
}

func agyPipeline(event string, p *payload) (pipeline, bool) {
	if event == "stop" {
		switch {
		case p.Reason == agyCanceled, p.Reason == agyError:
			event = "turn-aborted"
		case p.Compact && p.Reason == agyCompacted:
			event = "compacted"
		}
	}
	if own, ok := agyPipelines[event]; ok {
		return own, true
	}
	shared, ok := pipelines[event]
	return shared, ok
}

type agyOutput struct {
	Decision    string    `json:"decision,omitempty"`
	Reason      string    `json:"reason,omitempty"`
	InjectSteps []agyStep `json:"injectSteps,omitempty"`
}

type agyStep struct {
	SystemMessage agyMessage `json:"systemMessage"`
}

type agyMessage struct {
	SystemMessage string `json:"systemMessage"`
}

// gateAgy's other answer has no decision, and must never be "allow".
func gateAgy(_ *payload, reason string) any {
	if reason == "" {
		return agyOutput{}
	}
	return agyOutput{Decision: "force_ask", Reason: reason}
}

func encodeAgy(_ *payload, reason, added string) any {
	var out agyOutput
	if reason != "" {
		out.Decision, out.Reason = "continue", reason
	}
	if added != "" {
		out.InjectSteps = []agyStep{{agyMessage{added}}}
	}
	return out
}
