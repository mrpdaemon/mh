package config_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/testutil"
)

var ctx = context.Background()

// setup writes config.toml plus config.d files (names relative to the config
// folder, e.g. "config.d/repos.toml") into a fresh hermetic env. The settings
// change its default profile.
func setup(t *testing.T, files map[string]string, settings ...string) *testutil.Environment {
	t.Helper()
	e := testutil.Env(t)
	testutil.SetProfile(t, e, settings...)
	for name, content := range files {
		p := filepath.Join(filepath.Dir(e.ConfigFile), name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// setupOwn is setup for a config that names a default profile of its own, or none.
func setupOwn(t *testing.T, files map[string]string) *testutil.Environment {
	t.Helper()
	e := setup(t, files)
	testutil.NoProfile(t, e)
	return e
}

func mustLoad(t *testing.T, sets ...string) *config.Loaded {
	t.Helper()
	l, err := config.Load(ctx, config.Options{Sets: sets})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// loadWithout is mustLoad for config files that may name no default profile.
func loadWithout(t *testing.T, sets ...string) *config.Loaded {
	t.Helper()
	l, err := config.Load(ctx, config.Options{Sets: sets, AllowNoProfile: true})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func loadErr(t *testing.T, want string, sets ...string) {
	t.Helper()
	_, err := config.Load(ctx, config.Options{Sets: sets})
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error = %v, want it to contain %q", err, want)
	}
}

func hasWarning(l *config.Loaded, sub string) bool {
	return slices.ContainsFunc(l.Warnings, func(w config.Warning) bool { return strings.Contains(w.String(), sub) })
}

func TestDefaults(t *testing.T) {
	e := setupOwn(t, nil)
	l := loadWithout(t)
	c := l.Config
	if c.Paths.CodeDir != filepath.Join(e.Home, "Code") || c.Paths.TasksDir != filepath.Join(e.Home, "Code", "tasks") {
		t.Errorf("paths = %+v", c.Paths)
	}
	if c.Paths.HooksDir != filepath.Join(e.ConfigHome, "mh", "hooks") {
		t.Errorf("hooks_dir = %q", c.Paths.HooksDir)
	}
	if c.Paths.RolesDir != filepath.Join(e.ConfigHome, "mh", "roles") || l.Sources["paths.roles_dir"] != config.SourceDefault {
		t.Errorf("roles_dir = %q, from %q", c.Paths.RolesDir, l.Sources["paths.roles_dir"])
	}
	if want := (config.Roles{Builder: config.Role{Timeout: "2h"}, Explorer: config.Role{Timeout: "30m"}, Reviewer: config.Role{Timeout: "30m"}}); c.Roles != want {
		t.Errorf("roles = %+v, want only the timeouts", c.Roles)
	}
	if len(c.Models) != 0 || len(c.Profiles) != 0 {
		t.Errorf("aliases %v and profiles %v", c.Models, c.Profiles)
	}
	for _, h := range []string{"claude-code", "agy", "fake", "fx", "pi"} {
		if c.Harnesses[h] == nil {
			t.Errorf("harness %s missing", h)
		}
	}
	if agy := c.Harnesses["agy"].Headless; agy.MaxArgBytes != 100000 || agy.Argv[len(agy.Argv)-2] != "-p" {
		t.Errorf("agy = %+v", agy)
	}
	for name, want := range map[string][]string{"agy": {"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"}, "claude-code": nil, "fake": nil, "fx": nil, "pi": nil} {
		if got := c.Harnesses[name].UnsetEnv; !slices.Equal(got, want) {
			t.Errorf("%s: unset_env = %q, want %q", name, got, want)
		}
	}
	if r := c.Runner.Tmux; r.Layout != "per-project" || r.HomeSession != "home" || r.Session != "mh" || r.Split != "side-by-side" || r.Zoom || len(r.Pinned) != 0 {
		t.Errorf("runner = %+v", r)
	}
	if c.Runner.Kind != "tmux" || c.Tracker.Kind != "none" || c.Branch.StandaloneTemplate != "{task}" {
		t.Errorf("config = %+v", c)
	}
	if got := c.GitHub.Limit(); got != time.Minute {
		t.Errorf("github.max_age = %v", got)
	}
	if len(l.Warnings) != 0 {
		t.Errorf("warnings: %v", l.Warnings)
	}
	if l.ReposFile != filepath.Join(e.ConfigHome, "mh", "config.d", "repos.toml") {
		t.Errorf("repos file = %q", l.ReposFile)
	}
}

func TestLayering(t *testing.T) {
	e := setup(t, map[string]string{
		"config.toml": `
[paths]
code_dir = "/code"
[runner]
kind = "foreground"
[runner.tmux]
session = "from-config"
[identity]
display_name = "config"
github_owner = "config"
review_marker = "config"
[repos.a]
label = "A from config"
init = ["one", "two"]
`,
		"config.d/10-a.toml": `
[identity]
github_owner = "10-a"
review_marker = "10-a"
[repos.a]
init = ["replaced"]
`,
		"config.d/20-b.toml": `
[identity]
review_marker = "20-b"
[repos.a]
delivery = "pr"
`,
		"config.d/notes.txt": "not toml",
	})
	t.Setenv("MH_SET", "runner.tmux.session=env; tracker.kind=linear ;")
	l := mustLoad(t, "runner.tmux.session=flag")
	c := l.Config
	dir := filepath.Dir(e.ConfigFile)

	if c.Paths.CodeDir != "/code" || c.Paths.TasksDir != "/code/tasks" {
		t.Errorf("paths = %+v", c.Paths)
	}
	if c.Identity != (config.Identity{DisplayName: "config", GithubOwner: "10-a", ReviewMarker: "20-b"}) {
		t.Errorf("identity = %+v", c.Identity)
	}
	if c.Runner.Tmux.Session != "flag" || c.Runner.Kind != "foreground" || c.Tracker.Kind != "linear" {
		t.Errorf("runner = %+v, tracker = %+v", c.Runner, c.Tracker)
	}
	a := c.Repos["a"]
	if a.Label != "A from config" || a.Delivery != "pr" || !slices.Equal(a.Init, []string{"replaced"}) {
		t.Errorf("repo a = %+v", a)
	}
	for key, want := range map[string]string{
		"paths.code_dir":              e.ConfigFile,
		"paths.tasks_dir":             config.SourceDefault,
		"identity.github_owner":       filepath.Join(dir, "config.d", "10-a.toml"),
		"identity.review_marker":      filepath.Join(dir, "config.d", "20-b.toml"),
		"runner.tmux.session":         config.SourceFlag,
		"tracker.kind":                config.SourceEnv,
		"repos.a.init":                filepath.Join(dir, "config.d", "10-a.toml"),
		"repos.a.path":                config.SourceDefault,
		"harnesses.agy.headless.argv": config.SourceDefault,
	} {
		if got := l.Sources[key]; got != want {
			t.Errorf("source of %s = %q, want %q", key, got, want)
		}
	}
}

func TestRepoDefaults(t *testing.T) {
	setup(t, map[string]string{"config.toml": `
[paths]
code_dir = "/code"
[repos.plain]
[repos.gh]
kind = "github"
[repos.stacked]
kind = "github"
stacking = "gh-stack"
[repos.custom]
path = "~/src/custom"
kind = "github"
delivery = "merge"
scoping = false
[repos.set]
final_review = false
merge_style = "rebase"
[repos.git-pr]
delivery = "pr"
`})
	l := mustLoad(t)
	home := os.Getenv("HOME")
	for name, want := range map[string]config.Repo{
		"plain":   {Path: "/code/plain", Label: "plain", Kind: "git", Delivery: "merge", FinalReview: true, MergeStyle: "squash", Stacking: "manual", Scoping: true},
		"gh":      {Path: "/code/gh", Label: "gh", Kind: "github", Delivery: "pr", MergeStyle: "squash", Stacking: "manual", Scoping: true},
		"stacked": {Path: "/code/stacked", Label: "stacked", Kind: "github", Delivery: "pr", MergeStyle: "squash", Stacking: "gh-stack", Scoping: true},
		"custom":  {Path: filepath.Join(home, "src", "custom"), Label: "custom", Kind: "github", Delivery: "merge", FinalReview: true, MergeStyle: "squash", Stacking: "manual"},
		"set":     {Path: "/code/set", Label: "set", Kind: "git", Delivery: "merge", MergeStyle: "rebase", Stacking: "manual", Scoping: true},
		"git-pr":  {Path: "/code/git-pr", Label: "git-pr", Kind: "git", Delivery: "pr", MergeStyle: "squash", Stacking: "manual", Scoping: true},
	} {
		got := *l.Config.Repos[name]
		got.Init = nil
		if !reflectEqual(got, want) {
			t.Errorf("repo %s = %+v, want %+v", name, got, want)
		}
		if !hasWarning(l, "repo "+name+": ") {
			t.Errorf("no missing-path warning for %s: %v", name, l.Warnings)
		}
	}
}

func reflectEqual(a, b config.Repo) bool {
	return a.Path == b.Path && a.Label == b.Label && a.Kind == b.Kind && a.Delivery == b.Delivery &&
		a.FinalReview == b.FinalReview && a.MergeStyle == b.MergeStyle && a.Stacking == b.Stacking &&
		a.DefaultBranch == b.DefaultBranch && a.SlowInit == b.SlowInit && a.Scoping == b.Scoping &&
		a.BranchTemplate == b.BranchTemplate && a.Tracker == b.Tracker
}

func TestRepoPathMustBeGit(t *testing.T) {
	e := setup(t, nil)
	origin := testutil.Origin(t)
	clone := testutil.Clone(t, origin)
	plain := filepath.Join(e.Root, "plain")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	mustLoad(t, "repos.good.path="+clone)
	loadErr(t, "is not a git repository", "repos.bad.path="+plain)
}

func TestRepoCheckWithoutGit(t *testing.T) {
	e := setup(t, nil)
	clone := testutil.Clone(t, testutil.Origin(t))
	testutil.Git(t, clone, "branch", "a")
	testutil.Git(t, clone, "branch", "b")
	worktree, relative, bare := filepath.Join(e.Root, "wt"), filepath.Join(e.Root, "rel"), testutil.Clone(t, testutil.Origin(t))
	testutil.Git(t, clone, "worktree", "add", worktree, "a")
	testutil.Git(t, clone, "worktree", "add", relative, "b")
	testutil.Git(t, bare, "config", "core.bare", "true")
	elsewhere, unknown := testutil.Clone(t, testutil.Origin(t)), testutil.Clone(t, testutil.Origin(t))
	testutil.Git(t, elsewhere, "config", "core.worktree", e.Root)
	testutil.Git(t, unknown, "config", "core.repositoryFormatVersion", "99")

	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, path string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	record, err := filepath.Rel(relative, testutil.Git(t, relative, "rev-parse", "--absolute-git-dir"))
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(relative, ".git"), "gitdir: "+record+"\n")
	write(filepath.Join(clone, "sub", "file"), "")
	dirs := filepath.Join(e.Root, "dirs")
	write(filepath.Join(dirs, "plain", "file"), "")
	write(filepath.Join(dirs, "nowhere", ".git"), "gitdir: "+filepath.Join(e.Root, "gone")+"\n")
	write(filepath.Join(dirs, "garbage", ".git"), "garbage\n")
	write(filepath.Join(dirs, "no-target", ".git"), "gitdir: \n")
	write(filepath.Join(dirs, "no-target", "HEAD"), "ref: refs/heads/main\n")
	write(filepath.Join(dirs, "empty", ".git", "file"), "")

	tests := []struct {
		name, path  string
		fast, valid bool // without a git to run, and with one
	}{
		{"main checkout", clone, true, true},
		{"symlink to one", link(clone, filepath.Join(e.Root, "links", "clone")), true, true},
		{"linked worktree", worktree, true, true},
		{"relative gitdir", relative, true, true},
		{"relative gitdir behind a symlink", link(relative, filepath.Join(e.Root, "links", "deep", "er", "rel")), true, true},
		// git wouldn't take these three.
		{"core.bare", bare, true, true},
		{"core.worktree elsewhere", elsewhere, true, true},
		{"unknown repo format", unknown, true, true},
		{"subfolder", filepath.Join(clone, "sub"), false, true},
		{"plain folder", filepath.Join(dirs, "plain"), false, false},
		{"bare repo", testutil.Origin(t), false, false},
		{".git folder", filepath.Join(clone, ".git"), false, false},
		{".git file that points nowhere", filepath.Join(dirs, "nowhere"), false, false},
		{".git file with garbage", filepath.Join(dirs, "garbage"), false, false},
		{".git file without a target", filepath.Join(dirs, "no-target"), false, false},
		{".git folder without HEAD", filepath.Join(dirs, "empty"), false, false},
	}
	for _, path := range []string{bare, elsewhere, unknown} {
		if gitx.IsRepo(ctx, path) {
			t.Errorf("git takes %s", path)
		}
	}
	check := func(t *testing.T, path string, valid bool) {
		t.Helper()
		if valid {
			mustLoad(t, "repos.r.path="+path)
		} else {
			loadErr(t, path+" is not a git repository", "repos.r.path="+path)
		}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check(t, tt.path, tt.valid)
			t.Setenv("PATH", t.TempDir())
			check(t, tt.path, tt.fast)
		})
	}
}

// A check that didn't finish says nothing about the path, and leaves the other errors.
func TestRepoCheckCancelled(t *testing.T) {
	e := setup(t, nil)
	clone := testutil.Clone(t, testutil.Origin(t))
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	l, err := config.Load(cancelled, config.Options{Sets: []string{"repos.good.path=" + clone, "repos.r.path=" + e.Root, "tracker.kind=x"}})
	if l == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("config %v, error %v", l, err)
	}
	var keys []string
	for _, err := range err.(interface{ Unwrap() []error }).Unwrap() {
		if ke, ok := errors.AsType[*config.KeyError](err); ok {
			keys = append(keys, ke.Key)
		}
	}
	if want := []string{"tracker.kind", "repos.r.path"}; !slices.Equal(keys, want) {
		t.Errorf("errors about %q, want %q", keys, want)
	}
	if msg := err.Error(); strings.Contains(msg, "is not a git repository") ||
		!strings.Contains(msg, "repos.r.path (from --set): couldn't check whether "+e.Root+" is a git repository: context canceled") {
		t.Errorf("error %q", msg)
	}
}

// A change isn't made if its check didn't finish, but it isn't called invalid either.
func TestChangeCancelled(t *testing.T) {
	e := setup(t, nil)
	text := "[repos.r]\npath = \"" + e.Root + "\"\n"
	if err := os.WriteFile(e.ConfigFile, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name   string
		change func(context.Context) error
	}{
		{"set", func(ctx context.Context) error {
			_, err := config.Set(ctx, []string{"runner", "kind"}, "tmux", "")
			return err
		}},
		{"profile", func(ctx context.Context) error {
			_, err := config.EditProfile(ctx, config.ProfileEdit{Name: "quick", Create: true, Set: config.RoleOverrides{"reviewer": {"effort": "low"}}})
			return err
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.change(ctx); err == nil || config.CutShort(err) || !strings.Contains(err.Error(), "the config is invalid") {
				t.Errorf("error %v", err)
			}
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			err := tt.change(cancelled)
			if !config.CutShort(err) || strings.Contains(err.Error(), "invalid") ||
				!strings.Contains(err.Error(), "the config wasn't fully checked") || !strings.Contains(err.Error(), "nothing was changed") {
				t.Errorf("cancelled: error %v", err)
			}
			if got, err := os.ReadFile(e.ConfigFile); err != nil || string(got) != text {
				t.Errorf("config.toml: %v, %q", err, got)
			}
		})
	}
}

func TestInitAndHookConflict(t *testing.T) {
	e := setup(t, nil)
	hooks := filepath.Join(e.Root, "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "init-r"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustLoad(t, "paths.hooks_dir="+hooks, "repos.r.path=/nonexistent/r")
	mustLoad(t, "paths.hooks_dir="+hooks, `repos.other.init=["make"]`, "repos.other.path=/nonexistent/o")
	loadErr(t, "both init and the hook", "paths.hooks_dir="+hooks, `repos.r.init=["make"]`, "repos.r.path=/nonexistent/r")
}

func TestUnknownKeysWarn(t *testing.T) {
	e := setup(t, map[string]string{"config.toml": `
bogus = 1
[runner]
colour = "blue"
[repos.r]
path = "/nonexistent/r"
nope = true
[roles.coordinator]
timeout = "1h"
`})
	l := mustLoad(t, "runner.shape=round")
	for _, w := range []string{
		e.ConfigFile + ": unknown key bogus",
		e.ConfigFile + ": unknown key runner.colour",
		e.ConfigFile + ": unknown key repos.r.nope",
		e.ConfigFile + ": unknown key roles.coordinator.timeout",
		"--set: unknown key runner.shape",
	} {
		if !hasWarning(l, w) {
			t.Errorf("missing warning %q in %v", w, l.Warnings)
		}
	}
}

// renamed has each old key with a value it once took.
var renamed = []struct{ old, now, value string }{
	{"runner.layout", "runner.tmux.layout", `"single"`},
	{"runner.home_session", "runner.tmux.home_session", `"old"`},
	{"runner.session", "runner.tmux.session", `"old"`},
	{"runner.split", "runner.tmux.split", `"stacked"`},
	{"runner.pinned", "runner.tmux.pinned", `[{name = "a", dir = "/"}, {name = "b", dir = "/"}]`},
	{"runner.tmux_socket", "runner.tmux.socket", `"mh-test-old"`},
}

func TestRenamedKeysWarn(t *testing.T) {
	setup(t, nil)
	defaults := mustLoad(t).Config
	for _, tt := range renamed {
		check := func(source string, sets ...string) {
			t.Helper()
			l := mustLoad(t, sets...)
			want := []config.Warning{{Key: tt.old, Text: source + ": " + tt.old + " is now " + tt.now + "; the old name has no effect", Renamed: true}}
			if !slices.Equal(l.Warnings, want) {
				t.Errorf("warnings = %+v\nwant %+v", l.Warnings, want)
			}
			if !reflect.DeepEqual(l.Config.Runner, defaults.Runner) {
				t.Errorf("%s in %s has an effect: %+v", tt.old, source, l.Config.Runner)
			}
		}
		t.Run(tt.old, func(t *testing.T) {
			e := setup(t, map[string]string{"config.toml": tt.old + " = " + tt.value + "\n"})
			check(e.ConfigFile)
			setup(t, nil)
			check("--set", tt.old+"="+tt.value)
			t.Setenv("MH_SET", tt.old+"="+tt.value)
			check("MH_SET")
		})
	}
}

func TestRenamedKeysWarnOncePerSource(t *testing.T) {
	const pinned = "[[runner.pinned]]\nname = \"a\"\ndir = \"/\"\n[[runner.pinned]]\nname = \"b\"\ndir = \"/\"\npanes = [\"\"]\n"
	e := setup(t, map[string]string{"config.toml": pinned, "config.d/more.toml": pinned})
	l := mustLoad(t, "runner.pinned.name=c", "runner.splitt=stacked")
	const text = ": runner.pinned is now runner.tmux.pinned; the old name has no effect"
	want := []config.Warning{
		{Key: "runner.pinned", Text: e.ConfigFile + text, Renamed: true},
		{Key: "runner.pinned", Text: filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "more.toml") + text, Renamed: true},
		{Key: "runner.pinned", Text: "--set" + text, Renamed: true},
		{Key: "runner.splitt", Text: "--set: unknown key runner.splitt"},
	}
	if !slices.Equal(l.Warnings, want) {
		t.Errorf("warnings = %+v\nwant %+v", l.Warnings, want)
	}
}

func TestParseErrorsNameTheFile(t *testing.T) {
	e := setup(t, map[string]string{"config.d/bad.toml": "[runner]\nkind = 3\n"})
	loadErr(t, filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "bad.toml"))
	setup(t, map[string]string{"config.toml": "[runner\n"})
	loadErr(t, "config.toml")
	setup(t, map[string]string{"config.toml": "[runner.tmux]\nzoom = \"true\"\n"})
	loadErr(t, "runner.tmux.zoom")
}

func TestMHConfig(t *testing.T) {
	e := setup(t, nil)
	alt := filepath.Join(e.Root, "alt")
	if err := os.MkdirAll(filepath.Join(alt, "config.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(alt, "mh.toml"), []byte("roles.profile = \"a\"\nprofiles.a.roles.coordinator.harness = \"agy\"\n[runner.tmux]\nsession = \"alt\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(alt, "config.d", "x.toml"), []byte("[tracker]\nkind = \"linear\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MH_CONFIG", filepath.Join(alt, "mh.toml"))
	l := mustLoad(t)
	if l.Config.Runner.Tmux.Session != "alt" || l.Config.Tracker.Kind != "linear" {
		t.Errorf("runner = %+v, tracker = %+v", l.Config.Runner, l.Config.Tracker)
	}
	if l.ReposFile != filepath.Join(alt, "config.d", "repos.toml") || l.Config.Paths.HooksDir != filepath.Join(alt, "hooks") {
		t.Errorf("repos file %q, hooks %q", l.ReposFile, l.Config.Paths.HooksDir)
	}
	if l.Config.Paths.RolesDir != filepath.Join(alt, "roles") {
		t.Errorf("roles %q", l.Config.Paths.RolesDir)
	}

	t.Setenv("MH_CONFIG", filepath.Join(alt, "missing.toml"))
	loadErr(t, "MH_CONFIG")

	// Without MH_CONFIG a missing config.toml is fine.
	testutil.Unsetenv(t, "MH_CONFIG")
	if err := os.Remove(e.ConfigFile); err != nil {
		t.Fatal(err)
	}
	mustLoad(t)
}

func TestReplace(t *testing.T) {
	e := setup(t, map[string]string{
		"config.toml":       "[runner.tmux]\nsession = \"disk\"\n",
		"config.d/b.toml":   "[runner.tmux]\nhome_session = \"b\"\n",
		"config.d/bad.toml": "[runner\n",
	})
	dropin := func(name string) string { return filepath.Join(filepath.Dir(e.ConfigFile), "config.d", name) }
	load := func(replace map[string]string) (*config.Loaded, error) {
		return config.Load(ctx, config.Options{Replace: replace})
	}

	l, err := load(map[string]string{
		e.ConfigFile:       "[runner.tmux]\nsession = \"new\"\nhome_session = \"new\"\n",
		dropin("a.toml"):   "[runner.tmux]\nhome_session = \"a\"\nlayout = \"single\"\n",
		dropin("bad.toml"): "",
	})
	if err != nil {
		t.Fatal(err)
	}
	if r := l.Config.Runner.Tmux; r.Session != "new" || r.HomeSession != "b" || r.Layout != "single" {
		t.Errorf("runner = %+v", r)
	}
	if got := l.Sources["runner.tmux.layout"]; got != dropin("a.toml") {
		t.Errorf("source of a new file's key = %q", got)
	}
	if exists(dropin("a.toml")) {
		t.Error("the new file was written")
	}

	if _, err := load(map[string]string{dropin("bad.toml"): "[runner]\nkind = 3\n"}); err == nil || !strings.Contains(err.Error(), dropin("bad.toml")) {
		t.Errorf("invalid replacement: %v", err)
	}
	for _, p := range []string{dropin("a.txt"), filepath.Join(filepath.Dir(e.ConfigFile), "other.toml")} {
		if _, err := load(map[string]string{dropin("bad.toml"): "", p: ""}); err == nil || !strings.Contains(err.Error(), "isn't a config file") {
			t.Errorf("%s: %v", p, err)
		}
	}

	// config.toml itself may be new too.
	if err := os.Remove(e.ConfigFile); err != nil {
		t.Fatal(err)
	}
	testutil.Unsetenv(t, "MH_CONFIG")
	l, err = load(map[string]string{e.ConfigFile: "[runner.tmux]\nsession = \"new\"\nhome_session = \"new\"\n", dropin("bad.toml"): ""})
	if err != nil || l.Config.Runner.Tmux.Session != "new" || l.Config.Runner.Tmux.HomeSession != "b" {
		t.Errorf("new config.toml: %v", err)
	}
}

func TestFilesOnly(t *testing.T) {
	setup(t, map[string]string{"config.toml": "[runner]\nkind = \"screen\"\n"})
	t.Setenv("MH_SET", "runner.kind=tmux")
	mustLoad(t)
	if _, err := config.Load(ctx, config.Options{FilesOnly: true}); err == nil || !strings.Contains(err.Error(), "runner.kind") {
		t.Errorf("MH_SET hid the files' error: %v", err)
	}

	setup(t, nil)
	t.Setenv("MH_SET", "not a pair")
	loadErr(t, "want key=value")
	l, err := config.Load(ctx, config.Options{FilesOnly: true, Sets: []string{"runner.kind=screen"}})
	if err != nil || l.Config.Runner.Kind != "tmux" {
		t.Errorf("bad overrides: %v", err)
	}
}

func TestFilesAndAllowMissing(t *testing.T) {
	e := setup(t, map[string]string{"config.toml": "[broken"})
	repos := filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "repos.toml")
	if c, r, err := config.Files(); err != nil || c != e.ConfigFile || r != repos {
		t.Errorf("Files() = %q, %q, %v", c, r, err)
	}

	missing := filepath.Join(e.Root, "new", "mh.toml")
	t.Setenv("MH_CONFIG", missing)
	if _, _, err := config.Files(); err == nil {
		t.Error("Files() accepted a missing MH_CONFIG")
	}
	l, err := config.Load(ctx, config.Options{AllowMissing: true, AllowNoProfile: true})
	if err != nil || l.ConfigFile != missing {
		t.Errorf("AllowMissing: %v", err)
	}
	l, err = config.Load(ctx, config.Options{AllowMissing: true, AllowNoProfile: true, Replace: map[string]string{missing: "[runner.tmux]\nsession = \"new\"\n"}})
	if err != nil || l.Config.Runner.Tmux.Session != "new" {
		t.Errorf("AllowMissing with Replace: %v", err)
	}
}

func TestValues(t *testing.T) {
	e := setup(t, map[string]string{"config.toml": "[repos.\"my.repo\"]\npath = \"/nonexistent/r\"\n"})
	l := mustLoad(t, "runner.tmux.session=flag")
	var keys []string
	byKey := map[string]config.Value{}
	for _, v := range l.Values() {
		keys = append(keys, v.Key())
		byKey[v.Key()] = v
	}
	if keys[0] != "paths.code_dir" || slices.Index(keys, "roles.coordinator.model") > slices.Index(keys, "tracker.kind") {
		t.Errorf("not in schema order: %v", keys)
	}
	for key, want := range map[string][2]string{
		"runner.tmux.session":       {`"flag"`, config.SourceFlag},
		`repos."my.repo".path`:      {`"/nonexistent/r"`, e.ConfigFile},
		`repos."my.repo".slow_init`: {"false", config.SourceDefault},
	} {
		if v, ok := byKey[key]; !ok || v.TOML() != want[0] || v.Source != want[1] {
			t.Errorf("%s = %+v, want %v", key, v, want)
		}
	}
	if _, ok := byKey["roles.builder.harness"]; ok {
		t.Error("an unset key is listed")
	}
}

func TestTaskSession(t *testing.T) {
	r := config.TmuxRunner{Layout: config.LayoutPerProject, HomeSession: "home", Session: "mh"}
	if a, b := r.TaskSession(""), r.TaskSession("proj"); a != "home" || b != "proj" {
		t.Errorf("per-project: %q, %q", a, b)
	}
	r.Layout = config.LayoutSingle
	if a, b := r.TaskSession(""), r.TaskSession("proj"); a != "mh" || b != "mh" {
		t.Errorf("single: %q, %q", a, b)
	}
}

func TestPinned(t *testing.T) {
	const second = "[[runner.tmux.pinned]]\nname = \"b\"\ndir = \"{code_dir}/b\"\nsession = \"other\"\npanes = [\"make watch\"]\nshape = 1\n"
	e := setup(t, map[string]string{
		"config.toml":          "[paths]\ncode_dir = \"/nonexistent\"\n[[runner.tmux.pinned]]\nname = \"replaced\"\ndir = \"/\"\n",
		"config.d/pinned.toml": "[[runner.tmux.pinned]]\nname = \"a\"\ndir = \"~\"\n" + second,
	})
	l := mustLoad(t)
	want := []config.Pinned{
		{Name: "a", Dir: e.Home, Session: "home", Panes: []string{"", ""}},
		{Name: "b", Dir: "/nonexistent/b", Session: "other", Panes: []string{"make watch"}},
	}
	if !reflect.DeepEqual(l.Config.Runner.Tmux.Pinned, want) {
		t.Errorf("pinned = %+v, want %+v", l.Config.Runner.Tmux.Pinned, want)
	}
	file := filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "pinned.toml")
	if got := l.Sources["runner.tmux.pinned"]; got != file {
		t.Errorf("source = %q, want %q", got, file)
	}
	for _, w := range []string{"runner.tmux.pinned[1].dir: /nonexistent/b does not exist", file + ": unknown key runner.tmux.pinned.shape"} {
		if !hasWarning(l, w) {
			t.Errorf("missing warning %q in %v", w, l.Warnings)
		}
	}
	if hasWarning(l, "runner.tmux.pinned[0]") {
		t.Errorf("warnings: %v", l.Warnings)
	}

	l = mustLoad(t, "runner.tmux.layout=single", `runner.tmux.pinned=[{name = "s", dir = "/", panes = [], shape = 1}, {name = "s", dir = "/", session = "x"}]`)
	want = []config.Pinned{
		{Name: "s", Dir: "/", Session: "mh", Panes: []string{"", ""}},
		{Name: "s", Dir: "/", Session: "x", Panes: []string{"", ""}},
	}
	if !reflect.DeepEqual(l.Config.Runner.Tmux.Pinned, want) || !hasWarning(l, "--set: unknown key runner.tmux.pinned.shape") {
		t.Errorf("--set: pinned = %+v, warnings %v", l.Config.Runner.Tmux.Pinned, l.Warnings)
	}

	for _, kind := range []string{"terminal", "foreground"} {
		l = mustLoad(t, "runner.kind="+kind, "runner.tmux.home_session=", "runner.tmux.session=", "runner.tmux.pinned=[]")
		if r := l.Config.Runner; r.Kind != kind || !r.InTerminal() {
			t.Errorf("%s: kind %q, in the terminal %v", kind, r.Kind, r.InTerminal())
		}
	}
	if mustLoad(t).Config.Runner.InTerminal() {
		t.Error("tmux runs in the terminal")
	}
	mustLoad(t, "runner.tmux.layout=per-project", "runner.tmux.session=")
	mustLoad(t, "runner.tmux.layout=single", "runner.tmux.home_session=")
}

func TestShowPinned(t *testing.T) {
	e := setup(t, map[string]string{"config.toml": "[[runner.tmux.pinned]]\nname = \"a\"\ndir = \"/\"\npanes = [\"echo \\\"hi\\\"\", \"\"]\n[[runner.tmux.pinned]]\nname = \"b\"\ndir = \"/\"\n"})
	show := func(l *config.Loaded) string {
		t.Helper()
		var b bytes.Buffer
		if err := l.WriteTOML(&b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	l := mustLoad(t)
	out := show(l)
	const value = `[{name = "a", dir = "/", session = "home", panes = ["echo \"hi\"", ""]}, {name = "b", dir = "/", session = "home", panes = ["", ""]}]`
	if want := "pinned = " + value + "  # " + e.ConfigFile + "\n"; !strings.Contains(out, want) {
		t.Errorf("TOML output lacks %q:\n%s", want, out)
	}
	var parsed config.Config
	if err := tomlDecode(out, &parsed); err != nil || !reflect.DeepEqual(parsed.Runner, l.Config.Runner) {
		t.Errorf("round trip: %v, %+v", err, parsed.Runner)
	}
	if got := mustLoad(t, "runner.tmux.pinned="+value).Config.Runner.Tmux.Pinned; !reflect.DeepEqual(got, l.Config.Runner.Tmux.Pinned) {
		t.Errorf("--set with the printed value: %+v", got)
	}

	var b bytes.Buffer
	if err := l.WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	var j struct {
		Config struct {
			Runner struct {
				Tmux struct {
					Pinned []map[string]any `json:"pinned"`
				} `json:"tmux"`
			} `json:"runner"`
		} `json:"config"`
		Sources map[string]string `json:"sources"`
	}
	if err := json.Unmarshal(b.Bytes(), &j); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"name": "b", "dir": "/", "session": "home", "panes": []any{"", ""}}
	if p := j.Config.Runner.Tmux.Pinned; len(p) != 2 || !reflect.DeepEqual(p[1], want) || j.Sources["runner.tmux.pinned"] != e.ConfigFile {
		t.Errorf("json = %s", b.String())
	}

	if out := show(mustLoad(t, "runner.tmux.pinned=[]")); !strings.Contains(out, "pinned = []  # --set\n") {
		t.Errorf("empty list:\n%s", out)
	}
}

func TestSetTyping(t *testing.T) {
	setup(t, nil)
	l := mustLoad(t,
		"identity.display_name=123",
		"identity.github_owner=a=b",
		`repos.r.init=["make", "make test"]`,
		"repos.r.slow_init=true",
		"runner.tmux.zoom=true",
		"repos.r.path=/nonexistent/r",
		`repos."my.repo".path=/nonexistent/m`,
		"harnesses.agy.headless.max_arg_bytes=5",
		"models.fast=claude-haiku-5-5",
		"roles.explorer.model=fast",
	)
	c := l.Config
	if c.Identity.DisplayName != "123" || c.Identity.GithubOwner != "a=b" {
		t.Errorf("identity = %+v", c.Identity)
	}
	t.Setenv("MH_SET", "models.strongest = sonnet ; identity.display_name =  Me ")
	if l := mustLoad(t); l.Models.Builder != "sonnet" || l.Config.Identity.DisplayName != "Me" {
		t.Errorf("spaces around MH_SET values kept: %+v, %q", l.Models, l.Config.Identity.DisplayName)
	}
	testutil.Unsetenv(t, "MH_SET")
	if r := c.Repos["r"]; !r.SlowInit || !slices.Equal(r.Init, []string{"make", "make test"}) {
		t.Errorf("repo r = %+v", r)
	}
	if c.Repos["my.repo"] == nil || l.Sources[`repos."my.repo".path`] != config.SourceFlag {
		t.Errorf("quoted repo name: %v", l.Sources)
	}
	if c.Harnesses["agy"].Headless.MaxArgBytes != 5 {
		t.Errorf("max_arg_bytes = %d", c.Harnesses["agy"].Headless.MaxArgBytes)
	}
	if !c.Runner.Tmux.Zoom {
		t.Error("runner.tmux.zoom = false")
	}
	if l.Models.Explorer != "haiku" || l.Models.Builder != "opus" {
		t.Errorf("models = %+v", l.Models)
	}

	for _, c := range []struct{ set, want string }{
		{"repos.r.slow_init=yes", "not a valid boolean"},
		{"runner.tmux.zoom=yes", "not a valid boolean"},
		{"repos.r.init=make", "not a valid array of strings"},
		{"repos.r.init=[1]", "not a valid array of strings"},
		{"harnesses.agy.headless.max_arg_bytes=lots", "not a valid integer"},
		{`runner.tmux.pinned=["x"]`, "not a valid array of tables"},
		{`runner.tmux.pinned=[{name = 1}]`, "not a valid array of tables"},
		{`runner.tmux.pinned={name = "x"}`, "not a valid array of tables"},
		{"runner.tmux.pinned.name=x", "runner.tmux.pinned is not a table"},
		{"runner=x", "is a table"},
		{"repos.r=x", "is a table"},
		{"runner..kind=x", "invalid key"},
		{"=x", "invalid key"},
		{"paths.code_dir.x=1", "paths.code_dir is not a table"},
		{"novalue", "want key=value"},
	} {
		loadErr(t, c.want, c.set)
	}

	// Unknown keys try TOML, then fall back to a string, with a warning.
	l = mustLoad(t, "extra.n=3", "extra.s=hello world")
	if !hasWarning(l, "unknown key extra.n") {
		t.Errorf("warnings: %v", l.Warnings)
	}

	t.Setenv("MH_SET", "runner.kind")
	loadErr(t, "MH_SET")
}

func TestClaudeFamily(t *testing.T) {
	for in, want := range map[string]string{
		"opus": "opus", "sonnet": "sonnet", "haiku": "haiku", "fable": "fable",
		"claude-opus-5-5": "opus", "claude-sonnet-5-5": "sonnet", "claude-haiku-4-5-20251001": "haiku",
		"claude-fable-5-2": "fable",
		"claude-opus":      "", "claude-opus-": "", "claude-3-5-sonnet": "", "gemini-3-pro": "",
		"Opus": "", "": "", "claude-mystery-1": "",
	} {
		got, ok := config.ClaudeFamily(in)
		if got != want || ok != (want != "") {
			t.Errorf("ClaudeFamily(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
}

func TestValidation(t *testing.T) {
	setup(t, nil)
	mustLoad(t, "roles.builder.model=claude-sonnet-5-5", "models.strongest=claude-opus-5-5")
	mustLoad(t, "roles.reviewer.harness=claude-code")
	mustLoad(t, "roles.coordinator.harness=pi", "roles.coordinator.model=", `harnesses.pi.launch_args=["--verbose"]`)
	mustLoad(t, "runner.tmux.split=stacked")
	// Braces around anything but a lowercase name are literal in argv, so inline JSON works.
	mustLoad(t, `harnesses.agy.headless.argv=["agy", "--settings", '{"permissions":{"deny":["write_file(*)"]}}', "@ro", "-p", "{prompt}"]`,
		`harnesses.agy.headless.groups.ro=["--settings", '{"x":{"y":1}}', "{model}"]`)
	for _, c := range []struct {
		sets []string
		want string
	}{
		{[]string{"models.strongest=gemini-3-pro"}, `roles.builder: can't be a subagent, since its model "gemini-3-pro" isn't a Claude model`},
		{[]string{"roles.explorer.model=gpt-9"}, `roles.explorer: can't be a subagent, since its model "gpt-9" isn't a Claude model`},
		{[]string{"roles.coordinator.harness=fake"}, `"fake" can't run the coordinator; interactive harnesses: agy, claude-code, fx, pi`},
		{[]string{"roles.reviewer.harness=nope"}, `no harness named "nope"`},
		{[]string{"roles.reviewer.timeout=soon"}, "roles.reviewer.timeout"},
		{[]string{"roles.reviewer.timeout=-1m"}, "roles.reviewer.timeout"},
		{[]string{"down.wait=soon"}, `down.wait (from --set): "soon" is not a duration such as 10m, or 0`},
		{[]string{"down.wait=-1m"}, "down.wait"},
		{[]string{"github.max_age=soon"}, `github.max_age (from --set): "soon" is not a duration such as 1m, or 0`},
		{[]string{"github.max_age=-1m"}, "github.max_age"},
		{[]string{"tracker.kind=jira"}, `"jira" must be one of none, linear, github`},
		{[]string{"tracker.id_pattern=[A-"}, "invalid regular expression"},
		{[]string{"tracker.url_template=https://x/{issue}"}, "unknown variable {issue}"},
		{[]string{"tracker.url_template=https://x/issues"}, "must contain {id}"},
		{[]string{"runner.kind=screen"}, "runner.kind"},
		{[]string{"runner.tmux.layout=single", "runner.tmux.session="}, "runner.tmux.session (from --set): must not be empty"},
		{[]string{"runner.tmux.layout=grid"}, `runner.tmux.layout (from --set): "grid" must be one of per-project, single`},
		{[]string{"runner.tmux.split=vertical"}, `runner.tmux.split (from --set): "vertical" must be one of side-by-side, stacked`},
		{[]string{"runner.tmux.split="}, `runner.tmux.split (from --set): "" must be one of side-by-side, stacked`},
		{[]string{"runner.tmux.home_session="}, "runner.tmux.home_session (from --set): must not be empty"},
		{[]string{"runner.tmux.home_session=a.b"}, `runner.tmux.home_session (from --set): "a.b" must not contain ':' or '.'`},
		{[]string{"runner.tmux.session=a:b"}, `runner.tmux.session (from --set): "a:b" must not contain`},
		{[]string{`runner.tmux.pinned=[{name="a", dir="/"}, {name="b"}]`}, "runner.tmux.pinned[1].dir (from --set): must not be empty"},
		{[]string{`runner.tmux.pinned=[{dir="/"}]`}, "runner.tmux.pinned[0].name (from --set): must not be empty"},
		{[]string{`runner.tmux.pinned=[{name="a", dir="src"}]`}, "runner.tmux.pinned[0].dir (from --set): \"src\" must be an absolute path"},
		{[]string{`runner.tmux.pinned=[{name="a", dir="{home}"}]`}, "unknown variable {home}"},
		{[]string{`runner.tmux.pinned=[{name="a", dir="/", session="x.y"}]`}, `runner.tmux.pinned[0].session (from --set): "x.y" must not contain`},
		{[]string{`runner.tmux.pinned=[{name="a", dir="/"}, {name="a", dir="/", session="home"}]`},
			`runner.tmux.pinned[1].name (from --set): runner.tmux.pinned[0] is also named "a" in session "home"`},
		{[]string{"branch.standalone_template={project}/{task}"}, "unknown variable {project}"},
		{[]string{"branch.standalone_template="}, "must not be empty"},
		{[]string{"branch.template={proj}/{task}"}, "unknown variable {proj}"},
		{[]string{"branch.template={task"}, "unbalanced brace"},
		{[]string{"paths.code_dir={code_dir}/x"}, "none are allowed here"},
		{[]string{"paths.tasks_dir=relative/tasks"}, "must be an absolute path"},
		{[]string{"paths.tasks_dir={home}/tasks"}, "unknown variable {home}"},
		{[]string{"repos.r.kind=svn", "repos.r.path=/nonexistent/r"}, `repos.r.kind (from --set): "svn" must be one of git, github`},
		{[]string{"repos.r.delivery=email", "repos.r.path=/nonexistent/r"}, "repos.r.delivery"},
		{[]string{"repos.r.merge_style=merge", "repos.r.path=/nonexistent/r"}, `repos.r.merge_style (from --set): "merge" must be one of squash, rebase`},
		{[]string{"repos.r.stacking=graphite", "repos.r.kind=github", "repos.r.path=/nonexistent/r"}, `repos.r.stacking (from --set): "graphite" must be one of manual, gh-stack`},
		{[]string{"repos.r.stacking=gh-stack", "repos.r.delivery=pr", "repos.r.path=/nonexistent/r"}, `repos.r.stacking (from --set): "gh-stack" needs kind = "github"`},
		{[]string{"repos.r.branch_template={project}/{task}", "repos.r.path=/nonexistent/r"}, "repos.r.branch_template"},
		{[]string{"repos.-bad.path=/nonexistent/r"}, "invalid repo name"},
		{[]string{"harnesses.claude-code.headless.argv=[]"}, "harnesses.claude-code.headless.argv (from --set): must not be empty"},
		{[]string{"harnesses.x.kind=other"}, `harnesses.x.kind (from --set): "other" must be "headless"`},
		{[]string{"harnesses.x.kind=headless"}, "harnesses.x.headless.argv"},
		{[]string{"harnesses.x.launch_args=[]"}, "harnesses.x (from default): needs a headless table (harnesses.x.headless)"},
		{[]string{"harnesses.x.headless.prompt_via=arg"}, "harnesses.x.headless.argv"},
		{[]string{"harnesses.claude-code.headless.prompt_via=arg"}, `harnesses.claude-code.headless.argv (from default): prompt_via "arg" needs {prompt} in argv`},
		{[]string{"harnesses.fake.launch_args=[\"x\"]"}, "harnesses.fake.launch_args (from --set): only applies to interactive harnesses (agy, claude-code, fx, pi)"},
		{[]string{`harnesses.agy.unset_env=["A=B"]`}, `harnesses.agy.unset_env (from --set): "A=B" is not a variable name`},
		{[]string{`harnesses.agy.unset_env=["OK", ""]`}, `harnesses.agy.unset_env (from --set): "" is not a variable name`},
		{[]string{`harnesses.claude-code.unset_env=["MH_ROLE"]`}, "harnesses.claude-code.unset_env (from --set): MH_ROLE can't be removed"},
		{[]string{`harnesses.x.unset_env=["1A"]`}, `harnesses.x.unset_env (from --set): "1A" is not a variable name`},
		{[]string{"harnesses.agy.headless.prompt_via=pipe"}, "prompt_via"},
		{[]string{"harnesses.fake.headless.prompt_via=file"}, "needs {prompt_file} in argv"},
		{[]string{`harnesses.agy.headless.argv=["agy", "@nope", "{prompt}"]`}, "group @nope is not defined"},
		{[]string{`harnesses.agy.headless.argv=["agy", "{bogus}", "{prompt}"]`}, "unknown variable {bogus}"},
		{[]string{`harnesses.agy.headless.argv=["agy", "{Model}", "{prompt}"]`}, "unknown variable {Model}"},
		{[]string{`harnesses.agy.headless.argv=["agy", "{ model }", "{prompt}"]`}, "unknown variable { model }"},
		{[]string{`harnesses.agy.headless.argv=["agy", "{_model}", "{prompt}"]`}, "unknown variable {_model}"},
		{[]string{`harnesses.agy.headless.groups.model=["--model", "{bogus}"]`}, "harnesses.agy.headless.groups.model (from --set): unknown variable {bogus}"},
		{[]string{`harnesses.agy.headless.groups.model=['{"a":"{bogus}"}']`}, "unknown variable {bogus}"},
		{[]string{`harnesses.agy.headless.groups.access=["-x"]`}, "harnesses.agy.headless.groups.access (from --set): the name is reserved: @access stands for harnesses.agy.headless.access"},
		{[]string{`harnesses.x.headless.groups.read_only=["-x"]`, `harnesses.x.headless.argv=["x"]`}, "harnesses.x.headless.groups.read_only (from --set): the name is reserved"},
		{[]string{`harnesses.x.headless.argv=["x", "@access"]`}, "harnesses.x.headless.argv (from --set): @access needs harnesses.x.headless.access.auto or harnesses.x.headless.access.full"},
		{[]string{`harnesses.x.headless.argv=["x", "@read_only"]`}, "harnesses.x.headless.argv (from --set): @read_only needs harnesses.x.headless.read_only"},
		{[]string{`harnesses.agy.headless.access.auto=["{bogus}"]`}, "harnesses.agy.headless.access.auto (from --set): unknown variable {bogus}"},
		{[]string{`harnesses.agy.headless.access.full=["{bogus}"]`}, "harnesses.agy.headless.access.full (from --set): unknown variable {bogus}"},
		{[]string{`harnesses.agy.headless.read_only=["{bogus}"]`}, "harnesses.agy.headless.read_only (from --set): unknown variable {bogus}"},
		{[]string{"harnesses.agy.headless.output.format=xml"}, "output.format"},
		{[]string{"harnesses.agy.models.format=xml"}, `harnesses.agy.models.format (from --set): "xml" must be one of lines, json, table`},
		{[]string{"harnesses.agy.models.format=json"}, "harnesses.agy.models.items (from default): must not be empty for json output"},
		{[]string{"harnesses.agy.models.format=table"}, "harnesses.agy.models.columns (from default): must not be empty for table output"},
		{[]string{`harnesses.agy.models.argv=["agy", "{model}"]`}, "harnesses.agy.models.argv (from --set): unknown variable {model}; none are allowed here"},
		{[]string{"harnesses.agy.models.argv=[]"}, "harnesses.agy.models.argv (from --set): must not be empty without harnesses.agy.models.list"},
		{[]string{"harnesses.agy.models.argv=[]", `harnesses.agy.models.list=["a", " "]`}, "harnesses.agy.models.list (from --set): must not have an empty entry"},
		{[]string{`harnesses.agy.models.list=[""]`}, "harnesses.agy.models.list (from --set): must not have an empty entry"},
		{[]string{`harnesses.claude-code.models.argv=["claude-models"]`}, `harnesses.claude-code.models.format (from default): "" must be one of lines, json, table`},
		{[]string{"harnesses.agy.headless.session=random"}, `harnesses.agy.headless.session (from --set): "random" must be one of given`},
		{[]string{"harnesses.agy.headless.session=given"}, `harnesses.agy.headless.session (from --set): "given" can't be combined with harnesses.agy.headless.output.session`},
		{[]string{"harnesses.x.headless.session=given", `harnesses.x.headless.argv=["x", "@model"]`, `harnesses.x.headless.groups.resume=["{session}"]`},
			`harnesses.x.headless.argv (from --set): session "given" needs {session} in argv, or in a group that argv names`},
		{[]string{"harnesses.agy.headless.output.response=[]"}, "must not be empty for json output"},
		{[]string{"harnesses.agy.headless.output.limit.match=("}, "harnesses.agy.headless.output.limit.match (from --set): invalid regular expression: "},
		{[]string{"harnesses.agy.headless.output.limit.reset_in=("}, "harnesses.agy.headless.output.limit.reset_in (from --set): invalid regular expression: "},
		{[]string{"harnesses.agy.headless.output.limit.reset_in=in (?:.*)"}, "harnesses.agy.headless.output.limit.reset_in (from --set): needs a group"},
		{[]string{"harnesses.fake.headless.output.limit.reset_in=in (.*)"},
			"harnesses.fake.headless.output.limit.reset_in (from --set): needs harnesses.fake.headless.output.limit.match"},
		{[]string{"harnesses.fake.headless.output.limit.match=quota"},
			"harnesses.fake.headless.output.limit.match (from --set): needs harnesses.fake.headless.output.error for json output"},
	} {
		_, err := config.Load(ctx, config.Options{Sets: c.sets})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: error = %v, want %q", c.sets, err, c.want)
		}
	}

	// All errors are reported together, and the config still comes back.
	l, err := config.Load(ctx, config.Options{Sets: []string{"tracker.kind=x", "runner.kind=y"}})
	if l == nil || err == nil || !strings.Contains(err.Error(), "tracker.kind") || !strings.Contains(err.Error(), "runner.kind") {
		t.Errorf("l = %v, err = %v", l != nil, err)
	}
}

func TestGivenSession(t *testing.T) {
	const adapter = "[harnesses.x.headless]\nprompt_via = 'stdin'\nsession = 'given'\noutput.format = 'text'\n"
	for _, argv := range []string{"argv = ['x', '--id={session}']\n", "argv = ['x', '@id']\ngroups.id = ['--id', '{session}']\n"} {
		setup(t, map[string]string{"config.toml": adapter + argv})
		if got := mustLoad(t).Config.Harnesses["x"].Headless.Session; got != config.SessionGiven {
			t.Errorf("%s: session = %q", argv, got)
		}
	}
}

// A pi adapter of the user's own, from before the built-in one, works again with session = "".
func TestOwnPiAdapter(t *testing.T) {
	const own = "[harnesses.pi.headless]\nargv = ['pi', '--mode', 'json', '@resume']\nprompt_via = 'stdin'\ngroups.resume = ['--session', '{session}']\n" +
		"output = {format = 'json', response = ['text'], session = 'id'}\n"
	setup(t, map[string]string{"config.toml": own})
	loadErr(t, "output.session", "roles.reviewer.harness=pi")
	setup(t, map[string]string{"config.toml": own + "session = ''\n"})
	if h := mustLoad(t, "roles.reviewer.harness=pi").Config.Harnesses["pi"].Headless; h.Session != "" || h.Output.Session != "id" || h.Argv[1] != "--mode" {
		t.Errorf("adapter %+v", h)
	}
}

func TestHeadlessLimit(t *testing.T) {
	setup(t, nil)
	for _, sets := range [][]string{
		{"harnesses.agy.headless.output.limit.reset_in="},
		{"harnesses.agy.headless.output.limit.match=", "harnesses.agy.headless.output.limit.reset_in="},
		{"harnesses.fake.headless.output.error=[\"error\"]", "harnesses.fake.headless.output.limit.match=quota"},
		{"harnesses.fake.headless.output.format=text", "harnesses.fake.headless.output.limit.match=quota"},
	} {
		mustLoad(t, sets...)
	}
	if l := mustLoad(t).Config.Harnesses["claude-code"].Headless.Output.Limit; l != (config.Limit{}) {
		t.Errorf("claude-code has a limit: %+v", l)
	}
}

func TestHeadlessCapability(t *testing.T) {
	const adapter = `[harnesses.%s.headless]
argv = ["agent", "-p", "{prompt}"]
prompt_via = "arg"
[harnesses.%[1]s.headless.output]
format = "text"
`
	for _, c := range []struct{ name, kind string }{
		{"claude-code", ""}, {"claude-code", "headless"}, {"custom", ""}, {"custom", "headless"},
	} {
		text := fmt.Sprintf(adapter, c.name)
		if c.kind != "" {
			text = fmt.Sprintf("[harnesses.%s]\nkind = %q\n", c.name, c.kind) + text
		}
		setup(t, map[string]string{"config.toml": text})
		l := mustLoad(t, "roles.reviewer.harness="+c.name)
		if !l.Config.Harnesses[c.name].IsHeadless() {
			t.Errorf("%s with kind %q isn't headless", c.name, c.kind)
		}
	}
	setup(t, nil)
	l := mustLoad(t)
	for _, name := range []string{"claude-code", "agy", "fake", "fx", "pi"} {
		if !l.Config.Harnesses[name].IsHeadless() {
			t.Errorf("built-in %s isn't headless", name)
		}
	}
	if (&config.Harness{}).IsHeadless() || l.Config.Harnesses["nope"].IsHeadless() {
		t.Error("a harness without a headless table is headless")
	}
}

func TestOutputError(t *testing.T) {
	const adapter = `[harnesses.custom.headless]
argv = ["agent", "{prompt}"]
prompt_via = "arg"
[harnesses.custom.headless.output]
format = "json"
response = ["response"]
`
	for _, tc := range []struct {
		name  string
		files map[string]string
		sets  []string
		want  []string
	}{
		{"unset", map[string]string{"config.toml": adapter}, nil, nil},
		{"config.toml", map[string]string{"config.toml": adapter + "error = [\"error.message\", \"error\"]\n"}, nil, []string{"error.message", "error"}},
		{"config.d", map[string]string{
			"config.toml":      adapter + "error = [\"error\"]\n",
			"config.d/10.toml": "[harnesses.custom.headless.output]\nerror = [\"message\"]\n",
		}, nil, []string{"message"}},
		{"--set", map[string]string{"config.toml": adapter}, []string{`harnesses.custom.headless.output.error=["error"]`}, []string{"error"}},
	} {
		setup(t, tc.files)
		l := mustLoad(t, tc.sets...)
		if got := l.Config.Harnesses["custom"].Headless.Output.Error; !slices.Equal(got, tc.want) || len(l.Warnings) != 0 {
			t.Errorf("%s: error = %q, want %q; warnings %v", tc.name, got, tc.want, l.Warnings)
		}
	}
	loadErr(t, "not a valid array of strings", "harnesses.fx.headless.output.error=error")
	if got := mustLoad(t).Config.Harnesses["fx"].Headless.Output.Error; !slices.Equal(got, []string{"error", "recovery.message", "recovery.cause"}) {
		t.Errorf("fx: error = %q", got)
	}
}

func TestUnsetEnv(t *testing.T) {
	setup(t, map[string]string{"config.toml": "[harnesses.agy]\nunset_env = [\"_A1\"]\n"})
	if got := mustLoad(t).Config.Harnesses["agy"]; !slices.Equal(got.UnsetEnv, []string{"_A1"}) || !got.IsHeadless() {
		t.Errorf("override: %+v", got)
	}
	l := mustLoad(t, "harnesses.agy.unset_env=[]", `harnesses.claude-code.unset_env=["X"]`, `harnesses.fake.unset_env=["Y"]`)
	for name, want := range map[string][]string{"agy": nil, "claude-code": {"X"}, "fake": {"Y"}} {
		if got := l.Config.Harnesses[name].UnsetEnv; !slices.Equal(got, want) {
			t.Errorf("%s: unset_env = %q, want %q", name, got, want)
		}
	}
}

func TestInteractiveCapability(t *testing.T) {
	setup(t, nil)
	remove := config.RegisterInteractive("stub", config.InteractiveHarness{Subagents: true, Rule: func(model string) (string, error) {
		if model != "gemini-3-pro" {
			return "", errors.New("is another")
		}
		return "pro", nil
	}})
	t.Cleanup(remove)
	if got := config.InteractiveHarnesses(); !slices.Equal(got, []string{"agy", "claude-code", "fx", "pi", "stub"}) {
		t.Errorf("interactive harnesses = %v", got)
	}

	const coordinator = "roles.coordinator.harness=stub"
	l := mustLoad(t, coordinator, `harnesses.stub.launch_args=["--x"]`, "roles.builder.model=gemini-3-pro", "roles.explorer.model=")
	if l.Models != (config.SubagentModels{Builder: "pro"}) { // the rule isn't asked about no model
		t.Errorf("models = %+v", l.Models)
	}
	loadErr(t, `roles.builder: can't be a subagent, since its model "opus" is another`, coordinator, "roles.explorer.model=")
	loadErr(t, `"gemini-3-pro" isn't a Claude model`, "roles.builder.model=gemini-3-pro")
	loadErr(t, "only applies to interactive harnesses (agy, claude-code, fx, pi, stub)", `harnesses.fake.launch_args=["x"]`)
	loadErr(t, `"stub" isn't headless`, `harnesses.stub.launch_args=["--x"]`, "roles.reviewer.harness=stub")

	remove()
	if config.IsInteractive("stub") || !config.IsInteractive("claude-code") {
		t.Errorf("after removal: %v", config.InteractiveHarnesses())
	}
}

func TestUnreported(t *testing.T) {
	for name, want := range map[string][]string{
		"claude-code": nil,
		"agy":         {"permission prompts", "interrupts", "session ends"},
		"pi":          nil,
		"fx":          {"sessions", "permission prompts", "interrupts"},
		"gone":        nil,
	} {
		if got := config.Unreported(name); !slices.Equal(got, want) {
			t.Errorf("Unreported(%q) = %q, want %q", name, got, want)
		}
	}
	t.Cleanup(config.RegisterInteractive("partial", config.InteractiveHarness{ReportsSessions: true, ReportsPermissions: true, ReportsEnds: true}))
	if got := config.Unreported("partial"); !slices.Equal(got, []string{"interrupts"}) {
		t.Errorf("partial: %q", got)
	}
	t.Cleanup(config.RegisterInteractive("silent", config.InteractiveHarness{}))
	if got := config.Unreported("silent"); !slices.Equal(got, []string{"sessions", "permission prompts", "interrupts"}) {
		t.Errorf("silent: %q", got)
	}
}

func TestNeedsProgress(t *testing.T) {
	for name, want := range map[string]bool{"claude-code": false, "agy": false, "pi": false, "fx": true, "gone": false} {
		if got := config.NeedsProgress(name); got != want {
			t.Errorf("NeedsProgress(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestKnownModel(t *testing.T) {
	for model, want := range map[string]bool{
		"": true, "opus": true, "opus[1m]": true, "claude-opus-5-6": true, "claude-sonnet-4-6[1m]": true,
		"default": true, "best": true, "opusplan": true, "opusplan[1m]": true,
		"strongest": false, "gpt-6": false, "claude-": false, "claude-opus": false, "[1m]": false, "opus[1m": false, "opus[]": false, "opus[1m]x]": false, "opus[1m][1m]": false, "claude-opus-5-6[]": false, "opus]": false, "gemini-x[1m]": false,
	} {
		if got := config.KnownModel("claude-code", model); got != want {
			t.Errorf("KnownModel(claude-code, %q) = %v, want %v", model, got, want)
		}
		if !config.KnownModel("agy", model) || !config.KnownModel("codex", model) {
			t.Errorf("%q isn't known for another harness", model)
		}
	}
}

func TestReportsSessions(t *testing.T) {
	for name, want := range map[string]bool{"claude-code": true, "agy": true, "pi": true, "fx": false, "nope": false, "": false} {
		if got := config.ReportsSessions(name, "/t"); got != want {
			t.Errorf("ReportsSessions(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestHidesSessions(t *testing.T) {
	t.Cleanup(config.RegisterInteractive("silent", config.InteractiveHarness{}))
	for name, want := range map[string]bool{"silent": true, "claude-code": false, "agy": false, "pi": false, "fx": true, "nope": false, "": false} {
		if got := config.HidesSessions(name, "/t"); got != want {
			t.Errorf("HidesSessions(%q) = %v, want %v", name, got, want)
		}
	}
}

// What fx reports depends on what the installed one does in a task's folder. Only
// fx's own name asks about that.
func TestHooksOptional(t *testing.T) {
	var asked []string
	answer := config.HooksNone
	t.Cleanup(config.RegisterHookProbe("fx", func(dir string) config.Hooks { asked = append(asked, dir); return answer }))
	t.Cleanup(config.RegisterInteractive("silent", config.InteractiveHarness{}))
	for name, want := range map[string]bool{"fx": true, "silent": true, "claude-code": false, "agy": false, "pi": false, "nope": false, "": false} {
		if got := config.MayHideSessions(name); got != want {
			t.Errorf("MayHideSessions(%q) = %v, want %v", name, got, want)
		}
		if name != "fx" {
			config.ReportsSessions(name, "/t")
			config.HidesSessions(name, "/t")
			config.Unreported(name)
			if config.NeedsTrust(name, "/t") {
				t.Errorf("%q needs trust", name)
			}
		}
	}
	config.NeedsProgress("fx")
	if len(asked) != 0 {
		t.Errorf("asked about the installed fx in %q", asked)
	}
	for _, tt := range []struct {
		answer     config.Hooks
		reports    bool
		trust      bool
		unreported []string
	}{
		{config.HooksNone, false, false, []string{"sessions", "permission prompts", "interrupts"}},
		{config.HooksUntrusted, false, true, nil}, // what's unreported is about no task's folder
		{config.HooksMissing, false, false, nil},
		{config.HooksApply, true, false, nil},
	} {
		answer, asked = tt.answer, nil
		if reports, hides, trust := config.ReportsSessions("fx", "/t"), config.HidesSessions("fx", "/t"), config.NeedsTrust("fx", "/t"); reports != tt.reports || hides == tt.reports || trust != tt.trust {
			t.Errorf("%d: reports sessions: %v, hides them: %v, needs trust: %v", answer, reports, hides, trust)
		}
		if got := config.Unreported("fx"); !slices.Equal(got, tt.unreported) {
			t.Errorf("%d: unreported: %q", answer, got)
		}
		if want := []string{"/t", "/t", "/t", "."}; !slices.Equal(asked, want) {
			t.Errorf("%d: asked about %q, want %q", answer, asked, want)
		}
		if !config.MayHideSessions("fx") {
			t.Errorf("%d: a coordinator from before can't be hidden", answer)
		}
	}
}

func TestAgyModels(t *testing.T) {
	setup(t, nil)
	const coordinator = "roles.coordinator.harness=agy"
	set := func(builder, explorer string) []string {
		return []string{coordinator, "roles.builder.model=" + builder, "roles.explorer.model=" + explorer}
	}
	for _, m := range []string{"", "inherit", "flash_lite", "flash", "pro"} {
		l := mustLoad(t, append(set(m, "pro"), `harnesses.agy.launch_args=["--mode", "auto"]`)...)
		if want := (config.SubagentModels{Builder: m, Explorer: "pro"}); l.Models != want || l.DefinitionModels != want {
			t.Errorf("%q: models = %+v, %+v", m, l.Models, l.DefinitionModels)
		}
	}
	for _, m := range []string{"opus", "claude-opus-5-5", "Flash", "gemini", "gemini-4-neon-low"} {
		want := fmt.Sprintf(": can't be a subagent, since its model %q isn't a model agy subagents take; use inherit, flash_lite, flash, pro, or an empty value", m)
		loadErr(t, "roles.builder"+want, set(m, "")...)
		loadErr(t, "roles.explorer"+want, set("", m)...)
	}
	loadErr(t, `roles.builder: can't be a subagent, since its model "opus" isn't a model agy subagents take`, coordinator)
}

func TestNonInteractiveCoordinatorSkipsModels(t *testing.T) {
	setup(t, nil)
	l, err := config.Load(ctx, config.Options{Sets: []string{"roles.coordinator.harness=fake", "roles.builder.model=gemini-3-pro"}})
	if err == nil || strings.Contains(err.Error(), "roles.builder") {
		t.Errorf("error = %v, want only the coordinator's", err)
	}
	if l.Models != (config.SubagentModels{}) || l.DefinitionModels != (config.SubagentModels{}) {
		t.Errorf("models = %+v, %+v", l.Models, l.DefinitionModels)
	}
	// Nor is it the roles' fault that they follow one that isn't headless.
	_, err = config.Load(ctx, config.Options{Sets: []string{`harnesses.mine.unset_env=["X"]`, "roles.coordinator.harness=mine", "roles.reviewer.harness="}})
	if err == nil || !strings.Contains(err.Error(), `"mine" can't run the coordinator`) || strings.Contains(err.Error(), "separate process") {
		t.Errorf("error = %v, want only the coordinator's and the harness's", err)
	}
}

func TestDefinitionModels(t *testing.T) {
	setup(t, nil)
	l := mustLoad(t, "models.cheap=claude-haiku-5-5", "roles.builder.model=claude-sonnet-5-6", "roles.explorer.model=cheap")
	if want := (config.SubagentModels{Builder: "sonnet", Explorer: "haiku"}); l.Models != want {
		t.Errorf("models = %+v, want %+v", l.Models, want)
	}
	if want := (config.SubagentModels{Builder: "claude-sonnet-5-6", Explorer: "claude-haiku-5-5"}); l.DefinitionModels != want {
		t.Errorf("definition models = %+v, want %+v", l.DefinitionModels, want)
	}
	if l = mustLoad(t, "models.cheap=claude-haiku-5-5", "roles.reviewer.model=cheap"); l.DefinitionModels.Reviewer != "claude-haiku-5-5" {
		t.Errorf("the reviewer's = %q", l.DefinitionModels.Reviewer)
	}
}

func TestShow(t *testing.T) {
	e := setup(t, map[string]string{"config.toml": "[tracker]\nkind = \"linear\"\n[repos.r]\npath = \"/nonexistent/r\"\n"})
	l := mustLoad(t, "runner.tmux.session=flag")

	var b bytes.Buffer
	if err := l.WriteTOML(&b); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"[paths]\ncode_dir = ",
		"kind = \"linear\"  # " + e.ConfigFile + "\n",
		"session = \"flag\"  # --set\n",
		"[repos.r]\npath = \"/nonexistent/r\"  # " + e.ConfigFile + "\n",
		"init = []  # default\n",
		"[harnesses.agy.headless.groups]\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("TOML output lacks %q:\n%s", want, out)
		}
	}
	// Keys that don't apply and were never set are left out.
	if strings.Contains(out, "timeout = \"\"") || strings.Contains(out, "[harnesses.claude-code]\nkind") {
		t.Errorf("unset keys shown:\n%s", out)
	}
	// The output is valid TOML.
	var parsed map[string]any
	if err := tomlDecode(out, &parsed); err != nil {
		t.Errorf("output isn't TOML: %v", err)
	}

	b.Reset()
	if err := l.WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	var j struct {
		Config  map[string]map[string]any `json:"config"`
		Sources map[string]string         `json:"sources"`
	}
	if err := json.Unmarshal(b.Bytes(), &j); err != nil {
		t.Fatal(err)
	}
	if j.Config["tracker"]["kind"] != "linear" || j.Sources["tracker.kind"] != e.ConfigFile || j.Sources["runner.tmux.session"] != "--set" {
		t.Errorf("json = %s", b.String())
	}
	if _, ok := j.Config["roles"]["coordinator"].(map[string]any)["timeout"]; ok {
		t.Error("unset timeout in JSON")
	}
}

func TestRolesDir(t *testing.T) {
	e := setup(t, nil)
	for value, want := range map[string]string{
		"~/dotfiles/roles": filepath.Join(e.Home, "dotfiles", "roles"),
		"{code_dir}/roles": "/src/roles",
		"/etc/mh/roles/":   "/etc/mh/roles",
	} {
		if got := mustLoad(t, "paths.code_dir=/src", "paths.roles_dir="+value).Config.Paths.RolesDir; got != want {
			t.Errorf("%s is %q, want %q", value, got, want)
		}
	}
	loadErr(t, `paths.roles_dir (from --set): "roles" must be an absolute path`, "paths.roles_dir=roles")
}

// LoadPaths must agree with Load, and run no git.
func TestLoadPaths(t *testing.T) {
	for _, tt := range []struct {
		name, config, set string
		invalid           bool
	}{
		{"defaults", "", "", false},
		{"code_dir", "[paths]\ncode_dir = \"~/src/\"\n", "", false},
		{"all", "[paths]\ncode_dir = \"/src\"\ntasks_dir = \"{code_dir}/x/../t\"\nhooks_dir = \"~/h\"\nroles_dir = \"{code_dir}/r\"\n", "", false},
		{"MH_SET", "[paths]\ntasks_dir = \"/a\"\n", "paths.tasks_dir=/b", false},
		{"invalid elsewhere", "[paths]\ntasks_dir = \"/a\"\n[runner]\nkind = \"screen\"\n", "", false},
		{"relative", "[paths]\ntasks_dir = \"a\"\n", "", true},
		{"relative roles_dir", "[paths]\nroles_dir = \"r\"\n", "", true},
		{"unknown variable", "[paths]\ntasks_dir = \"/{x}\"\n", "", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setup(t, map[string]string{"config.toml": tt.config, "config.d/z.toml": "[paths]\nhooks_dir = \"/hooks\"\n"})
			t.Setenv("MH_SET", tt.set)
			got, err := config.LoadPaths()
			if (err != nil) != tt.invalid {
				t.Errorf("error %v", err)
			}
			if l, _ := config.Load(ctx, config.Options{}); l == nil || got != l.Config.Paths {
				t.Errorf("got %+v, Load has %+v", got, l)
			}
		})
	}

	e := setup(t, map[string]string{"config.toml": "[repos.x]\npath = \"/\"\n"})
	bin, marker := filepath.Join(e.Root, "bin"), filepath.Join(e.Root, "git-ran")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := config.LoadPaths(); err != nil {
		t.Error(err)
	}
	if exists(marker) {
		t.Error("LoadPaths ran git")
	}
	if _, _ = config.Load(ctx, config.Options{}); !exists(marker) {
		t.Error("Load didn't run git, so this test shows nothing")
	}

	setup(t, map[string]string{"config.toml": "[paths"})
	if p, err := config.LoadPaths(); err == nil || p != (config.Paths{}) {
		t.Errorf("%+v, %v", p, err)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestKeyErrorsAndWarnings(t *testing.T) {
	e := setup(t, map[string]string{"config.toml": `
bogus = 1
[runner]
kind = "screen"
[runner.tmux]
pinned = [{name = "a", dir = "/nonexistent/a"}]
[repos."my.app"]
path = "relative"
[repos.gone]
path = "/nonexistent/gone"
[profiles.p.roles.builder]
timeout = "1h"
[profiles.q.roles.coordinator]
harness = "nope"
`})
	l, err := config.Load(ctx, config.Options{})
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		t.Fatalf("error = %v", err)
	}
	want := []struct{ key, source, text string }{
		{"runner.kind", e.ConfigFile, "runner.kind (from " + e.ConfigFile + `): "screen" must be one of tmux, terminal`},
		{`repos."my.app".path`, e.ConfigFile, `repos."my.app".path (from ` + e.ConfigFile + `): "relative" must be an absolute path or start with ~ or {code_dir}`},
		{"profiles.p.roles.builder.timeout", e.ConfigFile, "profiles.p.roles.builder.timeout (from " + e.ConfigFile + "): can't be overridden; for the builder, only harness, model, effort, run_as, permissions can"},
		{"profiles.q.roles.coordinator.harness", e.ConfigFile, "profiles.q.roles.coordinator.harness (from " + e.ConfigFile + `): "nope" can't run the coordinator; interactive harnesses: agy, claude-code, fx, pi`},
	}
	errs := joined.Unwrap()
	if len(errs) != len(want) {
		t.Fatalf("%d errors, want %d: %v", len(errs), len(want), err)
	}
	for i, w := range want {
		var ke *config.KeyError
		if !errors.As(errs[i], &ke) || ke.Key != w.key || ke.Source != w.source || ke.Error() != w.text {
			t.Errorf("error %d = %#v\nwant %+v", i, errs[i], w)
		}
	}
	if want := []config.Warning{
		{Key: "bogus", Text: e.ConfigFile + ": unknown key bogus"},
		{Key: "runner.tmux.pinned[0].dir", Text: "runner.tmux.pinned[0].dir: /nonexistent/a does not exist"},
		{Key: "repos.gone.path", Text: "repo gone: /nonexistent/gone does not exist"},
	}; !slices.Equal(l.Warnings, want) {
		t.Errorf("warnings = %+v", l.Warnings)
	}
}
