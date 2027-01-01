package doctor

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func captureDebug(t *testing.T) *bytes.Buffer {
	var b bytes.Buffer
	setFor[io.Writer](t, &gitx.DebugOut, &b)
	return &b
}

func TestRepos(t *testing.T) {
	testutil.RequireGit(t)
	e, _ := setup(t, "")
	origin := testutil.Origin(t)
	clone := func(name string) string {
		dir := filepath.Join(e.Home, "Code", name)
		testutil.Git(t, e.Root, "clone", "--quiet", origin, dir)
		return dir
	}
	clone("fine")
	testutil.Git(t, clone("fixed"), "remote", "set-head", "origin", "--delete")
	noHead := clone("no-head")
	testutil.Git(t, noHead, "remote", "set-head", "origin", "--delete")
	noMain := clone("no-main")
	testutil.Git(t, noMain, "remote", "set-head", "origin", "--delete")
	testutil.Git(t, noMain, "update-ref", "-d", "refs/remotes/origin/main")
	wrong := clone("wrong")
	noOrigin := clone("no-origin")
	testutil.Git(t, noOrigin, "remote", "remove", "origin")
	linked := filepath.Join(e.Home, "Code", "linked")
	testutil.Git(t, filepath.Join(e.Home, "Code", "fine"), "worktree", "add", "--quiet", "-b", "x", linked)
	plain := filepath.Join(e.Home, "Code", "plain")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, e.ConfigFile, `
[repos.fine]
[repos.fixed]
default_branch = "main"
[repos.gone]
[repos.linked]
[repos.no-head]
[repos.no-main]
[repos.no-origin]
[repos.plain]
[repos.relative]
path = "x"
[repos.variable]
path = "/{nope}"
[repos.wrong]
default_branch = "trunk"
`)
	findings := run()
	wantIn(t, findings, "repos",
		"ok repo fine: ~/Code/fine, default branch main",
		"ok repo fixed: ~/Code/fixed, default branch main",
		"fail repo gone: ~/Code/gone doesn't exist [clone it there, or correct repos.gone.path, or run mh repo rm gone]",
		"fail repo linked: "+linked+" is a linked worktree of "+e.Home+"/Code/fine; register the main checkout [set repos.linked.path to a main checkout]",
		"warn repo no-head: the default branch isn't known, so mh guesses main: repos.no-head.default_branch isn't set, and there's no origin/HEAD [git -C "+noHead+" remote set-head origin --auto, or set repos.no-head.default_branch]",
		"warn repo no-main: the default branch isn't known, so mh guesses main: repos.no-main.default_branch isn't set, and there's no origin/HEAD and no origin/main [git -C "+noMain+" remote set-head origin --auto, or set repos.no-main.default_branch]",
		"fail repo no-origin: ~/Code/no-origin has no remote named origin [git -C "+noOrigin+" remote add origin <url>]",
		"fail repo plain: "+plain+" is not a git repository [set repos.plain.path to a main checkout]",
		`fail repo relative: repos.relative.path: "x" must be an absolute path or start with ~ or {code_dir} (from `+e.ConfigFile+`) [correct repos.relative.path, or run mh repo rm relative]`,
		`fail repo variable: repos.variable.path: unknown variable {nope}; allowed: {code_dir} (from `+e.ConfigFile+`) [correct repos.variable.path, or run mh repo rm variable]`,
		"warn repo wrong: the default branch is trunk, but there's no origin/trunk in ~/Code/wrong [git -C "+wrong+" fetch origin, or correct repos.wrong.default_branch]")
	// The paths' problems aren't repeated.
	if got := in(findings, "config"); len(got) != 3 || !strings.HasPrefix(got[0], "ok files: ") {
		t.Errorf("config: %q", got)
	}
}

func TestReposWithoutGit(t *testing.T) {
	e, bin := setup(t, "[repos.app]\n[repos.gone]\n[repos.lib]\n[repos.relative]\npath = \"x\"\n")
	for _, name := range []string{"app", "lib"} {
		if err := os.MkdirAll(filepath.Join(e.Home, "Code", name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{
		"fail repo gone: ~/Code/gone doesn't exist [clone it there, or correct repos.gone.path, or run mh repo rm gone]",
		`fail repo relative: repos.relative.path: "x" must be an absolute path or start with ~ or {code_dir} (from ` + e.ConfigFile + `) [correct repos.relative.path, or run mh repo rm relative]`,
		"warn repos: not checked, since git doesn't work [fix git first]",
	}
	setFor(t, &versionTimeout, 300*time.Millisecond)
	for name, body := range map[string]string{"missing": "", "too old": "echo git version 2.20.0", "hanging": "exec sleep 1000"} {
		t.Run(name, func(t *testing.T) {
			if body == "" {
				remove(t, filepath.Join(bin, "git"))
			} else {
				script(t, bin, "git", body)
			}
			start := time.Now()
			findings := run()
			wantIn(t, findings, "repos", want...)
			if got := in(findings, "config"); len(got) != 3 || !strings.HasPrefix(got[0], "ok files: ") {
				t.Errorf("config: %q", got)
			}
			if got := in(findings, "tools"); !strings.HasPrefix(got[0], "fail git: ") {
				t.Errorf("tools: %q", got)
			}
			if d := time.Since(start); d > 20*time.Second {
				t.Errorf("took %s", d)
			}
		})
	}
}

// A git that prints its version may still hang in a repo.
func TestRepoThatHangs(t *testing.T) {
	e, bin := setup(t, "[repos.app]\n")
	app := filepath.Join(e.Home, "Code", "app")
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	newTask(t, e, "a", task.File{})
	setFor(t, &gitTimeout, 300*time.Millisecond)
	script(t, bin, "git", `[ "$1" = --version ] && { echo git version 2.40.1; exit; }`+"\nexec sleep 1000")
	findings := run()
	// Not that the path isn't valid, which nobody knows.
	wantIn(t, findings, "tasks", "warn tasks: generated files and models not checked, since git didn't answer within 300ms [find out why git hangs in the repos]")
	wantIn(t, findings, "repos", "fail repo app: git didn't answer within 300ms in ~/Code/app [find out why git -C "+app+" status hangs]")
	if got := in(findings, "config"); !strings.HasPrefix(got[0], "ok files: ") {
		t.Errorf("config: %q", got)
	}
}
