package hook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
)

const (
	fxShell   = "shell"   // the tool that runs commands
	fxAsk     = "ask"     // the surface of a headless run, fx ask
	fxWorking = "working" // the state of a subagent that runs
	fxIdle    = "idle"    // the state of one that has reported

	fxPostToolUse = "PostToolUse"
)

// fxTimeout limits asking fx for its live sessions. A variable for the tests.
var fxTimeout = 2 * time.Second

// fx's hooks have Claude Code's format, but differ in what they report and in
// the answers they take.
var fx = dialect{
	harness:      config.HarnessFx,
	idField:      "session_id",
	commandField: "tool_input.command",
	read:         readFx,
	pipeline:     fxPipeline,
	complete:     completeFx,
	encode:       encodeFx,
	gate:         gateFx,
}

func readFx(in io.Reader) payload {
	// fx doesn't number a turn's model calls, so only the record can tell whether one starts a turn.
	p := payload{MidTurn: true}
	var input map[string]any
	var surface string
	readFields(in, map[string]any{
		"session_id":       &p.SessionID,
		"cwd":              &p.Cwd,
		"hook_event_name":  &p.HookEventName,
		"source":           &p.Source,
		"reason":           &p.Reason,
		"prompt":           &p.Prompt,
		"stop_hook_active": &p.StopHookActive,
		"agent_id":         &p.AgentID,
		"fx_surface":       &surface,
		"tool_name":        &p.ToolName,
		"tool_input":       &input,
	})
	p.Unattended = surface == fxAsk
	if p.ToolName == fxShell {
		p.CommandLine, p.HasCommand = input["command"].(string)
	}
	p.NoCommand = p.ToolName != "" && p.ToolName != fxShell || input != nil && input["command"] == nil
	return p
}

// fxPipelines has what fx does differently. It drops context in an answer to a
// model call, so what a turn has to be told waits for the user's next prompt, or for
// fxAfterTool.
var fxPipelines = map[string]pipeline{
	"prompt-submit":      {steps: []step{startTurn, remindReload, remindRoles, remindWindDown, remindFrozen, surfaceEdits}},
	"model-call":         {steps: []step{startTurn}, unneeded: startsNoTurn},
	"permission-request": {steps: []step{rememberPrompt, requestPermission}},
	"compacted":          {steps: []step{noteCompaction}},
}

// fxAfterTool also has the reminder that a turn started by a subagent's report
// after /compact would miss. Of the events after a tool call, fx was only seen to
// take context in this one.
var fxAfterTool = pipeline{
	steps:    []step{resumeTurn, remindReload, repeatWindDown},
	unneeded: func(r *run) bool { return nothingToResume(r) && (r.record == nil || !r.record.Reload) },
}

// repeatWindDown is remindWindDown for a call that has the reminder of remindReload.
func repeatWindDown(r *run) error {
	if r.record == nil || !r.record.Reload {
		return nil
	}
	return remindWindDown(r)
}

// fxPipeline runs nothing for a subagent's calls: they have the subagent's own
// session ID, and nothing names the parent.
func fxPipeline(event string, p *payload) (pipeline, bool) {
	if p.AgentID != "" {
		return pipeline{}, true
	}
	if event == "post-tool" && p.HookEventName == fxPostToolUse {
		return fxAfterTool, true
	}
	if own, ok := fxPipelines[event]; ok {
		return own, true
	}
	shared, ok := pipelines[event]
	return shared, ok
}

// completeFx asks fx which subagents run, for the events that record it. If fx
// can't tell, their number stays unknown.
func completeFx(r *run) error {
	if r.in.Event != "stop" && r.in.Event != "compacted" {
		return nil
	}
	sessions, err := fxLiveSessions(r.ctx, r.taskDir)
	if err != nil {
		return fmt.Errorf("asking fx for its live sessions: %w", err)
	}
	for _, s := range sessions {
		if s.ID == r.payload.SessionID {
			if tasks, known := appendWorking(taskList{}, s.Agents); known {
				r.payload.BackgroundTasks = tasks
			}
			break
		}
	}
	return nil
}

type fxSession struct {
	ID     string    `json:"id"`
	Agents []fxAgent `json:"agents"`
}

type fxAgent struct {
	ID     string    `json:"id"`
	State  string    `json:"state"`
	Agents []fxAgent `json:"agents"`
}

// appendWorking adds the subagents that run, at any depth. known is false if one
// is in a state that mh doesn't know, which may well mean that it still runs.
func appendWorking(tasks taskList, agents []fxAgent) (_ taskList, known bool) {
	for _, a := range agents {
		switch a.State {
		case fxWorking:
			tasks = append(tasks, backgroundTask{ID: a.ID, Type: taskSubagent})
		case fxIdle:
		default:
			return nil, false
		}
		if tasks, known = appendWorking(tasks, a.Agents); !known {
			return nil, false
		}
	}
	return tasks, true
}

// fxLiveSessions lists the sessions that run in dir.
func fxLiveSessions(ctx context.Context, dir string) ([]fxSession, error) {
	ctx, cancel := context.WithTimeout(ctx, fxTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "fx", "sessions", "--live", "--json")
	cmd.Dir = dir
	cmd.WaitDelay = 200 * time.Millisecond
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	} else if err != nil {
		return nil, err
	}
	var live struct {
		Kind     string      `json:"kind"`
		Sessions []fxSession `json:"sessions"`
	}
	if err := json.Unmarshal(out, &live); err != nil {
		return nil, err
	}
	if live.Kind != "live_sessions" {
		return nil, errors.New("the answer isn't a list of live sessions")
	}
	return live.Sessions, nil
}

// encodeFx leaves context out of every answer but those that fx takes it in.
// In an answer to Stop, it would keep the turn from ending.
func encodeFx(p *payload, reason, added string) any {
	switch p.HookEventName {
	case "SessionStart", "UserPromptSubmit", fxPostToolUse:
	default:
		added = ""
	}
	if reason == "" && added == "" {
		return nil
	}
	return encodeClaudeCode(p, reason, added)
}

// gateFx denies a subagent's command: fx would have the coordinator's model
// answer the question, not the user. It denies one in fx ask too, where a
// question ends the run without a reply.
func gateFx(p *payload, reason string) any {
	if reason == "" {
		return nil
	}
	decision := "ask"
	switch {
	case p.AgentID != "":
		decision, reason = "deny", reason+" Only the coordinator runs this, after the user's yes."
	case p.Unattended:
		decision, reason = "deny", reason+" Nobody can be asked in this run."
	}
	return output{Specific: &specificOutput{
		HookEventName: p.HookEventName, PermissionDecision: decision, PermissionDecisionReason: reason,
	}}
}
