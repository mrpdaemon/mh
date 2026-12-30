// Package session is a task's registry of harness sessions, one
// .mh/sessions/<id>.toml each (design M1 §9).
//
// Every write holds .mh/sessions/lock. flock isn't re-entrant, so a function
// passed to Update must not call back into this package's locking functions:
// Update, EndStale, List, Claim, MarkRolesChanged and Stop. All and Live are safe there. It may
// append events: the lock order is sessions/lock, then events.lock, never the
// reverse.
package session

import (
	"fmt"
	"slices"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/procx"
)

// Activities. They only mean something while the session is live.
const (
	Working    = "working"
	Idle       = "idle"
	Permission = "permission"
)

// Roles. A session without one has "".
const (
	RoleCoordinator = "coordinator" // runs the task
	RoleExtra       = "extra"       // another session was the coordinator already
)

// End reasons mh sets itself; the others come from the harness.
const (
	ReasonGone    = "gone"    // the process disappeared
	ReasonStopped = "stopped" // Stop ended it
)

// reasonExit is the harness's reason that config.RestartsInPlace is about.
const reasonExit = "exit"

// Record is one session's file.
type Record struct {
	ID            string    `toml:"id"`
	Harness       string    `toml:"harness"`
	Role          string    `toml:"role"`
	MHLaunched    bool      `toml:"mh_launched"`
	Started       time.Time `toml:"started"`
	Source        string    `toml:"source"`
	Ended         time.Time `toml:"ended"` // zero while running; see also Restarted
	EndReason     string    `toml:"end_reason"`
	Transcript    string    `toml:"transcript"`
	Cwd           string    `toml:"cwd"`
	PID           int       `toml:"pid"` // the harness process; 0 when unknown
	PIDStart      time.Time `toml:"pid_start"`
	TmuxPane      string    `toml:"tmux_pane"`
	Activity      string    `toml:"activity"`
	ActivitySince time.Time `toml:"activity_since"`
	InTurn        bool      `toml:"in_turn,omitempty"` // the session's own turn is open; unlike Activity, a subagent's permission prompt doesn't affect it

	Subagents      int  `toml:"subagents"` // running when its last turn ended
	SubagentsKnown bool `toml:"subagents_known"`
	// Commands is how many background commands other than an mh agent run were running
	// at the last end of a turn that told. Only Claude Code tells.
	Commands int `toml:"background_commands,omitempty"`

	// Who asked for permission last. Whether the prompt is open is up to Activity.
	PromptAgent     string `toml:"prompt_agent"` // the subagent's ID, "" for the session itself
	PromptAgentType string `toml:"prompt_agent_type"`
	PromptTool      string `toml:"prompt_tool"` // "" when mh doesn't know who asked

	RemindedPhase string `toml:"reminded_phase"`
	RolesChanged  bool   `toml:"roles_changed,omitempty"` // the task's roles, and the coordinator isn't told yet

	WindDown time.Time `toml:"wind_down,omitempty"` // since of the task's mark, once the coordinator is told; zero again after it's told of the call-off

	// Only for a harness that doesn't tell a prompt from a wake-up, or announce a compaction.
	LastInput string `toml:"last_input,omitempty"` // SHA-256 of the last prompt the user typed
	Reload    bool   `toml:"reload,omitempty"`     // compacted, and the coordinator's next turn isn't told yet
}

// Live reports whether the session still runs. One with an unknown PID counts
// as live until it ends.
func (r *Record) Live() bool {
	return r.Ended.IsZero() && r.PID == 0 || r.open() && procx.Running(r.PID, r.PIDStart)
}

// open reports whether the session runs if its process does.
func (r *Record) open() bool { return r.Ended.IsZero() || r.mayRestart() }

// mayRestart reports whether the end on record can have been a restart of the harness.
func (r *Record) mayRestart() bool {
	return !r.Ended.IsZero() && r.EndReason == reasonExit && r.PID != 0 && config.RestartsInPlace(r.Harness)
}

// Restarted reports whether the session has an end on record but goes on, since the
// harness only restarted itself. Its next turn reopens the record.
func (r *Record) Restarted() bool { return r.mayRestart() && r.Live() }

// End marks the session ended, and reports false if it already was. Another reason
// replaces an end that can have been a restart.
func (r *Record) End(reason string, now time.Time) bool {
	if !r.open() || r.mayRestart() && reason == r.EndReason {
		return false
	}
	r.Ended, r.EndReason, r.InTurn = seconds(now), reason, false
	return true
}

// SetActivity reports whether that changed the activity; ActivitySince moves
// only then. Leaving Permission forgets the prompt.
func (r *Record) SetActivity(activity string, now time.Time) bool {
	if r.Activity == activity {
		return false
	}
	if r.Activity == Permission {
		r.ForgetPrompt()
	}
	r.Activity, r.ActivitySince = activity, seconds(now)
	return true
}

// ForgetPrompt makes it unknown who asked for permission last.
func (r *Record) ForgetPrompt() { r.PromptAgent, r.PromptAgentType, r.PromptTool = "", "", "" }

// ForgetSubagents makes it unknown how many subagents run.
func (r *Record) ForgetSubagents() { r.Subagents, r.SubagentsKnown = 0, false }

// SubagentPrompt reports whether a subagent's permission prompt is open.
func (r *Record) SubagentPrompt() bool { return r.Activity == Permission && r.PromptAgent != "" }

// Process names the harness process in messages.
func (r *Record) Process() string {
	if r.PID == 0 {
		return "unknown process"
	}
	return fmt.Sprintf("process %d", r.PID)
}

// Label describes the session in messages, as "<id> (<role>, process <PID>)".
func (r *Record) Label() string {
	if r.Role == "" {
		return r.ID + " (" + r.Process() + ")"
	}
	return r.ID + " (" + r.Role + ", " + r.Process() + ")"
}

// runs reports whether p is the record's process.
func (r *Record) runs(p procx.Proc) bool {
	return r.PID == p.PID && procx.SameStart(r.PIDStart, p.Start)
}

func (r *Record) proc() procx.Proc { return procx.Proc{PID: r.PID, Start: r.PIDStart} }

// Coordinator returns the first live coordinator in recs, which is the newest
// one in the order of List, All and Live, or nil.
func Coordinator(recs []*Record) *Record { return Holder(recs, "") }

// Holder returns the live coordinator that keeps session id from having the
// role, or nil when id can have it. Under the lock, it decides a claim.
func Holder(recs []*Record, id string) *Record {
	for _, r := range recs {
		if r.Role == RoleCoordinator && r.ID != id && r.Live() {
			return r
		}
	}
	return nil
}

// Previous returns the coordinator sessions other than except, live or not, the
// last active first. Started and Ended don't give that order: a resumed
// conversation keeps its old start, and a sweep sets the end late.
func Previous(recs []*Record, except string) []*Record {
	var prev []*Record
	for _, r := range recs {
		if r.Role == RoleCoordinator && r.ID != except {
			prev = append(prev, r)
		}
	}
	slices.SortStableFunc(prev, func(a, b *Record) int { return b.ActivitySince.Compare(a.ActivitySince) })
	return prev
}

// ByProcess returns the running session of the live process p, or nil. If mh
// missed the end of an earlier one, that's the last active: a resumed
// conversation keeps its old start.
func ByProcess(recs []*Record, p procx.Proc) *Record {
	var last *Record
	for _, r := range recs {
		if p.PID != 0 && r.open() && r.runs(p) && (last == nil || r.ActivitySince.After(last.ActivitySince)) {
			last = r
		}
	}
	return last
}

func seconds(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }
