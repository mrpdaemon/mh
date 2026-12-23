// Package session is a task's registry of harness sessions, one
// .mh/sessions/<id>.toml each (design M1 §9).
//
// Every write holds .mh/sessions/lock. flock isn't re-entrant, so a function
// passed to Update must not call back into this package's locking functions:
// Update, EndStale and List. It may append events: the lock order is
// sessions/lock, then events.lock, never the reverse.
package session

import (
	"time"

	"github.com/mrpdaemon/mh/internal/procx"
)

// Activities. They only mean something while the session is live.
const (
	Working    = "working"
	Idle       = "idle"
	Permission = "permission"
)

// RoleCoordinator is the role of the session that runs the task.
const RoleCoordinator = "coordinator"

// ReasonGone is the end reason of a session whose process disappeared.
const ReasonGone = "gone"

// Record is one session's file.
type Record struct {
	ID            string    `toml:"id"`
	Harness       string    `toml:"harness"`
	Role          string    `toml:"role"`
	MHLaunched    bool      `toml:"mh_launched"`
	Started       time.Time `toml:"started"`
	Source        string    `toml:"source"`
	Ended         time.Time `toml:"ended"` // zero while running
	EndReason     string    `toml:"end_reason"`
	Transcript    string    `toml:"transcript"`
	Cwd           string    `toml:"cwd"`
	PID           int       `toml:"pid"` // the harness process; 0 when unknown
	PIDStart      time.Time `toml:"pid_start"`
	TmuxPane      string    `toml:"tmux_pane"`
	Activity      string    `toml:"activity"`
	ActivitySince time.Time `toml:"activity_since"`
	RemindedPhase string    `toml:"reminded_phase"`
}

// Live reports whether the session still runs. One with an unknown PID counts
// as live until it ends.
func (r *Record) Live() bool {
	return r.Ended.IsZero() && (r.PID == 0 || procx.Running(r.PID, r.PIDStart))
}

// End marks the session ended, and reports false if it already was.
func (r *Record) End(reason string, now time.Time) bool {
	if !r.Ended.IsZero() {
		return false
	}
	r.Ended, r.EndReason = seconds(now), reason
	return true
}

// SetActivity reports whether that changed the activity; ActivitySince moves
// only then.
func (r *Record) SetActivity(activity string, now time.Time) bool {
	if r.Activity == activity {
		return false
	}
	r.Activity, r.ActivitySince = activity, seconds(now)
	return true
}

func seconds(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }
