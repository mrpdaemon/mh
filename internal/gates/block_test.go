package gates

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestRefused(t *testing.T) {
	testutil.Env(t)
	for role, want := range map[string]string{
		"": "", "coordinator": "", "task-summary": "",
		"builder":  "mh task land is refused for the builder (MH_ROLE=builder); only the coordinator does this",
		"explorer": "mh task land is refused for the explorer (MH_ROLE=explorer); only the coordinator does this",
		"reviewer": "mh task land is refused for the reviewer (MH_ROLE=reviewer); only the coordinator does this",
	} {
		t.Setenv("MH_ROLE", role)
		got := ""
		if err := Refused("mh task land"); err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("%q: %q, want %q", role, got, want)
		}
	}
}

// blockFixture is task t1 with worktrees of the repos app and lib.
type blockFixture struct {
	t        *testing.T
	c        *config.Config
	dir      string // the task folder
	app, lib string // worktrees
	mainApp  string // app's main checkout
	appURL   string
}

func newBlockFixture(t *testing.T) *blockFixture {
	t.Helper()
	e := testutil.Env(t)
	f := &blockFixture{t: t, dir: filepath.Join(e.Root, "t1"), appURL: testutil.Origin(t)}
	f.app, f.lib = filepath.Join(f.dir, "app"), filepath.Join(f.dir, "lib")
	f.mainApp = testutil.Clone(t, f.appURL)
	mainLib := testutil.Clone(t, testutil.Origin(t))
	f.c = &config.Config{Repos: map[string]*config.Repo{"app": {Path: f.mainApp}, "lib": {Path: mainLib}}}
	testutil.Git(t, f.mainApp, "worktree", "add", "--quiet", "-b", "t1", f.app)
	testutil.Git(t, mainLib, "worktree", "add", "--quiet", "-b", "t1", f.lib)
	if err := os.MkdirAll(filepath.Join(f.dir, task.MetaDir), 0o755); err != nil {
		t.Fatal(err)
	}
	f.record("app", "lib")
	return f
}

// record saves a task.toml with a worktree for each of the repos.
func (f *blockFixture) record(repos ...string) {
	f.t.Helper()
	rec := &task.File{Name: "t1", Roles: config.RoleOverrides{"coordinator": {"harness": config.HarnessClaudeCode}}}
	for _, r := range repos {
		rec.Worktrees = append(rec.Worktrees, task.Worktree{Dir: r, Repo: r})
	}
	if err := task.Save(f.dir, rec); err != nil {
		f.t.Fatal(err)
	}
}

// environ returns a process's environment with the block, on top of the test's and extra.
func (f *blockFixture) environ(extra ...string) []string {
	f.t.Helper()
	env := append(os.Environ(), extra...)
	block, err := PushBlock(context.Background(), f.c, f.dir, env)
	if err != nil {
		f.t.Fatal(err)
	}
	return append(env, block...)
}

func git(dir string, env []string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (f *blockFixture) blocked(dir string, env []string, remote string) {
	f.t.Helper()
	out, err := git(dir, env, "push", remote, "HEAD:refs/heads/pushed")
	if err == nil || !strings.Contains(out, "'/mh blocks pushes to this repo in this session or process: ") {
		f.t.Errorf("push %s from %s: %v, %s", remote, dir, err, out)
	}
}

func (f *blockFixture) works(dir string, env []string, args ...string) {
	f.t.Helper()
	if out, err := git(dir, env, args...); err != nil {
		f.t.Errorf("git %q in %s: %v, %s", args, dir, err, out)
	}
}

func bare(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bare.git")
	testutil.Git(t, filepath.Dir(dir), "init", "--quiet", "--bare", dir)
	return dir
}

func TestPushBlock(t *testing.T) {
	f := newBlockFixture(t)
	fork := bare(t)
	testutil.Git(t, f.app, "remote", "add", "my.fork", fork)
	env := f.environ()

	f.blocked(f.app, env, "origin")
	f.blocked(f.app, env, f.appURL)
	f.blocked(f.app, env, "my.fork")
	f.blocked(f.app, env, fork)
	f.blocked(f.mainApp, env, "origin")
	f.blocked(f.lib, env, "origin")
	f.blocked(f.lib, env, f.appURL)
	f.works(f.app, env, "fetch", "origin")
	f.works(f.app, env, "fetch", "my.fork")
	f.works(f.app, env, "ls-remote", f.appURL)

	scratch := bare(t)
	clone := testutil.Clone(t, scratch)
	testutil.Commit(t, clone, "a.txt", "a\n", "Scratch")
	f.works(clone, env, "push", "origin", "HEAD:refs/heads/pushed")
	f.works(f.app, env, "push", scratch, "HEAD:refs/heads/app")
	f.works(f.app, os.Environ(), "push", "origin", "HEAD:refs/heads/pushed")
}

func TestPushBlockPushURL(t *testing.T) {
	f := newBlockFixture(t)
	push, second := bare(t), bare(t)
	testutil.Git(t, f.app, "config", "remote.origin.pushurl", push)
	testutil.Git(t, f.app, "config", "--add", "remote.origin.pushurl", second)
	testutil.Git(t, f.app, "config", "--add", "remote.origin.url", bare(t))
	env := f.environ()
	for _, remote := range []string{"origin", f.appURL, push, second} {
		f.blocked(f.app, env, remote)
	}
	for _, dir := range []string{push, second} {
		if out, err := git(dir, env, "for-each-ref"); err != nil || out != "" {
			t.Errorf("%s got a push: %v, %s", dir, err, out)
		}
	}
	f.works(f.app, env, "fetch", "origin")

	// With one URL for both, fetching fails too.
	testutil.Git(t, f.lib, "config", "remote.origin.pushurl", testutil.Git(t, f.lib, "config", "remote.origin.url"))
	env = f.environ()
	f.blocked(f.lib, env, "origin")
	if out, err := git(f.lib, env, "fetch", "origin"); err == nil || !strings.Contains(out, "mh blocks") {
		t.Errorf("fetch: %v, %s", err, out)
	}
}

// An mh that runs under the block can fetch and sees the real URLs, but can't push.
func TestPushBlockAndOwnGit(t *testing.T) {
	ctx := context.Background()
	f := newBlockFixture(t)
	libURL := testutil.Git(t, f.lib, "config", "remote.origin.url")
	testutil.Git(t, f.app, "config", "remote.origin.pushurl", f.appURL)
	// git matches by prefix, so this one also covers the URL of lib.
	testutil.Git(t, f.app, "config", "--add", "remote.origin.pushurl", strings.TrimSuffix(libURL, ".git"))
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+libURL+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "lib:")
	heads := map[string]string{}
	for _, dir := range []string{f.app, f.lib} {
		heads[dir] = testutil.Commit(t, dir, "new.txt", "new\n", "New")
		if PushBlocked(ctx, dir) {
			t.Errorf("control: the push from %s counts as blocked", dir)
		}
	}

	env := f.environ()
	for _, kv := range env {
		if k, v, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "GIT_CONFIG_") {
			t.Setenv(k, v)
		}
	}
	for dir, url := range map[string]string{f.app: f.appURL, f.lib: libURL} {
		if out, err := git(dir, env, "fetch", "origin"); err == nil || !strings.Contains(out, "mh blocks") {
			t.Errorf("control: git fetch in %s: %v, %s", dir, err, out)
		}
		if err := gitx.Fetch(ctx, dir, "main"); err != nil {
			t.Error(err)
		}
		if got, err := gitx.RemoteURL(ctx, dir, "origin"); err != nil || got != url {
			t.Errorf("origin of %s: %q, %v, want %q", dir, got, err, url)
		}
		f.blocked(dir, env, "origin")
		if !PushBlocked(ctx, dir) {
			t.Errorf("the push from %s doesn't count as blocked", dir)
		}
		var pe *gitx.PushError
		if err := gitx.PushCommit(ctx, dir, heads[dir], "pushed"); !errors.As(err, &pe) || !strings.Contains(err.Error(), "'"+pushBlock) {
			t.Errorf("push from %s: %v", dir, err)
		}
		if refs := testutil.Git(t, url, "for-each-ref", "refs/heads/pushed"); refs != "" {
			t.Errorf("%s got a push: %s", url, refs)
		}
	}
	if got, err := gitx.ExpandURL(ctx, f.app, "lib:"); err != nil || got != libURL {
		t.Errorf("the user's own entry: %q, %v", got, err)
	}
}

// The user's own rules rewrite URLs too, and git compares each rule with the URL in the config.
func TestPushBlockUserRules(t *testing.T) {
	f := newBlockFixture(t)
	base, name := filepath.Split(f.appURL)
	testutil.Git(t, f.app, "config", "--global", "url."+base+".insteadOf", "short:")
	testutil.Git(t, f.app, "config", "--global", "url."+base+".pushInsteadOf", "short:")
	testutil.Git(t, f.app, "config", "remote.origin.url", "short:"+name)
	env := f.environ()
	f.blocked(f.app, env, "origin")
	f.blocked(f.app, env, "short:"+name)
	f.works(f.app, env, "fetch", "origin")
}

func TestPushBlockKeepsGitConfig(t *testing.T) {
	f := newBlockFixture(t)
	env := f.environ("GIT_CONFIG_COUNT=7", "GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=user.nickname", "GIT_CONFIG_VALUE_0=n",
		"GIT_CONFIG_KEY_1=remote.env.url", "GIT_CONFIG_VALUE_1=/from/env")
	if out, err := git(f.app, env, "config", "user.nickname"); err != nil || out != "n" {
		t.Errorf("user.nickname: %v, %q", err, out)
	}
	f.blocked(f.app, env, "origin")
	f.blocked(f.lib, env, "origin")
	if env[len(env)-1] != "GIT_CONFIG_COUNT=5" {
		t.Errorf("last entry %q", env[len(env)-1])
	}

	// An empty count is none, for git too.
	f.blocked(f.app, f.environ("GIT_CONFIG_COUNT="), "origin")
	for _, count := range []string{"x", "-1"} {
		if block, err := PushBlock(context.Background(), f.c, f.dir, []string{"GIT_CONFIG_COUNT=" + count}); err == nil || block != nil {
			t.Errorf("GIT_CONFIG_COUNT=%s: %q, %v", count, block, err)
		}
	}
}

func TestPushBlockWorktrees(t *testing.T) {
	f := newBlockFixture(t)
	block := func() ([]string, error) {
		return PushBlock(context.Background(), f.c, f.dir, nil)
	}
	fails := func(want string) {
		t.Helper()
		if b, err := block(); err == nil || b != nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q, %v, want an error with %q", b, err, want)
		}
	}
	all, err := block()
	if err != nil || len(all) != 7 {
		t.Fatalf("%q, %v", all, err)
	}

	f.record("lib") // app's worktree is still there, but unrecorded
	if got, err := block(); err != nil || !slices.Equal(got, all) {
		t.Errorf("unrecorded worktree: %q, %v, want %q", got, err, all)
	}
	f.record("app", "lib")

	if err := os.RemoveAll(f.app); err != nil {
		t.Fatal(err)
	}
	if got, err := block(); err != nil || !slices.Equal(got, all) {
		t.Errorf("missing worktree: %q, %v, want %q", got, err, all)
	}
	app := f.c.Repos["app"]
	delete(f.c.Repos, "app")
	fails("can't block pushes to app: its worktree " + f.app + " is missing, and the repo isn't registered")
	f.c.Repos["app"] = app

	// Not a checkout any more, in a folder that may be in one.
	testutil.Git(t, f.dir, "init", "--quiet")
	if err := os.Mkdir(f.app, 0o755); err != nil {
		t.Fatal(err)
	}
	fails("the remotes of " + f.app + " can't be read: " + f.app + " isn't the root of a git checkout")
	if err := os.WriteFile(filepath.Join(f.app, ".git"), []byte("gitdir: /nowhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fails("the remotes of " + f.app + " can't be read: git -C ")
}

func TestPushBlockWithoutRemotes(t *testing.T) {
	f := newBlockFixture(t)
	f.record()
	testutil.Git(t, f.app, "remote", "remove", "origin")
	testutil.Git(t, f.lib, "remote", "remove", "origin")
	if block, err := PushBlock(context.Background(), f.c, f.dir, nil); err != nil || block != nil {
		t.Errorf("%q, %v, want nothing", block, err)
	}
}
