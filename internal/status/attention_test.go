package status

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/frontmatter"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
)

func TestAttention(t *testing.T) {
	since := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	ended := since.Add(-time.Hour)

	front := func(steps ...frontmatter.Step) *FrontMatter {
		return &FrontMatter{State: frontmatter.OK, FrontMatter: frontmatter.FrontMatter{
			Phase: "implementing", Steps: steps, Next: "start step 3"}}
	}
	step := func(id int, status string) frontmatter.Step { return frontmatter.Step{ID: id, Status: status} }
	done, todo := step(1, frontmatter.StatusDone), step(4, frontmatter.StatusTodo)
	active := front(done, step(2, frontmatter.StatusInReview), step(3, frontmatter.StatusImplementing), todo)
	inactive := front(done, todo)
	none := &FrontMatter{State: frontmatter.None}
	missing := &FrontMatter{State: frontmatter.Missing}
	waiting := func(fm *FrontMatter) *FrontMatter {
		w := *fm
		w.Waiting = &frontmatter.Waiting{Kind: "decision", Summary: "retry policy"}
		return &w
	}
	stale := waiting(active)
	stale.State, stale.Stale = frontmatter.Invalid, true

	coord := func(activity string) *Coordinator { return &Coordinator{Activity: activity, Since: &since} }
	withSubagents := func(n int) *Coordinator {
		c := coord(session.Idle)
		c.Subagents = &n
		return c
	}
	withPrompt := func(p Prompt) *Coordinator {
		c := coord(session.Permission)
		c.Prompt = &p
		return c
	}
	last := &session.Record{Role: session.RoleCoordinator, Ended: ended}
	runs := []agentrun.RunStatus{
		{Out: "notes/a.md", State: agentrun.StateRunning},
		{Out: "notes/b.md", State: agentrun.StateInterrupted},
		{Out: "notes/c.md", State: agentrun.StateFinished},
		{Out: "notes/d.md", State: agentrun.StateFailed},
	}
	reviews := []agentrun.RunStatus{{Out: "notes/r.md", RunAs: "subagent", State: agentrun.StateRunning}, {Out: "notes/s.md", RunAs: "subagent", State: agentrun.StateFinished}}
	waits := []agentrun.RunStatus{{Out: "notes/e.md", State: agentrun.StateWaiting, Service: "llama"}}
	blockers := []string{"app: uncommitted changes", "app-2: uncommitted changes", "app-3: uncommitted changes"}
	const (
		one   = "not ready to archive: app: uncommitted changes"
		three = one + " (and 2 more)"
	)
	now := time.Date(2026, 12, 20, 22, 32, 0, 0, time.Local)
	limited := []agentrun.RunStatus{{Out: "notes/f.md", Harness: "agy", State: agentrun.StateFailed,
		Limit: &events.Limit{}, LimitEnds: now.Add(36*time.Minute + 46*time.Second), At: now.Add(-time.Minute)}}
	const agy = "agy until 23:09"
	const other = "other doesn't report its sessions to mh"

	for _, tc := range []struct {
		name           string
		in             inputs
		state, summary string
		since          *time.Time
	}{
		// 1
		{"ready", inputs{ready: true, front: inactive, last: last}, ReadyToArchive, "", nil},
		{"ready beats all", inputs{ready: true, unmanaged: true, unreported: other, front: waiting(missing), coordinator: coord(session.Permission), runs: runs},
			ReadyToArchive, "", nil},
		// 2
		{"unmanaged", inputs{unmanaged: true, front: none}, Unstructured, "", nil},
		{"unmanaged with front matter", inputs{unmanaged: true, front: waiting(active)}, Unstructured, "", nil},
		{"no front matter", inputs{front: missing}, Unstructured, "", nil},
		{"no front matter beats a prompt", inputs{front: missing, coordinator: coord(session.Permission)}, Unstructured, "", nil},
		// 3
		{"prompt", inputs{front: active, coordinator: coord(session.Permission)}, NeedsYou, "permission prompt", &since},
		{"the coordinator's prompt", inputs{front: active, coordinator: withPrompt(Prompt{Tool: "Bash"})},
			NeedsYou, "permission prompt: Bash", &since},
		{"a subagent's prompt", inputs{front: active, coordinator: withPrompt(Prompt{Tool: "Bash", Agent: "builder"})},
			NeedsYou, "permission prompt: Bash (builder subagent)", &since},
		{"prompt beats waiting", inputs{front: waiting(active), coordinator: coord(session.Permission)}, NeedsYou, "permission prompt", &since},
		// 4
		{"waiting, idle", inputs{front: waiting(inactive), coordinator: coord(session.Idle), last: last}, NeedsYou, "decision: retry policy", &since},
		{"waiting beats agents", inputs{front: waiting(active), coordinator: withSubagents(1), runs: runs}, NeedsYou, "decision: retry policy", &since},
		{"waiting, stopped", inputs{front: waiting(active), last: last}, NeedsYou, "decision: retry policy", &ended},
		{"waiting, never started", inputs{front: waiting(active)}, NeedsYou, "decision: retry policy", nil},
		{"waiting, unknown harness", inputs{front: waiting(active), unreported: other, last: last}, NeedsYou, "decision: retry policy", nil},
		{"waiting, stale", inputs{front: stale, coordinator: coord(session.Idle)}, NeedsYou, "decision: retry policy", &since},
		// 5
		{"working", inputs{front: active, coordinator: coord(session.Working)}, Working, "step 2 in review, step 3 implementing", &since},
		{"working beats waiting and agents", inputs{front: waiting(inactive), coordinator: coord(session.Working), runs: runs}, Working, "", &since},
		{"working before progress.md", inputs{front: none, coordinator: coord(session.Working)}, Working, "", &since},
		{"working without reports", inputs{front: inactive, unreported: other, coordinator: coord(session.Working)}, Working, "", &since},
		// 6
		{"subagent", inputs{front: inactive, coordinator: withSubagents(1)}, WaitingOnAgents, "1 subagent", &since},
		{"run", inputs{front: inactive, coordinator: withSubagents(0), runs: runs}, WaitingOnAgents, "notes/a.md running", &since},
		{"run, subagents unknown", inputs{front: inactive, coordinator: coord(session.Idle), runs: runs}, WaitingOnAgents, "notes/a.md running", &since},
		{"waiting run", inputs{front: inactive, coordinator: withSubagents(0), runs: waits}, WaitingOnAgents, "notes/e.md waiting for llama", &since},
		{"waiting and running", inputs{front: inactive, coordinator: withSubagents(0), runs: append(waits, runs...)},
			WaitingOnAgents, "notes/e.md waiting for llama, notes/a.md running", &since},
		{"steps, run and subagents", inputs{front: active, coordinator: withSubagents(2), runs: runs},
			WaitingOnAgents, "step 2 in review, step 3 implementing, notes/a.md running, 2 subagents", &since},
		{"a review by a subagent", inputs{front: inactive, coordinator: withSubagents(1), runs: reviews}, WaitingOnAgents, "notes/r.md running", &since},
		{"a review by a subagent, count unknown", inputs{front: inactive, coordinator: coord(session.Idle), runs: reviews}, WaitingOnAgents, "notes/r.md running", &since},
		{"a review by a subagent and others", inputs{front: inactive, coordinator: withSubagents(3), runs: append(reviews, runs...)},
			WaitingOnAgents, "notes/r.md running, notes/a.md running, 2 other subagents", &since},
		{"steps, subagents unknown", inputs{front: active, coordinator: coord(session.Idle)},
			WaitingOnAgents, "step 2 in review, step 3 implementing", &since},
		// 7
		{"idle", inputs{front: inactive, coordinator: withSubagents(0), runs: runs[1:]}, Idle, "start step 3", &since},
		{"idle, subagents unknown", inputs{front: inactive, coordinator: coord(session.Idle)}, Idle, "start step 3", &since},
		{"idle before progress.md", inputs{front: none, coordinator: coord(session.Idle)}, Idle, "", &since},
		{"idle without reports", inputs{front: inactive, unreported: other, coordinator: coord(session.Idle)}, Idle, "start step 3", &since},
		{"leftover step", inputs{front: front(step(2, frontmatter.StatusFixing)), coordinator: withSubagents(0)},
			Idle, "step 2 is fixing, but no agent is running", &since},
		{"leftover steps", inputs{front: active, coordinator: withSubagents(0)},
			Idle, "step 2 is in review and step 3 is implementing, but no agent is running", &since},
		// 8
		{"unknown", inputs{front: active, unreported: other, last: last, runs: runs}, Unknown, other, nil},
		// 9
		{"stopped", inputs{front: active, last: last, runs: runs}, Stopped, "step 2 in review, step 3 implementing, notes/b.md interrupted", &ended},
		{"never started", inputs{front: none}, Stopped, "never started", nil},
		// A done task that isn't ready
		{"not ready, idle", inputs{blockers: blockers[:1], front: inactive, coordinator: withSubagents(0)}, Idle, one, &since},
		{"not ready, idle, several", inputs{blockers: blockers, front: inactive, coordinator: withSubagents(0)}, Idle, three, &since},
		{"not ready, leftover step", inputs{blockers: blockers, front: front(step(2, frontmatter.StatusFixing)), coordinator: withSubagents(0)},
			Idle, three + ", step 2 is fixing, but no agent is running", &since},
		{"not ready, stopped", inputs{blockers: blockers[:1], front: inactive, last: last}, Stopped, one, &ended},
		{"not ready, stopped with a step and a run", inputs{blockers: blockers, front: active, last: last, runs: runs},
			Stopped, three + ", step 2 in review, step 3 implementing, notes/b.md interrupted", &ended},
		{"not ready, working", inputs{blockers: blockers, front: inactive, coordinator: coord(session.Working)}, Working, "", &since},
		{"not ready, agents", inputs{blockers: blockers, front: inactive, coordinator: withSubagents(1)}, WaitingOnAgents, "1 subagent", &since},
		{"not ready, waiting", inputs{blockers: blockers, front: waiting(inactive), last: last}, NeedsYou, "decision: retry policy", &ended},
		{"not ready, unknown", inputs{blockers: blockers, front: inactive, unreported: other}, Unknown, other, nil},
		// Out of usage
		{"limit, idle", inputs{front: inactive, coordinator: withSubagents(0), runs: limited}, OutOfUsage, agy, nil},
		{"limit, leftover step", inputs{front: active, coordinator: withSubagents(0), runs: limited}, OutOfUsage, agy, nil},
		{"limit, not ready, idle", inputs{blockers: blockers, front: inactive, coordinator: withSubagents(0), runs: limited}, OutOfUsage, agy, nil},
		{"limit, stopped", inputs{front: active, last: last, runs: limited}, OutOfUsage, agy, nil},
		{"limit, not ready, stopped", inputs{blockers: blockers, front: inactive, last: last, runs: limited}, OutOfUsage, agy, nil},
		{"limit, ready", inputs{ready: true, front: inactive, last: last, runs: limited}, ReadyToArchive, "", nil},
		{"limit, no front matter", inputs{front: missing, runs: limited}, Unstructured, "", nil},
		{"limit, prompt", inputs{front: inactive, coordinator: coord(session.Permission), runs: limited}, NeedsYou, "permission prompt", &since},
		{"limit, waiting", inputs{front: waiting(inactive), coordinator: withSubagents(0), runs: limited}, NeedsYou, "decision: retry policy", &since},
		{"limit, waiting, stopped", inputs{front: waiting(inactive), last: last, runs: limited}, NeedsYou, "decision: retry policy", &ended},
		{"limit, working", inputs{front: inactive, coordinator: coord(session.Working), runs: limited}, Working, "", &since},
		{"limit, subagent", inputs{front: inactive, coordinator: withSubagents(1), runs: limited}, WaitingOnAgents, "1 subagent", &since},
		{"limit, run", inputs{front: inactive, coordinator: withSubagents(0), runs: append(limited, runs...)}, WaitingOnAgents, "notes/a.md running", &since},
		{"limit, unknown", inputs{front: inactive, unreported: other, last: last, runs: limited}, Unknown, other, nil},
		{"end not recorded", inputs{front: inactive, last: &session.Record{}}, Stopped, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.in.now = now
			got := attention(tc.in)
			if got.State != tc.state || got.Summary != tc.summary {
				t.Errorf("got %s %q, want %s %q", got.State, got.Summary, tc.state, tc.summary)
			}
			if (got.Since == nil) != (tc.since == nil) || got.Since != nil && !got.Since.Equal(*tc.since) {
				t.Errorf("since %v, want %v", got.Since, tc.since)
			}
		})
	}
}

func TestPRAttention(t *testing.T) {
	type change func(*github.PR)
	pr := func(number int, changes ...change) github.PR {
		p := github.PR{Repo: "app", Number: number, Branch: "b" + strconv.Itoa(number), Base: "main",
			State: github.Open, Review: github.ReviewNone, Checks: github.ChecksNone}
		for _, c := range changes {
			c(&p)
		}
		return p
	}
	state := func(v string) change { return func(p *github.PR) { p.State = v } }
	review := func(v string) change { return func(p *github.PR) { p.Review = v } }
	checks := func(v string) change { return func(p *github.PR) { p.Checks = v } }
	base := func(v string) change { return func(p *github.PR) { p.Base = v } }
	inRepo := func(v string) change { return func(p *github.PR) { p.Repo = v } }
	threads := func(n int) change { return func(p *github.PR) { p.OpenThreads = n } }
	stack := func(number, position int) change {
		return func(p *github.PR) { p.Stack = &github.Stack{Number: number, Position: position, Size: 3} }
	}
	draft := func(p *github.PR) { p.Draft = true }
	conflicts := func(p *github.PR) { p.Conflicts = true }
	approved, required, changesRequested := review(github.Approved), review(github.ReviewRequired), review(github.ChangesRequested)
	passing, pending, failing := checks(github.ChecksPassing), checks(github.ChecksPending), checks(github.ChecksFailing)
	merged, closed := state(github.Merged), state(github.Closed)
	by := func(author string, comments int) github.Remark {
		return github.Remark{Kind: github.KindReview, Author: author, State: github.Commented, Comments: comments}
	}
	comment := func(author string) github.Remark { return github.Remark{Kind: github.KindComment, Author: author} }
	reviewed := func(remarks ...github.Remark) change { return func(p *github.PR) { p.NewReviews = remarks } }

	for _, tc := range []struct {
		name           string
		prs            []github.PR
		state, summary string // "" if no rule applies
	}{
		{"none", nil, "", ""},
		{"merged and closed", []github.PR{pr(1, merged, failing), pr(2, closed, conflicts)}, "", ""},
		// Problems
		{"checks failing", []github.PR{pr(12, approved, failing)}, NeedsYou, "PR #12: checks failing"},
		{"changes requested", []github.PR{pr(12, changesRequested, passing)}, NeedsYou, "PR #12: changes requested"},
		{"conflicts", []github.PR{pr(12, approved, passing, conflicts)}, NeedsYou, "PR #12: conflicts"},
		{"all three", []github.PR{pr(12, failing, changesRequested, conflicts)}, NeedsYou, "PR #12: checks failing, changes requested, conflicts"},
		{"a draft with a problem", []github.PR{pr(12, draft, failing)}, NeedsYou, "PR #12: checks failing"},
		{"a problem beats one that can be merged", []github.PR{pr(1, approved), pr(2, conflicts)}, NeedsYou, "PR #2: conflicts"},
		{"a problem higher in the stack", []github.PR{pr(1, stack(9, 1), approved), pr(2, stack(9, 2), failing)}, NeedsYou, "PR #2: checks failing"},
		// New reviews
		{"a review", []github.PR{pr(12, required, passing, reviewed(by("octocat", 3)))}, NeedsYou, "PR #12: review by octocat, 3 comments"},
		{"a review with one comment", []github.PR{pr(12, required, reviewed(by("octocat", 1)))}, NeedsYou, "PR #12: review by octocat, 1 comment"},
		{"only a summary", []github.PR{pr(12, required, reviewed(by("octocat", 0)))}, NeedsYou, "PR #12: review by octocat"},
		{"two replies", []github.PR{pr(12, required, reviewed(by("octocat", 1), by("octocat", 1)))}, NeedsYou, "PR #12: review by octocat, 2 comments"},
		{"reviews by two", []github.PR{pr(12, required, reviewed(by("octocat", 2), by("copilot", 2), by("octocat", 1)))}, NeedsYou, "PR #12: reviews by octocat and copilot, 5 comments"},
		{"summaries by two", []github.PR{pr(12, required, reviewed(by("octocat", 0), by("copilot", 0)))}, NeedsYou, "PR #12: reviews by octocat and copilot"},
		{"reviews by three", []github.PR{pr(12, required, reviewed(by("octocat", 1), by("copilot", 1), by("hubot", 1)))}, NeedsYou, "PR #12: reviews by octocat, copilot and 1 other, 3 comments"},
		{"reviews by four", []github.PR{pr(12, required, reviewed(by("octocat", 3), by("copilot", 4), by("hubot", 1), by("ghost", 1)))}, NeedsYou, "PR #12: reviews by octocat, copilot and 2 others, 9 comments"},
		{"a comment", []github.PR{pr(12, required, reviewed(comment("octocat")))}, NeedsYou, "PR #12: comment by octocat"},
		{"comments by one", []github.PR{pr(12, required, reviewed(comment("octocat"), comment("octocat")))}, NeedsYou, "PR #12: 2 comments by octocat"},
		{"comments by two", []github.PR{pr(12, required, reviewed(comment("octocat"), comment("hubot")))}, NeedsYou, "PR #12: 2 comments by octocat and hubot"},
		{"a comment and a review", []github.PR{pr(12, required, reviewed(comment("hubot"), by("octocat", 3)))}, NeedsYou, "PR #12: reviews by hubot and octocat, 4 comments"},
		{"checks failing and a review", []github.PR{pr(12, failing, reviewed(by("octocat", 3)))}, NeedsYou, "PR #12: checks failing, review by octocat, 3 comments"},
		{"all four", []github.PR{pr(12, failing, changesRequested, conflicts, reviewed(by("octocat", 0)))}, NeedsYou, "PR #12: checks failing, changes requested, conflicts, review by octocat"},
		{"a review beats that it can be merged", []github.PR{pr(12, approved, passing, reviewed(comment("octocat")))}, NeedsYou, "PR #12: comment by octocat"},
		{"a review beats another that can be merged", []github.PR{pr(1, approved), pr(2, required, reviewed(by("octocat", 1)))}, NeedsYou, "PR #2: review by octocat, 1 comment"},
		{"a review of a draft", []github.PR{pr(12, draft, passing, reviewed(by("octocat", 1)))}, NeedsYou, "PR #12: review by octocat, 1 comment"},
		{"a review higher in the stack", []github.PR{pr(1, stack(9, 1), approved), pr(2, stack(9, 2), reviewed(by("octocat", 1)))}, NeedsYou, "PR #2: review by octocat, 1 comment"},
		{"a review in another repo", []github.PR{pr(1, required), pr(2, inRepo("lib"), reviewed(by("octocat", 1)))}, NeedsYou, "lib PR #2: review by octocat, 1 comment"},
		// Can be merged
		{"approved", []github.PR{pr(12, approved, passing)}, NeedsYou, "PR #12 can be merged"},
		{"approved, no checks", []github.PR{pr(12, approved)}, NeedsYou, "PR #12 can be merged"},
		{"no review needed", []github.PR{pr(12, passing)}, NeedsYou, "PR #12 can be merged"},
		{"threads don't matter", []github.PR{pr(12, approved, threads(3))}, NeedsYou, "PR #12 can be merged"},
		{"one that can be merged beats a draft", []github.PR{pr(1, draft), pr(2)}, NeedsYou, "PR #2 can be merged"},
		// Drafts
		{"draft", []github.PR{pr(12, draft, passing)}, NeedsYou, "PR #12 is a draft; mark it ready?"},
		{"draft, no checks, review required", []github.PR{pr(12, draft, required)}, NeedsYou, "PR #12 is a draft; mark it ready?"},
		{"a draft beats one in review", []github.PR{pr(1, required), pr(2, draft)}, NeedsYou, "PR #2 is a draft; mark it ready?"},
		{"a draft higher in the stack", []github.PR{pr(1, stack(9, 1), required), pr(2, stack(9, 2), draft)}, NeedsYou, "PR #2 is a draft; mark it ready?"},
		// In review
		{"review required", []github.PR{pr(12, required, passing)}, InReview, "PR #12: waiting for review"},
		{"one thread", []github.PR{pr(12, required, threads(1))}, InReview, "PR #12: waiting for review, 1 open thread"},
		{"threads", []github.PR{pr(12, required, threads(3))}, InReview, "PR #12: waiting for review, 3 open threads"},
		{"approved, checks pending", []github.PR{pr(12, approved, pending)}, InReview, "PR #12: checks pending"},
		{"review and checks", []github.PR{pr(12, required, pending)}, InReview, "PR #12: waiting for review, checks pending"},
		{"draft, checks pending", []github.PR{pr(12, draft, required, pending)}, InReview, "PR #12: draft, checks pending"},
		// Stacks
		{"only the lowest can be merged", []github.PR{pr(2, stack(9, 1), approved), pr(1, stack(9, 2), approved)}, NeedsYou, "PR #2 can be merged"},
		{"the lowest can't be merged", []github.PR{pr(2, stack(9, 1), required), pr(1, stack(9, 2), approved)}, InReview, "PR #2: waiting for review"},
		{"the lowest is a draft", []github.PR{pr(2, stack(9, 1), draft, pending), pr(1, stack(9, 2), approved)}, InReview, "PR #2: draft, checks pending"},
		{"the lowest is merged", []github.PR{pr(2, stack(9, 1), merged), pr(1, stack(9, 2), approved), pr(3, stack(9, 3), approved)}, NeedsYou, "PR #1 can be merged"},
		{"two stacks", []github.PR{pr(1, stack(8, 1), required), pr(2, stack(9, 2), approved)}, NeedsYou, "PR #2 can be merged"},
		{"a stack and one without", []github.PR{pr(3, approved), pr(1, stack(9, 1), required), pr(2, stack(9, 2), approved)}, NeedsYou, "PR #3 can be merged"},
		{"by base", []github.PR{pr(1, base("b2"), approved), pr(2, required)}, InReview, "PR #2: waiting for review"},
		{"by base, the lowest", []github.PR{pr(1, base("b2"), approved), pr(2, approved)}, NeedsYou, "PR #2 can be merged"},
		{"by base, the lowest is merged", []github.PR{pr(1, base("b2"), approved), pr(2, merged)}, NeedsYou, "PR #1 can be merged"},
		{"each other's base", []github.PR{pr(1, base("b2")), pr(2, base("b1"))}, InReview, "PR #1"},
		// Several repos
		{"another repo", []github.PR{pr(1, required), pr(2, inRepo("lib"), failing)}, NeedsYou, "lib PR #2: checks failing"},
		{"another repo's PR is merged", []github.PR{pr(1, required), pr(2, inRepo("lib"), merged)}, InReview, "app PR #1: waiting for review"},
		{"the same names in another repo", []github.PR{pr(1, stack(9, 1), required), pr(2, inRepo("lib"), stack(9, 2), approved)}, NeedsYou, "lib PR #2 can be merged"},
		{"the same branch in another repo", []github.PR{pr(1, required), pr(2, inRepo("lib"), base("b1"), approved)}, NeedsYou, "lib PR #2 can be merged"},
	} {
		for _, phase := range []string{"delivering", "rollout"} {
			in := inputs{typ: tasktype.Development, front: &FrontMatter{FrontMatter: frontmatter.FrontMatter{Phase: phase}}, prs: tc.prs}
			got, ok := in.prAttention()
			if ok != (tc.state != "") || got.State != tc.state || got.Summary != tc.summary {
				t.Errorf("%s, in %s: %v %s %q, want %s %q", tc.name, phase, ok, got.State, got.Summary, tc.state, tc.summary)
			}
		}
	}
}

func TestPRAttentionByType(t *testing.T) {
	other := tasktypetest.New()
	other.PRPhases = []string{"sort"}
	for name, tc := range map[string]struct {
		typ    *tasktype.Type
		phases []string
	}{
		"development":     {tasktype.Development, []string{"delivering", "rollout"}},
		"without phases":  {tasktypetest.New(), nil},
		"with its own":    {other, []string{"sort"}},
		"an unknown type": {nil, nil},
	} {
		for _, phase := range append(slices.Concat(tasktype.Development.Phases, other.Phases), "") {
			in := inputs{typ: tc.typ, front: &FrontMatter{FrontMatter: frontmatter.FrontMatter{Phase: phase}},
				prs: []github.PR{{Repo: "app", Number: 12, State: github.Open}}}
			if _, got := in.prAttention(); got != slices.Contains(tc.phases, phase) {
				t.Errorf("%s, in %q: %v", name, phase, got)
			}
		}
	}
}

// TestPRAttentionOrder places the PR rules among the others.
func TestPRAttentionOrder(t *testing.T) {
	now := time.Date(2026, 12, 20, 22, 32, 0, 0, time.UTC)
	since, changed := now.Add(-time.Hour), now.Add(-2*time.Hour)
	coord := func(activity string, subagents int) *Coordinator {
		return &Coordinator{Activity: activity, Since: &since, Subagents: &subagents}
	}
	idle := coord(session.Idle, 0)
	last := &session.Record{Role: session.RoleCoordinator, Ended: since}
	limited := []agentrun.RunStatus{{Harness: "agy", State: agentrun.StateFailed, Limit: &events.Limit{}}}
	running := []agentrun.RunStatus{{Out: "notes/a.md", State: agentrun.StateRunning}}
	const summary = "PR #12: waiting for review"

	for _, tc := range []struct {
		name    string
		in      inputs
		waiting bool
		state   string // in the phases of the PR rules
		without string // in any other phase
	}{
		{"ready", inputs{ready: true}, false, ReadyToArchive, ReadyToArchive},
		{"prompt", inputs{coordinator: coord(session.Permission, 0)}, false, NeedsYou, NeedsYou},
		{"waiting", inputs{coordinator: idle}, true, NeedsYou, NeedsYou},
		{"waiting, stopped", inputs{last: last}, true, NeedsYou, NeedsYou},
		{"working", inputs{coordinator: coord(session.Working, 0)}, false, Working, Working},
		{"subagent", inputs{coordinator: coord(session.Idle, 1)}, false, WaitingOnAgents, WaitingOnAgents},
		{"run", inputs{coordinator: idle, runs: running}, false, WaitingOnAgents, WaitingOnAgents},
		{"out of usage, idle", inputs{coordinator: idle, runs: limited}, false, InReview, OutOfUsage},
		{"out of usage, stopped", inputs{last: last, runs: limited}, false, InReview, OutOfUsage},
		{"idle", inputs{coordinator: idle}, false, InReview, Idle},
		{"unknown", inputs{unreported: "other doesn't report its sessions to mh"}, false, InReview, Unknown},
		{"stopped", inputs{last: last}, false, InReview, Stopped},
		{"never started", inputs{}, false, InReview, Stopped},
	} {
		for phase, want := range map[string]string{
			"delivering": tc.state, "rollout": tc.state,
			"design": tc.without, "implementing": tc.without, "done": tc.without, "": tc.without,
		} {
			in := tc.in
			in.typ, in.now, in.front = tasktype.Development, now, &FrontMatter{State: frontmatter.OK, FrontMatter: frontmatter.FrontMatter{Phase: phase}}
			if tc.waiting {
				in.front.Waiting = &frontmatter.Waiting{Kind: "decision", Summary: "retry policy"}
			}
			in.prs = []github.PR{{Repo: "app", Number: 12, State: github.Open, Review: github.ReviewRequired, Checks: github.ChecksNone}}
			in.prChanged = map[prID]time.Time{{"app", 12}: changed, {"lib", 12}: now}
			got := attention(in)
			if got.State != want {
				t.Errorf("%s, phase %q: got %s %q, want %s", tc.name, phase, got.State, got.Summary, want)
			}
			if want == InReview && (got.Summary != summary || got.Since == nil || !got.Since.Equal(changed)) {
				t.Errorf("%s, phase %q: got %q since %v, want %q since %v", tc.name, phase, got.Summary, got.Since, summary, changed)
			}
			in.prChanged = nil
			if got := attention(in); want == InReview && got.Since != nil {
				t.Errorf("%s, phase %q, no change logged: since %v", tc.name, phase, got.Since)
			}
		}
	}
}

func TestOutOfUsage(t *testing.T) {
	now := time.Date(2026, 12, 20, 22, 32, 0, 0, time.Local)
	run := func(harness, model, state string) agentrun.RunStatus {
		return agentrun.RunStatus{Harness: harness, Model: model, State: state}
	}
	limit := func(harness, model string, in time.Duration) agentrun.RunStatus {
		r := run(harness, model, agentrun.StateFailed)
		r.Limit = &events.Limit{}
		if in != 0 {
			r.Limit.Reset = now.Add(in).UTC()
			r.LimitEnds = r.Limit.Reset
		}
		return r
	}
	const unknown = 0
	ends := func(r agentrun.RunStatus, in time.Duration) agentrun.RunStatus {
		r.LimitEnds = now.Add(in)
		return r
	}

	for _, tc := range []struct {
		name string
		runs []agentrun.RunStatus // newest first
		want string
	}{
		{"no runs", nil, ""},
		{"an ordinary failure", []agentrun.RunStatus{run("agy", "m1", agentrun.StateFailed)}, ""},
		{"today", []agentrun.RunStatus{limit("agy", "m1", 37*time.Minute)}, "agy until 23:09"},
		{"tomorrow", []agentrun.RunStatus{limit("agy", "m1", 157*time.Minute)}, "agy until Dec 21 01:09"},
		{"no reset time", []agentrun.RunStatus{limit("agy", "m1", unknown)}, "agy"},
		{"about to reset", []agentrun.RunStatus{limit("agy", "m1", time.Second)}, "agy until 22:33"},
		{"just reset", []agentrun.RunStatus{limit("agy", "m1", -time.Nanosecond)}, ""},

		{"ended before its reset", []agentrun.RunStatus{ends(limit("agy", "m1", time.Hour), 0)}, ""},
		{"a newer limit's reset, without its own", []agentrun.RunStatus{ends(limit("agy", "m1", unknown), 37*time.Minute)}, "agy until 23:09"},
		{"a newer limit's reset, before its own", []agentrun.RunStatus{limit("pi", "", 47*time.Minute), ends(limit("agy", "m1", time.Hour), 37*time.Minute)},
			"agy until 23:09, pi until 23:19"},
		{"ended without a reset time", []agentrun.RunStatus{ends(limit("agy", "m1", unknown), 0)}, ""},

		{"one harness, the newest", []agentrun.RunStatus{limit("agy", "m1", 37*time.Minute), limit("agy", "m2", 47*time.Minute)}, "agy until 23:09"},
		{"one harness, the newest has reset", []agentrun.RunStatus{limit("agy", "m1", -time.Minute), limit("agy", "m2", 37*time.Minute)}, "agy until 23:09"},
		{"several harnesses", []agentrun.RunStatus{limit("b", "", unknown), limit("a", "", unknown), limit("pi", "", 157*time.Minute), limit("agy", "", 37*time.Minute)},
			"agy until 23:09, pi until Dec 21 01:09, a, b"},
	} {
		if got := outOfUsage(tc.runs, now); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
