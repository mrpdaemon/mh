package hook

import (
	"io"
	"path/filepath"

	"github.com/mrpdaemon/mh/internal/config"
)

// The values in pi's events that matter to mh.
const (
	piReload = "reload" // why a session ends and starts again on /reload, with the same ID
	piError  = "error"  // the outcome of a turn whose last request failed
)

// pi's hooks are calls from mh's own extension, which passes pi's words on.
var pi = dialect{
	harness:      config.HarnessPi,
	idField:      "session_id",
	commandField: "command",
	read:         readPi,
	pipeline:     piPipeline,
	encode:       encodePi,
	gate:         gatePi,

	asksUnchecked: true,
}

func readPi(in io.Reader) payload {
	p := payload{BackgroundTasks: taskList{}} // pi has no subagents
	var command any
	readFields(in, map[string]any{
		"session_id":      &p.SessionID,
		"transcript_path": &p.Transcript,
		"cwd":             &p.Cwd,
		"source":          &p.Source,
		"reason":          &p.Reason,
		"outcome":         &p.Reason,
		"continued":       &p.StopHookActive,
		"command":         &command,
		"tool":            &p.ToolName,
		"message":         &p.Message,
	})
	p.CommandLine, p.HasCommand = command.(string)
	switch p.Source {
	case "new":
		p.Source = "clear"
	case "fork":
		p.Source = "resume"
	}
	// pi doesn't make a custom session folder absolute.
	if p.Transcript != "" && !filepath.IsAbs(p.Transcript) && filepath.IsAbs(p.Cwd) {
		p.Transcript = filepath.Join(p.Cwd, p.Transcript)
	}
	return p
}

func piPipeline(event string, p *payload) (pipeline, bool) {
	switch {
	case event == "session-start" && p.Source == piReload, event == "session-end" && p.Reason == piReload:
		return pipeline{}, true
	case event == "stop" && p.Reason == piError:
		event = "turn-aborted"
	case event == "notification": // pi has no permission-request before it
		return pipeline{steps: []step{rememberPrompt, requestPermission}}, true
	}
	shared, ok := pipelines[event]
	return shared, ok
}

type piOutput struct {
	Block   string `json:"block,omitempty"`
	Context string `json:"context,omitempty"`
	Ask     string `json:"ask,omitempty"` // the gate's
}

func encodePi(_ *payload, reason, added string) any {
	return piOutput{Block: reason, Context: added}
}

func gatePi(_ *payload, reason string) any {
	if reason == "" {
		return nil
	}
	return piOutput{Ask: reason}
}
