package e2e

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// leftover makes a branch that no task owns, with two commits, pushes it and opens a PR.
func (r *prRepo) leftover(branch string) int {
	r.Helper()
	wt := filepath.Join(r.root, "making-"+branch)
	testutil.Git(r, r.app, "worktree", "add", "--quiet", "--no-track", "-b", branch, wt, "origin/main")
	n := r.layer(wt, branch, "main")
	testutil.Git(r, r.app, "worktree", "remove", wt)
	return n
}

// commit adds a commit to a branch that isn't checked out.
func (r *prRepo) commit(branch string) {
	r.Helper()
	wt := filepath.Join(r.root, "more")
	testutil.Git(r, r.app, "worktree", "add", "--quiet", wt, branch)
	testutil.Commit(r, wt, "more.txt", "more\n", "More")
	testutil.Git(r, r.app, "worktree", "remove", wt)
}

// cleanup expects a table of branches, the totals and a stderr, after n requests.
func (r *prRepo) cleanup(n int, stderr string, want ...string) {
	r.Helper()
	before := len(r.hub.Requests())
	res := mustMH(r.T, r.root, "cleanup")
	if got := len(r.hub.Requests()) - before; got != n {
		r.Errorf("cleanup made %d requests, want %d", got, n)
	}
	_, got, _ := strings.Cut(columns(res.stdout), "\n")
	if want := "BRANCH OWNER VERDICT PR IN USE\n" + strings.Join(want, "\n"); got != want || res.stderr != stderr {
		r.Errorf("cleanup:\n%s\nstderr %q\nwant:\n%s\nstderr %q", got, res.stderr, want, stderr)
	}
}

// deleteRefused expects mh cleanup delete to need --force for a branch with n commits.
func (r *prRepo) deleteRefused(branch, n string) {
	r.Helper()
	want := "  - app:" + branch + ": has commits that aren't in origin/main or pushed to origin/" + branch + ": " + n + "; --force deletes it anyway\n(nothing was deleted)\n"
	if res := mh(r.T, r.root, nil, "cleanup", "delete", "app:"+branch); res.code != 1 || !strings.HasSuffix(res.stderr, "mh: problems:\n"+want) || !branchExists(r.T, r.app, branch) {
		r.Errorf("delete %s: %+v", branch, res)
	}
}

// deleted expects it to work without --force, with n requests.
func (r *prRepo) deleted(branch string, n int) {
	r.Helper()
	before := len(r.hub.Requests())
	if res := mustMH(r.T, r.root, "cleanup", "delete", "app:"+branch); res.stderr != "" || branchExists(r.T, r.app, branch) {
		r.Errorf("delete %s: %+v", branch, res)
	}
	if got := len(r.hub.Requests()) - before; got != n {
		r.Errorf("deleting %s made %d requests, want %d", branch, got, n)
	}
}

func TestCleanupPRs(t *testing.T) {
	r := newPRRepo(t)
	done, more, reused := r.leftover("done"), r.leftover("more"), r.leftover("reused")
	r.leftover("open")
	for n, branch := range map[int]string{done: "done", more: "more", reused: "reused"} {
		r.hub.SquashMerge(n)
		r.upstream(branch+".txt", "later\n")
	}
	r.commit("more")
	r.deleted("reused", 1)
	testutil.Git(t, r.app, "branch", "--no-track", "reused", "origin/main")
	r.commit("reused")

	r.cleanup(1, "", "done - merged #2 merged -", "more - unique (3 commits) #3 merged -", "open - pushed #5 open -", "reused - unique (1 commit) #4 merged -",
		"4 branches: 1 pushed, 1 merged, 2 unique")
	var rep struct {
		Repos []struct {
			Branches []struct{ PR json.RawMessage }
		}
	}
	if err := json.Unmarshal([]byte(mustMH(t, r.root, "cleanup", "--json").stdout), &rep); err != nil {
		t.Fatal(err)
	}
	var pr bytes.Buffer
	if err := json.Compact(&pr, rep.Repos[0].Branches[0].PR); err != nil {
		t.Fatal(err)
	}
	if want := `{"number":2,"url":"https://github.com/acme/app/pull/2","state":"merged","draft":false}`; pr.String() != want {
		t.Errorf("pr %s, want %s", &pr, want)
	}
	r.deleteRefused("more", "3")
	r.deleteRefused("reused", "1")

	r.hub.Offline()
	r.cleanup(1, "mh: warning: pull requests: error connecting to api.github.com; checking without them\n",
		"done - unique (2 commits) - -", "more - unique (3 commits) - -", "open - pushed - -", "reused - unique (1 commit) - -", "4 branches: 1 pushed, 3 unique")
	r.deleteRefused("done", "2")
	r.hub.Online()
	r.deleted("done", 1)
}

// TestCleanupPRByNumber has the branch of a review, with someone else's commits.
func TestCleanupPRByNumber(t *testing.T) {
	r := newPRRepo(t)
	fork := testutil.Clone(t, r.origin)
	n := r.layer(fork, "theirs", "main")
	r.hub.Edit(n, func(pr *fakegh.PR) { pr.Fork = true })
	testutil.Git(t, r.origin, "update-ref", "-d", "refs/heads/theirs")
	testutil.Git(t, r.app, "fetch", "--quiet", "origin", "refs/pull/2/head:pr-2")
	r.cleanup(2, "", "pr-2 - pushed #2 open -", "1 branch: 1 pushed")
	r.commit("pr-2")
	r.cleanup(2, "", "pr-2 - unique (3 commits) #2 open -", "1 branch: 1 unique")
	r.deleteRefused("pr-2", "3")
	testutil.Git(t, r.app, "update-ref", "refs/heads/pr-2", "pr-2~1")
	r.deleted("pr-2", 2)
}

// TestCleanupReadyByMergedPR has a stack merged at once, and a step branch that was never pushed.
func TestCleanupReadyByMergedPR(t *testing.T) {
	r := newPRRepo(t)
	dir := filepath.Join(r.tasks, "t1")
	writeFile(t, filepath.Join(dir, "progress.md"), "---\nphase: done\napproved: 2026-12-18\n---\n")
	mustMH(t, dir, "task", "add-worktree", "app", "--name", "step")
	step := filepath.Join(dir, "app-step")
	testutil.Commit(t, step, "t1.txt", "step\n", "Step")
	testutil.Git(t, r.wt, "merge", "--quiet", "--ff-only", "t1-step")
	testutil.Commit(t, r.wt, "t1.txt", "after the step\n", "After the step")
	r.hub.Push(r.wt, "t1")
	mustMH(t, dir, "task", "add-worktree", "app", "--name", "up", "--base", "t1")
	up := r.layer(filepath.Join(dir, "app-up"), "t1-up", "t1")
	r.hub.Stack(r.pr, up)
	if res := mustMH(t, r.root, "cleanup"); res.stdout != "nothing to clean up: app\n" || res.stderr != "" {
		t.Errorf("before the merge: %+v", res)
	}
	r.hub.MergeStack(r.pr, up)
	r.upstream("t1.txt", "later\n")
	r.upstream("t1-up.txt", "later\n")
	r.cleanup(1, "", "t1 t1 (active) merged #1 merged run mh task archive t1", "t1-step t1 (active) merged - run mh task archive t1",
		"t1-up t1 (active) merged #2 merged run mh task archive t1", "3 branches: 3 merged")
	r.prune()
	r.done("archive", 1, "t1", "t1-step", "t1-up")
}
