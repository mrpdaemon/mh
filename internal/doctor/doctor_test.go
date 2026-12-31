package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness/claudecode"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const testVersion = "1.2.3"

// setup writes config.toml, and leaves only git, sleep, this binary as mh and
// working versions of the other tools on PATH, in the folder it returns. The
// settings change the default profile.
func setup(t *testing.T, cfg string, settings ...string) (e *testutil.Environment, bin string) {
	t.Helper()
	e = testutil.Env(t)
	testutil.SetProfile(t, e, settings...)
	write(t, e.ConfigFile, cfg)
	bin = t.TempDir()
	for _, name := range []string{"git", "sleep"} { // sleep is for testutil.Sleeper
		if path, err := exec.LookPath(name); err == nil {
			if err := os.Symlink(path, filepath.Join(bin, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(bin, "mh")); err != nil {
		t.Fatal(err)
	}
	prints(t, bin, "tmux", "tmux 3.4")
	prints(t, bin, "claude", "2.1.400 (Claude Code)")
	prints(t, bin, "agy", "1.7.0")
	prints(t, bin, "fx", "0.0.21")
	t.Setenv("PATH", bin)
	return e, bin
}

// setupOwn is setup for a config that names a default profile of its own.
func setupOwn(t *testing.T, cfg string) (e *testutil.Environment, bin string) {
	t.Helper()
	e, bin = setup(t, cfg)
	testutil.NoProfile(t, e)
	return e, bin
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// script puts a shell script on PATH, in place of what has that name.
func script(t *testing.T, bin, name, body string) {
	t.Helper()
	path := filepath.Join(bin, name)
	remove(t, path)
	write(t, path, "#!/bin/sh\nPATH=/usr/bin:/bin\n"+body+"\n")
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func prints(t *testing.T, bin, name, version string) {
	t.Helper()
	script(t, bin, name, "echo '"+version+"'")
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

// newTask creates a task without generated files, and returns its folder.
func newTask(t *testing.T, e *testutil.Environment, name string, f task.File) string {
	t.Helper()
	f.Name, f.FullName = name, name
	if f.Roles == nil {
		f.Roles = config.RoleOverrides{"coordinator": {"harness": "claude-code"}}
	}
	dir := filepath.Join(e.Home, "Code", "tasks", name)
	if err := os.MkdirAll(filepath.Join(dir, task.MetaDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := task.Save(dir, &f); err != nil {
		t.Fatal(err)
	}
	return dir
}

// managed is where run looks for Claude Code's managed settings.
func managed() string { return filepath.Join(os.Getenv("HOME"), "managed") }

func run(sets ...string) []Finding {
	return Run(context.Background(), Options{Version: testVersion, Config: config.Options{Sets: sets}, ManagedDir: managed()})
}

// in returns a group's findings, one per line: "<status> <name>: <message>", and " [<fix>]" if there's one.
func in(findings []Finding, group string) []string {
	var out []string
	for _, f := range findings {
		if f.Group != group {
			continue
		}
		line := fmt.Sprintf("%s %s: %s", f.Status, f.Name, f.Message)
		if f.Fix != "" {
			line += " [" + f.Fix + "]"
		}
		out = append(out, line)
	}
	return out
}

func wantIn(t *testing.T, findings []Finding, group string, want ...string) {
	t.Helper()
	if got := in(findings, group); !slices.Equal(got, want) {
		t.Errorf("%s:\n  %s\nwant:\n  %s", group, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	for _, f := range findings {
		if (f.Status == OK) != (f.Fix == "") {
			t.Errorf("status and fix don't match: %+v", f)
		}
	}
}

func TestWrite(t *testing.T) {
	findings := []Finding{
		{"tools", "git", OK, "2.56.1 (needs 2.38)", ""},
		{"tools", "agy", Fail, "not found\x1b[31m", "install\nagy"},
		{"repos", "a-name-that-is-longer-than-the-others", Warn, "unusual", "change it"},
	}
	var b strings.Builder
	if err := Write(&b, findings); err != nil {
		t.Fatal(err)
	}
	want := `tools
  ok    git  2.56.1 (needs 2.38)
  fail  agy  not found [31m
             fix: install agy
repos
  warn  a-name-that-is-longer-than-the-others  unusual
             fix: change it
1 failure, 1 warning, 1 ok
`
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}
	if !Failed(findings) || Failed(findings[2:]) || Failed(nil) {
		t.Error("only a failure is a failure")
	}
}

func TestJSONKeys(t *testing.T) {
	b, err := json.Marshal(Finding{"tools", "git", OK, "fine", ""})
	if want := `{"group":"tools","name":"git","status":"ok","message":"fine","fix":""}`; err != nil || string(b) != want {
		t.Errorf("%s, %v", b, err)
	}
}

func TestList(t *testing.T) {
	for want, items := range map[string][]string{
		"": nil, "a": {"a"}, "a and b": {"a", "b"}, "a, b and c": {"a", "b", "c"}, "a, b, c and 2 more": {"a", "b", "c", "d", "e"},
	} {
		if got := list(items); got != want {
			t.Errorf("list(%q) = %q, want %q", items, got, want)
		}
	}
}

func TestDefaultsAreFine(t *testing.T) {
	setup(t, "")
	findings := run()
	if Failed(findings) {
		t.Errorf("findings: %+v", findings)
	}
	wantIn(t, findings, "config",
		"ok files: ~/.config/mh/config.toml and config.d/ are valid",
		"ok aliases: none names another alias",
		"ok task repos: no active tasks")
	wantIn(t, findings, "repos", "ok repos: none registered; mh repo add <path|url> adds one")
	wantIn(t, findings, "tasks", "ok tasks: no active tasks")
}

func TestRunWritesNothing(t *testing.T) {
	origin := func() string { testutil.Env(t); return testutil.Origin(t) }()
	clone := testutil.Clone(t, origin)
	e, bin := setup(t, "[repos.app]\npath = \""+clone+"\"\n[repos.gone]\n[profiles.p.roles.builder]\nmodel = \"sonnet\"\n")
	write(t, filepath.Join(filepath.Dir(e.ConfigFile), "roles", "development", "reviewer.md"), "Mine.")
	write(t, filepath.Join(clone, "untracked"), "x")

	newTask(t, e, "new", task.File{Worktrees: []task.Worktree{{Dir: "lib", Repo: "lib"}}})
	for name, harnessName := range map[string]string{"claude": "claude-code", "agy": "agy", "pi": "pi", "fx": "fx"} {
		roles := config.RoleOverrides{"coordinator": {"harness": harnessName}}
		dir := newTask(t, e, name, task.File{Roles: roles, Worktrees: []task.Worktree{{Dir: "app", Repo: "app"}}})
		generate(t, name, dir, "0.9")
		// A coordinator that died, and one that mh has no record of.
		pid, stop := testutil.Sleeper(t)
		sessiontest.Put(t, dir, "s1", session.RoleCoordinator, pid)
		stop()
		window(t, dir)
	}
	panes(t, bin, "claude", "claude")
	write(t, filepath.Join(e.Home, ".claude", "settings.json"), `{"disableAllHooks": true}`)
	pluginDir, err := claudecode.PluginDir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := claudecode.EnsurePlugin(pluginDir, "0.9"); err != nil {
		t.Fatal(err)
	}
	installPlugin(t, e, pluginDir)

	all := filepath.Dir(e.Root) // every temp folder of the test
	before := testutil.Tree(t, all)
	findings := run()
	after := testutil.Tree(t, all)
	for p, state := range before {
		if after[p] != state {
			t.Errorf("%s changed: %.200s -> %.200s", p, state, after[p])
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			t.Errorf("%s is new", p)
		}
	}

	// Each check that could have written something had a reason to.
	for _, want := range []string{
		"warn hooks/plugin", "warn hooks/pi extension", "warn hooks/global plugin", "fail hooks/Claude Code settings", "warn hooks/task claude",
		"warn tasks/task new", "warn tasks/task claude", "warn tasks/task agy", "ok tasks/task pi", "warn tasks/task fx", "ok roles/profile p", "ok repos/repo app",
	} {
		if !slices.ContainsFunc(findings, func(f Finding) bool { return fmt.Sprintf("%s %s/%s", f.Status, f.Group, f.Name) == want }) {
			t.Errorf("no %s in %+v", want, findings)
		}
	}
}
