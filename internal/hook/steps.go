package hook

import (
	"reflect"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/frontmatter"
	"github.com/mrpdaemon/mh/internal/session"
)

const (
	sourceCompact    = "compact"
	permissionPrompt = "permission_prompt"

	maxMessage = 1 << 10 // of permission.requested

	// Limits of frontmatter.invalid, which keep it under events.MaxLine.
	maxErrors   = 10
	maxErrorLen = 500
)

// endStale ends the sessions this one replaces or outlived.
func endStale(r *run) error {
	return session.EndStale(r.taskDir, r.taskName(), r.payload.SessionID, r.harness())
}

func startSession(r *run) error {
	r.change(func(rec *session.Record) error { return r.start(rec, r.payload.Source) })
	return nil
}

// start creates or refreshes rec, and logs session.started. The source is ""
// when mh missed the real start.
func (r *run) start(rec *session.Record, source string) error {
	if rec.Started.IsZero() {
		rec.Started = r.now()
	}
	rec.Ended, rec.EndReason = time.Time{}, ""
	role, proc := r.in.Getenv("MH_ROLE"), r.harness()
	rec.Harness, rec.Role, rec.MHLaunched = config.HarnessClaudeCode, role, role != ""
	rec.Source, rec.Transcript, rec.Cwd = source, r.payload.Transcript, r.payload.Cwd
	rec.PID, rec.PIDStart, rec.TmuxPane = proc.PID, proc.Start, r.in.Getenv("TMUX_PANE")
	// An automatic compaction happens in the middle of a turn.
	if source != sourceCompact || rec.Activity == "" {
		rec.Activity, rec.ActivitySince = session.Idle, r.now()
	}
	ev, err := events.New("", events.SessionStarted, events.SessionStartedData{
		Harness: rec.Harness, Role: rec.Role, Source: source, Transcript: rec.Transcript, PID: rec.PID, Pane: rec.TmuxPane,
	})
	r.started = &ev
	return err
}

func endSession(r *run) error {
	r.change(func(rec *session.Record) error {
		if rec.Started.IsZero() || !rec.End(r.payload.Reason, r.now()) {
			return nil
		}
		return r.emit(events.SessionEnded, events.SessionEndedData{Reason: r.payload.Reason})
	})
	return nil
}

// startTurn also runs when background work ends, whose notification is a prompt.
func startTurn(r *run) error {
	r.change(func(rec *session.Record) error {
		if rec.Started.IsZero() || !rec.Ended.IsZero() {
			if err := r.start(rec, ""); err != nil {
				return err
			}
		}
		rec.SetActivity(session.Working, r.now())
		return nil
	})
	return nil
}

// checkFrontmatter blocks on invalid front matter, and logs what changed in
// valid front matter since the last turn.
func checkFrontmatter(r *run) error {
	if !r.coordinator() {
		return nil
	}
	res, err := frontmatter.Load(r.taskDir)
	if err != nil {
		return err
	}
	switch res.State {
	case frontmatter.Invalid:
		var all, logged []string
		for i, p := range res.Errors {
			all = append(all, p.String())
			if i < maxErrors {
				logged = append(logged, events.Truncate(p.String(), maxErrorLen))
			}
		}
		const fix = "\nFix the front matter in progress.md, then end your turn."
		r.block(events.Truncate(strings.Join(all, "\n"), maxText-len(fix)) + fix)
		return r.emit(events.FrontmatterInvalid, events.FrontmatterInvalidData{Errors: logged})
	case frontmatter.OK:
		r.change(func(*session.Record) error { return r.diffFrontmatter(res.FrontMatter) })
	}
	return nil
}

// diffFrontmatter runs under the lock, so that two calls never log one change.
func (r *run) diffFrontmatter(cur *frontmatter.FrontMatter) error {
	prev, err := frontmatter.LoadSnapshot(r.taskDir)
	r.fail(err)
	if reflect.DeepEqual(prev, cur) {
		return nil
	}
	evs, err := frontmatter.Diff(prev, cur)
	if err != nil {
		return err
	}
	r.events = append(r.events, evs...)
	r.saves = append(r.saves, func() error { return frontmatter.SaveSnapshot(r.taskDir, cur) })
	return nil
}

// endTurn does nothing about a blocked turn but keep it working, whichever step
// blocks it. It's the last step so that turn.ended is the last event.
func endTurn(r *run) error {
	r.change(func(rec *session.Record) error {
		if rec.Started.IsZero() {
			if err := r.start(rec, ""); err != nil {
				return err
			}
		}
		if r.blocked() {
			rec.SetActivity(session.Working, r.now())
			return nil
		}
		rec.SetActivity(session.Idle, r.now())
		return r.emit(events.TurnEnded, nil)
	})
	return nil
}

func requestPermission(r *run) error {
	if t := r.payload.NotificationType; t != "" && t != permissionPrompt {
		return nil
	}
	r.change(func(rec *session.Record) error {
		if rec.Started.IsZero() {
			if err := r.start(rec, ""); err != nil {
				return err
			}
		}
		rec.SetActivity(session.Permission, r.now())
		return r.emit(events.PermissionRequested, events.PermissionRequestedData{Message: events.Truncate(r.payload.Message, maxMessage)})
	})
	return nil
}

// resumeTurn catches an answered permission prompt, and a turn whose start mh
// missed.
func resumeTurn(r *run) error {
	r.change(func(rec *session.Record) error {
		if waiting(rec) {
			rec.SetActivity(session.Working, r.now())
		}
		return nil
	})
	return nil
}

func isWorking(r *run) bool { return r.record == nil || !waiting(r.record) }

func waiting(rec *session.Record) bool { return running(rec) && rec.Activity != session.Working }

func running(rec *session.Record) bool { return !rec.Started.IsZero() && rec.Ended.IsZero() }

// abortTurn is for turns that end without a Stop: the user interrupted, or the
// API failed.
func abortTurn(r *run) error {
	r.change(func(rec *session.Record) error {
		if running(rec) {
			rec.SetActivity(session.Idle, r.now())
		}
		return nil
	})
	return nil
}
