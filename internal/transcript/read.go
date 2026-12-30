package transcript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"
	"unicode/utf8"
)

// Decode is json.Unmarshal, except that a field of an unexpected type is left empty.
func Decode(data []byte, v any) error {
	err := json.Unmarshal(data, v)
	var te *json.UnmarshalTypeError
	if errors.As(err, &te) {
		return nil
	}
	return err
}

// EachRecord calls fn for each JSON line until it returns false, and counts the malformed lines.
func EachRecord[T any](r io.Reader, fn func(*T) bool) (malformed int, err error) {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return malformed, err
		}
		last := err == io.EOF
		if len(bytes.TrimSpace(line)) > 0 {
			var rec T
			if Decode(line, &rec) == nil {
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

// SetTime takes the time of the record being read, which the entries added next get.
func (t *Transcript) SetTime(timestamp string) {
	if ts, err := time.Parse(time.RFC3339, timestamp); err == nil {
		t.At(ts)
	}
}

// At is SetTime for a time that isn't text.
func (t *Transcript) At(ts time.Time) {
	if t.Started.IsZero() {
		t.Started = ts
	}
	t.Ended = ts
}

// Add adds e at the current time, unless there's nothing in it, and reports whether it did.
func (t *Transcript) Add(e Entry) bool {
	e.Text = Clean(e.Text)
	if e.Text == "" && e.Description == "" {
		return false
	}
	e.Time = t.Ended
	t.Entries = append(t.Entries, e)
	return true
}

// maxClip is how many characters of a dispatch's prompt or an `mh agent run` line are kept.
const maxClip = 600

// AddDispatch adds the start of a subagent.
func (t *Transcript) AddDispatch(description, prompt string) {
	t.Add(Entry{Kind: KindDispatch, Description: OneLine(description), Text: Clip(Clean(prompt), maxClip)})
}

// AddAgentRun adds the `mh agent run` lines of a shell command, if it has any.
// It returns the entry's index, whose status isn't known yet.
func (t *Transcript) AddAgentRun(command string) (i int, ok bool) {
	line := AgentRunLines(command)
	if utf8.RuneCountInString(line) > maxClip {
		line = Clip(line, maxClip-1)
	}
	ok = t.Add(Entry{Kind: KindAgentRun, Text: line, Status: "unknown"})
	return len(t.Entries) - 1, ok
}
