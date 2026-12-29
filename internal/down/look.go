package down

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/status"
)

// look is what a task does at one moment.
type look struct {
	*status.Status
	live []status.Session
	runs []agentrun.RunStatus // active
	err  error                // mh can't tell what runs
}

func (t *target) look() look {
	l := look{Status: status.Activity(t.e, time.Now())}
	for _, s := range l.Sessions {
		if s.Live {
			l.live = append(l.live, s)
		}
	}
	l.runs = l.Agents().Runs
	if len(l.live) == 0 {
		_, l.err = session.Live(t.e.Dir) // to status, it's only a warning
		l.runs = slices.DeleteFunc(l.runs, bySubagent)
	}
	if !slices.ContainsFunc(l.runs, func(r agentrun.RunStatus) bool { return !bySubagent(r) }) {
		procs, err := agentrun.Processes(t.e.Dir)
		l.runs = append(l.runs, procs...)
		if l.err == nil {
			l.err = err
		}
	}
	return l
}

func bySubagent(r agentrun.RunStatus) bool { return r.RunAs == config.RunSubagent }

// gone reports whether mh sees nothing of the task running.
func (l look) gone() bool { return len(l.live) == 0 && len(l.runs) == 0 }

func busy(s status.Session) bool {
	return s.Activity == session.Working || s.Activity == session.Permission
}

func (l look) coordinates(s status.Session) bool {
	return l.Coordinator != nil && s.ID == l.Coordinator.Session
}

// whose names the session in messages.
func (l look) whose(s status.Session) string {
	if l.coordinates(s) {
		return "the coordinator"
	}
	return "another session"
}

// coordinatorInTurn reports whether the coordinator's own turn is open.
func (l look) coordinatorInTurn() bool {
	return slices.ContainsFunc(l.live, func(s status.Session) bool { return l.coordinates(s) && s.OwnTurn })
}

// only is l with none but the sessions of recs.
func (l look) only(recs []*session.Record) look {
	l.live = slices.DeleteFunc(slices.Clone(l.live), func(s status.Session) bool {
		return !slices.ContainsFunc(recs, func(r *session.Record) bool { return r.ID == s.ID })
	})
	return l
}

// subagents returns the coordinator's agents, and the other sessions' subagents in
// words. A count is from the end of the session's last turn, and a subagent's
// report is what usually starts the next one, so it leaves out those of a session in a turn.
func (l look) subagents() (own status.Agents, others []string) {
	if !l.coordinatorInTurn() {
		own = l.Agents()
	}
	for _, s := range l.live {
		if !l.coordinates(s) && !s.OwnTurn && s.Subagents > 0 {
			others = append(others, l.whose(s)+"'s "+status.Plural(s.Subagents, "subagent"))
		}
	}
	return own, others
}

// commands describes the sessions' background commands. As with subagents, it
// leaves out those of a session in a turn.
func (l look) commands() (texts []string) {
	for _, s := range l.live {
		if s.OwnTurn || s.Commands == 0 {
			continue
		}
		text := status.Plural(s.Commands, "background command")
		if !l.coordinates(s) {
			text = l.whose(s) + "'s " + text
		}
		texts = append(texts, text)
	}
	return texts
}

// waits describes what keeps the task from being stopped, except for settling.
// Background commands don't: one like a dev server never ends.
func (l look) waits() []string {
	var waits []string
	if l.err != nil {
		waits = append(waits, fmt.Sprintf("a look at what runs, which fails (%v)", l.err))
	}
	for _, s := range l.live {
		switch s.Activity {
		case session.Working:
			waits = append(waits, l.whose(s)+"'s turn to end")
		case session.Permission:
			waits = append(waits, "your answer to "+l.whose(s)+"'s permission prompt")
		}
	}
	agents, others := l.subagents()
	if agents.Subagents > 0 {
		waits = append(waits, status.Plural(agents.Subagents, "subagent"))
	}
	if agents.Unknown {
		waits = append(waits, list(l.ActiveSteps())+", where mh can't tell whether an agent still runs")
	}
	return slices.Concat(waits, others, runTexts(l.runs))
}

// settling reports whether the harness may still be about to wake an idle
// session, with the result of something that has just ended.
func (l look) settling(now time.Time) bool {
	recent := func(t time.Time, delay time.Duration) bool { return now.Sub(t) < delay }
	return slices.ContainsFunc(l.live, func(s status.Session) bool { return s.Since != nil && recent(*s.Since, idleDelay) }) ||
		len(l.live) > 0 && slices.ContainsFunc(l.Runs, func(r agentrun.RunStatus) bool { return !r.Active() && recent(r.At, runDelay) })
}

// interrupted describes what's cut off when the sessions in l.live are stopped:
// turns and the agents' work. atLimit means that they had time before.
func (l look) interrupted(atLimit bool) (turns, work []string) {
	for _, s := range l.live {
		if !busy(s) {
			continue
		}
		text := "stopped in a turn"
		if s.Activity == session.Permission {
			text = "stopped at a permission prompt"
		}
		if who := l.whose(s); who != "the coordinator" {
			text = who + " " + text
		}
		if atLimit {
			text += " at the time limit"
		}
		turns = append(turns, text)
	}
	agents, others := l.subagents()
	others = append(others, l.commands()...)
	if l.Coordinator != nil && !slices.ContainsFunc(l.live, l.coordinates) {
		return turns, others // the coordinator goes on, and so do its agents
	}
	steps := list(l.ActiveSteps())
	switch {
	case agents.Subagents > 0:
		n := status.Plural(agents.Subagents, "subagent")
		if steps != "" {
			n = steps + " (" + n + ")"
		}
		work = append(work, n)
	case agents.Unknown:
		work = append(work, steps+" (mh can't tell whether an agent still ran)")
	case l.coordinatorInTurn() && steps != "":
		work = append(work, steps)
	}
	work = append(work, others...)
	for _, r := range l.runs {
		if bySubagent(r) { // agentrun.Stop reports the others
			work = append(work, runText(r))
		}
	}
	return turns, work
}

// left describes what still runs.
func (l look) left() string {
	var left []string
	for _, s := range l.live {
		state := map[string]string{session.Working: "in a turn", session.Permission: "at a permission prompt"}[s.Activity]
		if state == "" {
			state = "idle"
		}
		left = append(left, l.whose(s)+" ("+state+")")
	}
	agents, others := l.subagents()
	if agents.Subagents > 0 {
		left = append(left, status.Plural(agents.Subagents, "subagent"))
	}
	left = slices.Concat(left, others, l.commands(), runTexts(l.runs))
	if l.err != nil {
		left = append(left, fmt.Sprintf("mh can't tell what else (%v)", l.err))
	}
	return "still running: " + strings.Join(left, ", ")
}

// place is where the task stands: its phase, and what comes next.
func (l look) place() string {
	var parts []string
	if p := l.FrontMatter.Phase; p != "" {
		parts = append(parts, p)
	}
	if n := l.FrontMatter.Next; n != "" {
		parts = append(parts, "next: "+n)
	}
	return strings.Join(parts, "; ")
}

func runTexts(runs []agentrun.RunStatus) []string {
	var out []string
	for _, r := range runs {
		out = append(out, runText(r))
	}
	return out
}
