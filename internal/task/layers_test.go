package task

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// layerTask is task t1 with three branches that share worktree lib, each with a commit on
// top of the one before: t1, t1-api and t1-ui, which is checked out.
type layerTask struct{ *branchTask }

var layers = []string{"t1", "t1-api", "t1-ui"}

func newLayerTask(t *testing.T) *layerTask {
	t.Helper()
	return layersIn(newBranchTask(t))
}

func layersIn(b *branchTask) *layerTask {
	t, l := b.t, &layerTask{b}
	testutil.Commit(t, l.wt, "t1.txt", "one\n", "Base layer")
	for _, name := range []string{"api", "ui"} {
		l.mustAdd(name, "")
		testutil.Commit(t, l.wt, name+".txt", "one\n", "Layer "+name)
	}
	return l
}

// commit adds a commit to a layer, and checks the one before out again.
func (l *layerTask) commit(branch string) {
	l.t.Helper()
	back := l.git("branch", "--show-current")
	l.git("switch", "--quiet", branch)
	testutil.Commit(l.t, l.wt, "more-"+branch+".txt", "more\n", "More")
	l.git("switch", "--quiet", back)
}

func (l *layerTask) push() {
	l.t.Helper()
	l.git(append([]string{"push", "--quiet", "origin"}, layers...)...)
}

func (l *layerTask) dropRecord() {
	l.t.Helper()
	if err := Update(l.dir, func(f *File) error { f.Worktrees = nil; return nil }); err != nil {
		l.t.Fatal(err)
	}
}

func (l *layerTask) left() (names []string) {
	l.t.Helper()
	for _, b := range layers {
		if l.branchExists(l.lib, b) {
			names = append(names, b)
		}
	}
	return names
}

func (l *layerTask) unlanded() []string {
	l.t.Helper()
	ctx := context.Background()
	got, err := Unlanded(ctx, Describe(ctx, l.c, l.entry("t1")), nil)
	if err != nil {
		l.t.Error(err)
	}
	return blockerTexts(got)
}

func unsafeLayer(b string) string {
	return "lib: branch " + b + " has commits that aren't in origin/main or pushed to origin/" + b
}

func TestTeardownLayers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(l *layerTask)
		gone  []string // afterwards; nothing says that t1 is the task's without the record
	}{
		{"all there", func(*layerTask) {}, layers},
		{"without the folder", func(l *layerTask) { removeAll(l.t, l.wt) }, layers},
		{"without the folder and its record", func(l *layerTask) { removeAll(l.t, l.wt); l.dropRecord() }, layers[1:]},
		{"without the record", func(l *layerTask) { l.dropRecord() }, layers[1:]},
	} {
		for _, archive := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, archive %v", tc.name, archive), func(t *testing.T) {
				l := newLayerTask(t)
				l.push()
				l.commit("t1-api")
				tc.setup(l)
				refusedWith(t, l.teardown("t1", false, archive), unsafeLayer("t1-api"))
				if left := l.left(); !slices.Equal(left, layers) || !exists(FilePath(l.dir)) {
					t.Fatalf("a refusal left %q", left)
				}
				testutil.Git(t, l.lib, "push", "--quiet", "origin", "t1-api")
				res := l.teardown("t1", false, archive)
				if res.Refused || len(res.Problems)+len(res.Errors)+len(res.Warnings) > 0 || exists(l.dir) {
					t.Fatalf("%+v", res)
				}
				if left := l.left(); len(left)+len(tc.gone) != len(layers) {
					t.Errorf("left %q", left)
				}
				if len(res.Worktrees) != 1 || res.Worktrees[0].Dir != "lib" || !slices.Equal(slices.Sorted(slices.Values(res.Worktrees[0].Branches)), tc.gone) {
					t.Errorf("reported %+v, want %q deleted", res.Worktrees, tc.gone)
				}
			})
		}
	}
}

func TestTeardownLayersProblems(t *testing.T) {
	l := newLayerTask(t)
	l.push()
	l.recordBranch("t1", Branch{Repo: "../lib", Branch: "x"})
	l.recordBranch("t1", Branch{Repo: "../lib", Branch: "y"})
	delete(l.c.Repos, "lib")
	const outside = `task.toml records worktree "../lib", which isn't a folder in the task`
	refusedWith(t, l.teardown("t1", false, true), outside+"; ignoring it") // the folder leads to the repo
	if got, want := l.unlanded()[3:], []string{outside}; !slices.Equal(got, want) {
		t.Errorf("Unlanded = %q, want %q", got, want)
	}
	removeAll(t, l.wt)
	const gone = "lib: folder is gone and repo lib isn't configured, so branches t1, t1-api, t1-ui can't be checked"
	refusedWith(t, l.teardown("t1", false, true), outside+"; ignoring it", gone)
	if got, want := l.unlanded(), []string{gone, outside}; !slices.Equal(got, want) {
		t.Errorf("Unlanded = %q, want %q", got, want)
	}
}

// A layer that was deleted by hand is skipped, and one that's checked out elsewhere kept.
func TestTeardownLayersKept(t *testing.T) {
	l := newLayerTask(t)
	l.push()
	l.git("branch", "--quiet", "-D", "t1")
	elsewhere := filepath.Join(l.env.Root, "elsewhere")
	testutil.Git(t, l.lib, "worktree", "add", "--quiet", elsewhere, "t1-api")
	testutil.Commit(t, elsewhere, "more.txt", "more\n", "More")
	res := l.teardown("t1", false, true)
	archivedOK(t, res)
	if left := l.left(); !slices.Equal(left, []string{"t1-api"}) || !slices.Equal(res.Notes, []string{"lib: keeping branch t1-api, checked out in " + elsewhere}) {
		t.Errorf("left %q, notes %q", left, res.Notes)
	}
}

// Every layer's PR is looked up, also that of one whose local branch is gone.
func TestArchiveLayersMerged(t *testing.T) {
	b := newBranchTask(t)
	hub, origin := testutil.FakeGH(t), testutil.OriginFor(t, "acme", "lib")
	hub.DeleteBranches()
	b.git("remote", "set-url", "origin", origin)
	b.git("fetch", "--quiet", "origin")
	b.git("reset", "--quiet", "--hard", "origin/main")
	l := layersIn(b)
	l.push()
	// The top layer went into the middle one's PR.
	l.git("branch", "--quiet", "--force", "t1-api", "t1-ui")
	l.git("push", "--quiet", "origin", "t1-api")
	hub.SquashMerge(hub.Open(origin, "t1", "main"))
	hub.SquashMerge(hub.Open(origin, "t1-api", "main"))
	other := testutil.Clone(t, origin)
	for _, name := range []string{"t1", "api", "ui"} {
		testutil.Commit(t, other, name+".txt", "later\n", "Change "+name)
	}
	testutil.Git(t, other, "push", "--quiet", "origin", "HEAD:main", ":t1-ui")
	l.git("fetch", "--quiet", "--prune", "origin")
	l.git("branch", "--quiet", "-D", "t1-api")

	refusedWith(t, l.teardown("t1", false, true), unsafeLayer("t1-ui"), unsafeLayer("t1"))
	o := TeardownOptions{PRs: func(q PRQuery) landing.PRs {
		return github.Evidence(github.Run, github.Offer{Main: q.Main, Branches: q.Branches, Warn: q.Warn})
	}}
	archivedOK(t, l.teardownWith("t1", o, true))
	if left := l.left(); len(left) > 0 {
		t.Errorf("left %q", left)
	}
}

// The survivor has the work only in a layer that's checked out nowhere.
func TestArchiveAbsorbedByLayer(t *testing.T) {
	l := newLayerTask(t)
	l.new(NewOptions{Name: "t2", Repos: []string{"lib"}})
	testutil.Commit(t, filepath.Join(l.tasks, "t2", "lib"), "two.txt", "two\n", "Two")
	refusedWith(t, l.absorb("t2", "t1"), "lib: branch t2 has commits that aren't in origin/main, pushed to origin/t2, or in task t1")
	l.git("switch", "--quiet", "t1-api")
	l.git("merge", "--quiet", "--no-edit", "t2")
	l.git("switch", "--quiet", "t1-ui")
	archivedOK(t, l.absorb("t2", "t1"))
}

func TestReadinessLayers(t *testing.T) {
	l := newLayerTask(t)
	land := func() {
		t.Helper()
		l.git("push", "--quiet", "origin", "t1-ui:main")
		testutil.Git(t, l.lib, "fetch", "--quiet", "origin")
	}
	want := func(what string, want ...string) {
		t.Helper()
		for i, b := range want {
			want[i] = "lib: branch " + b + " has commits that haven't landed on origin/main"
		}
		if got := l.unlanded(); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	want("nothing landed", "t1-ui", "t1", "t1-api")
	land()
	want("all landed")
	l.commit("t1-api")
	want("a commit in the middle", "t1-api")
	removeAll(t, l.wt)
	want("without the folder", "t1-api")
	l.dropRecord()
	want("without its record", "t1-api")

	// git still has the top layer checked out in the folder that's gone.
	testutil.Commit(t, l.lib, "x.txt", "x\n", "X")
	testutil.Git(t, l.lib, "update-ref", "refs/heads/t1-ui", "HEAD")
	want("a commit in the top layer", "t1-api", "t1-ui")
	// An archive would keep a branch that's checked out elsewhere.
	testutil.Git(t, l.lib, "switch", "--quiet", "t1-api")
	want("the middle layer in the main checkout", "t1-ui")
}

func TestPastBaseLayers(t *testing.T) {
	b := newBranchTask(t)
	past := func() bool {
		t.Helper()
		ctx := context.Background()
		got, err := PastBase(ctx, Describe(ctx, b.c, b.entry("t1")))
		if err != nil {
			t.Error(err)
		}
		return got
	}
	b.mustAdd("api", "")
	if past() {
		t.Error("past the base without a commit")
	}
	testutil.Commit(t, b.wt, "a.txt", "a\n", "A")
	b.git("switch", "--quiet", "t1")
	if !past() {
		t.Error("the layer's commit doesn't count")
	}
	removeAll(t, b.wt)
	if !past() {
		t.Error("the layer's commit doesn't count without the folder")
	}
}

// A record can name a folder outside the task after an edit by hand, even one of another
// worktree.
func TestLayerOutsideTask(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"lib"}})
	base := testutil.Git(t, f.app, "rev-parse", "HEAD")
	outside := filepath.Join(f.tasks, "outside")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "theirs", outside)
	testutil.Commit(t, outside, "a.txt", "a\n", "A")
	f.recordBranch("t1", Branch{Repo: "../outside", Branch: "theirs", BaseSHA: base})

	ctx := context.Background()
	in := Describe(ctx, f.c, f.entry("t1"))
	if b := in.Branches[0]; b.Exists || b.Worktree != "" || b.Error == "" || in.RepoOf(b) != "../outside" {
		t.Errorf("branch %+v, of repo %q", b, in.RepoOf(b))
	}
	if past, err := PastBase(ctx, in); err != nil || past {
		t.Errorf("PastBase = %v, %v", past, err)
	}
	if got, err := Unlanded(ctx, in, nil); err != nil || !slices.Equal(blockerTexts(got), []string{notAFolder("../outside")}) {
		t.Errorf("Unlanded = %+v, %v", got, err)
	}
	if past, err := PastBase(ctx, &Info{Branches: in.Branches}); err != nil || past { // not from Describe
		t.Errorf("without a worktree: PastBase = %v, %v", past, err)
	}
}

func TestRemoveWorktreeLayers(t *testing.T) {
	s := newStepTask(t)
	api, err := AddBranch(context.Background(), s.c, s.entry("t1"), BranchOptions{Repo: "app", Name: "api"})
	if err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, s.wt, "switch", "--quiet", "t1")

	// Nothing but the layer has the step's commit.
	tip := testutil.Commit(t, s.step, "step.txt", "step\n", "Step 1")
	s.refused("app-s1", RemoveWorktreeOptions{}, "1 commit that isn't in another branch of the task")
	testutil.Git(t, s.step, "switch", "--quiet", api.Branch)
	testutil.Git(t, s.step, "merge", "--quiet", "--ff-only", "t1-s1")
	testutil.Commit(t, s.step, "api.txt", "api\n", "Only in the layer")

	prs := &fakePRs{f: s.fixture}
	res := s.remove(RemoveWorktreeOptions{PRs: prs.find})
	if !slices.Equal(res.Branches, []events.DeletedBranch{{Name: "t1-s1", SHA: tip}}) || res.Forced ||
		!slices.Equal(res.Notes, []string{"app-s1: keeping branch t1-api, which the task records for app"}) {
		t.Errorf("result %+v", res)
	}
	if !s.branchExists(s.app, "t1-api") || s.branchExists(s.app, "t1-s1") {
		t.Error(strings.ReplaceAll(testutil.Git(t, s.app, "branch"), "\n", ","))
	}
	prs.want(0, PRQuery{Main: s.app, Branches: []string{"t1-s1", "t1-api", "t1"}})
}
