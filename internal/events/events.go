// Package events is a task's append-only event log, .mh/events.jsonl (design
// M1 §6). The envelope and type names are a public interface, documented in
// docs/events.md. The package is a leaf: it imports only the standard library
// and internal/fsx.
package events

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"
)

const (
	// Version is the envelope version written in every event's "v".
	Version = 1
	// MaxLine caps one stored line, in bytes, including its newline.
	MaxLine = 8 << 10

	FileName = "events.jsonl"
	LockName = "events.lock"

	metaDir = ".mh"
)

// Type names (v1).
const (
	TaskCreated         = "task.created"
	WorktreeAdded       = "worktree.added"
	WorktreeRemoved     = "worktree.removed"
	BranchAdded         = "branch.added"
	BranchMoved         = "branch.moved"
	IssuesAdded         = "issues.added"
	RolesChanged        = "roles.changed"
	TrackerChanged      = "tracker.changed"
	SessionStarted      = "session.started"
	SessionClaimed      = "session.claimed"
	SessionEnded        = "session.ended"
	TurnEnded           = "turn.ended"
	PermissionRequested = "permission.requested"
	DocsEdited          = "docs.edited"
	FrontmatterInvalid  = "frontmatter.invalid"
	PhaseChanged        = "phase.changed"
	ApprovalRecorded    = "approval.recorded"
	StepChanged         = "step.changed"
	WaitingSet          = "waiting.set"
	WaitingCleared      = "waiting.cleared"
	RunWaiting          = "run.waiting"
	RunStarted          = "run.started"
	RunFinished         = "run.finished"
	RunFailed           = "run.failed"
	WindDownStarted     = "winddown.started"
	WindDownLifted      = "winddown.lifted"
	TaskFrozen          = "task.frozen"
	TaskUnfrozen        = "task.unfrozen"
	PRChanged           = "pr.changed"
	Landed              = "landed"
	Archived            = "archived"
)

// Event is one line of the log. Append fills V and Seq, and TS when it's zero.
type Event struct {
	V       int             `json:"v"`
	Seq     int64           `json:"seq"`
	TS      Time            `json:"ts"`
	Type    string          `json:"type"`
	Task    string          `json:"task"`
	Session string          `json:"session,omitempty"`
	Data    json.RawMessage `json:"data"`
}

// TimeFormat is the layout of "ts": UTC with milliseconds.
const TimeFormat = "2006-01-02T15:04:05.000Z"

// Time is a timestamp that marshals in TimeFormat.
type Time struct{ time.Time }

func (t Time) MarshalJSON() ([]byte, error) {
	return []byte(`"` + t.UTC().Format(TimeFormat) + `"`), nil
}

func (t *Time) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return err
	}
	t.Time = v.UTC()
	return nil
}

var emptyObject = json.RawMessage("{}")

// New builds an event of type typ for the task with full name task. data is
// marshaled into Data and must be a JSON object; nil gives {}.
func New(task, typ string, data any) (Event, error) {
	ev := Event{Type: typ, Task: task, Data: emptyObject}
	if data == nil {
		return ev, nil
	}
	b, err := marshal(data)
	if err != nil {
		return Event{}, fmt.Errorf("%s data: %w", typ, err)
	}
	if string(b) == "null" {
		return ev, nil
	}
	if !isObject(b) {
		return Event{}, fmt.Errorf("%s data isn't a JSON object", typ)
	}
	ev.Data = b
	return ev, nil
}

// Truncate cuts s to at most n bytes at a rune boundary, ending it with "…"
// when anything was cut. An n shorter than "…" gives a bare cut.
func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	const ellipsis = "…"
	keep, suffix := n-len(ellipsis), ellipsis
	if keep < 0 {
		keep, suffix = max(n, 0), ""
	}
	for keep > 0 && !utf8.RuneStart(s[keep]) {
		keep--
	}
	return s[:keep] + suffix
}

// marshal is json.Marshal without HTML escaping, so stored lines stay readable.
func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func isObject(b []byte) bool {
	b = bytes.TrimLeft(b, " \t\r\n")
	return len(b) > 0 && b[0] == '{'
}

// parseLine decodes one stored line; ok is false for a malformed one.
func parseLine(line []byte) (Event, bool) {
	var ev Event
	if err := json.Unmarshal(line, &ev); err != nil || ev.Seq <= 0 {
		return Event{}, false
	}
	return ev, true
}

var errNoMeta = errors.New("no .mh folder")
