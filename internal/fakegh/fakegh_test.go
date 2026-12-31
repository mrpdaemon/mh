package fakegh_test

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func gh(stdin string, args ...string) (stdout, stderr string, code int) {
	var out, errOut bytes.Buffer
	code = fakegh.Run(args, strings.NewReader(stdin), &out, &errOut)
	return out.String(), errOut.String(), code
}

func TestRun(t *testing.T) {
	testutil.Env(t)
	if _, stderr, code := gh("", "--version"); code == 0 || !strings.Contains(stderr, "MH_FAKE_GH isn't set") {
		t.Errorf("without a state folder: %d, %q", code, stderr)
	}
	hub := testutil.FakeGH(t)
	if out, err := exec.Command("gh", "--version").Output(); err != nil || !strings.HasPrefix(string(out), "gh version 2.") {
		t.Errorf("gh on PATH: %q, %v", out, err)
	}
	if stdout, _, code := gh("", "auth", "token", "--no-refresh"); code != 0 || stdout == "" {
		t.Errorf("auth token: %d, %q", code, stdout)
	}
	hub.SetVersion("2.102.0")
	if stdout, _, _ := gh("", "--version"); !strings.HasPrefix(stdout, "gh version 2.102.0 ") {
		t.Errorf("another version: %q", stdout)
	}
	if stdout, _, code := gh("", "extension", "list"); code != 0 || stdout != "" {
		t.Errorf("no extensions: %d, %q", code, stdout)
	}
	hub.SetExtensions("acme/gh-stack", "gh-local")
	if stdout, _, code := gh("", "extension", "list"); code != 0 || stdout != "gh stack\tacme/gh-stack\tv1.0.0\ngh local\t\t\n" {
		t.Errorf("extensions: %d, %q", code, stdout)
	}
	hub.LoggedOut()
	if stdout, _, code := gh("", "extension", "list"); code != 4 || stdout != "" {
		t.Errorf("extensions without a login: %d, %q", code, stdout)
	}
	if stdout, _, code := gh("", "auth", "token", "--no-refresh"); code != 1 || stdout != "" {
		t.Errorf("auth token without a login: %d, %q", code, stdout)
	}
	hub.Online()
	if n := len(hub.Requests()); n != 0 {
		t.Errorf("%d requests, want none", n)
	}

	const query = `{"query":"query($v0: String!) { viewer { login } }","variables":{"v0":"x"}}`
	for _, tc := range []struct {
		args, stdin, want string
	}{
		{"pr list", "", "no answer for: gh pr list"},
		{"auth token", "", "no answer for: gh auth token"},
		{"api graphql -f query=x", "", "no answer for: gh api graphql -f query=x"},
		{"api graphql --input -", "x", "isn't JSON"},
		{"api graphql --input -", query, "viewer { login }"},
	} {
		if stdout, stderr, code := gh(tc.stdin, strings.Fields(tc.args)...); code != 1 || stdout != "" || !strings.Contains(stderr, "fake-gh: ") || !strings.Contains(stderr, tc.want) {
			t.Errorf("%s: %d, %q, %q", tc.args, code, stdout, stderr)
		}
	}
	if r := hub.Requests(); len(r) != 1 || r[0].Variables["v0"] != "x" {
		t.Errorf("requests: %+v", r)
	}
}

func TestHubHeads(t *testing.T) {
	testutil.Env(t)
	hub := testutil.FakeGH(t)
	origin := testutil.OriginFor(t, "acme", "app")
	clone := testutil.Clone(t, origin)
	testutil.Git(t, clone, "switch", "--quiet", "-c", "b")
	first := testutil.Commit(t, clone, "f.txt", "1\n", "First")
	hub.Push(clone, "b")
	n := hub.Open(origin, "b", "main")

	var pr fakegh.PR
	check := func(when, head string) {
		t.Helper()
		hub.Edit(n, func(p *fakegh.PR) { pr = *p })
		if ref := testutil.Git(t, origin, "rev-parse", "refs/pull/1/head"); pr.Head != head || ref != head {
			t.Errorf("%s: head %s, ref %s; want %s", when, pr.Head, ref, head)
		}
	}
	check("opened", first)
	if pr.Title != "First" || pr.Repo != "acme/app" || pr.State != "OPEN" {
		t.Errorf("%+v", pr)
	}
	second := testutil.Commit(t, clone, "f.txt", "2\n", "Second")
	hub.Push(clone, "b")
	check("fast-forward", second)
	testutil.Git(t, clone, "reset", "--quiet", "--hard", first)
	third := testutil.Commit(t, clone, "f.txt", "3\n", "Third")
	hub.Push(clone, "b")
	check("force-push", third)
	hub.Edit(n, func(p *fakegh.PR) { p.Mergeable = "CONFLICTING" })
	hub.Close(n)
	testutil.Commit(t, clone, "f.txt", "4\n", "Fourth")
	hub.Push(clone, "b")
	check("push to a closed PR's branch", third)
	if pr.Mergeable != "UNKNOWN" {
		t.Errorf("a closed PR is %s", pr.Mergeable)
	}
}

// A new head has the date of its commit, except where that would need a wait.
func TestHubHeadDates(t *testing.T) {
	testutil.Env(t)
	hub := testutil.FakeGH(t)
	origin := testutil.OriginFor(t, "acme", "app")
	clone := testutil.Clone(t, origin)
	testutil.Git(t, clone, "switch", "--quiet", "-c", "b")
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	push := func(content string, at time.Time) {
		t.Helper()
		t.Setenv("GIT_COMMITTER_DATE", at.Format(time.RFC3339))
		testutil.Commit(t, clone, "f.txt", content, "Change f")
		hub.Push(clone, "b")
	}
	push("1\n", at)
	n := hub.Open(origin, "b", "main")
	check := func(when string, want time.Time) {
		t.Helper()
		hub.Edit(n, func(pr *fakegh.PR) {
			if pr.HeadAt == nil || !pr.HeadAt.Equal(want) {
				t.Errorf("%s: %v, want %v", when, pr.HeadAt, want)
			}
		})
	}
	check("opened", at)
	push("2\n", at.Add(time.Hour))
	check("pushed", at.Add(time.Hour))
	hub.AddComment(n, "octocat")
	comment := at.Add(2 * time.Hour)
	hub.Edit(n, func(pr *fakegh.PR) { pr.Comments[0].At = comment })
	hub.Push(clone, "b")
	check("nothing to push", at.Add(time.Hour))
	push("3\n", comment)
	check("in the second of a comment", comment.Add(time.Second))
	push("4\n", comment.Add(time.Hour))
	check("later than a comment", comment.Add(time.Hour))
}

// TestHubMerges has what GitHub did in each of these cases when it was tried.
func TestHubMerges(t *testing.T) {
	type merges struct {
		*testing.T
		hub           *fakegh.Hub
		origin        string
		low, up       int
		lowOld, upOld string // their heads before a merge
	}
	pr := func(m *merges, n int) (pr fakegh.PR) {
		m.Helper()
		m.hub.Edit(n, func(p *fakegh.PR) { pr = *p })
		if ref := testutil.Git(m, m.origin, "rev-parse", fmt.Sprintf("refs/pull/%d/head", n)); ref != pr.Head {
			m.Errorf("#%d: refs/pull has %s, want %s", n, ref, pr.Head)
		}
		return pr
	}
	setup := func(t *testing.T) *merges {
		testutil.Env(t)
		m := &merges{T: t, hub: testutil.FakeGH(t), origin: testutil.OriginFor(t, "acme", "app")}
		clone := testutil.Clone(t, m.origin)
		for _, b := range []string{"low", "up"} {
			testutil.Git(t, clone, "switch", "--quiet", "-c", b)
			testutil.Commit(t, clone, b+".txt", "one\n", b+" one")
			testutil.Commit(t, clone, b+".txt", "two\n", b+" two")
			m.hub.Push(clone, b)
		}
		m.low, m.up = m.hub.Open(m.origin, "low", "main"), m.hub.Open(m.origin, "up", "low")
		m.lowOld, m.upOld = pr(m, m.low).Head, pr(m, m.up).Head
		return m
	}
	// want checks a merged or open PR, and the files that its merge commit changed.
	want := func(m *merges, n int, state, base, head, files string) {
		m.Helper()
		p := pr(m, n)
		changed := ""
		if p.MergeCommit != "" {
			changed = testutil.Git(m, m.origin, "diff", "--name-only", p.MergeCommit+"^", p.MergeCommit)
		}
		if p.State != state || p.Base != base || p.Head != head || changed != files || (p.MergedAt != nil) != (state == "MERGED") {
			m.Errorf("#%d: %+v, which changed %q", n, p, changed)
		}
	}
	tip := func(m *merges, branch string) string {
		m.Helper()
		return testutil.Git(m, m.origin, "for-each-ref", "--format=%(objectname)", "refs/heads/"+branch)
	}

	t.Run("bottom of a stack", func(t *testing.T) {
		m := setup(t)
		m.hub.Stack(m.low, m.up)
		commit := m.hub.SquashMerge(m.low)
		want(m, m.low, "MERGED", "main", m.lowOld, "low.txt")
		up := pr(m, m.up)
		if up.Head == m.upOld || up.Base != "main" || up.State != "OPEN" || tip(m, "up") != up.Head {
			t.Errorf("the upper one: %+v", up)
		}
		if log := testutil.Git(t, m.origin, "log", "--format=%s", commit+".."+up.Head); log != "up two\nup one" || tip(m, "main") != commit {
			t.Errorf("rebased onto main: %q", log)
		}
		m.hub.SquashMerge(m.up)
		want(m, m.up, "MERGED", "main", up.Head, "up.txt")
	})
	t.Run("bottom of a stack of three", func(t *testing.T) {
		m := setup(t)
		clone := testutil.Clone(t, m.origin)
		testutil.Git(t, clone, "switch", "--quiet", "-c", "top", "origin/up")
		testutil.Commit(t, clone, "top.txt", "one\n", "top one")
		m.hub.Push(clone, "top")
		top := m.hub.Open(m.origin, "top", "up")
		m.hub.Stack(m.low, m.up, top)
		commit := m.hub.SquashMerge(m.low)
		up := pr(m, m.up)
		want(m, m.up, "OPEN", "main", up.Head, "")
		want(m, top, "OPEN", "up", tip(m, "top"), "")
		if log := testutil.Git(t, m.origin, "log", "--format=%s", commit+"..top"); log != "top one\nup two\nup one" || testutil.Git(t, m.origin, "rev-parse", "top~1") != up.Head {
			t.Errorf("rebased onto main: %q", log)
		}
		m.hub.SquashMerge(m.up)
		want(m, m.up, "MERGED", "main", up.Head, "up.txt")
		want(m, top, "OPEN", "main", tip(m, "top"), "")
	})
	t.Run("whole stack at once", func(t *testing.T) {
		m := setup(t)
		m.hub.Stack(m.low, m.up)
		commits := m.hub.MergeStack(m.low, m.up)
		want(m, m.low, "MERGED", "main", m.lowOld, "low.txt")
		want(m, m.up, "MERGED", "low", m.upOld, "up.txt")
		if len(commits) != 2 || tip(m, "main") != commits[1] || testutil.Git(t, m.origin, "rev-parse", "main~1") != commits[0] {
			t.Errorf("merge commits %q", commits)
		}
	})
	t.Run("base set by hand", func(t *testing.T) {
		m := setup(t)
		m.hub.SquashMerge(m.low)
		want(m, m.up, "OPEN", "low", m.upOld, "")
	})
	t.Run("branches deleted", func(t *testing.T) {
		m := setup(t)
		m.hub.DeleteBranches()
		m.hub.SquashMerge(m.low)
		want(m, m.up, "OPEN", "main", m.upOld, "")
		if tip(m, "low") != "" {
			t.Error("the merged branch is still there")
		}
		m.hub.SquashMerge(m.up)
		want(m, m.up, "MERGED", "main", m.upOld, "up.txt")
	})
	t.Run("into the branch below", func(t *testing.T) {
		m := setup(t)
		commit := m.hub.SquashMerge(m.up)
		want(m, m.up, "MERGED", "low", m.upOld, "up.txt")
		want(m, m.low, "OPEN", "main", commit, "")
		m.hub.SquashMerge(m.low)
		want(m, m.low, "MERGED", "main", commit, "low.txt\nup.txt")
	})
}
