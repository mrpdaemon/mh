package agentrun

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// The harness is a script that pushes and fetches, and answers with what happened.
func TestPushBlock(t *testing.T) {
	f := newFixture(t, "")
	origin := testutil.Git(t, f.app, "config", "remote.origin.url")
	scratch := filepath.Join(f.root, "scratch.git")
	testutil.Git(t, f.root, "init", "--quiet", "--bare", scratch)
	script := filepath.Join(f.root, "harness.sh")
	write(t, script, `cd app
try() { "$@" >&2 && echo "ok" || echo "failed"; }
try git push origin HEAD:refs/heads/x
try git push `+origin+` HEAD:refs/heads/x
try git push `+scratch+` HEAD:refs/heads/x
try git fetch origin
git config mh.kept || echo "not kept"
`)
	write(t, os.Getenv("MH_CONFIG"), read(t, os.Getenv("MH_CONFIG"))+`
[harnesses.script.headless]
argv = ["sh", "`+script+`"]
prompt_via = "stdin"
output.format = "text"
`)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "mh.kept")
	t.Setenv("GIT_CONFIG_VALUE_0", "kept")

	for _, c := range []struct{ unset, kept string }{
		{"[]", "kept"},
		{`["GIT_CONFIG_COUNT"]`, "not kept"},
	} {
		f.set("roles.reviewer.harness=script;harnesses.script.unset_env=" + c.unset)
		if o := f.mustRun("{}", false); o.Failure != "" {
			t.Fatalf("unset_env %s: %+v", c.unset, o)
		}
		if got, want := read(t, f.out()), "failed\nfailed\nok\nok\n"+c.kept+"\n"; got != want {
			t.Errorf("unset_env %s: %q, want %q", c.unset, got, want)
		}
		if log := read(t, f.paths().Log); strings.Count(log, "fatal: '/mh blocks pushes to this repo in this session or process: ") != 2 {
			t.Errorf("unset_env %s: log:\n%s", c.unset, log)
		}
	}
}

func TestNoRunWithoutPushBlock(t *testing.T) {
	f := newFixture(t, "")
	write(t, filepath.Join(f.taskDir, "app", ".git"), "gitdir: /nowhere\n")
	if o, err := f.run("{}", false); err == nil || !strings.Contains(err.Error(), "can't block pushes, since the remotes of "+filepath.Join(f.taskDir, "app")+" can't be read: ") {
		t.Fatalf("outcome %+v, %v", o, err)
	}
	if _, err := os.Stat(f.record); !os.IsNotExist(err) {
		t.Error("the harness ran")
	}
	if _, err := os.Stat(f.paths().Record); !os.IsNotExist(err) {
		t.Error("a run was recorded")
	}
}

// A review's process also runs no hooks of the tree. That holds on top of the session's
// environment, and under a git -c.
func TestReviewEnvironment(t *testing.T) {
	f := newFixture(t, "")
	code := testutil.NewTreeCode(t, f.app)
	head := code.Commit(t, filepath.Join(f.taskDir, "app"), "author")
	code.Ran(t)
	res, err := task.New(context.Background(), f.l, task.NewOptions{Name: "r1", Type: tasktype.Review})
	if err != nil {
		t.Fatal(err)
	}
	development := f.taskDir
	f.taskDir = res.Dir
	tree := filepath.Join(f.taskDir, "app-pr-1")
	if err := gitx.WorktreeAddDetached(gitx.WithoutHooks(context.Background()), f.app, tree, head); err != nil {
		t.Fatal(err)
	}
	err = task.Update(f.taskDir, func(file *task.File) error {
		file.Worktrees = []task.Worktree{{Dir: "app-pr-1", Repo: "app", PR: 1, Head: head}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.taskDir, "notes", "brief.md"), "Review app-pr-1/.\n")

	script := filepath.Join(f.root, "harness.sh")
	write(t, script, `cd "$1" || cd app
git status >&2
git commit --quiet --allow-empty -m Empty >&2 || echo "no commit"
git push origin HEAD:refs/heads/x >&2 && echo "pushed"
git fetch origin >&2 || echo "no fetch"
echo "$GIT_CONFIG_COUNT ${GIT_CONFIG_PARAMETERS-unset}"
`)
	write(t, os.Getenv("MH_CONFIG"), read(t, os.Getenv("MH_CONFIG"))+`
[harnesses.script.headless]
argv = ["sh", "`+script+`", "app-pr-1"]
prompt_via = "stdin"
output.format = "text"
`)
	f.set("roles.reviewer.harness=script")
	t.Setenv("GIT_CONFIG_PARAMETERS", "'core.hooksPath'='.hooks'")
	run := func() string {
		t.Helper()
		if o := f.mustRun("{}", false); o.Failure != "" {
			t.Fatalf("%+v", o)
		}
		if log := read(t, f.paths().Log); !strings.Contains(log, "fatal: '/mh blocks pushes to this repo in this session or process: ") {
			t.Errorf("the push wasn't blocked:\n%s", log)
		}
		return read(t, f.out())
	}
	// Each of the two groups has a mark.
	want := fmt.Sprintf("%d unset\n", 1+1+1+len(gitx.NoHooks()))
	if got := run(); got != want {
		t.Errorf("%q, want %q", got, want)
	}
	session, err := gates.TreeEnv(context.Background(), f.l.Config, f.taskDir, os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range session {
		if name, value, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "GIT_CONFIG_") {
			t.Setenv(name, value)
		}
	}
	if got := run(); got != want {
		t.Errorf("under the session: %q, want %q", got, want)
	}
	if ran := code.Ran(t); ran != nil {
		t.Errorf("ran %q", ran)
	}

	// A development task's process gets only the push block, from there too.
	f.taskDir = development
	t.Setenv("GIT_CONFIG_PARAMETERS", "")
	if got, want := run(), "2 \n"; got != want {
		t.Errorf("development: %q, want %q", got, want)
	}
	if ran := code.Ran(t); !slices.Contains(ran, "author pre-commit") {
		t.Errorf("development: ran %q", ran)
	}
}

// A task.toml that breaks during a run could be a review's.
func TestSnapshotRunsNoHooks(t *testing.T) {
	f := newFixture(t, "")
	code := testutil.NewTreeCode(t, f.app)
	code.Commit(t, filepath.Join(f.taskDir, "app"), "author")
	code.Ran(t)
	snapshot(context.Background(), f.taskDir)
	if ran := code.Ran(t); len(ran) == 0 {
		t.Error("control: nothing ran in a development task")
	}
	write(t, task.FilePath(f.taskDir), "[")
	if s := snapshot(context.Background(), f.taskDir); len(s) == 0 || code.Ran(t) != nil {
		t.Errorf("with a broken task.toml: %+v, or something ran", s)
	}
}
