package fx

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/transcript"
)

// FindTranscript needs an ID: fx keeps the conversations of all folders
// together, those of `mh agent run` in the task folder included.
func (Harness) FindTranscript(_ string, c harness.Conversation, _ ...string) (*harness.Conversation, error) {
	if c.ID == "" {
		return nil, errors.New("no record of an earlier coordinator conversation with a reply in this task; mh task transcript --session <id> reads one by its ID")
	}
	path, err := logFile(c.ID)
	if err != nil {
		return nil, err
	}
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("no fx conversation %s: there's no %s", c.ID, path)
	}
	return &harness.Conversation{ID: c.ID, Transcript: path}, nil
}

// FirstReplied only looks in fx's folder, since fx's hooks don't report a path.
func (Harness) FirstReplied(_ string, conversations []harness.Conversation) (*harness.Conversation, error) {
	for _, c := range conversations {
		path, err := logFile(c.ID)
		if err != nil {
			return nil, err
		}
		ok, err := replied(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if ok {
			return &harness.Conversation{ID: c.ID, Transcript: path}, nil
		}
	}
	return nil, nil
}

func logFile(id string) (string, error) {
	dir := os.Getenv("FX_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".fx")
	}
	return filepath.Join(dir, "sessions", "v2", id, "log.jsonl"), nil
}

// replied also counts a reply whose tool calls haven't ended, so that a
// conversation cut off in its first step isn't passed over for an older one.
func replied(path string) (bool, error) {
	found := false
	err := readLog(path, func(r *record) bool {
		found = r.item() == "assistant" || r.item() == "assistant_running"
		return !found
	})
	return found, err
}

// goesOn returns why fx would go on with the conversation by itself when it's
// reopened, as the end of a sentence about it, or "". An interrupted turn has only
// ended if the user did it. No other reason was seen, so any other counts as cut off.
// What fx does about a subagent's report that it hasn't delivered wasn't tried.
func goesOn(path string) (why string, err error) {
	open := false
	waiting := map[int]bool{}
	running, reports := map[string]bool{}, map[string]bool{} // by the work IDs of subagents
	err = readLog(path, func(r *record) bool {
		if r.Turn != 0 {
			open = r.Kind != "turn_committed" && (r.Kind != "turn_interrupted" || r.Reason != "cancel")
		}
		switch r.Kind {
		case "input_accepted":
			waiting[r.ID] = true
		case "input_delivered", "input_withdrawn": // the latter is only known from fx's strings
			delete(waiting, r.ID)
		case "child_spawned":
			running[r.WorkID] = true
		case "child_finished":
			delete(running, r.WorkID)
			if string(r.Data.Report) == "true" {
				reports[r.WorkID] = true
			}
		}
		if r.item() == "child_report" {
			delete(reports, r.Data.WorkID)
		}
		return true
	})
	switch {
	case err != nil:
		return "", err
	case open:
		return "was cut off in the middle of a turn, and fx would go on with that by itself", nil
	case len(waiting) > 0:
		return "has a prompt that fx hadn't started on, and fx may do that by itself", nil
	case len(running) > 0:
		return "ended while a subagent still ran, and fx may start a turn by itself to take its report", nil
	case len(reports) > 0:
		return "ended before a subagent's report was delivered, and fx may start a turn by itself to take it", nil
	}
	return "", nil
}

func readLog(path string, fn func(*record) bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := eachRecord(f, fn); err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	return nil
}

const logVersion = "1"

// eachRecord is transcript.EachRecord for the one version of the log that mh knows.
func eachRecord(r io.Reader, fn func(*record) bool) (malformed int, err error) {
	var unknown error
	malformed, err = transcript.EachRecord(r, func(rec *record) bool {
		if v := string(rec.Version); v != logVersion {
			unknown = fmt.Errorf("fx wrote it in version %s of its log format, and mh only reads version %s", cmp.Or(v, "(none)"), logVersion)
			return false
		}
		return fn(rec)
	})
	return malformed, cmp.Or(err, unknown)
}

// record is the part of a log line that's read. The format is undocumented; these are the shapes fx 0.0.21-3653e26 (dev) writes.
type record struct {
	Version json.RawMessage `json:"v"`
	Millis  int64           `json:"ts"`
	Kind    string          `json:"kind"`
	ID      int             `json:"id"`      // of an input
	Turn    int             `json:"turn"`    // of what belongs to a turn
	Reason  string          `json:"reason"`  // turn_interrupted
	Type    string          `json:"type"`    // item
	WorkID  string          `json:"work_id"` // child_spawned, child_finished
	Data    struct {
		Text        string          `json:"text"`
		By          string          `json:"by"` // author
		CallID      string          `json:"call_id"`
		ToolName    string          `json:"tool_name"`
		Arguments   string          `json:"arguments_json"`
		Status      string          `json:"status"`  // tool_result
		Preview     string          `json:"preview"` // tool_result
		Reason      string          `json:"reason"`  // interruption
		PartialText string          `json:"partial_text"`
		WorkID      string          `json:"work_id"` // child_report
		Report      json.RawMessage `json:"report"`  // child_finished: whether there is one; child_spawned: a word
	} `json:"data"`
}

// item returns the type of an item, or "" for another record.
func (r *record) item() string {
	if r.Kind != "item" {
		return ""
	}
	return r.Type
}

// Condense reads a log and keeps what a later session needs to know.
func (Harness) Condense(r io.Reader) (*transcript.Transcript, error) {
	c := condenser{runs: map[string]int{}, agents: map[string]bool{}}
	malformed, err := eachRecord(r, func(rec *record) bool {
		c.add(rec)
		return true
	})
	if err != nil {
		return nil, err
	}
	c.flush()
	c.t.Malformed = malformed
	return &c.t, nil
}

type condenser struct {
	t      transcript.Transcript
	runs   map[string]int  // call ID of an `mh agent run` to its entry
	agents map[string]bool // the subagents that were started
	// running has the text and calls of a reply whose calls haven't all ended. fx
	// writes them again when they have, so they only count if it never got to that.
	running []*record
}

func (c *condenser) add(r *record) {
	if r.Millis > 0 {
		c.t.At(time.UnixMilli(r.Millis))
	}
	if r.Kind == "compacted" {
		c.t.Add(transcript.Entry{Kind: transcript.KindMarker, Text: "context compacted"})
		return
	}
	d := r.Data
	switch r.item() {
	case "user":
		c.flush()
		c.t.Add(transcript.Entry{Kind: transcript.KindPrompt, Text: d.Text})
	case "author":
		if d.By == "child" {
			c.fromAgent()
		}
	case "child_report":
		c.fromAgent()
	case "steering":
		c.steering(d.Text)
	case "assistant_running", "tool_running":
		c.running = append(c.running, r)
	case "assistant":
		c.running = nil
		c.t.Add(transcript.Entry{Kind: transcript.KindAssistant, Text: d.Text})
	case "tool_call":
		c.running = nil
		c.call(r)
	case "tool_result":
		if i, ok := c.runs[d.CallID]; ok {
			c.t.Entries[i].Status = runStatus(d.Status, d.Preview)
		}
	case "cancelled_command":
		if i, ok := c.runs[d.CallID]; ok {
			c.t.Entries[i].Status = "canceled"
		}
	case "interruption":
		c.running = nil
		c.t.Add(transcript.Entry{Kind: transcript.KindAssistant, Text: d.PartialText})
		text := "interrupted"
		if d.Reason == "cancelled" {
			text += " by the user"
		}
		c.t.Add(transcript.Entry{Kind: transcript.KindMarker, Text: text})
	}
}

// flush adds what a turn that was cut off, or still runs, has written so far.
func (c *condenser) flush() {
	ended := c.t.Ended
	for _, r := range c.running {
		c.t.At(time.UnixMilli(r.Millis))
		if r.Type == "tool_running" {
			c.call(r)
		} else {
			c.t.Add(transcript.Entry{Kind: transcript.KindAssistant, Text: r.Data.Text})
		}
	}
	c.running, c.t.Ended = nil, ended
}

func (c *condenser) call(r *record) {
	var args struct {
		Command string `json:"command"` // shell
		Action  string `json:"action"`
		Agent   string `json:"agent"`   // subagent
		Message string `json:"message"` // subagent
	}
	if transcript.Decode([]byte(r.Data.Arguments), &args) != nil {
		return
	}
	switch r.Data.ToolName {
	case "shell":
		if i, ok := c.t.AddAgentRun(args.Command); ok {
			c.runs[r.Data.CallID] = i
		}
	case "subagent":
		switch {
		case args.Action != "message":
		case c.agents[args.Agent]:
			c.t.Add(transcript.Entry{Kind: transcript.KindMessage, To: transcript.OneLine(args.Agent), Text: args.Message})
		default:
			c.agents[args.Agent] = true
			c.t.AddDispatch(args.Agent, args.Message)
		}
	}
}

// shellRE matches the start of a shell result's preview. The whole may be cut, and then isn't JSON.
var shellRE = regexp.MustCompile(`^\{"state":"([a-z_]+)"(?:,"exit_code":(-?\d+))?`)

func runStatus(status, preview string) string {
	m := shellRE.FindStringSubmatch(preview)
	switch {
	case m != nil && m[2] != "":
		return "exit " + m[2]
	case m != nil && m[1] != "completed":
		return m[1]
	case status == "failure":
		return "failed"
	}
	return "unknown"
}

// maxReport is how many characters of a subagent's report are kept, as of a dispatch's prompt.
const maxReport = 600

// fromAgent turns the prompt just added into a message, since a subagent wrote
// it: fx stores a report as the prompt of the turn that it starts.
func (c *condenser) fromAgent() {
	if len(c.t.Entries) == 0 {
		return
	}
	e := &c.t.Entries[len(c.t.Entries)-1]
	if e.Kind != transcript.KindPrompt {
		return
	}
	e.Kind, e.From = transcript.KindMessage, "a subagent"
	var report struct{ Agent, Outcome, Output string }
	_, body, _ := strings.Cut(e.Text, "\n") // after a line for the model
	if json.Unmarshal([]byte(body), &report) == nil && report.Agent != "" && report.Outcome != "" {
		e.From, e.Text = transcript.OneLine(report.Agent), transcript.Clean(report.Output)
		if report.Outcome != "completed" {
			e.Text = strings.TrimSpace("(" + transcript.OneLine(report.Outcome) + ") " + e.Text)
		}
	}
	e.Text = transcript.Clip(e.Text, maxReport)
}

var steeringTagRE = regexp.MustCompile(`</?(?:fx_recovery_prompt|hook-context)(?: [^>]*)?>\n?`)

// steering adds what the model was told in mid-turn. Only a hook's context was seen there.
func (c *condenser) steering(text string) {
	from := "fx or the user"
	if strings.Contains(text, "<hook-context ") {
		from = "a hook"
	}
	c.t.Add(transcript.Entry{Kind: transcript.KindMessage, From: from, Text: steeringTagRE.ReplaceAllString(text, "")})
}
