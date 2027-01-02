package deliver

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/status"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// syncFixture is task t1 with a stack of three PRs in acme/app on a fake GitHub. Each layer
// has two commits and its own worktree.
type syncFixture struct {
	*testing.T
	hub         *fakegh.Hub
	root        string
	origin, app string
	dir         string
	pr          map[string]int    // by branch
	old         map[string]string // the tips that were pushed
}

var syncLayers = []string{"t1", "t1-api", "t1-ui"}

var syncTemplate testutil.Template[*syncFixture]

func newSyncFixture(t *testing.T, stacked bool) *syncFixture {
	t.Helper()
	built, c := syncTemplate.Copy(t, func() *syncFixture {
		return syncFixtureWith(t, false, func(f *syncFixture, name string) {
			base := syncLayers[slices.Index(syncLayers, "t1-"+name)-1]
			if _, err := task.AddWorktree(t.Context(), f.config(), f.entry(), task.WorktreeOptions{Repo: "app", Name: name, Base: base}, task.Stdio{Out: &bytes.Buffer{}}); err != nil {
				t.Fatal(err)
			}
		})
	})
	f := &syncFixture{T: t, hub: c.Hub, root: c.Env.Root, origin: c.Path(built.origin), app: c.Path(built.app),
		dir: c.Path(built.dir), pr: maps.Clone(built.pr), old: maps.Clone(built.old)}
	if stacked {
		f.stack()
	}
	return f
}

func syncFixtureWith(t *testing.T, stacked bool, add func(f *syncFixture, name string)) *syncFixture {
	t.Helper()
	e := testutil.Env(t)
	f := &syncFixture{T: t, hub: testutil.FakeGH(t), root: e.Root, origin: testutil.OriginFor(t, "acme", "app"),
		dir: filepath.Join(e.Root, "tasks", "t1"), pr: map[string]int{}, old: map[string]string{}}
	f.app = testutil.Clone(t, f.origin)
	other := testutil.Clone(t, testutil.Origin(t))
	if err := os.WriteFile(e.ConfigFile, []byte("[paths]\ntasks_dir = \""+filepath.Dir(f.dir)+"\"\n[repos.app]\npath = \""+f.app+"\"\nkind = \"github\"\n"+
		"[repos.lib]\npath = \""+other+"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := config.Load(t.Context(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := task.New(t.Context(), l, task.NewOptions{Name: "t1", Repos: []string{"app", "lib"}, Stdio: task.Stdio{Out: &bytes.Buffer{}}}); err != nil {
		t.Fatal(err)
	}
	base := "main"
	for i, b := range syncLayers {
		if i > 0 {
			add(f, strings.TrimPrefix(b, "t1-"))
		}
		wt := f.wt(b)
		testutil.Commit(t, wt, b+".txt", "one\n", b+" one")
		f.old[b] = testutil.Commit(t, wt, b+".txt", "one\ntwo\n", b+" two")
		f.hub.Push(wt, b)
		f.pr[b] = f.hub.Open(f.origin, b, base)
		base = b
	}
	if stacked {
		f.stack()
	}
	return f
}

func (f *syncFixture) stack() {
	f.Helper()
	f.hub.Stack(f.pr["t1"], f.pr["t1-api"], f.pr["t1-ui"])
}

// wt is the worktree that has the branch checked out, or else the main one.
func (f *syncFixture) wt(branch string) string {
	if dir := filepath.Join(f.dir, "app"+strings.TrimPrefix(branch, "t1")); branch != "t1" {
		if _, err := os.Stat(dir); err == nil {
			return dir
		}
	}
	return filepath.Join(f.dir, "app")
}

func (f *syncFixture) config() *config.Config {
	f.Helper()
	l, err := config.Load(f.Context(), config.Options{})
	if err != nil {
		f.Fatal(err)
	}
	return l.Config
}

func (f *syncFixture) entry() *task.Entry {
	f.Helper()
	e, err := task.Find(f.Context(), f.config(), "t1", "")
	if err != nil {
		f.Fatal(err)
	}
	return e
}

func (f *syncFixture) status(how status.Lookup) *status.Status {
	f.Helper()
	return status.Describe(f.Context(), f.config(), f.entry(), how, time.Now())
}

func (f *syncFixture) tip(branch string) string {
	f.Helper()
	return testutil.Git(f, f.app, "rev-parse", "refs/heads/"+branch)
}

func (f *syncFixture) head(branch string) (head string) {
	f.Helper()
	f.hub.Edit(f.pr[branch], func(pr *fakegh.PR) { head = pr.Head })
	return head
}

func (f *syncFixture) sync(repos ...string) *SyncReport {
	f.Helper()
	rep, err := Sync(f.Context(), f.config(), f.entry(), repos)
	if err != nil {
		f.Fatal(err)
	}
	return rep
}

// target is where the branch is on origin, or its PR's head if it's gone there.
func (f *syncFixture) target(branch string) string {
	f.Helper()
	if at := testutil.Git(f, f.origin, "for-each-ref", "--format=%(objectname)", "refs/heads/"+branch); at != "" {
		return at
	}
	return f.head(branch)
}

// want syncs and compares the results of the three layers, except for those given as "".
// Only moved ones may change: to their target, with a clean worktree.
func (f *syncFixture) want(results ...string) map[string]*SyncedBranch {
	f.Helper()
	before := map[string]string{}
	for _, b := range syncLayers {
		before[b] = f.tip(b)
	}
	logged := len(f.moves())
	rep := f.sync()
	var got []string
	by := map[string]*SyncedBranch{}
	moved := 0
	for _, b := range rep.Branches {
		got = append(got, b.Result)
		by[b.Branch] = b
		at := before[b.Branch]
		if b.Result == SyncMoved {
			moved++
			at = f.target(b.Branch)
			if b.From != before[b.Branch] || b.To != at {
				f.Errorf("%s: from %s to %s, want %s to %s", b.Branch, b.From, b.To, before[b.Branch], at)
			}
			if reflog := testutil.Git(f, f.app, "rev-parse", b.Branch+"@{1}"); reflog != b.From {
				f.Errorf("%s: the reflog has %s before the move, want %s", b.Branch, reflog, b.From)
			}
			if b.Worktree != "" {
				if s := testutil.Git(f, filepath.Join(f.dir, b.Worktree), "status", "--porcelain"); s != "" {
					f.Errorf("%s isn't clean after the move:\n%s", b.Worktree, s)
				}
			}
		} else if b.From != "" || b.To != "" {
			f.Errorf("%s: %+v has a move", b.Branch, b)
		}
		if (b.Result == SyncRefused) != (b.Reason != "") && b.Result != SyncNone {
			f.Errorf("%s: %s with reason %q", b.Branch, b.Result, b.Reason)
		}
		if tip := f.tip(b.Branch); tip != at {
			f.Errorf("%s: %s, but it's at %s, want %s", b.Branch, b.Result, tip, at)
		}
	}
	if !slices.EqualFunc(got, results, func(g, w string) bool { return w == "" || g == w }) || len(rep.Warnings) > 0 {
		for _, b := range rep.Branches {
			f.Logf("%+v", b)
		}
		f.Fatalf("results %q, want %q; warnings %q", got, results, rep.Warnings)
	}
	if n := len(f.moves()) - logged; n != moved {
		f.Errorf("%d moves logged, want %d", n, moved)
	}
	return by
}

func (f *syncFixture) moves() (all []events.BranchMovedData) {
	f.Helper()
	log, err := events.Read(f.dir, 0)
	if err != nil {
		f.Fatal(err)
	}
	for _, ev := range log.Events {
		var d events.BranchMovedData
		if ev.Type == events.BranchMoved {
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				f.Fatal(err)
			}
			all = append(all, d)
		}
	}
	return all
}

// upstream changes the layers' lines on main, so that no content shows what was merged.
func (f *syncFixture) upstream() {
	f.Helper()
	other := testutil.Clone(f, f.origin)
	for _, b := range syncLayers {
		testutil.Commit(f, other, b+".txt", "later\n", "Later")
	}
	testutil.Git(f, other, "push", "--quiet", "origin", "HEAD:main")
}

// archive tries it without --force, and returns the problems.
func (f *syncFixture) archive() []string {
	f.Helper()
	res, err := task.Archive(f.Context(), f.config(), f.entry(), task.TeardownOptions{PRs: func(q task.PRQuery) landing.PRs {
		if q.Main != f.app {
			return nil
		}
		return github.Evidence(github.Run, github.Offer{Main: q.Main, Branches: q.Branches, Warn: q.Warn})
	}})
	if err != nil {
		f.Fatal(err)
	}
	if !res.Refused && len(res.Errors) > 0 {
		f.Errorf("archive: %q", res.Errors)
	}
	return res.Problems
}

func (f *syncFixture) archives() {
	f.Helper()
	if problems := f.archive(); len(problems) > 0 {
		f.Errorf("archive refuses: %q", problems)
	}
}

func (f *syncFixture) fetch(args ...string) {
	f.Helper()
	testutil.Git(f, f.app, append([]string{"fetch", "--quiet", "origin"}, args...)...)
}

// GitHub rebases both upper layers when the bottom one is merged.
func TestSyncAfterMerge(t *testing.T) {
	for name, before := range map[string]func(f *syncFixture){
		"stale":   func(*syncFixture) {},
		"fetched": func(f *syncFixture) { f.fetch() },
	} {
		t.Run(name, func(t *testing.T) {
			f := newSyncFixture(t, true)
			f.hub.SquashMerge(f.pr["t1"])
			before(f)
			by := f.want(SyncCurrent, SyncMoved, SyncMoved)
			if pr := by["t1-ui"].PR; pr == nil || pr.Number != f.pr["t1-ui"] || pr.State != github.Open || pr.Head != f.head("t1-ui") {
				t.Errorf("PR %+v", pr)
			}
			if by["t1"].PR.State != github.Merged || by["t1-api"].Note != "" || by["t1-ui"].Note != "" {
				t.Errorf("%+v", by)
			}
			want := []events.BranchMovedData{
				{Repo: "app", Branch: "t1-api", From: f.old["t1-api"], To: f.head("t1-api"), Number: f.pr["t1-api"]},
				{Repo: "app", Branch: "t1-ui", From: f.old["t1-ui"], To: f.head("t1-ui"), Number: f.pr["t1-ui"]}}
			if got := f.moves(); !slices.Equal(got, want) {
				t.Errorf("logged %+v, want %+v", got, want)
			}
			f.want(SyncCurrent, SyncCurrent, SyncCurrent)
			f.archives()
		})
	}
}

// One lookup is for all branches, and what it found serves mh task status too.
func TestSyncRequests(t *testing.T) {
	f := newSyncFixture(t, true)
	f.hub.SquashMerge(f.pr["t1"])
	for i := 1; i <= 2; i++ {
		f.sync()
		if n := len(f.hub.Requests()); n != i {
			t.Fatalf("%d requests after %d runs", n, i)
		}
	}
	if s := f.status(status.LookupStale); len(s.PRs) != 3 || len(f.hub.Requests()) != 2 {
		t.Errorf("status shows %d PRs after %d requests", len(s.PRs), len(f.hub.Requests()))
	}
	if n := len(f.moves()); n != 2 {
		t.Errorf("%d moves", n)
	}
}

// GitHub deletes each branch once it's merged, so only the heads that mh recorded for a PR
// count. A remote-tracking ref that's still there from before doesn't.
func TestSyncBranchesDeleted(t *testing.T) {
	for _, recorded := range []bool{true, false} {
		for _, pruned := range []bool{true, false} {
			t.Run(fmt.Sprintf("recorded %v, pruned %v", recorded, pruned), func(t *testing.T) {
				f := newSyncFixture(t, true)
				f.hub.DeleteBranches()
				if recorded {
					f.status(status.LookupAlways)
				}
				for _, b := range syncLayers {
					f.hub.SquashMerge(f.pr[b])
				}
				f.upstream()
				f.status(status.LookupAlways) // the cache only has the last heads now, so the old ones are in pr.changed
				refs := 3
				if pruned {
					f.fetch("--prune")
					refs = 0
				}
				if out := testutil.Git(t, f.app, "for-each-ref", "refs/remotes/origin/t1*"); len(strings.Fields(out)) != 3*refs {
					t.Fatalf("remote-tracking refs: %s", out)
				}
				if pruned {
					if problems := f.archive(); len(problems) != 2 || !strings.HasSuffix(problems[0],
						"was merged without some of them; mh task sync moves a branch that's from before a rebase of its pull request") {
						t.Errorf("archive before the sync: %q", problems)
					}
				}
				if !recorded {
					s := f.want(SyncCurrent, SyncRefused, SyncRefused)["t1-api"]
					if want := cantTell(4, f.pr["t1-api"]); s.Reason != want || len(s.Commits) != 4 || s.Command != "" { // with those of t1
						t.Errorf("%+v, want %s", s, want)
					}
					return
				}
				f.want(SyncCurrent, SyncMoved, SyncMoved)
				f.archives()
			})
		}
	}
}

// A commit pushed after the merge is nowhere on GitHub once the branch is deleted.
func TestSyncPushedAfterMerge(t *testing.T) {
	for _, seen := range []bool{true, false} { // the merged head, by this clone
		t.Run(fmt.Sprintf("seen %v", seen), func(t *testing.T) {
			f := newSyncFixture(t, true)
			f.status(status.LookupAlways)
			if !seen {
				f.replace("t1")
			}
			f.hub.SquashMerge(f.pr["t1"])
			wt := f.wt("t1")
			testutil.Git(t, wt, "commit", "--quiet", "--amend", "-m", "Amended")
			testutil.Git(t, wt, "push", "--quiet", "--force", "origin", "t1")
			testutil.Git(t, f.origin, "update-ref", "-d", "refs/heads/t1")
			if s := f.want(SyncRefused, "", "")["t1"]; s.Reason != "1 commit was never in pull request #1, as far as mh knows" || s.Commits[0].SHA != f.tip("t1") {
				t.Errorf("%+v", s)
			}
		})
	}
}

// Neither state stops a sync, which is what gets such a task ready to archive.
func TestSyncFrozenOrWindingDown(t *testing.T) {
	for name, mark := range map[string]func(f *syncFixture) error{
		"frozen": func(f *syncFixture) error {
			_, err := task.Freeze(f.dir, "t1", "", time.Now())
			return err
		},
		"winding down": func(f *syncFixture) error {
			_, err := task.SetWindDown(f.dir, "t1", time.Now())
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSyncFixture(t, true)
			f.hub.SquashMerge(f.pr["t1"])
			if err := mark(f); err != nil {
				t.Fatal(err)
			}
			if task.CheckWindDown(f.dir, "t1") == nil {
				t.Fatal("the task isn't marked")
			}
			f.want(SyncCurrent, SyncMoved, SyncMoved)
			f.archives()
		})
	}
}

// Without origin/<default>, the history that all branches share isn't told from the branch's own.
func TestSyncNoDefaultBranch(t *testing.T) {
	f := newSyncFixture(t, true)
	path := os.Getenv("MH_CONFIG")
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const kind = "kind = \"github\"\n"
	if err := os.WriteFile(path, []byte(strings.Replace(string(text), kind, kind+"default_branch = \"nope\"\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	wt := f.wt("t1")
	testutil.Git(t, wt, "reset", "--quiet", "--hard", "HEAD~2")
	testutil.Commit(t, wt, "x.txt", "x\n", "X")
	s := f.want(SyncRefused, SyncCurrent, SyncCurrent)["t1"]
	if want := "mh can't tell which commits are the branch's own, since there's no origin/nope; check default_branch of repo app"; s.Reason != want || s.Command != "" || len(s.Commits) != 1 {
		t.Errorf("%+v, want %s", s, want)
	}
}

func TestSyncTwoMerges(t *testing.T) {
	f := newSyncFixture(t, true)
	f.hub.SquashMerge(f.pr["t1"])
	f.hub.SquashMerge(f.pr["t1-api"])
	f.want(SyncCurrent, SyncMoved, SyncMoved)
	f.hub.SquashMerge(f.pr["t1-ui"])
	f.upstream()
	f.want(SyncCurrent, SyncCurrent, SyncCurrent)
	f.archives()
}

func TestSyncFastForward(t *testing.T) {
	f := newSyncFixture(t, true)
	other := testutil.Clone(t, f.origin)
	testutil.Git(t, other, "switch", "--quiet", "t1-ui")
	testutil.Commit(t, other, "review.txt", "fixed\n", "Apply a suggestion")
	f.hub.Push(other, "t1-ui")
	testutil.Commit(t, f.wt("t1-api"), "more.txt", "more\n", "Not pushed yet")
	f.want(SyncCurrent, SyncAhead, SyncMoved)
	if _, err := os.Stat(filepath.Join(f.wt("t1-ui"), "review.txt")); err != nil {
		t.Error(err)
	}
	testutil.Git(t, f.wt("t1-api"), "push", "--quiet", "origin", "t1-api")
	f.archives()
}

// A file that the move changes has a new time but the same content.
func TestSyncTouchedFile(t *testing.T) {
	f := newSyncFixture(t, true)
	other := testutil.Clone(t, f.origin)
	testutil.Git(t, other, "switch", "--quiet", "t1-ui")
	testutil.Commit(t, other, "t1-ui.txt", "fixed\n", "Apply a suggestion")
	f.hub.Push(other, "t1-ui")
	wt := f.wt("t1-ui")
	path := filepath.Join(wt, "t1-ui.txt")
	testutil.Git(t, wt, "update-index", "--refresh") // the fixture is a copy, with new times for all files
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if stale := testutil.Git(t, wt, "diff-files", "--name-only"); stale != "t1-ui.txt" {
		t.Fatalf("the index has old times for %q", stale)
	}
	f.want(SyncCurrent, SyncCurrent, SyncMoved)
	if text, err := os.ReadFile(path); err != nil || string(text) != "fixed\n" {
		t.Errorf("the file has %q, %v", text, err)
	}
}

// A commit that was never pushed stays on the branch, and the command from the refusal puts
// it on the new head.
func TestSyncLocalCommit(t *testing.T) {
	for _, fetched := range []bool{false, true} {
		t.Run(fmt.Sprintf("fetched %v", fetched), func(t *testing.T) {
			f := newSyncFixture(t, true)
			wt := f.wt("t1-api")
			first := testutil.Commit(t, wt, "local.txt", "local\n", "Local")
			local := testutil.Commit(t, wt, "local.txt", "local\ntoo\n", "Local too")
			f.hub.SquashMerge(f.pr["t1"])
			if fetched {
				f.fetch()
			}
			s := f.want(SyncCurrent, SyncRefused, SyncMoved)["t1-api"]
			if f.tip("t1-api") != local || len(s.Commits) != 2 || s.Commits[0].SHA != first || s.Commits[1].SHA != local {
				t.Errorf("commits %+v", s.Commits)
			}
			if want := "2 commits were never on origin/t1-api, as far as mh knows"; s.Reason != want {
				t.Errorf("reason %q, want %q", s.Reason, want)
			}
			if want := "git rebase --onto " + f.head("t1-api") + " " + f.old["t1-api"] + " t1-api"; s.Command != want {
				t.Fatalf("command %q, want %q", s.Command, want)
			}
			testutil.Git(t, wt, strings.Fields(s.Command)[1:]...)
			f.want(SyncCurrent, SyncAhead, SyncCurrent)
			if log := testutil.Git(t, wt, "log", "--format=%s", f.head("t1-api")+"..HEAD"); log != "Local too\nLocal" {
				t.Errorf("rebased: %q", log)
			}
		})
	}
	t.Run("a merge", func(t *testing.T) {
		f := newSyncFixture(t, true)
		wt := f.wt("t1-api")
		testutil.Git(t, wt, "switch", "--quiet", "-c", "side")
		testutil.Commit(t, wt, "side.txt", "side\n", "Side")
		testutil.Git(t, wt, "switch", "--quiet", "t1-api")
		testutil.Git(t, wt, "merge", "--quiet", "--no-ff", "--no-edit", "side")
		f.hub.SquashMerge(f.pr["t1"])
		if s := f.want(SyncCurrent, SyncRefused, SyncMoved)["t1-api"]; len(s.Commits) != 2 || s.Command != "" {
			t.Errorf("%+v", s)
		}
	})
	t.Run("the same change", func(t *testing.T) { // patches aren't compared
		f := newSyncFixture(t, true)
		testutil.Git(t, f.wt("t1-api"), "commit", "--quiet", "--amend", "-m", "Another message")
		f.hub.SquashMerge(f.pr["t1"])
		f.want(SyncCurrent, SyncRefused, SyncMoved)
	})
}

// A layer that was at origin's commit, was rewritten, and isn't pushed gets no rebase command,
// which would put its commits on top of the ones that they replace.
func TestSyncRewritten(t *testing.T) {
	rewritten := func(f *syncFixture, branch string) string {
		return "it was rewritten here since it was at origin's commit " + short(f.old[branch]) +
			", and that isn't pushed; if the local version is the right one, run git push --force-with-lease --force-if-includes origin " + branch
	}
	check := func(f *syncFixture, s *SyncedBranch, commits int) {
		f.Helper()
		if want := rewritten(f, s.Branch); s.Reason != want || s.Command != "" || len(s.Commits) != commits {
			f.Errorf("%+v, want %s", s, want)
		}
	}
	t.Run("restacked", func(t *testing.T) {
		f := newSyncFixture(t, true)
		testutil.Commit(t, f.wt("t1"), "fix.txt", "fix\n", "Fix")
		testutil.Git(t, f.wt("t1-api"), "rebase", "--quiet", "t1")
		testutil.Git(t, f.wt("t1-ui"), "rebase", "--quiet", "--onto", "t1-api", f.old["t1-api"])
		by := f.want(SyncAhead, SyncRefused, SyncRefused)
		check(f, by["t1-api"], 3)
		check(f, by["t1-ui"], 5)

		testutil.Git(t, f.wt("t1"), "push", "--quiet", "origin", "t1")
		for _, b := range syncLayers[1:] {
			_, push, _ := strings.Cut(by[b].Reason, "run git ")
			testutil.Git(t, f.wt(b), strings.Fields(push)...)
		}
		f.want(SyncCurrent, SyncCurrent, SyncCurrent)
	})
	t.Run("amended", func(t *testing.T) {
		f := newSyncFixture(t, true)
		testutil.Git(t, f.wt("t1-ui"), "commit", "--quiet", "--amend", "-m", "Amended")
		check(f, f.want(SyncCurrent, SyncCurrent, SyncRefused)["t1-ui"], 1)
	})
	t.Run("rewritten from the default branch on", func(t *testing.T) {
		f := newSyncFixture(t, true)
		f.upstream()
		f.fetch("main")
		testutil.Git(t, f.wt("t1"), "reset", "--quiet", "--hard", "origin/main")
		testutil.Commit(t, f.wt("t1"), "x.txt", "x\n", "X")
		check(f, f.want(SyncRefused, SyncCurrent, SyncCurrent)["t1"], 1)
	})
	for _, gone := range []bool{false, true} { // there's nothing to push to, but no command either
		t.Run(fmt.Sprintf("merged, gone %v", gone), func(t *testing.T) {
			f := newSyncFixture(t, true)
			f.status(status.LookupAlways)
			if gone {
				f.hub.DeleteBranches()
			}
			f.hub.SquashMerge(f.pr["t1"])
			testutil.Git(t, f.wt("t1"), "commit", "--quiet", "--amend", "-m", "Amended")
			want := "1 commit was never on origin/t1, as far as mh knows"
			if gone {
				want = "1 commit was never in pull request #1, as far as mh knows"
			}
			if s := f.want(SyncRefused, "", "")["t1"]; s.Reason != want || s.Command != "" || len(s.Commits) != 1 {
				t.Errorf("%+v, want %s", s, want)
			}
		})
	}
}

func cantTell(commits, number int) string {
	if commits == 1 {
		return fmt.Sprintf("mh can't tell whether its commit was in pull request #%d", number)
	}
	return fmt.Sprintf("mh can't tell whether its %d commits were in pull request #%d", commits, number)
}

// replace rewrites a pushed branch and its PR, as someone else.
func (f *syncFixture) replace(branch string) {
	f.Helper()
	other := testutil.Clone(f, f.origin)
	testutil.Git(f, other, "switch", "--quiet", branch)
	testutil.Git(f, other, "commit", "--quiet", "--amend", "-m", "Rewritten")
	f.hub.Push(other, branch)
}

// The rows of the design's table, by number, for t1, whose PR is merged after setup. That
// leaves the branch on origin, or GitHub deletes it.
func TestSyncTable(t *testing.T) {
	const onOrigin, inPR = "1 commit was never on origin/t1, as far as mh knows", "1 commit was never in pull request #1, as far as mh knows"
	const landed, after = "it has no commits that aren't in origin/main", "it was begun after pull request #1 was merged"
	reset := func(to string) func(*syncFixture, string) {
		return func(f *syncFixture, wt string) { testutil.Git(f, wt, "reset", "--quiet", "--hard", to) }
	}
	commit := func(f *syncFixture, wt string) { testutil.Commit(f, wt, "x.txt", "x\n", "X") }
	for _, tc := range []struct {
		name                string
		setup, merged       func(f *syncFixture, wt string)
		result              string
		reason, reasonThere string // the second one if the branch is on origin, unless it's the same
		command             bool
	}{
		{name: "1 at the target", result: SyncCurrent},
		{name: "2 a commit more", result: SyncAhead, setup: commit},
		{name: "3 begun again on main, no commits", result: SyncNone, reason: landed, merged: reset("origin/main")},
		{name: "3 begun again before the merge, no commits", result: SyncNone, reason: landed, merged: reset("HEAD~2")},
		{name: "3 begun again on main, a commit", result: SyncNone, reason: after,
			merged: func(f *syncFixture, wt string) { reset("origin/main")(f, wt); commit(f, wt) }},
		{name: "4 a commit less", result: SyncMoved, setup: reset("HEAD~1")},
		{name: "6 replaced", result: SyncMoved, setup: func(f *syncFixture, _ string) { f.replace("t1") }},
		{name: "7 replaced, and a commit more", result: SyncRefused, reason: inPR, reasonThere: onOrigin, command: true,
			setup: func(f *syncFixture, wt string) { commit(f, wt); f.replace("t1") }},
		{name: "7 nothing known", result: SyncRefused, reason: cantTell(1, 1),
			setup: func(f *syncFixture, wt string) { reset("HEAD~2")(f, wt); commit(f, wt) }},
	} {
		for _, gone := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, gone %v", tc.name, gone), func(t *testing.T) {
				f := newSyncFixture(t, true)
				wt, reason := f.wt("t1"), tc.reason
				if gone {
					f.hub.DeleteBranches()
					f.status(status.LookupAlways) // which records the head
				} else if tc.reasonThere != "" {
					reason = tc.reasonThere
				}
				if tc.setup != nil {
					tc.setup(f, wt)
				}
				f.hub.SquashMerge(f.pr["t1"])
				if tc.merged != nil {
					f.fetch("main")
					tc.merged(f, wt)
				}
				command := ""
				if tc.command {
					command = "git rebase --onto " + f.head("t1") + " " + f.old["t1"] + " t1"
				}
				note := ""
				if tc.result == SyncAhead {
					note = sinceMerge(f, "t1")
				}
				if s := f.want(tc.result, "", "")["t1"]; s.Reason != reason || s.Command != command || s.Note != note {
					t.Errorf("%+v, want reason %q, command %q, note %q", s, reason, command, note)
				}
			})
		}
	}
	t.Run("5 no commits, and other work on the branch", func(t *testing.T) {
		f := newSyncFixture(t, true)
		f.hub.SquashMerge(f.pr["t1"])
		other := testutil.Clone(t, f.origin)
		testutil.Commit(t, other, "new.txt", "new\n", "New work")
		testutil.Git(t, other, "push", "--quiet", "--force", "origin", "HEAD:t1")
		f.upstream()
		f.fetch("main")
		reset("origin/main")(f, f.wt("t1"))
		if s := f.want(SyncNone, "", "")["t1"]; s.Reason != landed || s.Note != notOnBranch(f, "t1") {
			t.Errorf("%+v", s)
		}
	})
}

// A merged PR takes no more commits, so later ones need a new PR, whether they're pushed or not.
func TestSyncCommitAfterMerge(t *testing.T) {
	for _, gone := range []bool{false, true} {
		t.Run(fmt.Sprintf("gone %v", gone), func(t *testing.T) {
			f := newSyncFixture(t, true)
			if gone {
				f.hub.DeleteBranches()
			}
			f.hub.SquashMerge(f.pr["t1"])
			f.upstream() // so that a replay of what was merged would conflict
			wt := f.wt("t1")
			late := testutil.Commit(t, wt, "late.txt", "late\n", "Late")
			check := func(result, note string) {
				t.Helper()
				if s := f.want(result, "", "")["t1"]; s.Note != note {
					t.Errorf("%s with note %q, want %q", result, s.Note, note)
				}
			}
			check(SyncAhead, sinceMerge(f, "t1"))
			testutil.Git(t, wt, "push", "--quiet", "origin", "t1")
			check(SyncCurrent, sinceMerge(f, "t1"))
			testutil.Git(t, wt, "reset", "--quiet", "--hard", f.old["t1"])
			check(SyncMoved, sinceMerge(f, "t1"))

			// The prompt's command leaves only the new commit, for the new PR.
			testutil.Git(t, wt, "rebase", "--quiet", "--onto", "origin/main", f.head("t1"), "t1")
			if log := testutil.Git(t, wt, "log", "--format=%s", "origin/main..t1"); log != "Late" || f.tip("t1") == late {
				t.Errorf("rebased: %q", log)
			}
			testutil.Git(t, wt, "push", "--quiet", "--force-with-lease", "--force-if-includes", "origin", "t1")
			f.pr["t1"] = f.hub.Open(f.origin, "t1", "main")
			check(SyncCurrent, "")
		})
	}
	t.Run("landed since", func(t *testing.T) {
		f := newSyncFixture(t, true)
		f.hub.SquashMerge(f.pr["t1"])
		wt := f.wt("t1")
		testutil.Commit(t, wt, "late.txt", "late\n", "Late")
		other := testutil.Clone(t, f.origin)
		testutil.Git(t, other, "fetch", "--quiet", wt, "t1")
		testutil.Git(t, other, "merge", "--quiet", "--no-ff", "--no-edit", "FETCH_HEAD")
		testutil.Git(t, other, "push", "--quiet", "origin", "HEAD:main")
		if s := f.want(SyncAhead, "", "")["t1"]; s.Note != "" {
			t.Errorf("%q", s.Note)
		}
	})
}

func sinceMerge(f *syncFixture, branch string) string {
	return fmt.Sprintf("pull request #%d is merged and takes no more commits, so what the branch has on top of its head %s needs a new pull request, not a push", f.pr[branch], short(f.head(branch)))
}

func notOnBranch(f *syncFixture, branch string) string {
	return fmt.Sprintf("the head of pull request #%d isn't what's on origin/%s: GitHub hasn't caught up with a push or with its own rebase, or it's an older pull request of the same name", f.pr[branch], branch)
}

// What was pushed counts, not the head that GitHub names.
func TestSyncOtherHead(t *testing.T) {
	check := func(f *syncFixture, branch, result string) {
		f.Helper()
		results := []string{"", "", ""}
		results[slices.Index(syncLayers, branch)] = result
		if s := f.want(results...)[branch]; s.Note != notOnBranch(f, branch) || s.Reason != "" || s.Command != "" {
			f.Errorf("%+v", s)
		}
	}
	t.Run("reused name", func(t *testing.T) {
		f := newSyncFixture(t, true)
		f.hub.SquashMerge(f.pr["t1"])
		f.fetch("main")
		wt := f.wt("t1")
		testutil.Git(t, wt, "reset", "--quiet", "--hard", "origin/main")
		testutil.Commit(t, wt, "new.txt", "new\n", "New work")
		testutil.Git(t, wt, "push", "--quiet", "--force", "origin", "t1")
		check(f, "t1", SyncCurrent)
		testutil.Commit(t, wt, "more.txt", "more\n", "Not pushed")
		check(f, "t1", SyncAhead)
	})
	t.Run("before GitHub caught up", func(t *testing.T) {
		f := newSyncFixture(t, true)
		wt := f.wt("t1-ui")
		testutil.Git(t, wt, "commit", "--quiet", "--amend", "-m", "Amended")
		testutil.Git(t, wt, "push", "--quiet", "--force", "origin", "t1-ui")
		check(f, "t1-ui", SyncCurrent)
		testutil.Commit(t, wt, "more.txt", "more\n", "Not pushed")
		check(f, "t1-ui", SyncAhead)
		testutil.Git(t, wt, "reset", "--quiet", "--hard", f.old["t1-ui"])
		check(f, "t1-ui", SyncMoved)
		f.hub.Push(wt, "t1-ui")
		if s := f.want(SyncCurrent, SyncCurrent, SyncCurrent)["t1-ui"]; s.Note != "" {
			t.Errorf("once it has: %q", s.Note)
		}
	})
	t.Run("an open one without the branch", func(t *testing.T) {
		f := newSyncFixture(t, true)
		testutil.Git(t, f.origin, "update-ref", "-d", "refs/heads/t1-ui")
		if s := f.want(SyncCurrent, SyncCurrent, SyncRefused)["t1-ui"]; s.Reason != "pull request #3 is open, but origin has no branch t1-ui" {
			t.Errorf("%+v", s)
		}
	})
}

// Without a fetch, only a fast-forward to the PR's head moves a branch.
func TestSyncFetchFails(t *testing.T) {
	f := newSyncFixture(t, true)
	testutil.Git(t, f.wt("t1"), "reset", "--quiet", "--hard", "HEAD~1")
	f.hub.SquashMerge(f.pr["t1"])
	f.fetch()
	if err := os.Rename(f.origin, f.origin+"-away"); err != nil {
		t.Fatal(err)
	}
	rep := f.sync()
	var got []string
	for _, b := range rep.Branches {
		got = append(got, b.Result)
	}
	if want := []string{SyncMoved, SyncRefused, SyncRefused}; !slices.Equal(got, want) || len(rep.Warnings) != 1 {
		t.Errorf("%q, want %q; warnings %q", got, want, rep.Warnings)
	}
	if f.tip("t1") != f.old["t1"] || f.tip("t1-ui") != f.old["t1-ui"] {
		t.Error("the branches aren't where they should be")
	}
}

func TestSyncWithoutPR(t *testing.T) {
	f := newSyncFixture(t, false)
	f.hub.Close(f.pr["t1-ui"])
	wt := f.wt("t1-ui")
	testutil.Git(t, wt, "switch", "--quiet", "-c", "loose")
	rep := f.sync()
	var got []string
	for _, b := range rep.Branches {
		got = append(got, b.Branch+" "+b.Result+" "+b.Reason)
	}
	if want := []string{"t1 current ", "t1-api current ", "t1-ui none its pull request is closed", "loose none no pull request"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	testutil.Git(t, f.app, "branch", "--quiet", "-D", "t1-ui")
	if rep := f.sync(); len(rep.Branches) != 3 {
		t.Errorf("a deleted branch: %+v", rep.Branches)
	}
}

// Each case is about t1-ui, which would move otherwise.
func TestSyncRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(f *syncFixture, wt string) (undo func())
		want  string
	}{
		"dirty": {func(f *syncFixture, wt string) func() {
			testutil.Git(f, wt, "rm", "--quiet", "--cached", "t1-ui.txt")
			return func() { testutil.Git(f, wt, "reset", "--quiet") }
		}, "app-ui has uncommitted changes or untracked files; commit or remove them first"},
		"untracked": {func(f *syncFixture, wt string) func() {
			path := filepath.Join(wt, "notes.txt")
			if err := os.WriteFile(path, []byte("x\n"), 0o644); err != nil {
				f.Fatal(err)
			}
			return func() { _ = os.Remove(path) }
		}, "app-ui has uncommitted changes or untracked files; commit or remove them first"},
		"rebase": {func(f *syncFixture, wt string) func() {
			if exec.Command("git", "-C", wt, "rebase", "--quiet", "--force-rebase", "--exec", "false", "HEAD~1").Run() == nil {
				f.Fatal("the rebase didn't stop")
			}
			return func() { testutil.Git(f, wt, "rebase", "--abort") }
		}, "app-ui has an unfinished rebase; finish or abort it first"},
		"bisect": {func(f *syncFixture, wt string) func() {
			testutil.Git(f, wt, "bisect", "start")
			return func() { testutil.Git(f, wt, "bisect", "reset") }
		}, "app-ui has an unfinished bisect; finish or abort it first"},
		"builder": {func(f *syncFixture, wt string) func() {
			path := task.BuilderLockPath(f.dir, "app-ui")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				f.Fatal(err)
			}
			lock, ok, err := fsx.TryLock(path)
			if err != nil || !ok {
				f.Fatal(ok, err)
			}
			return func() { _ = lock.Close() }
		}, "a builder is running in app-ui; wait for it to end"},
		"outside": {func(f *syncFixture, wt string) func() {
			testutil.Git(f, wt, "switch", "--quiet", "--detach")
			testutil.Git(f, f.app, "worktree", "add", "--quiet", filepath.Join(f.root, "elsewhere"), "t1-ui")
			return func() {
				testutil.Git(f, f.app, "worktree", "remove", filepath.Join(f.root, "elsewhere"))
				testutil.Git(f, wt, "switch", "--quiet", "t1-ui")
			}
		}, "it's checked out in ROOT/elsewhere, outside the task"},
		"main checkout": {func(f *syncFixture, wt string) func() {
			testutil.Git(f, wt, "switch", "--quiet", "--detach")
			testutil.Git(f, f.app, "switch", "--quiet", "t1-ui")
			return func() {
				testutil.Git(f, f.app, "switch", "--quiet", "main")
				testutil.Git(f, wt, "switch", "--quiet", "t1-ui")
			}
		}, "it's checked out in APP, outside the task"},
		"twice": {func(f *syncFixture, wt string) func() {
			testutil.Git(f, f.app, "switch", "--quiet", "--ignore-other-worktrees", "t1-ui")
			return func() { testutil.Git(f, f.app, "switch", "--quiet", "main") }
		}, "several worktrees use the branch: APP, WT"},
		"folder gone": {func(f *syncFixture, wt string) func() {
			if err := os.RemoveAll(wt); err != nil {
				f.Fatal(err)
			}
			return func() { testutil.Git(f, f.app, "worktree", "prune") }
		}, "git still has it checked out in WT, which is gone; git worktree prune makes git forget that"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSyncFixture(t, true)
			f.hub.SquashMerge(f.pr["t1"])
			wt := f.wt("t1-ui")
			undo := tc.setup(f, wt)
			want := strings.NewReplacer("ROOT", f.root, "APP", f.app, "WT", wt).Replace(tc.want)
			if s := f.want(SyncCurrent, SyncMoved, SyncRefused)["t1-ui"]; s.Reason != want || len(s.Commits) > 0 {
				t.Errorf("%q, want %q", s.Reason, want)
			}
			undo()
			f.want(SyncCurrent, SyncCurrent, SyncMoved)
			f.archives()
		})
	}
}

// The layers share the worktree app, which has the top one checked out.
func TestSyncSharedWorktree(t *testing.T) {
	f := syncFixtureWith(t, true, func(f *syncFixture, name string) {
		if _, err := task.AddBranch(t.Context(), f.config(), f.entry(), task.BranchOptions{Repo: "app", Name: name}); err != nil {
			t.Fatal(err)
		}
	})
	f.hub.SquashMerge(f.pr["t1"])
	by := f.want(SyncCurrent, SyncMoved, SyncMoved)
	if by["t1-api"].Worktree != "" || by["t1-ui"].Worktree != "app" {
		t.Errorf("%+v, %+v", by["t1-api"], by["t1-ui"])
	}
	f.archives()
}

func TestSyncNote(t *testing.T) {
	note := func(low, up int, then string) string {
		return fmt.Sprintf("pull request #%d, the one below, is merged, but #%d doesn't have that merge yet; %s", low, up, then)
	}
	t.Run("before GitHub's rebase", func(t *testing.T) {
		f := newSyncFixture(t, false)
		f.hub.SquashMerge(f.pr["t1"]) // not a stack yet, so there's no rebase
		f.stack()
		f.hub.Edit(f.pr["t1-api"], func(pr *fakegh.PR) { pr.Base = "main" })
		by := f.want(SyncCurrent, SyncCurrent, SyncCurrent)
		if want := note(f.pr["t1"], f.pr["t1-api"], "GitHub usually rebases it within seconds, so run this again, and restack this branch if it still says so after a minute"); by["t1-api"].Note != want {
			t.Errorf("%q, want %q", by["t1-api"].Note, want)
		}
		if by["t1"].Note != "" || by["t1-ui"].Note != "" {
			t.Errorf("%+v, %+v", by["t1"], by["t1-ui"])
		}
	})
	t.Run("the pull request's head behind GitHub's rebase", func(t *testing.T) {
		f := newSyncFixture(t, true)
		f.hub.SquashMerge(f.pr["t1"])
		f.hub.Edit(f.pr["t1-api"], func(pr *fakegh.PR) { pr.Head = f.old["t1-api"] })
		if s := f.want(SyncCurrent, SyncMoved, SyncMoved)["t1-api"]; s.Note != notOnBranch(f, "t1-api") {
			t.Errorf("%q", s.Note)
		}
	})
	t.Run("the branch behind its pull request's head", func(t *testing.T) {
		f := newSyncFixture(t, true)
		f.hub.SquashMerge(f.pr["t1"])
		testutil.Git(t, f.origin, "update-ref", "refs/heads/t1-api", f.old["t1-api"])
		want := note(f.pr["t1"], f.pr["t1-api"], "GitHub usually rebases it within seconds, so run this again, and restack this branch if it still says so after a minute") +
			"; " + notOnBranch(f, "t1-api")
		if s := f.want(SyncCurrent, SyncCurrent, SyncMoved)["t1-api"]; s.Note != want {
			t.Errorf("%q, want %q", s.Note, want)
		}
	})
	t.Run("rewritten here, and behind its pull request's head", func(t *testing.T) {
		f := newSyncFixture(t, true)
		f.hub.SquashMerge(f.pr["t1"])
		testutil.Git(t, f.origin, "update-ref", "refs/heads/t1-api", f.old["t1-api"])
		testutil.Git(t, f.wt("t1-api"), "commit", "--quiet", "--amend", "-m", "Amended")
		if s := f.want(SyncCurrent, SyncRefused, SyncMoved)["t1-api"]; !strings.Contains(s.Reason, "run git push") || s.Note != notOnBranch(f, "t1-api") {
			t.Errorf("%q, note %q", s.Reason, s.Note)
		}
	})
	for _, base := range []string{"t1", "main"} { // main as after gh pr edit --base
		t.Run("manual, base "+base, func(t *testing.T) {
			f := newSyncFixture(t, false)
			f.hub.SquashMerge(f.pr["t1"])
			f.hub.Edit(f.pr["t1-api"], func(pr *fakegh.PR) { pr.Base = base })
			want := note(f.pr["t1"], f.pr["t1-api"], "restack this branch")
			if s := f.want(SyncCurrent, SyncCurrent, SyncCurrent)["t1-api"]; s.Note != want {
				t.Errorf("%q, want %q", s.Note, want)
			}
			wt := f.wt("t1-api")
			testutil.Git(t, wt, "rebase", "--quiet", "--onto", "origin/main", "t1")
			if s := f.want(SyncCurrent, SyncRefused, SyncCurrent)["t1-api"]; !strings.Contains(s.Reason, "run git push") || s.Note != "" {
				t.Errorf("before the push: %q, note %q", s.Reason, s.Note)
			}
			f.hub.Push(wt, "t1-api")
			if s := f.want(SyncCurrent, SyncCurrent, SyncCurrent)["t1-api"]; s.Note != "" {
				t.Errorf("after the restack: %q", s.Note)
			}
		})
	}
}

func TestSyncErrors(t *testing.T) {
	f := newSyncFixture(t, true)
	f.hub.SquashMerge(f.pr["t1"])
	fails := func(want string, repos ...string) {
		t.Helper()
		if rep, err := Sync(t.Context(), f.config(), f.entry(), repos); rep != nil || err == nil || err.Error() != want {
			t.Errorf("%+v, %v; want %s", rep, err, want)
		}
		if f.tip("t1-ui") != f.old["t1-ui"] || len(f.moves()) > 0 {
			t.Error("a branch moved")
		}
	}
	fails("t1 has no worktree of repo nope; check the name with mh task status "+nothingMoved, "app", "nope")
	fails("repo lib isn't delivered by pull request on GitHub, so its branches have none to follow "+nothingMoved, "lib")
	f.hub.Offline()
	fails("pull requests: error connecting to api.github.com " + nothingMoved)
	f.hub.Online()

	// Only what GitHub says now counts, not what the cache has.
	f.status(status.LookupAlways)
	f.hub.Hide(f.origin)
	for _, b := range f.sync().Branches {
		if b.Result != SyncRefused || b.Reason != "gh can't see acme/app" || f.tip(b.Branch) != f.old[b.Branch] {
			t.Errorf("hidden: %+v", b)
		}
	}
	if rep := f.sync("app"); len(rep.Branches) != 3 {
		t.Errorf("--repo app: %+v", rep.Branches)
	}
}
