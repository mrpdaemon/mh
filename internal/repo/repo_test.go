package repo

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/testutil"
)

type fixture struct {
	e              *testutil.Environment
	codeDir, tasks string
	reposFile      string
}

func setup(t *testing.T) fixture {
	t.Helper()
	e := testutil.Env(t)
	f := fixture{
		e:         e,
		codeDir:   filepath.Join(e.Root, "code"),
		tasks:     filepath.Join(e.Root, "code", "tasks"),
		reposFile: filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "repos.toml"),
	}
	if err := os.MkdirAll(f.tasks, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, e.ConfigFile, "[paths]\ncode_dir = \""+f.codeDir+"\"\n")
	return f
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T) *config.Loaded {
	t.Helper()
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (f fixture) reposText(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(f.reposFile)
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestURLHelpers(t *testing.T) {
	for _, tc := range []struct {
		in          string
		url, github bool
		name        string
	}{
		{"https://github.com/o/r.git", true, true, "r"},
		{"https://GitHub.com/o/r/", true, true, "r"},
		{"ssh://git@github.com/o/r.git", true, true, "r"},
		{"git@github.com:o/r.git", true, true, "r"},
		{"git@gitlab.com:o/r.git", true, false, "r"},
		{"https://example.com/github.com/r.git", true, false, "r"},
		{"file:///srv/git/r.git", true, false, "r"},
		{"../r", false, false, "r"},
		{"/srv/r:x", false, false, "x"},
		{"github.com:o/r.git", true, true, "r"},
		{"gh:o/r", true, false, "r"},
	} {
		if got := IsURL(tc.in); got != tc.url {
			t.Errorf("IsURL(%q) = %v", tc.in, got)
		}
		if got := IsGitHub(tc.in); got != tc.github {
			t.Errorf("IsGitHub(%q) = %v", tc.in, got)
		}
		if got := nameFromURL(tc.in); got != tc.name {
			t.Errorf("nameFromURL(%q) = %q", tc.in, got)
		}
	}
}

func TestAddPath(t *testing.T) {
	f := setup(t)
	main := testutil.Clone(t, testutil.Origin(t))
	a, err := Add(context.Background(), load(t), AddOptions{Source: main, Label: "Origin", Delivery: "pr"})
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != "origin" || a.Path != main || a.Kind != "git" || a.Delivery != "pr" || a.Cloned {
		t.Errorf("added %+v", a)
	}
	want := "[repos.origin]\npath = \"" + main + "\"\nlabel = \"Origin\"\nkind = \"git\"\ndelivery = \"pr\"\n"
	if got := f.reposText(t); got != want {
		t.Errorf("repos.toml:\n%s\nwant:\n%s", got, want)
	}
	r := load(t).Config.Repos["origin"]
	if r == nil || r.Path != main || r.Delivery != "pr" {
		t.Errorf("reloaded %+v", r)
	}
}

func TestAddKeepsSymlinkedPath(t *testing.T) {
	f := setup(t)
	main := testutil.Clone(t, testutil.Origin(t))
	link := filepath.Join(f.e.Root, "mount")
	if err := os.Symlink(filepath.Dir(main), link); err != nil {
		t.Fatal(err)
	}
	given := filepath.Join(link, "origin")
	a, err := Add(context.Background(), load(t), AddOptions{Source: given})
	if err != nil {
		t.Fatal(err)
	}
	if a.Path != given || !strings.Contains(f.reposText(t), "path = \""+given+"\"") {
		t.Errorf("stored %q, repos.toml:\n%s", a.Path, f.reposText(t))
	}
	if _, err := Add(context.Background(), load(t), AddOptions{Source: main, Name: "real"}); err == nil ||
		!strings.Contains(err.Error(), "already registered") {
		t.Errorf("real path of a registered symlink: %v", err)
	}
}

func TestAddDetectsGitHub(t *testing.T) {
	f := setup(t)
	main := testutil.Clone(t, testutil.Origin(t))
	testutil.Git(t, main, "remote", "set-url", "origin", "git@github.com:o/origin.git")
	a, err := Add(context.Background(), load(t), AddOptions{Source: main, Name: "gh", DefaultBranch: "trunk"})
	if err != nil {
		t.Fatal(err)
	}
	if a.Kind != "github" || a.Delivery != "pr" {
		t.Errorf("added %+v", a)
	}
	if got := f.reposText(t); !strings.Contains(got, "kind = \"github\"\ndefault_branch = \"trunk\"\n") || strings.Contains(got, "delivery") {
		t.Errorf("repos.toml:\n%s", got)
	}
}

func TestAddStacking(t *testing.T) {
	f := setup(t)
	main := testutil.Clone(t, testutil.Origin(t))
	testutil.Git(t, main, "remote", "set-url", "origin", "git@github.com:o/origin.git")
	if _, err := Add(context.Background(), load(t), AddOptions{Source: main, Stacking: config.StackingGhStack}); err != nil {
		t.Fatal(err)
	}
	if got := f.reposText(t); !strings.HasSuffix(got, "kind = \"github\"\nstacking = \"gh-stack\"\n") {
		t.Errorf("repos.toml:\n%s", got)
	}
	if r := load(t).Config.Repos["origin"]; r == nil || r.Stacking != config.StackingGhStack {
		t.Errorf("reloaded %+v", r)
	}
}

// A URL's kind follows the user's insteadOf rules, as that of its clone does.
func TestAddURLDetectsKindBeforeCloning(t *testing.T) {
	f := setup(t)
	origin := testutil.Origin(t)
	testutil.Git(t, f.e.Root, "config", "--global", "url.file://"+filepath.Dir(origin)+"/.insteadOf", "https://github.com/o/")
	source := "https://github.com/o/" + filepath.Base(origin)
	_, err := Add(context.Background(), load(t), AddOptions{Source: source, Name: "app", Stacking: config.StackingGhStack})
	if err == nil || !strings.HasSuffix(err.Error(), "app is of kind git (nothing was changed)") {
		t.Errorf("gh-stack for a URL that isn't GitHub's: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.codeDir, "app")); err == nil {
		t.Error("cloned despite the refusal")
	}
	a, err := Add(context.Background(), load(t), AddOptions{Source: source, Name: "app"})
	if err != nil || a.Kind != KindGit || !a.Cloned {
		t.Errorf("added %+v, %v", a, err)
	}
}

func TestAddURL(t *testing.T) {
	f := setup(t)
	origin := testutil.Origin(t)
	var progress bytes.Buffer
	a, err := Add(context.Background(), load(t), AddOptions{Source: "file://" + origin, Out: &progress})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.codeDir, "origin")
	if a.Name != "origin" || a.Path != path || !a.Cloned || !strings.Contains(progress.String(), "cloning") {
		t.Errorf("added %+v, progress %q", a, progress.String())
	}
	if _, err := os.Stat(filepath.Join(path, "file.txt")); err != nil {
		t.Error("not cloned")
	}
	// The default path {code_dir}/<name> is left out.
	if got := f.reposText(t); got != "[repos.origin]\nkind = \"git\"\n" {
		t.Errorf("repos.toml:\n%s", got)
	}
	if r := load(t).Config.Repos["origin"]; r == nil || r.Path != path {
		t.Errorf("reloaded %+v", r)
	}

	// A second clone under a new name works; the existing target is refused.
	if _, err := Add(context.Background(), load(t), AddOptions{Source: "file://" + origin, Name: "copy", DefaultBranch: "feature/x"}); err != nil {
		t.Fatal(err)
	}
	if r := load(t).Config.Repos["copy"]; r == nil || r.DefaultBranch != "feature/x" {
		t.Errorf("copy: %+v", r)
	}
	writeFile(t, filepath.Join(f.codeDir, "taken", "x"), "")
	_, err = Add(context.Background(), load(t), AddOptions{Source: "file://" + origin, Name: "taken"})
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("existing target: %v", err)
	}
}

func TestAddRefusals(t *testing.T) {
	f := setup(t)
	main := testutil.Clone(t, testutil.Origin(t))
	if _, err := Add(context.Background(), load(t), AddOptions{Source: main}); err != nil {
		t.Fatal(err)
	}
	before := f.reposText(t)

	link := filepath.Join(f.e.Root, "link")
	if err := os.Symlink(main, link); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(f.e.Root, "wt")
	testutil.Git(t, main, "worktree", "add", "--quiet", "-b", "side", wt, "origin/main")
	notRepo := filepath.Join(f.e.Root, "plain")
	writeFile(t, filepath.Join(notRepo, "x"), "")
	writeFile(t, filepath.Join(main, "sub", "x"), "")
	other := testutil.Clone(t, testutil.Origin(t))

	for _, tc := range []struct {
		name string
		o    AddOptions
		want string
	}{
		{"duplicate name", AddOptions{Source: other, Name: "origin"}, `repo "origin" already exists`},
		{"duplicate path via symlink", AddOptions{Source: link, Name: "other"}, `already registered as repo "origin"`},
		{"subfolder", AddOptions{Source: filepath.Join(main, "sub"), Name: "sub"}, "give its top level"},
		{"linked worktree", AddOptions{Source: wt, Name: "wt"}, "linked worktree"},
		{"not a repo", AddOptions{Source: notRepo}, "not a git repository"},
		{"missing path", AddOptions{Source: filepath.Join(f.e.Root, "missing")}, "no such directory"},
		{"bad name", AddOptions{Source: other, Name: "-x"}, "invalid repo name"},
		{"bad default branch", AddOptions{Source: other, Name: "o2", DefaultBranch: "a..b"}, "invalid default branch"},
		{"bad default branch before a clone", AddOptions{Source: "file://" + testutil.Origin(t), Name: "c", DefaultBranch: "a..b"}, "invalid default branch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Add(context.Background(), load(t), tc.o)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.HasSuffix(err.Error(), "(nothing was changed)") {
				t.Errorf("err = %v, want %q and nothing was changed", err, tc.want)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(f.codeDir, "c")); err == nil {
		t.Error("cloned despite an invalid default branch")
	}

	// A failed clone leaves nothing behind.
	if _, err := Add(context.Background(), load(t), AddOptions{Source: "file://" + filepath.Join(f.e.Root, "nowhere.git")}); err == nil {
		t.Error("clone of a missing origin succeeded")
	}
	if _, err := os.Stat(filepath.Join(f.codeDir, "nowhere")); err == nil {
		t.Error("failed clone left its target behind")
	}

	if got := f.reposText(t); got != before {
		t.Errorf("a refusal changed repos.toml:\n%s", got)
	}
}

func TestList(t *testing.T) {
	f := setup(t)
	main := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, f.reposFile, "[repos.a]\npath = \""+main+"\"\n[repos.b]\nkind = \"github\"\ndefault_branch = \"dev\"\n")
	got := List(context.Background(), load(t).Config)
	want := []Info{
		{Name: "a", Label: "a", Path: main, Kind: "git", Delivery: "merge", DefaultBranch: "main", Exists: true},
		{Name: "b", Label: "b", Path: filepath.Join(f.codeDir, "b"), Kind: "github", Delivery: "pr", DefaultBranch: "dev"},
	}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("List =\n%+v\nwant\n%+v", got, want)
	}
}

func TestSync(t *testing.T) {
	f := setup(t)
	origin := testutil.Origin(t)
	onMain := testutil.Clone(t, origin)
	onOther := testutil.Clone(t, origin)
	testutil.Git(t, onOther, "switch", "--quiet", "-c", "work")
	diverged := testutil.Clone(t, origin)
	testutil.Commit(t, diverged, "local.txt", "x\n", "Local commit")
	writeFile(t, f.reposFile, "[repos.a]\npath = \""+onMain+"\"\n[repos.b]\npath = \""+onOther+
		"\"\n[repos.c]\npath = \""+diverged+"\"\n[repos.missing]\n[repos.sub]\npath = \""+filepath.Join(onMain, "sub")+"\"\n")
	writeFile(t, filepath.Join(onMain, "sub", "x"), "")

	pusher := testutil.Clone(t, origin)
	newHead := testutil.Commit(t, pusher, "new.txt", "new\n", "Upstream change")
	testutil.Git(t, pusher, "push", "--quiet", "origin", "main")

	c := load(t).Config
	if _, err := Sync(context.Background(), c, []string{"a", "nope"}); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Errorf("unknown name: %v", err)
	}
	if testutil.Git(t, onMain, "rev-parse", "main") == newHead {
		t.Fatal("unknown name still synced")
	}

	results, err := Sync(context.Background(), c, nil)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]SyncResult{}
	for _, r := range results {
		byName[r.Repo] = r
	}
	if r := byName["a"]; r.Err != nil || !r.Pulled || testutil.Git(t, onMain, "rev-parse", "HEAD") != newHead {
		t.Errorf("a: %+v", r)
	}
	if r := byName["b"]; r.Err != nil || r.Pulled || testutil.Git(t, onOther, "rev-parse", "main") != newHead ||
		testutil.Git(t, onOther, "branch", "--show-current") != "work" {
		t.Errorf("b: %+v", r)
	}
	if r := byName["c"]; r.Err == nil {
		t.Errorf("c: diverged branch synced: %+v", r)
	}
	if r := byName["missing"]; r.Err == nil || !strings.Contains(r.Err.Error(), "not a git repository") {
		t.Errorf("missing: %+v", r)
	}
	if r := byName["sub"]; r.Err == nil || !strings.Contains(r.Err.Error(), "give its top level") {
		t.Errorf("sub: %+v", r)
	}
	if len(results) != 5 {
		t.Errorf("%d results", len(results))
	}
	if results, err := Sync(context.Background(), c, []string{"a", "a"}); err != nil || len(results) != 1 {
		t.Errorf("repeated name: %d results, %v", len(results), err)
	}
}

func TestDiscover(t *testing.T) {
	f := setup(t)
	for _, name := range []string{"web", "app", "known", ".hidden", "tasks", "elsewhere/lib", "nested/deep"} {
		dir := filepath.Join(f.codeDir, name)
		if name == "elsewhere/lib" {
			dir = filepath.Join(f.e.Root, name)
		}
		testutil.Git(t, f.e.Root, "init", "--quiet", dir)
	}
	app := filepath.Join(f.codeDir, "app")
	testutil.Git(t, app, "remote", "add", "origin", "https://github.com/o/app.git")
	testutil.Git(t, app, "commit", "--quiet", "--allow-empty", "-m", "x")
	testutil.Git(t, app, "worktree", "add", "--quiet", filepath.Join(f.codeDir, "app-linked"))
	writeFile(t, filepath.Join(f.codeDir, "plain", "x"), "")
	writeFile(t, filepath.Join(f.codeDir, "file"), "")
	for name, target := range map[string]string{
		"lib": filepath.Join(f.e.Root, "elsewhere", "lib"), "a-link": app, "gone": filepath.Join(f.e.Root, "gone"), "work": f.tasks,
	} {
		if err := os.Symlink(target, filepath.Join(f.codeDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, f.reposFile, "[repos.other-name]\npath = \""+filepath.Join(f.codeDir, "known")+"\"\n")

	c := load(t).Config
	got, err := Discover(context.Background(), c, f.codeDir, f.tasks)
	want := []Found{
		{"app", app, "github", "pr"},
		{"lib", filepath.Join(f.codeDir, "lib"), "git", "merge"},
		{"web", filepath.Join(f.codeDir, "web"), "git", "merge"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("Discover = %+v, %v\nwant %+v", got, err, want)
	}
	if got, err := Discover(context.Background(), c, filepath.Join(f.e.Root, "gone"), f.tasks); len(got) > 0 || err != nil {
		t.Errorf("missing code folder: %+v, %v", got, err)
	}
}
