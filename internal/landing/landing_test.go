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
	if got, err := Safe(ctx, repo, rev, pushed, target, landings); err != nil || got != want {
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

	if v, err := Safe(ctx, repo, "refs/heads/none", "", target, nil); err == nil || v != Unique {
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
