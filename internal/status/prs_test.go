package status

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// prFixture is a fixture whose repo app is acme/app on a fake GitHub.
type prFixture struct {
	*fixture
	hub    *fakegh.Hub
	origin string
}

func newPRFixture(t *testing.T, repoConfig string) *prFixture {
	t.Helper()
	e := testutil.Env(t)
	hub, origin := testutil.FakeGH(t), testutil.OriginFor(t, "acme", "app")
	f := &fixture{t: t, tasks: filepath.Join(e.Root, "tasks"), app: testutil.Clone(t, origin)}
	write(t, e.ConfigFile, "[paths]\ntasks_dir = \""+f.tasks+"\"\n[repos.app]\npath = \""+f.app+"\"\n"+repoConfig)
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	f.l = l
	return &prFixture{fixture: f, hub: hub, origin: origin}
}

// open creates a task with a commit and a PR for its branch.
func (f *prFixture) open(name string) (dir string, number int) {
	f.t.Helper()
	dir = f.new(name)
	testutil.Commit(f.t, filepath.Join(dir, "app"), name+".txt", "one\n", "Add "+name)
	f.hub.Push(filepath.Join(dir, "app"), name)
	return dir, f.hub.Open(f.origin, name, "main")
}

func (f *prFixture) look(name string, how Lookup) *Status {
	f.t.Helper()
	e, err := task.Find(context.Background(), f.l.Config, name, "")
	if err != nil {
		f.t.Fatal(err)
	}
	return Describe(context.Background(), f.l.Config, e, how, time.Now())
}

func (f *prFixture) wantRequests(n int) {
	f.t.Helper()
	if got := len(f.hub.Requests()); got != n {
		f.t.Errorf("%d requests, want %d", got, n)
	}
}

func cachePath(dir string) string { return filepath.Join(dir, ".mh", "cache", "prs.json") }

// backdate makes what's cached for a task older.
func backdate(t *testing.T, dir string, by time.Duration) {
	t.Helper()
	c := github.LoadCache(cachePath(dir))
	c.AsOf = c.AsOf.Add(-by)
	for i := range c.PRs {
		c.PRs[i].AsOf = c.PRs[i].AsOf.Add(-by)
	}
	if c.Failed != nil {
		c.Failed.At = c.Failed.At.Add(-by)
	}
	if err := github.SaveCache(cachePath(dir), c); err != nil {
		t.Fatal(err)
	}
}

// logged returns the changes that were logged, as "#1 state open->closed".
func logged(t *testing.T, dir string) (changes []string) {
	t.Helper()
	log, err := events.Read(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range log.Events {
		if ev.Type != events.PRChanged {
			continue
		}
		var d events.PRChangedData
		if err := json.Unmarshal(ev.Data, &d); err != nil {
			t.Fatal(err)
		}
		for _, c := range d.Changes {
			changes = append(changes, fmt.Sprintf("#%d %s %s->%s", d.Number, c.Field, c.From, c.To))
		}
	}
	return changes
}

func wantLogged(t *testing.T, dir string, want ...string) {
	t.Helper()
	if got := logged(t, dir); !slices.Equal(got, want) {
		t.Errorf("logged %q, want %q", got, want)
	}
}

func firstSighting(pr github.PR) []string {
	n := fmt.Sprintf("#%d ", pr.Number)
	return []string{n + "state ->" + pr.State, n + "draft ->false", n + "review ->" + pr.Review, n + "checks ->" + pr.Checks, n + "base ->" + pr.Base, n + "head ->" + pr.Head}
}

// loggedReviews returns, for each pr.changed with reviews, the number of changes and the
// URLs of the reviews.
func loggedReviews(t *testing.T, dir string) (logged []string) {
	t.Helper()
	log, err := events.Read(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range log.Events {
		var d events.PRChangedData
		if ev.Type != events.PRChanged {
			continue
		}
		if err := json.Unmarshal(ev.Data, &d); err != nil {
			t.Fatal(err)
		}
		if len(d.Reviews) == 0 {
			continue
		}
		s := fmt.Sprintf("#%d %d", d.Number, len(d.Changes))
		for _, r := range d.Reviews {
			s += " " + r.URL
		}
		logged = append(logged, s)
	}
	return logged
}

func TestNewReviewsLogged(t *testing.T) {
	f := newPRFixture(t, "kind = \"github\"\n")
	dir, n := f.open("t1")
	var want []string
	check := func(when string, how Lookup) *Status {
		t.Helper()
		s := f.look("t1", how)
		if got := loggedReviews(t, dir); !slices.Equal(got, want) || len(s.Warnings) != 0 {
			t.Errorf("%s: logged %q, want %q; warnings %q", when, got, want, s.Warnings)
		}
		return s
	}
	event := func(changes int, urls ...string) {
		want = append(want, fmt.Sprintf("#%d %d %s", n, changes, strings.Join(urls, " ")))
	}
	push := func(content string) {
		t.Helper()
		app := filepath.Join(dir, "app")
		testutil.Commit(t, app, "t1.txt", content, "Change t1")
		f.hub.Push(app, "t1")
	}

	f.hub.AddReview(n, "octocat", "COMMENTED", 1)
	f.hub.AddComment(n, fakegh.DefaultLogin)
	first := f.hub.AddReview(n, "review-bot", "COMMENTED", 3)
	event(6, first)
	check("first sighting, with one that's dealt with", LookupStale)
	check("again", LookupAlways)

	second, comment := f.hub.AddReply(n, "octocat"), f.hub.AddComment(n, "octocat")
	event(0, second, comment)
	s := check("two more", LookupAlways)
	if len(s.PRs[0].NewReviews) != 3 {
		t.Errorf("%+v wait, want three", s.PRs[0].NewReviews)
	}
	check("from the cache", LookupStale)
	f.hub.AddReply(n, fakegh.DefaultLogin)
	check("the user's own", LookupAlways)

	push("two\n")
	f.hub.SetReview(n, "APPROVED")
	third := f.hub.AddReview(n, "octocat", "APPROVED", 1)
	event(2, third) // with the head and the review
	check("with other changes", LookupAlways)

	f.hub.AddReview(n, "octocat", "COMMENTED", 1)
	push("three\n")
	check("dealt with before mh saw it", LookupAlways)

	// While gh can't see the repo, its reviews stay known.
	fourth := f.hub.AddReview(n, "octocat", "COMMENTED", 0)
	event(0, fourth)
	check("a summary", LookupAlways)
	f.hub.Hide(f.origin)
	f.look("t1", LookupAlways)
	f.hub.Unhide(f.origin)
	check("seen again", LookupAlways)

	// A cache from before mh knew of reviews has none, so those that wait are new.
	b, err := os.ReadFile(cachePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	var old map[string]any
	if err := json.Unmarshal(b, &old); err != nil {
		t.Fatal(err)
	}
	for _, pr := range old["prs"].([]any) {
		for _, field := range []string{"remarks", "new_reviews", "head_at"} {
			delete(pr.(map[string]any), field)
		}
	}
	if b, err = json.Marshal(old); err != nil {
		t.Fatal(err)
	}
	write(t, cachePath(dir), string(b))
	event(0, fourth)
	check("an old cache", LookupAlways)
	check("no longer old", LookupAlways)
}

// TestManyNewReviewsLogged has more new reviews and comments than one event has room for.
func TestManyNewReviewsLogged(t *testing.T) {
	f := newPRFixture(t, "kind = \"github\"\n")
	dir, n := f.open("t1")
	author := strings.Repeat("o", 39) // the longest login
	for range 20 {
		f.hub.AddReply(n, author)
		f.hub.AddComment(n, author)
	}
	s := f.look("t1", LookupStale)
	pr := s.PRs[0]
	if len(pr.NewReviews) != 40 || len(s.Warnings) != 0 {
		t.Fatalf("%d wait, warnings %q", len(pr.NewReviews), s.Warnings)
	}
	wantLogged(t, dir, firstSighting(pr)...)
	var urls []string
	for _, r := range pr.NewReviews {
		urls = append(urls, r.URL)
	}
	perEvent := loggedReviews(t, dir)
	var got []string
	for i, ev := range perEvent {
		fields := strings.Fields(ev)
		if want := map[bool]string{true: "6", false: "0"}[i == 0]; fields[1] != want {
			t.Errorf("event %d has %s changes, want %s", i+1, fields[1], want)
		}
		got = append(got, fields[2:]...)
	}
	if len(perEvent) < 2 || !slices.Equal(got, urls) {
		t.Errorf("%d events have the reviews %q, want %q", len(perEvent), got, urls)
	}
	f.look("t1", LookupAlways)
	if again := loggedReviews(t, dir); !slices.Equal(again, perEvent) {
		t.Errorf("a second lookup logged more: %q", again[len(perEvent):])
	}

	// mh task sync finds the head in the log too, not only in the cache.
	if err := os.Remove(cachePath(dir)); err != nil {
		t.Fatal(err)
	}
	e, err := task.Find(context.Background(), f.l.Config, "t1", "")
	if err != nil {
		t.Fatal(err)
	}
	l, err := LookUpLocked(context.Background(), f.l.Config, task.Describe(context.Background(), f.l.Config, e))
	if err != nil {
		t.Fatal(err)
	}
	if heads := l.Heads("app", n); !slices.Equal(heads, []string{pr.Head}) {
		t.Errorf("heads %q, want %s", heads, pr.Head)
	}
}

// TestChangeEventsLongNames has names as long as GitHub and git take them.
func TestChangeEventsLongNames(t *testing.T) {
	x := func(n int) string { return strings.Repeat("x", n) }
	url := "https://github.com/" + x(39) + "/" + x(100) + "/pull/1234567890"
	d := events.PRChangedData{Repo: x(100), Branch: x(244), Number: 1234567890, URL: url}
	for _, field := range []string{"state", "draft", "review", "checks", "base", "head"} {
		d.Changes = append(d.Changes, events.PRChange{Field: field, From: x(244), To: x(244)})
	}
	for i := range 40 {
		d.Reviews = append(d.Reviews, events.PRReview{Kind: github.KindReview, URL: fmt.Sprintf("%s#pullrequestreview-%020d", url, i), Author: x(39),
			State: github.ChangesRequested, Commit: x(40), Comments: 1000, At: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)})
	}
	evs, err := changeEvents(x(200), d)
	if err != nil {
		t.Fatal(err)
	}
	var got []events.PRReview
	for i, ev := range evs {
		var part events.PRChangedData
		if err := json.Unmarshal(ev.Data, &part); err != nil {
			t.Fatal(err)
		}
		if !events.Fits(ev) || part.Repo != d.Repo || part.Branch != d.Branch || part.Number != d.Number || part.URL != d.URL {
			t.Errorf("event %d, which fits: %v: %s", i+1, events.Fits(ev), ev.Data)
		}
		if want := map[bool]int{true: 6, false: 0}[i == 0]; len(part.Changes) != want || part.Changes == nil {
			t.Errorf("event %d has the changes %+v, want %d", i+1, part.Changes, want)
		}
		got = append(got, part.Reviews...)
	}
	if !reflect.DeepEqual(got, d.Reviews) {
		t.Errorf("the events have the reviews %+v", got)
	}
}

func TestPRs(t *testing.T) {
	f := newPRFixture(t, "kind = \"github\"\n")
	dir, n := f.open("t1")

	if s := f.look("t1", LookupNever); s.PRs == nil || len(s.PRs) != 0 || len(s.Warnings) != 0 {
		t.Errorf("nothing cached: %+v, warnings %q", s.PRs, s.Warnings)
	}
	f.wantRequests(0)

	s := f.look("t1", LookupStale)
	f.wantRequests(1)
	if len(s.PRs) != 1 || len(s.Warnings) != 0 || !s.PRsAsOf.IsZero() {
		t.Fatalf("PRs %+v, warnings %q, as of %v", s.PRs, s.Warnings, s.PRsAsOf)
	}
	pr := s.PRs[0]
	head := testutil.Git(t, filepath.Join(dir, "app"), "rev-parse", "HEAD")
	if pr.Repo != "app" || pr.Number != n || pr.Branch != "t1" || pr.Head != head || pr.State != github.Open || pr.Title != "Add t1" {
		t.Errorf("PR %+v", pr)
	}
	want := firstSighting(pr)
	wantLogged(t, dir, want...)
	if s.LastEvent.Type != events.PRChanged {
		t.Errorf("last event %+v", s.LastEvent)
	}

	// What's younger than max_age isn't asked for again, except with --refresh.
	f.hub.SetReview(n, "APPROVED")
	f.hub.SetChecks(n, "FAILURE")
	for _, how := range []Lookup{LookupStale, LookupNever} {
		if s := f.look("t1", how); !reflect.DeepEqual(s.PRs, []github.PR{pr}) {
			t.Errorf("%v: PRs %+v, want the cached ones", how, s.PRs)
		}
	}
	f.wantRequests(1)
	if s := f.look("t1", LookupAlways); s.PRs[0].Review != github.Approved || s.PRs[0].Checks != github.ChecksFailing {
		t.Errorf("after --refresh: %+v", s.PRs)
	}
	f.wantRequests(2)
	want = append(want, fmt.Sprintf("#%d review none->approved", n), fmt.Sprintf("#%d checks none->failing", n))
	wantLogged(t, dir, want...)

	backdate(t, dir, 3*time.Minute)
	if s := f.look("t1", LookupNever); Age(s.PRsAsOf, time.Now()) != "3m" {
		t.Errorf("old facts are as of %v", s.PRsAsOf)
	}
	f.wantRequests(2)
	f.hub.Close(n)
	if s := f.look("t1", LookupStale); s.PRs[0].State != github.Closed || !s.PRsAsOf.IsZero() {
		t.Errorf("after max_age: %+v, as of %v", s.PRs, s.PRsAsOf)
	}
	f.wantRequests(3)
	want = append(want, fmt.Sprintf("#%d state open->closed", n))
	wantLogged(t, dir, want...)

	// Another branch is asked about at once. Its PR is the bottom of a stack now.
	app := filepath.Join(dir, "app")
	testutil.Git(t, app, "switch", "--quiet", "-c", "t1-lower")
	f.hub.Push(app, "t1-lower")
	again, lower := f.hub.Open(f.origin, "t1", "t1-lower"), f.hub.Open(f.origin, "t1-lower", "main")
	f.hub.Stack(lower, again)
	s = f.look("t1", LookupStale)
	f.wantRequests(4)
	if len(s.PRs) != 2 || s.PRs[0].Number != lower || s.PRs[1].Number != again {
		t.Errorf("a stack: %+v", s.PRs)
	}

	// Always ask with a max_age of 0, and what was just asked for isn't old.
	f.l.Config.GitHub.MaxAge = "0"
	if s := f.look("t1", LookupStale); !s.PRsAsOf.IsZero() {
		t.Errorf("max_age 0: as of %v", s.PRsAsOf)
	}
	f.wantRequests(5)
}

// A PR's as_of is from before the request, and the cache's from after it. While the
// cache is recent enough not to ask again, its PRs aren't called old either.
func TestPRsOfSlowAnswer(t *testing.T) {
	f := newPRFixture(t, "kind = \"github\"\n")
	dir, _ := f.open("t1")
	f.look("t1", LookupStale)
	c := github.LoadCache(cachePath(dir))
	c.AsOf, c.PRs[0].AsOf = time.Now().Add(-50*time.Second), time.Now().Add(-70*time.Second)
	if err := github.SaveCache(cachePath(dir), c); err != nil {
		t.Fatal(err)
	}
	if s := f.look("t1", LookupStale); len(s.PRs) != 1 || !s.PRsAsOf.IsZero() {
		t.Errorf("PRs %+v as of %v", s.PRs, s.PRsAsOf)
	}
	f.wantRequests(1)
}

func TestPRsNotLookedUp(t *testing.T) {
	t.Run("merge delivery", func(t *testing.T) {
		f := newPRFixture(t, "kind = \"github\"\ndelivery = \"merge\"\n")
		f.open("t1")
		if s := f.look("t1", LookupAlways); s.PRs == nil || len(s.PRs) != 0 || len(s.Warnings) != 0 {
			t.Errorf("PRs %+v, warnings %q", s.PRs, s.Warnings)
		}
		f.wantRequests(0)
	})
	t.Run("not GitHub", func(t *testing.T) {
		f := newPRFixture(t, "kind = \"git\"\ndelivery = \"pr\"\n")
		f.open("t1")
		f.look("t1", LookupAlways)
		f.wantRequests(0)
	})
	t.Run("unmanaged", func(t *testing.T) {
		f := newPRFixture(t, "kind = \"github\"\n")
		old := filepath.Join(f.tasks, "old")
		testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "old", filepath.Join(old, "app"), "origin/main")
		f.look("old", LookupAlways)
		f.wantRequests(0)
		if _, err := os.Stat(filepath.Join(old, task.MetaDir)); !os.IsNotExist(err) {
			t.Errorf("it got a %s: %v", task.MetaDir, err)
		}
	})
	t.Run("Activity and Ready", func(t *testing.T) {
		f := newPRFixture(t, "kind = \"github\"\n")
		dir, _ := f.open("t1")
		progress(t, dir, "phase: done\napproved: 2026-12-18")
		e, err := task.Find(context.Background(), f.l.Config, "t1", "")
		if err != nil {
			t.Fatal(err)
		}
		Activity(e, time.Now())
		if _, err := Ready(context.Background(), f.l.Config, e, nil, nil); err != nil {
			t.Fatal(err)
		}
		f.wantRequests(0)
	})
	t.Run("no origin", func(t *testing.T) {
		f := newPRFixture(t, "kind = \"github\"\n")
		f.open("t1")
		testutil.Git(t, f.app, "remote", "set-url", "origin", "app.git")
		s := f.look("t1", LookupStale)
		if want := []string{"pull requests of repo app: the URL of its origin doesn't name a repo on GitHub"}; !slices.Equal(s.Warnings, want) {
			t.Errorf("warnings %q, want %q", s.Warnings, want)
		}
		f.wantRequests(0)
	})
}

func TestPRLookupFails(t *testing.T) {
	f := newPRFixture(t, "kind = \"github\"\n")
	dir, _ := f.open("t1")
	f.hub.Offline()
	const offline = "pull requests: error connecting to api.github.com; "
	want := func(s *Status, warning string, prs int) {
		t.Helper()
		if !slices.Equal(s.Warnings, []string{warning}) || len(s.PRs) != prs {
			t.Errorf("warnings %q and %d PRs, want %q and %d", s.Warnings, len(s.PRs), warning, prs)
		}
	}
	want(f.look("t1", LookupStale), offline+"nothing is known yet", 0)
	// A failed lookup isn't repeated before max_age either, but still reported.
	want(f.look("t1", LookupStale), offline+"nothing is known yet", 0)
	f.wantRequests(1)
	if s := f.look("t1", LookupNever); len(s.Warnings) != 0 {
		t.Errorf("--cached: warnings %q", s.Warnings)
	}
	wantLogged(t, dir)

	f.hub.Online()
	first := f.look("t1", LookupAlways)
	if len(first.PRs) != 1 || len(first.Warnings) != 0 {
		t.Fatalf("online again: %+v, warnings %q", first.PRs, first.Warnings)
	}
	backdate(t, dir, 2*time.Hour)
	f.hub.LoggedOut()
	s := f.look("t1", LookupStale)
	want(s, "pull requests: gh isn't logged in; showing what was known 2h ago", 1)
	if Age(s.PRsAsOf, time.Now()) != "2h" {
		t.Errorf("as of %v", s.PRsAsOf)
	}
	f.wantRequests(3)
	wantLogged(t, dir, firstSighting(first.PRs[0])...)
}

// TestReadyByMergedPR has PRs that were merged, with the same lines changed later.
func TestReadyByMergedPR(t *testing.T) {
	setup := func(t *testing.T) (f *prFixture, dir string, number int) {
		f = newPRFixture(t, "kind = \"github\"\n")
		dir, number = f.open("t1")
		progress(t, dir, "phase: done\napproved: 2026-12-18")
		return f, dir, number
	}
	merge := func(f *prFixture, number int) {
		f.t.Helper()
		f.hub.SquashMerge(number)
		other := testutil.Clone(f.t, f.origin)
		testutil.Commit(f.t, other, "t1.txt", "later\n", "Later")
		testutil.Git(f.t, other, "push", "--quiet", "origin", "HEAD:main")
		testutil.Git(f.t, f.app, "fetch", "--quiet", "origin", "main")
	}
	// rewrite moves the PR's head to a commit that the user's clone lacks.
	rewrite := func(f *prFixture) {
		f.t.Helper()
		other := testutil.Clone(f.t, f.origin)
		testutil.Git(f.t, other, "switch", "--quiet", "t1")
		testutil.Git(f.t, other, "commit", "--quiet", "--amend", "-m", "Rebased")
		f.hub.Push(other, "t1")
	}
	want := func(f *prFixture, how Lookup, blockers ...string) {
		f.t.Helper()
		s := f.look("t1", how)
		if s.ReadyToArchive != (len(blockers) == 0) || !slices.Equal(s.ArchiveBlockers, blockers) || len(s.Warnings) > 0 {
			f.t.Errorf("ready %v, blockers %q, want %q; warnings %q", s.ReadyToArchive, s.ArchiveBlockers, blockers, s.Warnings)
		}
	}
	find := func(f *prFixture) *task.Entry {
		f.t.Helper()
		e, err := task.Find(context.Background(), f.l.Config, "t1", "")
		if err != nil {
			f.t.Fatal(err)
		}
		return e
	}
	const unlanded = "app: branch t1 has commits that haven't landed on origin/main"

	t.Run("squash", func(t *testing.T) {
		f, dir, n := setup(t)
		want(f, LookupAlways, unlanded)
		merge(f, n)
		want(f, LookupNever, unlanded)
		want(f, LookupAlways)
		want(f, LookupNever)
		if ready, err := Ready(context.Background(), f.l.Config, find(f), nil, nil); err != nil || ready {
			t.Errorf("Ready without pull requests: %v, %v", ready, err)
		}
		testutil.Commit(t, filepath.Join(dir, "app"), "more.txt", "more\n", "More")
		want(f, LookupNever, unlanded)
	})
	t.Run("head unknown", func(t *testing.T) {
		f, dir, n := setup(t)
		rewrite(f)
		merge(f, n)
		want(f, LookupAlways)
		// Another branch, without a PR, isn't covered by that word.
		if _, err := task.AddWorktree(context.Background(), f.l.Config, find(f), task.WorktreeOptions{Repo: "app", Name: "step"}, task.Stdio{Out: io.Discard}); err != nil {
			t.Fatal(err)
		}
		testutil.Commit(t, filepath.Join(dir, "app-step"), "step.txt", "step\n", "Step")
		want(f, LookupAlways, "app-step: branch t1-step has commits that haven't landed on origin/main")
	})
	t.Run("branch started after the merge", func(t *testing.T) {
		f := newPRFixture(t, "kind = \"github\"\n")
		other := testutil.Clone(t, f.origin)
		testutil.Commit(t, other, "t1.txt", "one\n", "From another machine")
		f.hub.Push(other, "t1")
		merge(f, f.hub.Open(f.origin, "t1", "main"))
		testutil.Commit(t, filepath.Join(f.new("t1"), "app"), "new.txt", "new\n", "New work")
		if s := f.look("t1", LookupAlways); s.ReadyToArchive || s.Attention.State == ReadyToArchive || len(s.PRs) != 1 {
			t.Errorf("ready %v, attention %+v, PRs %+v", s.ReadyToArchive, s.Attention, s.PRs)
		}
	})
	t.Run("older PR of the branch", func(t *testing.T) {
		f, dir, n := setup(t)
		rewrite(f)
		merge(f, n)
		testutil.Commit(t, filepath.Join(dir, "app"), "new.txt", "new\n", "New work")
		f.hub.Push(filepath.Join(dir, "app"), "t1")
		f.hub.Open(f.origin, "t1", "main")
		want(f, LookupAlways, unlanded)
	})
}

func TestPRsOfUnseenRepo(t *testing.T) {
	f := newPRFixture(t, "kind = \"github\"\n")
	dir, _ := f.open("t1")
	known := f.look("t1", LookupStale).PRs
	sighting := logged(t, dir)
	backdate(t, dir, 2*time.Hour)
	f.hub.Hide(f.origin)
	for range 2 { // the second time from the cache
		s := f.look("t1", LookupStale)
		if want := []string{"repo app: gh can't see acme/app"}; !slices.Equal(s.Warnings, want) {
			t.Errorf("warnings %q, want %q", s.Warnings, want)
		}
		if len(s.PRs) != 1 || s.PRs[0].Number != known[0].Number || Age(s.PRsAsOf, time.Now()) != "2h" {
			t.Errorf("PRs %+v as of %v", s.PRs, s.PRsAsOf)
		}
	}
	f.wantRequests(2)
	wantLogged(t, dir, sighting...)
}

// While a landing or an archive holds the task's lock, the facts are only shown.
func TestPRsOfLockedTask(t *testing.T) {
	f := newPRFixture(t, "kind = \"github\"\n")
	dir, _ := f.open("t1")
	lock, ok, err := fsx.TryLock(filepath.Join(dir, ".mh", task.LockName))
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	s := f.look("t1", LookupStale)
	if len(s.PRs) != 1 || len(s.Warnings) != 0 {
		t.Errorf("PRs %+v, warnings %q", s.PRs, s.Warnings)
	}
	wantLogged(t, dir)
	if _, err := os.Stat(cachePath(dir)); !os.IsNotExist(err) {
		t.Errorf("saved while locked: %v", err)
	}
	lock.Close()
	f.look("t1", LookupStale)
	f.wantRequests(2)
	wantLogged(t, dir, firstSighting(s.PRs[0])...)
}

// An answer that another command's answer has overtaken isn't saved or logged.
func TestPROvertaken(t *testing.T) {
	f := newPRFixture(t, "kind = \"github\"\n")
	dir, n := f.open("t1")
	before := time.Now()
	old, err := github.Lookup(context.Background(), github.Run, []github.Ref{{Slug: github.Slug{Owner: "acme", Name: "app"}, Branch: "t1"}})
	if err != nil {
		t.Fatal(err)
	}
	f.hub.Close(n)
	f.look("t1", LookupStale)
	want := logged(t, dir)

	e, err := task.Find(context.Background(), f.l.Config, "t1", "")
	if err != nil {
		t.Fatal(err)
	}
	facts := newPRFacts(context.Background(), f.l.Config, &Status{Info: task.Describe(context.Background(), f.l.Config, e)}, origins{})
	facts.record(outcome{asked: before, ended: time.Now(), answer: old})
	if len(facts.s.Warnings) != 0 {
		t.Errorf("warnings %q", facts.s.Warnings)
	}
	wantLogged(t, dir, want...)
	if c := github.LoadCache(cachePath(dir)); len(c.PRs) != 1 || c.PRs[0].State != github.Closed {
		t.Errorf("cached %+v", c.PRs)
	}
}

func TestDescribePRAttention(t *testing.T) {
	f := newPRFixture(t, "kind = \"github\"\n")
	dir, n := f.open("t1")
	f.hub.SetReview(n, "REVIEW_REQUIRED")
	summary := fmt.Sprintf("PR #%d: waiting for review", n)
	check := func(how Lookup, state, summary string, since *time.Time) {
		t.Helper()
		s := f.look("t1", how)
		wantAttention(t, s, state, summary)
		if got := s.Attention.Since; (got == nil) != (since == nil) || got != nil && !got.Equal(*since) {
			t.Errorf("since %v, want %v", got, since)
		}
	}
	lastChange := func() *time.Time {
		t.Helper()
		log, err := events.Read(dir, 0)
		if err != nil {
			t.Fatal(err)
		}
		var last *time.Time
		for _, ev := range log.Events {
			if ev.Type == events.PRChanged {
				last = &ev.TS.Time
			}
		}
		return last
	}

	progress(t, dir, "phase: implementing\napproved: 2026-12-18")
	check(LookupStale, Stopped, "never started", nil)
	progress(t, dir, "phase: delivering\napproved: 2026-12-18")
	first := lastChange()
	if first == nil {
		t.Fatal("no pr.changed")
	}
	time.Sleep(2 * time.Millisecond) // events have milliseconds
	ev, err := events.New("t1", events.PRChanged, events.PRChangedData{Repo: "other", Number: n})
	if err == nil {
		err = events.Append(dir, ev)
	}
	if err != nil {
		t.Fatal(err)
	}
	check(LookupNever, InReview, summary, first)

	f.hub.SetReview(n, "APPROVED")
	s := f.look("t1", LookupAlways)
	if last := lastChange(); !last.After(*first) {
		t.Errorf("last change %v, first %v", last, first)
	}
	check(LookupNever, NeedsYou, fmt.Sprintf("PR #%d can be merged", n), lastChange())
	if m := object(t, s); m["attention"].(map[string]any)["state"] != "needs-you" {
		t.Errorf("attention %v", m["attention"])
	}

	f.hub.AddReview(n, "octocat", "COMMENTED", 3)
	before := lastChange()
	time.Sleep(2 * time.Millisecond)
	f.look("t1", LookupAlways)
	if last := lastChange(); !last.After(*before) {
		t.Errorf("the review was logged at %v, the change before at %v", last, before)
	}
	check(LookupNever, NeedsYou, fmt.Sprintf("PR #%d: review by octocat, 3 comments", n), lastChange())

	// Activity, which looks nothing up, doesn't go by what's cached either.
	e, err := task.Find(context.Background(), f.l.Config, "t1", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := Activity(e, time.Now()).Attention.State; got != Stopped {
		t.Errorf("Activity: %s", got)
	}

	f.hub.Close(n)
	check(LookupAlways, Stopped, "never started", nil)
}

func TestListPRs(t *testing.T) {
	f := newPRFixture(t, "kind = \"github\"\n")
	var dirs []string
	for i := range 10 {
		dir, _ := f.open(fmt.Sprintf("t%d", i))
		dirs = append(dirs, dir)
	}
	list := func(how Lookup) (tasks []*Status, warnings []string) {
		t.Helper()
		l, err := List(context.Background(), f.l.Config, SelectActive, nil, how, time.Now())
		if err != nil || len(l.Active) != 10 {
			t.Fatalf("%+v, %v", l, err)
		}
		tasks = l.Active
		for _, s := range tasks {
			if len(s.PRs) != 1 || s.PRs[0].Branch != s.Name || len(s.Warnings) != 0 {
				t.Errorf("%s: PRs %+v, warnings %q", s.Name, s.PRs, s.Warnings)
			}
		}
		return tasks, l.Warnings
	}
	if _, warnings := list(LookupStale); len(warnings) != 0 {
		t.Errorf("warnings %q", warnings)
	}
	f.wantRequests(1)

	f.hub.Offline()
	backdate(t, dirs[0], 3*time.Hour)
	backdate(t, dirs[1], 5*time.Minute)
	for range 2 {
		if _, warnings := list(LookupStale); !slices.Equal(warnings, []string{"pull requests: error connecting to api.github.com; showing what was known 5m to 3h ago"}) {
			t.Errorf("offline: warnings %q", warnings)
		}
	}
	f.wantRequests(2)

	// A lookup for one task takes along those whose last one failed.
	f.hub.Online()
	backdate(t, dirs[2], time.Hour)
	if _, warnings := list(LookupStale); len(warnings) != 0 {
		t.Errorf("online: warnings %q", warnings)
	}
	f.wantRequests(3)
	if got := strings.Count(f.hub.Requests()[2].Query, "pullRequests("); got != 3 {
		t.Errorf("asked about %d branches, want 3", got)
	}
}

// The list has what's known about frozen tasks, and asks about them only if it's told to.
func TestListPRsOfFrozenTasks(t *testing.T) {
	f := newPRFixture(t, "kind = \"github\"\n")
	dir, n := f.open("aside")
	f.open("t1")
	list := func(sel Selection, how Lookup, requests, branches int) *Listing {
		t.Helper()
		l, err := List(context.Background(), f.l.Config, sel, nil, how, time.Now())
		if err != nil || len(l.Warnings) != 0 {
			t.Fatalf("%+v, %v", l, err)
		}
		f.wantRequests(requests)
		if got := f.hub.Requests(); len(got) > 0 {
			if got := strings.Count(got[len(got)-1].Query, "pullRequests("); got != branches {
				t.Errorf("asked about %d branches, want %d", got, branches)
			}
		}
		return l
	}
	state := func(l *Listing, want string) {
		t.Helper()
		if len(l.Frozen) != 1 || l.Frozen[0].Name != "aside" || len(l.Frozen[0].PRs) != 1 || l.Frozen[0].PRs[0].State != want {
			t.Errorf("frozen: %+v, want a PR that's %s", l.Frozen, want)
		}
	}

	list(SelectActive, LookupStale, 1, 2)
	if _, err := task.Freeze(dir, "aside", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	f.hub.Close(n)
	backdate(t, dir, time.Hour)
	backdate(t, filepath.Join(f.tasks, "t1"), time.Hour)

	l := list(SelectFrozen, LookupStale, 1, 2)
	state(l, github.Open)
	if len(l.Active) != 0 || l.Frozen[0].PRsAsOf.IsZero() {
		t.Errorf("only the frozen: %+v", l)
	}
	l = list(SelectAll, LookupStale, 2, 1)
	state(l, github.Open)
	if len(l.Active) != 1 || len(l.Active[0].PRs) != 1 {
		t.Errorf("all: %+v", l)
	}
	state(list(SelectAll, LookupNever, 2, 1), github.Open)
	list(SelectActive, LookupAlways, 3, 1)
	state(list(SelectAll, LookupAlways, 4, 2), github.Closed)
	wantRepeat := logged(t, dir)
	state(list(SelectFrozen, LookupAlways, 5, 1), github.Closed)
	wantLogged(t, dir, wantRepeat...)

	backdate(t, dir, time.Hour)
	if s := f.look("aside", LookupStale); len(s.PRs) != 1 || !s.PRsAsOf.IsZero() {
		t.Errorf("on its own: %+v", s.PRs)
	}
	f.wantRequests(6)
}

// A task that's left out for its type takes no part in the lookup, the count or the warnings.
func TestListTypes(t *testing.T) {
	f := newPRFixture(t, "kind = \"github\"\n")
	survey := tasktypetest.Register(t)
	f.open("dev")
	for _, name := range []string{"sur", "aside"} {
		dir, _ := f.open(name)
		if err := task.Update(dir, func(tf *task.File) error { tf.Type = survey.Name; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(f.tasks, "aside", ".mh", task.FrozenName), "since = [")
	write(t, task.FilePath(filepath.Join(f.tasks, "broken")), "not toml [")
	write(t, task.FilePath(filepath.Join(f.tasks, "next")), "schema = 5\ntype = \"audit\"\n")

	list := func(want string, frozen, warnings int, types ...*tasktype.Type) {
		t.Helper()
		l, err := List(context.Background(), f.l.Config, SelectActive, types, LookupStale, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, s := range l.Active {
			got = append(got, s.Name+":"+s.Type)
		}
		if strings.Join(got, " ") != want || l.FrozenCount != frozen || len(l.Warnings) != warnings {
			t.Errorf("%q, %d frozen, warnings %q; want %q", got, l.FrozenCount, l.Warnings, want)
		}
	}
	list("broken:development dev:development", 0, 0, tasktype.Development)
	f.wantRequests(1)
	if got := strings.Count(f.hub.Requests()[0].Query, "pullRequests("); got != 1 {
		t.Errorf("asked about %d branches, want 1", got)
	}
	list("sur:survey", 1, 1, survey)
	list("broken:development dev:development sur:survey", 1, 1, survey, tasktype.Development)
	list("broken:development dev:development next: sur:survey", 1, 1)
}

// A task whose type has no pull requests, or doesn't find them by branch, takes no part in
// the lookup, also with a branch checked out. The lookup of the others is the same with it as
// without it.
func TestPRsByType(t *testing.T) {
	f := newPRFixture(t, "kind = \"github\"\n")
	survey := tasktypetest.Register(t)
	dev, n := f.open("dev")
	progress(t, dev, "phase: delivering\napproved: 2026-12-18")

	list := func() (tasks map[string]*Status, query string) {
		t.Helper()
		before := len(f.hub.Requests())
		l, err := List(context.Background(), f.l.Config, SelectActive, nil, LookupAlways, time.Now())
		if err != nil || len(l.Warnings) > 0 {
			t.Fatal(err, l.Warnings)
		}
		f.wantRequests(before + 1)
		tasks = map[string]*Status{}
		for _, s := range l.Active {
			tasks[s.Name] = s
		}
		if s := tasks["dev"]; len(s.PRs) != 1 || s.PRs[0].Number != n || s.Attention.State != NeedsYou || s.Attention.Summary != fmt.Sprintf("PR #%d can be merged", n) {
			t.Errorf("dev: PRs %+v, attention %+v", s.PRs, s.Attention)
		}
		return tasks, f.hub.Requests()[before].Query
	}
	_, alone := list()

	sur, _ := f.open("sur")
	setType := func(name string) {
		t.Helper()
		if err := task.Update(sur, func(tf *task.File) error { tf.Type = name; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	for typ, front := range map[*tasktype.Type]string{survey: "phase: sort\napproved: 2026-12-18", tasktype.Review: "phase: choosing"} {
		setType(typ.Name)
		progress(t, sur, front)
		tasks, both := list()
		if both != alone {
			t.Errorf("the query with a %s:\n%s\nwithout one:\n%s", typ.Name, both, alone)
		}
		if s := tasks["sur"]; s.Type != typ.Name || s.PRs == nil || len(s.PRs) != 0 || s.Attention.State != Stopped || len(s.Warnings) > 0 {
			t.Errorf("a %s: PRs %+v, attention %+v, warnings %q", typ.Name, s.PRs, s.Attention, s.Warnings)
		}
		wantLogged(t, sur)
		if _, err := os.Stat(cachePath(sur)); !os.IsNotExist(err) {
			t.Errorf("an answer was saved for the %s: %v", typ.Name, err)
		}
		requests := len(f.hub.Requests())
		f.look("sur", LookupAlways)
		f.wantRequests(requests)
	}

	setType(tasktype.Development.Name)
	if s := f.look("sur", LookupAlways); len(s.PRs) != 1 {
		t.Errorf("as a development task: PRs %+v", s.PRs)
	}
}

// TestPRsOfLayers has three branches that share worktree app, with the top one checked out.
func TestPRsOfLayers(t *testing.T) {
	f := newPRFixture(t, "kind = \"github\"\n")
	dir := f.new("t1")
	wt := filepath.Join(dir, "app")
	base := "main"
	var numbers []int
	layer := func(branch string) {
		t.Helper()
		testutil.Commit(t, wt, branch+".txt", "one\n", "Add "+branch)
		f.hub.Push(wt, branch)
		numbers = append(numbers, f.hub.Open(f.origin, branch, base))
		base = branch
	}
	layer("t1")
	for _, name := range []string{"api", "ui"} {
		e, err := task.Find(context.Background(), f.l.Config, "t1", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := task.AddBranch(context.Background(), f.l.Config, e, task.BranchOptions{Repo: "app", Name: name}); err != nil {
			t.Fatal(err)
		}
		layer("t1-" + name)
	}
	progress(t, dir, "phase: done\napproved: 2026-12-18")
	want := func(what string, blockers ...string) {
		t.Helper()
		s := f.look("t1", LookupAlways)
		var got []string
		for _, v := range object(t, s)["prs"].([]any) {
			pr := v.(map[string]any)
			got = append(got, fmt.Sprintf("%v %v", pr["repo"], pr["branch"]))
		}
		if want := []string{"app t1", "app t1-api", "app t1-ui"}; !slices.Equal(got, want) {
			t.Errorf("%s: PRs %q, want %q", what, got, want)
		}
		for i, b := range blockers {
			blockers[i] = "app: branch " + b + " has commits that haven't landed on origin/main"
		}
		if s.ReadyToArchive != (len(blockers) == 0) || !slices.Equal(s.ArchiveBlockers, blockers) || len(s.Warnings) > 0 {
			t.Errorf("%s: ready %v, blockers %q, want %q; warnings %q", what, s.ReadyToArchive, s.ArchiveBlockers, blockers, s.Warnings)
		}
	}
	want("open", "t1-ui", "t1", "t1-api")

	// All merged, and then the same lines changed again.
	f.hub.MergeStack(numbers...)
	other := testutil.Clone(t, f.origin)
	for _, b := range []string{"t1", "t1-api", "t1-ui"} {
		testutil.Commit(t, other, b+".txt", "later\n", "Later")
	}
	testutil.Git(t, other, "push", "--quiet", "origin", "HEAD:main")
	testutil.Git(t, f.app, "fetch", "--quiet", "origin", "main")
	want("merged")
	testutil.Git(t, wt, "switch", "--quiet", "t1-api")
	testutil.Commit(t, wt, "more.txt", "more\n", "More")
	testutil.Git(t, wt, "switch", "--quiet", "t1-ui")
	want("a commit in the middle", "t1-api")

	// The folder leads to the repo under its new name in the config.
	f.l.Config.Repos["renamed"] = f.l.Config.Repos["app"]
	delete(f.l.Config.Repos, "app")
	if s := f.look("t1", LookupAlways); len(s.PRs) != 3 {
		t.Errorf("renamed: %+v", s.PRs)
	}
}
