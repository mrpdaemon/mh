package cleanup

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// reviewFixture is a prFixture with the repo acme/lib too, and a clone of each by the author
// of the PRs, from before there were any.
type reviewFixture struct {
	*prFixture
	lib              *prFixture
	authors          map[*prFixture]string
	appRepo, libRepo string // their config
}

func newReviewFixture(t *testing.T) *reviewFixture {
	t.Helper()
	f := &reviewFixture{prFixture: newPRFixture(t)}
	f.lib = &prFixture{fixture: &fixture{T: t, root: f.root, origin: testutil.OriginFor(t, "acme", "lib")}, hub: f.hub}
	f.lib.app = testutil.Clone(t, f.lib.origin)
	f.appRepo = "[repos.app]\npath = \"" + f.app + "\"\nkind = \"github\"\n"
	f.libRepo = "[repos.lib]\npath = \"" + f.lib.app + "\"\nkind = \"github\"\ndelivery = \"merge\"\n"
	f.configure(f.appRepo + f.libRepo)
	f.authors = map[*prFixture]string{f.prFixture: testutil.Clone(t, f.origin), f.lib: testutil.Clone(t, f.lib.origin)}
	return f
}

// theirs opens somebody else's PR in r, whose head the main checkout then has.
func (f *reviewFixture) theirs(r *prFixture, branch string) (number int, head string) {
	f.Helper()
	author := f.authors[r]
	testutil.Git(f, author, "switch", "--quiet", "-c", branch, "origin/main")
	head = testutil.Commit(f, author, branch+".txt", "theirs\n", "Theirs")
	f.hub.Push(author, branch)
	number = f.hub.Open(r.origin, branch, "main")
	r.git("fetch", "--quiet", "origin", head)
	return number, head
}

// review makes a review of a new PR in each of repos, and returns its folder and the PRs.
func (f *reviewFixture) review(name string, repos ...*prFixture) (dir string, numbers []int) {
	f.Helper()
	res, err := task.New(ctx, f.l, task.NewOptions{Name: name, Type: tasktype.Review})
	if err != nil {
		f.Fatal(err)
	}
	for i, r := range repos {
		n, head := f.theirs(r, name+"-"+string(rune('a'+i)))
		repo := "app"
		if r == f.lib {
			repo = "lib"
		}
		f.add(res.Dir, repo, n, head)
		numbers = append(numbers, n)
	}
	return res.Dir, numbers
}

// add adds a PR's worktree to the review in dir.
func (f *reviewFixture) add(dir, repo string, number int, head string) {
	f.Helper()
	if err := task.Update(dir, func(tf *task.File) error {
		_, err := task.AddPRWorktree(ctx, f.l.Config, dir, tf, repo, number, head)
		return err
	}); err != nil {
		f.Fatal(err)
	}
}

func (f *reviewFixture) phase(dir, phase string) {
	f.Helper()
	f.write(filepath.Join(dir, "progress.md"), "---\nphase: "+phase+"\n---\n")
}

// ready checks which reviews are listed after n requests, and all the warnings.
func (f *reviewFixture) ready(n int, warnings []string, repos []string, names ...string) *Report {
	f.Helper()
	var rep *Report
	if got := f.requests(func() { rep = f.inspect(repos...) }); got != n {
		f.Errorf("%d requests, want %d", got, n)
	}
	got, warned := []string{}, slices.Clone(rep.Warnings)
	for _, r := range rep.ReadyReviews {
		got = append(got, r.Task)
		if r.Command != "mh task archive "+r.Task {
			f.Errorf("%+v", r)
		}
	}
	for _, r := range rep.Repos {
		for _, w := range r.Warnings {
			warned = append(warned, "in "+r.Repo+": "+w)
		}
	}
	if !slices.Equal(got, names) {
		f.Errorf("ready: %q, want %q", got, names)
	}
	if !slices.Equal(warned, warnings) {
		f.Errorf("warnings %q, want %q", warned, warnings)
	}
	return rep
}

const offline = "pull requests: error connecting to api.github.com; checking without them"

func TestReadyReviews(t *testing.T) {
	f := newReviewFixture(t)
	f.ready(0, nil, nil)
	dir, prs := f.review("r1", f.prFixture, f.lib)
	f.phase(dir, "posted")
	f.ready(1, nil, nil)
	f.hub.Close(prs[0])
	f.ready(1, nil, nil) // the other one is open
	f.hub.SquashMerge(prs[1])
	f.ready(1, nil, nil, "r1")

	// A development task's branch goes into the same request.
	dev := f.new("t1", "app")
	testutil.Commit(t, filepath.Join(dev, "app"), "t1.txt", "one\n", "One")
	f.write(filepath.Join(dev, "progress.md"), "---\nphase: done\napproved: 2026-12-18\n---\n")
	f.merge(f.open("t1"), "t1")
	if r := f.ready(1, nil, nil, "r1").Repos[0]; len(r.Branches) != 1 || !branch(t, r, "t1").ReadyToArchive || r.ActiveWorktrees != 2 {
		t.Errorf("app: %+v", r)
	}

	// Without GitHub, only the phase counts, and then nobody has to ask.
	f.hub.Offline()
	f.ready(1, []string{offline}, nil)
	f.phase(dir, "done")
	f.ready(1, []string{offline}, nil, "r1")
	f.ready(0, nil, []string{"lib"}, "r1")
	f.hub.Online()

	mine := filepath.Join(dir, "lib-pr-2", "mine.txt")
	f.write(mine, "")
	f.ready(1, nil, nil)
	f.phase(dir, "posted")
	f.ready(1, nil, nil)
}

// TestReadyReviewsOfRepo looks up PRs of other repos as well, since a review needs them all.
func TestReadyReviewsOfRepo(t *testing.T) {
	f := newReviewFixture(t)
	_, both := f.review("both", f.prFixture, f.lib)
	_, one := f.review("one", f.prFixture)
	f.hub.Close(both[0])
	f.hub.Close(one[0])
	dir, _ := f.review("without")
	f.phase(dir, "done")
	app, lib := []string{"app"}, []string{"lib"}
	f.ready(1, nil, app, "one")
	f.ready(1, nil, lib)
	f.hub.Close(both[1])
	f.ready(1, nil, nil, "both", "one", "without")
	f.ready(1, nil, app, "both", "one")
	f.ready(1, nil, lib, "both")

	f.hub.Hide(f.origin)
	const hidden = "pull requests: gh can't see acme/app; checking without them"
	f.ready(1, []string{"app: " + hidden}, lib)
	f.ready(1, []string{"in app: " + hidden}, app)
	f.hub.Unhide(f.origin)
	f.git("remote", "set-url", "origin", "elsewhere")
	f.ready(1, []string{"app: pull requests: the URL of its origin doesn't name a repo on GitHub; checking without them"}, lib)

	// Under a new name, only the folders say which repo it is. Without kind, nobody asks.
	f.git("remote", "set-url", "origin", f.origin)
	f.configure(strings.Replace(f.appRepo, "app", "renamed", 1) + f.libRepo)
	f.ready(1, nil, []string{"renamed"}, "both", "one")
	f.configure(strings.Replace(f.appRepo, "kind = \"github\"\n", "", 1) + f.libRepo)
	f.ready(1, nil, nil, "without")
	f.ready(1, nil, app) // about the PR in lib
}

// TestReviewedPRFails has a PR that can't be read, which costs only the numbers of its repo.
func TestReviewedPRFails(t *testing.T) {
	f := newReviewFixture(t)
	_, bad := f.review("bad", f.prFixture)
	_, same := f.review("same", f.prFixture)
	_, other := f.review("other", f.lib)
	for _, n := range []int{bad[0], same[0], other[0]} {
		f.hub.Close(n)
	}
	f.branch("done", "origin/main")
	f.merge(f.open("done"), "done")
	f.hub.Edit(bad[0], func(pr *fakegh.PR) { pr.Checks = "NEW" })
	warning := []string{`in app: pull requests in review: GitHub's answer has an unknown statusCheckRollup "NEW" for PR #1; checking without them`}
	if r := f.ready(1, warning, nil, "other").Repos[0]; branch(t, r, "done").Verdict != "merged" {
		t.Errorf("app: %+v", r)
	}
	f.phase(filepath.Join(f.tasks, "same"), "done")
	f.ready(1, warning, nil, "other", "same")
}

// TestReviewedPRMissing has a PR that isn't in the repo, as after a change of its origin.
func TestReviewedPRMissing(t *testing.T) {
	f := newReviewFixture(t)
	dir, prs := f.review("moved", f.prFixture)
	_, other := f.review("other", f.prFixture)
	f.hub.Close(prs[0])
	f.hub.Close(other[0])
	f.ready(1, nil, nil, "moved", "other")
	f.add(dir, "app", 99, f.git("rev-parse", "origin/main"))
	f.ready(1, []string{"in app: pull requests in review: GitHub has no pull request #99 in acme/app; checking without it"}, nil, "other")
	f.phase(dir, "done")
	f.ready(1, nil, nil, "moved", "other")
}

// TestBranchInReview has branches that somebody checked out or recorded in a review, which
// mh task archive keeps.
func TestBranchInReview(t *testing.T) {
	f := newReviewFixture(t)
	dir, prs := f.review("r1", f.prFixture)
	wt := filepath.Join(dir, "app-pr-1")
	testutil.Git(t, wt, "switch", "--quiet", "-c", "fix")
	f.git("branch", "noted", "origin/main")
	if err := task.Update(dir, func(tf *task.File) error {
		tf.Branches = append(tf.Branches, task.Branch{Repo: "app", Branch: "noted"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	unowned := func(r *Repo) {
		t.Helper()
		fix, noted := branch(t, r, "fix"), branch(t, r, "noted")
		if fix.Owner != "" || fix.OwnerState != "" || fix.ReadyToArchive || fix.Verdict != "unique" || !slices.Equal(fix.Worktrees, []string{wt}) {
			t.Errorf("checked out: %+v", fix)
		}
		// The prompt cleanup-branches tells by this that the branch can't go.
		if len(r.Worktrees) != 0 {
			t.Errorf("worktrees %+v", r.Worktrees)
		}
		if noted.Owner != "" || noted.ReadyToArchive || noted.Verdict != "landed" {
			t.Errorf("recorded: %+v", noted)
		}
	}
	unowned(f.ready(1, nil, nil).Repos[0])
	f.hub.Close(prs[0])
	unowned(f.ready(1, nil, nil, "r1").Repos[0])

	p := f.check(Request{Branches: app("fix"), Worktrees: []string{wt}, Force: true})
	want := []Problem{{wt, "in the folder of active task r1, which is ready to archive: mh task archive r1"},
		{"app:fix", "in use in " + wt + ", in the folder of active task r1"}}
	if !slices.Equal(p.Problems, want) {
		t.Errorf("problems %+v, want %+v", p.Problems, want)
	}
	p = f.checked(Request{Branches: app("noted")})
	if n := f.requests(func() {
		if res, err := Delete(ctx, p); err != nil || len(res.Branches) != 1 {
			t.Errorf("%+v, %v", res, err)
		}
	}); n != 0 {
		t.Errorf("deleting made %d requests", n)
	}
}

// TestLeftoverTree has a worktree with somebody else's tree, whose hooks don't run unless it's
// in a development task.
func TestLeftoverTree(t *testing.T) {
	f := newReviewFixture(t)
	code := testutil.NewTreeCode(t, f.app)
	author := f.authors[f.prFixture]
	head := code.Commit(t, author, "author")
	testutil.Git(t, author, "push", "--quiet", "origin", "HEAD:refs/heads/theirs")
	f.git("-c", "core.hooksPath=/dev/null", "fetch", "--quiet", "origin")
	wt := filepath.Join(f.tasks, task.ArchivedDir, "r1", "app-pr-1")
	f.git("-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "hook.tree.enabled=false",
		"worktree", "add", "--quiet", "--detach", wt, head)
	theirs := func() []string {
		return slices.DeleteFunc(code.Ran(t), func(s string) bool { return !strings.HasPrefix(s, "author ") })
	}
	theirs()
	if w := f.inspectApp().Worktrees; len(w) != 1 || w[0].Dirty || w[0].Error != "" || w[0].Class != ClassArchived {
		t.Errorf("worktrees %+v", w)
	}
	if ran := theirs(); len(ran) > 0 {
		t.Errorf("the report ran %q", ran)
	}
	p := f.checked(Request{Worktrees: []string{wt}, Force: true})
	if res, err := Delete(ctx, p); err != nil || len(res.Worktrees) != 1 {
		t.Errorf("%+v, %v", res, err)
	}
	if ran := theirs(); len(ran) > 0 {
		t.Errorf("deleting ran %q", ran)
	}

	if res, err := task.New(ctx, f.l, task.NewOptions{Name: "d1", Repos: []string{"app"}, Base: "origin/theirs"}); err != nil || res.Failed() {
		t.Fatalf("%+v, %v", res, err)
	}
	f.write(filepath.Join(f.tasks, "d1", "progress.md"), "---\nphase: done\napproved: 2026-12-18\n---\n")
	theirs()
	f.inspectApp()
	if ran := theirs(); !slices.Contains(ran, "author fsmonitor") {
		t.Errorf("control: the report ran %q", ran)
	}
}
