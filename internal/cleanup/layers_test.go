package cleanup

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// layers creates task t1 with three branches that share worktree app, each with a commit
// on top of the one before: t1, t1-api and t1-ui, which is checked out.
func (f *fixture) layers() (dir string) {
	f.Helper()
	dir = f.new("t1", "app")
	wt := filepath.Join(dir, "app")
	testutil.Commit(f, wt, "t1.txt", "one\n", "Base layer")
	for _, name := range []string{"api", "ui"} {
		e, err := task.Find(ctx, f.l.Config, "t1", "")
		if err != nil {
			f.Fatal(err)
		}
		if _, err := task.AddBranch(ctx, f.l.Config, e, task.BranchOptions{Repo: "app", Name: name}); err != nil {
			f.Fatal(err)
		}
		testutil.Commit(f, wt, name+".txt", "one\n", "Layer "+name)
	}
	return dir
}

func TestLayerOwners(t *testing.T) {
	f := newFixture(t)
	dir := f.layers()
	layers := []string{"t1", "t1-api", "t1-ui"}
	owned := func(what, hint string) {
		t.Helper()
		var want []Problem
		for _, b := range layers {
			want = append(want, Problem{"app:" + b, "belongs to active task t1" + hint})
		}
		if p := f.check(Request{Branches: app(layers...), Force: true}); !slices.Equal(p.Problems, want) {
			t.Errorf("%s: problems %+v, want %+v", what, p.Problems, want)
		}
	}
	owned("active", "")
	if r := f.inspectApp(); len(r.Branches) != 0 {
		t.Errorf("listed while active: %+v", r.Branches)
	}

	f.git("push", "--quiet", "origin", "t1-ui:main")
	f.write(filepath.Join(dir, "progress.md"), "---\nphase: done\napproved: 2026-12-18\n---\n")
	owned("landed", ", which is ready to archive: mh task archive t1")
	r := f.inspectApp()
	for _, name := range layers {
		if b := branch(t, r, name); b.Owner != "t1" || b.OwnerState != OwnerActive || !b.ReadyToArchive || b.Verdict != "landed" {
			t.Errorf("landed: %+v", b)
		}
	}

	// The folder tells which repo it is, even if the config calls it something else.
	f.configure("[repos.renamed]\npath = \"" + f.app + "\"\n")
	if b := branch(t, f.inspect().Repos[0], "t1-api"); b.Owner != "t1" || b.OwnerState != OwnerActive {
		t.Errorf("renamed: %+v", b)
	}
	f.configure("[repos.app]\npath = \"" + f.app + "\"\n")

	f.archive("t1")
	f.git("branch", "t1-api", "origin/main")
	if b := branch(t, f.inspectApp(), "t1-api"); b.Owner != "t1" || b.OwnerState != OwnerArchived {
		t.Errorf("archived: %+v", b)
	}
}

func TestLayersReadyByMergedPR(t *testing.T) {
	f := newPRFixture(t)
	dir := f.layers()
	f.write(filepath.Join(dir, "progress.md"), "---\nphase: done\napproved: 2026-12-18\n---\n")
	numbers := []int{f.open("t1"), f.open("t1-api"), f.open("t1-ui")}
	f.want(1, nil)
	f.hub.MergeStack(numbers...)
	for _, name := range []string{"t1", "api", "ui"} {
		f.upstream(name + ".txt")
	}
	f.git("fetch", "--quiet", "--prune", "origin")
	f.want(1, nil, "t1 merged #1 merged", "t1-api merged #2 merged", "t1-ui merged #3 merged")

	// The top layer's work is only in its own PR, which counts without the branch too.
	f.git("branch", "--quiet", "--force", "t1-api", "t1-ui")
	testutil.Git(t, filepath.Join(dir, "app"), "switch", "--quiet", "t1")
	f.git("branch", "--quiet", "-D", "t1-ui")
	const t1, api = "t1 merged #1 merged", "t1-api merged #2 merged"
	f.want(1, nil, t1, api)

	// Under a new name in the config, only the folder says that these are the repo's.
	f.configure("[repos.renamed]\npath = \"" + f.app + "\"\nkind = \"github\"\n")
	f.want(1, nil, t1, api)

	// A record without a name, as after an edit by hand, isn't looked up.
	if err := task.Update(dir, func(tf *task.File) error {
		tf.Branches = append(tf.Branches, task.Branch{Repo: "app"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rep, inv, err := scan(ctx, f.l.Config, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := inv.branchesOf(inv.active[0], rep.Repos[0]); slices.Contains(got, "") || !slices.Contains(got, "t1-ui") {
		t.Errorf("branches %q", got)
	}
}
