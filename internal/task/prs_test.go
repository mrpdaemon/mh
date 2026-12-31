package task

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// fakePRs says that a PR with the given head was merged as origin/main's last commit but
// one, and warns when it's first asked. It records what it was asked.
type fakePRs struct {
	f       *fixture
	head    string
	branch  string
	queries []PRQuery
	calls   int
}

func (p *fakePRs) find(q PRQuery) landing.PRs {
	p.queries = append(p.queries, q)
	warned := false
	return func(context.Context) ([]landing.MergedPR, error) {
		p.calls++
		if !warned {
			warned = true
			q.Warn("a warning")
		}
		return []landing.MergedPR{{Number: 1, Branch: p.branch, Head: p.head, MergeCommit: testutil.Git(p.f.t, q.Main, "rev-parse", "origin/main~1")}}, nil
	}
}

func (p *fakePRs) want(calls int, queries ...PRQuery) {
	p.f.t.Helper()
	same := slices.EqualFunc(p.queries, queries, func(a, b PRQuery) bool {
		return a.Main == b.Main && slices.Equal(a.Branches, b.Branches)
	})
	if !same || p.calls != calls {
		p.f.t.Errorf("%d calls, queries %+v; want %d, %+v", p.calls, p.queries, calls, queries)
	}
}

// squashElsewhere merges the files of head to origin/main as one commit, and changes them again.
func squashElsewhere(t *testing.T, f *fixture, files ...string) {
	t.Helper()
	other := testutil.Clone(t, f.appOrigin)
	for _, content := range []string{"two\n", "later\n"} {
		for _, file := range files {
			writeFile(t, filepath.Join(other, file), content)
		}
		testutil.Git(t, other, "add", "-A")
		testutil.Git(t, other, "commit", "--quiet", "-m", content)
	}
	testutil.Git(t, other, "push", "--quiet", "origin", "HEAD:main")
	testutil.Git(t, f.app, "fetch", "--quiet", "origin")
}

func TestArchiveMergedPR(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app", "lib"}})
	dir := filepath.Join(f.tasks, "t1")
	wt := filepath.Join(dir, "app")
	step := testutil.Commit(t, wt, "work.txt", "one\n", "Step 1")
	head := testutil.Commit(t, wt, "work.txt", "two\n", "Step 2")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "t1-step", filepath.Join(dir, "app-step"), step)
	squashElsewhere(t, f, "work.txt")
	app := PRQuery{Main: f.app, Branches: []string{"t1", "t1-step"}}
	lib := PRQuery{Main: f.lib, Branches: []string{"t1"}}

	if res := f.teardown("t1", false, true); !res.Refused || len(res.Problems) != 2 || len(res.Warnings) != 0 {
		t.Fatalf("without pull requests: problems %q, warnings %q", res.Problems, res.Warnings)
	}
	// A detached HEAD has no branch that a PR could be from.
	detached := filepath.Join(dir, "app-detached")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "--detach", detached, step)
	prs := &fakePRs{f: f, head: head}
	res := f.teardownWith("t1", TeardownOptions{PRs: prs.find}, true)
	if !res.Refused || len(res.Problems) != 1 || !hasLine(res.Problems, "app-detached: detached HEAD has commits") {
		t.Fatalf("with a detached HEAD: problems %q", res.Problems)
	}
	prs.want(2, app, lib) // one query per repo, and a call per branch that no other rule covers
	if !slices.Equal(res.Warnings, []string{"app: a warning"}) {
		t.Errorf("warnings %q", res.Warnings)
	}
	testutil.Git(t, f.app, "worktree", "remove", detached)

	// The recorded branch is still looked up if another one is checked out.
	testutil.Git(t, wt, "switch", "--quiet", "-c", "renamed")
	more := testutil.Commit(t, wt, "more.txt", "more\n", "After the merge")
	res = f.teardownWith("t1", TeardownOptions{PRs: prs.find}, true)
	if !res.Refused || len(res.Problems) != 1 || !hasLine(res.Problems, "app: branch renamed has commits") {
		t.Fatalf("after a commit: problems %q", res.Problems)
	}
	if got := prs.queries[2].Branches; !slices.Equal(got, []string{"t1", "renamed", "t1-step"}) {
		t.Errorf("branches %q", got)
	}
	testutil.Git(t, wt, "reset", "--quiet", "--hard", more+"~1")
	res = f.teardownWith("t1", TeardownOptions{PRs: prs.find}, true)
	if res.Refused || len(res.Errors) > 0 || res.ArchivedTo == "" || f.branchExists(f.app, "t1") || f.branchExists(f.app, "t1-step") || f.branchExists(f.app, "renamed") {
		t.Fatalf("archive: %+v", res)
	}
}

func TestRemoveWorktreeMergedPR(t *testing.T) {
	s := newStepTask(t)
	tip := testutil.Commit(t, s.step, "step.txt", "two\n", "Step 1")
	squashElsewhere(t, s.fixture, "step.txt")
	s.refused("app-s1", RemoveWorktreeOptions{}, "1 commit that isn't in another branch of the task, landed or pushed")

	// The PR is of the task's branch, which was merged from elsewhere and is gone here.
	err := Update(s.dir, func(f *File) error { f.Worktrees[0].Branch = "gone"; return nil })
	if err != nil {
		t.Fatal(err)
	}
	unrelated := &fakePRs{f: s.fixture, head: testutil.Git(t, s.app, "rev-parse", "origin/main~2")}
	_, err = s.rm("app-s1", RemoveWorktreeOptions{PRs: unrelated.find})
	if err == nil || !strings.Contains(err.Error(), "landed or pushed\napp: a warning\nnothing was changed") {
		t.Errorf("with another pull request: %v", err)
	}
	unrelated.want(2, PRQuery{Main: s.app, Branches: []string{"t1-s1", "gone", "t1"}}) // t1 is only checked out

	prs := &fakePRs{f: s.fixture, head: tip}
	testutil.Git(t, s.step, "checkout", "--quiet", "--detach")
	if _, err := s.rm("app-s1", RemoveWorktreeOptions{PRs: prs.find}); err == nil || !strings.Contains(err.Error(), "detached HEAD has 1 commit") || strings.Contains(err.Error(), "branch t1-s1") {
		t.Errorf("detached: %v", err)
	}
	testutil.Git(t, s.step, "switch", "--quiet", "t1-s1")
	if res := s.remove(RemoveWorktreeOptions{PRs: prs.find}); res.Forced || !slices.Equal(res.Warnings, []string{"app: a warning"}) || s.branchExists(s.app, "t1-s1") {
		t.Errorf("result %+v", res)
	}
	if _, err := os.Stat(s.wt); err != nil {
		t.Error(err)
	}
}

// The second check of a teardown that stops sessions uses the answer of the first, and
// its warnings, but looks at the branches again.
func TestStopKeepsPRs(t *testing.T) {
	for _, tc := range []struct {
		name, onStop string
		problem      string // "" for a teardown that works
		queries      int
	}{
		{"nothing changed", "exit", "", 1},
		{"a commit", "echo x > x; git add x; git commit --quiet -m X; exit",
			"app: branch t1 has commits that aren't in origin/main or pushed to origin/t1; pull request #1 was merged without some of them", 1},
		{"another branch", "git switch --quiet -c other; exit", "", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "")
			f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
			dir := filepath.Join(f.tasks, "t1")
			head := testutil.Commit(t, filepath.Join(dir, "app"), "work.txt", "two\n", "Work")
			squashElsewhere(t, f, "work.txt")
			sessiontest.Put(t, dir, "s", session.RoleCoordinator, sessiontest.Start(t, `cd "$1" || exit
trap '`+tc.onStop+`' TERM
echo ready
while :; do sleep 0.05; done`, filepath.Join(dir, "app")))
			prs := &fakePRs{f: f, head: head, branch: "t1"}
			res := f.teardownWith("t1", TeardownOptions{Stop: true, PRs: prs.find}, true)
			var problems []string
			if tc.problem != "" {
				problems = []string{tc.problem}
			}
			if res.Refused != (tc.problem != "") || !slices.Equal(res.Problems, problems) || !slices.Equal(res.Warnings, []string{"app: a warning"}) {
				t.Errorf("refused %v, problems %q, warnings %q", res.Refused, res.Problems, res.Warnings)
			}
			if len(prs.queries) != tc.queries || res.StopResult == nil || len(res.StopResult.Stopped) != 1 {
				t.Errorf("queries %+v, stopped %+v", prs.queries, res.StopResult)
			}
		})
	}
}

// The PRs are only looked at for what the surviving task doesn't have.
func TestArchiveAbsorbedMergedPR(t *testing.T) {
	f, t1, big := absorbFixture(t)
	prs := &fakePRs{f: f, head: testutil.Git(t, filepath.Join(t1, "app"), "rev-parse", "HEAD"), branch: "t1"}
	squashElsewhere(t, f, "work.txt")
	o := TeardownOptions{AbsorbedBy: f.entry("big"), PRs: prs.find}

	more := testutil.Commit(t, filepath.Join(t1, "app"), "more.txt", "more\n", "More")
	refusedWith(t, f.teardownWith("t1", o, true), t1Unsafe+"; pull request #1 was merged without some of them")
	testutil.Git(t, filepath.Join(big, "app"), "merge", "--quiet", "t1")
	prs.calls = 0
	archivedOK(t, f.teardownWith("t1", o, true))
	if prs.calls != 0 {
		t.Errorf("asked %d times about work that big has", prs.calls)
	}

	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	testutil.Git(t, filepath.Join(big, "app"), "reset", "--quiet", "--hard", "origin/main")
	testutil.Git(t, filepath.Join(t1, "app"), "reset", "--quiet", "--hard", more+"~1")
	if res := f.teardownWith("t1", o, true); res.Refused || prs.calls == 0 {
		t.Errorf("work that only the pull request has: problems %q, asked %d times", res.Problems, prs.calls)
	}
}

func TestMergedWithout(t *testing.T) {
	f := newFixture(t, "")
	base := testutil.Git(t, f.app, "rev-parse", "HEAD~1")
	tip := testutil.Git(t, f.app, "rev-parse", "HEAD")
	for _, tc := range []struct{ name, branch, head, want string }{
		{"commits missing", "b", base, "; pull request #1 was merged without some of them"},
		{"merged elsewhere", "b", tip, "; pull request #1 was merged, but its merge commit isn't in origin/main"},
		{"head missing", "b", strings.Repeat("1", 40), ""},
		{"of another branch", "c", base, ""},
	} {
		prs := func(context.Context) ([]landing.MergedPR, error) {
			return []landing.MergedPR{{Number: 1, Branch: tc.branch, Head: tc.head}}, nil
		}
		for _, syncs := range []bool{false, true} {
			w, want := &tearWorktree{main: f.app, syncs: syncs}, tc.want
			if syncs && tc.head == base && tc.want != "" {
				want += "; mh task sync moves a branch that's from before a rebase of its pull request"
			}
			if got := w.mergedWithout(context.Background(), "b", tip, "origin/main", prs); got != want {
				t.Errorf("%s, syncs %v: %q, want %q", tc.name, syncs, got, want)
			}
		}
	}
}
