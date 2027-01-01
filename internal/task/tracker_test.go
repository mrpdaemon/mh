package task

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestTrackerOf(t *testing.T) {
	linear, github, other := config.Tracker{Kind: "linear"}, config.Tracker{Kind: "none"}, config.Tracker{Kind: "linear", DefaultTeam: "XY"}
	c := &config.Config{
		Tracker:  linear,
		Trackers: map[string]*config.Tracker{"github": &github, "other": &other},
		Repos: map[string]*config.Repo{
			"plain": {}, "named": {Tracker: "default"}, "gh": {Tracker: "github"}, "gh2": {Tracker: "github"}, "other": {Tracker: "other"},
		},
	}
	byDefault := TrackerChoice{Name: "default", Tracker: linear, From: TrackerFromDefault}
	fromRepos := TrackerChoice{Name: "github", Tracker: github, From: TrackerFromRepos}
	mixed := func(names ...string) TrackerChoice {
		choice := byDefault
		choice.Mixed = names
		return choice
	}
	unknown := func(choice TrackerChoice) TrackerChoice {
		choice.Unknown = "old"
		return choice
	}
	for _, tc := range []struct {
		name    string
		tracker string
		repos   string
		want    TrackerChoice
		plain   bool
	}{
		{name: "no worktrees", want: byDefault, plain: true},
		{name: "a repo without the key", repos: "plain", want: byDefault, plain: true},
		{name: "the default by either form", repos: "plain named", want: byDefault, plain: true},
		{name: "one repo", repos: "gh", want: fromRepos},
		{name: "a repo with several worktrees", repos: "gh gh", want: fromRepos},
		{name: "repos that agree", repos: "gh gh2", want: fromRepos},
		{name: "a repo that's gone", repos: "gh gone", want: fromRepos},
		{name: "only repos that are gone", repos: "gone", want: byDefault, plain: true},
		{name: "a repo without the key counts", repos: "gh plain gh", want: mixed("default", "github")},
		{name: "named trackers differ", repos: "other gh", want: mixed("github", "other")},
		{name: "chosen", tracker: "other", repos: "gh", want: TrackerChoice{Name: "other", Tracker: other, From: TrackerFromTask}},
		{name: "chosen, with repos that differ", tracker: "github", repos: "gh plain", want: TrackerChoice{Name: "github", Tracker: github, From: TrackerFromTask}},
		{name: "the default chosen", tracker: "default", repos: "gh", want: TrackerChoice{Name: "default", Tracker: linear, From: TrackerFromTask}},
		{name: "chosen, then removed", tracker: "old", repos: "gh", want: unknown(fromRepos)},
		{name: "chosen, then removed, with repos that differ", tracker: "old", repos: "gh plain", want: unknown(mixed("default", "github"))},
		{name: "chosen, then removed, without repos", tracker: "old", want: unknown(byDefault)},
	} {
		f := &File{Tracker: tc.tracker}
		for _, r := range strings.Fields(tc.repos) {
			f.Worktrees = append(f.Worktrees, Worktree{Repo: r})
		}
		if got := TrackerOf(c, f); !reflect.DeepEqual(got, tc.want) || got.Plain() != tc.plain {
			t.Errorf("%s: %+v, plain %v\nwant %+v, plain %v", tc.name, got, got.Plain(), tc.want, tc.plain)
		}
	}
	review := &File{Type: tasktype.Review.Name, Tracker: "other", Worktrees: []Worktree{{Repo: "gh"}}}
	if got := TrackerOf(c, review); !reflect.DeepEqual(got, TrackerChoice{Tracker: config.Tracker{Kind: "none"}}) || !got.Plain() {
		t.Errorf("a type without a tracker: %+v", got)
	}
	if got := TrackerOf(c, nil); !reflect.DeepEqual(got, byDefault) || !got.Plain() {
		t.Errorf("without a task.toml: %+v", got)
	}
}

const twoTrackers = "tracker = \"github\"\n[trackers.github]\n[trackers.other]\nkind = \"linear\"\n" // follows [repos.lib]

func TestNewTracker(t *testing.T) {
	f := newFixture(t, twoTrackers)
	res := f.new(NewOptions{Name: "t1", Repos: []string{"lib"}})
	if res.Tracker.Name != "github" || res.Tracker.From != TrackerFromRepos {
		t.Errorf("by its repo: %+v", res.Tracker)
	}
	b, err := os.ReadFile(FilePath(res.Dir))
	if err != nil || strings.Contains(string(b), "tracker") {
		t.Errorf("recorded without a choice (%v):\n%s", err, b)
	}
	if ev := logged(t, res.Dir)[0]; strings.Contains(string(ev.Data), "tracker") {
		t.Errorf("task.created without a choice: %s", ev.Data)
	}
	res = f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	if !slices.Equal(res.Tracker.Mixed, []string{"default", "github"}) || res.Tracker.Name != "default" {
		t.Errorf("with another repo: %+v", res.Tracker)
	}
	_, err = New(context.Background(), f.l, NewOptions{Name: "t1", Issues: []string{"ABC-1"}, Tracker: "other"})
	if want := "--tracker other: " + FilePath(res.Dir) + " records no tracker; mh task tracker t1 --use other changes that (nothing was changed)"; err == nil || err.Error() != want {
		t.Errorf("another tracker for an existing task: %v\nwant %s", err, want)
	}
	if tf := f.entry("t1").File; tf.Tracker != "" || len(tf.Issues) > 0 {
		t.Errorf("a refused run changed the task: %+v", tf)
	}

	res = f.new(NewOptions{Name: "t2", Repos: []string{"lib"}, Tracker: "other"})
	if res.Tracker.Name != "other" || res.Tracker.From != TrackerFromTask || f.entry("t2").File.Tracker != "other" {
		t.Errorf("chosen: %+v", res.Tracker)
	}
	if d := dataOf[events.TaskCreatedData](t, logged(t, res.Dir)[0]); d.Tracker != "other" {
		t.Errorf("task.created %+v", d)
	}
	for _, tracker := range []string{"", "other"} {
		if res = f.new(NewOptions{Name: "t2", Tracker: tracker}); res.Created || res.Tracker.Name != "other" {
			t.Errorf("again with %q: %+v", tracker, res)
		}
	}
	if _, err := New(context.Background(), f.l, NewOptions{Name: "t2", Tracker: "default"}); err == nil || !strings.Contains(err.Error(), `records tracker "other"; `) {
		t.Errorf("another tracker than the recorded one: %v", err)
	}
}

func TestSetTracker(t *testing.T) {
	f := newFixture(t, twoTrackers)
	dir := f.new(NewOptions{Name: "t1", Repos: []string{"lib"}}).Dir
	for _, tc := range []struct {
		name, now, from string
		changed         bool
	}{
		{"", "github", TrackerFromRepos, false},
		{"other", "other", TrackerFromTask, true},
		{"other", "other", TrackerFromTask, false},
		{"default", "default", TrackerFromTask, true},
		{"", "github", TrackerFromRepos, true},
	} {
		res, err := SetTracker(f.c, f.entry("t1"), tc.name)
		if err != nil {
			t.Fatal(err)
		}
		if res.Changed != tc.changed || res.Now.Name != tc.now || res.Now.From != tc.from || len(res.Warnings) > 0 || f.entry("t1").File.Tracker != tc.name {
			t.Errorf("set %q: %+v, want %+v", tc.name, res, tc)
		}
	}
	var got []events.TrackerChangedData
	for _, ev := range logged(t, dir) {
		if ev.Type == events.TrackerChanged {
			got = append(got, dataOf[events.TrackerChangedData](t, ev))
		}
	}
	if want := []events.TrackerChangedData{{From: "", To: "other"}, {From: "other", To: "default"}, {From: "default", To: ""}}; !slices.Equal(got, want) {
		t.Errorf("events %+v, want %+v", got, want)
	}

	// The other commands that write task.toml keep it.
	if _, err := SetTracker(f.c, f.entry("t1"), "other"); err != nil {
		t.Fatal(err)
	}
	for _, w := range writers {
		if err := w.write(f); err != nil || f.entry("t1").File.Tracker != "other" {
			t.Errorf("after %s: %v, tracker %q", w.name, err, f.entry("t1").File.Tracker)
		}
	}

	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "v2", filepath.Join(f.tasks, "v2", "app"))
	if _, err := SetTracker(f.c, f.entry("v2"), "other"); err == nil || !strings.Contains(err.Error(), "isn't managed by mh") {
		t.Errorf("an unmanaged task: %v", err)
	}
}

func TestTrackerDiffers(t *testing.T) {
	plain := TrackerChoice{Name: "default", From: TrackerFromDefault}
	mixed := TrackerChoice{Name: "default", From: TrackerFromDefault, Mixed: []string{"default", "github"}}
	more := TrackerChoice{Name: "default", From: TrackerFromDefault, Mixed: []string{"default", "github", "other"}}
	repos := TrackerChoice{Name: "github", From: TrackerFromRepos}
	chosen := TrackerChoice{Name: "github", From: TrackerFromTask}
	for _, tc := range []struct {
		a, b TrackerChoice
		want bool
	}{
		{plain, plain, false}, {repos, repos, false}, {mixed, more, false},
		{plain, mixed, true}, {plain, repos, true}, {repos, mixed, true}, {repos, chosen, true},
	} {
		if tc.a.differs(tc.b) != tc.want || tc.b.differs(tc.a) != tc.want {
			t.Errorf("%+v and %+v: want %v", tc.a, tc.b, tc.want)
		}
	}
}
