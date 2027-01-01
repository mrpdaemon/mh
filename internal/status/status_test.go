package status

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/frontmatter"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

var t0 = time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)

type fixture struct {
	t     *testing.T
	tasks string
	app   string // main checkout
	l     *config.Loaded
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	e := testutil.Env(t)
	f := &fixture{t: t, tasks: filepath.Join(e.Root, "tasks"), app: testutil.Clone(t, testutil.Origin(t))}
	write(t, e.ConfigFile, "[paths]\ntasks_dir = \""+f.tasks+"\"\n[repos.app]\npath = \""+f.app+"\"\n")
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	f.l = l
	return f
}

// new creates a task with an app worktree and returns its folder.
func (f *fixture) new(name string) string {
	f.t.Helper()
	o := task.NewOptions{Name: name, Repos: []string{"app"}, Issues: []string{"ABC-1"}}
	o.Stdio.Out = &bytes.Buffer{}
	res, err := task.New(context.Background(), f.l, o)
	if err != nil || res.Failed() {
		f.t.Fatal(res, err)
	}
	return res.Dir
}

func (f *fixture) describe(name string) *Status {
	f.t.Helper()
	return f.describeAt(name, time.Now())
}

func (f *fixture) describeAt(name string, now time.Time) *Status {
	f.t.Helper()
	e, err := task.Find(context.Background(), f.l.Config, name, "")
	if err != nil {
		f.t.Fatal(err)
	}
	return Describe(context.Background(), f.l.Config, e, LookupStale, now)
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func progress(t *testing.T, dir, frontMatter string) {
	t.Helper()
	write(t, filepath.Join(dir, frontmatter.FileName), "---\n"+frontMatter+"\n---\n\n# Progress\n")
}

// put records a session of process pid that has been idle, or whatever
// activity says, since t0.
func put(t *testing.T, dir, id, role string, pid int, activity string) {
	t.Helper()
	sessiontest.Put(t, dir, id, role, pid)
	err := session.Update(dir, id, func(r *session.Record, _ bool) (bool, error) {
		r.Harness, r.Activity, r.ActivitySince, r.TmuxPane = config.HarnessClaudeCode, activity, t0, "%12"
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func useHarness(t *testing.T, dir, name string) {
	t.Helper()
	err := task.Update(dir, func(f *task.File) error {
		f.Roles.Set("coordinator", "harness", name)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func wantAttention(t *testing.T, s *Status, state, summary string) {
	t.Helper()
	if s.Attention.State != state || s.Attention.Summary != summary {
		t.Errorf("%s: attention %+v, want %s %q", s.Name, s.Attention, state, summary)
	}
}

func TestReadyToArchive(t *testing.T) {
	const (
		phase    = "phase: %s\napproved: 2026-12-18"
		unlanded = 0
		landed   = 1
		fresh    = 2
		rebased  = 3
	)
	done := fmt.Sprintf(phase, "done")
	for _, tc := range []struct {
		name     string
		work     int
		front    string // "-" for a progress.md without front matter, "" for none at all
		snapshot string // the last valid phase, if any
		want     bool
	}{
		{"done and landed", landed, done, "", true},
		{"done without commits", fresh, done, "", true},
		{"done but not landed", unlanded, done, "", false},
		{"rollout", landed, fmt.Sprintf(phase, "rollout"), "", false},
		{"more steps to do", landed, fmt.Sprintf(phase, "implementing"), "", false},
		{"rebased while in design", rebased, "phase: design", "", false},
		{"fresh, no progress.md", fresh, "", "", false},
		{"fresh, no front matter", fresh, "-", "", false},
		{"M0 task, landed", landed, "", "", true},
		{"no front matter, landed", landed, "-", "", true},
		{"no front matter, not landed", unlanded, "-", "", false},
		{"invalid without a snapshot, landed", landed, "phase: nope", "", true},
		{"invalid without a snapshot, fresh", fresh, "phase: nope", "", false},
		{"invalid, was implementing, landed", landed, "phase: nope", "implementing", false},
		{"invalid, was done, landed", landed, "phase: nope", "done", true},
		{"invalid, was done, not landed", unlanded, "phase: nope", "done", false},
		{"no front matter any more, was implementing", landed, "-", "implementing", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			dir := f.new("t1")
			wt := filepath.Join(dir, "app")
			switch tc.work {
			case landed, unlanded:
				testutil.Commit(t, wt, "a.txt", "a\n", "A")
				if tc.work == landed {
					testutil.Git(t, wt, "push", "--quiet", "origin", "HEAD:main")
				}
			case rebased:
				testutil.Commit(t, f.app, "b.txt", "b\n", "Someone else's")
				testutil.Git(t, f.app, "push", "--quiet", "origin", "main")
				testutil.Git(t, wt, "rebase", "--quiet", "origin/main")
			}
			switch tc.front {
			case "":
			case "-":
				write(t, filepath.Join(dir, frontmatter.FileName), "# Progress\n")
			default:
				progress(t, dir, tc.front)
			}
			if tc.snapshot != "" {
				if err := frontmatter.SaveSnapshot(dir, &frontmatter.FrontMatter{Phase: tc.snapshot}); err != nil {
					t.Fatal(err)
				}
			}
			e, err := task.Find(context.Background(), f.l.Config, "t1", "")
			if err != nil {
				t.Fatal(err)
			}
			if ready, err := Ready(context.Background(), f.l.Config, e, nil, nil); err != nil || ready != tc.want {
				t.Errorf("Ready = %v, %v; want %v", ready, err, tc.want)
			}
			s := f.describe("t1")
			if s.ReadyToArchive != tc.want || (s.Attention.State == ReadyToArchive) != tc.want {
				t.Errorf("ready %v, attention %+v; want %v", s.ReadyToArchive, s.Attention, tc.want)
			}
			blockers := []string{}
			if s.FrontMatter.Phase == "done" && !tc.want {
				blockers = append(blockers, "app: branch t1 has commits that haven't landed on origin/main")
			}
			if s.ArchiveBlockers == nil || !slices.Equal(s.ArchiveBlockers, blockers) {
				t.Errorf("blockers %#v, want %q", s.ArchiveBlockers, blockers)
			}
			if len(s.Warnings) > 0 {
				t.Errorf("warnings %q", s.Warnings)
			}
		})
	}
}

// TestReadyToArchiveByType has a task whose commits have landed and one without worktrees.
func TestReadyToArchiveByType(t *testing.T) {
	f := newFixture(t)
	tasktypetest.Register(t)
	errand := tasktypetest.New()
	errand.Name, errand.Ready, errand.DonePhase = "errand", tasktype.ReadyLanded, "shelved"
	t.Cleanup(tasktype.Register(errand))

	landed := f.new("landed")
	testutil.Commit(t, filepath.Join(landed, "app"), "a.txt", "a\n", "A")
	testutil.Git(t, filepath.Join(landed, "app"), "push", "--quiet", "origin", "HEAD:main")
	if _, err := task.New(context.Background(), f.l, task.NewOptions{Name: "bare"}); err != nil {
		t.Fatal(err)
	}
	const noWorktrees = "the task has no worktrees"
	for _, tc := range []struct {
		typ, phase   string
		landed, bare bool
		blocker      string // of the one that isn't ready
	}{
		{"development", "done", true, false, noWorktrees},
		{"development", "", true, false, ""},
		{"development", "rollout", false, false, ""},
		{"survey", "shelved", false, false, ""},
		{"survey", "sort", false, false, ""},
		{"survey", "", false, false, ""},
		{"errand", "shelved", true, true, ""},
		{"errand", "sort", false, false, ""},
		{"errand", "", true, false, ""},
		{"review", "done", false, true, "app: task.toml has no commit for it, so mh can't tell whether it's safe to lose"},
		{"review", "posted", false, false, ""},
		{"review", "", false, false, ""},
		{"audit", "done", false, false, ""}, // unknown
		{"audit", "", false, false, ""},
	} {
		for name, want := range map[string]bool{"landed": tc.landed, "bare": tc.bare} {
			dir := filepath.Join(f.tasks, name)
			b, err := os.ReadFile(task.FilePath(dir))
			if err != nil {
				t.Fatal(err)
			}
			write(t, task.FilePath(dir), regexp.MustCompile(`(?m)^type = .*$`).ReplaceAllString(string(b), fmt.Sprintf("type = %q", tc.typ)))
			if err := os.RemoveAll(filepath.Join(dir, frontmatter.FileName)); err != nil {
				t.Fatal(err)
			}
			if tc.phase != "" {
				front := "phase: " + tc.phase
				if typ, ok := tasktype.Get(tc.typ); !ok || typ.HasKey(tasktype.KeyApproved) {
					front += "\napproved: 2026-12-18"
				}
				progress(t, dir, front)
			}
			e, err := task.Find(context.Background(), f.l.Config, name, "")
			if err != nil {
				t.Fatal(err)
			}
			blockers := []string{}
			if !want && tc.blocker != "" {
				blockers = append(blockers, tc.blocker)
			}
			ready, err := Ready(context.Background(), f.l.Config, e, nil, nil)
			s := f.describe(name)
			if err != nil || ready != want || s.ReadyToArchive != want || (s.Attention.State == ReadyToArchive) != want ||
				!slices.Equal(s.ArchiveBlockers, blockers) || len(s.Warnings) > 0 {
				t.Errorf("%s in %q, %s: Ready %v, %v; ready %v, attention %+v, blockers %q, warnings %q; want %v, %q",
					tc.typ, tc.phase, name, ready, err, s.ReadyToArchive, s.Attention, s.ArchiveBlockers, s.Warnings, want, blockers)
			}
		}
	}
}

func TestArchiveBlockers(t *testing.T) {
	f := newFixture(t)
	dir := f.new("t1")
	wt := filepath.Join(dir, "app")
	testutil.Commit(t, wt, "a.txt", "a\n", "A")
	write(t, filepath.Join(wt, "dirty.txt"), "")
	const front = "phase: done\napproved: 2026-12-18\nnext: archive it"
	progress(t, dir, front)
	const summary = "not ready to archive: app: uncommitted changes (and 1 more)"
	wantAttention(t, f.describe("t1"), Stopped, summary+", never started")

	put(t, dir, "s-1", session.RoleCoordinator, sessiontest.Start(t, sessiontest.Sleep), session.Idle)
	s := f.describe("t1")
	wantAttention(t, s, Idle, summary)
	if want := []string{"app: uncommitted changes", "app: branch t1 has commits that haven't landed on origin/main"}; !slices.Equal(s.ArchiveBlockers, want) {
		t.Errorf("blockers %q, want %q", s.ArchiveBlockers, want)
	}

	// A check that fails is a reason and a warning.
	if err := os.Remove(filepath.Join(wt, "dirty.txt")); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, wt, "switch", "--quiet", "-c", "other", "origin/main")
	write(t, filepath.Join(f.app, ".git", "refs", "heads", "t1"), strings.Repeat("1", 40)+"\n")
	s = f.describe("t1")
	if s.ReadyToArchive || len(s.ArchiveBlockers) != 1 || len(s.Warnings) != 1 ||
		s.Warnings[0] != "checking whether the task has landed: "+s.ArchiveBlockers[0] {
		t.Errorf("ready %v, blockers %q, warnings %q", s.ReadyToArchive, s.ArchiveBlockers, s.Warnings)
	}
}

// TestReadyToArchiveUnmanaged checks that a folder that can't be ready doesn't
// pay for the landed check.
func TestReadyToArchiveUnmanaged(t *testing.T) {
	f := newFixture(t)
	wt := filepath.Join(f.tasks, "old", "app")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "old", wt, "origin/main")
	testutil.Commit(t, wt, "a.txt", "a\n", "A")

	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	write(t, filepath.Join(bin, "git"), "#!/bin/sh\necho \"$*\" >> '"+log+"'\nexec '"+git+"' \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	wantAttention(t, f.describe("old"), Unstructured, "")
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if calls := string(b); !strings.Contains(calls, "status") || strings.Contains(calls, "merge-base") || strings.Contains(calls, "merge-tree") {
		t.Errorf("git calls:\n%s", calls)
	}
}

func TestDescribeLive(t *testing.T) {
	f := newFixture(t)
	dir := f.new("t1")
	progress(t, dir, "phase: implementing\napproved: 2026-12-18\nsteps:\n  - {id: 1, worktree: gone, status: in-review}\n  - {id: 2, worktree: app, status: done}")
	pid := sessiontest.Start(t, sessiontest.Sleep)
	put(t, dir, "s-1", session.RoleCoordinator, pid, session.Idle)
	out := filepath.Join(dir, "notes", "r.md")
	if err := task.LogEvent(dir, "t1", events.RunStarted, events.RunStartedData{Role: "reviewer", Out: out, PID: pid}); err != nil {
		t.Fatal(err)
	}

	s := f.describe("t1")
	wantAttention(t, s, WaitingOnAgents, "step 1 in review, notes/r.md running")
	if s.Attention.Since == nil || !s.Attention.Since.Equal(t0) {
		t.Errorf("since %v", s.Attention.Since)
	}
	want := Coordinator{Session: "s-1", Activity: session.Idle, Since: s.Coordinator.Since, PID: pid, Pane: "%12", Verified: true}
	if *s.Coordinator != want || !s.Coordinator.Since.Equal(t0) {
		t.Errorf("coordinator %+v", s.Coordinator)
	}
	if len(s.Runs) != 1 || s.Runs[0].State != agentrun.StateRunning || s.LastEvent == nil || s.LastEvent.Type != events.RunStarted {
		t.Errorf("runs %+v, last event %+v", s.Runs, s.LastEvent)
	}
	if fm := s.FrontMatter; len(fm.Warnings) != 1 || !strings.Contains(fm.Warnings[0], `"gone"`) || len(s.Warnings) > 0 {
		t.Errorf("front matter warnings %q, warnings %q", fm.Warnings, s.Warnings)
	}

	put(t, dir, "s-1", session.RoleCoordinator, 0, session.Working)
	if s := f.describe("t1"); s.Coordinator == nil || s.Coordinator.Verified || s.Attention.State != Working {
		t.Errorf("unknown process: coordinator %+v, attention %+v", s.Coordinator, s.Attention)
	}
}

func TestDescribeHookFields(t *testing.T) {
	f := newFixture(t)
	dir := f.new("t1")
	progress(t, dir, "phase: implementing\napproved: 2026-12-18\nsteps:\n  - {id: 1, worktree: app, status: implementing}")
	put(t, dir, "s-1", session.RoleCoordinator, sessiontest.Start(t, sessiontest.Sleep), session.Idle)
	set := func(change func(r *session.Record)) *Status {
		t.Helper()
		err := session.Update(dir, "s-1", func(r *session.Record, _ bool) (bool, error) { change(r); return true, nil })
		if err != nil {
			t.Fatal(err)
		}
		return f.describe("t1")
	}

	s := set(func(r *session.Record) { r.SubagentsKnown = true })
	wantAttention(t, s, Idle, "step 1 is implementing, but no agent is running")
	if n := s.Coordinator.Subagents; n == nil || *n != 0 {
		t.Errorf("subagents %v, want 0", n)
	}
	s = set(func(r *session.Record) { r.Subagents = 2 })
	wantAttention(t, s, WaitingOnAgents, "step 1 implementing, 2 subagents")

	asks := func(r *session.Record) { r.PromptAgent, r.PromptAgentType, r.PromptTool = "a1", "builder", "Bash" }
	if s = set(asks); s.Coordinator.Prompt != nil {
		t.Errorf("a prompt that isn't open: %+v", s.Coordinator.Prompt)
	}
	s = set(func(r *session.Record) { r.Activity = session.Permission })
	wantAttention(t, s, NeedsYou, "permission prompt: Bash (builder subagent)")
	s = set(func(r *session.Record) { r.PromptAgent, r.PromptAgentType = "", "" })
	wantAttention(t, s, NeedsYou, "permission prompt: Bash")
}

// A review by a subagent is over once the coordinator is idle without one.
func TestDescribeSubagentReview(t *testing.T) {
	f := newFixture(t)
	dir := f.new("t1")
	progress(t, dir, "phase: implementing\napproved: 2026-12-18\nsteps:\n  - {id: 1, worktree: app, status: in-review}")
	pid := sessiontest.Start(t, sessiontest.Sleep)
	put(t, dir, "s-1", session.RoleCoordinator, pid, session.Idle)
	if err := task.LogEvent(dir, "t1", events.RunStarted, events.RunStartedData{Role: "reviewer", RunAs: "subagent", Out: filepath.Join(dir, "notes", "r.md"), PID: pid}); err != nil {
		t.Fatal(err)
	}
	check := func(subagents int, state, attention, summary string) {
		t.Helper()
		if err := session.Update(dir, "s-1", func(r *session.Record, _ bool) (bool, error) {
			r.SubagentsKnown, r.Subagents = true, subagents
			return true, nil
		}); err != nil {
			t.Fatal(err)
		}
		s := f.describe("t1")
		if len(s.Runs) != 1 || s.Runs[0].State != state || s.Runs[0].RunAs != "subagent" {
			t.Errorf("runs %+v, want %s", s.Runs, state)
		}
		wantAttention(t, s, attention, summary)
	}
	check(1, agentrun.StateRunning, WaitingOnAgents, "step 1 in review, notes/r.md running")
	check(0, agentrun.StateInterrupted, Idle, "step 1 is in review, but no agent is running")
}

// Records of an older mh lack the fields that later hooks fill in.
func TestDescribeOldRecord(t *testing.T) {
	f := newFixture(t)
	dir := f.new("t1")
	progress(t, dir, "phase: implementing\napproved: 2026-12-18\nsteps:\n  - {id: 1, worktree: app, status: implementing}")
	for activity, want := range map[string]Attention{
		session.Idle:       {State: WaitingOnAgents, Summary: "step 1 implementing"},
		session.Permission: {State: NeedsYou, Summary: "permission prompt"},
	} {
		write(t, filepath.Join(dir, ".mh", "sessions", "s-1.toml"), `id = "s-1"
role = "coordinator"
started = 2026-12-20T18:00:00Z
ended = 0001-01-01T00:00:00Z
pid = 0
activity = "`+activity+`"
activity_since = 2026-12-20T18:00:00Z
`)
		s := f.describe("t1")
		wantAttention(t, s, want.State, want.Summary)
		if s.Coordinator == nil || s.Coordinator.Subagents != nil || s.Coordinator.Prompt != nil {
			t.Errorf("%s: coordinator %+v", activity, s.Coordinator)
		}
	}
}

func TestDescribeStopped(t *testing.T) {
	f := newFixture(t)
	dir := f.new("t1")
	progress(t, dir, "phase: design")
	wantAttention(t, f.describe("t1"), Stopped, "never started")

	pid, stop := testutil.Sleeper(t)
	put(t, dir, "s-1", session.RoleCoordinator, pid, session.Working)
	stop()
	s := f.describe("t1")
	wantAttention(t, s, Stopped, "")
	if s.Coordinator != nil || len(s.Sessions) != 1 || s.Sessions[0].Live || s.Sessions[0].Ended == nil ||
		s.Attention.Since == nil || !s.Attention.Since.Equal(*s.Sessions[0].Ended) {
		t.Errorf("coordinator %+v, sessions %+v, attention %+v", s.Coordinator, s.Sessions, s.Attention)
	}
	if s.LastEvent == nil || s.LastEvent.Type != events.SessionEnded {
		t.Errorf("last event %+v doesn't include the sweep's", s.LastEvent)
	}
}

// TestDescribeOutOfUsage reads limits from the event log, where only
// run.started says what a finished run's harness and model were.
func TestDescribeOutOfUsage(t *testing.T) {
	f := newFixture(t)
	dir := f.new("t1")
	progress(t, dir, "phase: implementing\napproved: 2026-12-18\nnext: go on")
	now := time.Date(2026, 12, 20, 22, 32, 0, 0, time.Local)
	reset := now.Add(36*time.Minute + 46*time.Second)
	out := func(name string) string { return filepath.Join(dir, "notes", name) }
	add := func(ago time.Duration, typ string, data any) {
		t.Helper()
		ev, err := events.New("t1", typ, data)
		if err != nil {
			t.Fatal(err)
		}
		ev.TS = events.Time{Time: now.Add(-ago)}
		if err := events.Append(dir, ev); err != nil {
			t.Fatal(err)
		}
	}
	finish := func(ago time.Duration, name, harness, model string) {
		t.Helper()
		add(ago+time.Second, events.RunStarted, events.RunStartedData{Role: "reviewer", Harness: harness, Model: model, Out: out(name)})
		add(ago, events.RunFinished, events.RunFinishedData{Out: out(name)})
	}
	add(time.Hour, events.RunFailed, events.RunFailedData{Harness: "agy", Out: out("a.md"), Reason: "exit status 3", Limit: &events.Limit{Reset: reset.UTC()}})

	const summary = "agy until 23:09"
	s := f.describeAt("t1", now)
	wantAttention(t, s, OutOfUsage, summary)
	m := object(t, s)
	if want := map[string]any{"state": "out-of-usage", "summary": summary, "since": nil}; !reflect.DeepEqual(m["attention"], want) {
		t.Errorf("attention %v, want %v", m["attention"], want)
	}
	wantKeys(t, "run", m["runs"].([]any)[0], "out role harness state findings reason limit at")
	wantAttention(t, f.describeAt("t1", reset), Stopped, "never started")

	put(t, dir, "s-1", session.RoleCoordinator, sessiontest.Start(t, sessiontest.Sleep), session.Idle)
	wantAttention(t, f.describeAt("t1", now), OutOfUsage, summary)
	wantAttention(t, f.describeAt("t1", reset), Idle, "go on")

	finish(30*time.Minute, "b.md", "agy", "m1")
	wantAttention(t, f.describeAt("t1", now), OutOfUsage, summary)
	finish(20*time.Minute, "c.md", "agy", "")
	wantAttention(t, f.describeAt("t1", now), Idle, "go on")

	add(15*time.Minute, events.RunFailed, events.RunFailedData{Harness: "agy", Out: out("c.md"), Reason: "timed out"})
	wantAttention(t, f.describeAt("t1", now), Idle, "go on")

	add(10*time.Minute, events.RunFailed, events.RunFailedData{Harness: "agy", Out: out("d.md"), Reason: "exit status 3", Limit: &events.Limit{}})
	wantAttention(t, f.describeAt("t1", now.AddDate(0, 0, 30)), OutOfUsage, "agy")
	add(5*time.Minute, events.RunFailed, events.RunFailedData{Harness: "agy", Out: out("d.md"), Reason: "timed out"})
	wantAttention(t, f.describeAt("t1", now), Idle, "go on")
}

func TestReadyKeepsDeadSessions(t *testing.T) {
	f := newFixture(t)
	dir := f.new("t1")
	progress(t, dir, "phase: done\napproved: 2026-12-18")
	pid, stop := testutil.Sleeper(t)
	put(t, dir, "s-1", session.RoleCoordinator, pid, session.Working)
	stop()
	e, err := task.Find(context.Background(), f.l.Config, "t1", "")
	if err != nil {
		t.Fatal(err)
	}
	if ready, err := Ready(context.Background(), f.l.Config, e, nil, nil); err != nil || !ready {
		t.Errorf("Ready = %v, %v", ready, err)
	}
	if r, err := session.Load(dir, "s-1"); err != nil || !r.Ended.IsZero() {
		t.Errorf("the session was ended: %+v, %v", r, err)
	}
	f.describe("t1")
	if r, err := session.Load(dir, "s-1"); err != nil || r.Ended.IsZero() {
		t.Errorf("test setup: Describe didn't end the session either: %+v, %v", r, err)
	}
}

func TestDescribeUnreported(t *testing.T) {
	t.Cleanup(config.RegisterInteractive("other", config.InteractiveHarness{}))
	f := newFixture(t)
	dir := f.new("t1")
	useHarness(t, dir, "other")
	progress(t, dir, "phase: design\nnext: ask about retries")
	wantAttention(t, f.describe("t1"), Unknown, "other doesn't report its sessions to mh")

	put(t, dir, "s-1", session.RoleCoordinator, sessiontest.Start(t, sessiontest.Sleep), session.Idle)
	wantAttention(t, f.describe("t1"), Idle, "ask about retries")
}

// Without a session on record, fx's coordinator is stopped only if fx runs mh's hooks
// in the task's folder. With one, fx isn't asked.
func TestDescribeFx(t *testing.T) {
	var asked []string
	answer := config.HooksApply
	t.Cleanup(config.RegisterHookProbe(config.HarnessFx, func(dir string) config.Hooks { asked = append(asked, dir); return answer }))
	f := newFixture(t)
	dir := f.new("t1")
	useHarness(t, dir, config.HarnessFx)
	progress(t, dir, "phase: design\nnext: ask about retries")
	wantAttention(t, f.describe("t1"), Stopped, "never started")
	if !slices.Equal(asked, []string{dir}) {
		t.Errorf("fx was asked about %q, want the task's folder", asked)
	}
	const hidden = "fx doesn't report its sessions to mh"
	answer = config.HooksNone
	s := f.describe("t1")
	wantAttention(t, s, Unknown, hidden)
	if s.NeedsTrust {
		t.Error("an fx without hooks needs trust")
	}
	answer = config.HooksUntrusted
	s = f.describe("t1")
	wantAttention(t, s, Unknown, hidden+" until you run fx hook trust in the task folder")
	if !s.NeedsTrust {
		t.Error("an untrusted folder doesn't need trust")
	}

	asked = nil
	put(t, dir, "s-1", session.RoleCoordinator, sessiontest.Start(t, sessiontest.Sleep), session.Idle)
	wantAttention(t, f.describe("t1"), Idle, "ask about retries")
	if len(asked) > 0 {
		t.Errorf("with a live record, fx was asked about %q", asked)
	}
}

// An fx that has restarted itself for an update counts as running until its process is gone.
func TestDescribeRestartedFx(t *testing.T) {
	t.Cleanup(config.RegisterHookProbe(config.HarnessFx, func(string) config.Hooks { return config.HooksApply }))
	f := newFixture(t)
	dir := f.new("t1")
	useHarness(t, dir, config.HarnessFx)
	progress(t, dir, "phase: design\nnext: ask about retries")
	pid, stop := testutil.Sleeper(t)
	put(t, dir, "s-1", session.RoleCoordinator, pid, session.Idle)
	err := session.Update(dir, "s-1", func(r *session.Record, _ bool) (bool, error) {
		r.Harness = config.HarnessFx
		return r.End("exit", t0.Add(time.Hour)), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s := f.describe("t1")
	wantAttention(t, s, Idle, "ask about retries")
	if s.Coordinator == nil || s.Coordinator.PID != pid || !s.Sessions[0].Live || s.Sessions[0].Ended != nil {
		t.Errorf("coordinator %+v, sessions %+v", s.Coordinator, s.Sessions)
	}
	stop()
	s = f.describe("t1")
	wantAttention(t, s, Stopped, "")
	if s.Coordinator != nil || s.Sessions[0].Live || s.Sessions[0].Ended == nil || !s.Sessions[0].Ended.Equal(t0.Add(time.Hour)) {
		t.Errorf("once it's gone: coordinator %+v, sessions %+v", s.Coordinator, s.Sessions)
	}
}

func TestDescribeAgy(t *testing.T) {
	f := newFixture(t)
	dir := f.new("t1")
	useHarness(t, dir, config.HarnessAgy)
	progress(t, dir, "phase: design\nnext: ask about retries")
	wantAttention(t, f.describe("t1"), Stopped, "never started")

	pid, stop := testutil.Sleeper(t)
	for activity, want := range map[string]string{session.Working: Working, session.Idle: Idle} {
		put(t, dir, "s-1", session.RoleCoordinator, pid, activity)
		if s := f.describe("t1"); s.Attention.State != want {
			t.Errorf("%s: attention %+v, want %s", activity, s.Attention, want)
		}
	}
	stop()
	if s := f.describe("t1"); s.Attention.State != Stopped || s.Coordinator != nil {
		t.Errorf("gone: attention %+v, coordinator %+v", s.Attention, s.Coordinator)
	}
}

func TestDescribeInvalidFrontMatter(t *testing.T) {
	f := newFixture(t)
	dir := f.new("t1")
	progress(t, dir, "phase: nope")
	s := f.describe("t1")
	if fm := s.FrontMatter; fm.State != frontmatter.Invalid || fm.Stale || len(fm.Errors) != 1 || fm.Phase != "" || fm.Steps == nil {
		t.Errorf("without a snapshot: %+v", fm)
	}

	err := frontmatter.SaveSnapshot(dir, &frontmatter.FrontMatter{Phase: "design", Steps: []frontmatter.Step{},
		Waiting: &frontmatter.Waiting{Kind: "question", Summary: "which repo?"}})
	if err != nil {
		t.Fatal(err)
	}
	s = f.describe("t1")
	if fm := s.FrontMatter; fm.State != frontmatter.Invalid || !fm.Stale || len(fm.Errors) != 1 || fm.Phase != "design" {
		t.Errorf("with a snapshot: %+v", fm)
	}
	wantAttention(t, s, NeedsYou, "question: which repo?")

	progress(t, dir, "phase: outline")
	if fm := f.describe("t1").FrontMatter; fm.State != frontmatter.OK || fm.Stale || fm.Phase != "outline" || fm.Waiting != nil {
		t.Errorf("fixed: %+v", fm)
	}
}

func TestDescribeWarnings(t *testing.T) {
	f := newFixture(t)
	dir := f.new("t1")
	if err := os.Mkdir(filepath.Join(dir, frontmatter.FileName), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, ".mh", "cache", "frontmatter.json"), "{")
	write(t, filepath.Join(dir, ".mh", "runs", "r.md.toml"), "not toml [")
	log := filepath.Join(dir, ".mh", events.FileName)
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	write(t, log, string(b)+"noise\n")

	landings := filepath.Join(dir, ".mh", "landings.toml")
	write(t, landings, "not toml [")

	s := f.describe("t1")
	if fm := s.FrontMatter; fm.State != frontmatter.Invalid || len(fm.Errors) != 1 || !strings.HasPrefix(fm.Errors[0], "progress.md front matter can't be read: ") {
		t.Errorf("front matter %+v", fm)
	}
	for i, want := range []string{"reading " + landings + ": ", "skipped 1 malformed line(s) in " + log, "run record r.md.toml: ", "reading the last valid front matter: "} {
		if len(s.Warnings) != 4 || !strings.HasPrefix(s.Warnings[i], want) {
			t.Fatalf("warnings %q, want %q at %d", s.Warnings, want, i)
		}
	}
}

func TestList(t *testing.T) {
	f := newFixture(t)
	for _, sel := range []Selection{SelectActive, SelectFrozen, SelectAll} {
		if l, err := List(context.Background(), f.l.Config, sel, nil, LookupStale, time.Now()); err != nil || len(l.Active)+len(l.Frozen)+l.FrozenCount > 0 {
			t.Errorf("no tasks: %+v, %v", l, err)
		}
	}
	broken := f.new("broken")
	write(t, task.FilePath(broken), "not toml [")
	f.new("ok")
	old := filepath.Join(f.tasks, "old")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "old", filepath.Join(old, "app"), "origin/main")

	frozen := f.new("frozen")
	if _, err := task.Freeze(frozen, "frozen", "", time.Now()); err != nil {
		t.Fatal(err)
	}

	l, err := List(context.Background(), f.l.Config, SelectActive, nil, LookupStale, time.Now())
	if err != nil || len(l.Active) != 3 || len(l.Frozen) != 0 || l.FrozenCount != 1 {
		t.Fatalf("%+v, %v", l, err)
	}
	list := l.Active
	if list[0].Error == "" {
		t.Error("no error for the broken task")
	}
	wantAttention(t, list[0], Unknown, list[0].Error)
	wantAttention(t, list[1], Stopped, "never started")
	wantAttention(t, list[2], Unstructured, "")
	if list[0].Name != "broken" || list[1].Name != "ok" || list[2].Name != "old" {
		t.Errorf("order: %s, %s, %s", list[0].Name, list[1].Name, list[2].Name)
	}
	if _, err := os.Stat(filepath.Join(old, task.MetaDir)); !os.IsNotExist(err) {
		t.Errorf("the unmanaged folder got a %s: %v", task.MetaDir, err)
	}

	put(t, broken, "s-1", session.RoleCoordinator, sessiontest.Start(t, sessiontest.Sleep), session.Idle)
	wantAttention(t, f.describe("broken"), Idle, "")
}

// object decodes v's JSON.
func object(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func wantKeys(t *testing.T, what string, v any, keys string) {
	t.Helper()
	m, _ := v.(map[string]any)
	want := strings.Fields(keys)
	slices.Sort(want)
	if got := slices.Sorted(maps.Keys(m)); !slices.Equal(got, want) {
		t.Errorf("%s has keys %q, want %q", what, got, want)
	}
}

func TestJSON(t *testing.T) {
	const added = " front_matter coordinator sessions runs prs attention wind_down frozen ready_to_archive archive_blockers last_event warnings"
	f := newFixture(t)
	dir := f.new("t1")
	err := task.Update(dir, func(tf *task.File) error {
		tf.Source, tf.Profile = "https://tracker.example/ABC-1", "fast"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	progress(t, dir, "phase: implementing\napproved: 2026-12-18\nsteps:\n  - {id: 1, title: log, worktree: app, status: done}\nwaiting: {kind: decision, summary: retries}")
	put(t, dir, "s-1", session.RoleCoordinator, sessiontest.Start(t, sessiontest.Sleep), session.Idle)
	err = session.Update(dir, "s-1", func(r *session.Record, _ bool) (bool, error) {
		r.Activity, r.SubagentsKnown, r.Subagents, r.PromptTool = session.Permission, true, 1, "Bash"
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = task.LogEvent(dir, "t1", events.RunFailed, events.RunFailedData{Out: filepath.Join(dir, "notes", "r.md"), Reason: "timed out"})
	if err != nil {
		t.Fatal(err)
	}

	s := f.describe("t1")
	m := object(t, s)
	wantKeys(t, "status", m, "name dir managed created type playbook profile default_profile roles issues source tracker worktrees branches"+added)
	wantKeys(t, "tracker", m["tracker"], "name kind from mixed unknown")
	for k, v := range object(t, s.Info) {
		if !reflect.DeepEqual(m[k], v) {
			t.Errorf("%s is %v, but %v in task.Info", k, m[k], v)
		}
	}
	first := func(k string) any { return m[k].([]any)[0] }
	wantKeys(t, "worktree", first("worktrees"), "dir repo path recorded branch base base_sha created exists current_branch dirty upstream ahead behind landing")
	if l, ok := first("worktrees").(map[string]any)["landing"]; !ok || l != nil {
		t.Errorf("landing is %v without one", l)
	}
	write(t, filepath.Join(dir, ".mh", "landings.toml"), "[[landings]]\nrepo = \"app\"\nworktree = \"app\"\nsha = \""+strings.Repeat("1", 40)+"\"\nlanded = 2026-12-24T18:04:05Z\n")
	landed := object(t, f.describe("t1"))["worktrees"].([]any)[0].(map[string]any)["landing"]
	if want := map[string]any{"sha": strings.Repeat("1", 40), "landed": "2026-12-24T18:04:05Z"}; !reflect.DeepEqual(landed, want) {
		t.Errorf("landing is %v, want %v", landed, want)
	}
	e, err := task.Find(context.Background(), f.l.Config, "t1", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := task.AddBranch(context.Background(), f.l.Config, e, task.BranchOptions{Repo: "app", Name: "x"}); err != nil {
		t.Fatal(err)
	}
	wantKeys(t, "branch", object(t, f.describe("t1"))["branches"].([]any)[0], "repo branch base base_sha created exists worktree")
	wantKeys(t, "front_matter", m["front_matter"], "state stale errors warnings phase approved steps waiting next")
	wantKeys(t, "coordinator", m["coordinator"], "session activity since pid pane verified subagents prompt")
	wantKeys(t, "session", first("sessions"), "id harness role live activity since ended")
	wantKeys(t, "run", first("runs"), "out role state findings reason at")
	wantKeys(t, "attention", m["attention"], "state summary since")
	wantKeys(t, "last_event", m["last_event"], "seq type ts")
	c := m["coordinator"].(map[string]any)
	if c["subagents"] != 1.0 || !reflect.DeepEqual(c["prompt"], map[string]any{"tool": "Bash", "agent": ""}) || c["since"] != "2026-12-20T18:00:00Z" {
		t.Errorf("coordinator %v", c)
	}

	since := time.Date(2026, 12, 24, 18, 4, 5, 0, time.UTC)
	if _, err := task.SetWindDown(dir, "t1", since); err != nil {
		t.Fatal(err)
	}
	if got, want := object(t, f.describe("t1"))["wind_down"], any(map[string]any{"since": "2026-12-24T18:04:05Z"}); m["wind_down"] != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("wind_down is %v without a mark, and %v with one, want %v", m["wind_down"], got, want)
	}
	write(t, filepath.Join(dir, ".mh", task.WindDownName), "since = [")
	if s := f.describe("t1"); s.WindDown != nil || len(s.Warnings) != 1 || !strings.Contains(s.Warnings[0], task.WindDownName) {
		t.Errorf("with an unreadable mark: %+v, warnings %q", s.WindDown, s.Warnings)
	}
	if err := os.Remove(filepath.Join(dir, ".mh", task.WindDownName)); err != nil {
		t.Fatal(err)
	}

	if _, err := task.Freeze(dir, "t1", "later", since); err != nil {
		t.Fatal(err)
	}
	if got, want := object(t, f.describe("t1"))["frozen"], any(map[string]any{"since": "2026-12-24T18:04:05Z", "note": "later"}); m["frozen"] != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("frozen is %v without a mark, and %v with one, want %v", m["frozen"], got, want)
	}
	write(t, filepath.Join(dir, ".mh", task.FrozenName), "since = [")
	if s := f.describe("t1"); s.Frozen != nil || len(s.Warnings) != 1 || !strings.Contains(s.Warnings[0], task.FrozenName) {
		t.Errorf("with an unreadable frozen mark: %+v, warnings %q", s.Frozen, s.Warnings)
	}

	put(t, dir, "s-2", session.RoleCoordinator, 0, session.Idle)
	if err := os.Remove(filepath.Join(dir, ".mh", "sessions", "s-1.toml")); err != nil {
		t.Fatal(err)
	}
	c = object(t, f.describe("t1"))["coordinator"].(map[string]any)
	wantKeys(t, "coordinator without hook data", c, "session activity since pid pane verified subagents prompt")
	if c["subagents"] != nil || c["prompt"] != nil {
		t.Errorf("coordinator without hook data %v", c)
	}

	// A folder mh knows nothing about: no list is null.
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "old", filepath.Join(f.tasks, "old", "app"), "origin/main")
	m = object(t, f.describe("old"))
	wantKeys(t, "unmanaged status", m, "name dir managed type issues tracker worktrees branches"+added)
	want := map[string]any{
		"front_matter": map[string]any{"state": "none", "stale": false, "errors": []any{}, "warnings": []any{},
			"phase": "", "approved": "", "steps": []any{}, "waiting": nil, "next": ""},
		"coordinator": nil, "sessions": []any{}, "runs": []any{}, "prs": []any{}, "last_event": nil, "warnings": []any{},
		"attention": map[string]any{"state": "unstructured", "summary": "", "since": nil}, "ready_to_archive": false, "archive_blockers": []any{},
		"branches":  []any{},
		"wind_down": nil,
		"frozen":    nil,
		"tracker":   map[string]any{"name": "default", "kind": "none", "from": "default", "mixed": []any{}, "unknown": ""},
	}
	for k, v := range want {
		if !reflect.DeepEqual(m[k], v) {
			t.Errorf("%s is %v, want %v", k, m[k], v)
		}
	}
}

// Activity says what Describe does about the agents, but nothing about the worktrees.
func TestActivity(t *testing.T) {
	f := newFixture(t)
	dir := f.new("t1")
	progress(t, dir, "phase: implementing\napproved: 2026-12-18\nsteps:\n  - {id: 1, status: implementing}")
	pid, _ := testutil.Sleeper(t)
	put(t, dir, "s-1", session.RoleCoordinator, pid, session.Idle)
	if _, err := task.SetWindDown(dir, "t1", t0); err != nil {
		t.Fatal(err)
	}
	e, err := task.Find(context.Background(), f.l.Config, "t1", "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, subagents := range []int{-1, 0, 2} {
		err := session.Update(dir, "s-1", func(r *session.Record, _ bool) (bool, error) {
			r.Subagents, r.SubagentsKnown = max(subagents, 0), subagents >= 0
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		got, want := Activity(e, now), Describe(context.Background(), f.l.Config, e, LookupStale, now)
		if a := got.Agents(); a.Any() != (subagents != 0) || a.Subagents != max(subagents, 0) || a.Unknown != (subagents < 0) {
			t.Errorf("%d subagents: %+v", subagents, a)
		}
		if len(got.Worktrees) != 0 || len(want.Worktrees) != 1 {
			t.Errorf("worktrees %+v, and in Describe %+v", got.Worktrees, want.Worktrees)
		}
		if got.Type != "development" || want.Type != got.Type {
			t.Errorf("type %q, and in Describe %q", got.Type, want.Type)
		}
		got.Info, want.Info = nil, nil
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%d subagents: got %+v, want %+v", subagents, got, want)
		}
	}
}

// TestFrontMatterByType checks Describe and Activity, which build the task's Info apart.
func TestFrontMatterByType(t *testing.T) {
	f := newFixture(t)
	survey := tasktypetest.Register(t)
	res, err := task.New(context.Background(), f.l, task.NewOptions{Name: "s1", Type: survey})
	if err != nil {
		t.Fatal(err)
	}
	check := func(name string, want FrontMatter, attention string) {
		t.Helper()
		e, err := task.Find(context.Background(), f.l.Config, "s1", "")
		if err != nil {
			t.Fatal(err)
		}
		want.Warnings = []string{}
		for from, s := range map[string]*Status{"Describe": f.describe("s1"), "Activity": Activity(e, time.Now())} {
			if !reflect.DeepEqual(s.FrontMatter, want) || s.Attention.State != attention || s.ReadyToArchive {
				t.Errorf("%s, %s: %+v, attention %+v, ready %v; want %+v, %s", name, from, s.FrontMatter, s.Attention, s.ReadyToArchive, want, attention)
			}
		}
	}

	progress(t, res.Dir, "phase: sort\napproved: 2026-12-18\nwaiting: {kind: question, summary: \"which one?\"}")
	sorting := frontmatter.FrontMatter{Phase: "sort", Approved: "2026-12-18", Steps: []frontmatter.Step{},
		Waiting: &frontmatter.Waiting{Kind: "question", Summary: "which one?"}}
	check("valid", FrontMatter{State: frontmatter.OK, Errors: []string{}, FrontMatter: sorting}, NeedsYou)

	if err := frontmatter.SaveSnapshot(res.Dir, &sorting); err != nil {
		t.Fatal(err)
	}
	progress(t, res.Dir, "phase: design\nnext: x")
	check("development's", FrontMatter{State: frontmatter.Invalid, Stale: true, FrontMatter: sorting, Errors: []string{
		`progress.md front matter, line 2: unknown phase "design"; use one of collect, sort, shelved`,
		`progress.md front matter, line 3: unknown key "next"; the allowed keys are phase, approved and waiting`,
	}}, NeedsYou)

	write(t, task.FilePath(res.Dir), "schema = 5\ntype = \"audit\"\n")
	check("an unknown type", FrontMatter{State: frontmatter.None, Errors: []string{}, FrontMatter: frontmatter.FrontMatter{Steps: []frontmatter.Step{}}}, Unknown)
}

// TestReadyOnceClosed has a review of two pull requests that are still open in git's eyes.
func TestReadyOnceClosed(t *testing.T) {
	f := newFixture(t)
	res, err := task.New(context.Background(), f.l, task.NewOptions{Name: "r1", Type: tasktype.Review})
	if err != nil {
		t.Fatal(err)
	}
	author := testutil.Clone(t, testutil.Git(t, f.app, "remote", "get-url", "origin"))
	for _, n := range []int{1, 2} {
		ref := fmt.Sprintf("refs/pull/%d/head", n)
		head := testutil.Commit(t, author, fmt.Sprintf("%d.txt", n), "x\n", "Change")
		testutil.Git(t, author, "push", "--quiet", "origin", "HEAD:"+ref)
		testutil.Git(t, f.app, "fetch", "--quiet", "origin", ref)
		err := task.Update(res.Dir, func(tf *task.File) error {
			_, err := task.AddPRWorktree(context.Background(), f.l.Config, res.Dir, tf, "app", n, head)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	e, err := task.Find(context.Background(), f.l.Config, "r1", "")
	if err != nil {
		t.Fatal(err)
	}
	closed := func(numbers ...int) ClosedPRs {
		return func(repo string, n int) bool { return repo == "app" && slices.Contains(numbers, n) }
	}
	check := func(what, phase string, closed ClosedPRs, want bool, blockers ...string) {
		t.Helper()
		if phase != "" {
			progress(t, res.Dir, "phase: "+phase)
		}
		s := f.describe("r1")
		ready, why, err := readyToArchive(context.Background(), s.Info, &s.FrontMatter, nil, closed)
		var got []string
		for _, b := range why {
			got = append(got, b.Text)
		}
		if err != nil || ready != want || !slices.Equal(got, blockers) {
			t.Errorf("%s: %v, blockers %q, %v", what, ready, got, err)
		}
		if ready, err := Ready(context.Background(), f.l.Config, e, nil, closed); err != nil || ready != want {
			t.Errorf("%s: Ready = %v, %v", what, ready, err)
		}
	}
	check("nothing known, no phase", "", nil, false)
	check("all closed, no phase", "", closed(1, 2), true)
	check("nothing known", "posted", nil, false)
	check("one closed", "posted", closed(1), false)
	check("all closed", "summary", closed(1, 2), true)
	check("done", "done", nil, true)
	if s := f.describe("r1"); !s.ReadyToArchive || s.Attention.State != ReadyToArchive {
		t.Errorf("status: %v, %+v", s.ReadyToArchive, s.Attention)
	}

	write(t, filepath.Join(res.Dir, "app-pr-2", "mine.txt"), "")
	const dirty = "app-pr-2: uncommitted changes"
	check("done, with a file", "done", nil, false, dirty)
	check("all closed, with a file", "posted", closed(1, 2), false, dirty)
	check("one closed, with a file", "posted", closed(1), false)

	// Without pull requests, none is closed.
	if _, err := task.New(context.Background(), f.l, task.NewOptions{Name: "r2", Type: tasktype.Review}); err != nil {
		t.Fatal(err)
	}
	if e, err = task.Find(context.Background(), f.l.Config, "r2", ""); err != nil {
		t.Fatal(err)
	}
	if ready, err := Ready(context.Background(), f.l.Config, e, nil, closed(1, 2)); err != nil || ready {
		t.Errorf("an empty review: %v, %v", ready, err)
	}
}
