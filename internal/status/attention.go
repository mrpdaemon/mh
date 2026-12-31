package status

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/frontmatter"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// Attention states.
const (
	ReadyToArchive  = "ready-to-archive"
	Unstructured    = "unstructured"
	NeedsYou        = "needs-you"
	Working         = "working"
	WaitingOnAgents = "waiting-on-agents"
	InReview        = "in-review"
	OutOfUsage      = "out-of-usage"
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
	typ         *tasktype.Type // nil if mh doesn't know it
	ready       bool
	blockers    []string // why a task in the done phase isn't ready
	unmanaged   bool
	unreported  string // see the function
	front       *FrontMatter
	coordinator *Coordinator         // live
	last        *session.Record      // the last active coordinator, live or not
	runs        []agentrun.RunStatus // newest first
	prs         []github.PR          // as in Status
	prChanged   map[prID]time.Time   // when a change of a PR was last logged
	now         time.Time
}

// attention applies the rules in order; the first match wins.
func attention(in inputs) Attention {
	c, waiting := in.coordinator, in.front.Waiting
	steps := activeSteps(in.front.Steps, " ")
	blocked := notReady(in.blockers)
	limits := outOfUsage(in.runs, in.now)
	pr, hasPR := in.prAttention()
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
		agents := agentsOf(c, in.runs, in.front.Steps)
		if n := agents.Subagents; n > 0 {
			noun := "subagent"
			if slices.ContainsFunc(in.runs, activeSubagent) {
				noun = "other subagent"
			}
			running = append(running, Plural(n, noun))
		}
		if agents.Any() {
			return Attention{WaitingOnAgents, join(steps, running), c.Since}
		}
		if hasPR {
			return pr
		}
		if limits != "" {
			return Attention{State: OutOfUsage, Summary: limits}
		}
		if len(steps) > 0 {
			leftover := strings.Join(activeSteps(in.front.Steps, " is "), " and ") + ", but no agent is running"
			return Attention{Idle, join(blocked, []string{leftover}), c.Since}
		}
		if len(blocked) > 0 {
			return Attention{Idle, join(blocked), c.Since}
		}
		return Attention{Idle, in.front.Next, c.Since}
	case hasPR:
		return pr
	case in.unreported != "":
		return Attention{State: Unknown, Summary: in.unreported}
	case limits != "":
		return Attention{State: OutOfUsage, Summary: limits}
	}
	var never []string
	if in.last == nil {
		never = []string{"never started"}
	}
	return Attention{Stopped, join(blocked, steps, never, runsIn(in.runs, interrupted)), in.inactiveSince()}
}

// prAttention applies the rules for open PRs in order (design M3 §5.4); the first
// match wins. It returns false if none applies, as outside the type's phases for them.
func (in *inputs) prAttention() (Attention, bool) {
	if in.typ == nil || !slices.Contains(in.typ.PRPhases, in.front.Phase) {
		return Attention{}, false
	}
	var open, lowest []github.PR
	for _, pr := range in.prs {
		if pr.State == github.Open {
			open = append(open, pr)
		}
	}
	if len(open) == 0 {
		return Attention{}, false
	}
	for _, pr := range open {
		if !slices.ContainsFunc(open, func(other github.PR) bool { return isBelow(other, pr) }) {
			lowest = append(lowest, pr)
		}
	}
	result := func(state string, pr github.PR, text string) (Attention, bool) {
		name := fmt.Sprintf("PR #%d", pr.Number)
		if slices.ContainsFunc(in.prs, func(other github.PR) bool { return other.Repo != pr.Repo }) {
			name = pr.Repo + " " + name
		}
		return Attention{state, name + text, known(in.prChanged[prID{pr.Repo, pr.Number}])}, true
	}

	for _, pr := range open {
		if problems := prProblems(pr); len(problems) > 0 {
			return result(NeedsYou, pr, ": "+join(problems))
		}
	}
	checked := func(pr github.PR) bool { return pr.Checks == github.ChecksNone || pr.Checks == github.ChecksPassing }
	for _, pr := range lowest {
		if !pr.Draft && checked(pr) && (pr.Review == github.Approved || pr.Review == github.ReviewNone) {
			return result(NeedsYou, pr, " can be merged")
		}
	}
	for _, pr := range open {
		if pr.Draft && checked(pr) {
			return result(NeedsYou, pr, " is a draft; mark it ready?")
		}
	}
	first, text := open[0], ""
	if len(lowest) > 0 { // two PRs can have each other's branch as their base
		first = lowest[0]
	}
	if waits := prWaits(first); len(waits) > 0 {
		text = ": " + join(waits)
	}
	return result(InReview, first, text)
}

// isBelow reports whether a PR is below another in a stack, or for one without a
// stack on GitHub, whether the other's base is its branch.
func isBelow(pr, other github.PR) bool {
	switch {
	case pr.Repo != other.Repo:
		return false
	case other.Stack == nil:
		return pr.Branch == other.Base
	}
	return pr.Stack != nil && pr.Stack.Number == other.Stack.Number && pr.Stack.Position < other.Stack.Position
}

func prProblems(pr github.PR) (problems []string) {
	if pr.Checks == github.ChecksFailing {
		problems = append(problems, "checks failing")
	}
	if pr.Review == github.ChangesRequested {
		problems = append(problems, "changes requested")
	}
	if pr.Conflicts {
		problems = append(problems, "conflicts")
	}
	if text := NewReviews(pr); text != "" {
		problems = append(problems, text)
	}
	return problems
}

// NewReviews describes the reviews and comments of a PR that wait for the user, as in
// "review by octocat, 3 comments". It returns "" if there are none.
func NewReviews(pr github.PR) string {
	var authors []string
	reviewed, comments := false, 0
	for _, r := range pr.NewReviews {
		if !slices.Contains(authors, r.Author) {
			authors = append(authors, r.Author)
		}
		if r.Kind == github.KindReview {
			reviewed = true
			comments += r.Comments
		} else {
			comments++
		}
	}
	if len(authors) == 0 {
		return ""
	}
	by := " by " + nameList(authors)
	switch {
	case !reviewed && comments == 1:
		return "comment" + by
	case !reviewed:
		return Plural(comments, "comment") + by
	case len(authors) == 1:
		by = "review" + by
	default:
		by = "reviews" + by
	}
	if comments == 0 {
		return by
	}
	return by + ", " + Plural(comments, "comment")
}

// nameList names the first two, as in "octocat, copilot and 2 others".
func nameList(names []string) string {
	switch n := len(names); n {
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	default:
		return names[0] + ", " + names[1] + " and " + Plural(n-2, "other")
	}
}

func prWaits(pr github.PR) (waits []string) {
	switch {
	case pr.Draft:
		waits = append(waits, "draft")
	case pr.Review == github.ReviewRequired:
		waits = append(waits, "waiting for review")
	}
	if pr.Checks == github.ChecksPending {
		waits = append(waits, "checks pending")
	}
	if pr.OpenThreads > 0 {
		waits = append(waits, Plural(pr.OpenThreads, "open thread"))
	}
	return waits
}

// Agents are the agents that a coordinator waits for when it's idle.
type Agents struct {
	Runs      []agentrun.RunStatus // active, reviews by subagents too
	Subagents int                  // besides those reviews
	// Unknown means that mh can't tell how many subagents run, and that a step is in progress.
	Unknown bool
}

// Any reports whether there are agents, or may be.
func (a Agents) Any() bool { return len(a.Runs) > 0 || a.Subagents > 0 || a.Unknown }

// Agents returns the task's agents. During a turn of the coordinator, the
// subagents are those from the end of its last one.
func (s *Status) Agents() Agents { return agentsOf(s.Coordinator, s.Runs, s.FrontMatter.Steps) }

// ActiveSteps describes the steps being worked on, as in "step 2 in review".
func (s *Status) ActiveSteps() []string { return activeSteps(s.FrontMatter.Steps, " ") }

// agentsOf is Agents. c is nil without a live coordinator.
func agentsOf(c *Coordinator, runs []agentrun.RunStatus, steps []frontmatter.Step) (a Agents) {
	reviews := 0
	for _, r := range runs {
		if r.Active() {
			a.Runs = append(a.Runs, r)
		}
		if activeSubagent(r) {
			reviews++
		}
	}
	switch {
	case c == nil:
	case c.Subagents == nil:
		a.Unknown = slices.ContainsFunc(steps, frontmatter.Step.Active)
	default:
		a.Subagents = max(*c.Subagents-reviews, 0)
	}
	return a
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

// outOfUsage lists the harnesses that are out of usage, as in "agy until 23:09",
// the first to reset first, or returns "". The newest limit of a harness counts.
func outOfUsage(runs []agentrun.RunStatus, now time.Time) string {
	limits := map[string]events.Limit{}
	for _, r := range runs {
		if r.Limit == nil || !r.LimitEnds.IsZero() && !r.LimitEnds.After(now) {
			continue
		}
		if _, listed := limits[r.Harness]; !listed {
			limits[r.Harness] = events.Limit{Reset: r.LimitEnds} // a newer limit can have given an earlier reset
		}
	}
	out := slices.SortedFunc(maps.Keys(limits), func(a, b string) int {
		ra, rb := limits[a].Reset, limits[b].Reset
		switch {
		case ra.IsZero() && !rb.IsZero():
			return 1
		case rb.IsZero() && !ra.IsZero():
			return -1
		}
		return cmp.Or(ra.Compare(rb), strings.Compare(a, b))
	})
	for i, harness := range out {
		out[i] = strings.TrimSpace(harness + " " + agentrun.UntilReset(limits[harness], now))
	}
	return join(out)
}

func activeSubagent(r agentrun.RunStatus) bool {
	return r.Active() && r.RunAs == config.RunSubagent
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

// Plural is a count with its noun, as in "2 subagents".
func Plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
