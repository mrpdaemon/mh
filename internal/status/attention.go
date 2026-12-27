package status

import (
	"fmt"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/frontmatter"
	"github.com/mrpdaemon/mh/internal/session"
)

// Attention states.
const (
	ReadyToArchive  = "ready-to-archive"
	Unstructured    = "unstructured"
	NeedsYou        = "needs-you"
	Working         = "working"
	WaitingOnAgents = "waiting-on-agents"
	Idle            = "idle"
	Unknown         = "unknown" // mh can't tell whether a coordinator runs
	Stopped         = "stopped"
)

// Attention says what the task is doing, and whether it needs the user.
type Attention struct {
	State   string     `json:"state"`
	Summary string     `json:"summary"`
	Since   *time.Time `json:"since"`
}

type inputs struct {
	ready       bool
	blockers    []string // why a task in phase done isn't ready
	unmanaged   bool
	unreported  string // see the function
	front       *FrontMatter
	coordinator *Coordinator    // live
	last        *session.Record // the last active coordinator, live or not
	runs        []agentrun.RunStatus
}

// attention applies the rules in order; the first match wins.
func attention(in inputs) Attention {
	c, waiting := in.coordinator, in.front.Waiting
	steps := activeSteps(in.front.Steps, " ")
	blocked := notReady(in.blockers)
	switch {
	case in.ready:
		return Attention{State: ReadyToArchive}
	case in.unmanaged || in.front.State == frontmatter.Missing:
		return Attention{State: Unstructured}
	case c != nil && c.Activity == session.Permission:
		return Attention{NeedsYou, promptSummary(c.Prompt), c.Since}
	case waiting != nil && (c == nil || c.Activity != session.Working):
		return Attention{NeedsYou, waiting.Kind + ": " + waiting.Summary, in.inactiveSince()}
	case c != nil && c.Activity == session.Working:
		return Attention{Working, join(steps), c.Since}
	case c != nil:
		running := runsIn(in.runs, agentrun.RunStatus.Active)
		agents := len(running) > 0
		if c.Subagents == nil {
			agents = agents || len(steps) > 0
		} else if n := *c.Subagents; n > 0 {
			agents = true
			running = append(running, plural(n, "subagent"))
		}
		if agents {
			return Attention{WaitingOnAgents, join(steps, running), c.Since}
		}
		if len(steps) > 0 {
			leftover := strings.Join(activeSteps(in.front.Steps, " is "), " and ") + ", but no agent is running"
			return Attention{Idle, join(blocked, []string{leftover}), c.Since}
		}
		if len(blocked) > 0 {
			return Attention{Idle, join(blocked), c.Since}
		}
		return Attention{Idle, in.front.Next, c.Since}
	case in.unreported != "":
		return Attention{State: Unknown, Summary: in.unreported}
	}
	var never []string
	if in.last == nil {
		never = []string{"never started"}
	}
	return Attention{Stopped, join(blocked, steps, never, runsIn(in.runs, interrupted)), in.inactiveSince()}
}

// inactiveSince is when the coordinator last went idle or ended, or nil when
// mh can't know.
func (in *inputs) inactiveSince() *time.Time {
	switch {
	case in.coordinator != nil:
		return in.coordinator.Since
	case in.unreported != "" || in.last == nil:
		return nil
	}
	return known(in.last.Ended)
}

// notReady sums up the blockers, or returns nil without any.
func notReady(blockers []string) []string {
	if len(blockers) == 0 {
		return nil
	}
	s := "not ready to archive: " + blockers[0]
	if n := len(blockers) - 1; n > 0 {
		s += fmt.Sprintf(" (and %d more)", n)
	}
	return []string{s}
}

func promptSummary(p *Prompt) string {
	switch {
	case p == nil:
		return "permission prompt"
	case p.Agent == "":
		return "permission prompt: " + p.Tool
	}
	return fmt.Sprintf("permission prompt: %s (%s subagent)", p.Tool, p.Agent)
}

// activeSteps describes the steps being worked on, as in "step 2 in review".
func activeSteps(steps []frontmatter.Step, verb string) []string {
	var out []string
	for _, s := range steps {
		if s.Active() {
			out = append(out, fmt.Sprintf("step %d%s%s", s.ID, verb, strings.ReplaceAll(s.Status, "-", " ")))
		}
	}
	return out
}

func interrupted(r agentrun.RunStatus) bool { return r.State == agentrun.StateInterrupted }

// runsIn describes the runs that match, as in "notes/review.md running".
func runsIn(runs []agentrun.RunStatus, match func(agentrun.RunStatus) bool) []string {
	var out []string
	for _, r := range runs {
		if match(r) {
			out = append(out, r.Out+" "+r.Activity())
		}
	}
	return out
}

func join(parts ...[]string) string {
	var all []string
	for _, p := range parts {
		all = append(all, p...)
	}
	return strings.Join(all, ", ")
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
