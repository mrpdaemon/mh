package task

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestDescribe(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app", "lib"}, Issues: []string{"ABC-1"}})
	t1 := filepath.Join(f.tasks, "t1")
	testutil.Commit(t, filepath.Join(t1, "app"), "x.txt", "x\n", "work")
	writeFile(t, filepath.Join(t1, "lib", "dirty.txt"), "")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "extra", filepath.Join(t1, "extra"), "origin/main")
	f.new(NewOptions{Name: "t2", Repos: []string{"app"}})
	if err := os.RemoveAll(filepath.Join(f.tasks, "t2", "app")); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, f.lib, "worktree", "add", "--quiet", "-b", "old", filepath.Join(f.tasks, "legacy", "lib"), "origin/main")

	entries, err := List(f.tasks)
	if err != nil {
		t.Fatal(err)
	}
	var infos []*Info
	for _, e := range entries {
		infos = append(infos, Describe(context.Background(), f.c, e))
	}
	if len(infos) != 3 || infos[0].Name != "legacy" || infos[1].Name != "t1" || infos[2].Name != "t2" {
		t.Fatalf("infos %+v", infos)
	}
	legacy, t1i, t2i := infos[0], infos[1], infos[2]
	if legacy.Managed || len(legacy.Worktrees) != 1 {
		t.Fatalf("legacy %+v", legacy)
	}
	if w := legacy.Worktrees[0]; w.Recorded || w.Repo != "lib" || w.Branch != "old" || w.Upstream != "origin/main" {
		t.Errorf("legacy worktree %+v", w)
	}
	if !t1i.Managed || t1i.Created == nil || t1i.Type != "development" || t1i.Playbook != "coordinated" || len(t1i.Issues) != 1 || len(t1i.Worktrees) != 3 {
		t.Fatalf("t1 %+v", t1i)
	}
	app, lib, extra := t1i.Worktrees[0], t1i.Worktrees[1], t1i.Worktrees[2]
	if !app.Recorded || app.Dirty || app.Ahead != 1 || app.Behind != 0 || app.CurrentBranch != "t1" || app.BaseSHA == "" {
		t.Errorf("app %+v", app)
	}
	if !lib.Dirty || lib.Ahead != 0 {
		t.Errorf("lib %+v", lib)
	}
	if extra.Recorded || extra.Repo != "app" || extra.Branch != "extra" {
		t.Errorf("extra %+v", extra)
	}
	if w := t2i.Worktrees[0]; w.Exists || w.Error != "missing" {
		t.Errorf("t2 missing worktree %+v", w)
	}
}

func blockerTexts(blockers []Blocker) []string {
	var texts []string
	for _, b := range blockers {
		texts = append(texts, b.Text)
	}
	return texts
}

func removeAll(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

func TestReadiness(t *testing.T) {
	const t1 = "app: branch t1 has commits that haven't landed on origin/main"
	for _, tc := range []struct {
		name     string
		setup    func(t *testing.T, f *fixture, dir, wt string) // wt is the app worktree, on branch t1
		unlanded []string
		pastBase bool
	}{
		{"fresh", func(*testing.T, *fixture, string, string) {}, nil, false},
		{"fresh, origin moved on", func(t *testing.T, f *fixture, _, _ string) {
			testutil.Commit(t, f.app, "other.txt", "x\n", "Someone else's")
			testutil.Git(t, f.app, "push", "--quiet", "origin", "main")
		}, nil, false},
		{"unlanded", func(t *testing.T, _ *fixture, _, wt string) {
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
		}, []string{t1}, true},
		{"pushed isn't landed", func(t *testing.T, _ *fixture, _, wt string) {
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
			testutil.Git(t, wt, "push", "--quiet", "origin", "t1")
		}, []string{t1}, true},
		{"fast-forward", func(t *testing.T, _ *fixture, _, wt string) {
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
			testutil.Git(t, wt, "push", "--quiet", "origin", "HEAD:main")
		}, nil, true},
		{"squash", func(t *testing.T, f *fixture, _, wt string) {
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
			testutil.Commit(t, wt, "a.txt", "a\nb\n", "B")
			testutil.Commit(t, f.app, "a.txt", "a\nb\n", "A and B, squashed")
			testutil.Git(t, f.app, "push", "--quiet", "origin", "main")
		}, nil, true},
		{"squash, same lines changed again", func(t *testing.T, f *fixture, _, wt string) {
			landSquashed(t, f, wt)
		}, []string{t1}, true},
		{"recorded squash, same lines changed again", func(t *testing.T, f *fixture, dir, wt string) {
			writeLanding(t, dir, landSquashed(t, f, wt))
		}, nil, true},
		{"unreadable landings", func(t *testing.T, f *fixture, dir, wt string) {
			landSquashed(t, f, wt)
			writeFile(t, filepath.Join(dir, MetaDir, landing.FileName), "not toml [")
		}, []string{t1}, true},
		{"landed on origin, not fetched", func(t *testing.T, f *fixture, _, wt string) {
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
			other := testutil.Clone(t, f.appOrigin)
			testutil.Commit(t, other, "a.txt", "a\n", "A, squashed")
			testutil.Git(t, other, "push", "--quiet", "origin", "main")
		}, []string{t1}, true},
		{"dirty", func(t *testing.T, _ *fixture, _, wt string) {
			writeFile(t, filepath.Join(wt, "dirty.txt"), "")
		}, []string{"app: uncommitted changes"}, false},
		{"missing worktree", func(t *testing.T, _ *fixture, _, wt string) {
			removeAll(t, wt)
		}, nil, false},
		{"missing worktree, landed branch", func(t *testing.T, _ *fixture, _, wt string) {
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
			testutil.Git(t, wt, "push", "--quiet", "origin", "HEAD:main")
			removeAll(t, wt)
		}, nil, true},
		{"missing worktree, unlanded branch", func(t *testing.T, _ *fixture, _, wt string) {
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
			removeAll(t, wt)
		}, []string{t1}, true},
		{"unlanded step branch", func(t *testing.T, f *fixture, dir, _ string) {
			step := filepath.Join(dir, "app-step-2")
			testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "t1-step-2", step, "origin/main")
			testutil.Commit(t, step, "a.txt", "a\n", "A")
		}, []string{"app-step-2: branch t1-step-2 has commits that haven't landed on origin/main"}, false},
		{"unlanded recorded branch, another checked out", func(t *testing.T, _ *fixture, _, wt string) {
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
			testutil.Git(t, wt, "switch", "--quiet", "-c", "other", "origin/main")
		}, []string{t1}, true},
		{"recorded branch gone", func(t *testing.T, _ *fixture, _, wt string) {
			testutil.Git(t, wt, "branch", "-m", "t1", "other")
		}, nil, false},
		{"detached, landed", func(t *testing.T, _ *fixture, _, wt string) {
			testutil.Git(t, wt, "switch", "--quiet", "--detach")
		}, nil, false},
		{"detached, unlanded", func(t *testing.T, _ *fixture, _, wt string) {
			testutil.Git(t, wt, "switch", "--quiet", "--detach")
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
		}, []string{"app: detached HEAD has commits that haven't landed on origin/main"}, false},
		{"tags and a branch that shadow short names", func(t *testing.T, f *fixture, _, wt string) {
			testutil.Git(t, f.app, "tag", "t1", "main")
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
			testutil.Git(t, wt, "branch", "origin/main", "HEAD")
		}, []string{t1}, true},
		{"several problems", func(t *testing.T, f *fixture, dir, wt string) {
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
			writeFile(t, filepath.Join(wt, "dirty.txt"), "")
			testutil.Git(t, wt, "switch", "--quiet", "-c", "other")
			step := filepath.Join(dir, "app-step-2")
			testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "t1-step-2", step, "origin/main")
			writeFile(t, filepath.Join(step, "dirty.txt"), "")
		}, []string{"app: uncommitted changes", "app: branch other has commits that haven't landed on origin/main", t1,
			"app-step-2: uncommitted changes"}, true},
		{"no default branch", func(t *testing.T, f *fixture, _, wt string) {
			writeFile(t, filepath.Join(wt, "dirty.txt"), "")
			testutil.Git(t, f.app, "update-ref", "-d", "refs/remotes/origin/main")
		}, []string{"app: uncommitted changes", "app: git "}, false},
		{"broken task.toml", func(t *testing.T, _ *fixture, dir, _ string) {
			writeFile(t, FilePath(dir), "not toml [")
		}, []string{"task.toml: "}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "")
			f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
			dir := filepath.Join(f.tasks, "t1")
			tc.setup(t, f, dir, filepath.Join(dir, "app"))
			ctx := context.Background()
			in := Describe(ctx, f.c, f.entry("t1"))
			got, err := Unlanded(ctx, in, nil)
			if err != nil || !slices.EqualFunc(blockerTexts(got), tc.unlanded, strings.Contains) {
				t.Errorf("Unlanded = %+v, %v; want %q", got, err, tc.unlanded)
			}
			if got, err := PastBase(ctx, in); err != nil || got != tc.pastBase {
				t.Errorf("PastBase = %v, %v; want %v", got, err, tc.pastBase)
			}
		})
	}
}

// newTaskWithStep creates task t1 with worktrees app and app-step-2.
func newTaskWithStep(t *testing.T) (f *fixture, dir string) {
	t.Helper()
	f = newFixture(t, "")
	dir = f.new(NewOptions{Name: "t1", Repos: []string{"app"}}).Dir
	r, err := AddWorktree(context.Background(), f.c, f.entry("t1"), WorktreeOptions{Repo: "app", Name: "step-2"}, Stdio{Out: &bytes.Buffer{}})
	if err != nil || r.Outcome != Ready {
		t.Fatalf("add-worktree: %+v, %v", r, err)
	}
	return f, dir
}

// TestReadinessMissingFolder checks that a missing step worktree counts for the
// readiness as it does for an archive.
func TestReadinessMissingFolder(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, f *fixture, step string) // the folder is gone
		want  string
	}{
		{"nothing to lose", func(*testing.T, *fixture, string) {}, ""},
		{"branch gone", func(t *testing.T, f *fixture, _ string) {
			testutil.Git(t, f.app, "worktree", "prune")
			testutil.Git(t, f.app, "branch", "-D", "t1-step-2")
		}, ""},
		{"unlanded branch", func(t *testing.T, f *fixture, _ string) {
			// git still has it checked out in the folder.
			testutil.Git(t, f.app, "switch", "--quiet", "--detach")
			testutil.Commit(t, f.app, "a.txt", "a\n", "A")
			testutil.Git(t, f.app, "update-ref", "refs/heads/t1-step-2", "HEAD")
		}, "app-step-2: branch t1-step-2 has commits that haven't landed on origin/main"},
		{"unlanded branch in the main checkout", func(t *testing.T, f *fixture, _ string) {
			testutil.Git(t, f.app, "worktree", "prune")
			testutil.Git(t, f.app, "switch", "--quiet", "t1-step-2")
			testutil.Commit(t, f.app, "a.txt", "a\n", "A")
		}, ""},
		{"unlanded default branch", func(t *testing.T, f *fixture, _ string) {
			testutil.Commit(t, f.app, "a.txt", "a\n", "A")
			testutil.Git(t, f.app, "switch", "--quiet", "--detach")
			if err := Update(filepath.Join(f.tasks, "t1"), func(tf *File) error {
				tf.Worktrees[1].Branch = "main"
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}, ""},
		{"repo not configured", func(_ *testing.T, f *fixture, _ string) {
			delete(f.c.Repos, "app")
		}, "app-step-2: folder is gone and repo app isn't configured, so branch t1-step-2 can't be checked"},
		{"a link to nowhere instead", func(t *testing.T, _ *fixture, step string) {
			if err := os.Symlink(step+"-gone", step); err != nil {
				t.Fatal(err)
			}
		}, "app-step-2: "},
		{"recorded outside the task", func(t *testing.T, f *fixture, _ string) {
			if err := Update(filepath.Join(f.tasks, "t1"), func(tf *File) error {
				tf.Worktrees[1].Dir = "../app-step-2"
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}, `task.toml records worktree "../app-step-2", which isn't a folder in the task`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, dir := newTaskWithStep(t)
			step := filepath.Join(dir, "app-step-2")
			removeAll(t, step)
			tc.setup(t, f, step)

			ctx := context.Background()
			got, err := Unlanded(ctx, Describe(ctx, f.c, f.entry("t1")), nil)
			if err != nil || (len(got) > 0) != (tc.want != "") {
				t.Fatalf("Unlanded = %+v, %v; want %q", got, err, tc.want)
			}
			about := "app-step-2"
			if !strings.HasPrefix(tc.want, about) {
				about = ""
			}
			for _, b := range got {
				if b.Worktree != about || b.Removable != (about != "") || !strings.HasPrefix(b.Text, tc.want) {
					t.Errorf("blocker %+v, want %q", b, tc.want)
				}
			}
			if res := f.teardown("t1", false, true); res.Refused != (tc.want != "") || len(res.Errors) > 0 {
				t.Errorf("archive: refused %v, problems %q, errors %q", res.Refused, res.Problems, res.Errors)
			}
		})
	}
}

// TestBlockerRemovable has uncommitted changes in every kind of worktree.
func TestBlockerRemovable(t *testing.T) {
	f, dir := newTaskWithStep(t)
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "unrecorded", filepath.Join(dir, "unrecorded"), "origin/main")
	var want []Blocker
	for _, d := range []string{"app", "app-step-2", "unrecorded"} {
		writeFile(t, filepath.Join(dir, d, "dirty.txt"), "")
		want = append(want, Blocker{Text: d + ": uncommitted changes", Worktree: d, Removable: d == "app-step-2"})
	}
	check := func() {
		t.Helper()
		ctx := context.Background()
		if got, err := Unlanded(ctx, Describe(ctx, f.c, f.entry("t1")), nil); err != nil || !slices.Equal(got, want) {
			t.Errorf("Unlanded = %+v, %v; want %+v", got, err, want)
		}
	}
	check()
	if err := landing.Append(dir, landing.Record{Repo: "app", Worktree: "app-step-2", SHA: strings.Repeat("1", 40), Landed: time.Now()}); err != nil {
		t.Fatal(err)
	}
	want[1].Removable = false
	check()
}

// TestUnlandedCheckFails has a recorded branch whose commit is gone.
func TestUnlandedCheckFails(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app", "lib"}})
	dir := filepath.Join(f.tasks, "t1")
	testutil.Git(t, filepath.Join(dir, "app"), "switch", "--quiet", "-c", "other")
	writeFile(t, filepath.Join(f.app, ".git", "refs", "heads", "t1"), strings.Repeat("1", 40)+"\n")
	writeFile(t, filepath.Join(dir, "lib", "dirty.txt"), "")

	ctx := context.Background()
	blockers, err := Unlanded(ctx, Describe(ctx, f.c, f.entry("t1")), nil)
	got := blockerTexts(blockers)
	if err == nil || len(got) != 2 || got[0] != err.Error() || !strings.HasPrefix(got[0], "app: ") || got[1] != "lib: uncommitted changes" {
		t.Errorf("Unlanded = %q, %v", got, err)
	}
}

func TestUnlandedUnknownRepo(t *testing.T) {
	in := &Info{Worktrees: []WorktreeInfo{{Dir: "app", Exists: true, Dirty: true}}}
	got, err := Unlanded(context.Background(), in, nil)
	if want := []string{"app: uncommitted changes", "app: mh can't find its repo"}; err != nil || !slices.Equal(blockerTexts(got), want) {
		t.Errorf("Unlanded = %+v, %v; want %q", got, err, want)
	}
}

// A fetch by a newer git can set origin/HEAD.
func TestDescribeDefaultBranchAfterFetch(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app", "lib"}})
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "extra", filepath.Join(f.tasks, "t1", "extra"), "origin/main")
	testutil.Git(t, f.app, "remote", "set-head", "origin", "--delete")
	check := func(want string) {
		t.Helper()
		in := Describe(context.Background(), f.c, f.entry("t1"))
		for _, w := range in.Worktrees {
			if def := in.DefaultBranch(context.Background(), w.main, ""); w.Repo == "app" && (w.Upstream != "origin/"+want || def != want) ||
				w.Repo == "lib" && w.Upstream != "origin/main" {
				t.Errorf("%s: upstream %s, default branch %s; want %s for app", w.Dir, w.Upstream, def, want)
			}
		}
		if got := in.DefaultBranch(context.Background(), f.app, "release"); got != "release" {
			t.Errorf("with a configured one: %s", got)
		}
	}
	check("main")
	testutil.Git(t, f.app, "push", "--quiet", "origin", "origin/main:refs/heads/trunk")
	testutil.Git(t, f.app, "remote", "set-head", "origin", "trunk")
	check("trunk")
}

func TestDescribeLanding(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Repos: []string{"app", "lib"}})
	dir := filepath.Join(f.tasks, "t1")
	at := time.Date(2026, 12, 24, 18, 4, 5, 0, time.UTC)
	for i, wt := range []string{"app", "app", "app-gone"} {
		r := landing.Record{Repo: "app", Worktree: wt, SHA: strings.Repeat(string(rune('1'+i)), 40), Landed: at.Add(time.Duration(i) * time.Hour)}
		if err := landing.Append(dir, r); err != nil {
			t.Fatal(err)
		}
	}
	in := Describe(context.Background(), f.c, f.entry("t1"))
	if l := in.Worktrees[0].Landing; l == nil || l.SHA != strings.Repeat("2", 40) || !l.Landed.Equal(at.Add(time.Hour)) {
		t.Errorf("app: %+v, want the second landing", l)
	}
	if l := in.Worktrees[1].Landing; l != nil || in.LandingsErr != nil {
		t.Errorf("lib: %+v, %v", l, in.LandingsErr)
	}
}

func TestReadinessWithoutWorktrees(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1"})
	ctx := context.Background()
	in := Describe(ctx, f.c, f.entry("t1"))
	if got, err := Unlanded(ctx, in, nil); err != nil || !slices.Equal(got, []Blocker{{Text: "the task has no worktrees"}}) {
		t.Errorf("Unlanded = %+v, %v", got, err)
	}
	if got, err := PastBase(ctx, in); err != nil || got {
		t.Errorf("PastBase = %v, %v; want false", got, err)
	}
}

func TestReadinessWithoutWorktreesByType(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "s1", Type: tasktypetest.Register(t)})
	ctx := context.Background()
	in := Describe(ctx, f.c, f.entry("s1"))
	if got, err := Unlanded(ctx, in, nil); err != nil || len(got) != 0 {
		t.Errorf("Unlanded = %+v, %v; want nothing", got, err)
	}
	if got, err := PastBase(ctx, in); err != nil || got {
		t.Errorf("PastBase = %v, %v; want false", got, err)
	}

	// What's there all the same still counts.
	wt := filepath.Join(f.tasks, "s1", "app")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "stray", wt, "origin/main")
	testutil.Commit(t, wt, "a.txt", "a\n", "A")
	got, err := Unlanded(ctx, Describe(ctx, f.c, f.entry("s1")), nil)
	if want := []string{"app: branch stray has commits that haven't landed on origin/main"}; err != nil || !slices.Equal(blockerTexts(got), want) {
		t.Errorf("Unlanded = %+v, %v; want %q", got, err, want)
	}
}

func TestPastBaseAdopted(t *testing.T) {
	f := newFixture(t, "")
	wt := filepath.Join(f.tasks, "t1", "app")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "legacy", wt, "origin/main")
	testutil.Commit(t, wt, "a.txt", "a\n", "A")
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})

	ctx := context.Background()
	in := Describe(ctx, f.c, f.entry("t1"))
	if w := in.Worktrees; len(w) != 1 || !w[0].Recorded || w[0].Branch != "legacy" || w[0].BaseSHA != "" || w[0].Ahead != 1 {
		t.Fatalf("worktrees %+v", w)
	}
	if got, err := PastBase(ctx, in); err != nil || got {
		t.Errorf("PastBase = %v, %v; want false", got, err)
	}
}
