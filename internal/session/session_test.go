package session

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/procx"
)

var t0 = time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)

func newTask(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".mh"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// self is a process that lives as long as the test.
func self(t *testing.T) procx.Proc {
	t.Helper()
	p, err := procx.Get(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// put saves a running record of p, or of a dead process if p is zero.
func put(t *testing.T, dir, id string, started time.Time, p procx.Proc) {
	t.Helper()
	if p.PID == 0 {
		// Our own PID, reused since: unlike a reaped child's, it can't come back to life.
		p = procx.Proc{PID: os.Getpid(), Start: t0.AddDate(-1, 0, 0)}
	}
	err := Update(dir, id, func(r *Record, _ bool) (bool, error) {
		r.Started, r.PID, r.PIDStart = started, p.PID, p.Start
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T, dir, id string) *Record {
	t.Helper()
	r, err := Load(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func list(t *testing.T, dir string) []*Record {
	t.Helper()
	recs, err := List(dir, "fix-foo")
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

func ids(recs []*Record) string {
	var s []string
	for _, r := range recs {
		s = append(s, r.ID)
	}
	return strings.Join(s, " ")
}

// ended returns "<session> <data>" for each event, all of which must be session.ended.
func ended(t *testing.T, dir string) []string {
	t.Helper()
	l, err := events.Read(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	var s []string
	for _, ev := range l.Events {
		if ev.Type != events.SessionEnded || ev.Task != "fix-foo" {
			t.Errorf("unexpected event %+v", ev)
		}
		s = append(s, ev.Session+" "+string(ev.Data))
	}
	slices.Sort(s)
	return s
}

func raw(t *testing.T, dir, id, content string) {
	t.Helper()
	if err := os.MkdirAll(folder(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder(dir), id+ext), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCreateAndRefresh(t *testing.T) {
	dir := newTask(t)
	want := Record{
		ID: "5f0c-a.b_1", Harness: "claude-code", Role: "coordinator", MHLaunched: true,
		Started: t0, Source: "startup", Transcript: "/t/5f0c.jsonl", Cwd: "/t", PID: 41234, PIDStart: t0.Add(-1500 * time.Millisecond),
		TmuxPane: "%12", Activity: Idle, ActivitySince: t0, RemindedPhase: "design",
	}
	err := Update(dir, want.ID, func(r *Record, exists bool) (bool, error) {
		if exists || !reflect.DeepEqual(*r, Record{ID: want.ID}) {
			t.Errorf("new record: exists %v, %+v", exists, r)
		}
		*r = want
		r.ID = "ignored"
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := load(t, dir, want.ID); !reflect.DeepEqual(*got, want) {
		t.Errorf("got  %+v\nwant %+v", *got, want)
	}
	b, err := os.ReadFile(filepath.Join(folder(dir), want.ID+ext))
	if err != nil || !strings.HasPrefix(string(b), "id = \"5f0c-a.b_1\"\n") || strings.Contains(string(b), "[") {
		t.Errorf("not a flat file: %v\n%s", err, b)
	}

	err = Update(dir, want.ID, func(r *Record, exists bool) (bool, error) {
		if !exists {
			t.Error("the record is missing")
		}
		r.Source = "compact"
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want.Source = "compact"
	if got := load(t, dir, want.ID); !reflect.DeepEqual(*got, want) {
		t.Errorf("refreshed: got %+v\nwant %+v", *got, want)
	}

	failed := errors.New("failed")
	for _, res := range []error{nil, failed} {
		err := Update(dir, want.ID, func(r *Record, _ bool) (bool, error) {
			r.Source = "changed"
			return res != nil, res
		})
		if !errors.Is(err, res) {
			t.Errorf("got %v, want %v", err, res)
		}
		if got := load(t, dir, want.ID); got.Source != "compact" {
			t.Errorf("fn returned %v, and the record was saved", res)
		}
	}
}

func TestStartedIsFilledIn(t *testing.T) {
	dir := newTask(t)
	if err := Update(dir, "s", func(*Record, bool) (bool, error) { return true, nil }); err != nil {
		t.Fatal(err)
	}
	if r := load(t, dir, "s"); time.Since(r.Started).Abs() > time.Minute {
		t.Errorf("started %v", r.Started)
	}
}

func TestEndAndRevive(t *testing.T) {
	r := &Record{ID: "s", Started: t0}
	if !r.Live() {
		t.Error("PID 0 isn't live")
	}
	if !r.End("exit", t0) || r.Live() {
		t.Error("didn't end")
	}
	if r.End(ReasonGone, t0.Add(time.Hour)) || r.EndReason != "exit" || !r.Ended.Equal(t0) {
		t.Errorf("ended twice: %+v", r)
	}
	r.Ended, r.EndReason = time.Time{}, ""
	if !r.Live() {
		t.Error("not live after a revival")
	}
}

func TestSetActivity(t *testing.T) {
	r := &Record{}
	if !r.SetActivity(Working, t0) || r.SetActivity(Working, t0.Add(time.Minute)) {
		t.Error("wrong change report")
	}
	if r.Activity != Working || !r.ActivitySince.Equal(t0) {
		t.Errorf("%+v", r)
	}
}

func TestLive(t *testing.T) {
	p := self(t)
	for _, tt := range []struct {
		name string
		r    Record
		want bool
	}{
		{"running", Record{PID: p.PID, PIDStart: p.Start}, true},
		{"ended", Record{PID: p.PID, PIDStart: p.Start, Ended: t0}, false},
		{"reused PID", Record{PID: p.PID, PIDStart: p.Start.Add(-time.Hour)}, false},
		{"unknown PID", Record{}, true},
		{"unknown PID, ended", Record{Ended: t0}, false},
	} {
		if got := tt.r.Live(); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestBadIDs(t *testing.T) {
	dir := newTask(t)
	for _, id := range []string{"", ".", "..", ".hidden", "a/b", "../x", `a\b`, "a b", "a\n", "é"} {
		if _, err := Load(dir, id); err == nil || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Load(%q): %v", id, err)
		}
		if err := Update(dir, id, func(*Record, bool) (bool, error) { return true, nil }); err == nil {
			t.Errorf("Update(%q) succeeded", id)
		}
	}
	if _, err := os.Stat(folder(dir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("sessions/ was created: %v", err)
	}
}

func TestIDsLikeFlags(t *testing.T) {
	dir := newTask(t)
	for _, id := range []string{"-x", "_x", "--"} {
		put(t, dir, id, t0, self(t))
		if r, err := Load(dir, id); err != nil || r.ID != id {
			t.Errorf("Load(%q): %+v, %v", id, r, err)
		}
	}
	if recs, err := All(dir); err != nil || len(recs) != 3 {
		t.Errorf("All: %d records, %v", len(recs), err)
	}
}

func TestCorruptRecord(t *testing.T) {
	dir := newTask(t)
	raw(t, dir, "bad", "id = \"bad\nstarted")
	raw(t, dir, "empty", "")
	put(t, dir, "good", t0, self(t))
	for _, id := range []string{"bad", "empty", "none"} {
		if _, err := Load(dir, id); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Load(%s): %v, want fs.ErrNotExist", id, err)
		}
	}
	if got := ids(list(t, dir)); got != "good" {
		t.Errorf("listed %q", got)
	}
	err := Update(dir, "bad", func(r *Record, exists bool) (bool, error) {
		if exists {
			t.Error("a corrupt record exists")
		}
		r.Started = t0.Add(time.Hour)
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(list(t, dir)); got != "bad good" {
		t.Errorf("listed %q", got)
	}
}

func TestListCreatesNothing(t *testing.T) {
	for name, dir := range map[string]string{"no sessions": newTask(t), "unmanaged": t.TempDir()} {
		if recs := list(t, dir); len(recs) != 0 {
			t.Errorf("%s: %v", name, recs)
		}
		if err := EndStale(dir, "fix-foo", "s", self(t)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Stat(folder(dir)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: sessions/ was created: %v", name, err)
		}
	}

	// With nothing to end, List doesn't take the lock either.
	dir := newTask(t)
	put(t, dir, "s", t0, self(t))
	lock := filepath.Join(folder(dir), lockName)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	list(t, dir)
	if _, err := os.Stat(lock); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("List locked: %v", err)
	}
}

func TestNeverCreatesMeta(t *testing.T) {
	dir := t.TempDir()
	if err := Update(dir, "s", func(*Record, bool) (bool, error) { return true, nil }); err == nil {
		t.Error("Update succeeded")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("created %v", entries)
	}
}

func TestSweep(t *testing.T) {
	dir := newTask(t)
	put(t, dir, "live", t0, self(t))
	put(t, dir, "dead", t0.Add(time.Hour), procx.Proc{})
	put(t, dir, "dead2", t0.Add(2*time.Hour), procx.Proc{})
	raw(t, dir, "unknown", "started = 2026-12-20T17:00:00Z\n")
	raw(t, dir, "over", "started = 2026-12-20T16:00:00Z\nended = 2026-12-20T16:30:00Z\nend_reason = \"exit\"\npid = 1\n")

	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			recs, err := List(dir, "fix-foo")
			if err != nil {
				t.Error(err)
			}
			if got := ids(recs); got != "dead2 dead live unknown over" {
				t.Errorf("listed %q", got)
			}
			for _, r := range recs {
				if want := r.ID == "live" || r.ID == "unknown"; r.Ended.IsZero() != want {
					t.Errorf("%s: ended %v", r.ID, r.Ended)
				}
			}
		})
	}
	wg.Wait()
	want := []string{`dead {"reason":"gone"}`, `dead2 {"reason":"gone"}`}
	if got := ended(t, dir); !slices.Equal(got, want) {
		t.Errorf("events %q, want %q", got, want)
	}
	if r := load(t, dir, "dead"); r.EndReason != ReasonGone || time.Since(r.Ended).Abs() > time.Minute {
		t.Errorf("%+v", r)
	}
	if r := load(t, dir, "over"); r.EndReason != "exit" {
		t.Errorf("%+v", r)
	}
}

func TestSweepAfterRevival(t *testing.T) {
	dir := newTask(t)
	put(t, dir, "s", t0, procx.Proc{})
	list(t, dir)
	err := Update(dir, "s", func(r *Record, _ bool) (bool, error) {
		p := self(t)
		r.Ended, r.EndReason, r.PID, r.PIDStart = time.Time{}, "", p.PID, p.Start
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if recs := list(t, dir); !recs[0].Live() || len(ended(t, dir)) != 1 {
		t.Errorf("%+v, events %q", recs[0], ended(t, dir))
	}
}

func TestSweepWithoutWriteAccess(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores permissions")
	}
	dir := newTask(t)
	put(t, dir, "s", t0, procx.Proc{})
	if err := os.Chmod(folder(dir), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(folder(dir), 0o755) })
	recs, err := List(dir, "fix-foo")
	if err == nil || ids(recs) != "s" || recs[0].Live() {
		t.Errorf("got %q, %v; want the dead record and an error", ids(recs), err)
	}
	if got := ended(t, dir); len(got) != 0 {
		t.Errorf("logged %q for a record that wasn't saved", got)
	}
}

func TestEndStale(t *testing.T) {
	dir, p := newTask(t), self(t)
	put(t, dir, "old", t0, p)
	put(t, dir, "new", t0, p)
	put(t, dir, "dead", t0, procx.Proc{})
	put(t, dir, "other", t0, procx.Proc{PID: os.Getppid(), Start: parentStart(t)})
	raw(t, dir, "unknown", "started = 2026-12-20T17:00:00Z\n")

	if err := EndStale(dir, "fix-foo", "new", procx.Proc{}); err != nil {
		t.Fatal(err)
	}
	if got, want := ended(t, dir), []string{`dead {"reason":"gone"}`}; !slices.Equal(got, want) {
		t.Errorf("unknown process: events %q, want %q", got, want)
	}

	p.Start = p.Start.Add(time.Second) // within the tolerance
	for range 2 {
		if err := EndStale(dir, "fix-foo", "new", p); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := ended(t, dir), []string{`dead {"reason":"gone"}`, `old {"reason":"gone"}`}; !slices.Equal(got, want) {
		t.Errorf("events %q, want %q", got, want)
	}
	for id, live := range map[string]bool{"old": false, "new": true, "other": true, "unknown": true} {
		if r := load(t, dir, id); r.Live() != live {
			t.Errorf("%s: live %v, want %v", id, r.Live(), live)
		}
	}
}

func parentStart(t *testing.T) time.Time {
	t.Helper()
	p, err := procx.Get(os.Getppid())
	if err != nil {
		t.Fatal(err)
	}
	return p.Start
}

func TestConcurrentUpdates(t *testing.T) {
	dir := newTask(t)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			err := Update(dir, "s", func(r *Record, _ bool) (bool, error) {
				r.Transcript += fmt.Sprintf("%d;", i)
				return true, nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if r := load(t, dir, "s"); strings.Count(r.Transcript, ";") != 20 {
		t.Errorf("lost updates: %q", r.Transcript)
	}
}

func TestMarkRolesChanged(t *testing.T) {
	dir := newTask(t)
	mark := func(caller procx.Proc, wantID string, wantSelf bool) {
		t.Helper()
		c, self, err := MarkRolesChanged(dir, caller)
		if err != nil || self != wantSelf || (c != nil) != (wantID != "") || c != nil && c.ID != wantID {
			t.Errorf("got %+v, %v, %v; want %q, %v", c, self, err, wantID, wantSelf)
		}
	}
	// wantMarked checks which sessions are marked, and that nothing else
	// changed, then clears the marks.
	before := map[string]Record{}
	wantMarked := func(want string) {
		t.Helper()
		recs, err := All(dir)
		if err != nil {
			t.Fatal(err)
		}
		var marked []*Record
		for _, r := range recs {
			if r.RolesChanged {
				marked = append(marked, r)
			}
			r.RolesChanged = false
			if *r != before[r.ID] {
				t.Errorf("%s changed to %+v, was %+v", r.ID, *r, before[r.ID])
			}
			if err := write(dir, r); err != nil {
				t.Fatal(err)
			}
		}
		if got := ids(marked); got != want {
			t.Errorf("marked %q, want %q", got, want)
		}
	}
	add := func(id, role string, started time.Time, p procx.Proc, change func(r *Record)) {
		t.Helper()
		put(t, dir, id, started, p)
		err := Update(dir, id, func(r *Record, _ bool) (bool, error) {
			r.Role, r.ActivitySince = role, started
			change(r)
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		before[id] = *load(t, dir, id)
	}
	running := func(*Record) {}
	ended := func(r *Record) { r.End("prompt_input_exit", r.Started.Add(time.Minute)) }

	mark(procx.Proc{}, "", false)
	if _, err := os.Stat(folder(dir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("without sessions, the folder is there: %v", err)
	}
	add("other", RoleExtra, t0.Add(5*time.Hour), self(t), running)
	add("none", "", t0.Add(4*time.Hour), self(t), ended)
	mark(self(t), "", false)
	wantMarked("")

	add("dead", RoleCoordinator, t0.Add(3*time.Hour), procx.Proc{}, running)
	add("agy", RoleCoordinator, t0.Add(time.Hour), procx.Proc{}, func(r *Record) {
		ended(r)
		r.Harness, r.ActivitySince = "agy", t0.Add(4*time.Hour)
	})
	add("old", RoleCoordinator, t0, procx.Proc{}, ended)
	mark(procx.Proc{}, "", false)
	wantMarked("dead agy old")
	mark(self(t), "", false) // an extra session ran the command
	wantMarked("dead agy old")

	// The last active session of the caller's process is the caller, not the ones
	// before it, whether or not mh saw their end.
	delete(before, "other")
	if err := os.Remove(filepath.Join(folder(dir), "other"+ext)); err != nil {
		t.Fatal(err)
	}
	add("cleared", RoleCoordinator, t0.Add(5*time.Hour), self(t), ended)
	add("missed", RoleCoordinator, t0.Add(6*time.Hour), self(t), running)
	add("coord", RoleCoordinator, t0.Add(2*time.Hour), self(t), func(r *Record) { r.ActivitySince = t0.Add(7 * time.Hour) })
	mark(self(t), "coord", true)
	wantMarked("missed cleared dead agy old")
	add("missed", RoleCoordinator, t0.Add(6*time.Hour), self(t), ended)
	mark(procx.Proc{}, "coord", false)
	mark(procx.Proc{}, "coord", false)
	order := func() string {
		t.Helper()
		recs, err := All(dir)
		if err != nil {
			t.Fatal(err)
		}
		return ids(Previous(recs, ""))
	}
	if got, want := order(), "coord missed cleared agy dead old"; got != want {
		t.Errorf("order with marks %q, want %q", got, want)
	}
	wantMarked("missed cleared dead coord agy old")

	// An unknown process isn't the caller, whose own is unknown too.
	raw(t, dir, "coord", "role = \"coordinator\"\nstarted = 2026-12-20T18:00:00Z\n")
	mark(procx.Proc{}, "coord", false)
	if !load(t, dir, "coord").RolesChanged {
		t.Error("a session with an unknown process isn't marked")
	}
}

// The caller is told by the command, whether or not its earlier sessions can be marked.
func TestMarkRolesChangedFails(t *testing.T) {
	dir := newTask(t)
	put(t, dir, "coord", t0, self(t))
	setRole(t, dir, "coord", RoleCoordinator)
	lock := filepath.Join(folder(dir), lockName)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(lock, 0o755); err != nil {
		t.Fatal(err)
	}
	if c, own, err := MarkRolesChanged(dir, self(t)); c == nil || !own || err != nil {
		t.Errorf("nothing to mark: %+v, %v, %v", c, own, err)
	}
	raw(t, dir, "old", "role = \"coordinator\"\nstarted = 2026-12-20T18:00:00Z\nended = 2026-12-20T19:00:00Z\n")
	if c, own, err := MarkRolesChanged(dir, self(t)); c == nil || !own || err == nil {
		t.Errorf("no lock: %+v, %v, %v", c, own, err)
	}
}
