package cli

import (
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// treeFixture is a review r1 with a worktree of somebody else's commit, and a development
// task d1 of the same repo, whose config names hooks in the tree.
type treeFixture struct {
	t                *testing.T
	tasks, app, tree string
	code             *testutil.TreeCode
	log              string // the stub claude's
}

func newTreeFixture(t *testing.T) *treeFixture {
	t.Helper()
	ctx := context.Background()
	_, tasks := taskSetup(t)
	t.Setenv("MH_TEST_AS_MH", "1") // for the mh in front of the session's command
	f := &treeFixture{t: t, tasks: tasks, tree: filepath.Join(tasks, "r1", "app-pr-1"), log: testutil.StubClaude(t)}
	l, err := config.Load(ctx, config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	f.app = l.Config.Repos["app"].Path
	f.code = testutil.NewTreeCode(t, f.app)
	if res, err := task.New(ctx, l, task.NewOptions{Name: "d1", Repos: []string{"app"}}); err != nil || res.Failed() {
		t.Fatalf("task new: %+v, %v", res, err)
	}
	head := f.code.Commit(t, filepath.Join(tasks, "d1", "app"), "author")
	if _, err := task.New(ctx, l, task.NewOptions{Name: "r1", Type: tasktype.Review}); err != nil {
		t.Fatal(err)
	}
	if err := gitx.WorktreeAddDetached(gitx.WithoutHooks(ctx), f.app, f.tree, head); err != nil {
		t.Fatal(err)
	}
	err = task.Update(filepath.Join(tasks, "r1"), func(file *task.File) error {
		file.Worktrees = []task.Worktree{{Dir: "app-pr-1", Repo: "app", PR: 1, Head: head}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// A pushurl that's the remote's URL makes the block stop a plain fetch too.
	testutil.Git(t, f.app, "config", "remote.origin.pushurl", testutil.Git(t, f.app, "config", "remote.origin.url"))

	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "user.nickname")
	t.Setenv("GIT_CONFIG_VALUE_0", "n")
	t.Setenv("GIT_CONFIG_PARAMETERS", "'core.hooksPath'='.hooks'")
	f.code.Ran(t)
	return f
}

func (f *treeFixture) mh(args ...string) {
	f.t.Helper()
	if code, out, errOut := run(f.t, args...); code != ExitOK {
		f.t.Fatalf("mh %q: exit %d, stderr %q\n%s", args, code, errOut, out)
	}
}

// launched returns the environment of the n-th session.
func (f *treeFixture) launched(n int) []string {
	f.t.Helper()
	waitCalls(f.t, f.log, n)
	b, err := os.ReadFile(f.log + ".env")
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func gitVars(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return name != "GIT_CONFIG_COUNT" && name != "GIT_CONFIG_PARAMETERS" &&
			!strings.HasPrefix(name, "GIT_CONFIG_KEY_") && !strings.HasPrefix(name, "GIT_CONFIG_VALUE_")
	})
}

// clean checks that env has only the git settings that the user's had.
func (f *treeFixture) clean(what string, env []string) {
	f.t.Helper()
	got := gitVars(env)
	slices.Sort(got)
	want := []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=user.nickname", "GIT_CONFIG_PARAMETERS='core.hooksPath'='.hooks'", "GIT_CONFIG_VALUE_0=n"}
	if !slices.Equal(got, want) {
		f.t.Errorf("%s: %q, want %q", what, got, want)
	}
}

// review checks the environment of the review's session: no push to the remotes, and no hook.
func (f *treeFixture) review(what string, env []string, remotes ...string) {
	f.t.Helper()
	git := func(args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = f.tree, env
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	f.code.Ran(f.t)
	for _, remote := range remotes {
		if out, err := git("push", remote, "HEAD:refs/heads/pushed"); err == nil || !strings.Contains(out, "mh blocks pushes to this repo") {
			f.t.Errorf("%s: push %s: %v, %s", what, remote, err, out)
		}
	}
	if out, err := git("fetch", "origin"); err == nil || !strings.Contains(out, "mh blocks") {
		f.t.Errorf("%s: control: git fetch: %v, %s", what, err, out)
	}
	for _, args := range [][]string{{"status"}, {"commit", "--quiet", "--allow-empty", "-m", "Empty"}} {
		if out, err := git(args...); err != nil {
			f.t.Errorf("%s: git %q: %v, %s", what, args, err, out)
		}
	}
	if out, err := git("config", "user.nickname"); err != nil || out != "n" {
		f.t.Errorf("%s: the user's own entry: %v, %q", what, err, out)
	}
	if ran := f.code.Ran(f.t); ran != nil {
		f.t.Errorf("%s: ran %q", what, ran)
	}
}

// inside gives the test the git settings of a session, as an mh that it runs has them.
func (f *treeFixture) inside(env []string) {
	f.t.Helper()
	testutil.Unsetenv(f.t, "GIT_CONFIG_PARAMETERS")
	for _, kv := range gitVars(env) {
		name, value, _ := strings.Cut(kv, "=")
		f.t.Setenv(name, value)
	}
}

func TestReviewSessionTmux(t *testing.T) {
	f := newTreeFixture(t)
	sock := testutil.Tmux(t)
	t.Setenv("MH_SET", "runner.tmux.socket="+sock)
	// shell returns the environment of the shell in a pane.
	shell := func(name, pane string) []string {
		t.Helper()
		waitShell(t, sock, pane)
		out := filepath.Join(t.TempDir(), name)
		tmuxOutput(t, sock, "send-keys", "-t", pane, "env > "+runner.Quote([]string{out})+"; tmux -L "+sock+" wait-for -S "+name, "Enter")
		tmuxOutput(t, sock, "wait-for", name)
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		waitShell(t, sock, pane)
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
	panes := func(task string) []string {
		return strings.Fields(tmuxOutput(t, sock, "list-panes", "-t", "=home:"+task, "-F", "#{pane_id}"))
	}

	f.mh("task", "run", "r1")
	f.review("new window", f.launched(1), "origin")
	for i, pane := range panes("r1") {
		f.clean([]string{"the window's other pane", "the shell after the session"}[i], shell([]string{"other", "after"}[i], pane))
	}

	// The block is worked out again, here for a remote that's new.
	fork := testutil.Origin(t)
	testutil.Git(t, f.app, "remote", "add", "fork", fork)
	f.mh("task", "run", "r1")
	env := f.launched(2)
	f.review("reused pane", env, "origin", "fork")
	if got := len(panes("r1")); got != 2 {
		t.Errorf("%d panes", got)
	}
	waitShell(t, sock, panes("r1")[1])
	tmuxOutput(t, sock, "kill-pane", "-t", panes("r1")[1])
	f.mh("task", "run", "r1")
	f.review("replaced pane", f.launched(3), "origin", "fork")

	// From inside the session.
	f.inside(env)
	f.mh("repo", "sync", "app")
	f.mh("task", "run", "d1")
	d1 := f.launched(4)
	if !slices.Contains(d1, "MH_TASK=d1") {
		t.Fatalf("launched %q", d1)
	}
	f.clean("another task's session", d1)
	// Landing it from there is refused before the checks, which would find that it has no review.
	land := func(repo string) string {
		t.Helper()
		code, out, errOut := run(t, "task", "land", "d1", "--repo", repo, "--approved", testutil.Git(t, f.app, "rev-parse", "HEAD"))
		if code != ExitFailure || out != "" {
			t.Errorf("land %s: exit %d, stdout %q", repo, code, out)
		}
		return errOut
	}
	if got := land("app"); !strings.HasPrefix(got, "mh: can't land app from here, ") || !strings.Contains(got, "outside the review session") || !strings.HasSuffix(got, " (nothing was pushed)\n") {
		t.Errorf("land: %q", got)
	}
	if got := land("lib"); strings.Contains(got, "from here") {
		t.Errorf("land in a repo that the review doesn't have: %q", got)
	}
	// Its preview says so, but not outside the session.
	const warning = "mh: warning: app: it can't be landed from here, "
	if code, _, errOut := run(t, "task", "preview", "d1"); code != ExitOK || !strings.HasPrefix(errOut, warning) || strings.Count(errOut, "\n") != 1 {
		t.Errorf("preview: exit %d, stderr %q", code, errOut)
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	if code, _, errOut := run(t, "task", "preview", "d1"); code != ExitOK || errOut != "" {
		t.Errorf("preview outside the session: exit %d, stderr %q", code, errOut)
	}
	f.clean("another task's shell", shell("d1", panes("d1")[0]))
}

func TestReviewSessionTerminal(t *testing.T) {
	f := newTreeFixture(t)
	setTerminal(t, true)
	terminalExec = func(dir, argv0 string, argv, env []string) error {
		cmd := exec.Command(argv0, argv[1:]...)
		cmd.Dir, cmd.Env = dir, env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Errorf("%q: %v\n%s", argv, err, out)
		}
		return nil
	}
	t.Cleanup(func() { terminalExec = nil })

	f.mh("task", "run", "--here", "r1")
	env := f.launched(1)
	f.review("terminal", env, "origin")
	for _, v := range []string{"MH_TASK=r1", "MH_ROLE=coordinator"} {
		if !slices.Contains(env, v) {
			t.Errorf("the session lacks %s", v)
		}
	}

	// A tmux server that mh starts from inside the session passes its environment to every window.
	sock := testutil.Tmux(t)
	f.inside(env)
	f.mh("repo", "sync", "app")
	f.mh("task", "run", "d1", "--set", "runner.tmux.socket="+sock)
	want := []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=user.nickname", "GIT_CONFIG_VALUE_0=n"}
	got := gitVars(f.launched(2))
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("another task's session has %q, want %q", got, want)
	}
}

// A review's session isn't started if its command is missing, or if pushes can't be blocked.
func TestReviewSessionFails(t *testing.T) {
	f := newTreeFixture(t)
	dir := filepath.Join(f.tasks, "r1")
	for _, args := range [][]string{{"internal", "task-env"}, {"internal", "task-env", dir, "env"}, {"internal", "task-env", dir, "--"}, {"internal", "task-env", "--", dir, "env"}} {
		if code, _, errOut := run(t, args...); code != ExitUsage || !strings.Contains(errOut, "give the task folder, then -- and the command") {
			t.Errorf("%q: exit %d, %s", args, code, errOut)
		}
	}
	if code, _, errOut := run(t, "internal", "task-env", dir, "--", "mh-no-such-binary"); code != ExitFailure || !strings.Contains(errOut, `"mh-no-such-binary": executable file not found`) {
		t.Errorf("a missing command: exit %d, %s", code, errOut)
	}

	setTerminal(t, true)
	execs := countExecs(t)
	withoutTmux(t)
	if err := os.Remove(filepath.Join(strings.Split(os.Getenv("PATH"), string(os.PathListSeparator))[0], "claude")); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := run(t, "task", "run", "--here", "r1"); code != ExitFailure || !strings.Contains(errOut, `"claude": executable file not found`) || *execs != 0 {
		t.Errorf("without the harness: exit %d, %d launches, %s", code, *execs, errOut)
	}

	writeTestFile(t, filepath.Join(f.tree, ".git"), "gitdir: /nowhere\n")
	if code, _, errOut := run(t, "internal", "task-env", dir, "--", "true"); code != ExitFailure || !strings.Contains(errOut, "can't block pushes, since the remotes of "+f.tree+" can't be read") {
		t.Errorf("a broken worktree: exit %d, %s", code, errOut)
	}
}

// A review's task.toml can be broken. mh then can't tell that it's a review, and still runs
// nothing from its tree.
func TestBrokenReviewRunsNothing(t *testing.T) {
	for name, tc := range map[string]struct{ verb, from, to string }{
		"syntax error, archive": {"archive", "schema = ", "schema = = "},
		"syntax error, delete":  {"delete", "schema = ", "schema = = "},
		"unknown type, archive": {"archive", `type = "review"`, `type = "audit"`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTreeFixture(t)
			setTerminal(t, false)
			t.Setenv("MH_SET", "runner.kind=terminal")
			dir := filepath.Join(f.tasks, "r1")

			// The development task has the same tree, and keeps its hooks.
			for _, args := range [][]string{{"task", "status", "d1"}, {"task", "delete", "--force", "d1"}} {
				if f.mh(args...); !slices.Contains(f.code.Ran(t), "author fsmonitor") {
					t.Errorf("mh %q ran no fsmonitor in a development task", args)
				}
			}

			toml := filepath.Join(dir, ".mh", "task.toml")
			b, err := os.ReadFile(toml)
			if err != nil || !strings.Contains(string(b), tc.from) {
				t.Fatalf("%v\n%s", err, b)
			}
			writeTestFile(t, toml, strings.Replace(string(b), tc.from, tc.to, 1))
			writeTestFile(t, filepath.Join(f.tree, "mine.txt"), "") // so that archive refuses
			testutil.Git(t, f.tree, "status")
			if ran := f.code.Ran(t); !slices.Contains(ran, "author fsmonitor") {
				t.Errorf("control: git status ran %q", ran)
			}
			quiet := func(want string, args ...string) {
				t.Helper()
				code, out, errOut := run(t, args...)
				if !strings.Contains(out+errOut, want) {
					t.Errorf("mh %q: exit %d, stderr %q, stdout:\n%s\nwant %s", args, code, errOut, out, want)
				}
				if ran := f.code.Ran(t); ran != nil {
					t.Errorf("mh %q ran %q", args, ran)
				}
			}
			quiet("r1", "task", "list")
			quiet("app-pr-1", "task", "list", "--verbose")
			quiet("uncommitted changes", "task", "status", "r1")
			quiet("app-pr-1", "task", "resolve", "r1", "--json")
			quiet("app-pr-1: uncommitted changes", "task", tc.verb, "r1")
			quiet("app-pr-1: removed worktree", "task", tc.verb, "--force", "r1")
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Errorf("the task is still there: %v", err)
			}
		})
	}
}

// If the block can't be worked out, mh says so itself, and opens or changes nothing.
func TestReviewSessionBlockFails(t *testing.T) {
	f := newTreeFixture(t)
	sock := testutil.Tmux(t)
	t.Setenv("MH_SET", "runner.tmux.socket="+sock)
	gitFile := filepath.Join(f.tree, ".git")
	link, err := os.ReadFile(gitFile)
	if err != nil {
		t.Fatal(err)
	}
	fails := func(args ...string) {
		t.Helper()
		before := testutil.Tree(t, filepath.Join(f.tasks, "r1"))
		code, out, errOut := run(t, args...)
		if want := "can't block pushes, since the remotes of " + f.tree + " can't be read"; code != ExitFailure || !strings.Contains(out+errOut, want) {
			t.Errorf("mh %q: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
		if after := testutil.Tree(t, filepath.Join(f.tasks, "r1")); !maps.Equal(before, after) {
			t.Errorf("mh %q changed files: %v\nwas %v", args, after, before)
		}
	}
	writeTestFile(t, gitFile, "gitdir: /nowhere\n")
	fails("task", "run", "r1")
	fails("task", "run", "r1", "--role", "reviewer.model=other")
	if err := exec.Command("tmux", "-L", sock, "has-session").Run(); err == nil {
		t.Error("a tmux session was opened")
	}
	setTerminal(t, true)
	execs := countExecs(t)
	if fails("task", "run", "--here", "r1"); *execs != 0 {
		t.Error("the session was started")
	}

	writeTestFile(t, gitFile, string(link))
	f.mh("task", "run", "r1")
	f.launched(1)
	agent := strings.Fields(tmuxOutput(t, sock, "list-panes", "-t", "=home:r1", "-F", "#{pane_id}"))[1]
	// waitShell takes the stub, a shell script, for a shell. Only with the prompt in front of it
	// is the word at the real one.
	tmuxOutput(t, sock, "send-keys", "-t", agent, "typed")
	screen := func() string { return tmuxOutput(t, sock, "capture-pane", "-p", "-t", agent) }
	for deadline := time.Now().Add(10 * time.Second); !strings.HasSuffix(screen(), " typed"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the text was never typed: %q", screen())
		}
	}
	writeTestFile(t, gitFile, "gitdir: /nowhere\n")
	fails("task", "run", "r1")
	if got := screen(); !strings.HasSuffix(got, " typed") {
		t.Errorf("the pane was changed: %q", got)
	}
	// After mh down, mh up restarts the session in its open window.
	windDown(t, filepath.Join(f.tasks, "r1"))
	fails("up", "--dry-run")
	fails("up")
	if got := screen(); !strings.HasSuffix(got, " typed") {
		t.Errorf("mh up changed the pane: %q", got)
	}
	if _, err := task.LiftWindDown(filepath.Join(f.tasks, "r1"), "r1", events.LiftedByUp); err != nil {
		t.Fatal(err)
	}
	tmuxOutput(t, sock, "kill-window", "-t", "=home:r1")
	fails("up", "--dry-run")
	fails("up")
	if out, _ := exec.Command("tmux", "-L", sock, "list-windows", "-a", "-F", "#{window_name}").Output(); slices.Contains(strings.Fields(string(out)), "r1") {
		t.Errorf("mh up opened a window: %s", out)
	}
}
