package claudecode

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
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/transcript"
)

const transcriptExt = ".jsonl"

// Session is a Claude Code session's transcript file.
type Session struct {
	ID, Path string
	Modified time.Time
}

// TranscriptPath is the file of session id in dir.
func TranscriptPath(dir, id string) string { return filepath.Join(dir, id+transcriptExt) }

// FindSession picks a session in dir: id if given, else the newest interactive one that isn't in skip.
func FindSession(dir, id string, skip ...string) (*Session, error) {
	all, err := listSessions(dir)
	if err != nil {
		return nil, err
	}
	if id != "" {
		for _, s := range all {
			if s.ID == id {
				return s, nil
			}
		}
		if len(all) == 0 {
			return nil, fmt.Errorf("no session %s: there are no Claude Code transcripts in %s", id, dir)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "no session %s in %s; the sessions there are, newest first:", id, dir)
		for _, s := range all {
			fmt.Fprintf(&b, "\n  %s  %s", s.ID, s.Modified.Local().Format(time.DateTime))
		}
		return nil, errors.New(b.String())
	}
	all = slices.DeleteFunc(all, func(s *Session) bool { return slices.Contains(skip, s.ID) })
	s, err := FirstInteractive(all)
	if err == nil && s == nil {
		err = fmt.Errorf("no earlier interactive Claude Code session in %s", dir)
	}
	return s, err
}

// FirstInteractive returns the first session whose transcript exists and holds
// an interactive conversation, or nil.
func FirstInteractive(sessions []*Session) (*Session, error) {
	for _, s := range sessions {
		ok, err := interactive(s.Path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if ok {
			return s, nil
		}
	}
	return nil, nil
}

// listSessions returns dir's sessions, newest first. A missing dir has none.
func listSessions(dir string) ([]*Session, error) {
	files, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var all []*Session
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), transcriptExt)
		if !ok || id == "" {
			continue
		}
		path := filepath.Join(dir, f.Name())
		fi, err := os.Stat(path)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		all = append(all, &Session{ID: id, Path: path, Modified: fi.ModTime()})
	}
	slices.SortFunc(all, func(a, b *Session) int {
		return cmp.Or(b.Modified.Compare(a.Modified), cmp.Compare(a.ID, b.ID))
	})
	return all, nil
}

// interactive reports whether Claude has replied in the transcript, and its first user record isn't from
// `claude -p` or the SDK. A user record alone isn't enough: /clear writes itself into the new session's transcript.
func interactive(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	prompted, replied, headless := false, false, false
	_, err = transcript.EachRecord(f, func(r *record) bool {
		switch {
		case r.Type == "user" && !prompted:
			prompted, headless = true, strings.HasPrefix(r.Entrypoint, "sdk-")
		case r.Type == "assistant" && !r.IsSidechain:
			replied = true
		}
		return !headless && (!prompted || !replied)
	})
	return prompted && replied && !headless, err
}

type origin struct {
	Kind string `json:"kind"`
}

// record is the part of a transcript line that's read. The format is undocumented (notes in design m1 §21, item D).
type record struct {
	Type             string  `json:"type"`
	Subtype          string  `json:"subtype"`
	Timestamp        string  `json:"timestamp"`
	Entrypoint       string  `json:"entrypoint"`
	IsSidechain      bool    `json:"isSidechain"`
	IsMeta           bool    `json:"isMeta"`
	IsCompactSummary bool    `json:"isCompactSummary"`
	ThinkingDisplay  string  `json:"thinkingDisplay"`
	Origin           *origin `json:"origin"`
	Message          struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	ToolUseResult json.RawMessage `json:"toolUseResult"`
	Attachment    struct {
		Type        string          `json:"type"`
		CommandMode string          `json:"commandMode"`
		Origin      *origin         `json:"origin"`
		Prompt      json.RawMessage `json:"prompt"`
	} `json:"attachment"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
}

// Condense reads a transcript and keeps what a later session needs to know.
func (Harness) Condense(r io.Reader) (*transcript.Transcript, error) {
	c := condenser{runs: map[string]int{}}
	malformed, err := transcript.EachRecord(r, func(rec *record) bool {
		c.add(rec)
		return true
	})
	if err != nil {
		return nil, err
	}
	c.t.Malformed = malformed
	return &c.t, nil
}

type condenser struct {
	t    transcript.Transcript
	runs map[string]int // tool-use ID of an `mh agent run` to its entry
}

func (c *condenser) add(r *record) {
	c.t.SetTime(r.Timestamp)
	if r.IsSidechain || r.IsMeta {
		return
	}
	switch r.Type {
	case "user":
		c.user(r)
	case "assistant":
		c.assistant(r)
	case "attachment":
		a := r.Attachment
		if a.Type != "queued_command" {
			return
		}
		switch {
		case a.CommandMode == "prompt" && a.Origin != nil && a.Origin.Kind == "human":
			c.t.Add(transcript.Entry{Kind: transcript.KindPrompt, Text: promptText(contentText(a.Prompt))})
		case a.CommandMode == "task-notification" && (a.Origin == nil || a.Origin.Kind == "task-notification"):
			c.notification(contentText(a.Prompt))
		}
	case "system":
		if r.Subtype == "compact_boundary" {
			c.t.Add(transcript.Entry{Kind: transcript.KindMarker, Text: "context compacted"})
		}
	}
}

var (
	interruptRE = regexp.MustCompile(`^\[Request interrupted by user[^\]]*\]$`)
	harnessTags = []string{"<local-command-", "<bash-stdout>", "<bash-stderr>", "<task-notification>", "<system-reminder>"}
)

func (c *condenser) user(r *record) {
	text := strings.TrimSpace(contentText(r.Message.Content))
	if r.Origin != nil {
		switch r.Origin.Kind {
		case "human":
			c.t.Add(transcript.Entry{Kind: transcript.KindPrompt, Text: promptText(text)})
		case "task-notification":
			c.notification(text)
		}
		return
	}
	isResult := false
	for _, b := range blocks(r.Message.Content) {
		if b.Type == "tool_result" {
			isResult = true
			c.result(b, r.ToolUseResult)
		}
	}
	switch {
	case interruptRE.MatchString(text):
		c.t.Add(transcript.Entry{Kind: transcript.KindMarker, Text: "interrupted by the user"})
	case isResult, r.IsCompactSummary,
		slices.ContainsFunc(harnessTags, func(tag string) bool { return strings.HasPrefix(text, tag) }):
	default:
		c.t.Add(transcript.Entry{Kind: transcript.KindPrompt, Text: promptText(text)})
	}
}

func (c *condenser) assistant(r *record) {
	for _, b := range blocks(r.Message.Content) {
		switch b.Type {
		case "text":
			c.t.Add(transcript.Entry{Kind: transcript.KindAssistant, Text: b.Text})
		case "thinking":
			// The short messages shown between tool calls are stored as thinking.
			if r.ThinkingDisplay == "updates" {
				c.t.Add(transcript.Entry{Kind: transcript.KindAssistant, Text: b.Thinking})
			}
		case "tool_use":
			c.toolUse(b)
		}
	}
}

func (c *condenser) toolUse(b block) {
	var in struct {
		Description string          `json:"description"`
		Prompt      string          `json:"prompt"`
		To          string          `json:"to"`
		Message     json.RawMessage `json:"message"`
		Command     string          `json:"command"`
	}
	if transcript.Decode(b.Input, &in) != nil {
		return
	}
	switch b.Name {
	case "Agent", "Task":
		c.t.AddDispatch(in.Description, in.Prompt)
	case "SendMessage":
		var msg string
		if json.Unmarshal(in.Message, &msg) != nil {
			msg = string(in.Message)
		}
		c.t.Add(transcript.Entry{Kind: transcript.KindMessage, To: transcript.OneLine(in.To), Text: msg})
	case "Bash":
		if i, ok := c.t.AddAgentRun(in.Command); ok && b.ID != "" {
			c.runs[b.ID] = i
		}
	}
}

var (
	exitCodeRE = regexp.MustCompile(`^Exit code (\d+)\b`)
	// Anchored, since the summary also quotes the command's description.
	summaryExitRE = regexp.MustCompile(`exit code (\d+)\)?\s*$`)
)

// result sets the status of the `mh agent run` that b is the result of, if any.
func (c *condenser) result(b block, toolUseResult json.RawMessage) {
	i, ok := c.runs[b.ToolUseID]
	if !ok {
		return
	}
	var res struct {
		BackgroundTaskID string `json:"backgroundTaskId"`
	}
	_ = transcript.Decode(toolUseResult, &res)
	status := "exit 0"
	switch m := exitCodeRE.FindStringSubmatch(strings.TrimSpace(contentText(b.Content))); {
	case b.IsError && m != nil:
		status = "exit " + m[1]
	case b.IsError:
		status = "failed"
	case res.BackgroundTaskID != "":
		status = "running"
	}
	c.t.Entries[i].Status = status
}

// notification sets the status of the background `mh agent run` that a task notification is about, if any.
func (c *condenser) notification(text string) {
	i, ok := c.runs[strings.TrimSpace(firstTag(text, "tool-use-id"))]
	if !ok {
		return
	}
	if m := summaryExitRE.FindStringSubmatch(firstTag(text, "summary")); m != nil {
		c.t.Entries[i].Status = "exit " + m[1]
	} else if s := transcript.OneLine(firstTag(text, "status")); s != "" {
		c.t.Entries[i].Status = s
	}
}

// firstTag returns what's inside the first <name> element of text.
func firstTag(text, name string) string {
	_, rest, _ := strings.Cut(text, "<"+name+">")
	inner, _, ok := strings.Cut(rest, "</"+name+">")
	if !ok {
		return ""
	}
	return inner
}

// promptText turns the tags of a slash command or a `!` command back into what was typed.
func promptText(text string) string {
	text = strings.TrimSpace(text)
	switch {
	case strings.HasPrefix(text, "<command-message>"), strings.HasPrefix(text, "<command-name>"):
		name := strings.TrimSpace(firstTag(text, "command-name"))
		if name == "" {
			return text
		}
		return "/" + strings.TrimPrefix(name, "/") + " " + strings.TrimSpace(firstTag(text, "command-args"))
	case strings.HasPrefix(text, "<bash-input>"):
		return "! " + strings.TrimSpace(firstTag(text, "bash-input"))
	}
	return text
}

// blocks returns a message's content blocks; plain string content has none.
func blocks(content json.RawMessage) []block {
	var bs []block
	if transcript.Decode(content, &bs) != nil {
		return nil
	}
	return bs
}

// contentText returns string content, or the text blocks of a list.
func contentText(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s
	}
	var texts []string
	for _, b := range blocks(content) {
		if b.Type == "text" {
			texts = append(texts, b.Text)
		}
	}
	return strings.Join(texts, "\n")
}
