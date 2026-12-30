package e2e

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// files is every file under dirs by path, apart from what a fetch may write.
func files(t *testing.T, dirs ...string) map[string]string {
	t.Helper()
	all := map[string]string{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if strings.HasSuffix(path, "/.git/objects") || strings.HasSuffix(path, "/refs/remotes") {
					return filepath.SkipDir
				}
				all[path] = "a folder"
				return nil
			}
			b, err := os.ReadFile(path)
			all[path] = string(b)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return all
}

// scratch is a folder for worktrees outside tasks_dir.
func (l *landRepo) scratch() string {
	l.Helper()
	dir := filepath.Join(l.root, "scratch")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		l.Fatal(err)
	}
	return dir
}

// unchanged runs mh, and checks that it changed nothing but remote-tracking refs.
func (l *landRepo) unchanged(args ...string) result {
	l.Helper()
	state := func() (map[string]string, string) {
		return files(l.T, l.app, filepath.Join(l.root, "tasks"), l.scratch()), l.remote()
	}
	before, remote := state()
	r := mh(l.T, l.root, nil, args...)
	after, remoteAfter := state()
	for _, path := range slices.Sorted(maps.Keys(after)) {
		if was, ok := before[path]; !ok || was != after[path] {
			l.Errorf("mh %q wrote %s", args, path)
		}
		delete(before, path)
	}
	for path := range before {
		l.Errorf("mh %q removed %s", args, path)
	}
	if remoteAfter != remote {
		l.Errorf("mh %q changed the remote from\n%s\nto\n%s", args, remote, remoteAfter)
	}
	return r
}

// touch makes git's index out of date for a file that hasn't changed.
func touch(t *testing.T, path string) {
	t.Helper()
	at := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

type cleanupReport struct {
	Warnings []string
	Repos    []struct {
		Repo            string
		Missing         bool
		ActiveWorktrees int `json:"active_worktrees"`
		Worktrees       []struct {
			Path, Class, Task, Branch, Verdict string
			Dirty, Locked                      bool
			Ignored                            int
			IgnoredPaths                       []string `json:"ignored_paths"`
		}
		Branches []struct {
			Branch, SHA, Owner, Verdict string
			OwnerState                  string `json:"owner_state"`
			Commits                     int
			Worktrees                   []string
			Ready                       bool `json:"ready_to_archive"`
		}
		Warnings []string
	}
}

// TestCleanup has every worktree class, verdict and kind of owner in one repo.
func TestCleanup(t *testing.T) {
	for _, branch := range []string{"main", "master"} {
		t.Run(branch, func(t *testing.T) {
			l := newLandRepo(t, branch)
			lib := testutil.Clone(t, testutil.OriginOn(t, branch))
			gone := filepath.Join(l.root, "gone")
			l.configure("[repos.lib]\npath = \"" + lib + "\"\n[repos.old]\npath = \"" + gone + "\"\n")
			tasks, scratch := filepath.Join(l.root, "tasks"), l.scratch()
			app := func(args ...string) string { t.Helper(); return testutil.Git(t, l.app, args...) }
			// worktree adds one by hand, on a new branch with one commit.
			worktree := func(path, b string) string {
				t.Helper()
				app("worktree", "add", "--quiet", "--no-track", "-b", b, path, "origin/"+branch)
				testutil.Commit(t, path, b+".txt", b+"\n", "Add "+b)
				return path
			}

			// t1 is active, with work and a session whose process is gone.
			l.work()
			touch(t, filepath.Join(l.wt, "work.txt"))
			writeFile(t, filepath.Join(l.taskDir, ".mh", "sessions", "s-1.toml"),
				"id = \"s-1\"\nrole = \"coordinator\"\nstarted = 2026-12-20T18:00:00Z\nended = 0001-01-01T00:00:00Z\npid = 999999999\npid_start = 2026-12-20T18:00:00Z\nactivity = \"idle\"\n")
			// ready has landed; old was archived while its branch was checked out elsewhere.
			mustMH(t, l.root, "task", "new", "ready", "--repos", "app", "--no-run")
			testutil.Commit(t, filepath.Join(tasks, "ready", "app"), "ready.txt", "x\n", "Add ready")
			testutil.Git(t, filepath.Join(tasks, "ready", "app"), "push", "--quiet", "origin", "HEAD:"+branch)
			writeFile(t, filepath.Join(tasks, "ready", "progress.md"), "---\nphase: done\napproved: 2026-12-18\n---\n")
			mustMH(t, l.root, "task", "new", "old", "--repos", "app", "--no-run")
			oldApp := filepath.Join(tasks, "old", "app")
			testutil.Commit(t, oldApp, "old-1.txt", "x\n", "Old 1")
			testutil.Commit(t, oldApp, "old-2.txt", "x\n", "Old 2")
			testutil.Git(t, oldApp, "checkout", "--quiet", "--detach", "origin/"+branch)
			elsewhere := filepath.Join(scratch, "old-try")
			app("worktree", "add", "--quiet", elsewhere, "old")
			mustMH(t, l.root, "task", "archive", "old")
			writeFile(t, filepath.Join(l.app, ".git", "info", "exclude"), "*.log\nout/\n")
			writeFile(t, filepath.Join(elsewhere, "a.log"), "x")
			writeFile(t, filepath.Join(elsewhere, "out", "b"), "x")
			writeFile(t, filepath.Join(elsewhere, "out", "c"), "x")
			writeFile(t, filepath.Join(elsewhere, "new.txt"), "x")
			touch(t, filepath.Join(elsewhere, "old-1.txt"))

			late := worktree(filepath.Join(tasks, ".archived-tasks", "old", "late"), "late")
			testutil.Git(t, late, "push", "--quiet", "origin", "late")
			detached := worktree(filepath.Join(scratch, "detached"), "stale")
			testutil.Git(t, detached, "push", "--quiet", "origin", "stale")
			testutil.Git(t, l.origin, "update-ref", "-d", "refs/heads/stale")
			testutil.Git(t, detached, "checkout", "--quiet", "--detach")
			head := testutil.Commit(t, detached, "more.txt", "x\n", "On no branch")
			squashed := worktree(filepath.Join(scratch, "squashed"), "squashed")
			app("worktree", "lock", squashed)
			if err := os.RemoveAll(squashed); err != nil {
				t.Fatal(err)
			}
			l.upstream("squashed.txt", "squashed\n")
			// Someone else's branch, which only a fetch brings here.
			testutil.Git(t, l.origin, "branch", "theirs", branch)

			r := l.unchanged("cleanup")
			want := `app (` + branch + `): 2 active worktrees
  WORKTREE                                CLASS      BRANCH    STATE
  ROOT/scratch/detached                   elsewhere  -         detached HEAD ` + head[:12] + ` is unique
  ROOT/scratch/old-try                    elsewhere  old       uncommitted changes, 2 ignored paths
  ROOT/scratch/squashed                   prunable   squashed  locked, only git's record is left
  ROOT/tasks/.archived-tasks/old/late     archived   late      in task old
  BRANCH    OWNER           VERDICT             PR  IN USE
  late      -               pushed              -   ROOT/tasks/.archived-tasks/old/late
  old       old (archived)  unique (2 commits)  -   ROOT/scratch/old-try
  ready     ready (active)  landed              -   run mh task archive ready
  squashed  -               contained           -   ROOT/scratch/squashed
  stale     -               unique (1 commit)   -   -
  ignored files that go with ROOT/scratch/old-try:
    a.log
    out/
  5 branches: 1 landed, 1 pushed, 1 contained, 2 unique; 4 worktrees: 1 archived, 2 elsewhere, 1 prunable
nothing to clean up: lib
missing checkouts: old (ROOT/gone)
`
			if got := strings.ReplaceAll(r.stdout, l.root, "ROOT"); r.code != 0 || r.stderr != "mh: warning: repo old: "+gone+" does not exist\n" || columns(got) != columns(want) {
				t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", r.code, r.stderr, got, want)
			}
			if app("rev-parse", "refs/remotes/origin/theirs") != l.tip() || app("rev-parse", "refs/remotes/origin/stale") != app("rev-parse", "stale") {
				t.Error("it didn't fetch every branch, or it pruned one")
			}

			report := func(args ...string) (rep cleanupReport, stderr string) {
				t.Helper()
				r := l.unchanged(append([]string{"cleanup", "--json"}, args...)...)
				if err := json.Unmarshal([]byte(r.stdout), &rep); err != nil || r.code != 0 {
					t.Fatalf("%v: %+v", err, r)
				}
				return rep, r.stderr
			}
			rep, _ := report()
			if len(rep.Repos) != 3 || rep.Warnings == nil || len(rep.Repos[0].Worktrees) != 4 || len(rep.Repos[0].Branches) != 5 ||
				rep.Repos[0].ActiveWorktrees != 2 || !rep.Repos[2].Missing || rep.Repos[2].Worktrees == nil || rep.Repos[2].Branches == nil {
				t.Errorf("report: %+v", rep)
			}
			if w := rep.Repos[0].Worktrees; !slices.Equal(w[1].IgnoredPaths, []string{"a.log", "out/"}) || w[1].Ignored != 2 || w[0].IgnoredPaths == nil || w[2].IgnoredPaths == nil {
				t.Errorf("worktrees: %+v", w)
			}
			b := rep.Repos[0].Branches
			if b[1].Owner != "old" || b[1].OwnerState != "archived" || b[1].Commits != 2 || b[1].SHA != app("rev-parse", "old") ||
				!slices.Equal(b[1].Worktrees, []string{elsewhere}) || !b[2].Ready || b[2].OwnerState != "active" || b[4].Worktrees == nil {
				t.Errorf("branches: %+v", b)
			}

			// Without the remote, local refs decide. A broken task no longer owns what it recorded.
			app("remote", "set-url", "origin", l.origin+"-gone")
			testutil.Git(t, l.wt, "checkout", "--quiet", "--detach")
			writeFile(t, filepath.Join(l.taskDir, ".mh", "task.toml"), "not toml [")
			rep, stderr := report("--repo", "app", "--repo", "app")
			if len(rep.Repos) != 1 || len(rep.Repos[0].Warnings) != 1 || len(rep.Warnings) != 1 ||
				!strings.Contains(stderr, "mh: warning: app: fetch failed: ") || !strings.Contains(stderr, "mh: warning: active task t1: ") {
				t.Fatalf("report: %+v\nstderr: %s", rep, stderr)
			}
			got := map[string]string{}
			for _, b := range rep.Repos[0].Branches {
				got[b.Branch] = b.Verdict
			}
			if want := map[string]string{"late": "pushed", "old": "unique", "ready": "landed", "squashed": "contained", "stale": "pushed", "t1": "unique"}; !maps.Equal(got, want) {
				t.Errorf("verdicts without the remote: %v, want %v", got, want)
			}
		})
	}
}

// columns drops the padding of a table, which depends on the length of the paths.
func columns(s string) string {
	var out []string
	for line := range strings.Lines(s) {
		out = append(out, strings.Join(strings.Fields(line), " "))
	}
	return strings.Join(out, "\n")
}

func TestCleanupNothing(t *testing.T) {
	l := newLandRepo(t, "main")
	l.work()
	if r := l.unchanged("cleanup"); r.code != 0 || r.stdout != "nothing to clean up: app\n" || r.stderr != "" {
		t.Errorf("only an active task: %+v", r)
	}
	if r := l.unchanged("cleanup", "--repo", "nope"); r.code != 1 || r.stdout != "" || !strings.Contains(r.stderr, `no repo named "nope"`) {
		t.Errorf("unknown repo: %+v", r)
	}
	if r := l.unchanged("cleanup", "delte"); r.code != 2 || r.stdout != "" {
		t.Errorf("unknown subcommand: %+v", r)
	}
}
