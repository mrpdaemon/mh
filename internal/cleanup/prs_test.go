package cleanup

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// prFixture is a fixture whose repo app is acme/app on a fake GitHub that deletes merged
// branches.
type prFixture struct {
	*fixture
	hub *fakegh.Hub
}

func newPRFixture(t *testing.T) *prFixture {
	t.Helper()
	f := &prFixture{fixture: newFixture(t), hub: testutil.FakeGH(t)}
	f.origin = testutil.OriginFor(t, "acme", "app")
	f.app = testutil.Clone(t, f.origin)
	f.configure("[repos.app]\npath = \"" + f.app + "\"\nkind = \"github\"\n")
	f.hub.DeleteBranches()
	return f
}

// branch makes a branch with two commits on top of base, without a worktree.
func (f *prFixture) branch(name, base string) {
	f.Helper()
	wt := filepath.Join(f.root, "making-"+name)
	f.git("worktree", "add", "--quiet", "--no-track", "-b", name, wt, base)
	testutil.Commit(f, wt, name+".txt", "one\n", name+" one")
	testutil.Commit(f, wt, name+".txt", "two\n", name+" two")
	f.git("worktree", "remove", wt)
}

// open pushes a branch and opens a PR for it.
func (f *prFixture) open(name string) int {
	f.Helper()
	f.git("push", "--quiet", "origin", name)
	return f.hub.Open(f.origin, name, "main")
}

// merge squash-merges a PR, and then changes the lines that branch name changed.
func (f *prFixture) merge(number int, name string) {
	f.Helper()
	f.hub.SquashMerge(number)
	f.upstream(name + ".txt")
}

func (f *prFixture) upstream(file string) {
	f.Helper()
	other := testutil.Clone(f, f.origin)
	testutil.Commit(f, other, file, "later\n", "Change "+file)
	testutil.Git(f, other, "push", "--quiet", "origin", "HEAD:main")
}

// commit adds a commit to a branch that isn't checked out.
func (f *prFixture) commit(name string) {
	f.Helper()
	wt := filepath.Join(f.root, "more")
	f.git("worktree", "add", "--quiet", wt, name)
	testutil.Commit(f, wt, "more.txt", "more\n", "More")
	f.git("worktree", "remove", wt)
}

// requests is how often gh was asked while do ran.
func (f *prFixture) requests(do func()) int {
	f.Helper()
	before := len(f.hub.Requests())
	do()
	return len(f.hub.Requests()) - before
}

// want checks the verdict and the PR of branches, each given as "name verdict #number state",
// after n requests, and all the warnings.
func (f *prFixture) want(n int, warnings []string, branches ...string) {
	f.Helper()
	var rep *Report
	if got := f.requests(func() { rep = f.inspect() }); got != n {
		f.Errorf("%d requests, want %d", got, n)
	}
	got, warned := []string{}, slices.Clone(rep.Warnings)
	for _, r := range rep.Repos {
		warned = append(warned, r.Warnings...)
		for _, b := range r.Branches {
			line := b.Branch + " " + b.Verdict
			if b.PR != nil {
				line += " " + b.PR.URL[strings.LastIndex(b.PR.URL, "/"):] + " " + b.PR.State
			}
			if (b.Verdict == "unique") != (b.Commits > 0) {
				f.Errorf("%s: %d commits", line, b.Commits)
			}
			got = append(got, strings.Replace(line, "/", "#", 1))
		}
	}
	if !slices.Equal(got, branches) {
		f.Errorf("branches:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(branches, "\n"))
	}
	for i, w := range warned {
		if before, _, failed := strings.Cut(w, "fetch failed: "); failed {
			warned[i] = before + "fetch failed"
		}
	}
	if !slices.Equal(warned, warnings) {
		f.Errorf("warnings %q, want %q", warned, warnings)
	}
}

func TestMergedPRs(t *testing.T) {
	f := newPRFixture(t)
	for _, b := range []string{"closed", "contained", "done", "more", "open"} {
		f.branch(b, "origin/main")
	}
	f.hub.Close(f.open("closed"))
	f.hub.SquashMerge(f.open("contained"))
	done, more := f.open("done"), f.open("more")
	f.merge(done, "done")
	f.merge(more, "more")
	f.open("open")
	f.commit("more")
	f.git("branch", "step", "done~1") // never pushed, but in done's PR
	f.git("branch", "old", "origin/main")

	// Someone else had a PR from a branch of the same name.
	other := testutil.Clone(t, f.origin)
	testutil.Commit(t, other, "reused.txt", "theirs\n", "Theirs")
	f.hub.Push(other, "reused")
	f.merge(f.hub.Open(f.origin, "reused", "main"), "reused")
	f.branch("reused", "origin/main")

	refs := f.git("for-each-ref", "refs/heads", "refs/pull")
	f.want(1, nil, "closed pushed #1 closed", "contained contained", "done merged #3 merged", "more unique #4 merged", "old landed",
		"open pushed #5 open", "reused unique #6 merged", "step merged")
	if now := f.git("for-each-ref", "refs/heads", "refs/pull"); now != refs {
		t.Errorf("refs:\n%s\nbefore:\n%s", now, refs)
	}

	for name, fail := range map[string]func(){"error connecting to api.github.com": f.hub.Offline, "gh isn't logged in": f.hub.LoggedOut} {
		fail()
		f.want(1, []string{"pull requests: " + name + "; checking without them"},
			"closed pushed", "contained contained", "done unique", "more unique", "old landed", "open pushed", "reused unique", "step unique")
	}
	f.hub.Online()
	f.configure("[repos.app]\npath = \"" + f.app + "\"\n")
	f.want(0, nil, "closed pushed", "contained contained", "done unique", "more unique", "old landed", "open pushed", "reused unique", "step unique")
}

// TestPRsOfSeveralRepos asks about all of them at once. What's wrong with one doesn't
// affect the others.
func TestPRsOfSeveralRepos(t *testing.T) {
	f := newPRFixture(t)
	lib := &prFixture{fixture: &fixture{T: t, root: f.root, origin: testutil.OriginFor(t, "acme", "lib")}, hub: f.hub}
	lib.app = testutil.Clone(t, lib.origin)
	f.configure("[repos.app]\npath = \"" + f.app + "\"\nkind = \"github\"\n[repos.lib]\npath = \"" + lib.app + "\"\nkind = \"github\"\ndelivery = \"merge\"\n" +
		"[repos.gone]\npath = \"" + filepath.Join(f.root, "gone") + "\"\nkind = \"github\"\n")
	fresh := testutil.Clone(t, f.origin)
	f.want(0, nil) // no branches to ask about
	f.branch("a", "origin/main")
	f.merge(f.open("a"), "a")
	lib.branch("b", "origin/main")
	lib.merge(lib.open("b"), "b")
	f.want(1, nil, "a merged #1 merged", "b merged #2 merged")
	f.hub.Hide(lib.origin)
	f.want(1, []string{"pull requests: gh can't see acme/lib; checking without them"}, "a merged #1 merged", "b unique")
	f.git("remote", "set-url", "origin", "app")
	f.want(1, []string{"fetch failed", "pull requests: the URL of its origin doesn't name a repo on GitHub; checking without them",
		"pull requests: gh can't see acme/lib; checking without them"}, "a pushed", "b unique")

	testutil.Git(t, f.origin, "update-ref", "-d", "refs/pull/1/head")
	testutil.Git(t, fresh, "switch", "--quiet", "-c", "a")
	testutil.Commit(t, fresh, "a.txt", "mine\n", "Mine")
	f.configure("[repos.app]\npath = \"" + fresh + "\"\nkind = \"github\"\n")
	rep := f.inspect()
	if w := rep.Repos[0].Warnings; len(w) != 1 || !strings.HasPrefix(w[0], "pull request #1: fetch failed: ") || branch(t, rep.Repos[0], "a").Verdict != "unique" {
		t.Errorf("a head that can't be fetched: %+v", rep.Repos[0])
	}
}

// TestDeleteAsksOnce deletes by the answer that the user saw, whatever GitHub says since.
func TestDeleteAsksOnce(t *testing.T) {
	f := newPRFixture(t)
	f.branch("done", "origin/main")
	f.merge(f.open("done"), "done")
	f.hub.Offline()
	p := f.check(Request{Branches: app("done")})
	if len(p.Problems) != 1 || !strings.Contains(p.Problems[0].Message, "has commits that aren't in origin/main or pushed to origin/done: 2;") {
		t.Errorf("offline: %+v", p.Problems)
	}
	f.hub.Online()

	remove := func(p *Plan) (res *Result) {
		t.Helper()
		var err error
		if n := f.requests(func() { res, err = Delete(ctx, p) }); err != nil || n != 0 {
			t.Fatalf("%v, %d requests", err, n)
		}
		return res
	}
	p = f.checked(Request{Branches: app("done")})
	f.commit("done")
	f.hub.Offline()
	if res := remove(p); len(res.Problems) != 1 {
		t.Errorf("with a commit since the check: %+v", res)
	}
	f.git("update-ref", "refs/heads/done", "done~1")
	if res := remove(p); len(res.Problems) != 0 || len(res.Branches) != 1 {
		t.Errorf("%+v", res)
	}
}

// TestPRByNumber has branches that were made to review PRs, one of them from a fork.
func TestPRByNumber(t *testing.T) {
	f := newPRFixture(t)
	fork := testutil.Clone(t, f.origin)
	testutil.Git(t, fork, "switch", "--quiet", "-c", "theirs")
	testutil.Commit(t, fork, "theirs.txt", "one\n", "Theirs")
	f.hub.Push(fork, "theirs")
	n := f.hub.Open(f.origin, "theirs", "main")
	f.git("fetch", "--quiet", "origin", "refs/pull/1/head:pr-1")
	testutil.Commit(t, fork, "theirs.txt", "two\n", "More of theirs") // neither pr-1 nor the repo has it
	f.hub.Push(fork, "theirs")
	f.hub.Edit(n, func(pr *fakegh.PR) { pr.Fork = true })
	testutil.Git(t, f.origin, "update-ref", "-d", "refs/heads/theirs")
	f.want(2, nil, "pr-1 pushed #1 open")
	f.hub.Close(n)
	f.want(2, nil, "pr-1 pushed #1 closed")

	f.git("branch", "mine", "pr-1") // not named for the PR, which nobody merged
	f.git("branch", "pr-7", "pr-1")
	f.git("branch", "pr-01", "pr-1")
	f.git("branch", "pr-20261230120000", "pr-1")
	f.want(2, nil, "mine unique", "pr-01 unique", "pr-1 pushed #1 closed", "pr-20261230120000 unique", "pr-7 unique")
	if p := f.check(Request{Branches: app("pr-1", "pr-7")}); len(p.Problems) != 1 || p.Problems[0].Item != "app:pr-7" {
		t.Errorf("problems: %+v", p.Problems)
	}

	p := f.checked(Request{Branches: app("pr-1")})
	f.hub.Offline()
	f.want(1, []string{"pull requests: error connecting to api.github.com; checking without them"},
		"mine unique", "pr-01 unique", "pr-1 unique", "pr-20261230120000 unique", "pr-7 unique")
	if n := f.requests(func() {
		if res, err := Delete(ctx, p); err != nil || len(res.Branches) != 1 {
			t.Errorf("%+v, %v", res, err)
		}
	}); n != 0 {
		t.Errorf("deleting made %d requests", n)
	}
	f.hub.Online()

	f.git("branch", "pr-1", "mine")
	f.commit("pr-1")
	f.want(2, nil, "mine unique", "pr-01 unique", "pr-1 unique #1 closed", "pr-20261230120000 unique", "pr-7 unique")
}

// TestPRByNumberReplaced has a branch from before the PR's author rewrote it.
func TestPRByNumberReplaced(t *testing.T) {
	f := newPRFixture(t)
	other := testutil.Clone(t, f.origin)
	testutil.Commit(t, other, "theirs.txt", "one\n", "Theirs")
	f.hub.Push(other, "theirs")
	f.hub.Open(f.origin, "theirs", "main")
	f.git("fetch", "--quiet", "origin", "refs/pull/1/head:pr-1")
	testutil.Git(t, other, "commit", "--quiet", "--amend", "-m", "Again")
	f.hub.Push(other, "theirs")
	testutil.Git(t, f.origin, "update-ref", "-d", "refs/heads/theirs")
	testutil.Git(t, f.origin, "update-ref", "refs/pull/1/head", "main")
	f.want(2, []string{"pull request #1: GitHub gave another head than the one it named; checking without it"}, "pr-1 unique #1 open")
	testutil.Git(t, f.origin, "update-ref", "refs/pull/1/head", testutil.Git(t, other, "rev-parse", "HEAD"))
	f.want(2, nil, "pr-1 unique #1 open")

	// With a PR of its own, it's that one that counts.
	f.git("push", "--quiet", "origin", "pr-1")
	f.hub.Open(f.origin, "pr-1", "main")
	f.want(2, nil, "pr-1 pushed #2 open")
}

// TestReadyByMergedPR has a task whose work only a merged PR shows to have landed.
func TestReadyByMergedPR(t *testing.T) {
	f := newPRFixture(t)
	lib := testutil.Clone(t, testutil.Origin(t))
	f.configure("[repos.app]\npath = \"" + f.app + "\"\nkind = \"github\"\n[repos.lib]\npath = \"" + lib + "\"\n")
	dir := f.new("t1", "app", "lib")
	wt := filepath.Join(dir, "app")
	testutil.Commit(t, wt, "t1.txt", "one\n", "One")
	f.git("branch", "loose", "t1") // in the PR too, but no task's
	testutil.Commit(t, wt, "t1.txt", "two\n", "Two")
	n := f.open("t1")
	f.want(1, nil, "loose unique")
	f.write(filepath.Join(dir, "progress.md"), "---\nphase: done\napproved: 2026-12-18\n---\n")
	f.want(1, nil, "loose unique") // the PR is still open
	f.merge(n, "t1")

	f.hub.Offline()
	f.want(1, []string{"pull requests: error connecting to api.github.com; checking without them"}, "loose unique")
	f.hub.Online()
	f.want(1, nil, "loose merged", "t1 merged #1 merged", "t1 landed")
	for _, r := range f.inspect().Repos {
		if b := branch(t, r, "t1"); !b.ReadyToArchive || b.Owner != "t1" || b.OwnerState != OwnerActive {
			t.Errorf("%s: %+v", r.Repo, b)
		}
	}
	const owned = "belongs to active task t1"
	if p := f.check(Request{Branches: app("t1"), Force: true}); len(p.Problems) != 1 || p.Problems[0].Message != owned+", which is ready to archive: mh task archive t1" {
		t.Errorf("problems: %+v", p.Problems)
	}

	// Without the repo in the report, nothing is known about its PRs.
	if r := f.inspect("lib").Repos[0]; len(r.Branches) != 0 {
		t.Errorf("only lib: %+v", r.Branches)
	}

	// Another branch's PR doesn't count, as mh task archive doesn't look it up.
	f.branch("other", "origin/main")
	testutil.Git(t, wt, "reset", "--quiet", "--hard", "other")
	f.merge(f.open("other"), "other")
	f.want(1, nil, "loose merged", "other merged #2 merged")

	testutil.Git(t, wt, "reset", "--quiet", "--hard", "t1@{1}")
	testutil.Commit(t, wt, "more.txt", "more\n", "More")
	f.want(1, nil, "loose merged", "other merged #2 merged")
	if p := f.check(Request{Branches: app("t1"), Force: true}); len(p.Problems) != 1 || p.Problems[0].Message != owned {
		t.Errorf("problems: %+v", p.Problems)
	}
}

// TestPRByNumberFails has a repo whose lookup by number fails, and another one after it.
func TestPRByNumberFails(t *testing.T) {
	f := newPRFixture(t)
	lib := &prFixture{fixture: &fixture{T: t, root: f.root, origin: testutil.OriginFor(t, "acme", "lib")}, hub: f.hub}
	lib.app = testutil.Clone(t, lib.origin)
	f.configure("[repos.app]\npath = \"" + f.app + "\"\nkind = \"github\"\n[repos.lib]\npath = \"" + lib.app + "\"\nkind = \"github\"\n")
	for _, r := range []*prFixture{f, lib} {
		other := testutil.Clone(t, r.origin)
		testutil.Commit(t, other, "theirs.txt", "one\n", "Theirs")
		f.hub.Push(other, "theirs")
		f.hub.Open(r.origin, "theirs", "main")
	}
	f.git("fetch", "--quiet", "origin", "refs/pull/1/head:pr-1")
	lib.git("fetch", "--quiet", "origin", "refs/pull/2/head:pr-2")
	f.branch("done", "origin/main")
	f.merge(f.open("done"), "done")

	f.hub.Edit(1, func(pr *fakegh.PR) { pr.Checks = "NEW" })
	const warning = `pull requests of branches pr-<n>: GitHub's answer has an unknown statusCheckRollup "NEW" for PR #1; checking without them`
	f.want(3, []string{warning}, "done merged #3 merged", "pr-1 unique", "pr-2 pushed #2 open")
	if w := f.inspect().Repos[0].Warnings; !slices.Equal(w, []string{warning}) {
		t.Errorf("warnings of app: %q", w)
	}
}

// TestHeadNotFetched warns once about a head that's needed for more than one reason.
func TestHeadNotFetched(t *testing.T) {
	f := newPRFixture(t)
	dir := f.new("t1", "app")
	testutil.Commit(t, filepath.Join(dir, "app"), "t1.txt", "one\n", "One")
	n := f.open("t1")
	other := testutil.Clone(t, f.origin)
	testutil.Git(t, other, "switch", "--quiet", "t1")
	testutil.Commit(t, other, "t1.txt", "two\n", "By someone else")
	f.hub.Push(other, "t1")
	f.merge(n, "t1")
	testutil.Git(t, f.origin, "update-ref", "-d", "refs/pull/1/head")
	f.want(1, []string{"pull request #1: fetch failed"})
	f.git("branch", "pr-1", "t1")
	f.want(2, []string{"pull request #1: fetch failed"}, "pr-1 unique #1 merged")
}

// A task whose type has no pull requests is never ready because of one, so nothing asks for it.
func TestTypeWithoutPRs(t *testing.T) {
	f := newPRFixture(t)
	res, err := task.New(ctx, f.l, task.NewOptions{Name: "sur", Type: tasktypetest.Register(t)})
	if err != nil {
		t.Fatal(err)
	}
	f.branch("stray", "origin/main")
	f.git("worktree", "add", "--quiet", filepath.Join(res.Dir, "app"), "stray")
	f.write(filepath.Join(res.Dir, "progress.md"), "---\nphase: shelved\napproved: 2026-12-18\n---\n")
	f.merge(f.open("stray"), "stray")
	f.want(0, nil)
	if p := f.check(Request{Branches: app("stray"), Force: true}); len(p.Problems) != 1 || p.Problems[0].Message != "belongs to active task sur" {
		t.Errorf("problems: %+v", p.Problems)
	}
}
