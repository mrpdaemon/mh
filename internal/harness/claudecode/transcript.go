package claudecode

import (
	"bufio"
	"bytes"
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
	"unicode"
	"unicode/utf8"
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
		err = fmt.Errorf("no earlier interactive session in %s (only Claude Code transcripts are read)", dir)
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
	_, err = eachRecord(f, func(r *record) bool {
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

// decode is json.Unmarshal, except that a field of an unexpected type is left empty.
func decode(data []byte, v any) error {
	err := json.Unmarshal(data, v)
	var te *json.UnmarshalTypeError
	if errors.As(err, &te) {
		return nil
	}
	return err
}

// eachRecord calls fn for each record until it returns false, and counts the malformed lines.
func eachRecord(r io.Reader, fn func(*record) bool) (malformed int, err error) {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return malformed, err
		}
		last := err == io.EOF
		if len(bytes.TrimSpace(line)) > 0 {
			var rec record
			if decode(line, &rec) == nil {
				if !fn(&rec) {
					return malformed, nil
				}
			} else if !last { // a live session may still be writing the last line
				malformed++
			}
		}
		if last {
			return malformed, nil
		}
	}
}

// Entry kinds.
const (
	KindPrompt    = "prompt"
	KindAssistant = "assistant"
	KindDispatch  = "dispatch"
	KindMessage   = "message"
	KindAgentRun  = "agent-run"
	KindMarker    = "marker"
)

// Entry is one thing that happened in a session.
type Entry struct {
	Time        time.Time `json:"time,omitzero"`
	Kind        string    `json:"kind"`
	Text        string    `json:"text"`
	To          string    `json:"to,omitempty"`          // message
	Description string    `json:"description,omitempty"` // dispatch
	Status      string    `json:"status,omitempty"`      // agent-run
}

// Transcript is a condensed session.
type Transcript struct {
	Started, Ended time.Time
	Entries        []Entry
	Malformed      int
}

// Condense reads a transcript and keeps what a later session needs to know.
func Condense(r io.Reader) (*Transcript, error) {
	c := condenser{runs: map[string]int{}}
	malformed, err := eachRecord(r, func(rec *record) bool {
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
	t    Transcript
	runs map[string]int // tool-use ID of an `mh agent run` to its entry
}

func (c *condenser) add(r *record) {
	if ts, err := time.Parse(time.RFC3339, r.Timestamp); err == nil {
		if c.t.Started.IsZero() {
			c.t.Started = ts
		}
		c.t.Ended = ts
	}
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
			c.emit(Entry{Kind: KindPrompt, Text: promptText(contentText(a.Prompt))})
		case a.CommandMode == "task-notification" && (a.Origin == nil || a.Origin.Kind == "task-notification"):
			c.notification(contentText(a.Prompt))
		}
	case "system":
		if r.Subtype == "compact_boundary" {
			c.emit(Entry{Kind: KindMarker, Text: "context compacted"})
		}
	}
}

// emit adds e at the current time, unless there's nothing in it, and reports whether it did.
func (c *condenser) emit(e Entry) bool {
	e.Text = clean(e.Text)
	if e.Text == "" && e.Description == "" {
		return false
	}
	e.Time = c.t.Ended
	c.t.Entries = append(c.t.Entries, e)
	return true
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
			c.emit(Entry{Kind: KindPrompt, Text: promptText(text)})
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
		c.emit(Entry{Kind: KindMarker, Text: "interrupted by the user"})
	case isResult, r.IsCompactSummary,
		slices.ContainsFunc(harnessTags, func(tag string) bool { return strings.HasPrefix(text, tag) }):
	default:
		c.emit(Entry{Kind: KindPrompt, Text: promptText(text)})
	}
}

// maxClip is how many characters of a dispatch's prompt or an `mh agent run` line are kept.
const maxClip = 600

func (c *condenser) assistant(r *record) {
	for _, b := range blocks(r.Message.Content) {
		switch b.Type {
		case "text":
			c.emit(Entry{Kind: KindAssistant, Text: b.Text})
		case "thinking":
			// The short messages shown between tool calls are stored as thinking.
			if r.ThinkingDisplay == "updates" {
				c.emit(Entry{Kind: KindAssistant, Text: b.Thinking})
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
	if decode(b.Input, &in) != nil {
		return
	}
	switch b.Name {
	case "Agent", "Task":
		c.emit(Entry{Kind: KindDispatch, Description: oneLine(in.Description), Text: clip(clean(in.Prompt), maxClip)})
	case "SendMessage":
		var msg string
		if json.Unmarshal(in.Message, &msg) != nil {
			msg = string(in.Message)
		}
		c.emit(Entry{Kind: KindMessage, To: oneLine(in.To), Text: msg})
	case "Bash":
		line := agentRunLines(in.Command)
		if utf8.RuneCountInString(line) > maxClip {
			line = clip(line, maxClip-1)
		}
		if c.emit(Entry{Kind: KindAgentRun, Text: line, Status: "unknown"}) && b.ID != "" {
			c.runs[b.ID] = len(c.t.Entries) - 1
		}
	}
}

// agentRunRE matches `mh agent run` where a command starts, after optional assignments, nice and a path.
var agentRunRE = regexp.MustCompile(`^[ \t]*` +
	`(?:[A-Za-z_]\w*=(?:"[^"]*"|'[^']*'|[^\s;&|()"'])*[ \t]+)*` +
	`(?:nice(?:[ \t]+-n[ \t]*-?\d+|[ \t]+--adjustment=-?\d+|[ \t]+-\d+)?[ \t]+)?` +
	`(?:["']?[^\s;&|()"']*/mh["']?|mh)[ \t]+agent[ \t]+run(?:[\s;&|)]|$)`)

// agentRunLines returns the lines of a shell command that run `mh agent run`, cleaned.
func agentRunLines(command string) string {
	var b strings.Builder
	for line := range strings.Lines(command) { // so that an unterminated escape ends with its line
		b.WriteString(stripControl(line))
	}
	text, starts := scanShell(b.String())
	var lines []string
	end := -1 // of the last line added
	for _, i := range starts {
		if i <= end || !agentRunRE.MatchString(text[i:]) {
			continue
		}
		end = len(text)
		if n := strings.IndexByte(text[i:], '\n'); n >= 0 {
			end = i + n
		}
		lines = append(lines, strings.TrimSpace(text[strings.LastIndexByte(text[:i], '\n')+1:end]))
	}
	return strings.Join(lines, "\n")
}

var (
	heredocRE = regexp.MustCompile(`^<<(-?)[ \t]*((?:\\.|'[^'\n]*'|"[^"\n]*"|[^\s;&|<>()'"\\])+)`)
	// literalRE matches '…' and $'…', to the end if they aren't closed.
	literalRE = regexp.MustCompile(`^(?:'[^']*'?|\$'(?:[^'\\]|\\[\s\S])*'?)`)
	unquoter  = strings.NewReplacer(`\`, "", `'`, "", `"`, "")
)

type heredoc struct {
	end  string
	tabs bool // <<-, whose lines can be indented with tabs
}

// scanShell returns command without its heredoc bodies and with continued lines
// joined, and the offsets in that where a command can start, which are never in
// a quoted string or a comment. It knows just enough shell syntax for that.
func scanShell(command string) (text string, starts []int) {
	var out strings.Builder
	var docs []heredoc // opened on this line
	var open []byte    // the enclosing `"`, `(` and, for each parenthesis in arithmetic, `+`
	starts = []int{0}
	for s := command; s != ""; {
		var in byte
		if len(open) > 0 {
			in = open[len(open)-1]
		}
		n, start := 1, false // how much of s to copy, and whether a command can start after it
		switch {
		case strings.HasPrefix(s, "\\\n"):
			out.WriteByte(' ')
			s = s[2:]
			continue
		case s[0] == '\n' && in != '"':
			out.WriteByte('\n')
			starts = append(starts, out.Len())
			s = s[1:]
			for _, d := range docs {
				s = d.skip(s)
			}
			docs = nil
			continue
		case s[0] == '\\':
			n = min(2, len(s))
		case strings.HasPrefix(s, "$(("):
			n, open = 3, append(open, '+', '+')
		case strings.HasPrefix(s, "$("):
			n, start, open = 2, true, append(open, '(')
		case s[0] == '"' && in == '"':
			open = open[:len(open)-1]
		case in == '"':
		case s[0] == '"':
			open = append(open, '"')
		case s[0] == '\'', strings.HasPrefix(s, "$'"):
			n = len(literalRE.FindString(s))
		case s[0] == '#' && (out.Len() == 0 || strings.IndexByte(" \t\n;&|()", out.String()[out.Len()-1]) >= 0):
			if n = strings.IndexByte(s, '\n'); n < 0 {
				n = len(s)
			}
		case in == '+' && s[0] == '(':
			open = append(open, '+')
		case strings.HasPrefix(s, "(("):
			n, start, open = 2, true, append(open, '+', '+')
		case s[0] == '(':
			start, open = true, append(open, '(')
		case s[0] == ')' && in != 0:
			open = open[:len(open)-1]
		case strings.IndexByte(";&|", s[0]) >= 0:
			start = true
		case strings.HasPrefix(s, "<<<"):
			n = 3
		case in != '+' && strings.HasPrefix(s, "<<"):
			if m := heredocRE.FindStringSubmatch(s); m != nil {
				n, docs = len(m[0]), append(docs, heredoc{unquoter.Replace(m[2]), m[1] != ""})
			}
		}
		out.WriteString(s[:n])
		s = s[n:]
		if start {
			starts = append(starts, out.Len())
		}
	}
	return out.String(), starts
}

// skip returns what follows the heredoc's end in s, which is nothing if it never ends.
func (h heredoc) skip(s string) string {
	for s != "" {
		var line string
		line, s, _ = strings.Cut(s, "\n")
		if h.tabs {
			line = strings.TrimLeft(line, "\t")
		}
		if line == h.end {
			break
		}
	}
	return s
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
	_ = decode(toolUseResult, &res)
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
	} else if s := oneLine(firstTag(text, "status")); s != "" {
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
	if decode(content, &bs) != nil {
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

// ansiRE matches CSI sequences, terminated string sequences (OSC, DCS, …) and two-character escapes.
var ansiRE = regexp.MustCompile(`(?:\x1b\[|\x{9b})[0-?]*[ -/]*[@-~]|\x1b[\]PX^_][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[ -/]*[0-~]`)

func clean(s string) string { return strings.TrimSpace(stripControl(s)) }

func stripControl(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, ansiRE.ReplaceAllString(s, ""))
}

func oneLine(s string) string { return strings.Join(strings.Fields(clean(s)), " ") }

// clip cuts s to its first n characters, adding "…" when anything was cut.
func clip(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i] + "…"
		}
		n--
	}
	return s
}

// render formats e, with its time if known, and the date if it differs from prev's.
func (e Entry) render(prev time.Time) string {
	var s string
	if !e.Time.IsZero() {
		s = "[" + FormatTime(e.Time, prev) + "] "
	}
	switch e.Kind {
	case KindMarker:
		return s + e.Text + "\n"
	case KindPrompt:
		s += "user"
	case KindDispatch:
		s += "subagent: " + e.Description
	case KindMessage:
		s += "message to " + e.To
	case KindAgentRun:
		s += "agent run (" + e.Status + ")"
	default:
		s += e.Kind
	}
	if e.Text != "" {
		s += "\n" + e.Text
	}
	return s + "\n"
}

// shownBefore is the last time shown before entries[i]. Only the first entries can lack a time, so start is right after one.
func shownBefore(entries []Entry, i int, start time.Time) time.Time {
	if i == 0 || entries[i-1].Time.IsZero() {
		return start
	}
	return entries[i-1].Time
}

// FormatTime formats t in local time, with the date if it differs from prev's.
func FormatTime(t, prev time.Time) string {
	t, prev = t.Local(), prev.Local()
	if t.Format(time.DateOnly) == prev.Format(time.DateOnly) {
		return t.Format(time.TimeOnly)
	}
	return t.Format(time.DateTime)
}

// Render formats entries as text, separated by blank lines. prev is the last time shown before them.
func Render(entries []Entry, prev time.Time) string {
	var b strings.Builder
	for i, e := range entries {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(e.render(shownBefore(entries, i, prev)))
	}
	return b.String()
}

// Tail keeps the newest entries that Render in at most maxBytes, and returns
// how many it left out. If the newest alone is too big, it keeps that one's end.
func Tail(entries []Entry, prev time.Time, maxBytes int) (kept []Entry, omitted int) {
	rest := 0 // the rendered size of entries[i+1:], after the first entry kept
	for i := len(entries) - 1; i >= 0; i-- {
		if len(entries[i].render(prev))+rest > maxBytes {
			if i < len(entries)-1 {
				return entries[i+1:], i + 1
			}
			return []Entry{cutStart(entries[i], prev, maxBytes)}, i
		}
		if i > 0 {
			rest += 1 + len(entries[i].render(shownBefore(entries, i, prev)))
		}
	}
	return entries, 0
}

// cutStart drops the start of e's text so that e renders in maxBytes, or as "…" if even that is too long.
func cutStart(e Entry, prev time.Time, maxBytes int) Entry {
	text := e.Text
	e.Text = "…"
	start := len(text) - max(maxBytes-len(e.render(prev)), 0)
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	e.Text += text[start:]
	return e
}
