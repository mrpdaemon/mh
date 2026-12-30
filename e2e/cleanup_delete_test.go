package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// leftover adds a worktree in scratch by hand, on a new branch with one commit.
func (l *landRepo) leftover(branch string) string {
	l.Helper()
	path := filepath.Join(l.scratch(), branch)
	testutil.Git(l, l.app, "worktree", "add", "--quiet", "--no-track", "-b", branch, path, "origin/"+l.branch)
	testutil.Commit(l, path, branch+".txt", branch+"\n", "Add "+branch)
	return path
}

// stuckRebase leaves a rebase in the worktree at path unfinished, with nothing
// for git status to show.
func (l *landRepo) stuckRebase(path string, args ...string) {
	l.Helper()
	cmd := exec.Command("git", append([]string{"-C", path, "rebase", "--quiet", "--interactive"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_SEQUENCE_EDITOR=sed -i.bak s/^pick/edit/")
	if out, err := cmd.CombinedOutput(); err != nil {
		l.Fatalf("rebase: %v: %s", err, out)
	}
	if out := testutil.Git(l, path, "status", "--porcelain"); out != "" {
		l.Fatalf("status: %s", out)
	}
}

func (l *landRepo) remove(path string) {
	l.Helper()
	if err := os.RemoveAll(path); err != nil {
		l.Fatal(err)
	}
}

func bothDefaults(t *testing.T, test func(t *testing.T, branch string)) {
	for _, branch := range []string{"main", "master"} {
		t.Run(branch, func(t *testing.T) { test(t, branch) })
	}
}

// TestCleanupDeleteRefusals names a branch and a worktree that could go next to
// each thing that can't.
func TestCleanupDeleteRefusals(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(l *landRepo) (args []string, want string)
		force bool // --force allows it
	}{
		{name: "unknown repo", setup: func(*landRepo) ([]string, string) {
			return []string{"nope:good"}, `  - nope:good: no repo named "nope"`
		}},
		{name: "missing checkout", setup: func(l *landRepo) ([]string, string) {
			l.configure("[repos.old]\npath = \"" + l.root + "/gone\"\n")
			return []string{"old:good"}, "  - old:good: repo old has no main checkout at " + l.root + "/gone"
		}},
		{name: "no such branch", setup: func(l *landRepo) ([]string, string) {
			testutil.Git(l, l.origin, "branch", "theirs")
			return []string{"app:theirs"}, "  - app:theirs: no such branch"
		}},
		{name: "not a worktree", setup: func(l *landRepo) ([]string, string) {
			dir := filepath.Join(l.scratch(), "try", "sub")
			l.leftover("try")
			writeFile(l.T, filepath.Join(l.app, ".git", "info", "exclude"), "sub\n")
			writeFile(l.T, filepath.Join(dir, "x"), "x")
			return []string{"--worktree", dir}, "  - " + dir + ": not a worktree of a registered repo"
		}},
		{name: "default branch", setup: func(l *landRepo) ([]string, string) {
			testutil.Git(l, l.app, "checkout", "--quiet", "--detach")
			return []string{"app:" + l.branch}, "  - app:" + l.branch + ": it's the default branch"
		}},
		{name: "main checkout", setup: func(l *landRepo) ([]string, string) {
			return []string{"--worktree", l.app}, "  - " + l.app + ": it's the main checkout of repo app"
		}},
		{name: "recorded by an active task", setup: func(l *landRepo) ([]string, string) {
			l.git("checkout", "--quiet", "--detach")
			return []string{"app:t1"}, "  - app:t1: belongs to active task t1\n"
		}},
		{name: "used by an active task", setup: func(l *landRepo) ([]string, string) {
			l.git("checkout", "--quiet", "-b", "other")
			return []string{"app:other", "--worktree", l.wt}, "  - app:other: belongs to active task t1\n"
		}},
		{name: "in an active task's folder", setup: func(l *landRepo) ([]string, string) {
			return []string{"--worktree", l.wt}, "  - " + l.wt + ": in the folder of active task t1\n"
		}},
		{name: "ready to archive", setup: func(l *landRepo) ([]string, string) {
			l.work()
			l.git("push", "--quiet", "origin", "HEAD:"+l.branch)
			writeFile(l.T, filepath.Join(l.taskDir, "progress.md"), "---\nphase: done\napproved: 2026-12-18\n---\n")
			return []string{"app:t1", "--worktree", l.wt}, "  - app:t1: belongs to active task t1, which is ready to archive: mh task archive t1\n"
		}},
		{name: "in use in a worktree", setup: func(l *landRepo) ([]string, string) {
			path := l.leftover("try")
			testutil.Git(l, path, "push", "--quiet", "origin", "try")
			return []string{"app:try"}, "  - app:try: in use in " + path + "; to delete both, name that with --worktree\n"
		}},
		{name: "being rebased", setup: func(l *landRepo) ([]string, string) {
			path := l.leftover("try")
			testutil.Git(l, path, "push", "--quiet", "origin", "try")
			l.stuckRebase(path, "HEAD~1")
			return []string{"app:try"}, "  - app:try: in use in " + path
		}},
		{name: "being rebased, folder gone", setup: func(l *landRepo) ([]string, string) {
			path := l.leftover("try")
			testutil.Git(l, path, "push", "--quiet", "origin", "try")
			l.stuckRebase(path, "HEAD~1")
			l.remove(path)
			return []string{"app:try"}, "  - app:try: in use in " + path + "; to delete both, name that with --worktree\n"
		}},
		{name: "being bisected, .git gone", setup: func(l *landRepo) ([]string, string) {
			path := l.leftover("try")
			testutil.Git(l, path, "push", "--quiet", "origin", "try")
			testutil.Git(l, path, "bisect", "start", "HEAD", "HEAD~1")
			testutil.Git(l, path, "checkout", "--quiet", "--detach", "HEAD~1")
			l.remove(filepath.Join(path, ".git"))
			return []string{"app:try"}, "  - app:try: in use in " + path + "; to delete both, name that with --worktree\n"
		}},
		{name: "being rebased in an active task's folder, folder gone", setup: func(l *landRepo) ([]string, string) {
			l.work()
			l.git("checkout", "--quiet", "-b", "other")
			l.stuckRebase(l.wt, "HEAD~1")
			l.remove(l.wt)
			return []string{"app:other"}, "  - app:other: belongs to active task t1\n"
		}},
		{name: "changes set aside by a rebase, .git gone", setup: func(l *landRepo) ([]string, string) {
			path := l.leftover("try")
			writeFile(l.T, filepath.Join(path, "try.txt"), "changed\n")
			l.stuckRebase(path, "--autostash", "HEAD~1")
			l.remove(filepath.Join(path, ".git"))
			return []string{"--worktree", path}, "  - " + path + ": has modified or untracked files, or changes that a rebase set aside"
		}},
		{name: "changes set aside by a rebase, folder gone", force: true, setup: func(l *landRepo) ([]string, string) {
			path := l.leftover("try")
			writeFile(l.T, filepath.Join(path, "try.txt"), "changed\n")
			l.stuckRebase(path, "--autostash", "HEAD~1")
			l.remove(path)
			return []string{"--worktree", path}, "  - " + path + ": only its record has commit "
		}},
		{name: "in use in the main checkout", setup: func(l *landRepo) ([]string, string) {
			testutil.Git(l, l.app, "checkout", "--quiet", "-b", "try")
			return []string{"app:try"}, "  - app:try: in use in the main checkout, " + l.app + "\n"
		}},
		{name: "unreadable active task", setup: func(l *landRepo) ([]string, string) {
			writeFile(l.T, filepath.Join(l.taskDir, ".mh", "task.toml"), "not toml [")
			return nil, "  - active task t1: its task.toml can't be read, so mh doesn't know which branches it owns: "
		}},
		{name: "modified file", setup: func(l *landRepo) ([]string, string) {
			path := l.leftover("try")
			writeFile(l.T, filepath.Join(path, "try.txt"), "changed\n")
			return []string{"--worktree", path}, "  - " + path + ": has modified or untracked files"
		}},
		{name: "untracked file that git's config hides", setup: func(l *landRepo) ([]string, string) {
			testutil.Git(l, l.root, "config", "--global", "status.showUntrackedFiles", "no")
			path := l.leftover("try")
			writeFile(l.T, filepath.Join(path, "new.txt"), "x")
			return []string{"--worktree", path}, "  - " + path + ": has modified or untracked files"
		}},
		{name: "changes set aside by a rebase", setup: func(l *landRepo) ([]string, string) {
			path := l.leftover("try")
			writeFile(l.T, filepath.Join(path, "try.txt"), "changed\n")
			l.stuckRebase(path, "--autostash", "HEAD~1")
			return []string{"--worktree", path}, "  - " + path + ": has modified or untracked files, or changes that a rebase set aside"
		}},
		{name: "locked", setup: func(l *landRepo) ([]string, string) {
			path := l.leftover("try")
			testutil.Git(l, l.app, "worktree", "lock", path)
			return []string{"--worktree", path}, "  - " + path + ": locked; "
		}},
		{name: "can't be inspected", setup: func(l *landRepo) ([]string, string) {
			path := l.leftover("try")
			if err := os.Remove(filepath.Join(path, ".git")); err != nil {
				l.Fatal(err)
			}
			return []string{"--worktree", path}, "  - " + path + ": mh can't inspect it: not a git worktree any more"
		}},
		{name: "another worktree inside", setup: func(l *landRepo) ([]string, string) {
			path := l.leftover("try")
			writeFile(l.T, filepath.Join(l.app, ".git", "info", "exclude"), "nested/\n")
			nested := filepath.Join(path, "nested", "wt")
			testutil.Git(l, path, "worktree", "add", "--quiet", "--detach", nested)
			writeFile(l.T, filepath.Join(nested, "new.txt"), "x")
			return []string{"--worktree", path}, "  - " + path + ": the worktree " + nested + " is inside it"
		}},
		{name: "unique branch", force: true, setup: func(l *landRepo) ([]string, string) {
			testutil.Git(l, l.leftover("try"), "checkout", "--quiet", "--detach", "origin/"+l.branch)
			return []string{"app:try"}, "  - app:try: has commits that aren't in origin/" + l.branch + " or pushed to origin/try: 1; --force deletes it anyway\n"
		}},
		{name: "unique detached HEAD", force: true, setup: func(l *landRepo) ([]string, string) {
			path := l.leftover("try")
			testutil.Git(l, path, "checkout", "--quiet", "--detach")
			head := testutil.Commit(l, path, "more.txt", "x\n", "On no branch")
			return []string{"--worktree", path}, "  - " + path + ": its detached HEAD " + head + " has commits that aren't in origin/" + l.branch + " or in a branch that stays; --force removes it anyway\n"
		}},
		{name: "detached HEAD on a branch that goes too", force: true, setup: func(l *landRepo) ([]string, string) {
			path := l.leftover("try")
			testutil.Git(l, path, "checkout", "--quiet", "--detach")
			return []string{"app:try", "--worktree", path}, "  - " + path + ": its detached HEAD "
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bothDefaults(t, func(t *testing.T, branch string) {
				l := newLandRepo(t, branch)
				testutil.Git(t, l.app, "branch", "good", "origin/"+branch)
				good := filepath.Join(l.scratch(), "good")
				testutil.Git(t, l.app, "worktree", "add", "--quiet", "--detach", good, "origin/"+branch)
				args, want := tc.setup(l)
				args = append([]string{"cleanup", "delete", "app:good", "--worktree", good}, args...)
				for _, force := range []bool{false, true} {
					if force {
						args = append(args, "--force")
					}
					remote := l.remote()
					if force && tc.force {
						if r := mustMH(t, l.root, args...); exists(good) || l.remote() != remote || !strings.Contains(r.stdout, "\n  app  good  "+l.tip()+"\n") {
							t.Errorf("with --force: %+v", r)
						}
						continue
					}
					r := l.unchanged(args...) // the good ones survive too
					if r.code != 1 || r.stdout != "" || !strings.Contains(r.stderr, "mh: problems:\n") || !strings.Contains(r.stderr, want) || !strings.HasSuffix(r.stderr, "\n(nothing was deleted)\n") {
						t.Errorf("force %v: want a refusal with %q, got %+v", force, want, r)
					}
					if strings.Contains(r.stderr, "good:") && tc.name != "unknown repo" && tc.name != "missing checkout" {
						t.Errorf("a problem with the good ones: %s", r.stderr)
					}
				}
			})
		})
	}
}

// TestCleanupDelete deletes one of everything, and restores it with the printed commands.
func TestCleanupDelete(t *testing.T) {
	bothDefaults(t, func(t *testing.T, branch string) {
		l := newLandRepo(t, branch)
		spaced := filepath.Join(l.root, "my app")
		if err := os.Symlink(l.app, spaced); err != nil {
			t.Fatal(err)
		}
		real := l.app
		l.app = spaced
		l.configure("")
		git := func(args ...string) string { t.Helper(); return testutil.Git(t, real, args...) }

		// old was archived while its branch was in use elsewhere; the folder is gone since.
		mustMH(t, l.root, "task", "new", "old", "--repos", "app", "--no-run")
		oldApp := filepath.Join(l.root, "tasks", "old", "app")
		testutil.Git(t, oldApp, "checkout", "--quiet", "--detach")
		stale := filepath.Join(l.scratch(), "stale")
		git("worktree", "add", "--quiet", stale, "old")
		mustMH(t, l.root, "task", "archive", "old")
		if err := os.RemoveAll(stale); err != nil {
			t.Fatal(err)
		}
		odd := "it's-{a,b}"
		git("branch", odd, git("commit-tree", "-m", "Odd", "-p", "HEAD", "HEAD^{tree}"))
		try := l.leftover("try")
		detached := l.leftover("kept")
		testutil.Git(t, detached, "checkout", "--quiet", "--detach")
		head := testutil.Commit(t, detached, "more.txt", "x\n", "On no branch")
		onKept := filepath.Join(l.scratch(), "on-kept") // unique, but branch kept has it
		git("worktree", "add", "--quiet", "--detach", onKept, "kept")

		refs, remote := git("for-each-ref", "refs/heads"), l.remote()
		sha := map[string]string{}
		for _, b := range []string{"old", "try", odd} {
			sha[b] = git("rev-parse", "refs/heads/"+b)
		}
		if r := mustMH(t, l.root, "cleanup", "delete", "--worktree", onKept); !strings.HasSuffix(r.stdout, "\n\nremoved worktree "+onKept+"\n") || exists(onKept) {
			t.Errorf("a detached HEAD on a branch that stays: %+v", r)
		}

		// More than the plan lists, and one folder. Nobody is asked, so this is all there is to see.
		writeFile(t, filepath.Join(real, ".git", "info", "exclude"), "*.log\n.env\nout/\n")
		for _, name := range []string{".env", "b.log", "c.log", "d.log", "out/1", "out/2", "z.log"} {
			writeFile(t, filepath.Join(try, name), "x")
		}
		r := mustMH(t, try, "cleanup", "delete", "app:"+odd, "app:old", "app:try", "app:try", "--worktree", ".", "--worktree", "../detached/../kept",
			"--worktree", try+"/", "--worktree", stale, "--force")
		plan, deleted, _ := strings.Cut(strings.ReplaceAll(r.stdout, l.root, "ROOT"), "\n\n")
		wantPlan := `to delete in app:
  WORKTREE CLASS BRANCH STATE
  ROOT/scratch/try elsewhere try 6 ignored paths
  ROOT/scratch/kept elsewhere - detached HEAD ` + head[:12] + ` is unique
  ROOT/scratch/stale prunable old only git's record is left
  BRANCH OWNER VERDICT PR IN USE
  it's-{a,b} - contained - -
  old old (archived) landed - ROOT/scratch/stale
  try - unique (1 commit) - ROOT/scratch/try
  ignored files that go with ROOT/scratch/try:
    .env
    b.log
    c.log
    d.log
    out/
    and 1 more`
		if columns(plan) != columns(wantPlan) {
			t.Errorf("plan:\n%s\nwant:\n%s", plan, wantPlan)
		}
		want := `removed worktree ROOT/scratch/try
removed worktree ROOT/scratch/kept
removed worktree ROOT/scratch/stale
deleted branches:
  app  it's-{a,b}  ` + sha[odd] + `
  app  old         ` + sha["old"] + `
  app  try         ` + sha["try"] + `
to restore:
  git -C 'ROOT/my app' branch restored-` + head[:12] + ` ` + head + `
  git -C 'ROOT/my app' branch 'it'\''s-{a,b}' ` + sha[odd] + `
  git -C 'ROOT/my app' branch old ` + sha["old"] + `
  git -C 'ROOT/my app' branch try ` + sha["try"] + `
note: your working directory was inside a removed worktree; cd elsewhere
`
		if deleted != want || r.stderr != "" {
			t.Errorf("stderr %q, deleted:\n%s\nwant:\n%s", r.stderr, deleted, want)
		}
		if exists(try) || exists(detached) || strings.Contains(git("worktree", "list"), "scratch") {
			t.Errorf("worktrees left: %s", git("worktree", "list"))
		}
		if got := git("for-each-ref", "--format=%(refname:lstrip=2)", "refs/heads"); got != "kept\n"+branch+"\nt1" {
			t.Errorf("branches left: %s", got)
		}
		if l.remote() != remote {
			t.Error("the remote changed")
		}

		_, restore, _ := strings.Cut(r.stdout, "to restore:\n")
		restore, _, _ = strings.Cut(restore, "note:")
		sh := exec.Command("sh", "-e")
		sh.Dir, sh.Stdin = "/", strings.NewReader(restore)
		if out, err := sh.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if got := git("rev-parse", "refs/heads/restored-"+head[:12]); got != head {
			t.Errorf("restored %s, want %s", got, head)
		}
		git("branch", "--quiet", "-D", "restored-"+head[:12])
		if got := git("for-each-ref", "refs/heads"); got != refs {
			t.Errorf("restored:\n%s\nwant:\n%s", got, refs)
		}
	})
}

// TestCleanupDeleteOnTerminal answers the question in a private tmux server.
func TestCleanupDeleteOnTerminal(t *testing.T) {
	bothDefaults(t, func(t *testing.T, branch string) {
		l := newLandRepo(t, branch)
		sock := testutil.Tmux(t)
		path := l.leftover("try")
		testutil.Git(t, path, "push", "--quiet", "origin", "try")
		writeFile(t, filepath.Join(l.app, ".git", "info", "exclude"), "*.log\n")
		for _, name := range []string{"a", "b", "c", "d", "e", "f", "g"} {
			writeFile(t, filepath.Join(path, name+".log"), "x")
		}
		testutil.Git(t, l.app, "branch", "good", "origin/"+branch)
		args := []string{"cleanup", "delete", "app:try", "app:good", "--worktree", path}
		before := l.remote()

		s := onTerminal(t, sock, "n", "exit 1", args...)
		if !strings.Contains(s, "not approved (nothing was deleted)") || !strings.Contains(s, "Delete 2 branches and 1 worktree? [y/N] n") || strings.Contains(s, "removed") {
			t.Errorf("no:\n%s", s)
		}
		if want := regexp.MustCompile(`(?m)^  ignored files that go with \S+/scratch/try:\n    a\.log\n    b\.log\n    c\.log\n    d\.log\n    e\.log\n    and 2 more\n`); !want.MatchString(s) {
			t.Errorf("ignored files:\n%s", s)
		}
		if !exists(filepath.Join(path, "g.log")) || testutil.Git(t, l.app, "branch", "--list", "try", "good") == "" {
			t.Fatal("deleted without a yes")
		}
		if s := onTerminal(t, sock, "", "exit 1", append(args, "app:nope")...); strings.Contains(s, "[y/N]") || !strings.Contains(s, "app:nope: no such branch") {
			t.Errorf("with a problem:\n%s", s)
		}
		if s := onTerminal(t, sock, "y", "exit 0", args...); !strings.Contains(s, "removed worktree "+path) || !strings.Contains(s, "to restore:") {
			t.Errorf("yes:\n%s", s)
		}
		if exists(path) || testutil.Git(t, l.app, "branch", "--list", "try", "good") != "" || l.remote() != before {
			t.Error("not deleted, or the remote changed")
		}
	})
}

// TestCleanupDeleteInterrupted signals mh while git deletes the first branch.
func TestCleanupDeleteInterrupted(t *testing.T) {
	l := newLandRepo(t, "main")
	testutil.Git(t, l.app, "branch", "first", "origin/main")
	testutil.Git(t, l.app, "branch", "second", "origin/main")
	marker := filepath.Join(l.root, "marker")
	l.hook(filepath.Join(l.app, ".git"), "reference-transaction", "grep -q refs/heads/first || exit 0\n[ -e '"+marker+"-seen' ] && exit 0\n"+
		"touch '"+marker+"-seen' '"+marker+"'; while [ -e '"+marker+"' ]; do sleep 0.05; done")
	var out, errOut strings.Builder
	cmd := exec.Command(mhBin, "cleanup", "delete", "app:first", "app:second")
	cmd.Dir, cmd.Stdout, cmd.Stderr = l.root, &out, &errOut
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); !exists(marker) && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if code := cmd.ProcessState.ExitCode(); code != 1 || errOut.String() != "mh: interrupted (stopped here; the rest wasn't deleted)\n" || !strings.Contains(out.String(), " branch first "+l.base+"\n") {
		t.Errorf("exit %d, stdout:\n%s\nstderr:\n%s", code, out.String(), errOut.String())
	}
	if got := testutil.Git(t, l.app, "branch", "--list", "--format=%(refname:short)", "first", "second"); got != "second" {
		t.Errorf("branches left: %q", got)
	}
}
