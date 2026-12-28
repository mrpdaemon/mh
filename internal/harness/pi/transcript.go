package pi

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/transcript"
)

// FindTranscript needs an ID: `mh agent run` also starts pi in the task folder,
// and nothing in a session file tells a coordinator's session from a builder's.
func (Harness) FindTranscript(taskDir string, c harness.Conversation, _ ...string) (*harness.Conversation, error) {
	if c.ID == "" {
		return nil, errors.New("no record of an earlier coordinator conversation with a reply in this task; mh task transcript --session <id> reads one by its ID")
	}
	c.Transcript = recordedPath(taskDir, c.Transcript)
	if fi, err := os.Stat(c.Transcript); err == nil && fi.Mode().IsRegular() {
		return &c, nil
	}
	dir, err := sessionDir(taskDir)
	if err != nil {
		return nil, err
	}
	files, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, f := range files {
		_, name, _ := strings.Cut(f.Name(), "_") // after the time, which has no "_"
		if name == c.ID+".jsonl" && f.Type().IsRegular() {
			c.Transcript = filepath.Join(dir, f.Name())
			return &c, nil
		}
	}
	return nil, fmt.Errorf("no pi session %s: there's no *_%s.jsonl in %s", c.ID, c.ID, dir)
}

// recordedPath makes a session's recorded path absolute. With a relative session folder in its settings, pi reports a relative one.
func recordedPath(taskDir, path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(taskDir, path)
}

// sessionDir is where pi keeps the sessions of taskDir, unless its settings or flags name another folder.
func sessionDir(taskDir string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(taskDir); err == nil {
		taskDir = real // as pi sees its working directory
	}
	resolve := func(path string) string {
		if path == "~" || strings.HasPrefix(path, "~/") {
			return filepath.Join(home, path[1:])
		}
		if !filepath.IsAbs(path) {
			return filepath.Join(taskDir, path)
		}
		return path
	}
	if dir := os.Getenv("PI_CODING_AGENT_SESSION_DIR"); dir != "" {
		return resolve(dir), nil // shared by all working directories
	}
	agentDir := filepath.Join(home, ".pi", "agent")
	if dir := os.Getenv("PI_CODING_AGENT_DIR"); dir != "" {
		agentDir = resolve(dir)
	}
	slug := strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(strings.TrimPrefix(taskDir, "/"))
	return filepath.Join(agentDir, "sessions", "--"+slug+"--"), nil
}

// FirstReplied only looks at the recorded files. pi creates a session's file late, so one can be missing.
func (Harness) FirstReplied(taskDir string, conversations []harness.Conversation) (*harness.Conversation, error) {
	for _, c := range conversations {
		c.Transcript = recordedPath(taskDir, c.Transcript)
		ok, err := replied(c.Transcript)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if ok {
			return &c, nil
		}
	}
	return nil, nil
}

func replied(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	found := false
	_, err = transcript.EachRecord(f, func(r *record) bool {
		found = r.Type == "message" && r.Message.Role == "assistant"
		return !found
	})
	return found, err
}

// What mh's extension adds to a session.
const (
	toolAgentRun = "mh_agent_run" // the tool that starts a run in the background

	// Types of custom messages.
	customRole     = "mh-role"      // a role's instructions, loaded by a command
	customAgentRun = "mh-agent-run" // the end of a run started with toolAgentRun
	customStop     = "mh-stop"      // why a turn has to go on
	customContext  = "mh-context"   // what a hook adds to the context
)

// record is the part of an entry that's read, in version 3 of pi's session format (docs/session-format.md in pi's package).
type record struct {
	Type      string  `json:"type"`
	ID        string  `json:"id"`
	ParentID  *string `json:"parentId"`
	Timestamp string  `json:"timestamp"`
	Message   struct {
		Role       string  `json:"role"`
		Content    content `json:"content"`
		Command    string  `json:"command"` // bashExecution
		ToolCallID string  `json:"toolCallId"`
		ToolName   string  `json:"toolName"`
		IsError    bool    `json:"isError"`
		Details    details `json:"details"`
	} `json:"message"`
	// Of a custom message.
	CustomType string  `json:"customType"`
	Content    content `json:"content"`
	Details    details `json:"details"`
}

// details are those of mh's extension.
type details struct {
	ID      string `json:"id"`      // of a run: in the result of toolAgentRun, and in customAgentRun
	Code    *int   `json:"code"`    // customAgentRun
	Command string `json:"command"` // customRole
	Args    string `json:"args"`    // customRole
}

// status is how a run ended.
func (d details) status() string {
	if d.Code == nil {
		return "unknown"
	}
	return "exit " + strconv.Itoa(*d.Code)
}

// content is a list of blocks. pi also writes a single text as a string.
type content []block

type block struct {
	Type      string `json:"type"`
	Text      string `json:"text"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments struct {
		Command string  `json:"command"` // bash
		Args    runArgs `json:"args"`    // toolAgentRun
	} `json:"arguments"`
}

func (c *content) UnmarshalJSON(data []byte) error {
	var s string
	if json.Unmarshal(data, &s) == nil {
		*c = content{{Type: "text", Text: s}}
		return nil
	}
	return transcript.Decode(data, (*[]block)(c))
}

func (c content) text() string {
	var texts []string
	for _, b := range c {
		if b.Type == "text" {
			texts = append(texts, b.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// runArgs are the arguments as the model wrote them. pi takes a single value for
// a list and other types for strings, but stores them unchanged.
type runArgs []string

func (a *runArgs) UnmarshalJSON(data []byte) error {
	var values []json.RawMessage
	if json.Unmarshal(data, &values) != nil {
		values = []json.RawMessage{data}
	}
	*a = nil
	for _, v := range values {
		var s string
		if json.Unmarshal(v, &s) != nil {
			s = string(v)
		}
		*a = append(*a, s)
	}
	return nil
}

// Condense reads a session and keeps what a later session needs to know.
func (Harness) Condense(r io.Reader) (*transcript.Transcript, error) {
	var b branches
	c := condenser{calls: map[string]int{}, ended: map[string]string{}}
	malformed, err := transcript.EachRecord(r, func(rec *record) bool {
		if rec.Type != "session" {
			b.add(rec)
		}
		if rec.CustomType == customAgentRun && rec.Details.ID != "" {
			c.ended[rec.Details.ID] = rec.Details.status()
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	for _, rec := range b.current() {
		c.add(rec)
	}
	c.t.Malformed = malformed
	return &c.t, nil
}

// branches are the entries of a session, which form a tree: going back in pi leaves the abandoned ones in the file.
type branches struct {
	records []*record
	parents []int // indexes in records, -1 for a root
	byID    map[string]int
}

func (b *branches) add(r *record) {
	i := len(b.records)
	parent := -1
	if r.ParentID != nil {
		var ok bool
		if parent, ok = b.byID[*r.ParentID]; !ok {
			parent = i - 1 // the parent's line is malformed
		}
	}
	if b.byID == nil {
		b.byID = map[string]int{}
	}
	b.records, b.parents, b.byID[r.ID] = append(b.records, r), append(b.parents, parent), i
}

// current returns the entries from the root to the last one.
func (b *branches) current() []*record {
	var path []*record
	for i := len(b.records) - 1; i >= 0; i = b.parents[i] {
		path = append(path, b.records[i])
	}
	slices.Reverse(path)
	return path
}

type condenser struct {
	t     transcript.Transcript
	calls map[string]int // tool call ID of an `mh agent run` to its entry
	// ended has how each run started with toolAgentRun ended, by its ID. It's from all branches, since going back doesn't undo it.
	ended map[string]string
}

func (c *condenser) add(r *record) {
	c.t.SetTime(r.Timestamp)
	switch r.Type {
	case "message":
		c.message(r)
	case "custom_message":
		c.custom(r)
	case "compaction":
		c.t.Add(transcript.Entry{Kind: transcript.KindMarker, Text: "context compacted"})
	}
}

func (c *condenser) message(r *record) {
	switch m := r.Message; m.Role {
	case "user":
		c.t.Add(transcript.Entry{Kind: transcript.KindPrompt, Text: promptText(m.Content.text())})
	case "bashExecution":
		c.t.Add(transcript.Entry{Kind: transcript.KindPrompt, Text: "! " + m.Command})
	case "assistant":
		for _, b := range m.Content {
			switch b.Type {
			case "text":
				c.t.Add(transcript.Entry{Kind: transcript.KindAssistant, Text: b.Text})
			case "toolCall":
				c.call(b)
			}
		}
	case "toolResult":
		c.result(r)
	}
}

// skillRE matches a prompt that starts with a skill, which pi stores with the skill's file in it.
var skillRE = regexp.MustCompile(`(?s)^<skill name="([^"]+)" location="[^"]+">\n.*?\n</skill>(?:\n\n(.+))?$`)

// promptText turns a skill back into the command that was typed.
func promptText(text string) string {
	if m := skillRE.FindStringSubmatch(text); m != nil {
		return "/skill:" + m[1] + " " + m[2]
	}
	return text
}

func (c *condenser) call(b block) {
	command := ""
	switch b.Name {
	case "bash":
		command = b.Arguments.Command
	case toolAgentRun:
		command = runner.Quote(append([]string{"mh", "agent", "run"}, b.Arguments.Args...))
	}
	if i, ok := c.t.AddAgentRun(command); ok {
		c.calls[b.ID] = i
	}
}

var exitCodeRE = regexp.MustCompile(`(?:^|\n)Command exited with code (-?\d+)$`)

// result sets the status of the `mh agent run` that r is the result of, if any.
func (c *condenser) result(r *record) {
	i, ok := c.calls[r.Message.ToolCallID]
	if !ok {
		return
	}
	status := "exit 0"
	switch m := exitCodeRE.FindStringSubmatch(r.Message.Content.text()); {
	case r.Message.IsError && m != nil:
		status = "exit " + m[1]
	case r.Message.IsError:
		status = "failed"
	case r.Message.ToolName == toolAgentRun:
		status = cmp.Or(c.ended[r.Message.Details.ID], "running")
	}
	c.t.Entries[i].Status = status
}

func (c *condenser) custom(r *record) {
	switch r.CustomType {
	case customRole:
		if name := strings.TrimPrefix(r.Details.Command, "/"); name != "" {
			c.t.Add(transcript.Entry{Kind: transcript.KindPrompt, Text: "/" + name + " " + r.Details.Args})
		}
	case customStop, customContext:
		c.t.Add(transcript.Entry{Kind: transcript.KindMessage, From: "mh", Text: r.Content.text()})
	}
}
