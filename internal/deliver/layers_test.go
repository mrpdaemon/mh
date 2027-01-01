package deliver

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/status"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const prRepo = "kind = \"github\"\ndelivery = \"pr\"\nfinal_review = true\n"

// layerFixture is a fixture whose repo app is acme/app, delivered by pull request. The
// task's layers t1, t1-api and t1-ui have a commit each, and a final review covers them.
type layerFixture struct {
	*fixture
	hub *fakegh.Hub
}

var layerNames = []string{"t1", "t1-api", "t1-ui"}

var sharedLayerTemplate, ownLayerTemplate testutil.Template[*layerFixture]

// newLayerFixture has all layers in worktree app, with the top one checked out, or each in
// its own.
func newLayerFixture(t *testing.T, shared bool) *layerFixture {
	t.Helper()
	template := &ownLayerTemplate
	if shared {
		template = &sharedLayerTemplate
	}
	built, c := template.Copy(t, func() *layerFixture { return buildLayerFixture(t, shared) })
	return &layerFixture{built.copied(t, c), c.Hub}
}

func buildLayerFixture(t *testing.T, shared bool) *layerFixture {
	t.Helper()
	e := testutil.Env(t)
	f := &fixture{T: t, config: e.ConfigFile, tasks: filepath.Join(e.Root, "tasks")}
	l := &layerFixture{f, testutil.FakeGH(t)}
	f.origin = testutil.OriginFor(t, "acme", "app")
	f.app = testutil.Clone(t, f.origin)
	f.configure(prRepo)
	f.newTask("t1", "app")
	f.taskDir = filepath.Join(f.tasks, "t1")
	f.wt = filepath.Join(f.taskDir, "app")
	f.base = f.git("rev-parse", "HEAD")
	testutil.Commit(t, f.wt, "t1.txt", "one\n", "Layer t1")
	heads := map[string]agentrun.WorktreeHead{}
	for i, name := range []string{"api", "ui"} {
		dir := f.wt
		if shared {
			l.add(name, layerNames[i])
		} else {
			dir += "-" + name
			o := task.WorktreeOptions{Repo: "app", Name: name, Base: layerNames[i]}
			if _, err := task.AddWorktree(t.Context(), f.load().Config, l.entry(), o, task.Stdio{Out: &strings.Builder{}}); err != nil {
				t.Fatal(err)
			}
		}
		heads[filepath.Base(dir)] = agentrun.WorktreeHead{Head: testutil.Commit(t, dir, name+".txt", "one\n", "Layer t1-"+name)}
	}
	if !shared {
		heads["app"] = agentrun.WorktreeHead{Head: f.git("rev-parse", "HEAD")}
	}
	f.reviewed = f.git("rev-parse", "t1-ui")
	f.review("final-review.md", "", heads)
	return l
}

func (l *layerFixture) entry() *task.Entry {
	l.Helper()
	e, err := task.Find(l.Context(), l.load().Config, "t1", "")
	if err != nil {
		l.Fatal(err)
	}
	return e
}

func (l *layerFixture) add(name, base string) {
	l.Helper()
	if _, err := task.AddBranch(l.Context(), l.load().Config, l.entry(), task.BranchOptions{Repo: "app", Name: name, Base: base}); err != nil {
		l.Fatal(err)
	}
}

// on runs do with a branch checked out in worktree app, and then checks out the one before.
func (l *layerFixture) on(branch string, do func()) {
	l.Helper()
	back := l.git("branch", "--show-current")
	l.git("switch", "--quiet", branch)
	do()
	l.git("switch", "--quiet", back)
}

func (l *layerFixture) commit(branch string) {
	l.Helper()
	l.on(branch, func() { testutil.Commit(l, l.wt, "more-"+branch+".txt", "more\n", "More") })
}

// open pushes a layer and opens its PR.
func (l *layerFixture) open(branch, base string) (number int) {
	l.Helper()
	l.on(branch, func() { l.hub.Push(l.wt, branch) })
	return l.hub.Open(l.origin, branch, base)
}

// openAll opens the PRs of all layers, each onto the one below.
func (l *layerFixture) openAll() (numbers []int) {
	l.Helper()
	for i, b := range layerNames {
		numbers = append(numbers, l.open(b, append([]string{"main"}, layerNames...)[i]))
	}
	return numbers
}

// elsewhere commits to a branch of origin from another clone.
func (l *layerFixture) elsewhere(branch, file string) {
	l.Helper()
	other := testutil.Clone(l, l.origin)
	testutil.Git(l, other, "switch", "--quiet", branch)
	testutil.Commit(l, other, file, "theirs\n", "Theirs")
	l.hub.Push(other, branch)
}

func (l *layerFixture) setBase(branch, base string) {
	l.Helper()
	err := task.Update(l.taskDir, func(f *task.File) error {
		for i := range f.Branches {
			if f.Branches[i].Branch == branch {
				f.Branches[i].Base = base
			}
		}
		return nil
	})
	if err != nil {
		l.Fatal(err)
	}
}

// outline is a line per layer, with its PR and the checks that found something, after one
// for the repo's own checks, if any.
func outline(r *Repo) (lines []string) {
	add := func(line string, problems []Problem) {
		for _, p := range problems {
			line += " !" + p.Check
		}
		lines = append(lines, line)
	}
	if len(r.Problems) > 0 {
		add("repo", r.Problems)
	}
	for _, l := range r.Layers {
		line := l.Branch + " -> " + l.Base
		if l.PR != nil {
			line += fmt.Sprintf(" #%d %s", l.PR.Number, l.PR.State)
		}
		add(line, l.Problems)
	}
	return lines
}

func messages(r *Repo) string {
	var sb strings.Builder
	for _, p := range r.Problems {
		sb.WriteString(p.Message + "\n")
	}
	for _, l := range r.Layers {
		for _, p := range l.Problems {
			sb.WriteString(p.Message + "\n")
		}
	}
	return sb.String()
}

func TestLayers(t *testing.T) {
	asRecorded := []string{"t1 -> main", "t1-api -> t1", "t1-ui -> t1-api"}
	for _, tc := range []struct {
		name string
		prep func(l *layerFixture)
		want []string
		msg  string // part of a problem
	}{
		{"bases from the records", func(*layerFixture) {}, asRecorded, ""},
		{"recorded with origin/", func(l *layerFixture) {
			l.on("t1", func() { l.hub.Push(l.wt, "t1") })
			l.setBase("t1-api", "origin/t1")
		}, asRecorded, ""},
		{"recorded as a tag", func(l *layerFixture) {
			l.git("tag", "v1", "t1")
			l.setBase("t1-api", "v1")
		}, []string{"t1 -> main", "t1-api -> main", "t1-ui -> t1-api"}, ""},
		{"recorded as a branch of origin", func(l *layerFixture) {
			testutil.Git(l, l.origin, "branch", "release", l.base)
			l.setBase("t1-api", "origin/release")
		}, []string{"t1 -> main", "t1-api -> release", "t1-ui -> t1-api"}, ""},
		{"bases from open PRs", func(l *layerFixture) {
			l.open("t1-api", "main")
		}, []string{"t1 -> main", "t1-api -> main #1 open", "t1-ui -> t1-api"}, ""},
		{"a closed PR's base doesn't count", func(l *layerFixture) {
			l.hub.Close(l.open("t1-api", "main"))
		}, []string{"t1 -> main", "t1-api -> t1 #1 closed !remote", "t1-ui -> t1-api"}, "pull request #1 of t1-api was closed without a merge"},
		{"a closed PR, and a restack since", func(l *layerFixture) {
			l.hub.Close(l.open("t1-ui", "main"))
			testutil.Git(l, l.origin, "branch", "--quiet", "-D", "t1-ui")
			l.git("commit", "--quiet", "--amend", "-m", "Layer t1-ui, again")
		}, []string{"t1 -> main", "t1-api -> t1", "t1-ui -> t1-api #1 closed !remote"}, "pull request #1 of t1-ui was closed"},
		{"a closed PR with commits that only origin has", func(l *layerFixture) {
			n := l.open("t1", "main")
			l.elsewhere("t1", "theirs.txt")
			l.hub.Close(n)
		}, []string{"t1 -> main #1 closed !remote !remote", "t1-api -> t1", "t1-ui -> t1-api"}, "pull request #1 of t1 was closed"},
		{"a new PR after a closed one", func(l *layerFixture) {
			l.hub.Close(l.open("t1", "main"))
			l.open("t1", "main")
		}, []string{"t1 -> main #2 open", "t1-api -> t1", "t1-ui -> t1-api"}, ""},
		{"a closed PR that only has the name", func(l *layerFixture) {
			other := testutil.Clone(l, l.origin)
			testutil.Git(l, other, "switch", "--quiet", "-c", "t1")
			testutil.Commit(l, other, "old.txt", "old\n", "Old work")
			l.hub.Push(other, "t1")
			l.hub.Close(l.hub.Open(l.origin, "t1", "main"))
			testutil.Git(l, l.origin, "branch", "--quiet", "-D", "t1")
		}, asRecorded, ""},
		{"a closed PR that was reset to the default branch", func(l *layerFixture) {
			other := testutil.Clone(l, l.origin)
			testutil.Git(l, other, "switch", "--quiet", "-c", "t1")
			l.hub.Push(other, "t1") // where the task's branch started, too
			l.hub.Close(l.hub.Open(l.origin, "t1", "main"))
		}, asRecorded, ""},
		{"an open PR contradicts the records", func(l *layerFixture) {
			l.on("t1-api", func() { l.hub.Push(l.wt, "t1-api") })
			l.open("t1", "t1-api")
		}, []string{"t1-api -> main", "t1 -> t1-api #1 open !base", "t1-ui -> t1-api"}, "t1 needs a rebase: t1-api has commits"},

		{"a merged base", func(l *layerFixture) {
			l.hub.SquashMerge(l.openAll()[0])
		}, []string{"t1-api -> main #2 open", "t1-ui -> t1-api #3 open"}, ""},
		{"a merged base, and the same lines changed later", func(l *layerFixture) {
			l.hub.SquashMerge(l.openAll()[0])
			l.upstream("t1.txt")
		}, []string{"t1-api -> main #2 open", "t1-ui -> t1-api #3 open"}, ""},
		{"GitHub rebased the next one", func(l *layerFixture) {
			low, up := l.open("t1", "main"), l.open("t1-api", "t1")
			l.hub.Stack(low, up)
			l.hub.SquashMerge(low)
		}, []string{"t1-api -> main #2 open !remote", "t1-ui -> t1-api"}, "origin/t1-api has 2 commits that t1-api doesn't; if its pull request was changed on GitHub, mh task sync moves"},
		{"a base merged into the one below", func(l *layerFixture) {
			l.hub.SquashMerge(l.openAll()[1])
		}, []string{"t1 -> main #1 open !remote", "t1-ui -> t1 #3 open"}, "origin/t1 has a commit that"},
		{"a new branch with a merged one's name", func(l *layerFixture) {
			l.hub.SquashMerge(l.open("t1", "main"))
			l.git("fetch", "--quiet", "origin")
			l.git("branch", "--quiet", "--force", "t1", "origin/main")
			testutil.Git(l, l.origin, "branch", "--quiet", "-D", "t1")
			l.commit("t1")
		}, []string{"t1 -> main !final-review", "t1-api -> t1 !base", "t1-ui -> t1-api"}, ""},
		{"commits after the merge", func(l *layerFixture) {
			l.hub.SquashMerge(l.open("t1-ui", "main"))
			l.commit("t1-ui")
		}, []string{"t1-ui -> main #1 merged !remote !final-review"}, "pull request #1 of t1-ui was merged without all of the layer's commits, and takes no more"},
		{"commits after the merge, pushed", func(l *layerFixture) {
			l.hub.SquashMerge(l.open("t1", "main"))
			l.commit("t1")
			l.on("t1", func() { l.git("push", "--quiet", "origin", "t1") })
		}, []string{"t1 -> main #1 merged !remote !final-review", "t1-api -> main", "t1-ui -> t1-api"}, "pull request #1 of t1 was merged without"},
		{"commits after a merge at a head that isn't here", func(l *layerFixture) {
			low, up := l.open("t1", "main"), l.open("t1-api", "t1")
			l.hub.Stack(low, up)
			l.hub.DeleteBranches()
			l.hub.SquashMerge(low)
			l.hub.SquashMerge(up)
			l.commit("t1-api")
		}, []string{"t1-api -> main #2 merged !remote !final-review", "t1-ui -> main"}, "pull request #2 of t1-api was merged at a commit that isn't in this clone"},
		{"a merged one without commits of its own left", func(l *layerFixture) {
			l.hub.SquashMerge(l.open("t1", "main"))
			l.commit("t1")
			l.git("fetch", "--quiet", "origin")
			l.git("push", "--quiet", "origin", l.git("commit-tree", "-p", "origin/main", "-m", "The rest", "t1^{tree}")+":refs/heads/main")
		}, []string{"t1-api -> main", "t1-ui -> t1-api"}, ""},

		{"a layer without commits of its own", func(l *layerFixture) {
			l.on("t1-api", func() { l.add("step", "t1-api") })
			l.setBase("t1-ui", "t1-step")
		}, asRecorded, ""},
		{"nothing left", func(l *layerFixture) {
			l.git("push", "--quiet", "origin", "t1-ui:main")
		}, nil, ""},
		{"gone branch", func(l *layerFixture) {
			l.git("branch", "--quiet", "-D", "t1-api")
		}, []string{"t1 -> main", "t1-ui -> t1"}, ""},
		{"gone branch that's on origin", func(l *layerFixture) {
			l.on("t1-api", func() { l.hub.Push(l.wt, "t1-api") })
			l.git("branch", "--quiet", "-D", "t1-api")
		}, []string{"t1 -> main", "t1-ui -> t1-api"}, ""},
		{"gone worktree", func(l *layerFixture) {
			testutil.Git(l, l.app, "worktree", "remove", l.wt)
		}, asRecorded, ""},

		{"uncommitted changes", func(l *layerFixture) {
			l.write(filepath.Join(l.wt, "new.txt"), "x")
		}, []string{"t1 -> main", "t1-api -> t1", "t1-ui -> t1-api !worktree"}, "app has uncommitted changes"},
		{"uncommitted changes on a branch that isn't a layer", func(l *layerFixture) {
			l.git("push", "--quiet", "origin", "t1-ui:main")
			l.write(filepath.Join(l.wt, "new.txt"), "x")
		}, []string{"repo !worktree"}, "app has uncommitted changes"},
		{"detached HEAD", func(l *layerFixture) {
			l.git("checkout", "--quiet", "--detach")
		}, append([]string{"repo !worktree"}, asRecorded...), "app has a detached HEAD"},
		{"unfinished rebase", func(l *layerFixture) {
			l.upstream("ui.txt")
			l.git("fetch", "--quiet", "origin")
			if err := exec.Command("git", "-C", l.wt, "rebase", "origin/main").Run(); err == nil {
				l.Fatal("no conflict")
			}
		}, append([]string{"repo !worktree !worktree"}, asRecorded...), "app has an unfinished rebase"},
		{"unfinished merge without changes", func(l *layerFixture) {
			l.git("merge", "--quiet", "--no-ff", "--no-commit", l.git("commit-tree", "-p", l.base, "-m", "Side", l.base+"^{tree}"))
		}, []string{"t1 -> main", "t1-api -> t1", "t1-ui -> t1-api !worktree"}, "app has an unfinished merge"},
		{"unfinished cherry-pick", func(l *layerFixture) {
			l.upstream("ui.txt")
			l.git("fetch", "--quiet", "origin")
			if err := exec.Command("git", "-C", l.wt, "cherry-pick", "origin/main").Run(); err == nil {
				l.Fatal("no conflict")
			}
		}, []string{"t1 -> main", "t1-api -> t1", "t1-ui -> t1-api !worktree !worktree"}, "app has an unfinished cherry-pick"},
		{"another checkout's worktree", func(l *layerFixture) {
			l.replaceWorktree("-b", "x")
		}, []string{"repo !worktree"}, "app belongs to the checkout at"},
		{"another checkout's worktree with a detached HEAD", func(l *layerFixture) {
			l.replaceWorktree("--detach")
		}, []string{"repo !worktree"}, "app belongs to the checkout at"},
		{"a clone on a layer's branch", func(l *layerFixture) {
			testutil.Git(l, l.app, "worktree", "remove", l.wt)
			testutil.Git(l, l.taskDir, "clone", "--quiet", l.origin, l.wt)
			l.git("switch", "--quiet", "-c", "t1")
		}, append([]string{"repo !worktree"}, asRecorded...), "app is missing or isn't a git worktree"},
		{"a lower layer moved on", func(l *layerFixture) {
			l.commit("t1")
		}, []string{"t1 -> main !final-review", "t1-api -> t1 !base", "t1-ui -> t1-api"}, "t1-api needs a rebase: t1 has commits"},
		{"commits only on origin", func(l *layerFixture) {
			l.open("t1", "main")
			l.elsewhere("t1", "theirs.txt")
		}, []string{"t1 -> main #1 open !remote", "t1-api -> t1", "t1-ui -> t1-api"}, "origin/t1 has a commit that t1 doesn't"},
		{"behind the default branch", func(l *layerFixture) { l.upstream("theirs.txt") }, asRecorded, ""},
		{"merge commit, with squash", func(l *layerFixture) { l.merge("t1-ui") }, asRecorded, ""},
		{"merge commit, with rebase", func(l *layerFixture) {
			l.configure(prRepo + "merge_style = \"rebase\"\n")
			l.merge("t1-ui")
		}, []string{"t1 -> main", "t1-api -> t1", "t1-ui -> t1-api !merge-commit"}, "merge_style rebase"},

		{"no review", func(l *layerFixture) {
			remove(l, agentrun.StatePaths(l.taskDir, "final-review.md").Record)
		}, append([]string{"repo !final-review"}, asRecorded...), "there's no final review; run a final review of all layers"},
		{"no review, not required", func(l *layerFixture) {
			remove(l, agentrun.StatePaths(l.taskDir, "final-review.md").Record)
			l.configure("kind = \"github\"\ndelivery = \"pr\"\nfinal_review = false\n")
		}, asRecorded, ""},
		{"review failed", func(l *layerFixture) {
			l.review("final-review-2.md", "exit status 1", nil)
		}, append([]string{"repo !final-review"}, asRecorded...), "didn't finish (failed)"},
		{"review of a lower layer", func(l *layerFixture) {
			l.reviewHead(l.git("rev-parse", "t1-api"), false)
		}, []string{"t1 -> main", "t1-api -> t1", "t1-ui -> t1-api !final-review"}, "which doesn't have all of t1-ui; for layers that share a worktree, the top one has to be checked out; run a final review"},
		{"review with uncommitted changes", func(l *layerFixture) {
			l.reviewHead(l.reviewed, true)
		}, []string{"t1 -> main !final-review", "t1-api -> t1 !final-review", "t1-ui -> t1-api !final-review"}, "app had uncommitted changes"},
		{"review without heads", func(l *layerFixture) {
			l.review("final-review.md", "", nil)
		}, []string{"t1 -> main !final-review", "t1-api -> t1 !final-review", "t1-ui -> t1-api !final-review"}, "doesn't know which commit of app"},
		{"reviewed commit is gone", func(l *layerFixture) {
			l.reviewHead(strings.Repeat("ab", 20), false)
		}, []string{"t1 -> main !final-review", "t1-api -> t1 !final-review", "t1-ui -> t1-api !final-review"}, "covered abababababab in app, which is gone"},
		{"rebased after the review", func(l *layerFixture) {
			l.upstream("theirs.txt")
			l.git("fetch", "--quiet", "origin")
			l.git("rebase", "--quiet", "--update-refs", "origin/main")
		}, asRecorded, ""},
		{"rebased onto a merged base after the review", func(l *layerFixture) {
			l.hub.SquashMerge(l.open("t1", "main"))
			l.git("fetch", "--quiet", "origin")
			l.git("rebase", "--quiet", "--update-refs", "--onto", "origin/main", "t1")
		}, []string{"t1-api -> main !final-review", "t1-ui -> t1-api !final-review"}, ""},

		{"origin is gone", func(l *layerFixture) {
			l.setBase("t1-api", "HEAD~1")
			l.git("remote", "set-url", "origin", filepath.Join(l.origin+"-gone", "acme", "app.git"))
		}, []string{"repo !fetch", "t1 -> main", "t1-api -> main", "t1-ui -> t1-api"}, "origin couldn't be fetched"},
		{"origin is gone, recorded as origin/HEAD", func(l *layerFixture) {
			l.setBase("t1-api", "origin/HEAD")
			l.git("remote", "set-url", "origin", filepath.Join(l.origin+"-gone", "acme", "app.git"))
		}, []string{"repo !fetch", "t1 -> main", "t1-api -> main", "t1-ui -> t1-api"}, ""},
		{"no such default branch", func(l *layerFixture) {
			l.configure(prRepo + "default_branch = \"trunk\"\n")
		}, []string{"repo !fetch", "t1 -> main", "t1-api -> t1", "t1-ui -> t1-api"}, "origin has no branch trunk"},
		{"broken checkout", func(l *layerFixture) {
			if err := os.Rename(l.app, l.app+"-moved"); err != nil {
				l.Fatal(err)
			}
		}, []string{"repo !repo"}, "can't read the branches of app"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLayerFixture(t, true)
			tc.prep(l)
			r := l.one()
			if got := outline(r); !slices.Equal(got, tc.want) {
				t.Errorf("got\n  %s\nwant\n  %s\n%s", strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "), messages(r))
			}
			if msg := messages(r); !strings.Contains(msg, tc.msg) {
				t.Errorf("no problem has %q:\n%s", tc.msg, msg)
			}
			if r.Layers == nil || r.Commits == nil || r.Files == nil || r.Landings == nil || !r.ByPR {
				t.Errorf("got %+v", r)
			}
		})
	}
}

// replaceWorktree puts a worktree of another clone in the place of app.
func (l *layerFixture) replaceWorktree(args ...string) {
	l.Helper()
	testutil.Git(l, l.app, "worktree", "remove", l.wt)
	testutil.Git(l, testutil.Clone(l, l.origin), append(append([]string{"worktree", "add", "--quiet"}, args...), l.wt)...)
}

// merge merges a side branch without changes, so the review still covers the result.
func (l *layerFixture) merge(branch string) {
	l.Helper()
	l.on(branch, func() {
		l.git("merge", "--quiet", "--no-ff", "--no-edit", "-m", "Merge", l.git("commit-tree", "-p", l.base, "-m", "Side", l.base+"^{tree}"))
	})
}

func TestLayersInWorktrees(t *testing.T) {
	l := newLayerFixture(t, false)
	want := []string{"t1 -> main", "t1-api -> t1", "t1-ui -> t1-api"}
	r := l.one()
	if got := outline(r); !slices.Equal(got, want) || !r.Review.CoversHead || r.Review.Head != "" {
		t.Errorf("%q, review %+v\n%s", got, r.Review, messages(r))
	}
	for i, dir := range []string{"app", "app-api", "app-ui"} {
		if r.Layers[i].Worktree != dir {
			t.Errorf("%s is in %q, want %s", r.Layers[i].Branch, r.Layers[i].Worktree, dir)
		}
	}

	// All of them rebased.
	l.upstream("theirs.txt")
	l.git("fetch", "--quiet", "origin")
	onto := "origin/main"
	for i, dir := range []string{l.wt, l.wt + "-api", l.wt + "-ui"} {
		testutil.Git(t, dir, "rebase", "--quiet", "--onto", onto, "HEAD~1")
		onto = layerNames[i]
	}
	if r := l.one(); !slices.Equal(outline(r), want) || !r.Review.CoversHead {
		t.Errorf("rebased: %q\n%s", outline(r), messages(r))
	}

	// Each folder's own changes and review.
	testutil.Commit(t, l.wt+"-ui", "fix.txt", "x\n", "Fix")
	l.write(filepath.Join(l.wt, "new.txt"), "x")
	r = l.one()
	if got := outline(r); !slices.Equal(got, []string{"t1 -> main !worktree", "t1-api -> t1", "t1-ui -> t1-api !final-review"}) || r.Review.CoversHead {
		t.Errorf("a fix after the review: %q", got)
	}
	if msg := messages(r); strings.Contains(msg, "share a worktree") {
		t.Error(msg)
	}
}

// A folder of another clone isn't taken for the worktree that has the same branch.
func TestLayersForeignWorktree(t *testing.T) {
	l := newLayerFixture(t, false)
	testutil.Git(t, l.app, "worktree", "remove", l.wt+"-api")
	testutil.Git(t, testutil.Clone(t, l.origin), "worktree", "add", "--quiet", "-b", "t1", l.wt+"-api")
	r := l.one()
	if got, want := outline(r), []string{"repo !worktree", "t1 -> main", "t1-ui -> main"}; !slices.Equal(got, want) || !strings.Contains(messages(r), "app-api belongs to the checkout at") {
		t.Errorf("got %q, want %q\n%s", got, want, messages(r))
	}
}

func TestLayerFields(t *testing.T) {
	l := newLayerFixture(t, true)
	numbers := l.openAll()
	l.hub.Edit(numbers[1], func(pr *fakegh.PR) { pr.Draft = true })
	l.upstream("theirs.txt")
	r := l.one()
	if r.Delivery != "pr" || r.DefaultBranch != "main" || r.MergeStyle != "squash" || !r.Required || r.Head != "" || r.Worktree != "" || len(r.Layers) != 3 {
		t.Fatalf("got %+v", r)
	}
	low, api, ui := r.Layers[0], r.Layers[1], r.Layers[2]
	if low.Behind != 1 || low.Stacked || low.Worktree != "" || low.PR.Draft || !api.Stacked || api.Behind != 0 || ui.Worktree != "app" {
		t.Errorf("%+v\n%+v\n%+v", low, api, ui)
	}
	if want := (PR{Number: numbers[1], URL: fmt.Sprintf("https://github.com/acme/app/pull/%d", numbers[1]), State: "open", Draft: true}); *api.PR != want {
		t.Errorf("PR %+v, want %+v", *api.PR, want)
	}
	if api.Head != l.git("rev-parse", "t1-api") || len(api.Commits) != 1 || api.Commits[0].Message != "Layer t1-api" || len(api.Files) != 1 || api.Files[0].Path != "api.txt" {
		t.Errorf("commits %+v, files %+v", api.Commits, api.Files)
	}
}

func TestLandRefusesPRRepo(t *testing.T) {
	l := newLayerFixture(t, true)
	before := l.remote()
	_, err := l.runLand(t.Context(), Options{Approved: l.reviewed})
	if err == nil || err.Error() != "can't land app: repo: app is delivered by pull request; open one instead of landing "+NothingPushed || l.remote() != before {
		t.Errorf("got %v", err)
	}
}

// Without an answer, the PRs are those that mh task status saved.
func TestLayersOffline(t *testing.T) {
	l := newLayerFixture(t, true)
	l.open("t1", "main")
	l.hub.Offline()
	rep := l.preview()
	if want := []string{"pull requests: error connecting to api.github.com; nothing is known yet"}; !slices.Equal(rep.Warnings, want) || rep.Repos[0].Layers[0].PR != nil {
		t.Errorf("warnings %q, layers %q", rep.Warnings, outline(rep.Repos[0]))
	}
	l.hub.Online()
	status.Describe(t.Context(), l.load().Config, l.entry(), status.LookupAlways, time.Now())
	l.hub.Offline()
	rep = l.preview()
	if len(rep.Warnings) != 1 || !strings.HasSuffix(rep.Warnings[0], "showing what was known <1m ago") || outline(rep.Repos[0])[0] != "t1 -> main #1 open" {
		t.Errorf("warnings %q, layers %q", rep.Warnings, outline(rep.Repos[0]))
	}
	if rep := l.preview("nope"); len(rep.Warnings) != 0 {
		t.Errorf("warnings %q", rep.Warnings)
	}
}

func TestPreviewOfLayersOnlyFetches(t *testing.T) {
	l := newLayerFixture(t, true)
	numbers := l.openAll()
	status.Describe(t.Context(), l.load().Config, l.entry(), status.LookupAlways, time.Now())
	if log, err := events.Read(l.taskDir, 0); err != nil || log.Events[len(log.Events)-1].Type != events.PRChanged {
		t.Fatalf("%v, %v", log, err)
	}
	if _, err := os.Stat(filepath.Join(l.taskDir, ".mh", "cache", "prs.json")); err != nil {
		t.Fatal(err)
	}
	l.hub.Close(numbers[2]) // so that there's something to save and to log
	l.elsewhere("t1", "theirs.txt")
	testutil.Git(t, l.origin, "branch", "other", l.base)
	testutil.Git(t, l.origin, "tag", "v1", "main")
	testutil.Git(t, l.origin, "branch", "--quiet", "-D", "t1-ui")

	before := l.state()
	if got, want := outline(l.one()), []string{"t1 -> main #1 open !remote", "t1-api -> t1 #2 open", "t1-ui -> t1-api #3 closed !remote"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	l.wantState(before)
	remotes := testutil.Git(t, l.app, "for-each-ref", "--format=%(refname:lstrip=3) %(objectname)", "refs/remotes")
	at := func(ref string) string { return testutil.Git(t, l.origin, "rev-parse", ref) }
	want := "HEAD " + l.base + "\nmain " + l.base + "\nt1 " + at("refs/heads/t1") + "\nt1-api " + at("t1-api") + "\nt1-ui " + l.reviewed // not pruned
	if remotes != want {
		t.Errorf("remote-tracking refs:\n%s\nwant:\n%s", remotes, want)
	}
}

// Recorded branches are still layers after their worktree's record is gone.
func TestLayersWithoutWorktree(t *testing.T) {
	l := newLayerFixture(t, true)
	testutil.Git(t, l.app, "worktree", "remove", l.wt)
	if err := task.Update(l.taskDir, func(f *task.File) error { f.Worktrees = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	rep := l.preview()
	if len(rep.Repos) != 1 || !slices.Equal(outline(rep.Repos[0]), []string{"t1-api -> main", "t1-ui -> t1-api"}) {
		t.Errorf("got %+v", rep.Repos)
	}
}
