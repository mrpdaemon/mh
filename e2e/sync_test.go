package e2e

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// newLayers is newPRTask with the layers t1, t1-api and t1-ui in one worktree, not pushed yet.
func newLayers(t *testing.T) *prRepo {
	t.Helper()
	r := newPRTask(t)
	mustMH(t, r.root, "config", "set", "repos.app.slow_init", "true")
	r.commitTwice(r.wt, "t1")
	for _, name := range []string{"api", "ui"} {
		mustMH(t, r.wt, "task", "add-branch", "app", "--name", name)
		r.commitTwice(r.wt, "t1-"+name)
	}
	return r
}

// openStack pushes the layers and opens PRs 1 to 3 for them, as a stack.
func (r *prRepo) openStack() {
	r.Helper()
	testutil.Git(r, r.wt, "push", "--quiet", "origin", "t1", "t1-api", "t1-ui")
	r.pr = r.hub.Open(r.origin, "t1", "main")
	r.hub.Stack(r.pr, r.hub.Open(r.origin, "t1-api", "t1"), r.hub.Open(r.origin, "t1-ui", "t1-api"))
}

// previews compares the layers that mh task preview lists, each as "<branch> -> <base> #<PR>
// <state>, <n> commits", or with "no PR", and with its problems by check.
func (r *prRepo) previews(when string, want ...string) {
	r.Helper()
	type problems []struct{ Check, Message string }
	var rep struct {
		Repos []struct {
			Problems problems
			Layers   []struct {
				Branch, Base string
				Commits      []any
				PR           *struct {
					Number int
					State  string
				}
				Problems problems
			}
		}
	}
	res := mustMH(r.T, r.root, "task", "preview", "t1", "--json")
	if err := json.Unmarshal([]byte(res.stdout), &rep); err != nil {
		r.Fatal(err)
	}
	if res.stderr != "" || len(rep.Repos) != 1 || len(rep.Repos[0].Problems) > 0 {
		r.Fatalf("%s: %+v", when, res)
	}
	var got []string
	for _, l := range rep.Repos[0].Layers {
		pr := "no PR"
		if l.PR != nil {
			pr = fmt.Sprintf("#%d %s", l.PR.Number, l.PR.State)
		}
		line := fmt.Sprintf("%s -> %s %s, %d commits", l.Branch, l.Base, pr, len(l.Commits))
		for _, p := range l.Problems {
			line += " !" + p.Check
			if p.Check == "remote" && !strings.Contains(p.Message, "mh task sync") {
				r.Errorf("%s: %q doesn't name mh task sync", when, p.Message)
			}
		}
		got = append(got, line)
	}
	if !slices.Equal(got, want) {
		r.Errorf("%s: %q, want %q", when, got, want)
	}
}

// Three PRs from one worktree are merged one at a time, with a sync only after the first and
// the last merge.
func TestStackToArchive(t *testing.T) {
	r := newLayers(t)
	r.previews("not pushed", "t1 -> main no PR, 2 commits", "t1-api -> t1 no PR, 2 commits", "t1-ui -> t1-api no PR, 2 commits")
	r.openStack()
	r.previews("pushed", "t1 -> main #1 open, 2 commits", "t1-api -> t1 #2 open, 2 commits", "t1-ui -> t1-api #3 open, 2 commits")

	synced := func(want ...string) {
		t.Helper()
		res := mustMH(t, r.root, "task", "sync", "t1")
		var got []string
		for line := range strings.Lines(res.stdout) { // "app: t1: current, PR #1 merged"
			words := strings.Fields(line)
			got = append(got, strings.TrimSuffix(strings.Join(words[:min(3, len(words))], " "), ","))
		}
		if !slices.Equal(got, want) || res.stderr != "" {
			t.Errorf("sync: %+v, want %q", res, want)
		}
	}
	r.hub.SquashMerge(1)
	// The local t1-api still has the two commits of t1, which main only has squashed.
	r.previews("bottom merged", "t1-api -> main #2 open, 4 commits !remote", "t1-ui -> t1-api #3 open, 2 commits !remote")
	synced("app: t1: current", "app: t1-api: moved", "app: t1-ui: moved")
	r.previews("synced", "t1-api -> main #2 open, 2 commits", "t1-ui -> t1-api #3 open, 2 commits")

	r.hub.SquashMerge(2)
	r.hub.SquashMerge(3)
	for _, b := range []string{"t1", "t1-api", "t1-ui"} {
		r.upstream(b+".txt", "later\n") // so that only the pull requests show what was merged
	}
	r.prune()
	r.refused("archive", "t1-ui", "; pull request #3 was merged without some of them"+syncHint, "")
	synced("app: t1: current", "app: t1-api: current", "app: t1-ui: moved")
	r.previews("all merged")
	r.done("archive", 1, "t1", "t1-api", "t1-ui")
}

// Three layers share a worktree. The bottom PR is merged alone, and GitHub rebases the others.
func TestSyncStack(t *testing.T) {
	r := newLayers(t)
	r.openStack()
	tip := func(repo, rev string) string { return testutil.Git(t, repo, "rev-parse", rev)[:12] }
	old := map[string]string{"api": tip(r.app, "t1-api"), "ui": tip(r.app, "t1-ui")}
	local := testutil.Commit(t, r.wt, "local.txt", "local\n", "Not pushed")

	r.hub.SquashMerge(r.pr)
	res := mh(t, r.root, nil, "task", "sync", "t1")
	head := testutil.Git(t, r.origin, "rev-parse", "t1-ui")
	command := "git rebase --onto " + head + " " + testutil.Git(t, r.app, "rev-parse", "t1-ui~1") + " t1-ui"
	want := "app: t1: current, PR #1 merged\n" +
		"app: t1-api: moved from " + old["api"] + " to " + tip(r.origin, "t1-api") + ", PR #2 open\n" +
		"app: t1-ui: refused, PR #3 open: 1 commit was never on origin/t1-ui, as far as mh knows\n" +
		"    " + local[:12] + " Not pushed\n" +
		"  to keep it on top of what's on the remote, run in app: " + command + "\n"
	if res.code != 1 || res.stdout != want || res.stderr != "" {
		t.Fatalf("%+v, want %s", res, want)
	}
	if tip(r.app, "t1-ui") != local[:12] {
		t.Error("the refused branch moved")
	}

	testutil.Git(t, r.wt, strings.Fields(command)[1:]...)
	r.hub.Push(r.wt, "t1-ui")
	mustMH(t, r.root, "task", "status", "t1", "--refresh") // or nothing records the pushed head
	r.hub.SquashMerge(2)
	r.hub.SquashMerge(3)
	var rep struct {
		Task     string
		Branches []map[string]any
		Warnings []string
	}
	if err := json.Unmarshal([]byte(mustMH(t, r.wt, "task", "sync", "--repo", "app", "--json").stdout), &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Branches) != 3 || rep.Task != "t1" || rep.Warnings == nil {
		t.Fatalf("%+v", rep)
	}
	top := rep.Branches[2]
	for _, key := range []string{"repo", "branch", "worktree", "result", "from", "to", "pr", "reason", "commits", "command", "note"} {
		if v, ok := top[key]; !ok || v == nil {
			t.Errorf("--json has no %s: %v", key, top)
		}
	}
	if top["result"] != "moved" || top["worktree"] != "app" {
		t.Errorf("%v", top)
	}
	for _, b := range []string{"t1", "t1-api", "t1-ui"} {
		r.upstream(b+".txt", "later\n")
	}
	r.prune()
	if out := mustMH(t, filepath.Join(r.tasks, "t1"), "task", "events", "--type", "branch.moved").stdout; strings.Count(out, "branch.moved") != 2 {
		t.Errorf("events: %s", out)
	}
	r.done("archive", 1, "t1", "t1-api", "t1-ui")
}
