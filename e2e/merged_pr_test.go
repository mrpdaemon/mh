package e2e

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// prRepo is acme/app on a fake GitHub that deletes merged branches, and task t1 with two
// commits in it, pushed, and a PR.
type prRepo struct {
	*testing.T
	hub                          *fakegh.Hub
	root, origin, app, tasks, wt string
	pr                           int
}

func newPRRepo(t *testing.T) *prRepo {
	t.Helper()
	r := newPRTask(t)
	r.pr = r.layer(r.wt, "t1", "main")
	return r
}

// newPRTask is newPRRepo without the commits and the PR.
func newPRTask(t *testing.T) *prRepo {
	t.Helper()
	e := testutil.Env(t)
	r := &prRepo{T: t, hub: testutil.FakeGH(t), root: e.Root, origin: testutil.OriginFor(t, "acme", "app"), tasks: filepath.Join(e.Root, "tasks")}
	r.app, r.wt = testutil.Clone(t, r.origin), filepath.Join(r.tasks, "t1", "app")
	r.hub.DeleteBranches()
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+r.tasks+"\"\n[repos.app]\npath = \""+r.app+"\"\nkind = \"github\"\n[runner]\nkind = \"terminal\"\n")
	mustMH(t, r.root, "task", "new", "t1", "--repos", "app", "--no-run")
	return r
}

// layer commits twice to a branch, pushes it and opens a PR.
func (r *prRepo) layer(wt, branch, base string) int {
	r.Helper()
	r.commitTwice(wt, branch)
	r.hub.Push(wt, branch)
	return r.hub.Open(r.origin, branch, base)
}

func (r *prRepo) commitTwice(wt, branch string) {
	r.Helper()
	testutil.Commit(r, wt, branch+".txt", "one\n", branch+" one")
	testutil.Commit(r, wt, branch+".txt", "two\n", branch+" two")
}

// upstream commits to the default branch of the origin.
func (r *prRepo) upstream(file, content string) {
	r.Helper()
	other := testutil.Clone(r, r.origin)
	testutil.Commit(r, other, file, content, "Change "+file)
	testutil.Git(r, other, "push", "--quiet", "origin", "HEAD:main")
}

// prune drops origin/<branch> of the deleted branches, which would still count as pushed.
func (r *prRepo) prune() {
	r.Helper()
	testutil.Git(r, r.app, "fetch", "--quiet", "--prune", "origin")
}

// refused expects a teardown to need --force because of one branch only, with the rest of that
// line and a warning, or "" for either.
func (r *prRepo) refused(verb, branch, pr, warning string) {
	r.Helper()
	want := "mh: problems:\n  app: branch " + branch + " has commits that aren't in origin/main or pushed to origin/" + branch + pr + "\nmh: nothing was changed; "
	if warning != "" {
		want = "mh: warning: " + warning + "\n" + want
	}
	if res := mh(r.T, r.root, nil, "task", verb, "t1"); res.code != 1 || !strings.HasPrefix(res.stderr, want) || !branchExists(r.T, r.app, branch) {
		r.Errorf("%s: %+v, want %s", verb, res, want)
	}
}

// done expects a teardown without --force to work, after n requests.
func (r *prRepo) done(verb string, n int, branches ...string) {
	r.Helper()
	before := len(r.hub.Requests())
	if res := mh(r.T, r.root, nil, "task", verb, "t1"); res.code != 0 || res.stderr != "" {
		r.Fatalf("%s: %+v", verb, res)
	}
	if got := len(r.hub.Requests()) - before; got != n {
		r.Errorf("%s made %d requests, want %d", verb, got, n)
	}
	for _, b := range branches {
		if branchExists(r.T, r.app, b) {
			r.Errorf("%s kept branch %s", verb, b)
		}
	}
}

func TestArchiveSquashMerged(t *testing.T) {
	t.Run("nothing else changed", func(t *testing.T) {
		r := newPRRepo(t)
		r.hub.SquashMerge(r.pr)
		r.prune()
		r.done("archive", 0, "t1") // its content is in the default branch
	})
	for _, verb := range []string{"archive", "delete"} {
		t.Run(verb+" after the same lines changed", func(t *testing.T) {
			r := newPRRepo(t)
			r.hub.SquashMerge(r.pr)
			r.upstream("t1.txt", "later\n")
			r.prune()
			r.hub.Offline()
			r.refused(verb, "t1", "", "app: pull requests: error connecting to api.github.com; checking without them")
			r.hub.Online()
			r.done(verb, 1, "t1")
		})
	}
	t.Run("a commit after the merge", func(t *testing.T) {
		r := newPRRepo(t)
		r.hub.SquashMerge(r.pr)
		r.upstream("t1.txt", "later\n")
		testutil.Commit(t, r.wt, "more.txt", "more\n", "More")
		r.prune()
		r.refused("archive", "t1", "; pull request #1 was merged without some of them"+syncHint, "")
		testutil.Git(t, r.wt, "reset", "--quiet", "--hard", "HEAD~1")
		r.done("archive", 1, "t1")
	})
	t.Run("a repo that isn't on GitHub", func(t *testing.T) {
		r := newPRRepo(t)
		mustMH(t, r.root, "config", "set", "repos.app.kind", "git")
		r.hub.SquashMerge(r.pr)
		r.upstream("t1.txt", "later\n")
		r.prune()
		before := len(r.hub.Requests())
		r.refused("archive", "t1", "", "")
		if len(r.hub.Requests()) != before {
			t.Error("mh asked GitHub")
		}
	})
}

// A PR from an earlier branch of the same name doesn't cover the new one.
func TestArchiveReusedBranchName(t *testing.T) {
	r := newPRRepo(t)
	r.hub.SquashMerge(r.pr)
	r.upstream("t1.txt", "later\n")
	r.prune()
	r.done("archive", 1, "t1")
	mustMH(t, r.root, "task", "new", "t1", "--repos", "app", "--no-run")
	testutil.Commit(t, r.wt, "new.txt", "new\n", "New work")
	r.refused("archive", "t1", "; pull request #1 was merged without some of them"+syncHint, "")
	r.refused("delete", "t1", "; pull request #1 was merged without some of them"+syncHint, "")
}

func TestArchiveStackMergedAtOnce(t *testing.T) {
	r := newPRRepo(t)
	mustMH(t, filepath.Join(r.tasks, "t1"), "task", "add-worktree", "app", "--name", "up")
	up := r.layer(filepath.Join(r.tasks, "t1", "app-up"), "t1-up", "t1")
	r.hub.Stack(r.pr, up)
	r.hub.MergeStack(r.pr, up)
	r.upstream("t1.txt", "later\n")
	r.upstream("t1-up.txt", "later\n")
	r.prune()
	r.done("archive", 1, "t1", "t1-up")
}

func TestRmWorktreeMergedPR(t *testing.T) {
	r := newPRRepo(t)
	dir := filepath.Join(r.tasks, "t1")
	mustMH(t, dir, "task", "add-worktree", "app", "--name", "side", "--base", "origin/main")
	side := r.layer(filepath.Join(dir, "app-side"), "t1-side", "main")
	r.hub.SquashMerge(side)
	r.upstream("t1-side.txt", "later\n")
	r.prune()
	r.hub.Offline()
	const want = "landed or pushed\napp: pull requests: error connecting to api.github.com; checking without them\nnothing was changed"
	if res := mh(t, dir, nil, "task", "rm-worktree", "app-side"); res.code != 1 || !strings.Contains(res.stderr, want) {
		t.Errorf("offline: %+v, want %s", res, want)
	}
	r.hub.Online()
	wt := filepath.Join(dir, "app-side")
	testutil.Commit(t, wt, "more.txt", "more\n", "More")
	if res := mh(t, dir, nil, "task", "rm-worktree", "app-side"); res.code != 1 || !strings.Contains(res.stderr, "pull request #2 was merged without some of them"+syncHint+"\n") {
		t.Errorf("a commit after the merge: %+v", res)
	}
	testutil.Git(t, wt, "reset", "--quiet", "--hard", "HEAD~1")
	if res := mustMH(t, dir, "task", "rm-worktree", "app-side"); res.stderr != "" || branchExists(t, r.app, "t1-side") {
		t.Errorf("rm-worktree: %+v", res)
	}
}

const syncHint = "; mh task sync moves a branch that's from before a rebase of its pull request"

// GitHub rebases the upper branch once the lower one is merged. The user's branch from
// before that is only covered after a sync.
func TestArchiveAfterRestack(t *testing.T) {
	r := newPRRepo(t)
	wt := filepath.Join(r.tasks, "t1", "app-up")
	mustMH(t, filepath.Join(r.tasks, "t1"), "task", "add-worktree", "app", "--name", "up")
	up := r.layer(wt, "t1-up", "t1")
	r.hub.Stack(r.pr, up)
	mustMH(t, r.root, "task", "status", "t1") // which logs the heads that are pruned below
	r.hub.SquashMerge(r.pr)
	r.hub.SquashMerge(up)
	r.upstream("t1.txt", "later\n")
	r.upstream("t1-up.txt", "later\n")
	r.prune()
	if res := mh(t, r.root, nil, "task", "archive", "t1"); res.code != 1 || strings.Contains(res.stderr, "app: ") ||
		!strings.Contains(res.stderr, "app-up: branch t1-up has commits that aren't in origin/main or pushed to origin/t1-up; pull request #2 was merged without some of them"+syncHint+"\n") {
		t.Errorf("before the sync: %+v", res)
	}
	mustMH(t, r.root, "task", "sync", "t1")
	r.done("archive", 1, "t1", "t1-up")
}

// After a rebase of your own, the branch that you pushed is covered, and one from before isn't.
func TestArchiveAfterRebase(t *testing.T) {
	r := newPRRepo(t)
	r.upstream("other.txt", "other\n")
	testutil.Git(t, r.wt, "fetch", "--quiet", "origin", "main")
	old := testutil.Git(t, r.wt, "rev-parse", "HEAD")
	testutil.Git(t, r.wt, "rebase", "--quiet", "origin/main")
	r.hub.Push(r.wt, "t1")
	r.hub.SquashMerge(r.pr)
	r.upstream("t1.txt", "later\n")
	r.prune()
	head := testutil.Git(t, r.wt, "rev-parse", "HEAD")
	testutil.Git(t, r.wt, "reset", "--quiet", "--hard", old)
	r.refused("archive", "t1", "; pull request #1 was merged without some of them"+syncHint, "")
	testutil.Git(t, r.wt, "reset", "--quiet", "--hard", head)
	r.done("archive", 1, "t1")
}
