package task

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

type fixture struct {
	t         *testing.T
	env       *testutil.Environment
	tasks     string
	app, lib  string // main checkouts
	appOrigin string
	l         *config.Loaded
	c         *config.Config // l.Config
}

// newFixture registers repos app and lib, with extra config appended. The
// settings change the default profile.
func newFixture(t *testing.T, extra string, settings ...string) *fixture {
	t.Helper()
	e := testutil.Env(t)
	testutil.SetProfile(t, e, settings...)
	f := &fixture{t: t, env: e, tasks: filepath.Join(e.Root, "tasks")}
	f.appOrigin = testutil.Origin(t)
	f.app = testutil.Clone(t, f.appOrigin)
	f.lib = testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+f.tasks+"\"\n"+
		"[tracker]\nurl_template = \"https://tracker.example/issue/{id}\"\n"+
		"[repos.app]\npath = \""+f.app+"\"\n[repos.lib]\npath = \""+f.lib+"\"\n"+extra)
	f.reload()
	return f
}

func (f *fixture) reload() {
	f.t.Helper()
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		f.t.Fatal(err)
	}
	f.l, f.c = l, l.Config
}

func (f *fixture) new(o NewOptions) *NewResult {
	f.t.Helper()
	if o.Stdio.Out == nil {
		o.Stdio.Out = &bytes.Buffer{}
	}
	res, err := New(context.Background(), f.l, o)
	if err != nil {
		f.t.Fatal(err)
	}
	return res
}

func (f *fixture) entry(name string) *Entry {
	f.t.Helper()
	e, err := Find(context.Background(), f.c, name, "")
	if err != nil {
		f.t.Fatal(err)
	}
	return e
}

func byRepo(rs []*RepoResult) map[string]*RepoResult {
	m := map[string]*RepoResult{}
	for _, r := range rs {
		m[r.Dir] = r
	}
	return m
}

func TestNew(t *testing.T) {
	f := newFixture(t, "")
	res := f.new(NewOptions{Name: "fix-foo", Repos: []string{"app", "lib", "app"}, Issues: []string{"ABC-1"},
		From: "https://tracker.example/issue/abc-2/a-title-slug"})
	if !res.Created || res.Failed() || len(res.Repos) != 2 {
		t.Fatalf("result %+v", res)
	}
	for _, r := range res.Repos {
		if r.Outcome != Ready || r.Reused || r.Branch != "fix-foo" || r.Base != "origin/main" {
			t.Errorf("%s: %+v", r.Dir, r)
		}
		if got := testutil.Git(t, r.Path, "branch", "--show-current"); got != "fix-foo" {
			t.Errorf("%s is on %q", r.Path, got)
		}
		if _, err := os.Stat(InitLogPath(res.Dir, r.Dir)); err != nil {
			t.Errorf("no init log for %s: %v", r.Dir, err)
		}
	}
	tf, err := Load(res.Dir)
	if err != nil {
		t.Fatal(err)
	}
	head := testutil.Git(t, f.app, "rev-parse", "origin/main")
	if tf.Name != "fix-foo" || tf.FullName != "fix-foo" || tf.Type != "development" || tf.Playbook != "coordinated" || tf.Created.IsZero() ||
		!slices.Equal(tf.Issues, []string{"ABC-1", "ABC-2"}) || tf.Source != "https://tracker.example/issue/abc-2/a-title-slug" ||
		len(tf.Worktrees) != 2 || tf.Worktrees[0].BaseSHA != head || tf.Worktrees[0].Base != "origin/main" {
		t.Errorf("task.toml: %+v", tf)
	}
	b, _ := os.ReadFile(FilePath(res.Dir))
	if !strings.Contains(string(b), "\n[[worktrees]]\ndir = \"app\"\n") {
		t.Errorf("task.toml layout:\n%s", b)
	}

	// Re-running is safe: existing folders are skipped, issues appended, source kept.
	res = f.new(NewOptions{Name: "fix-foo", Repos: []string{"app"}, Issues: []string{"ABC-1", "ABC-3"}, From: "ABC-4"})
	if res.Created || res.Repos[0].Outcome != Skipped || res.Repos[0].Reason != "already set up" ||
		!slices.Equal(res.Added, []string{"ABC-3", "ABC-4"}) {
		t.Errorf("re-run: %+v %+v", res, res.Repos[0])
	}
	tf, _ = Load(res.Dir)
	if tf.Source != "https://tracker.example/issue/abc-2/a-title-slug" || len(tf.Issues) != 4 || len(tf.Worktrees) != 2 {
		t.Errorf("after re-run: %+v", tf)
	}

	// Free text is never scanned for IDs.
	res = f.new(NewOptions{Name: "other", Repos: []string{"lib"}, From: "fix ABC-9 soon"})
	tf, _ = Load(res.Dir)
	if len(tf.Issues) != 0 || tf.Source != "fix ABC-9 soon" {
		t.Errorf("free text: %+v", tf)
	}

	if _, err := New(context.Background(), f.l, NewOptions{Name: "nope", Repos: []string{"app", "zzz"}}); err == nil ||
		!strings.Contains(err.Error(), `no repo named "zzz"`) {
		t.Errorf("unknown repo: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.tasks, "nope")); !os.IsNotExist(err) {
		t.Error("unknown repo created the task folder")
	}
}

func TestNewOfType(t *testing.T) {
	f := newFixture(t, "")
	survey := tasktypetest.Register(t)
	refused := func(want string, o NewOptions) {
		t.Helper()
		if _, err := New(context.Background(), f.l, o); err == nil || err.Error() != want {
			t.Errorf("%+v: %v, want %s", o, err, want)
		}
	}
	const noRepos = "s1 is a survey task, which has no worktrees, so it takes no repos (nothing was changed)"
	refused(noRepos, NewOptions{Name: "s1", Type: survey, Repos: []string{"app"}})
	if _, err := os.Stat(filepath.Join(f.tasks, "s1")); !os.IsNotExist(err) {
		t.Errorf("the refused task has a folder: %v", err)
	}

	res := f.new(NewOptions{Name: "s1", Type: survey})
	tf, err := Load(res.Dir)
	if err != nil || !res.Created || tf.TaskType() != survey || tf.Playbook != "solo" {
		t.Fatalf("%+v, %v", tf, err)
	}
	if d := dataOf[events.TaskCreatedData](t, logged(t, res.Dir)[0]); d.Type != "survey" || d.Playbook != "solo" {
		t.Errorf("task.created %+v", d)
	}
	if in := Describe(context.Background(), f.c, f.entry("s1")); in.Type != "survey" || in.Playbook != "solo" {
		t.Errorf("described as %+v", in)
	}

	before, err := os.ReadFile(FilePath(res.Dir))
	if err != nil {
		t.Fatal(err)
	}
	refused(noRepos, NewOptions{Name: "s1", Type: survey, Repos: []string{"app"}, Issues: []string{"ABC-1"}})
	refused("mh task new is for development tasks; s1 is a survey task", NewOptions{Name: "s1", Issues: []string{"ABC-1"}})
	refused("s1 is a survey task, not a development task (nothing was changed)", NewOptions{Name: "s1", Type: tasktype.Development, Issues: []string{"ABC-1"}})
	if after, err := os.ReadFile(FilePath(res.Dir)); err != nil || !bytes.Equal(after, before) {
		t.Errorf("after the refusals, %v:\n%s", err, after)
	}
	if res := f.new(NewOptions{Name: "s1", Type: survey, Issues: []string{"ABC-1"}}); res.Created || len(res.Added) != 1 {
		t.Errorf("again: %+v", res)
	}
}

func TestNewGitHubIssues(t *testing.T) {
	f := newFixture(t, "")
	url := "https://github.com/acme/widgets/issues/12"
	res := f.new(NewOptions{Name: "from-gh", Repos: []string{"app"}, From: url})
	tf, err := Load(res.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tf.Issues, []string{"acme/widgets#12"}) || tf.Source != url {
		t.Errorf("from URL: %+v", tf)
	}
	for _, tc := range []struct{ name, from string }{
		{"pr", "https://github.com/acme/widgets/pull/12"},
		{"free", "please look at acme/widgets#12"},
	} {
		res := f.new(NewOptions{Name: "no-issue-" + tc.name, Repos: []string{"app"}, From: tc.from})
		tf, _ := Load(res.Dir)
		if len(tf.Issues) != 0 || tf.Source != tc.from {
			t.Errorf("%s: %+v", tc.name, tf)
		}
	}

	ids, err := NormalizeIssues(f.c, []string{"ABC-1", "https://github.com/Owner/Repo/issues/9"})
	if err != nil {
		t.Fatal(err)
	}
	res = f.new(NewOptions{Name: "both", Repos: []string{"app"}, Issues: ids, From: "acme/widgets#12"})
	tf, _ = Load(res.Dir)
	if !slices.Equal(tf.Issues, []string{"ABC-1", "Owner/Repo#9", "acme/widgets#12"}) {
		t.Errorf("mixed issues: %+v", tf.Issues)
	}
	ids, err = NormalizeIssues(f.c, []string{"ACME/WIDGETS#12"})
	if err != nil {
		t.Fatal(err)
	}
	res = f.new(NewOptions{Name: "both", Repos: []string{"app"}, Issues: ids})
	if len(res.Added) != 0 {
		t.Errorf("re-adding in another case added %v", res.Added)
	}
}

func TestNewBaseAndBranchTemplate(t *testing.T) {
	f := newFixture(t, "")
	writeFile(t, filepath.Join(filepath.Dir(f.env.ConfigFile), "config.d", "zz.toml"),
		"[branch]\nstandalone_template = \"me/{task}\"\n[repos.lib]\nbranch_template = \"lib-{name}\"\n")
	f.reload()
	testutil.Git(t, f.app, "tag", "v1", "HEAD~1")
	res := byRepo(f.new(NewOptions{Name: "t1", Repos: []string{"app", "lib"}, Base: "v1"}).Repos)
	if r := res["app"]; r.Outcome != Ready || r.Branch != "me/t1" || r.Base != "v1" {
		t.Errorf("app: %+v", r)
	}
	if got, want := testutil.Git(t, res["app"].Path, "rev-parse", "HEAD"), testutil.Git(t, f.app, "rev-parse", "v1"); got != want {
		t.Errorf("app not based on v1")
	}
	// lib has no v1, so lib fails while app is ready.
	if r := res["lib"]; r.Outcome != Failed || !strings.Contains(r.Reason, "base v1 not found") || r.Branch != "lib-t1" {
		t.Errorf("lib: %+v", r)
	}
}

func TestNewReusesBranches(t *testing.T) {
	f := newFixture(t, "")
	testutil.Git(t, f.app, "branch", "t1", "HEAD~1")
	// A branch only on origin.
	testutil.Git(t, f.lib, "push", "--quiet", "origin", "HEAD:refs/heads/t1")
	testutil.Git(t, f.lib, "fetch", "--quiet", "origin")
	res := byRepo(f.new(NewOptions{Name: "t1", Repos: []string{"app", "lib"}}).Repos)
	for _, r := range res {
		if r.Outcome != Ready || !r.Reused {
			t.Errorf("%s: %+v", r.Dir, r)
		}
	}
	if got, want := testutil.Git(t, res["app"].Path, "rev-parse", "HEAD"), testutil.Git(t, f.app, "rev-parse", "main~1"); got != want {
		t.Error("app didn't reuse the local branch")
	}
	if cfg := testutil.Git(t, res["lib"].Path, "config", "--list"); strings.Contains(cfg, "branch.t1.remote") {
		t.Error("lib's reused branch tracks origin")
	}
}

func TestNewCollisionGuard(t *testing.T) {
	f := newFixture(t, "branch_template = \"shared\"\n") // appended to [repos.lib]
	if r := f.new(NewOptions{Name: "t1", Repos: []string{"lib"}}).Repos[0]; r.Outcome != Ready {
		t.Fatalf("t1: %+v", r)
	}
	// t2 renders the same lib branch, which t1 records.
	r := f.new(NewOptions{Name: "t2", Repos: []string{"lib"}}).Repos[0]
	if r.Outcome != Failed || !strings.Contains(r.Reason, "belongs to task t1") {
		t.Errorf("t2: %+v", r)
	}
	// A branch nested under the task's branch name clashes as a ref directory.
	testutil.Git(t, f.app, "branch", "t3/old")
	r = f.new(NewOptions{Name: "t3", Repos: []string{"app"}}).Repos[0]
	if r.Outcome != Failed || !strings.Contains(r.Reason, "clashes with existing branch t3/old") {
		t.Errorf("t3: %+v", r)
	}
	if _, err := os.Stat(r.Path); !os.IsNotExist(err) {
		t.Error("a refused worktree was created")
	}
}

func TestNewAdopts(t *testing.T) {
	f := newFixture(t, "")
	dir := filepath.Join(f.tasks, "legacy")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "legacy-branch", filepath.Join(dir, "app"), "origin/main")
	// lib's folder is a worktree of app, so it isn't adopted.
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "wrong", filepath.Join(dir, "lib"), "origin/main")
	res := byRepo(f.new(NewOptions{Name: "legacy", Repos: []string{"app", "lib"}}).Repos)
	if r := res["app"]; r.Outcome != Adopted || r.Branch != "legacy-branch" {
		t.Errorf("app: %+v", r)
	}
	if r := res["lib"]; r.Outcome != Skipped || !strings.Contains(r.Reason, "not of lib's main checkout") {
		t.Errorf("lib: %+v", r)
	}
	tf, _ := Load(dir)
	if len(tf.Worktrees) != 1 || tf.Worktrees[0].Branch != "legacy-branch" || tf.Worktrees[0].Base != "" || tf.Worktrees[0].BaseSHA != "" {
		t.Errorf("task.toml: %+v", tf)
	}
	if _, err := os.Stat(InitLogPath(dir, "app")); !os.IsNotExist(err) {
		t.Error("init ran for an adopted worktree")
	}

	// A plain folder, a detached worktree, and a branch another task records.
	other := filepath.Join(f.tasks, "other")
	mkdir(t, filepath.Join(other, "app"))
	testutil.Git(t, f.lib, "worktree", "add", "--quiet", "--detach", filepath.Join(other, "lib"), "origin/main")
	res = byRepo(f.new(NewOptions{Name: "other", Repos: []string{"app", "lib"}}).Repos)
	if r := res["app"]; r.Outcome != Skipped || !strings.Contains(r.Reason, "isn't a worktree") {
		t.Errorf("plain folder: %+v", r)
	}
	if r := res["lib"]; r.Outcome != Skipped || !strings.Contains(r.Reason, "detached HEAD") {
		t.Errorf("detached: %+v", r)
	}
	third := filepath.Join(f.tasks, "third")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "--force", filepath.Join(third, "app"), "legacy-branch")
	if r := f.new(NewOptions{Name: "third", Repos: []string{"app"}}).Repos[0]; r.Outcome != Failed || !strings.Contains(r.Reason, "not adopted: branch legacy-branch of app belongs to task legacy") {
		t.Errorf("recorded elsewhere: %+v", r)
	}
}

func TestNewInitFailure(t *testing.T) {
	f := newFixture(t, "init = [\"echo boom; exit 3\"]\n") // appended to [repos.lib]
	var out bytes.Buffer
	r := f.new(NewOptions{Name: "t1", Repos: []string{"lib"}, Stdio: Stdio{Out: &out}}).Repos[0]
	if r.Outcome != Ready || !r.Failed() || r.InitError == "" || r.InitHint != "cd "+r.Path+" && mh repo init" {
		t.Errorf("result %+v", r)
	}
	if !strings.Contains(out.String(), "boom") {
		t.Errorf("init output %q", out.String())
	}
	if tf, _ := Load(filepath.Join(f.tasks, "t1")); len(tf.Worktrees) != 1 {
		t.Error("a worktree whose init failed wasn't recorded")
	}
}

func TestAddRepoAndWorktree(t *testing.T) {
	f := newFixture(t, "slow_init = true\n") // lib is slow
	ctx := context.Background()
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	e := f.entry("t1")

	r, err := AddRepo(ctx, f.c, e, "lib", Stdio{Out: &bytes.Buffer{}})
	if err != nil || r.Outcome != Ready || r.Branch != "t1" {
		t.Fatalf("add-repo: %+v, %v", r, err)
	}
	if _, err := AddRepo(ctx, f.c, e, "zzz", Stdio{}); err == nil {
		t.Error("add-repo of an unknown repo worked")
	}

	testutil.Commit(t, filepath.Join(e.Dir, "app"), "x.txt", "x\n", "task work")
	e = f.entry("t1")
	r, err = AddWorktree(ctx, f.c, e, WorktreeOptions{Repo: "app", Name: "step-2"}, Stdio{Out: &bytes.Buffer{}})
	if err != nil || r.Outcome != Ready || r.Dir != "app-step-2" || r.Branch != "t1-step-2" || r.Base != "t1" {
		t.Fatalf("add-worktree: %+v, %v", r, err)
	}
	if got, want := testutil.Git(t, r.Path, "rev-parse", "HEAD"), testutil.Git(t, filepath.Join(e.Dir, "app"), "rev-parse", "HEAD"); got != want {
		t.Error("add-worktree didn't branch from the task branch")
	}
	r, err = AddWorktree(ctx, f.c, e, WorktreeOptions{Repo: "app", Name: "alt", Branch: "custom", Base: "origin/main"}, Stdio{Out: &bytes.Buffer{}})
	if err != nil || r.Outcome != Ready || r.Branch != "custom" || r.Base != "origin/main" {
		t.Errorf("add-worktree --branch --base: %+v, %v", r, err)
	}
	// Re-using the task's own branch is refused by the guard.
	r, _ = AddWorktree(ctx, f.c, f.entry("t1"), WorktreeOptions{Repo: "app", Name: "dup", Branch: "t1"}, Stdio{})
	if r.Outcome != Failed || !strings.Contains(r.Reason, "already used by this task's worktree app") {
		t.Errorf("same branch: %+v", r)
	}
	if _, err := AddWorktree(ctx, f.c, e, WorktreeOptions{Repo: "lib", Name: "x"}, Stdio{}); err == nil || !strings.Contains(err.Error(), "slow_init") {
		t.Errorf("slow_init: %v", err)
	}
	tf, _ := Load(e.Dir)
	var dirs []string
	for _, w := range tf.Worktrees {
		dirs = append(dirs, w.Dir)
	}
	if !slices.Equal(dirs, []string{"app", "lib", "app-step-2", "app-alt"}) {
		t.Errorf("recorded %v", dirs)
	}

	// No recorded worktree for the repo: branch from the template, base origin/<default>.
	f.new(NewOptions{Name: "t2", Repos: []string{"lib"}})
	r, err = AddWorktree(ctx, f.c, f.entry("t2"), WorktreeOptions{Repo: "app", Name: "s1"}, Stdio{Out: &bytes.Buffer{}})
	if err != nil || r.Branch != "t2-s1" || r.Base != "origin/main" {
		t.Errorf("unrecorded repo: %+v, %v", r, err)
	}

	// Unmanaged tasks are refused.
	legacy := filepath.Join(f.tasks, "legacy")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "legacy", filepath.Join(legacy, "app"), "origin/main")
	if _, err := AddRepo(ctx, f.c, f.entry("legacy"), "lib", Stdio{}); err == nil || !strings.Contains(err.Error(), "isn't managed") {
		t.Errorf("unmanaged: %v", err)
	}
}

func TestAddIssuesConcurrently(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "t1", Issues: []string{"ABC-1"}})
	e := f.entry("t1")
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := AddIssues(e, []string{fmt.Sprintf("ABC-1%02d", i)}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	added, _, err := AddIssues(e, []string{"ABC-1", "ABC-2"})
	if err != nil || !slices.Equal(added, []string{"ABC-2"}) {
		t.Errorf("added %v, %v", added, err)
	}
	if tf, _ := Load(e.Dir); len(tf.Issues) != 22 {
		t.Errorf("issues %v", tf.Issues)
	}
	// task.created, then one issues.added per call that added something.
	if evs := logged(t, e.Dir); len(evs) != 22 || evs[21].Seq != 22 {
		t.Errorf("%d events", len(evs))
	}
}

func TestFind(t *testing.T) {
	f := newFixture(t, "")
	ctx := context.Background()
	f.new(NewOptions{Name: "t1", Issues: []string{"ABC-1"}})
	f.new(NewOptions{Name: "t2"})
	inT2 := filepath.Join(f.tasks, "t2")
	for _, tc := range []struct{ hint, cwd, want, err string }{
		{"t1", inT2, "t1", ""}, // a hint wins over cwd
		{"abc-1", "", "t1", ""},
		{"", inT2, "t2", ""},
		{"", f.env.Root, "", "not inside a task folder"},
		{"zzz", inT2, "", `no task matches "zzz"`},
	} {
		e, err := Find(ctx, f.c, tc.hint, tc.cwd)
		switch {
		case tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)):
			t.Errorf("Find(%q, %q) error %v; want %q", tc.hint, tc.cwd, err, tc.err)
		case tc.err == "" && (err != nil || e.Name != tc.want):
			t.Errorf("Find(%q, %q) = %v, %v; want %s", tc.hint, tc.cwd, e, err, tc.want)
		}
	}
}

func TestNames(t *testing.T) {
	for name, ok := range map[string]bool{"fix-foo": true, "1.x_y": true, "Fix": false, "-x": false, "a/b": false, "": false, ".x": false} {
		if err := ValidateName(name); (err == nil) != ok {
			t.Errorf("ValidateName(%q) = %v", name, err)
		}
	}
	c := &config.Config{Tracker: config.Tracker{IDPattern: "[A-Z][A-Z0-9]+-[0-9]+", URLTemplate: "https://t.example/ws/issue/{id}"}}
	for src, want := range map[string]string{
		"ABC-12":                            "ABC-12",
		" abc-12 ":                          "ABC-12",
		"https://t.example/ws/issue/ABC-12": "ABC-12",
		"https://t.example/ws/issue/abc-12/fix-it":   "ABC-12",
		"https://t.example/ws/issue/ABC-12?x=1#c":    "ABC-12",
		"https://t.example/ws/issue/ABC-12 and more": "",
		"https://other.example/ws/issue/ABC-12":      "",
		"see ABC-12":                                 "",
		"ABC-12 ABC-13":                              "",
		"":                                           "",
	} {
		if got, _ := IssueFromSource(c, src); got != want {
			t.Errorf("IssueFromSource(%q) = %q; want %q", src, got, want)
		}
	}
	ids, err := NormalizeIssues(c, []string{"abc-1", "ABC-1", "x-2"})
	if err == nil {
		t.Errorf("NormalizeIssues accepted x-2: %v", ids)
	}
	if ids, err = NormalizeIssues(c, []string{"abc-1", "ABC-1", "DEF-2"}); err != nil || !slices.Equal(ids, []string{"ABC-1", "DEF-2"}) {
		t.Errorf("NormalizeIssues = %v, %v", ids, err)
	}
}

func TestNewAfterWorktreeDeleted(t *testing.T) {
	f := newFixture(t, "")
	res := f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	if err := os.RemoveAll(res.Repos[0].Path); err != nil {
		t.Fatal(err)
	}
	r := f.new(NewOptions{Name: "t1", Repos: []string{"app"}}).Repos[0]
	if r.Outcome != Ready || !r.Reused || r.Branch != "t1" {
		t.Errorf("re-run after rm: %+v", r)
	}
	if tf, _ := Load(res.Dir); len(tf.Worktrees) != 1 {
		t.Errorf("records %+v", tf.Worktrees)
	}
}

func TestAddWorktreeExistingFolder(t *testing.T) {
	f := newFixture(t, "")
	ctx := context.Background()
	f.new(NewOptions{Name: "t1", Repos: []string{"app"}})
	opts := WorktreeOptions{Repo: "app", Name: "s1"}
	if r, err := AddWorktree(ctx, f.c, f.entry("t1"), opts, Stdio{Out: &bytes.Buffer{}}); err != nil || r.Outcome != Ready {
		t.Fatalf("first: %+v, %v", r, err)
	}
	// The same request again is a no-op; a different branch for that folder fails.
	if r, _ := AddWorktree(ctx, f.c, f.entry("t1"), opts, Stdio{}); r.Outcome != Skipped || r.Failed() {
		t.Errorf("again: %+v", r)
	}
	opts.Branch = "other"
	if r, _ := AddWorktree(ctx, f.c, f.entry("t1"), opts, Stdio{}); r.Outcome != Failed || !strings.Contains(r.Reason, "already set up on branch t1-s1, not other") {
		t.Errorf("other branch: %+v", r)
	}
	// An unrecorded worktree on another branch isn't adopted by add-worktree.
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "bar", filepath.Join(f.tasks, "t1", "app-s3"), "origin/main")
	r, _ := AddWorktree(ctx, f.c, f.entry("t1"), WorktreeOptions{Repo: "app", Name: "s3", Branch: "foo"}, Stdio{})
	if r.Outcome != Failed || !strings.Contains(r.Reason, "on branch bar, not foo") {
		t.Errorf("unrecorded other branch: %+v", r)
	}
	// A folder recorded for another repo isn't "already set up" for this one.
	writeFile(t, filepath.Join(filepath.Dir(f.env.ConfigFile), "config.d", "zz.toml"),
		"[repos.app-s1]\npath = \""+testutil.Clone(t, testutil.Origin(t))+"\"\n")
	f.reload()
	r, err := AddRepo(ctx, f.c, f.entry("t1"), "app-s1", Stdio{})
	if err != nil || r.Outcome != Skipped || !strings.Contains(r.Reason, "already holds a worktree of app") {
		t.Errorf("other repo's folder: %+v, %v", r, err)
	}
	// A plain folder in the way fails add-worktree, which promises a new worktree.
	mkdir(t, filepath.Join(f.tasks, "t1", "app-s2"))
	if r, _ := AddWorktree(ctx, f.c, f.entry("t1"), WorktreeOptions{Repo: "app", Name: "s2"}, Stdio{}); r.Outcome != Failed {
		t.Errorf("plain folder: %+v", r)
	}
}

func TestSymlinkedTasksDir(t *testing.T) {
	e := testutil.Env(t)
	real := filepath.Join(e.Root, "real-tasks")
	mkdir(t, real)
	tasks := filepath.Join(e.Root, "tasks")
	if err := os.Symlink(real, tasks); err != nil {
		t.Fatal(err)
	}
	app := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\n")
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	c, ctx := l.Config, context.Background()
	res, err := New(ctx, l, NewOptions{Name: "t1", Repos: []string{"app"}, Stdio: Stdio{Out: &bytes.Buffer{}}})
	if err != nil || res.Failed() || res.Dir != filepath.Join(real, "t1") {
		t.Fatalf("New: %+v, %v", res, err)
	}
	// Re-running must recognize its own records through the symlink.
	res, _ = New(ctx, l, NewOptions{Name: "t1", Repos: []string{"app"}})
	if r := res.Repos[0]; r.Outcome != Skipped || r.Reason != alreadySetUp {
		t.Errorf("re-run: %+v", r)
	}
	e1, err := Find(ctx, c, "", filepath.Join(tasks, "t1", "app"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := AddWorktree(ctx, c, e1, WorktreeOptions{Repo: "app", Name: "s1", Branch: "t1"}, Stdio{})
	if err != nil || r.Outcome != Failed || !strings.Contains(r.Reason, "this task's worktree app") {
		t.Errorf("own branch through symlink: %+v, %v", r, err)
	}
}
