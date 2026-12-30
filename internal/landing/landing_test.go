package landing

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/testutil"
)

var ctx = context.Background()

const target = "refs/remotes/origin/main"

// setup returns a clone whose origin/main has base.txt.
func setup(t *testing.T) string {
	t.Helper()
	testutil.Env(t)
	clone := testutil.Clone(t, testutil.Origin(t))
	testutil.Commit(t, clone, "base.txt", lines(nil), "Add base.txt")
	testutil.Git(t, clone, "push", "--quiet", "origin", "main")
	return clone
}

// lines is base.txt, whose lines are la to lt, with some of them replaced.
func lines(replace map[int]string) string {
	var sb strings.Builder
	for i := 1; i <= 20; i++ {
		l, ok := replace[i]
		if !ok {
			l = "l" + string(rune('a'+i-1)) + "\n"
		}
		sb.WriteString(l)
	}
	return sb.String()
}

func write(t *testing.T, dir, file, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

type edit func(t *testing.T, dir string)

func put(file, content string) edit {
	return func(t *testing.T, dir string) { t.Helper(); write(t, dir, file, content) }
}

// base replaces the given lines of base.txt, keeping what upstream put above them.
func base(replace map[int]string) edit {
	return func(t *testing.T, dir string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, "base.txt"))
		if err != nil {
			t.Fatal(err)
		}
		first, _, _ := strings.Cut(string(b), "la\n")
		write(t, dir, "base.txt", first+lines(replace))
	}
}

func git(args ...string) edit {
	return func(t *testing.T, dir string) { t.Helper(); testutil.Git(t, dir, args...) }
}

func chmod(file string) edit {
	return func(t *testing.T, dir string) {
		t.Helper()
		if err := os.Chmod(filepath.Join(dir, file), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// commit makes one commit per edit on top of origin/main, and returns the last.
func commit(t *testing.T, dir string, edits []edit) string {
	t.Helper()
	testutil.Git(t, dir, "checkout", "--quiet", "--detach", target)
	for _, e := range edits {
		e(t, dir)
		testutil.Git(t, dir, "add", "-A")
		testutil.Git(t, dir, "commit", "--quiet", "--allow-empty", "-m", "Change")
	}
	return testutil.Git(t, dir, "rev-parse", "HEAD")
}

func TestSameChange(t *testing.T) {
	const binary = "\x00\x01index \n@@ \x02\n"
	other := put("other.txt", "x\n")
	added := base(map[int]string{10: "lj\nnew\n"})
	nop := func(*testing.T, string) {}
	for _, tc := range []struct {
		name     string
		upstream edit // on origin/main between a and b, so b is rebased; nil for the same base
		a, b     []edit
		want     bool
	}{
		{"squash", nil, []edit{put("a.txt", "a\n"), put("b.txt", "b\n")},
			[]edit{func(t *testing.T, dir string) { write(t, dir, "a.txt", "a\n"); write(t, dir, "b.txt", "b\n") }}, true},
		{"reorder", nil, []edit{put("a.txt", "a\n"), put("b.txt", "b\n")}, []edit{put("b.txt", "b\n"), put("a.txt", "a\n")}, true},
		{"reverted on the way", nil, []edit{put("a.txt", "x\n"), put("a.txt", "a\n")}, []edit{put("a.txt", "a\n")}, true},
		{"clean rebase", other, []edit{added}, []edit{added}, true},
		{"squash and rebase", other, []edit{put("a.txt", "a\n"), added}, []edit{func(t *testing.T, dir string) { put("a.txt", "a\n")(t, dir); added(t, dir) }}, true},
		{"rebase with changes next to it", base(map[int]string{1: "top\nla\n", 8: "HH\n", 12: "LL\n"}), []edit{added},
			[]edit{base(map[int]string{8: "HH\n", 10: "lj\nnew\n", 12: "LL\n"})}, true},
		{"edited line", nil, []edit{added}, []edit{base(map[int]string{10: "lj\nnewer\n"})}, false},
		{"edited line, rebased", other, []edit{added}, []edit{base(map[int]string{10: "lj\nnewer\n"})}, false},
		{"one more file, rebased", other, []edit{added}, []edit{added, put("a.txt", "a\n")}, false},
		{"mode change", nil, []edit{chmod("base.txt")}, []edit{nop}, false},
		{"mode change, rebased", other, []edit{chmod("base.txt")}, []edit{chmod("base.txt")}, true},
		{"mode lost in the rebase", other, []edit{added, chmod("base.txt")}, []edit{added}, false},
		{"binary, rebased", other, []edit{put("a.bin", binary)}, []edit{put("a.bin", binary)}, true},
		{"edited binary, rebased", other, []edit{put("a.bin", binary)}, []edit{put("a.bin", binary+"x")}, false},
		{"rename, rebased", other, []edit{git("mv", "base.txt", "new.txt")}, []edit{git("mv", "base.txt", "new.txt")}, true},
		{"copy instead of a rename, rebased", other, []edit{git("mv", "base.txt", "new.txt")}, []edit{put("new.txt", lines(nil))}, false},
		{"empty change", nil, []edit{nop}, []edit{nop, nop}, false},
		{"empty change, rebased", other, []edit{nop}, []edit{nop}, false},
		{"line moved within its file", nil, []edit{added}, []edit{base(map[int]string{15: "lo\nnew\n"})}, false},
		// A known limit of comparing without @@ lines (design M2 §5.1).
		{"line moved within its file, rebased", other, []edit{added}, []edit{base(map[int]string{15: "lo\nnew\n"})}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := setup(t)
			a := commit(t, repo, tc.a)
			if tc.upstream != nil {
				commit(t, repo, []edit{tc.upstream})
				testutil.Git(t, repo, "push", "--quiet", "origin", "HEAD:main")
			}
			b := commit(t, repo, tc.b)
			if a == b {
				t.Fatal("test setup: a and b are the same commit")
			}
			for _, p := range [][2]string{{a, b}, {b, a}} {
				if got, err := SameChange(ctx, repo, p[0], p[1], target); err != nil || got != tc.want {
					t.Errorf("SameChange = %v, %v; want %v", got, err, tc.want)
				}
			}
			for _, c := range []string{a, b} {
				if got, err := SameChange(ctx, repo, c, c, target); err != nil || !got {
					t.Errorf("a commit and itself: %v, %v", got, err)
				}
			}
		})
	}
}

func TestSameChangeWithoutHistory(t *testing.T) {
	repo := setup(t)
	a := commit(t, repo, []edit{put("a.txt", "a\n")})
	testutil.Git(t, repo, "checkout", "--quiet", "--orphan", "root")
	testutil.Git(t, repo, "commit", "--quiet", "-m", "Unrelated root")
	if got, err := SameChange(ctx, repo, a, "refs/heads/root", target); err != nil || got {
		t.Errorf("unrelated history: %v, %v", got, err)
	}
	if _, err := SameChange(ctx, repo, a, strings.Repeat("1", 40), target); err == nil {
		t.Error("no error for a missing commit")
	}
}

func TestRecords(t *testing.T) {
	dir := t.TempDir()
	if got, err := Load(dir); got != nil || err != nil {
		t.Fatalf("without a file: %v, %v", got, err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".mh"), 0o755); err != nil {
		t.Fatal(err)
	}
	sha := func(c string) string { return strings.Repeat(c, 40) }
	at := time.Date(2026, 12, 24, 18, 4, 5, 0, time.UTC)
	want := []Record{
		{Repo: "api", Worktree: "api", Branch: "fix", DefaultBranch: "main", Before: sha("1"), SHA: sha("2"), Commits: 1,
			Approved: sha("2"), Reviewed: sha("3"), Landed: at},
		{Repo: "web", Worktree: "web-x", Branch: "fix", DefaultBranch: "master", SHA: sha("4"), Approved: sha("4"), Landed: at.Add(time.Hour)},
	}
	first := want[0]
	first.Landed = at.Add(300 * time.Millisecond).In(time.FixedZone("", 3600))
	for _, r := range []Record{first, want[1]} {
		if err := Append(dir, r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Load(dir)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v\nwant %+v", got, err, want)
	}
	if web := ForRepo(got, "web"); len(web) != 1 || web[0].SHA != sha("4") {
		t.Errorf("ForRepo: %+v", web)
	}
	path := filepath.Join(dir, ".mh", FileName)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if wantText := `[[landings]]
repo = "api"
worktree = "api"
branch = "fix"
default_branch = "main"
before = "` + sha("1") + `"
sha = "` + sha("2") + `"
commits = 1
approved = "` + sha("2") + `"
reviewed = "` + sha("3") + `"
landed = 2026-12-24T18:04:05Z
`; !strings.HasPrefix(string(b), wantText) {
		t.Errorf("file:\n%s\nwant:\n%s", b, wantText)
	}

	if err := Append(dir, Record{Repo: "api", SHA: "main"}); err == nil {
		t.Error("Append took a branch name as the sha")
	}
	for _, text := range []string{
		"not toml [",
		"[[landings]]\nrepo = \"api\"\n",
		"[[landings]]\nrepo = \"api\"\nsha = \"" + sha("2") + "\"\nreviewed = \"main\"\n",
	} {
		write(t, filepath.Dir(path), FileName, text)
		if got, err := Load(dir); err == nil || got != nil || !strings.Contains(err.Error(), path) {
			t.Errorf("Load of %q: %v, %v", text, got, err)
		}
		if err := Append(dir, want[0]); err == nil {
			t.Errorf("Append replaced %q", text)
		}
		if b, _ := os.ReadFile(path); string(b) != text {
			t.Errorf("the file is now:\n%s", b)
		}
	}
}

// landed squashes work onto origin/main, then changes the same line there
// again, so that only a record shows that work has landed.
func landed(t *testing.T, repo string) (work, sha string) {
	t.Helper()
	work = commit(t, repo, []edit{base(map[int]string{5: "one\n"}), base(map[int]string{5: "two\n"})})
	sha = commit(t, repo, []edit{base(map[int]string{5: "two\n"})})
	base(map[int]string{5: "later\n"})(t, repo)
	testutil.Git(t, repo, "commit", "--quiet", "-am", "Change it again")
	testutil.Git(t, repo, "push", "--quiet", "origin", "HEAD:main")
	return work, sha
}

func wantVerdict(t *testing.T, repo, rev, pushed string, landings []Record, want Verdict) {
	t.Helper()
	if got, err := Safe(ctx, repo, rev, pushed, target, landings, nil); err != nil || got != want {
		t.Errorf("Safe = %s, %v; want %s", got, err, want)
	}
}

func TestSafeWithoutRecords(t *testing.T) {
	repo := setup(t)
	wantVerdict(t, repo, "refs/heads/main", "", nil, Landed)

	work := commit(t, repo, []edit{put("a.txt", "a\n")})
	wantVerdict(t, repo, work, "", nil, Unique)
	testutil.Git(t, repo, "push", "--quiet", "origin", "HEAD:refs/heads/work")
	wantVerdict(t, repo, work, "refs/remotes/origin/work", nil, Pushed)
	wantVerdict(t, repo, work, "", nil, Unique)

	commit(t, repo, []edit{put("b.txt", "b\n"), put("a.txt", "a\n")})
	testutil.Git(t, repo, "push", "--quiet", "origin", "HEAD:main")
	wantVerdict(t, repo, work, "", nil, Contained)

	if v, err := Safe(ctx, repo, "refs/heads/none", "", target, nil, nil); err == nil || v != Unique {
		t.Errorf("missing branch: %s, %v", v, err)
	}
}

func TestSafeRecorded(t *testing.T) {
	repo := setup(t)
	work, sha := landed(t, repo)
	step := testutil.Git(t, repo, "rev-parse", work+"~1")
	wantVerdict(t, repo, work, "", nil, Unique)
	wantVerdict(t, repo, sha, "", nil, Landed)

	reviewed := Record{Repo: "app", SHA: sha, Approved: sha, Reviewed: work}
	approved := Record{Repo: "app", SHA: sha, Approved: work}
	for _, r := range []Record{reviewed, approved} {
		wantVerdict(t, repo, work, "", []Record{r}, Landed)
		wantVerdict(t, repo, step, "", []Record{{Repo: "app", SHA: sha, Approved: sha}, r}, Landed)
	}

	testutil.Git(t, repo, "checkout", "--quiet", "--detach", work)
	more := testutil.Commit(t, repo, "more.txt", "more\n", "Work after the landing")
	wantVerdict(t, repo, more, "", []Record{reviewed}, Unique)

	gone := strings.Repeat("1", 40)
	wantVerdict(t, repo, work, "", []Record{{Repo: "app", SHA: sha, Approved: gone, Reviewed: gone}}, Unique)
	wantVerdict(t, repo, work, "", []Record{{Repo: "app", SHA: gone, Approved: work}}, Unique)
	wantVerdict(t, repo, work, "", []Record{{Repo: "app", SHA: sha, Approved: gone, Reviewed: work}}, Landed)

	// The default branch was reset to before the landing, so the work is lost there.
	testutil.Git(t, repo, "push", "--quiet", "--force", "origin", sha+"~1:main")
	wantVerdict(t, repo, work, "", []Record{reviewed}, Unique)
}

func TestSafeCancelled(t *testing.T) {
	repo := setup(t)
	work, sha := landed(t, repo)
	c, cancel := context.WithCancel(ctx)
	cancel()
	if ok, err := inLanding(c, repo, work, target, Record{SHA: sha, Approved: work}); err == nil || ok {
		t.Errorf("cancelled: %v, %v", ok, err)
	}
}

// round is a task branch, work, checked out in repo.
type round struct {
	*testing.T
	repo string
}

func newRound(t *testing.T) *round {
	t.Helper()
	repo := setup(t)
	testutil.Git(t, repo, "checkout", "--quiet", "-b", "work", target)
	return &round{t, repo}
}

func (r *round) git(args ...string) string { r.Helper(); return testutil.Git(r, r.repo, args...) }

// line commits another text for line 5 of base.txt.
func (r *round) line(text string) string {
	r.Helper()
	base(map[int]string{5: text + "\n"})(r.T, r.repo)
	r.git("commit", "--quiet", "-am", text)
	return r.git("rev-parse", "HEAD")
}

// step commits text on a new branch, and merges it into work.
func (r *round) step(branch, text string) {
	r.Helper()
	r.git("checkout", "--quiet", "-b", branch)
	r.line(text)
	r.git("checkout", "--quiet", "work")
	r.git("merge", "--quiet", "--no-ff", "-m", "Merge "+branch, branch)
}

// file commits a new file.
func (r *round) file(name string) string {
	r.Helper()
	return testutil.Commit(r, r.repo, name, name+"\n", name)
}

func (r *round) squash() string {
	r.Helper()
	r.git("reset", "--quiet", "--soft", target)
	r.git("commit", "--quiet", "-m", "Squash")
	return r.git("rev-parse", "HEAD")
}

// upstream commits an edit to origin/main, and leaves work checked out.
func (r *round) upstream(e edit) string {
	r.Helper()
	commit(r.T, r.repo, []edit{e})
	r.git("push", "--quiet", "origin", "HEAD:main")
	r.git("checkout", "--quiet", "work")
	return r.git("rev-parse", target)
}

// land pushes HEAD, and then changes line 5 in origin/main again.
func (r *round) land(reviewed string) Record {
	r.Helper()
	sha := r.git("rev-parse", "HEAD")
	before := r.git("rev-parse", target)
	r.git("push", "--quiet", "origin", "HEAD:main")
	r.upstream(base(map[int]string{5: "later\n"}))
	return Record{Repo: "app", Branch: "work", Before: before, SHA: sha, Approved: sha, Reviewed: reviewed}
}

// TestSafeReplacedTip has a step branch, step, whose commits only an earlier tip
// of the task branch has. The default branch changed the same line again.
func TestSafeReplacedTip(t *testing.T) {
	other := put("other.txt", "x\n")
	// again changes the line after a squash, and squashes that too.
	again := func(r *round) Record {
		r.Helper()
		r.squash()
		reviewed := r.line("two")
		r.squash()
		return r.land(reviewed)
	}
	restart := func(r *round, picks ...string) {
		r.Helper()
		r.upstream(other)
		r.git("reset", "--quiet", "--hard", target)
		r.git(append([]string{"cherry-pick"}, picks...)...)
	}
	head := func(r *round) string { r.Helper(); return r.git("rev-parse", "HEAD") }
	// recommit is restart with a commit of its own, which looks like a squash.
	recommit := func(r *round, pick string) {
		r.Helper()
		r.upstream(other)
		r.git("reset", "--quiet", "--hard", target)
		r.git("cherry-pick", "--no-commit", pick)
		r.git("commit", "--quiet", "-m", "Again")
	}
	// pullRebase has the second review's rounds with a git pull in between, which rebases.
	pullRebase := func(args ...string) func(r *round) Record {
		return func(r *round) Record {
			r.Helper()
			r.step("step", "one")
			r.squash()
			r.upstream(other)
			r.git(args...)
			if msg := r.git("log", "-g", "-1", "--format=%gs", "work"); !strings.HasPrefix(msg, "pull") || !strings.Contains(msg, " (finish): ") {
				r.Fatalf("git %q logged %q", args, msg)
			}
			reviewed := r.line("two")
			r.squash()
			return r.land(reviewed)
		}
	}
	// pullPicked is restart with the pick made on another branch, and then pulled.
	pullPicked := func(r *round, pick, how, logged string) {
		r.Helper()
		r.upstream(other)
		r.git("checkout", "--quiet", "-b", "picked", target)
		r.git("cherry-pick", pick)
		r.git("checkout", "--quiet", "work")
		r.git("reset", "--quiet", "--hard", target)
		r.git("pull", "--quiet", "--no-rebase", "--no-edit", how, ".", "picked")
		if msg := r.git("log", "-g", "-1", "--format=%gs", "work"); !strings.HasPrefix(msg, "pull") || !strings.Contains(msg, logged) {
			r.Fatalf("git pull %s logged %q", how, msg)
		}
	}
	// undone squashes a step, and takes its file out again. That gives the tip the
	// change of the commit before the step, which is no longer in its history.
	undone := func(r *round) (before string) {
		r.Helper()
		before = r.line("one")
		r.git("checkout", "--quiet", "-b", "step")
		r.file("x.txt")
		r.git("checkout", "--quiet", "work")
		r.git("merge", "--quiet", "--no-ff", "-m", "Merge step", "step")
		r.squash()
		r.git("rm", "--quiet", "x.txt")
		r.git("commit", "--quiet", "-m", "Remove x.txt")
		return before
	}
	// more changes the line again, so that the landing has another change than its earlier tips.
	more := func(r *round) Record {
		r.Helper()
		return r.land(r.line("three"))
	}
	moveLine := func(r *round, line int, text string) string {
		r.Helper()
		base(map[int]string{line: text})(r.T, r.repo)
		r.git("commit", "--quiet", "-am", "Edit")
		return head(r)
	}
	// moved has a step that only moves the line that the returned commit adds.
	moved := func(r *round) (added string) {
		r.Helper()
		added = moveLine(r, 5, "le\nnew\n")
		r.git("checkout", "--quiet", "-b", "step")
		moveLine(r, 15, "lo\nnew\n")
		r.git("checkout", "--quiet", "work")
		r.git("merge", "--quiet", "--no-ff", "-m", "Merge step", "step")
		return added
	}
	// landReordered lands the picks, and then y.txt changes in origin/main.
	landReordered := func(r *round) Record {
		r.Helper()
		l := r.land(head(r))
		r.upstream(put("y.txt", "later\n"))
		return l
	}
	// reordered drops a step that undoes the first of two commits, and picks the second one first.
	reordered := func(r *round) (one string) {
		r.Helper()
		one = r.line("one")
		y := r.file("y.txt")
		r.git("checkout", "--quiet", "-b", "step")
		base(nil)(r.T, r.repo)
		r.git("commit", "--quiet", "-am", "Undo one")
		r.git("checkout", "--quiet", "work")
		r.git("merge", "--quiet", "--no-ff", "-m", "Merge step", "step")
		restart(r, y)
		return one
	}
	for _, tc := range []struct {
		name string
		run  func(r *round) Record
		want Verdict
	}{
		{"second review", func(r *round) Record {
			r.step("step", "one")
			return again(r)
		}, Landed},
		{"three rounds", func(r *round) Record {
			r.step("step", "zero")
			r.squash()
			r.line("one")
			return again(r)
		}, Landed},
		{"rebased between the rounds", func(r *round) Record {
			r.step("step", "one")
			r.squash()
			r.upstream(other)
			r.git("rebase", "--quiet", target)
			reviewed := r.line("two")
			r.squash()
			return r.land(reviewed)
		}, Landed},
		{"rebased before the squash", func(r *round) Record {
			r.step("step", "one")
			r.upstream(other)
			r.git("rebase", "--quiet", target)
			return again(r)
		}, Landed},
		{"without a review", func(r *round) Record {
			r.step("step", "one")
			l := again(r)
			l.Reviewed = ""
			return l
		}, Landed},
		{"without a second squash", func(r *round) Record {
			r.step("step", "one")
			r.squash()
			return r.land(r.line("two"))
		}, Landed},
		{"without a second squash or a review", func(r *round) Record {
			r.step("step", "one")
			r.squash()
			r.line("two")
			return r.land("")
		}, Landed},
		{"next to another step", func(r *round) Record {
			r.git("checkout", "--quiet", "-b", "parallel")
			r.file("p.txt")
			r.git("checkout", "--quiet", "work")
			r.step("step", "one")
			r.git("merge", "--quiet", "--no-ff", "-m", "Merge parallel", "parallel")
			return again(r)
		}, Landed},
		{"squashed with a mixed reset", func(r *round) Record {
			r.step("step", "one")
			r.git("reset", "--quiet", target)
			r.git("commit", "--quiet", "-am", "Squash")
			return again(r)
		}, Landed},
		{"squash amended", func(r *round) Record {
			r.step("step", "one")
			r.squash()
			r.git("commit", "--quiet", "--amend", "-m", "Reworded")
			r.line("two")
			return r.land("")
		}, Landed},
		{"squashed into the first commit", func(r *round) Record {
			first := r.line("zero")
			r.step("step", "one")
			r.git("reset", "--quiet", "--soft", first)
			r.git("commit", "--quiet", "--amend", "-m", "Squash")
			r.line("two")
			return r.land("")
		}, Landed},
		{"rebased twice, without a squash", func(r *round) Record {
			r.step("step", "one")
			r.upstream(other)
			r.git("rebase", "--quiet", target)
			r.upstream(put("other.txt", "y\n"))
			r.git("pull", "--rebase", "--quiet", "origin", "main")
			r.line("two")
			return r.land("")
		}, Landed},
		{"rebased by pull.rebase", pullRebase("-c", "pull.rebase=true", "pull"), Landed},
		{"rebased by pull.rebase, with a branch", pullRebase("-c", "pull.rebase=true", "pull", "origin", "main"), Landed},
		{"rebased by pull -r", pullRebase("pull", "-r"), Landed},
		{"rebased by pull --quiet --rebase", pullRebase("pull", "--quiet", "--rebase", "origin", "main"), Landed},

		{"never merged", func(r *round) Record {
			r.git("checkout", "--quiet", "-b", "step")
			r.line("mine")
			r.git("checkout", "--quiet", "work")
			r.line("one")
			return again(r)
		}, Unique},
		{"commit after its merge", func(r *round) Record {
			r.step("step", "one")
			r.git("checkout", "--quiet", "step")
			r.line("more")
			r.git("checkout", "--quiet", "work")
			return again(r)
		}, Unique},
		{"dropped with a reset", func(r *round) Record {
			r.line("one")
			r.step("step", "mine")
			r.git("reset", "--quiet", "--hard", "HEAD~1")
			return again(r)
		}, Unique},
		{"partly left out of the squash", func(r *round) Record {
			r.git("checkout", "--quiet", "-b", "step")
			r.file("extra.txt")
			r.git("checkout", "--quiet", "work")
			r.git("merge", "--quiet", "--ff-only", "step")
			r.step("step-2", "one")
			r.git("branch", "--force", "step", "step-2")
			r.git("reset", "--quiet", "--soft", target)
			r.git("rm", "--quiet", "--force", "extra.txt")
			r.git("commit", "--quiet", "-m", "Squash without extra.txt")
			return again(r)
		}, Unique},

		// The step undoes the line's last change, which gives it an earlier commit's.
		{"undo after a landed series", func(r *round) Record {
			r.line("one")
			l := r.land(r.line("two"))
			r.step("step", "one")
			return l
		}, Unique},
		{"undo after a landed squash", func(r *round) Record {
			r.line("one")
			reviewed := r.line("two")
			r.squash()
			l := r.land(reviewed)
			r.step("step", "one")
			return l
		}, Unique},
		{"undo dropped after the landing", func(r *round) Record {
			r.line("one")
			l := r.land(r.line("two"))
			r.step("step", "one")
			r.git("reset", "--quiet", "--hard", l.SHA)
			return l
		}, Unique},
		{"undo dropped before the landing", func(r *round) Record {
			r.line("one")
			two := r.line("two")
			r.step("step", "one")
			r.git("reset", "--quiet", "--hard", two)
			return r.land(two)
		}, Unique},
		{"undo dropped, then rebased", func(r *round) Record {
			r.line("one")
			two := r.line("two")
			r.step("step", "one")
			r.git("reset", "--quiet", "--hard", two)
			r.upstream(other)
			r.git("rebase", "--quiet", target)
			return r.land(head(r))
		}, Unique},
		{"undo dropped, and the series picked again", func(r *round) Record {
			one, two := r.line("one"), r.line("two")
			r.step("step", "one")
			restart(r, one, two)
			return r.land(head(r))
		}, Unique},
		{"undo dropped, and the first commit made again", func(r *round) Record {
			one := r.line("one")
			r.line("two")
			r.step("step", "one")
			recommit(r, one)
			return r.land(r.line("two"))
		}, Unique},
		{"undone by a revert commit", func(r *round) Record {
			r.line("one")
			r.step("step", "mine")
			r.git("revert", "--no-edit", "-m", "1", "HEAD")
			return again(r)
		}, Unique},
		// A comparison after a rebase can't see that a line moved.
		{"line moved, dropped, and the rest committed again", func(r *round) Record {
			added := moved(r)
			recommit(r, added)
			l := r.land(head(r))
			r.upstream(put("base.txt", "all new\n"))
			return l
		}, Unique},
		{"line moved, then upstream merged, dropped, and the rest committed again", func(r *round) Record {
			added := moved(r)
			r.upstream(put("u1.txt", "x\n"))
			r.git("merge", "--quiet", "--no-ff", "-m", "Merge upstream", target)
			recommit(r, added)
			l := r.land(head(r))
			r.upstream(put("base.txt", "all new\n"))
			return l
		}, Unique},

		// Going back to an earlier state isn't a replacement of the undo.
		{"undo after a squash, dropped with a reset", func(r *round) Record {
			one := undone(r)
			r.git("reset", "--quiet", "--hard", one)
			return more(r)
		}, Unique},
		{"undo after a squash, dropped, and the rest picked again", func(r *round) Record {
			restart(r, undone(r))
			return more(r)
		}, Unique},
		{"undo after a squash, dropped, and the rest pulled with a fast-forward", func(r *round) Record {
			pullPicked(r, undone(r), "--ff-only", ": Fast-forward")
			return more(r)
		}, Unique},
		{"undo after a squash, dropped, and the rest pulled with a merge", func(r *round) Record {
			pullPicked(r, undone(r), "--no-ff", ": Merge made by ")
			return more(r)
		}, Unique},
		{"undo dropped, and the series picked again in another order", func(r *round) Record {
			r.git("cherry-pick", reordered(r))
			return landReordered(r)
		}, Unique},
		{"undo after a squash, dropped with a reset, then rebased", func(r *round) Record {
			one := undone(r)
			r.git("reset", "--quiet", "--hard", one)
			r.upstream(other)
			r.git("rebase", "--quiet", target)
			return more(r)
		}, Unique},
		{"undo after a squash, dropped with a reset, then amended", func(r *round) Record {
			one := undone(r)
			r.git("reset", "--quiet", "--hard", one)
			r.git("commit", "--quiet", "--amend", "-m", "Reworded")
			return more(r)
		}, Unique},
		{"undo dropped, and the series picked in another order and amended", func(r *round) Record {
			one := reordered(r)
			r.git("commit", "--quiet", "--amend", "-m", "Reworded")
			r.git("cherry-pick", one)
			return landReordered(r)
		}, Unique},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRound(t)
			l := tc.run(r)
			wantVerdict(t, r.repo, "refs/heads/step", "", nil, Unique)
			wantVerdict(t, r.repo, "refs/heads/step", "", []Record{l}, tc.want)
		})
	}
}

// TestSafeReplacedTipMissing takes away what the check needs, one at a time.
func TestSafeReplacedTipMissing(t *testing.T) {
	setup := func(t *testing.T) (*round, Record) {
		r := newRound(t)
		r.step("step", "one")
		r.squash()
		reviewed := r.line("two")
		r.squash()
		l := r.land(reviewed)
		wantVerdict(t, r.repo, "refs/heads/step", "", []Record{l}, Landed)
		return r, l
	}
	gone := strings.Repeat("1", 40)
	for name, change := range map[string]func(r *round, l *Record){
		"reflog": func(r *round, _ *Record) {
			if err := os.Remove(filepath.Join(r.repo, ".git", "logs", "refs", "heads", "work")); err != nil {
				r.Fatal(err)
			}
		},
		"task branch": func(r *round, _ *Record) {
			r.git("checkout", "--quiet", "--detach")
			r.git("branch", "--quiet", "-D", "work")
		},
		"landing in the reflog": func(_ *round, l *Record) { l.Branch = "step" },
		"branch":                func(_ *round, l *Record) { l.Branch = "" },
		"before":                func(_ *round, l *Record) { l.Before = "" },
		"before's commit":       func(_ *round, l *Record) { l.Before = gone },
		"landing in the default branch": func(r *round, l *Record) {
			r.git("push", "--quiet", "--force", "origin", l.Before+":main")
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, l := setup(t)
			change(r, &l)
			wantVerdict(t, r.repo, "refs/heads/step", "", []Record{l}, Unique)
		})
	}
	t.Run("reviewed commit", func(t *testing.T) {
		r, l := setup(t)
		l.Reviewed = gone
		wantVerdict(t, r.repo, "refs/heads/step", "", []Record{l}, Landed)
	})
}
