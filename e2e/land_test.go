package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// landRepo is task t1 with a worktree of app, whose reviewer is the fake agent.
type landRepo struct {
	*testing.T
	root, config, extra string
	branch              string // the default branch
	origin, app         string
	taskDir, wt         string
	base                string
}

// newLandRepo's settings change the default profile further.
func newLandRepo(t *testing.T, branch string, settings ...string) *landRepo {
	t.Helper()
	e := testutil.Env(t)
	testutil.SetProfile(t, e, append([]string{"reviewer.harness=fake"}, settings...)...)
	l := &landRepo{T: t, root: e.Root, config: e.ConfigFile, branch: branch, origin: testutil.OriginOn(t, branch)}
	l.app = testutil.Clone(t, l.origin)
	l.extra = runnerConfig(t)
	l.configure("")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	l.taskDir = filepath.Join(e.Root, "tasks", "t1")
	l.wt = filepath.Join(l.taskDir, "app")
	l.base = l.git("rev-parse", "HEAD")
	return l
}

// configure writes the config, with extra keys for repo app.
func (l *landRepo) configure(keys string) {
	l.Helper()
	writeFile(l.T, l.config, "[paths]\ntasks_dir = \""+filepath.Join(l.root, "tasks")+"\"\n[repos.app]\npath = \""+l.app+"\"\n"+keys+l.extra)
}

func (l *landRepo) git(args ...string) string {
	l.Helper()
	return testutil.Git(l, l.wt, args...)
}

func (l *landRepo) commit(file, content, msg string) string {
	l.Helper()
	return testutil.Commit(l, l.wt, file, content, msg)
}

// work commits two steps in the worktree and returns HEAD.
func (l *landRepo) work() string {
	l.Helper()
	l.commit("work.txt", "one\n", "Step 1")
	return l.commit("work.txt", "one\ntwo\n", "Step 2\n\nWith a body.")
}

// upstream pushes a commit by someone else to the default branch.
func (l *landRepo) upstream(file, content string) string {
	l.Helper()
	other := testutil.Clone(l, l.origin)
	id := testutil.Commit(l, other, file, content, "Upstream")
	testutil.Git(l, other, "push", "--quiet", "origin", l.branch)
	return id
}

func (l *landRepo) rebase() string {
	l.Helper()
	l.git("fetch", "--quiet", "origin")
	l.git("rebase", "--quiet", "origin/"+l.branch)
	return l.git("rev-parse", "HEAD")
}

func (l *landRepo) squash(msg string) string {
	l.Helper()
	l.git("reset", "--quiet", "--soft", "origin/"+l.branch)
	l.git("commit", "--quiet", "-m", msg)
	return l.git("rev-parse", "HEAD")
}

// review runs the fake reviewer, as the final review if out is named like one.
func (l *landRepo) review(out string) {
	l.Helper()
	writeFile(l.T, filepath.Join(l.taskDir, "notes", "brief.md"), "Review it.\n")
	mustMH(l.T, l.taskDir, "agent", "run", "reviewer", "--brief", "notes/brief.md", "--out", "notes/"+out)
}

func (l *landRepo) land(approved string, args ...string) result {
	l.Helper()
	return mh(l.T, l.root, nil, append([]string{"task", "land", "t1", "--repo", "app", "--approved", approved}, args...)...)
}

// remote is every ref of the remote, and what its HEAD points at.
func (l *landRepo) remote() string {
	l.Helper()
	return testutil.Git(l, l.origin, "for-each-ref") + "\n" + testutil.Git(l, l.origin, "symbolic-ref", "HEAD")
}

func (l *landRepo) tip() string {
	l.Helper()
	return testutil.Git(l, l.origin, "rev-parse", "refs/heads/"+l.branch)
}

// hook installs a script as a git hook of the repo at gitDir.
func (l *landRepo) hook(gitDir, name, script string) {
	l.Helper()
	path := filepath.Join(gitDir, "hooks", name)
	writeFile(l.T, path, "#!/bin/sh\n"+script+"\n")
	if err := os.Chmod(path, 0o755); err != nil {
		l.Fatal(err)
	}
}

func (l *landRepo) landingsFile() string { return filepath.Join(l.taskDir, ".mh", "landings.toml") }

type landingRecord struct {
	Repo          string    `toml:"repo" json:"repo"`
	Worktree      string    `toml:"worktree" json:"worktree"`
	Branch        string    `toml:"branch" json:"branch"`
	DefaultBranch string    `toml:"default_branch" json:"default_branch"`
	Before        string    `toml:"before" json:"before"`
	SHA           string    `toml:"sha" json:"sha"`
	Commits       int       `toml:"commits" json:"commits"`
	Approved      string    `toml:"approved" json:"approved"`
	Reviewed      string    `toml:"reviewed" json:"reviewed"`
	Landed        time.Time `toml:"landed" json:"-"`
}

// recorded checks the task's landings, and that landed events have the same data.
func (l *landRepo) recorded(want ...landingRecord) {
	l.Helper()
	var f struct{ Landings []landingRecord }
	if _, err := toml.DecodeFile(l.landingsFile(), &f); err != nil && !os.IsNotExist(err) {
		l.Fatal(err)
	}
	for i := range f.Landings {
		if d := time.Since(f.Landings[i].Landed); d < 0 || d > time.Minute {
			l.Errorf("landing %d is from %v", i, f.Landings[i].Landed)
		}
		f.Landings[i].Landed = time.Time{}
	}
	var logged []landingRecord
	for _, ev := range readEvents(l.T, l.taskDir) {
		if ev.Type != "landed" {
			continue
		}
		var r landingRecord
		if err := json.Unmarshal(ev.Data, &r); err != nil {
			l.Fatal(err)
		}
		logged = append(logged, r)
	}
	if !slices.Equal(f.Landings, want) || !slices.Equal(logged, want) {
		l.Errorf("records %+v\nevents %+v\nwant %+v", f.Landings, logged, want)
	}
}

func (l *landRepo) record(before, sha string, commits int, approved, reviewed string) landingRecord {
	return landingRecord{Repo: "app", Worktree: "app", Branch: "t1", DefaultBranch: l.branch, Before: before, SHA: sha,
		Commits: commits, Approved: approved, Reviewed: reviewed}
}

// landed checks a landing that worked: only the default branch moved, to sha.
func (l *landRepo) landed(before string, r result, sha string) {
	l.Helper()
	if r.code != 0 || r.stderr != "" || !strings.Contains(r.stdout, "app: landed "+sha+" on "+l.branch) || !strings.Contains(r.stdout, "app: pulled "+l.branch) {
		l.Fatalf("land: %+v", r)
	}
	if l.tip() != sha {
		l.Errorf("%s is at %s, want %s", l.branch, l.tip(), sha)
	}
	old := ""
	for line := range strings.Lines(before) {
		if strings.HasSuffix(strings.TrimSpace(line), "\trefs/heads/"+l.branch) {
			old, _, _ = strings.Cut(line, " ")
		}
	}
	if got := strings.ReplaceAll(l.remote(), sha, old); got != before {
		l.Errorf("remote refs before:\n%s\nafter:\n%s", before, l.remote())
	}
	if got := testutil.Git(l, l.app, "rev-parse", "HEAD"); got != sha {
		l.Errorf("main checkout at %s", got)
	}
}

// TestLandSquash is the usual flow: step branches, a final review, a squash, a
// landing, and an archive after the default branch changed the same lines.
func TestLandSquash(t *testing.T) {
	for _, branch := range []string{"main", "master"} {
		t.Run(branch, func(t *testing.T) {
			l := newLandRepo(t, branch)
			mustMH(t, l.taskDir, "task", "add-worktree", "app", "--name", "step")
			step := filepath.Join(l.taskDir, "app-step")
			testutil.Commit(t, step, "work.txt", "one\n", "Step 1")
			testutil.Commit(t, step, "work.txt", "one\ntwo\n", "Step 2")
			l.git("merge", "--quiet", "--no-ff", "-m", "Merge step", "t1-step")
			reviewed := l.git("rev-parse", "HEAD")
			l.review("final-review.md")
			head := l.squash("Add work")
			testutil.Git(t, l.origin, "tag", "v1", l.base)
			testutil.Git(t, l.origin, "branch", "other", l.base)

			var rep struct {
				Repos []struct {
					Head     string
					Default  string `json:"default_branch"`
					Problems []any
					Review   struct {
						Covers bool `json:"covers_head"`
					}
				}
			}
			before := l.remote()
			if err := json.Unmarshal([]byte(mustMH(t, l.taskDir, "task", "preview", "--json").stdout), &rep); err != nil {
				t.Fatal(err)
			}
			if r := rep.Repos[0]; r.Head != head || r.Default != branch || len(r.Problems) != 0 || !r.Review.Covers || l.remote() != before {
				t.Errorf("preview: %+v", r)
			}
			// By a short ID, with the task from the working directory.
			r := mh(t, l.wt, nil, "task", "land", "--repo", "app", "--approved", head[:7])
			l.landed(before, r, head)
			want := l.record(l.base, head, 1, head, reviewed)
			l.recorded(want)

			before = l.remote()
			if r := l.land(head); r.code != 0 || r.stderr != "" || !strings.Contains(r.stdout, head+" already landed on "+branch) || l.remote() != before {
				t.Errorf("land again: %+v", r)
			}
			l.recorded(want)
			if out := mustMH(t, l.taskDir, "task", "status", "--json").stdout; !strings.Contains(out, `"sha": "`+head+`"`) {
				t.Errorf("status has no landing:\n%s", out)
			}

			l.upstream("work.txt", "ONE\nTWO\n")
			if r := mh(t, l.root, nil, "task", "archive", "t1"); r.code != 0 || r.stderr != "" {
				t.Fatalf("archive: %+v", r)
			}
			if branchExists(t, l.app, "t1") || branchExists(t, l.app, "t1-step") {
				t.Error("archive kept a branch")
			}
		})
	}
}

// TestLandSecondReview changes the work after the first squash, so the landing
// has none of the step branch's commits, and only the reflog knows them.
func TestLandSecondReview(t *testing.T) {
	for _, branch := range []string{"main", "master"} {
		t.Run(branch, func(t *testing.T) {
			l := newLandRepo(t, branch)
			mustMH(t, l.taskDir, "task", "add-worktree", "app", "--name", "step")
			step := filepath.Join(l.taskDir, "app-step")
			testutil.Commit(t, step, "work.txt", "one\n", "Step 1")
			testutil.Commit(t, step, "work.txt", "one\ntwo\n", "Step 2")
			l.git("merge", "--quiet", "--no-ff", "-m", "Merge step", "t1-step")
			l.review("final-review.md")
			l.squash("Add work")
			reviewed := l.commit("work.txt", "one\n2\n", "Address feedback")
			l.review("final-review.md")
			head := l.squash("Add work")
			before := l.remote()
			l.landed(before, l.land(head), head)
			l.recorded(l.record(l.base, head, 1, head, reviewed))
			l.upstream("work.txt", "ONE\nTWO\n")
			testutil.Git(t, l.app, "fetch", "--quiet", "origin")
			writeFile(t, filepath.Join(l.taskDir, "progress.md"), "---\nphase: done\napproved: 2026-12-18\n---\n")

			ready := func(want bool) {
				t.Helper()
				var st struct {
					Ready *bool `json:"ready_to_archive"`
				}
				if err := json.Unmarshal([]byte(mustMH(t, l.root, "task", "status", "t1", "--json").stdout), &st); err != nil {
					t.Fatal(err)
				}
				if st.Ready == nil || *st.Ready != want {
					t.Errorf("ready_to_archive isn't %v", want)
				}
			}
			ready(true)

			// Another step's work never landed.
			extra := filepath.Join(l.taskDir, "app-extra")
			testutil.Git(t, l.app, "worktree", "add", "--quiet", "--no-track", "-b", "t1-extra", extra, l.base)
			testutil.Commit(t, extra, "work.txt", "extra\n", "Extra")
			ready(false)
			if r := mh(t, l.root, nil, "task", "archive", "t1"); r.code != 1 || !strings.Contains(r.stderr, "app-extra: branch t1-extra has commits") ||
				strings.Contains(r.stderr, "t1-step") || !exists(step) || !branchExists(t, l.app, "t1-step") {
				t.Fatalf("archive with unlanded work: %+v", r)
			}
			testutil.Git(t, l.app, "worktree", "remove", extra)
			testutil.Git(t, l.app, "branch", "--quiet", "-D", "t1-extra")

			ready(true)
			if r := mh(t, l.root, nil, "task", "archive", "t1"); r.code != 0 || r.stderr != "" {
				t.Fatalf("archive: %+v", r)
			}
			if branchExists(t, l.app, "t1") || branchExists(t, l.app, "t1-step") {
				t.Error("archive kept a branch")
			}
		})
	}
}

// TestLandRebase lands two commits after the default branch moved, with the
// approval and the review of the old ones, and then lands again.
func TestLandRebase(t *testing.T) {
	for _, branch := range []string{"main", "master"} {
		t.Run(branch, func(t *testing.T) {
			l := newLandRepo(t, branch)
			l.configure("merge_style = \"rebase\"\n")
			approved := l.work()
			l.review("final-review.md")
			theirs := l.upstream("theirs.txt", "theirs\n")
			l.refused(l.land(approved), branch+" moved from "+l.base[:12]+" to "+theirs[:12]+" since; rebase, run the checks, then land again with the same --approved")

			head := l.rebase()
			before := l.remote()
			l.landed(before, l.land(approved), head)
			first := l.record(theirs, head, 2, approved, approved)
			if r := l.land(approved); r.code != 0 || !strings.Contains(r.stdout, "already landed") {
				t.Errorf("the same command again: %+v", r)
			}
			l.recorded(first)

			theirs = l.upstream("work.txt", "one\n2\n")
			l.rebase()
			second := l.commit("fix.txt", "fix\n", "Fix CI")
			l.refused(l.land(second), "final-review: the final review notes/final-review.md covered ")
			l.review("final-review-2.md")
			before = l.remote()
			l.landed(before, l.land(strings.ToUpper(second)), second)
			l.recorded(first, l.record(theirs, second, 1, second, second))
			if r := mh(t, l.root, nil, "task", "archive", "t1"); r.code != 0 || r.stderr != "" {
				t.Errorf("archive: %+v", r)
			}
		})
	}
}

// refused checks a landing that was refused: want is in the message.
func (l *landRepo) refused(r result, want string) {
	l.Helper()
	if r.code != 1 || r.stdout != "" || !strings.HasSuffix(r.stderr, "(nothing was pushed)\n") || !strings.Contains(r.stderr, want) {
		l.Errorf("want a refusal with %q, got %+v", want, r)
	}
}

func TestLandRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		prep func(l *landRepo) (approved string, args []string) // after work and its final review
		want []string
	}{
		{"unmanaged", func(l *landRepo) (string, []string) {
			if err := os.RemoveAll(filepath.Join(l.taskDir, ".mh")); err != nil {
				l.Fatal(err)
			}
			return "", nil
		}, []string{"repo: "}},
		{"unknown repo", func(l *landRepo) (string, []string) { return "", []string{"--repo", "nope"} }, []string{"repo: "}},
		{"pull requests", func(l *landRepo) (string, []string) { l.configure("delivery = \"pr\"\n"); return "", nil }, []string{"repo: "}},
		{"unknown worktree", func(l *landRepo) (string, []string) { return "", []string{"--worktree", "app-x"} }, []string{"worktree: "}},
		{"uncommitted changes", func(l *landRepo) (string, []string) {
			writeFile(l.T, filepath.Join(l.wt, "new.txt"), "x")
			return "", nil
		}, []string{"worktree: "}},
		{"failed fetch", func(l *landRepo) (string, []string) {
			l.git("remote", "set-url", "origin", l.origin+"-gone")
			l.git("remote", "set-url", "--push", "origin", l.origin)
			return "", nil
		}, []string{"fetch: "}},
		{"unreadable landings", func(l *landRepo) (string, []string) { writeFile(l.T, l.landingsFile(), "not toml ["); return "", nil }, []string{"landings: "}},
		{"nothing to land", func(l *landRepo) (string, []string) { l.git("reset", "--quiet", "--hard", l.base); return "", nil }, []string{"nothing-to-land: "}},
		{"landed by hand, and not what was approved", func(l *landRepo) (string, []string) {
			l.git("push", "--quiet", "origin", "HEAD:"+l.branch)
			return l.base, nil
		}, []string{"nothing-to-land: "}},
		{"moved", func(l *landRepo) (string, []string) { l.upstream("theirs.txt", "x\n"); return "", nil }, []string{"fast-forward: "}},
		{"merge commit", func(l *landRepo) (string, []string) {
			l.upstream("theirs.txt", "x\n")
			l.git("fetch", "--quiet", "origin")
			l.git("merge", "--quiet", "--no-edit", "origin/"+l.branch)
			return l.git("rev-parse", "HEAD"), nil
		}, []string{"merge-commit: "}},
		{"another commit was approved", func(l *landRepo) (string, []string) { return l.git("rev-parse", "HEAD~1"), nil }, []string{"approval: "}},
		{"reworded since the approval", func(l *landRepo) (string, []string) {
			old := l.git("rev-parse", "HEAD")
			l.git("commit", "--quiet", "--amend", "-m", "Reworded")
			return old, nil
		}, []string{"approval: "}},
		{"approval of a branch name", func(l *landRepo) (string, []string) {
			l.git("branch", "deadbeef")
			return "deadbeef", nil
		}, []string{"approval: "}},
		{"fix after the review", func(l *landRepo) (string, []string) { return l.commit("work.txt", "one\n2\n", "Fix"), nil }, []string{"final-review: "}},
		{"failed review", func(l *landRepo) (string, []string) {
			script := filepath.Join(l.root, "script.json")
			writeFile(l.T, script, `{"exit_code":1}`)
			if r := mh(l.T, l.taskDir, []string{"MH_FAKE_SCRIPT=" + script}, "agent", "run", "reviewer", "--brief", "notes/brief.md", "--out", "notes/final-review-2.md"); r.code == 0 {
				l.Fatal("the review succeeded")
			}
			return "", nil
		}, []string{"final-review: "}},
		{"several", func(l *landRepo) (string, []string) {
			l.upstream("theirs.txt", "x\n")
			old := l.git("rev-parse", "HEAD")
			l.commit("work.txt", "one\n2\n", "Fix")
			return old, nil
		}, []string{"fast-forward: ", "approval: ", "final-review: "}},

		{"pre-push hook", func(l *landRepo) (string, []string) {
			l.hook(filepath.Join(l.app, ".git"), "pre-push", "echo the tests fail >&2; exit 1")
			return "", nil
		}, []string{"the tests fail"}},
		{"rejected by the remote", func(l *landRepo) (string, []string) {
			l.hook(l.origin, "pre-receive", "echo no landings today >&2; exit 1")
			return "", nil
		}, []string{"no landings today", "[remote rejected]"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLandRepo(t, "main")
			head := l.work()
			l.review("final-review.md")
			testutil.Git(t, l.origin, "tag", "v1", l.base)
			approved, args := tc.prep(l)
			if approved == "" {
				approved = head
			}
			records, _ := os.ReadFile(l.landingsFile())
			before := l.remote()
			r := l.land(approved, args...)
			if after := l.remote(); after != before {
				t.Fatalf("remote refs before:\n%s\nafter:\n%s", before, after)
			}
			for _, want := range tc.want {
				l.refused(r, want)
			}
			if got := strings.Count(r.stderr, "\n  - "); strings.HasSuffix(tc.want[0], ": ") && got != len(tc.want) {
				t.Errorf("%d problems, want %q: %s", got, tc.want, r.stderr)
			}
			if now, _ := os.ReadFile(l.landingsFile()); string(now) != string(records) {
				t.Errorf("landings changed: %s", now)
			}
		})
	}
}

// TestLandMovedMeanwhile moves the default branch between the checks and the push.
func TestLandMovedMeanwhile(t *testing.T) {
	l := newLandRepo(t, "main")
	head := l.work()
	l.review("final-review.md")
	other := testutil.Clone(t, l.origin)
	theirs := testutil.Commit(t, other, "theirs.txt", "x\n", "Upstream")
	l.hook(filepath.Join(l.app, ".git"), "pre-push", "unset $(git rev-parse --local-env-vars); git -C "+other+" push --quiet origin main")
	l.refused(l.land(head), "main moved meanwhile; rebase")
	if l.tip() != theirs {
		t.Errorf("main is at %s, want %s", l.tip(), theirs)
	}
	l.recorded()
}

func TestLandUnreviewed(t *testing.T) {
	l := newLandRepo(t, "main")
	head := l.work()
	l.refused(l.land(head), "there's no final review")
	before := l.remote()
	l.landed(before, l.land(head, "--unreviewed"), head)
	l.recorded(l.record(l.base, head, 2, head, ""))
}

// TestLandStepWorktree lands from a worktree other than the main one.
func TestLandStepWorktree(t *testing.T) {
	l := newLandRepo(t, "main")
	l.configure("final_review = false\n")
	mustMH(t, l.taskDir, "task", "add-worktree", "app", "--name", "step")
	head := testutil.Commit(t, filepath.Join(l.taskDir, "app-step"), "work.txt", "one\n", "Step 1")
	before := l.remote()
	l.landed(before, l.land(head, "--worktree", "app-step"), head)
	want := l.record(l.base, head, 1, head, "")
	want.Worktree, want.Branch = "app-step", "t1-step"
	l.recorded(want)
}

// TestLandWithoutSync has a main checkout that can't be fast-forwarded.
func TestLandWithoutSync(t *testing.T) {
	l := newLandRepo(t, "main")
	head := l.work()
	testutil.Commit(t, l.app, "local.txt", "x\n", "Local")
	r := l.land(head, "--unreviewed")
	if r.code != 0 || l.tip() != head || !strings.Contains(r.stdout, "app: landed "+head) || strings.Contains(r.stdout, "pulled") ||
		!strings.Contains(r.stderr, "mh: warning: the main checkout of app wasn't synced, but the landing stands") {
		t.Errorf("land: %+v", r)
	}
	l.recorded(l.record(l.base, head, 2, head, ""))
}

// TestLandRecovers adds the record of a push that an earlier run, or the user, made.
func TestLandRecovers(t *testing.T) {
	l := newLandRepo(t, "main")
	head := l.work()
	l.review("final-review.md")

	// The record can't be written after the push.
	l.hook(filepath.Join(l.app, ".git"), "pre-push", "mkdir '"+l.landingsFile()+"'")
	r := l.land(head)
	if r.code != 1 || strings.Contains(r.stderr, "nothing was pushed") ||
		!strings.Contains(r.stderr, "is on origin/main, but the landing couldn't be recorded") || !strings.Contains(r.stderr, "--approved "+head) {
		t.Fatalf("unwritable record: %+v", r)
	}
	if l.tip() != head {
		t.Fatalf("main is at %s", l.tip())
	}
	if err := os.Remove(l.landingsFile()); err != nil {
		t.Fatal(err)
	}

	l.upstream("work.txt", "ONE\n")
	before := l.remote()
	r = l.land(head)
	if r.code != 0 || r.stderr != "" || !strings.Contains(r.stdout, head+" had already landed on main; added the missing record") ||
		!strings.Contains(r.stdout, "app: pulled main") || l.remote() != before {
		t.Errorf("recover: %+v", r)
	}
	l.recorded(l.record("", head, 0, head, head))
	if r := mh(t, l.root, nil, "task", "archive", "t1"); r.code != 0 || r.stderr != "" {
		t.Errorf("archive: %+v", r)
	}
}

// TestLandUnclearPush breaks the connection to the remote around its update of the branch.
func TestLandUnclearPush(t *testing.T) {
	const die = "kill -9 $PPID"
	for _, tc := range []struct {
		name, hook, script string
		arrives            bool
		want               string // in the error, or "" if it counts as landed
	}{
		{"before the update", "pre-receive", die, false, "can't tell whether it may still arrive"},
		{"after the update", "reference-transaction", `[ "$1" != committed ] || ` + die, true, ""},
		{"after the update, and the remote is gone", "reference-transaction", `[ "$1" != committed ] || { mv "$PWD" "$PWD-gone"; ` + die + `; }`, true, "can't tell whether"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLandRepo(t, "main")
			head := l.work()
			l.review("final-review.md")
			l.hook(l.origin, tc.hook, tc.script)
			before := l.remote()
			r := l.land(head)
			if exists(l.origin + "-gone") {
				if err := os.Rename(l.origin+"-gone", l.origin); err != nil {
					t.Fatal(err)
				}
			}
			if strings.Contains(r.stderr, "nothing was pushed") {
				t.Errorf("claims that nothing was pushed: %+v", r)
			}
			if arrived := l.tip() == head; arrived != tc.arrives || !arrived && l.remote() != before {
				t.Fatalf("arrived: %v; %+v", arrived, r)
			}
			if tc.want == "" {
				if r.code != 0 || !strings.Contains(r.stderr, "mh: warning: git push failed, but "+head[:12]+" is on origin/main") {
					t.Errorf("land: %+v", r)
				}
				l.recorded(l.record(l.base, head, 2, head, head))
				return
			}
			if r.code != 1 || !strings.Contains(r.stderr, tc.want) || !strings.Contains(r.stderr, "run the same command again") {
				t.Errorf("want %q, got %+v", tc.want, r)
			}
			l.recorded()

			if err := os.Remove(filepath.Join(l.origin, "hooks", tc.hook)); err != nil {
				t.Fatal(err)
			}
			if r = l.land(head); r.code != 0 || l.tip() != head {
				t.Errorf("the same command again: %+v", r)
			}
			want := l.record(l.base, head, 2, head, head)
			if tc.arrives {
				want.Before, want.Commits = "", 0
			}
			l.recorded(want)
		})
	}
}

// TestLandInterrupted ends mh while git pushes, before and after the remote
// updates its branch.
func TestLandInterrupted(t *testing.T) {
	for name, arrives := range map[string]bool{"before the update": false, "after the update": true} {
		t.Run(name, func(t *testing.T) {
			l := newLandRepo(t, "main")
			head := l.work()
			l.review("final-review.md")
			marker := filepath.Join(l.root, "marker")
			script := "touch '" + marker + "'; while [ -e '" + marker + "' ]; do sleep 0.05; done"
			if arrives {
				l.hook(l.origin, "post-receive", script)
			} else {
				l.hook(filepath.Join(l.app, ".git"), "pre-push", script)
			}
			var errOut strings.Builder
			cmd := exec.Command(mhBin, "task", "land", "t1", "--repo", "app", "--approved", head)
			cmd.Dir, cmd.Stderr = l.root, &errOut
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(10 * time.Second); !exists(marker) && time.Now().Before(deadline); {
				time.Sleep(20 * time.Millisecond)
			}
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			time.Sleep(200 * time.Millisecond)
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}
			_ = cmd.Wait()
			code, stderr := cmd.ProcessState.ExitCode(), errOut.String()
			if arrives {
				if code != 0 || l.tip() != head || !strings.Contains(stderr, "git push failed, but") || !strings.Contains(stderr, "mh repo sync app") {
					t.Errorf("exit %d, %s", code, stderr)
				}
				l.recorded(l.record(l.base, head, 2, head, head))
			} else {
				if code != 1 || l.tip() != l.base || strings.Contains(stderr, "nothing was pushed") || !strings.Contains(stderr, "can't tell") {
					t.Errorf("exit %d, %s", code, stderr)
				}
				l.recorded()
			}
		})
	}
}

// TestLandOnTerminal leaves --approved out, in a pane of a private tmux server.
func TestLandOnTerminal(t *testing.T) {
	l := newLandRepo(t, "main")
	sock := testutil.Tmux(t)
	head := l.work()
	run := func(answer, want string, args ...string) string {
		t.Helper()
		return onTerminal(t, sock, answer, want, append([]string{"task", "land", "t1", "--repo", "app"}, args...)...)
	}

	before := l.remote()
	if s := run("", "exit 1"); !strings.Contains(s, "- final-review: there's no final review") || !strings.Contains(s, "(nothing was pushed)") || strings.Contains(s, "[y/N]") {
		t.Errorf("with a problem:\n%s", s)
	}
	if s := run("n", "exit 1", "--unreviewed"); !strings.Contains(s, "Land "+head[:12]+" on main? [y/N]") || !strings.Contains(s, "not approved (nothing was pushed)") {
		t.Errorf("no:\n%s", s)
	}
	if l.remote() != before {
		t.Fatalf("remote refs before:\n%s\nafter:\n%s", before, l.remote())
	}
	l.recorded()
	if s := run("y", "exit 0", "--unreviewed"); !strings.Contains(s, "Step 2") || !strings.Contains(s, "app: landed "+head) {
		t.Errorf("yes:\n%s", s)
	}
	if l.tip() != head {
		t.Errorf("main is at %s", l.tip())
	}
	l.recorded(l.record(l.base, head, 2, head, ""))
	if s := run("", "exit 0"); !strings.Contains(s, head+" already landed on main") {
		t.Errorf("already landed:\n%s", s)
	}
}

// TestLandPushesOnlyTheCommit has git config that would push more.
func TestLandPushesOnlyTheCommit(t *testing.T) {
	l := newLandRepo(t, "main")
	head := l.work()
	l.review("final-review.md")
	l.git("tag", "-a", "-m", "v2", "v2")
	l.git("config", "push.followTags", "true")
	l.git("config", "remote.origin.push", "+refs/heads/*:refs/heads/*")
	before := l.remote()
	l.landed(before, l.land(head), head)
	if refs := strings.Count(l.remote(), "\n"); refs != strings.Count(before, "\n") {
		t.Errorf("remote refs:\n%s", l.remote())
	}
}

func TestLandUsage(t *testing.T) {
	l := newLandRepo(t, "main")
	head := l.work()
	before := l.remote()
	for _, args := range [][]string{
		{"t1", "--approved", head},
		{"t1", "--repo", "", "--approved", head},
		{"t1", "--repo", "app"},
		{"t1", "--repo", "app", "--approved", ""},
		{"t1", "--repo", "app", "--approved", "HEAD"},
		{"t1", "--repo", "app", "--approved", "t1"},
		{"t1", "--repo", "app", "--approved", head[:6]},
		{"t1", "--repo", "app", "--approved", head + "^"},
		{"t1", "--repo", "app", "--approved", head, "--worktree", ""},
		{"", "--repo", "app", "--approved", head},
		{"t1", "t2", "--repo", "app", "--approved", head},
		{"t1", "--repo", "app", "--approved", head, "--force"},
	} {
		if r := mh(t, l.taskDir, nil, append([]string{"task", "land"}, args...)...); r.code != 2 {
			t.Errorf("%q: %+v", args, r)
		}
	}
	if after := l.remote(); after != before {
		t.Errorf("remote refs before:\n%s\nafter:\n%s", before, after)
	}
}
