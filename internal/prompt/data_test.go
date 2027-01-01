package prompt

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestNewData(t *testing.T) {
	e := testutil.Env(t)
	testutil.SetProfile(t, e, "models.reviewer=gemini-x", "builder.model=claude-sonnet-9")
	tasks := filepath.Join(e.Root, "tasks")
	main := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, `[paths]
tasks_dir = "`+tasks+`"
[identity]
display_name = "Pat"
[roles.reviewer]
timeout = "45m"
[repos.app]
path = "`+main+`"
slow_init = true
[repos.gh]
path = "`+filepath.Join(e.Root, "missing")+`"
kind = "github"
stacking = "gh-stack"
`)
	taskDir := filepath.Join(tasks, "fix-foo")
	writeFile(t, task.FilePath(taskDir), `schema = 4
name = "fix-foo"
issues = ["ABC-12"]
source = "see ABC-12"
[[worktrees]]
dir = "app"
repo = "app"
branch = "fix-foo"
base = "origin/main"
[[worktrees]]
dir = "gone"
repo = "gone"
branch = "fix-foo"
base = "origin/main"
[[branches]]
repo = "app"
branch = "fix-foo-api"
base = "fix-foo"
[[branches]]
repo = "app"
branch = "fix-foo-ui"
base = "fix-foo-api"
[roles.coordinator]
harness = "claude-code"
`)
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := task.Resolve(context.Background(), l.Config, "fix-foo", "")
	if err != nil {
		t.Fatal(err)
	}

	d := NewData(context.Background(), l, Input{Role: RoleBuilder, Version: "v1", Step: 2, Cwd: "/x", Resolution: res})
	if d.Harness != "claude-code" || d.Models.Builder != "sonnet" || d.Models.Explorer != "opus" ||
		d.Builder != (Agent{"builder", "claude-code", "claude-sonnet-9", "subagent", "mh agent run builder", "2h"}) ||
		d.Explorer != (Agent{"explorer", "claude-code", "opus", "subagent", "mh agent run explorer", "30m"}) ||
		d.Reviewer != (Agent{"reviewer", "agy", "gemini-x", "process", "mh agent run reviewer", "45m"}) || d.Identity.DisplayName != "Pat" || d.Step != 2 {
		t.Errorf("data %+v", d)
	}
	if d.Resolution.Status != "found" || d.Resolution.Cwd != "/x" || len(d.Resolution.Matches) != 1 {
		t.Errorf("resolution %+v", d.Resolution)
	}
	wantRepos := []Repo{
		{Name: "app", Label: "app", Path: main, Kind: "git", DefaultBranch: "main", Delivery: "merge",
			MergeStyle: "squash", Stacking: "manual", FinalReview: true, SlowInit: true, Scoping: true},
		{Name: "gh", Label: "gh", Path: filepath.Join(e.Root, "missing"), Kind: "github", Delivery: "pr", MergeStyle: "squash", Stacking: "gh-stack", Scoping: true},
	}
	if len(d.Repos) != 2 || d.Repos[0] != wantRepos[0] || d.Repos[1] != wantRepos[1] {
		t.Errorf("repos %+v", d.Repos)
	}
	tk := d.Task
	if tk == nil || tk.Dir != taskDir || tk.Playbook != "coordinated" || tk.Source != "see ABC-12" || len(tk.Worktrees) != 2 {
		t.Fatalf("task %+v", tk)
	}
	if w := tk.Worktrees[0]; w != (Worktree{Dir: "app", Path: filepath.Join(taskDir, "app"), Repo: "app", Branch: "fix-foo",
		Base: "origin/main", Delivery: "merge", DefaultBranch: "main", Stacking: "manual", SlowInit: true,
		Branches: "`fix-foo-api` from `fix-foo`, `fix-foo-ui` from `fix-foo-api`"}) {
		t.Errorf("worktree %+v", w)
	}
	if w := tk.Worktrees[1]; w.Delivery != "" || w.Stacking != "" || w.DefaultBranch != "" || w.Branches != "" {
		t.Errorf("unregistered repo's worktree %+v", w)
	}

	if d := NewData(context.Background(), l, Input{Role: RoleReviewer}); d.Harness != "agy" || d.Task != nil || d.Resolution.Status != "none" {
		t.Errorf("reviewer without a lookup: %+v", d)
	}
}

// What a review records about its pull requests gets into the facts of each role.
func TestNewDataOfReview(t *testing.T) {
	e := testutil.Env(t)
	const sha = "4f2c9e1a7b3d5f60718293a4b5c6d7e8f9012345"
	writeFile(t, e.ConfigFile, "[tracker]\nkind = \"linear\"\n[repos.app]\npath = \""+testutil.Clone(t, testutil.Origin(t))+"\"\n")
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeFile(t, task.FilePath(dir), `schema = 5
type = "review"
name = "review-app-12"
[[worktrees]]
dir = "app-pr-12"
repo = "app"
pr = 12
head = "`+sha+`"
[roles.coordinator]
harness = "claude-code"
`)
	f, err := task.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	res := &task.Resolution{Status: task.Found, Matches: []*task.Match{{Name: "x", Entry: &task.Entry{Name: "x", Dir: dir, File: f}}}}
	for _, role := range []string{RoleCoordinator, RoleExplorer, RoleReviewer, RoleTaskSummary} {
		d := NewData(context.Background(), l, Input{Role: role, Resolution: res})
		if role == RoleCoordinator {
			d.Phase = PhaseAll
		}
		want := Worktree{Dir: "app-pr-12", Path: filepath.Join(dir, "app-pr-12"), Repo: "app", PR: 12, Head: sha, Delivery: "merge", DefaultBranch: "main", Stacking: "manual"}
		if d.Task == nil || len(d.Task.Worktrees) != 1 || d.Task.Worktrees[0] != want {
			t.Fatalf("task %+v, want the worktree %+v", d.Task, want)
		}
		out := render(t, d)
		facts := out[strings.LastIndex(out, "## Facts"):]
		if !strings.Contains(facts, "#12 ") || !strings.Contains(facts, "recorded at `"+sha+"`") || strings.Contains(facts, "linear") {
			t.Errorf("%s:\n%s", role, facts)
		}
	}
}

func TestNewDataPlaybook(t *testing.T) {
	testutil.Env(t)
	tasktypetest.Register(t)
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for content, want := range map[string]string{
		"type = \"survey\"\n":                          "solo",
		"type = \"survey\"\nplaybook = \"recorded\"\n": "recorded",
		"type = \"development\"\n":                     "coordinated",
	} {
		dir := t.TempDir()
		writeFile(t, task.FilePath(dir), "schema = 5\n"+content+"[roles.coordinator]\nharness = \"claude-code\"\n")
		f, err := task.Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		res := &task.Resolution{Status: task.Found, Matches: []*task.Match{{Name: "x", Entry: &task.Entry{Name: "x", Dir: dir, File: f}}}}
		if d := NewData(context.Background(), l, Input{Role: RoleCoordinator, Resolution: res}); d.Task == nil || d.Task.Playbook != want || d.Type != f.TaskType() {
			t.Errorf("%q: type %v, task %+v, want playbook %s", content, d.Type, d.Task, want)
		}
	}
}

func TestNewDataGitHubIssues(t *testing.T) {
	testutil.Env(t)
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ issues, want []string }{
		{nil, nil},
		{[]string{"ABC-12"}, nil},
		{[]string{"acme/widgets#12"}, []string{"acme/widgets#12"}},
		{[]string{"acme/widgets#12", "ABC-12", "Acme/tools.go#3"}, []string{"acme/widgets#12", "Acme/tools.go#3"}},
	} {
		entry := &task.Entry{File: &task.File{Name: "fix-foo", Issues: tc.issues}}
		res := &task.Resolution{Status: task.Found, Matches: []*task.Match{{Name: "fix-foo", Entry: entry}}}
		d := NewData(context.Background(), l, Input{Role: RoleCoordinator, Resolution: res})
		if d.Task == nil || !slices.Equal(d.Task.Issues, tc.issues) || !slices.Equal(d.Task.GitHubIssues, tc.want) {
			t.Errorf("issues %q: task %+v, want GitHub issues %q", tc.issues, d.Task, tc.want)
		}
	}
}

func TestSetTrackers(t *testing.T) {
	c := &config.Config{
		Tracker: config.Tracker{Kind: "linear", DefaultTeam: "ABC", IDPattern: "ABC-[0-9]+", URLTemplate: "https://linear.app/acme/issue/{id}"},
		Trackers: map[string]*config.Tracker{
			"github": {Kind: "none", IDPattern: "GH-[0-9]+"},
			"issues": {Kind: "github", DefaultRepo: "acme/app"},
			"other":  {Kind: "linear", IDPattern: "XY-[0-9]+"},
			"more":   {Kind: "linear", IDPattern: "Z-[0-9]+"},
		},
		Repos: map[string]*config.Repo{"app": {}, "lib": {Tracker: "github"}, "docs": {Tracker: "issues"}, "web": {Tracker: "other"}},
	}
	byDefault := Tracker{Name: "default", Kind: "linear", DefaultTeam: "ABC", IDPattern: "ABC-[0-9]+", URLTemplate: "https://linear.app/acme/issue/{id}"}
	github := Tracker{Name: "github", Kind: "none", IDPattern: "GH-[0-9]+"}
	issues := Tracker{Name: "issues", Kind: "github", DefaultRepo: "acme/app"}
	other := Tracker{Name: "other", Kind: "linear", IDPattern: "XY-[0-9]+"}
	more := Tracker{Name: "more", Kind: "linear", IDPattern: "Z-[0-9]+"}
	from := func(tr Tracker, from string, mixed ...string) Tracker {
		tr.From, tr.Mixed = from, mixed
		return tr
	}
	worktrees := func(repos ...string) *task.File {
		f := &task.File{}
		for _, r := range repos {
			f.Worktrees = append(f.Worktrees, task.Worktree{Repo: r})
		}
		return f
	}
	chosen := worktrees("lib")
	chosen.Tracker = "other"
	review := worktrees("web")
	review.Type = tasktype.Review.Name
	for _, tc := range []struct {
		name   string
		file   *task.File
		want   Tracker
		others []Tracker
	}{
		{"no task", nil, from(byDefault, task.TrackerFromDefault), []Tracker{issues, more, other}},
		{"a repo without a tracker", worktrees("app"), from(byDefault, task.TrackerFromDefault), []Tracker{issues, more, other}},
		{"a repo on kind none", worktrees("lib"), from(github, task.TrackerFromRepos), []Tracker{byDefault, issues, more, other}},
		{"a repo on kind github", worktrees("docs"), from(issues, task.TrackerFromRepos), []Tracker{byDefault, more, other}},
		{"repos that differ", worktrees("web", "lib"), from(byDefault, task.TrackerFromDefault, "github", "other"), []Tracker{issues, more, other}},
		{"chosen", chosen, from(other, task.TrackerFromTask), []Tracker{byDefault, issues, more}},
		{"a type without a tracker", review, Tracker{Kind: "none"}, nil},
	} {
		d := &Data{}
		d.setTrackers(c, nil) // as NewData does before it has the task
		d.setTrackers(c, tc.file)
		if !reflect.DeepEqual(d.Tracker, tc.want) || !reflect.DeepEqual(d.OtherTrackers, tc.others) {
			t.Errorf("%s: %+v, others %+v\nwant %+v, others %+v", tc.name, d.Tracker, d.OtherTrackers, tc.want, tc.others)
		}
	}
}

func TestScopingAndSkippedRepos(t *testing.T) {
	d := Data{
		Repos: []Repo{
			{Name: "a", Scoping: true},
			{Name: "b", Scoping: false},
			{Name: "c", Scoping: true},
			{Name: "d", Scoping: false},
		},
	}
	scoping := d.ScopingRepos()
	if len(scoping) != 2 || scoping[0].Name != "a" || scoping[1].Name != "c" {
		t.Errorf("ScopingRepos = %+v", scoping)
	}
	skipped := d.SkippedRepos()
	if len(skipped) != 2 || skipped[0].Name != "b" || skipped[1].Name != "d" {
		t.Errorf("SkippedRepos = %+v", skipped)
	}
}
