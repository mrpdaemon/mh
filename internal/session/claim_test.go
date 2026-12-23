package session

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/procx"
)

func setRole(t *testing.T, dir, id, role string) {
	t.Helper()
	err := Update(dir, id, func(r *Record, _ bool) (bool, error) {
		r.Role = role
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// logged returns "<type> <session> <data>" for each event, in order.
func logged(t *testing.T, dir string) []string {
	t.Helper()
	l, err := events.Read(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	var s []string
	for _, ev := range l.Events {
		if ev.Task != "fix-foo" {
			t.Errorf("wrong task in %+v", ev)
		}
		s = append(s, fmt.Sprintf("%s %s %s", ev.Type, ev.Session, ev.Data))
	}
	return s
}

func wantLogged(t *testing.T, dir string, want ...string) {
	t.Helper()
	if got := logged(t, dir); !slices.Equal(got, want) {
		t.Errorf("events %q, want %q", got, want)
	}
}

func TestLiveSessions(t *testing.T) {
	dir := newTask(t)
	put(t, dir, "old", t0, self(t))
	put(t, dir, "new", t0.Add(time.Hour), self(t))
	put(t, dir, "dead", t0.Add(2*time.Hour), procx.Proc{})
	raw(t, dir, "unknown", "started = 2026-12-20T17:00:00Z\n")
	raw(t, dir, "over", "started = 2026-12-20T16:00:00Z\nended = 2026-12-20T16:30:00Z\n")

	// Inside Update, where taking the lock would hang.
	err := Update(dir, "new", func(*Record, bool) (bool, error) {
		live, err := Live(dir)
		if got := ids(live); err != nil || got != "new old unknown" {
			t.Errorf("live %q, %v", got, err)
		}
		all, err := All(dir)
		if got := ids(all); err != nil || got != "dead new old unknown over" {
			t.Errorf("all %q, %v", got, err)
		}
		return false, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if r := load(t, dir, "dead"); !r.Ended.IsZero() {
		t.Error("the dead session was ended")
	}
	wantLogged(t, dir)

	if live, err := Live(newTask(t)); err != nil || len(live) != 0 {
		t.Errorf("no sessions: %v, %v", live, err)
	}
}

func TestCoordinatorAndHolder(t *testing.T) {
	p := self(t)
	recs := []*Record{
		{ID: "extra", Role: RoleExtra, PID: p.PID, PIDStart: p.Start},
		{ID: "ended", Role: RoleCoordinator, Ended: t0},
		{ID: "dead", Role: RoleCoordinator, PID: p.PID, PIDStart: t0.AddDate(-1, 0, 0)},
		{ID: "newer", Role: RoleCoordinator, PID: p.PID, PIDStart: p.Start},
		{ID: "older", Role: RoleCoordinator},
	}
	if r := Coordinator(recs); r == nil || r.ID != "newer" {
		t.Errorf("coordinator %+v", r)
	}
	if r := Coordinator(recs[:3]); r != nil {
		t.Errorf("coordinator %+v, want none", r)
	}
	for id, want := range map[string]string{"newer": "older", "older": "newer", "extra": "newer"} {
		if r := Holder(recs, id); r == nil || r.ID != want {
			t.Errorf("holder for %s: %+v, want %s", id, r, want)
		}
	}
	if r := Holder(recs[:4], "newer"); r != nil {
		t.Errorf("newer is held by %s", r.ID)
	}
}

func TestPrevious(t *testing.T) {
	recs := []*Record{
		{ID: "me", Role: RoleCoordinator, ActivitySince: t0.Add(9 * time.Hour)},
		{ID: "a", Role: RoleCoordinator, Started: t0.Add(2 * time.Hour), Ended: t0.Add(8 * time.Hour), ActivitySince: t0.Add(2 * time.Hour)},
		{ID: "x", Role: RoleExtra, ActivitySince: t0.Add(7 * time.Hour)},
		{ID: "resumed", Role: RoleCoordinator, Started: t0, Ended: t0.Add(6 * time.Hour), ActivitySince: t0.Add(5 * time.Hour)},
	}
	if got := ids(Previous(recs, "me")); got != "resumed a" {
		t.Errorf("got %q", got)
	}
	if got := ids(Previous(recs, "")); got != "me resumed a" {
		t.Errorf("without except: got %q", got)
	}
	if got := ids(recs); got != "me a x resumed" {
		t.Errorf("the argument was reordered: %q", got)
	}
}

func TestByProcess(t *testing.T) {
	p := procx.Proc{PID: 41234, Start: t0}
	recs := []*Record{
		{ID: "unknown"},
		{ID: "ended", PID: p.PID, PIDStart: t0, Ended: t0},
		{ID: "reused", PID: p.PID, PIDStart: t0.Add(-time.Hour)},
		{ID: "it", PID: p.PID, PIDStart: t0.Add(time.Second)},
	}
	if r := ByProcess(recs, p); r == nil || r.ID != "it" {
		t.Errorf("got %+v", r)
	}
	if r := ByProcess(recs[:3], p); r != nil {
		t.Errorf("got %s, want none", r.ID)
	}
	if r := ByProcess(recs, procx.Proc{}); r != nil {
		t.Errorf("the zero Proc gives %s", r.ID)
	}

	// Another one whose end mh missed, in either order.
	recs[3].ActivitySince = t0.Add(time.Hour)
	replaced := &Record{ID: "replaced", PID: p.PID, PIDStart: t0, ActivitySince: t0.Add(time.Minute)}
	for _, recs := range [][]*Record{{recs[3], replaced}, {replaced, recs[3]}} {
		if r := ByProcess(recs, p); r == nil || r.ID != "it" {
			t.Errorf("with a replaced session: got %+v", r)
		}
	}
}

func claim(t *testing.T, dir, id string) string {
	t.Helper()
	holder, err := Claim(dir, "fix-foo", id)
	if err != nil {
		t.Fatal(err)
	}
	if holder == nil {
		return ""
	}
	return holder.ID
}

func TestClaim(t *testing.T) {
	const aClaimed = `session.claimed a {"role":"coordinator"}`
	dir := newTask(t)
	put(t, dir, "a", t0, self(t))
	put(t, dir, "b", t0, self(t))
	for range 2 {
		if holder := claim(t, dir, "a"); holder != "" || load(t, dir, "a").Role != RoleCoordinator {
			t.Errorf("a: held by %q, role %q", holder, load(t, dir, "a").Role)
		}
	}
	wantLogged(t, dir, aClaimed)
	for range 2 {
		if holder := claim(t, dir, "b"); holder != "a" || load(t, dir, "b").Role != RoleExtra {
			t.Errorf("b: held by %q, role %q", holder, load(t, dir, "b").Role)
		}
	}
	wantLogged(t, dir, aClaimed)

	put(t, dir, "a", t0, procx.Proc{}) // dies
	if holder := claim(t, dir, "b"); holder != "" || load(t, dir, "b").Role != RoleCoordinator {
		t.Errorf("after a died: b held by %q, role %q", holder, load(t, dir, "b").Role)
	}
	wantLogged(t, dir, aClaimed, `session.claimed b {"role":"coordinator"}`)
}

func TestClaimUnknownPIDHolds(t *testing.T) {
	dir := newTask(t)
	raw(t, dir, "a", "started = 2026-12-20T17:00:00Z\nrole = \"coordinator\"\n")
	put(t, dir, "b", t0, self(t))
	if holder := claim(t, dir, "b"); holder != "a" {
		t.Errorf("held by %q, want a", holder)
	}
}

func TestClaimErrors(t *testing.T) {
	dir := newTask(t)
	if _, err := Claim(dir, "fix-foo", "none"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("no record: %v", err)
	}
	if _, err := Claim(dir, "fix-foo", "../x"); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("bad ID: %v", err)
	}
	if _, err := Load(dir, "none"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Claim created a record: %v", err)
	}

	if os.Getuid() == 0 {
		t.Skip("root ignores permissions")
	}
	put(t, dir, "a", t0, self(t))
	put(t, dir, "b", t0, self(t))
	setRole(t, dir, "a", RoleCoordinator)
	if err := os.Chmod(folder(dir), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(folder(dir), 0o755) })
	if holder, err := Claim(dir, "fix-foo", "b"); err == nil || holder == nil || holder.ID != "a" {
		t.Errorf("can't save: got %+v, %v; want a and an error", holder, err)
	}
}

func TestConcurrentClaims(t *testing.T) {
	dir := newTask(t)
	const n = 16
	for i := range n {
		put(t, dir, fmt.Sprintf("s%d", i), t0, self(t))
	}
	holders := make([]string, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			holder, err := Claim(dir, "fix-foo", fmt.Sprintf("s%d", i))
			if err != nil {
				t.Error(err)
			} else if holder != nil {
				holders[i] = holder.ID
			}
		})
	}
	wg.Wait()
	winner := Coordinator(list(t, dir))
	if winner == nil {
		t.Fatal("no coordinator")
	}
	for i, holder := range holders {
		id, role := fmt.Sprintf("s%d", i), load(t, dir, fmt.Sprintf("s%d", i)).Role
		if id == winner.ID && holder == "" {
			continue
		}
		if holder != winner.ID || role != RoleExtra {
			t.Errorf("%s: held by %q, role %q; the winner is %s", id, holder, role, winner.ID)
		}
	}
	wantLogged(t, dir, `session.claimed `+winner.ID+` {"role":"coordinator"}`)
}

func TestNotice(t *testing.T) {
	for _, tt := range []struct {
		name     string
		holder   *Record
		has, not []string
	}{
		{"known", &Record{PID: 41234, TmuxPane: "%12"}, []string{"`fix-foo` (process 41234, tmux pane %12).", "`mh task stop fix-foo` ends it"}, nil},
		{"no pane", &Record{PID: 41234}, []string{"(process 41234)."}, []string{"pane"}},
		{"no PID", &Record{}, []string{"live for the mh task `fix-foo`."}, []string{"process", "("}},
		{"ended", nil, []string{"has ended since"}, []string{"is live", "task stop"}},
	} {
		notice := Notice("fix-foo", tt.holder)
		if got, want := RoleNotice("fix-foo", tt.holder), "`/mh:new-task`"; !strings.HasPrefix(got, notice) || !strings.Contains(got, want) || strings.Contains(notice, want) {
			t.Errorf("%s: role notice %q", tt.name, got)
		}
		for _, s := range append(tt.has, "Don't coordinate this task or edit its files.", "`mh task run fix-foo`") {
			if !strings.Contains(notice, s) {
				t.Errorf("%s: no %q in %q", tt.name, s, notice)
			}
		}
		for _, s := range tt.not {
			if strings.Contains(notice, s) {
				t.Errorf("%s: %q in %q", tt.name, s, notice)
			}
		}
	}
}
