package session

import (
	"slices"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// putRestarted saves an fx coordinator's record as its restart in process p leaves it.
func putRestarted(t *testing.T, dir, id string, p procx.Proc) {
	t.Helper()
	put(t, dir, id, t0, p)
	err := Update(dir, id, func(r *Record, _ bool) (bool, error) {
		r.Harness, r.Role, r.Activity = config.HarnessFx, RoleCoordinator, Idle
		return r.End(reasonExit, t0.Add(time.Hour)), nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRestarted(t *testing.T) {
	p := self(t)
	base := Record{ID: "s", Harness: config.HarnessFx, Role: RoleCoordinator, PID: p.PID, PIDStart: p.Start, Ended: t0, EndReason: reasonExit}
	for name, tt := range map[string]struct {
		change func(*Record)
		want   bool
	}{
		"restarted":       {func(*Record) {}, true},
		"/clear":          {func(r *Record) { r.EndReason = "other" }, false},
		"stopped":         {func(r *Record) { r.EndReason = ReasonStopped }, false},
		"gone":            {func(r *Record) { r.EndReason = ReasonGone }, false},
		"no reason":       {func(r *Record) { r.EndReason = "" }, false},
		"PID reused":      {func(r *Record) { r.PIDStart = p.Start.Add(-time.Hour) }, false},
		"unknown process": {func(r *Record) { r.PID, r.PIDStart = 0, time.Time{} }, false},
		"Claude Code":     {func(r *Record) { r.Harness = config.HarnessClaudeCode }, false},
		"pi":              {func(r *Record) { r.Harness = config.HarnessPi }, false},
	} {
		r := base
		tt.change(&r)
		recs := []*Record{&r}
		if r.Restarted() != tt.want || r.Live() != tt.want {
			t.Errorf("%s: restarted %v, live %v, want %v", name, r.Restarted(), r.Live(), tt.want)
		}
		if got := Coordinator(recs) != nil; got != tt.want {
			t.Errorf("%s: a coordinator: %v, want %v", name, got, tt.want)
		}
		if got := ByProcess(recs, p) != nil; got != tt.want {
			t.Errorf("%s: found by its process: %v, want %v", name, got, tt.want)
		}
	}
	base.Ended, base.EndReason = time.Time{}, ""
	if base.Restarted() || !base.Live() {
		t.Error("a session without an end counts as restarted")
	}
}

func TestEndAfterRestart(t *testing.T) {
	for reason, want := range map[string]bool{reasonExit: false, "other": true, ReasonGone: true} {
		r := &Record{ID: "s", Harness: config.HarnessFx, PID: 1, Ended: t0, EndReason: reasonExit}
		later := t0.Add(time.Minute)
		if got := r.End(reason, later); got != want || r.EndReason != reason || r.Ended.Equal(later) != want {
			t.Errorf("%s: %v, %+v", reason, got, r)
		}
		if reason != reasonExit && r.End("quit", later) {
			t.Errorf("%s: ended again", reason)
		}
	}
}

func TestSweepKeepsRestarted(t *testing.T) {
	dir, p := newTask(t), self(t)
	putRestarted(t, dir, "s", p)
	if recs := list(t, dir); !recs[0].Live() || recs[0].EndReason != reasonExit {
		t.Errorf("%+v", recs[0])
	}
	put(t, dir, "new", t0, p)
	if holder := claim(t, dir, "new"); holder != "s" {
		t.Errorf("the role is held by %q", holder)
	}

	// The process has moved on to another conversation.
	if err := EndStale(dir, "fix-foo", "new", p); err != nil {
		t.Fatal(err)
	}
	if r := load(t, dir, "s"); r.Live() || r.EndReason != ReasonGone {
		t.Errorf("replaced: %+v", r)
	}
	if got, want := ended(t, dir), []string{`s {"reason":"gone"}`}; !slices.Equal(got, want) {
		t.Errorf("events %q, want %q", got, want)
	}
}

func TestStopRestarted(t *testing.T) {
	testutil.Env(t)
	dir := newTask(t)
	c := start(t, obedient)
	putRestarted(t, dir, "s", c.Proc)
	wantResult(t, stop(t, dir, StopOptions{}), "s", "", "", "")
	if c.running() {
		t.Error("the process still runs")
	}
	if r := load(t, dir, "s"); r.Live() || r.EndReason != ReasonStopped {
		t.Errorf("%+v", r)
	}
	wantLogged(t, dir, `session.ended s {"reason":"stopped"}`)
	wantResult(t, stop(t, dir, StopOptions{}), "", "", "", "")

	// Without a way to tell, only --force ends it.
	c = start(t, obedient)
	putRestarted(t, dir, "s2", c.Proc)
	stubChecks(t, c.PID, fails)
	wantResult(t, stop(t, dir, StopOptions{}), "", "", "s2", "")
	wantResult(t, stop(t, dir, StopOptions{Force: true}), "", "s2", "", "")
	if !c.running() {
		t.Error("it was signaled")
	}
}
