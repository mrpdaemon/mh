package task

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestListInfo(t *testing.T) {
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

	infos, err := ListInfo(context.Background(), f.c)
	if err != nil {
		t.Fatal(err)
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
