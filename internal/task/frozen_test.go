package task

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
)

func TestFreeze(t *testing.T) {
	f := newFixture(t, "")
	dir := f.new(NewOptions{Name: "t1"}).Dir
	if m, err := ReadFrozen(dir); m != nil || err != nil {
		t.Errorf("without a mark: %+v, %v", m, err)
	}
	if err := CheckFrozen(dir, "t1"); err != nil {
		t.Errorf("without a mark: %v", err)
	}
	if m, err := Unfreeze(dir, "t1"); m != nil || err != nil {
		t.Errorf("unfreezing without a mark: %+v, %v", m, err)
	}
	if _, err := SetFrozenNote(dir, "t1", "x"); err == nil || err.Error() != "t1 isn't frozen" {
		t.Errorf("a note without a mark: %v", err)
	}

	if _, err := SetWindDown(dir, "t1", time.Now()); err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, 12, 20, 18, 2, 3, 123456789, time.FixedZone("", 3600))
	check := func(what, note string, m Frozen, err error) {
		t.Helper()
		if err != nil || !m.Since.Equal(since.Truncate(time.Millisecond)) || m.Note != note {
			t.Errorf("%s: %+v, %v", what, m, err)
		}
		if read, err := ReadFrozen(dir); err != nil || *read != m {
			t.Errorf("%s: read %+v, %v", what, read, err)
		}
		if exists(windDownPath(dir)) {
			t.Errorf("%s: the wind-down's mark is there", what)
		}
	}
	const note = `waits for "the" API`
	m, err := Freeze(dir, "t1", note, since)
	check("freeze", note, m, err)
	m, err = Freeze(dir, "t1", "another", since.Add(time.Hour))
	check("freeze again", note, m, err)
	m, err = SetFrozenNote(dir, "t1", note)
	check("the same note", note, m, err)
	m, err = SetFrozenNote(dir, "t1", "")
	check("no note", "", m, err)

	if removed, err := Unfreeze(dir, "t1"); err != nil || removed == nil || *removed != m {
		t.Errorf("unfreeze: %+v, %v", removed, err)
	}
	if err := CheckWindDown(dir, "t1"); err != nil {
		t.Errorf("after unfreezing: %v", err)
	}

	evs := logged(t, dir)
	want := []string{events.TaskCreated, events.WindDownStarted, events.TaskFrozen, events.TaskFrozen, events.TaskUnfrozen}
	if got := typesOf(evs); !slices.Equal(got, want) {
		t.Fatalf("types %v, want %v", got, want)
	}
	const at = `{"since":"2026-12-20T17:02:03.123Z"`
	if got, want := string(evs[2].Data)+string(evs[3].Data)+string(evs[4].Data), at+`,"note":"waits for \"the\" API"}`+at+`,"note":""}`+at+`}`; got != want {
		t.Errorf("data %s, want %s", got, want)
	}
}

func TestFrozenLongNote(t *testing.T) {
	f := newFixture(t, "")
	dir := f.new(NewOptions{Name: "t1"}).Dir
	note := strings.Repeat("x", 2*events.MaxLine)
	if m, err := Freeze(dir, "t1", note, time.Now()); err != nil || m.Note != note {
		t.Errorf("note of %d bytes, %v", len(m.Note), err)
	}
	evs := logged(t, dir)
	if d := dataOf[events.TaskFrozenData](t, evs[len(evs)-1]); d.Since.IsZero() || len(d.Note) != maxFrozenNote || !strings.HasSuffix(d.Note, "x…") {
		t.Errorf("event since %v with a note of %d bytes", d.Since, len(d.Note))
	}
}

// A crash while freezing can leave both marks: the frozen one counts.
func TestFrozenWindingDown(t *testing.T) {
	f := newFixture(t, "")
	dir := f.new(NewOptions{Name: "t1"}).Dir
	for _, content := range []string{"since = 2026-12-20T18:00:00Z\n", "since = ["} {
		if _, err := Freeze(dir, "t1", "", time.Now()); err != nil {
			t.Fatal(err)
		}
		writeFile(t, windDownPath(dir), content)
		if err := CheckWindDown(dir, "t1"); err == nil || !strings.HasPrefix(err.Error(), "t1 is frozen since ") {
			t.Errorf("%q: %v", content, err)
		}
		if m, err := Unfreeze(dir, "t1"); m == nil || err != nil {
			t.Errorf("%q: unfreeze: %+v, %v", content, m, err)
		}
		if exists(windDownPath(dir)) || exists(frozenPath(dir)) {
			t.Errorf("%q: a mark is left", content)
		}
	}
}

// Only Unfreeze removes the wind-down's mark of a frozen task.
func TestFrozenKeepsWindDown(t *testing.T) {
	f := newFixture(t, "")
	dir := f.new(NewOptions{Name: "t1"}).Dir
	for _, frozen := range []string{"since = 2026-12-20T18:00:00Z\n", "since = ["} {
		writeFile(t, frozenPath(dir), frozen)
		writeFile(t, windDownPath(dir), "since = 2026-12-20T17:00:00Z\n")
		if lifted, err := LiftWindDown(dir, "t1", events.LiftedByUp); lifted || err != nil || !exists(windDownPath(dir)) {
			t.Errorf("%q: lifted %v, %v", frozen, lifted, err)
		}
		if m, err := Unfreeze(dir, "t1"); m == nil || err != nil || exists(windDownPath(dir)) {
			t.Errorf("%q: unfreeze: %+v, %v", frozen, m, err)
		}
	}
	if got, want := typesOf(logged(t, dir)), []string{events.TaskCreated, events.TaskUnfrozen, events.TaskUnfrozen}; !slices.Equal(got, want) {
		t.Errorf("types %v, want %v", got, want)
	}
}

func TestFrozenUnreadable(t *testing.T) {
	f := newFixture(t, "")
	dir := f.new(NewOptions{Name: "t1"}).Dir
	for _, content := range []string{"", "since = ["} {
		writeFile(t, frozenPath(dir), content)
		for what, tc := range map[string]struct {
			err    error
			advice string
		}{
			"CheckFrozen":              {CheckFrozen(dir, "t1"), unfreezeAdvice("t1")},
			"CheckWindDown":            {CheckWindDown(dir, "t1"), unfreezeAdvice("t1")},
			"CheckWindDownForReviewer": {CheckWindDownForReviewer(dir, "t1"), reviewerAdvice},
		} {
			if tc.err == nil || !strings.HasPrefix(tc.err.Error(), "mh can't tell whether t1 is frozen, so it starts nothing in it: reading "+frozenPath(dir)+": ") ||
				!strings.HasSuffix(tc.err.Error(), ". "+tc.advice) {
				t.Errorf("%q: %s: %v", content, what, tc.err)
			}
		}
		if _, err := SetFrozenNote(dir, "t1", "x"); err == nil || !strings.Contains(err.Error(), FrozenName) {
			t.Errorf("%q: a note: %v", content, err)
		}
		if m, err := Unfreeze(dir, "t1"); err != nil || m == nil || *m != (Frozen{}) {
			t.Errorf("%q: unfreeze: %+v, %v", content, m, err)
		}
	}
	evs := logged(t, dir)
	if last := evs[len(evs)-1]; last.Type != events.TaskUnfrozen || string(last.Data) != "{}" {
		t.Errorf("event %s %s", last.Type, last.Data)
	}
	writeFile(t, frozenPath(dir), "")
	if m, err := Freeze(dir, "t1", "x", time.Now()); err != nil || m.Since.IsZero() || CheckFrozen(dir, "t1") == nil {
		t.Errorf("freeze over an unreadable mark: %+v, %v", m, err)
	}
}

func TestFreezeUnmanaged(t *testing.T) {
	dir := t.TempDir()
	if m, err := Freeze(dir, "t1", "", time.Now()); err == nil || !m.Since.IsZero() {
		t.Errorf("freeze: %+v, %v", m, err)
	}
	if exists(filepath.Join(dir, MetaDir)) {
		t.Errorf("the folder got a %s", MetaDir)
	}
}

func TestFrozenRefusal(t *testing.T) {
	f := newFixture(t, "")
	now := time.Now()
	const why = " (mh task freeze), so mh starts nothing in it. "
	const advice = "Only the user brings it back, with `mh task unfreeze t1` in another terminal"
	for _, tc := range []struct {
		name   string
		since  time.Time
		layout string
	}{{"today", now, "15:04"}, {"last-month", now.AddDate(0, -1, 0), "2006-01-02 15:04"}} {
		dir := f.new(NewOptions{Name: tc.name}).Dir
		if _, err := Freeze(dir, "t1", "a note", tc.since); err != nil {
			t.Fatal(err)
		}
		want := "t1 is frozen since " + tc.since.Local().Format(tc.layout) + why
		for what, got := range map[string]error{want + advice: CheckFrozen(dir, "t1"), want + reviewerAdvice: CheckWindDownForReviewer(dir, "t1")} {
			if got == nil || got.Error() != what {
				t.Errorf("%s: %v, want %s", tc.name, got, what)
			}
		}
		if got := CheckWindDown(dir, "t1"); got == nil || got.Error() != want+advice {
			t.Errorf("%s: %v", tc.name, got)
		}
		if got := CheckFrozen(dir, ""); got == nil || !strings.HasPrefix(got.Error(), tc.name+" is frozen ") {
			t.Errorf("%s without a name: %v", tc.name, got)
		}
	}
}

func TestFrozenRefusesWorktrees(t *testing.T) {
	f := newFixture(t, "")
	ctx := context.Background()
	dir := f.new(NewOptions{Name: "t1", Repos: []string{"app"}}).Dir
	if _, err := Freeze(dir, "t1", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	e := f.entry("t1")
	before, err := os.ReadFile(FilePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func() error{
		"add-repo": func() error { _, err := AddRepo(ctx, f.c, e, "lib", Stdio{}); return err },
		"add-worktree": func() error {
			_, err := AddWorktree(ctx, f.c, e, WorktreeOptions{Repo: "app", Name: "s2"}, Stdio{})
			return err
		},
		"add-branch": func() error {
			_, err := AddBranch(ctx, f.c, e, BranchOptions{Repo: "app", Name: "x"})
			return err
		},
		"new": func() error {
			_, err := New(ctx, f.l, NewOptions{Name: "t1", Repos: []string{"lib"}, Issues: []string{"ABC-1"}})
			return err
		},
	} {
		if err := call(); err == nil || !strings.HasPrefix(err.Error(), "t1 is frozen since ") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if after, _ := os.ReadFile(FilePath(dir)); string(after) != string(before) || exists(filepath.Join(dir, "lib")) || exists(filepath.Join(dir, "app-s2")) {
		t.Errorf("a refused command changed the task:\n%s", after)
	}
	if _, _, err := AddIssues(e, []string{"ABC-1"}); err != nil {
		t.Errorf("add-issue: %v", err)
	}
}
