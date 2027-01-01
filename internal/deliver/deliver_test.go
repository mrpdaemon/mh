package deliver

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// fixture is task t1 with a worktree of app, which is delivered by merge.
type fixture struct {
	*testing.T
	config, tasks  string
	origin, app    string
	taskDir, wt    string
	base, reviewed string // the base commit, and HEAD of the worktree
}

var fixtureTemplate testutil.Template[*fixture]

func newFixture(t *testing.T) *fixture {
	t.Helper()
	built, c := fixtureTemplate.Copy(t, func() *fixture { return buildFixture(t) })
	return built.copied(t, c)
}

// copied is the fixture of a test that got copy c of f.
func (f *fixture) copied(t *testing.T, c *testutil.Copy) *fixture {
	return &fixture{T: t, config: c.Env.ConfigFile, tasks: c.Path(f.tasks), origin: c.Path(f.origin), app: c.Path(f.app),
		taskDir: c.Path(f.taskDir), wt: c.Path(f.wt), base: f.base, reviewed: f.reviewed}
}

func buildFixture(t *testing.T) *fixture {
	t.Helper()
	e := testutil.Env(t)
	f := &fixture{T: t, config: e.ConfigFile, tasks: filepath.Join(e.Root, "tasks"), origin: testutil.Origin(t)}
	f.app = testutil.Clone(t, f.origin)
	f.configure("")
	f.newTask("t1", "app")
	f.taskDir = filepath.Join(f.tasks, "t1")
	f.wt = filepath.Join(f.taskDir, "app")
	f.base = f.git("rev-parse", "HEAD")
	return f
}

// configure writes the config, with extra keys for repo app and what follows it.
func (f *fixture) configure(extra string) {
	f.Helper()
	f.write(f.config, "[paths]\ntasks_dir = \""+f.tasks+"\"\n[repos.app]\npath = \""+f.app+"\"\n"+extra)
}

func (f *fixture) load() *config.Loaded {
	f.Helper()
	l, err := config.Load(f.Context(), config.Options{})
	if err != nil {
		f.Fatal(err)
	}
	return l
}

func (f *fixture) newTask(name string, repos ...string) {
	f.Helper()
	if _, err := task.New(f.Context(), f.load(), task.NewOptions{Name: name, Repos: repos, Stdio: task.Stdio{Out: &bytes.Buffer{}}}); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) write(path, content string) {
	f.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) git(args ...string) string {
	f.Helper()
	return testutil.Git(f, f.wt, args...)
}

// work commits two steps in the worktree.
func (f *fixture) work() {
	f.Helper()
	testutil.Commit(f, f.wt, "work.txt", "one\n", "Step 1\n\nWhy it's needed.")
	f.reviewed = testutil.Commit(f, f.wt, "work.txt", "one\ntwo\n", "Step 2")
}

// review records a final review of the worktree heads.
func (f *fixture) review(name, failure string, heads map[string]agentrun.WorktreeHead) {
	f.Helper()
	f.record(agentrun.Record{Role: "reviewer", Out: filepath.Join(f.taskDir, "notes", name), Finished: time.Now(), Failure: failure, Warnings: []string{"w"}, Worktrees: heads})
}

func (f *fixture) record(rec agentrun.Record) {
	f.Helper()
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(rec); err != nil {
		f.Fatal(err)
	}
	f.write(agentrun.StatePaths(f.taskDir, rec.Out).Record, buf.String())
}

// begin logs that a subagent of the harness process pid begins the final review,
// and finish that it's done, having begun with head.
func (f *fixture) begin(pid int) {
	f.Helper()
	f.event(events.RunStarted, events.RunStartedData{Role: "reviewer", RunAs: config.RunSubagent, Out: filepath.Join(f.taskDir, "notes", "final-review.md"), PID: pid})
}

func (f *fixture) finish(head string) {
	f.Helper()
	out := filepath.Join(f.taskDir, "notes", "final-review.md")
	f.record(agentrun.Record{Role: "reviewer", RunAs: config.RunSubagent, Out: out, Finished: time.Now(), Worktrees: map[string]agentrun.WorktreeHead{"app": {Head: head}}})
	f.event(events.RunFinished, events.RunFinishedData{Out: out})
}

func (f *fixture) reviewHead(head string, dirty bool) {
	f.Helper()
	f.review("final-review.md", "", map[string]agentrun.WorktreeHead{"app": {Head: head, Dirty: dirty}})
}

// upstream pushes a commit by someone else to origin/main and returns its ID.
func (f *fixture) upstream(file string) string {
	f.Helper()
	other := testutil.Clone(f, f.origin)
	id := testutil.Commit(f, other, file, "theirs\n", "Upstream")
	testutil.Git(f, other, "push", "--quiet", "origin", "main")
	return id
}

func (f *fixture) land(sha string) {
	f.Helper()
	if err := landing.Append(f.taskDir, landing.Record{Repo: "app", Worktree: "app", SHA: sha, Landed: time.Now()}); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) preview(repos ...string) *Report {
	f.Helper()
	c := f.load().Config
	e, err := task.Find(f.Context(), c, "t1", "")
	if err != nil {
		f.Fatal(err)
	}
	rep, err := Preview(f.Context(), c, e, repos)
	if err != nil {
		f.Fatal(err)
	}
	return rep
}

// one previews app only.
func (f *fixture) one() *Repo {
	f.Helper()
	rep := f.preview("app")
	if len(rep.Repos) != 1 {
		f.Fatalf("%d repos", len(rep.Repos))
	}
	return rep.Repos[0]
}

func checks(r *Repo) []string {
	out := []string{}
	for _, p := range r.Problems {
		out = append(out, p.Check)
	}
	return out
}

func TestPreview(t *testing.T) {
	f := newFixture(t)
	f.work()
	f.reviewHead(f.reviewed, false)
	r := f.one()
	if len(r.Problems) != 0 || r.AlreadyLanded || r.ByPR || len(r.Warnings) != 0 {
		t.Errorf("problems %+v, already landed %v, warnings %q", r.Problems, r.AlreadyLanded, r.Warnings)
	}
	if r.Worktree != "app" || r.Branch != "t1" || r.Head != f.reviewed || r.DefaultBranch != "main" || r.Ahead != 2 || r.Behind != 0 ||
		r.Delivery != "merge" || r.MergeStyle != "squash" || !r.Required {
		t.Errorf("got %+v", r)
	}
	if len(r.Commits) != 2 || r.Commits[0].Message != "Step 1\n\nWhy it's needed." || r.Commits[1].SHA != f.reviewed {
		t.Errorf("commits %+v", r.Commits)
	}
	if len(r.Files) != 1 || r.Files[0].Path != "work.txt" || *r.Files[0].Added != 2 || *r.Files[0].Deleted != 0 {
		t.Errorf("files %+v", r.Files)
	}
	if rv := r.Review; rv == nil || rv.Out != "notes/final-review.md" || rv.Head != f.reviewed || !rv.CoversHead || !slices.Equal(rv.Warnings, []string{"w"}) {
		t.Errorf("review %+v", rv)
	}

	// Squashed and rebased after the review.
	theirs := f.upstream("theirs.txt")
	f.git("reset", "--quiet", "--soft", f.base)
	f.git("commit", "--quiet", "-m", "Both steps")
	f.git("fetch", "--quiet", "origin")
	f.git("rebase", "--quiet", "origin/main")
	r = f.one()
	if len(r.Problems) != 0 || !r.Review.CoversHead || r.Review.Head != f.reviewed || len(r.Commits) != 1 || r.Target != theirs {
		t.Errorf("squashed and rebased: problems %+v, review %+v, commits %+v", r.Problems, r.Review, r.Commits)
	}
}

func TestProblems(t *testing.T) {
	for _, tc := range []struct {
		name string
		prep func(f *fixture) // after two commits and a final review of them
		want []string
		msg  string // part of the last problem
	}{
		{"unmanaged", func(f *fixture) {
			if err := os.RemoveAll(filepath.Join(f.taskDir, ".mh")); err != nil {
				f.Fatal(err)
			}
		}, []string{CheckRepo}, "isn't managed by mh"},
		{"broken task.toml", func(f *fixture) { f.write(task.FilePath(f.taskDir), "not toml [") }, []string{CheckRepo}, "task.toml"},
		{"not configured", func(f *fixture) {
			f.write(f.config, "[paths]\ntasks_dir = \""+f.tasks+"\"\n")
		}, []string{CheckRepo}, "isn't configured"},

		{"no main worktree", func(f *fixture) {
			f.git("worktree", "move", f.wt, f.wt+"-step")
			f.write(task.FilePath(f.taskDir), strings.Replace(read(f, task.FilePath(f.taskDir)), `dir = "app"`, `dir = "app-step"`, 1))
		}, []string{CheckWorktree}, "--worktree: app-step"},
		{"worktree is gone", func(f *fixture) { testutil.Git(f, f.app, "worktree", "remove", f.wt) }, []string{CheckWorktree}, "missing"},
		{"plain folder", func(f *fixture) {
			testutil.Git(f, f.app, "worktree", "remove", f.wt)
			f.write(filepath.Join(f.wt, "x"), "x")
		}, []string{CheckWorktree}, "isn't a git worktree"},
		{"another checkout's worktree", func(f *fixture) {
			testutil.Git(f, f.app, "worktree", "remove", f.wt)
			testutil.Git(f, testutil.Clone(f, f.origin), "worktree", "add", "--quiet", "-b", "t1", f.wt)
		}, []string{CheckWorktree}, "belongs to the checkout at"},
		{"unborn HEAD", func(f *fixture) { f.git("symbolic-ref", "HEAD", "refs/heads/none") }, []string{CheckWorktree}, "can't read HEAD"},
		{"uncommitted changes", func(f *fixture) { f.write(filepath.Join(f.wt, "new.txt"), "x") }, []string{CheckWorktree}, "uncommitted changes"},

		{"fetch", func(f *fixture) { f.git("remote", "set-url", "origin", f.origin+"-gone") }, []string{CheckFetch}, "old"},
		{"no such default branch", func(f *fixture) { f.configure("default_branch = \"trunk\"\n") }, []string{CheckFetch}, "trunk couldn't be fetched"},
		{"no such default branch, squashed after the review", func(f *fixture) {
			f.git("reset", "--quiet", "--soft", f.base)
			f.git("commit", "--quiet", "-m", "Both steps")
			f.configure("default_branch = \"trunk\"\n")
		}, []string{CheckFetch}, "trunk couldn't be fetched"},
		{"default branch isn't tracked", func(f *fixture) {
			f.git("config", "remote.origin.fetch", "+refs/heads/other:refs/remotes/origin/other")
			f.git("update-ref", "-d", "refs/remotes/origin/main")
		}, []string{CheckFetch}, "missing after a fetch"},
		{"landings", func(f *fixture) { f.write(filepath.Join(f.taskDir, ".mh", landing.FileName), "not toml [") }, []string{CheckLandings}, landing.FileName},
		{"landings, with HEAD landed", func(f *fixture) {
			f.git("push", "--quiet", "origin", "HEAD:main")
			f.write(filepath.Join(f.taskDir, ".mh", landing.FileName), "not toml [")
		}, []string{CheckLandings}, landing.FileName},
		{"nothing to land", func(f *fixture) { f.git("reset", "--quiet", "--hard", f.base) }, []string{CheckNothing}, "already in origin/main"},
		{"nothing to land, and behind", func(f *fixture) {
			f.git("reset", "--quiet", "--hard", f.base)
			f.upstream("theirs.txt")
		}, []string{CheckNothing}, ""},
		{"base is gone", func(f *fixture) {
			f.write(task.FilePath(f.taskDir), strings.Replace(read(f, task.FilePath(f.taskDir)), f.base, strings.Repeat("ab", 20), 1))
			f.git("push", "--quiet", "origin", "HEAD:main")
		}, []string{CheckNothing}, "no landing is recorded"},

		{"moved", func(f *fixture) { f.upstream("theirs.txt") }, []string{CheckFastForward}, "main moved from "},
		{"unrelated history", func(f *fixture) {
			f.git("checkout", "--quiet", "--orphan", "root")
			f.git("commit", "--quiet", "-m", "Root")
		}, []string{CheckFastForward, CheckFinalReview}, ""},
		{"merge commit", func(f *fixture) {
			f.upstream("theirs.txt")
			f.git("fetch", "--quiet", "origin")
			f.git("merge", "--quiet", "--no-edit", "origin/main")
		}, []string{CheckMergeCommit}, "squash or rebase"},

		{"no review", func(f *fixture) { remove(f, agentrun.StatePaths(f.taskDir, "final-review.md").Record) }, []string{CheckFinalReview}, "no final review"},
		{"review running", func(f *fixture) {
			pid, _ := testutil.Sleeper(f)
			f.event(events.RunStarted, events.RunStartedData{Role: "reviewer", Out: filepath.Join(f.taskDir, "notes", "final-review.md"), PID: pid})
		}, []string{CheckFinalReview}, "still running"},
		{"review by a subagent isn't finished", func(f *fixture) {
			pid, _ := testutil.Sleeper(f)
			f.begin(pid)
		}, []string{CheckFinalReview}, "the final review notes/final-review.md has begun, but the reviewer hasn't handed in its findings; wait for it, or run the review again if it's gone"},
		{"review by a subagent never finished", func(f *fixture) {
			pid, stop := testutil.Sleeper(f)
			stop()
			f.begin(pid)
		}, []string{CheckFinalReview}, "didn't finish (interrupted); run a final review of HEAD"},
		{"fix after a review by a subagent began", func(f *fixture) {
			pid, _ := testutil.Sleeper(f)
			f.begin(pid)
			testutil.Commit(f, f.wt, "work.txt", "one\n2\n", "Fix")
			f.finish(f.reviewed)
		}, []string{CheckFinalReview}, "isn't the same change"},
		{"review waiting", func(f *fixture) {
			pid, _ := testutil.Sleeper(f)
			f.event(events.RunWaiting, events.RunWaitingData{Role: "reviewer", Out: filepath.Join(f.taskDir, "notes", "final-review.md"), Service: "llama", Reason: events.WaitPlace, PID: pid})
		}, []string{CheckFinalReview}, "final-review.md is still waiting for llama; wait for it"},
		{"review failed", func(f *fixture) { f.review("final-review-2.md", "exit status 1", nil) }, []string{CheckFinalReview}, "didn't finish (failed)"},
		{"review without heads", func(f *fixture) { f.review("final-review.md", "", nil) }, []string{CheckFinalReview}, "doesn't know which commit"},
		{"review of another worktree", func(f *fixture) {
			f.review("final-review.md", "", map[string]agentrun.WorktreeHead{"app-step": {Head: f.reviewed}})
		}, []string{CheckFinalReview}, "doesn't know which commit"},
		{"review with uncommitted changes", func(f *fixture) { f.reviewHead(f.reviewed, true) }, []string{CheckFinalReview}, "had uncommitted changes"},
		{"fix after the review", func(f *fixture) { testutil.Commit(f, f.wt, "work.txt", "one\n2\n", "Fix") }, []string{CheckFinalReview}, "isn't the same change"},
		{"reviewed commit is gone", func(f *fixture) { f.reviewHead(strings.Repeat("ab", 20), false) }, []string{CheckFinalReview}, "can't compare"},
		{"unreadable review", func(f *fixture) {
			f.event(events.RunFinished, events.RunFinishedData{Out: filepath.Join(f.taskDir, "notes", "final-review.md")})
			f.write(agentrun.StatePaths(f.taskDir, "final-review.md").Record, "not toml [")
		}, []string{CheckFinalReview}, "can't be read"},

		{"several", func(f *fixture) {
			f.upstream("theirs.txt")
			f.git("commit", "--quiet", "--allow-empty", "-m", "Empty")
			f.git("merge", "--quiet", "--no-ff", "--no-edit", "-m", "Merge", f.git("commit-tree", "-p", f.base, "-m", "Side", f.base+"^{tree}"))
			f.write(filepath.Join(f.wt, "new.txt"), "x")
			f.write(filepath.Join(f.taskDir, ".mh", landing.FileName), "not toml [")
			f.reviewHead(f.reviewed, true)
		}, []string{CheckWorktree, CheckLandings, CheckFastForward, CheckMergeCommit, CheckFinalReview}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.work()
			f.reviewHead(f.reviewed, false)
			tc.prep(f)
			r := f.one()
			if got := checks(r); !slices.Equal(got, tc.want) {
				t.Fatalf("problems %+v, want %q", r.Problems, tc.want)
			}
			if last := r.Problems[len(r.Problems)-1].Message; !strings.Contains(last, tc.msg) {
				t.Errorf("message %q lacks %q", last, tc.msg)
			}
			if r.Commits == nil || r.Files == nil || r.Landings == nil || r.AlreadyLanded {
				t.Errorf("got %+v", r)
			}
		})
	}
}

func TestSubagentReviewCovers(t *testing.T) {
	f := newFixture(t)
	f.work()
	pid, _ := testutil.Sleeper(t)
	f.begin(pid)
	f.finish(f.reviewed)
	if r := f.one(); len(r.Problems) != 0 || !r.Review.CoversHead || r.Review.RunAs != config.RunSubagent {
		t.Errorf("problems %+v, review %+v", r.Problems, r.Review)
	}
}

func (f *fixture) event(typ string, data any) {
	f.Helper()
	ev, err := events.New("t1", typ, data)
	if err == nil {
		err = events.Append(f.taskDir, ev)
	}
	if err != nil {
		f.Fatal(err)
	}
}

func read(t testing.TB, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func remove(t testing.TB, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func TestFailedFetchShowsLocalRefs(t *testing.T) {
	f := newFixture(t)
	f.work()
	f.git("remote", "set-url", "origin", f.origin+"-gone")
	if r := f.one(); len(r.Commits) != 2 || len(r.Files) != 1 || r.Ahead != 2 {
		t.Errorf("got %+v", r)
	}
}

func TestReviewNotRequired(t *testing.T) {
	f := newFixture(t)
	f.work()
	f.configure("final_review = false\n")
	if r := f.one(); r.Required || len(r.Problems) != 0 || r.Review != nil {
		t.Errorf("without a review: %+v", r)
	}
	f.reviewHead(f.base, false)
	if r := f.one(); len(r.Problems) != 0 || r.Review == nil || r.Review.CoversHead {
		t.Errorf("review of another commit: problems %+v, review %+v", r.Problems, r.Review)
	}
	f.event(events.RunFinished, events.RunFinishedData{Out: filepath.Join(f.taskDir, "notes", "final-review.md")})
	f.write(agentrun.StatePaths(f.taskDir, "final-review.md").Record, "not toml [")
	if r := f.one(); len(r.Problems) != 0 || len(r.Warnings) != 1 {
		t.Errorf("unreadable review: problems %+v, warnings %q", r.Problems, r.Warnings)
	}
}

func TestAlreadyLanded(t *testing.T) {
	f := newFixture(t)
	f.work()
	f.git("push", "--quiet", "origin", "HEAD:main")
	f.upstream("theirs.txt")
	check := func(what string, landings int) {
		t.Helper()
		r := f.one()
		if !r.AlreadyLanded || !r.inTarget || len(r.Problems) != 0 || len(r.Commits) != 0 || r.Behind != 1 || len(r.Landings) != landings {
			t.Errorf("%s: %+v", what, r)
		}
	}
	check("without a record", 0)
	f.land(f.reviewed)
	check("with one", 1)

	// Another landing from the same worktree.
	f.git("rebase", "--quiet", "origin/main")
	next := testutil.Commit(t, f.wt, "more.txt", "more\n", "More")
	f.reviewHead(next, false)
	if r := f.one(); r.AlreadyLanded || len(r.Problems) != 0 || len(r.Commits) != 1 || len(r.Landings) != 1 {
		t.Errorf("second landing: %+v", r)
	}
}

func TestPreviewRepos(t *testing.T) {
	f := newFixture(t)
	lib, docs := testutil.Clone(t, testutil.Origin(t)), testutil.Clone(t, testutil.Origin(t))
	f.configure("[repos.lib]\npath = \"" + lib + "\"\ndelivery = \"pr\"\n[repos.docs]\npath = \"" + docs + "\"\n")
	f.newTask("t1", "lib")

	names := func(rep *Report) (out []string) {
		for _, r := range rep.Repos {
			out = append(out, r.Repo)
		}
		return out
	}
	rep := f.preview()
	if rep.Task != "t1" || !slices.Equal(names(rep), []string{"app", "lib"}) || rep.Repos[0].ByPR || !rep.Repos[1].ByPR {
		t.Errorf("all repos: %q", names(rep))
	}
	rep = f.preview("docs", "lib", "docs", "nope")
	if !slices.Equal(names(rep), []string{"docs", "lib", "nope"}) {
		t.Errorf("chosen repos: %q", names(rep))
	}
	for _, i := range []int{0, 2} {
		if r := rep.Repos[i]; r.ByPR || !slices.Equal(checks(r), []string{CheckRepo}) || !strings.Contains(r.Problems[0].Message, "t1 has no worktree of repo") {
			t.Errorf("%s: %+v", r.Repo, r.Problems)
		}
	}
}

func TestInspectWorktree(t *testing.T) {
	f := newFixture(t)
	f.work()
	step := filepath.Join(f.taskDir, "app-step")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "t1-step", step, "t1~1")
	c := f.load().Config
	e, err := task.Find(t.Context(), c, "t1", "")
	if err != nil {
		t.Fatal(err)
	}
	in := task.Describe(t.Context(), c, e)
	r, err := inspect(t.Context(), c, in, "app", "app-step")
	if err != nil || r.Worktree != "app-step" || r.Branch != "t1-step" || len(r.Commits) != 1 || len(r.Problems) != 0 {
		t.Errorf("%+v, %v", r, err)
	}
	if r, err = inspect(t.Context(), c, in, "app", "nope"); err != nil || !slices.Equal(checks(r), []string{CheckWorktree}) || !strings.Contains(r.Problems[0].Message, "app, app-step") {
		t.Errorf("%+v, %v", r, err)
	}
}

// state is everything that a preview must leave alone.
func (f *fixture) state() map[string]string {
	f.Helper()
	s := map[string]string{
		"remote": testutil.Git(f, f.origin, "for-each-ref"),
		"heads":  testutil.Git(f, f.app, "for-each-ref", "refs/heads", "refs/tags", "refs/stash"),
		"config": testutil.Git(f, f.app, "config", "--list", "--local"),
		"main":   testutil.Git(f, f.app, "rev-parse", "HEAD"),
		"status": testutil.Git(f, f.app, "status", "--porcelain"),
	}
	err := filepath.WalkDir(f.taskDir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			s[path] = read(f, path)
		}
		return err
	})
	if err != nil {
		f.Fatal(err)
	}
	return s
}

func (f *fixture) wantState(before map[string]string) {
	f.Helper()
	if after := f.state(); !reflect.DeepEqual(before, after) {
		f.Errorf("before: %v\nafter: %v", before, after)
	}
}

func TestPreviewOnlyFetches(t *testing.T) {
	f := newFixture(t)
	f.work()
	f.reviewHead(f.reviewed, false)
	theirs := f.upstream("theirs.txt")
	testutil.Git(t, f.origin, "tag", "v1", "main")
	testutil.Git(t, f.origin, "tag", "main", f.base)
	testutil.Git(t, f.origin, "branch", "other", f.base)

	before := f.state()
	if got := checks(f.one()); !slices.Equal(got, []string{CheckFastForward}) {
		t.Errorf("problems %q", got)
	}
	f.wantState(before)
	remotes := testutil.Git(t, f.app, "for-each-ref", "--format=%(refname) %(objectname)", "refs/remotes")
	if want := "refs/remotes/origin/HEAD " + theirs + "\nrefs/remotes/origin/main " + theirs; remotes != want {
		t.Errorf("remote-tracking refs:\n%s\nwant:\n%s", remotes, want)
	}
}

func TestPreviewCancelled(t *testing.T) {
	f := newFixture(t)
	c := f.load().Config
	e, err := task.Find(t.Context(), c, "t1", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if rep, err := Preview(ctx, c, e, nil); err == nil {
		t.Errorf("got %+v", rep)
	}
}
