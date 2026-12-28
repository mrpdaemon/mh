// Package transcript is a harness-neutral, condensed record of a coordinator's conversation (design M1 §13).
package transcript

import (
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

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
	From        string    `json:"from,omitempty"`        // message to the agent, instead of To
	Description string    `json:"description,omitempty"` // dispatch
	Status      string    `json:"status,omitempty"`      // agent-run
}

// Transcript is a condensed session.
type Transcript struct {
	Started, Ended time.Time
	Entries        []Entry
	Malformed      int
}

// ansiRE matches CSI sequences, terminated string sequences (OSC, DCS, …) and two-character escapes.
var ansiRE = regexp.MustCompile(`(?:\x1b\[|\x{9b})[0-?]*[ -/]*[@-~]|\x1b[\]PX^_][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[ -/]*[0-~]`)

func Clean(s string) string { return strings.TrimSpace(stripControl(s)) }

func stripControl(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, ansiRE.ReplaceAllString(s, ""))
}

func OneLine(s string) string { return strings.Join(strings.Fields(Clean(s)), " ") }

// Clip cuts s to its first n characters, adding "…" when anything was cut.
func Clip(s string, n int) string {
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
		if e.From != "" {
			s += "message from " + e.From
		} else {
			s += "message to " + e.To
		}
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
