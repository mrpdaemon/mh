package task

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/landing"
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
	if !t1i.Managed || t1i.Created == nil || t1i.Playbook != Playbook || len(t1i.Issues) != 1 || len(t1i.Worktrees) != 3 {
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

func TestReadiness(t *testing.T) {
	for _, tc := range []struct {
		name             string
		setup            func(t *testing.T, f *fixture, dir, wt string) // wt is the app worktree, on branch t1
		landed, pastBase bool
	}{
		{"fresh", func(*testing.T, *fixture, string, string) {}, true, false},
		{"fresh, origin moved on", func(t *testing.T, f *fixture, _, _ string) {
			testutil.Commit(t, f.app, "other.txt", "x\n", "Someone else's")
			testutil.Git(t, f.app, "push", "--quiet", "origin", "main")
		}, true, false},
		{"unlanded", func(t *testing.T, _ *fixture, _, wt string) {
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
		}, false, true},
		{"pushed isn't landed", func(t *testing.T, _ *fixture, _, wt string) {
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
			testutil.Git(t, wt, "push", "--quiet", "origin", "t1")
		}, false, true},
		{"fast-forward", func(t *testing.T, _ *fixture, _, wt string) {
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
			testutil.Git(t, wt, "push", "--quiet", "origin", "HEAD:main")
		}, true, true},
		{"squash", func(t *testing.T, f *fixture, _, wt string) {
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
			testutil.Commit(t, wt, "a.txt", "a\nb\n", "B")
			testutil.Commit(t, f.app, "a.txt", "a\nb\n", "A and B, squashed")
			testutil.Git(t, f.app, "push", "--quiet", "origin", "main")
		}, true, true},
		{"squash, same lines changed again", func(t *testing.T, f *fixture, _, wt string) {
			landSquashed(t, f, wt)
		}, false, true},
		{"recorded squash, same lines changed again", func(t *testing.T, f *fixture, dir, wt string) {
			writeLanding(t, dir, landSquashed(t, f, wt))
		}, true, true},
		{"unreadable landings", func(t *testing.T, f *fixture, dir, wt string) {
			landSquashed(t, f, wt)
			writeFile(t, filepath.Join(dir, MetaDir, landing.FileName), "not toml [")
		}, false, true},
		{"landed on origin, not fetched", func(t *testing.T, f *fixture, _, wt string) {
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
			other := testutil.Clone(t, f.appOrigin)
			testutil.Commit(t, other, "a.txt", "a\n", "A, squashed")
			testutil.Git(t, other, "push", "--quiet", "origin", "main")
		}, false, true},
		{"dirty", func(t *testing.T, _ *fixture, _, wt string) {
			writeFile(t, filepath.Join(wt, "dirty.txt"), "")
		}, false, false},
		{"missing worktree", func(t *testing.T, _ *fixture, _, wt string) {
			if err := os.RemoveAll(wt); err != nil {
				t.Fatal(err)
			}
		}, false, false},
		{"unlanded step branch", func(t *testing.T, f *fixture, dir, _ string) {
			step := filepath.Join(dir, "app-step-2")
			testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "t1-step-2", step, "origin/main")
			testutil.Commit(t, step, "a.txt", "a\n", "A")
		}, false, false},
		{"unlanded recorded branch, another checked out", func(t *testing.T, _ *fixture, _, wt string) {
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
			testutil.Git(t, wt, "switch", "--quiet", "-c", "other", "origin/main")
		}, false, true},
		{"recorded branch gone", func(t *testing.T, _ *fixture, _, wt string) {
			testutil.Git(t, wt, "branch", "-m", "t1", "other")
		}, true, false},
		{"detached, landed", func(t *testing.T, _ *fixture, _, wt string) {
			testutil.Git(t, wt, "switch", "--quiet", "--detach")
		}, true, false},
		{"detached, unlanded", func(t *testing.T, _ *fixture, _, wt string) {
			testutil.Git(t, wt, "switch", "--quiet", "--detach")
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
		}, false, false},
		{"tags and a branch that shadow short names", func(t *testing.T, f *fixture, _, wt string) {
			testutil.Git(t, f.app, "tag", "t1", "main")
			testutil.Commit(t, wt, "a.txt", "a\n", "A")
			testutil.Git(t, wt, "branch", "origin/main", "HEAD")
		}, false, true},
		{"broken task.toml", func(t *testing.T, _ *fixture, dir, _ string) {
			writeFile(t, FilePath(dir), "not toml [")
		}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "")
			f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
			dir := filepath.Join(f.tasks, "t1")
			tc.setup(t, f, dir, filepath.Join(dir, "app"))
			ctx := context.Background()
			in := Describe(ctx, f.c, f.entry("t1"))
			if got, err := Landed(ctx, in); err != nil || got != tc.landed {
				t.Errorf("Landed = %v, %v; want %v", got, err, tc.landed)
			}
			if got, err := PastBase(ctx, in); err != nil || got != tc.pastBase {
				t.Errorf("PastBase = %v, %v; want %v", got, err, tc.pastBase)
			}
		})
	}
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
	if got, err := Landed(ctx, in); err != nil || got {
		t.Errorf("Landed = %v, %v; want false", got, err)
	}
	if got, err := PastBase(ctx, in); err != nil || got {
		t.Errorf("PastBase = %v, %v; want false", got, err)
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
