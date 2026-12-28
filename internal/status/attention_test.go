package status

import (
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/frontmatter"
	"github.com/mrpdaemon/mh/internal/session"
)

func TestAttention(t *testing.T) {
	since := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	ended := since.Add(-time.Hour)

	front := func(steps ...frontmatter.Step) *FrontMatter {
		return &FrontMatter{State: frontmatter.OK, FrontMatter: frontmatter.FrontMatter{
			Phase: frontmatter.PhaseImplementing, Steps: steps, Next: "start step 3"}}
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
	blockers := []string{"app: uncommitted changes", "app-2: the worktree is missing", "app-3: the worktree is missing"}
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
