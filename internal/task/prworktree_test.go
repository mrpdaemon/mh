package task

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// prFixture has the review r1 and a clone of app's origin that stands for the authors. The main
// checkouts are older than every pull request, so they only have what a test fetches.
type prFixture struct {
	*fixture
	dir    string
	author string
}

func newPRFixture(t *testing.T) *prFixture {
	t.Helper()
	f := &prFixture{fixture: newFixture(t, "")}
	f.author = testutil.Clone(t, f.appOrigin)
	f.dir = f.new(NewOptions{Name: "r1", Type: tasktype.Review}).Dir
	return f
}

// push commits to the pull request and returns its new head, which app doesn't have yet.
func (f *prFixture) push(n int) string {
	f.t.Helper()
	head := testutil.Commit(f.t, f.author, "pr.txt", fmt.Sprintf("%d %d\n", n, time.Now().UnixNano()), "Change")
	testutil.Git(f.t, f.author, "push", "--quiet", "--force", "origin", fmt.Sprintf("HEAD:refs/pull/%d/head", n))
	if ok, err := gitx.CommitExists(context.Background(), f.app, head); err != nil || ok {
		f.t.Fatalf("app has the new commit: %v, %v", ok, err)
	}
	return head
}

// pushed is push, fetched into app.
func (f *prFixture) pushed(n int) string {
	f.t.Helper()
	head := f.push(n)
	if err := gitx.FetchCommit(gitx.WithoutHooks(context.Background()), f.app, "origin", fmt.Sprintf("refs/pull/%d/head", n)); err != nil {
		f.t.Fatal(err)
	}
	return head
}

func (f *prFixture) add(n int, head string) (*AddedPRWorktree, error) {
	f.t.Helper()
	return f.addTo("app", n, head)
}

func (f *prFixture) addTo(repo string, n int, head string) (res *AddedPRWorktree, err error) {
	f.t.Helper()
	return res, Update(f.dir, func(tf *File) error {
		res, err = AddPRWorktree(context.Background(), f.c, f.dir, tf, repo, n, head)
		return err
	})
}

// added adds a worktree for a new pull request, and returns its folder and head.
func (f *prFixture) added(n int) (wt, head string) {
	f.t.Helper()
	head = f.pushed(n)
	res, err := f.add(n, head)
	if err != nil || res.Outcome != Ready {
		f.t.Fatalf("%+v, %v", res, err)
	}
	return res.Path, head
}

// pushAttributes is push of a commit in which git status warns about .gitattributes, although
// nothing has changed.
func (f *prFixture) pushAttributes(n int) string {
	f.t.Helper()
	testutil.Commit(f.t, f.author, ".gitattributes", "!foo text\n", "Attributes")
	return f.pushed(n)
}

// wantWarning fails unless git status warns in wt, where nothing has changed.
func (f *prFixture) wantWarning(wt string) {
	f.t.Helper()
	// git only warns when it compares a file, which it may not do for one that's as in the index.
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(wt, ".gitattributes"), old, old); err != nil {
		f.t.Fatal(err)
	}
	if _, _, err := gitx.WorktreeFiles(context.Background(), wt); err == nil || !strings.Contains(err.Error(), "git status: warning: ") {
		f.t.Fatalf("git status doesn't warn: %v", err)
	}
}

func (f *prFixture) move(dir, head string) (why []string, err error) {
	f.t.Helper()
	return why, Update(f.dir, func(tf *File) error {
		why, err = MovePRWorktree(context.Background(), f.dir, tf, dir, head)
		return err
	})
}

func (f *prFixture) recorded() []Worktree {
	f.t.Helper()
	tf, err := Load(f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	return tf.Worktrees
}

func TestAddPRWorktree(t *testing.T) {
	f := newPRFixture(t)
	head := f.push(12)
	wt := filepath.Join(f.dir, "app-pr-12")
	if _, err := f.add(12, head); err == nil || exists(wt) || len(f.recorded()) != 0 {
		t.Errorf("a commit that isn't fetched: %v", err)
	}
	head = f.pushed(12)
	if _, err := f.add(12, head[:12]); err == nil || exists(wt) {
		t.Errorf("a short commit ID: %v", err)
	}

	res, err := f.add(12, head)
	if err != nil || res.Outcome != Ready || res.Path != wt || len(res.Warnings) != 0 {
		t.Fatalf("%+v, %v", res, err)
	}
	if got := testutil.Git(t, wt, "rev-parse", "HEAD"); got != head || testutil.Git(t, wt, "branch", "--show-current") != "" {
		t.Errorf("HEAD is at %s, want %s", got, head)
	}
	want := Worktree{Dir: "app-pr-12", Repo: "app", PR: 12, Head: head, Created: res.Created}
	if got := f.recorded(); len(got) != 1 || !reflect.DeepEqual(got[0], want) || res.Created.IsZero() {
		t.Errorf("recorded %+v, want %+v", got, want)
	}
	evs := logged(t, f.dir)
	last := evs[len(evs)-1]
	if d := dataOf[events.WorktreeAddedData](t, last); last.Type != events.WorktreeAdded ||
		d != (events.WorktreeAddedData{Dir: "app-pr-12", Repo: "app", PR: 12, Head: head, Outcome: events.OutcomeReady}) {
		t.Errorf("event %s %+v", last.Type, d)
	}

	// One that's there stays as it is, also with work in it.
	writeFile(t, filepath.Join(wt, "mine.txt"), "")
	if res, err := f.add(12, f.pushed(12)); err != nil || res.Outcome != Skipped || res.Head != head {
		t.Errorf("again: %+v, %v", res, err)
	}

	// One whose folder is gone is made again, and what's known about the pull request stays.
	seen := time.Date(2026, 12, 30, 9, 41, 12, 0, time.UTC)
	if err := Update(f.dir, func(tf *File) error { return SetPRFacts(f.dir, tf, "app-pr-12", seen, true) }); err != nil {
		t.Fatal(err)
	}
	removeAll(t, wt)
	next := f.pushed(12)
	if res, err := f.add(12, next); err != nil || res.Outcome != Ready {
		t.Errorf("a folder that was deleted: %+v, %v", res, err)
	}
	if got := f.recorded(); len(got) != 1 || got[0].Head != next || !got[0].Seen.Equal(seen) || !got[0].Requested {
		t.Errorf("recorded %+v", got)
	}

	dev := f.new(NewOptions{Name: "d1"}).Dir
	err = Update(dev, func(tf *File) error {
		_, err := AddPRWorktree(context.Background(), f.c, dev, tf, "app", 12, next)
		return err
	})
	if errorText(err) != "d1 is a development task, which has no worktrees of pull requests" || exists(filepath.Join(dev, "app-pr-12")) {
		t.Errorf("a development task: %v", err)
	}
	if _, err := Freeze(f.dir, "r1", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.add(13, f.pushed(13)); err == nil || !strings.Contains(err.Error(), "frozen") || exists(filepath.Join(f.dir, "app-pr-13")) {
		t.Errorf("a frozen task: %v", err)
	}
}

func TestAddPRWorktreeAdopts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(f *prFixture, wt string) // after a detached worktree at the head was made
		want   string                        // in the refusal, "" for none
	}{
		{"as mh would make it", func(*prFixture, string) {}, ""},
		{"untracked file", func(f *prFixture, wt string) { writeFile(f.t, filepath.Join(wt, "mine.txt"), "") }, "uncommitted changes"},
		{"branch", func(f *prFixture, wt string) { testutil.Git(f.t, wt, "switch", "--quiet", "-c", "fix") }, "branch fix is checked out"},
		{"another commit", func(f *prFixture, wt string) { testutil.Git(f.t, wt, "reset", "--quiet", "--hard", "HEAD~1") }, "HEAD is at "},
		{"bisect", func(f *prFixture, wt string) { testutil.Git(f.t, wt, "bisect", "start") }, "an unfinished bisect"},
		{"another repo", func(f *prFixture, wt string) {
			removeAll(f.t, wt)
			testutil.Git(f.t, f.lib, "worktree", "add", "--quiet", "--detach", wt)
		}, "is a worktree of "},
		{"plain folder", func(f *prFixture, wt string) {
			removeAll(f.t, wt)
			writeFile(f.t, filepath.Join(wt, "mine.txt"), "")
		}, "isn't a worktree"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPRFixture(t)
			head := f.pushed(12)
			wt := filepath.Join(f.dir, "app-pr-12")
			testutil.Git(t, f.app, "worktree", "add", "--quiet", "--detach", wt, head)
			tc.change(f, wt)
			res, err := f.add(12, head)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) || len(f.recorded()) != 0 {
					t.Errorf("%+v, %v", res, err)
				}
				return
			}
			if err != nil || res.Outcome != Adopted || len(f.recorded()) != 1 {
				t.Fatalf("%+v, %v", res, err)
			}
			evs := logged(t, f.dir)
			if d := dataOf[events.WorktreeAddedData](t, evs[len(evs)-1]); d.Outcome != events.OutcomeAdopted || d.Head != head {
				t.Errorf("event %+v", d)
			}
		})
	}
}

func TestMovePRWorktree(t *testing.T) {
	git := func(args ...string) func(*prFixture, string) {
		return func(f *prFixture, wt string) { testutil.Git(f.t, wt, args...) }
	}
	for _, tc := range []struct {
		name   string
		change func(f *prFixture, wt string)
		want   string // what keeps it, "" if it moves
	}{
		{"as mh left it", func(*prFixture, string) {}, ""},
		{"untracked file, hidden", func(f *prFixture, wt string) {
			testutil.Git(f.t, f.app, "config", "status.showUntrackedFiles", "no")
			writeFile(f.t, filepath.Join(wt, "mine.txt"), "")
		}, "uncommitted changes"},
		{"changed file", func(f *prFixture, wt string) { writeFile(f.t, filepath.Join(wt, "file.txt"), "mine\n") }, "uncommitted changes"},
		{"branch at its commit", git("switch", "--quiet", "-c", "fix"), "branch fix is checked out"},
		{"local commit", func(f *prFixture, wt string) { testutil.Commit(f.t, wt, "mine.txt", "mine\n", "Mine") }, "HEAD is at "},
		{"operation", git("bisect", "start"), "an unfinished bisect"},
		{"folder gone", func(f *prFixture, wt string) { removeAll(f.t, wt) }, "the folder is gone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPRFixture(t)
			wt, head := f.added(12)
			next := f.pushed(12)
			tc.change(f, wt)
			tree := func() map[string]string {
				if !exists(wt) {
					return nil
				}
				return testutil.Tree(t, wt)
			}
			before := tree()
			why, err := f.move("app-pr-12", next)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if at := testutil.Git(t, wt, "rev-parse", "HEAD"); why != nil || at != next || f.recorded()[0].Head != next || testutil.Git(t, wt, "status", "--porcelain") != "" {
					t.Errorf("at %s, recorded %+v, want %s; %q", at, f.recorded(), next, why)
				}
				return
			}
			if !hasLine(why, tc.want) || f.recorded()[0].Head != head || !maps.Equal(tree(), before) {
				t.Errorf("why %q, recorded %+v", why, f.recorded())
			}
		})
	}

	f := newPRFixture(t)
	wt, head := f.added(12)
	if why, err := f.move("app-pr-12", head); why != nil || err != nil {
		t.Errorf("no new commit: %q, %v", why, err)
	}
	next := f.push(12)
	if why, err := f.move("app-pr-12", next); why != nil || err == nil || f.recorded()[0].Head != head {
		t.Errorf("not fetched: %q, %v", why, err)
	}
	// Neither where it comes from nor where it goes does a warning of git's count.
	for _, next = range []string{f.pushAttributes(12), f.pushed(12)} {
		if why, err := f.move("app-pr-12", next); why != nil || err != nil || f.recorded()[0].Head != next {
			t.Fatalf("with a warning: %q, %v, recorded %+v", why, err, f.recorded())
		}
		f.wantWarning(wt)
	}
	// A file that the move changes, touched but not edited.
	next = f.pushed(12)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(wt, "pr.txt"), old, old); err != nil {
		t.Fatal(err)
	}
	// A git command that was killed can leave its lock.
	lock, head := filepath.Join(testutil.Git(t, wt, "rev-parse", "--absolute-git-dir"), "index.lock"), f.recorded()[0].Head
	writeFile(t, lock, "")
	if why, err := f.move("app-pr-12", next); why != nil || err == nil || !strings.Contains(err.Error(), lock) || f.recorded()[0].Head != head {
		t.Errorf("a locked index: %q, %v", why, err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if why, err := f.move("app-pr-12", next); why != nil || err != nil || f.recorded()[0].Head != next || testutil.Git(t, wt, "rev-parse", "HEAD") != next {
		t.Errorf("a touched file: %q, %v, recorded %+v", why, err, f.recorded())
	}
	// An earlier move that ended between the reset and the record.
	next = f.pushed(12)
	testutil.Git(t, wt, "reset", "--quiet", "--keep", next)
	if why, err := f.move("app-pr-12", next); why != nil || err != nil || f.recorded()[0].Head != next {
		t.Errorf("half moved: %q, %v, recorded %+v", why, err, f.recorded())
	}
	if _, err := f.move("app", next); err == nil {
		t.Error("a folder that isn't recorded moved")
	}
}

func TestPRRefs(t *testing.T) {
	testutil.Env(t)
	repo := testutil.Clone(t, testutil.Origin(t))
	seen := map[string]string{}
	for name, want := range map[string]string{
		"review-app-12": "review-app-12", "v1.2": "v1.2", "a.lock": "a%2Elock", "a.lock.b": "a.lock.b", "a..b": "a%2E.b", "a.": "a%2E",
		"a%2E": "a%252E", ".a": "%2Ea", "A b*": "A%20b%2A", "a.b.": "a.b%2E", "é": "%C3%A9", "a/b": "a%2Fb",
	} {
		got := PRRefs(name)
		if got != "refs/mh/review/"+want+"/" {
			t.Errorf("%q: %s", name, got)
		}
		testutil.Git(t, repo, "check-ref-format", got+"1/1")
		if seen[got] != "" {
			t.Errorf("%q and %q are both %s", name, seen[got], got)
		}
		seen[got] = name
	}
}

// TestPRWorktreeSafe has one rule in two places: what keeps a review in the done phase from
// being ready, and what archive and delete refuse.
func TestPRWorktreeSafe(t *testing.T) {
	commit := func(f *prFixture, wt string) { testutil.Commit(f.t, wt, "mine.txt", "mine\n", "Mine") }
	for _, tc := range []struct {
		name   string
		change func(f *prFixture, wt, head string)
		want   []string // with <head> and <at> for the recorded commit and that of HEAD
	}{
		{"open pull request", func(*prFixture, string, string) {}, nil},
		{"untracked file, hidden", func(f *prFixture, wt, _ string) {
			testutil.Git(f.t, f.app, "config", "status.showUntrackedFiles", "no")
			writeFile(f.t, filepath.Join(wt, "mine.txt"), "")
		}, []string{"uncommitted changes"}},
		{"only a warning by git", func(f *prFixture, wt, _ string) {
			if why, err := f.move("app-pr-12", f.pushAttributes(12)); why != nil || err != nil {
				f.t.Fatal(why, err)
			}
			f.wantWarning(wt)
		}, nil},
		{"operation", func(f *prFixture, wt, _ string) { testutil.Git(f.t, wt, "bisect", "start") }, []string{"an unfinished bisect"}},
		{"local commit", func(f *prFixture, wt, _ string) { commit(f, wt) },
			[]string{"HEAD is at <at>, not at <head>, the commit of pull request #12"}},
		{"branch at the commit", func(f *prFixture, wt, _ string) { testutil.Git(f.t, wt, "switch", "--quiet", "-c", "fix") }, nil},
		{"local commit on a branch, and a file", func(f *prFixture, wt, _ string) {
			testutil.Git(f.t, wt, "switch", "--quiet", "-c", "fix")
			commit(f, wt)
			writeFile(f.t, filepath.Join(wt, "file.txt"), "mine\n")
		}, []string{"uncommitted changes", "branch fix is at <at>, not at <head>, the commit of pull request #12"}},
		// Landed commits are safe in a development task. Here it's another commit than mh's.
		{"default branch", func(f *prFixture, wt, _ string) {
			testutil.Git(f.t, wt, "checkout", "--quiet", "--detach", "origin/main")
		},
			[]string{"HEAD is at <at>, not at <head>, the commit of pull request #12"}},
		{"reviewed commit", func(f *prFixture, wt, head string) {
			testutil.Git(f.t, f.app, "update-ref", "refs/mh/review/r1/12/1", head)
			if why, err := f.move("app-pr-12", f.pushed(12)); why != nil || err != nil {
				f.t.Fatal(why, err)
			}
			testutil.Git(f.t, wt, "checkout", "--quiet", head)
		}, nil},
		{"commit that another task reviewed", func(f *prFixture, wt, head string) {
			testutil.Git(f.t, f.app, "update-ref", "refs/mh/review/r1-2/12/1", "origin/main")
			testutil.Git(f.t, wt, "checkout", "--quiet", "--detach", "origin/main")
		}, []string{"HEAD is at <at>, not at <head>, the commit of pull request #12"}},
		{"folder gone", func(f *prFixture, wt, _ string) { removeAll(f.t, wt) }, nil},
		{"no recorded commit", func(f *prFixture, _, _ string) {
			if err := Update(f.dir, func(tf *File) error { tf.Worktrees[0].Head = ""; return nil }); err != nil {
				f.t.Fatal(err)
			}
		}, []string{"task.toml has no commit for it, so mh can't tell whether it's safe to lose"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPRFixture(t)
			wt, head := f.added(12)
			tc.change(f, wt, head)
			if rec := f.recorded()[0].Head; rec != "" {
				head = rec
			}
			at := ""
			if exists(wt) {
				at = testutil.Git(t, wt, "rev-parse", "HEAD")
			}
			var want []string
			for _, w := range tc.want {
				want = append(want, "app-pr-12: "+strings.NewReplacer("<head>", head[:12], "<at>", at[:min(12, len(at))]).Replace(w))
			}

			in := Describe(context.Background(), f.c, f.entry("r1"))
			blockers, err := Unlanded(context.Background(), in, nil)
			if got := blockerTexts(blockers); err != nil || !slices.Equal(got, want) {
				t.Errorf("status: %q, %v\nwant %q", got, err, want)
			}
			if w := in.Worktrees[0]; w.Upstream != "" || w.Ahead+w.Behind != 0 || w.Branch != "" || w.CurrentHead != at {
				t.Errorf("status: %+v", w)
			}
			branches := testutil.Git(t, f.app, "branch", "--list", "fix")
			for _, archive := range []bool{false, true} {
				if len(want) == 0 && !archive {
					continue // archive below
				}
				res := f.teardown("r1", false, archive)
				if !slices.Equal(res.Problems, want) || res.Refused != (len(want) > 0) || len(res.Errors) > 0 || len(res.Warnings) > 0 {
					t.Errorf("archive %v: %+v\nwant %q", archive, res, want)
				}
				if exists(f.dir) != res.Refused {
					t.Errorf("archive %v: the folder is there: %v", archive, exists(f.dir))
				}
			}
			if len(want) > 0 {
				if res := f.teardown("r1", true, false); res.Refused || len(res.Errors) > 0 || exists(f.dir) {
					t.Errorf("delete --force: %+v", res)
				}
			}
			if after := testutil.Git(t, f.app, "branch", "--list", "fix"); strings.Trim(after, "*+ ") != strings.Trim(branches, "*+ ") {
				t.Errorf("branches %q, want %q", after, branches)
			}
			if list := testutil.Git(t, f.app, "worktree", "list"); strings.Contains(list, "app-pr-12") {
				t.Errorf("git still has the worktree: %s", list)
			}
		})
	}
}

func TestPRTeardownBranchNote(t *testing.T) {
	f := newPRFixture(t)
	wt, _ := f.added(12)
	testutil.Git(t, wt, "switch", "--quiet", "-c", "fix")
	res := f.teardown("r1", false, true)
	if !slices.Equal(res.Notes, []string{"app-pr-12: keeping branch fix, which isn't the task's"}) || res.ArchivedTo == "" || len(res.Worktrees[0].Branches) != 0 {
		t.Errorf("%+v", res)
	}
	if !f.branchExists(f.app, "fix") {
		t.Error("the branch is gone")
	}
}

func TestPRTeardownUnrecorded(t *testing.T) {
	f := newPRFixture(t)
	_, head := f.added(12)
	// Even at a commit that mh recorded.
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "--detach", filepath.Join(f.dir, "mine"), head)
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "other", filepath.Join(f.dir, "other"), "origin/main")
	const why = ": task.toml has no commit for it, so mh can't tell whether it's safe to lose"
	want := []string{"mine" + why, "other" + why}
	blockers, err := Unlanded(context.Background(), Describe(context.Background(), f.c, f.entry("r1")), nil)
	if got := blockerTexts(blockers); err != nil || !slices.Equal(got, want) {
		t.Errorf("status: %q, %v", got, err)
	}
	if res := f.teardown("r1", false, true); !res.Refused || !slices.Equal(res.Problems, want) {
		t.Errorf("archive: %+v", res)
	}
	if res := f.teardown("r1", true, true); res.ArchivedTo == "" || len(res.Errors) > 0 || !f.branchExists(f.app, "other") {
		t.Errorf("archive --force: %+v", res)
	}
}

func TestPRTeardownRefs(t *testing.T) {
	f := newPRFixture(t)
	wt, head := f.added(12)
	_, other := f.added(13)
	if _, err := f.addTo("lib", 3, testutil.Git(t, f.lib, "rev-parse", "origin/main")); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, f.lib, "update-ref", "refs/mh/review/r1/3/1", "origin/main")
	for _, ref := range []string{"r1/12/1", "r1/12/2", "r1/13/1", "r1-2/12/1"} {
		testutil.Git(t, f.app, "update-ref", "refs/mh/review/"+ref, head)
	}
	refs := func() string {
		const format = "--format=%(refname)"
		return testutil.Git(t, f.app, "for-each-ref", format, "refs/mh/") + "\n" + testutil.Git(t, f.lib, "for-each-ref", format, "refs/mh/")
	}
	all := refs()
	// The worktree is where only a kept ref makes it safe, and can't be removed.
	testutil.Git(t, filepath.Join(f.dir, "app-pr-13"), "checkout", "--quiet", head)
	testutil.Git(t, f.app, "worktree", "lock", filepath.Join(f.dir, "app-pr-13"))
	if res := f.teardown("r1", false, true); res.Refused || len(res.Errors) != 1 || !strings.HasPrefix(res.Errors[0], "app-pr-13: ") || exists(wt) {
		t.Fatalf("%+v", res)
	}
	if got := refs(); got != all {
		t.Errorf("after an error, the refs are %q, want %q", got, all)
	}
	if got := f.recorded()[1].Head; got != other {
		t.Errorf("recorded %s", got)
	}
	testutil.Git(t, f.app, "worktree", "unlock", filepath.Join(f.dir, "app-pr-13"))
	if res := f.teardown("r1", false, true); res.Refused || len(res.Errors) > 0 || res.ArchivedTo == "" {
		t.Fatalf("second try: %+v", res)
	}
	if got := refs(); got != "refs/mh/review/r1-2/12/1\n" {
		t.Errorf("refs %q", got)
	}
}

// TestPRTeardownRefFails has a ref that can't be deleted at first.
func TestPRTeardownRefFails(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("force %v", force), func(t *testing.T) {
			f := newPRFixture(t)
			wt, head := f.added(12)
			testutil.Git(t, f.app, "update-ref", "refs/mh/review/r1/12/1", head)
			lock := filepath.Join(f.app, ".git", "refs", "mh", "review", "r1", "12", "1.lock")
			writeFile(t, lock, "")
			kept := func() bool { return testutil.Git(t, f.app, "for-each-ref", "refs/mh/") != "" }

			// Without force, the task stays, although its worktree is gone.
			res := f.teardown("r1", false, true)
			if res.Refused || len(res.Errors) != 1 || !strings.HasPrefix(res.Errors[0], "app-pr-12: ") || res.ArchivedTo != "" ||
				!exists(f.dir) || exists(wt) || !kept() {
				t.Fatalf("locked: %+v", res)
			}
			if force {
				res = f.teardown("r1", true, true)
				if len(res.Errors) != 0 || len(res.Warnings) != 1 || !strings.HasPrefix(res.Warnings[0], "app-pr-12: ") || res.ArchivedTo == "" || !kept() {
					t.Errorf("locked, --force: %+v", res)
				}
				return
			}
			if err := os.Remove(lock); err != nil {
				t.Fatal(err)
			}
			res = f.teardown("r1", false, true)
			if res.Refused || len(res.Errors)+len(res.Warnings) != 0 || res.ArchivedTo == "" || kept() {
				t.Errorf("unlocked: %+v", res)
			}
		})
	}
}

func TestPRTeardownMissing(t *testing.T) {
	f := newPRFixture(t)
	wt, head := f.added(12)
	testutil.Git(t, f.app, "update-ref", "refs/mh/review/r1/12/1", head)
	removeAll(t, wt)
	delete(f.c.Repos, "app")
	if blockers, err := Unlanded(context.Background(), Describe(context.Background(), f.c, f.entry("r1")), nil); err != nil || len(blockers) > 0 {
		t.Errorf("status: %+v, %v", blockers, err)
	}
	res := f.teardown("r1", false, true)
	if res.ArchivedTo == "" || len(res.Problems) > 0 ||
		!slices.Equal(res.Warnings, []string{"app-pr-12: mh can't find its repo, so refs under refs/mh/review/r1/ may be left there"}) {
		t.Errorf("%+v", res)
	}
}

// TestPRTeardownBrokenRecord has a task.toml that mh can't use, but whose type it can read.
func TestPRTeardownBrokenRecord(t *testing.T) {
	f := newPRFixture(t)
	wt, _ := f.added(12)
	testutil.Git(t, wt, "switch", "--quiet", "-c", "fix")
	b, err := os.ReadFile(FilePath(f.dir))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, FilePath(f.dir), strings.Replace(string(b), "harness = ", "harness_ = ", 1))
	if res := f.teardown("r1", false, true); !res.Refused || len(res.Problems) != 2 || !hasLine(res.Problems, "app-pr-12: task.toml has no commit") {
		t.Errorf("%+v", res)
	}
	if res := f.teardown("r1", true, true); res.ArchivedTo == "" || !f.branchExists(f.app, "fix") {
		t.Errorf("--force: %+v", res)
	}
}

// TestUntrustedTree has a repo that runs code from its tree, and a pull request that changes it.
func TestUntrustedTree(t *testing.T) {
	f := newPRFixture(t)
	b, err := os.ReadFile(f.env.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.env.ConfigFile, strings.Replace(string(b), "[repos.app]\n", "[repos.app]\ninit = [\""+testutil.TreeInit+"\"]\n", 1))
	f.reload()
	code := testutil.NewTreeCode(t, f.app)
	ctx, off := context.Background(), gitx.WithoutHooks(context.Background())
	head := code.Commit(t, f.author, "author")
	next := testutil.Commit(t, f.author, "new.txt", "new\n", "Next")
	testutil.Git(t, f.author, "push", "--quiet", "origin", "HEAD:refs/pull/12/head")
	if err := gitx.FetchCommit(off, f.app, "origin", "refs/pull/12/head"); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(f.dir, "app-pr-12")
	code.Ran(t)
	quiet := func(what string, run func()) {
		t.Helper()
		if run(); t.Failed() {
			t.FailNow()
		}
		if ran := code.Ran(t); ran != nil {
			t.Errorf("%s ran %q", what, ran)
		}
	}

	quiet("adding", func() {
		if res, err := f.add(12, head); err != nil || res.Outcome != Ready {
			t.Errorf("%+v, %v", res, err)
		}
	})
	quiet("status", func() {
		if blockers, err := Unlanded(ctx, Describe(ctx, f.c, f.entry("r1")), nil); err != nil || len(blockers) > 0 {
			t.Errorf("%+v, %v", blockers, err)
		}
	})
	quiet("moving", func() {
		if why, err := f.move("app-pr-12", next); why != nil || err != nil {
			t.Errorf("%q, %v", why, err)
		}
	})
	quiet("a refused archive", func() {
		writeFile(t, filepath.Join(wt, "mine.txt"), "")
		if res := f.teardown("r1", false, true); !res.Refused {
			t.Errorf("%+v", res)
		}
		if err := os.Remove(filepath.Join(wt, "mine.txt")); err != nil {
			t.Error(err)
		}
	})
	quiet("adopting", func() {
		if err := Update(f.dir, func(tf *File) error { tf.Worktrees = nil; return nil }); err != nil {
			t.Error(err)
		}
		if res, err := f.add(12, next); err != nil || res.Outcome != Adopted {
			t.Errorf("%+v, %v", res, err)
		}
	})
	quiet("archive", func() {
		if err := gitx.CreateRef(off, f.app, PRRefs("r1")+"12/1", head); err != nil {
			t.Error(err)
		}
		if res := f.teardown("r1", false, true); res.ArchivedTo == "" || !res.Worktrees[0].Removed {
			t.Errorf("%+v", res)
		}
	})

	// The same tree's code does run in a development task, by init and by git.
	testutil.Git(t, f.author, "push", "--quiet", "origin", "HEAD:refs/heads/theirs")
	testutil.Git(t, f.app, "fetch", "--quiet", "origin")
	code.Ran(t)
	dev := f.new(NewOptions{Name: "d1", Repos: []string{"app"}, Base: "origin/theirs"})
	ran := code.Ran(t)
	if !slices.Contains(ran, "author init.sh") || !slices.Contains(ran, "author post-index-change") || dev.Failed() {
		t.Errorf("control: a new development task ran %q; %+v", ran, dev.Repos[0])
	}
	Describe(ctx, f.c, f.entry("d1"))
	if ran := code.Ran(t); !slices.Contains(ran, "author fsmonitor") {
		t.Errorf("control: status ran %q", ran)
	}
	f.teardown("d1", true, true)
	if ran := code.Ran(t); !slices.Contains(ran, "author fsmonitor") {
		t.Errorf("control: archive ran %q", ran)
	}
}
