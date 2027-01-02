package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/cleanup"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestPrintCleanup(t *testing.T) {
	e := testutil.Env(t)
	at := func(p string) string { return filepath.Join(e.Home, p) }
	for _, tc := range []struct {
		name string
		rep  cleanup.Report
		want string
	}{
		{"no repos", cleanup.Report{}, "no repos registered; add one with mh repo add <path|url>\n"},
		{"clean and missing", cleanup.Report{Repos: []*cleanup.Repo{{Repo: "lib"}, {Repo: "gone", Path: at("gone"), Missing: true}, {Repo: "tools"}}},
			"nothing to clean up: lib, tools\nmissing checkouts: gone (~/gone)\n"},
		{"only branches", cleanup.Report{Repos: []*cleanup.Repo{{Repo: "app", DefaultBranch: "main", ActiveWorktrees: 1, Branches: []cleanup.Branch{
			{Branch: "a", Verdict: "unique", Commits: 1, Worktrees: []string{at("x"), at("y\nz")}},
			{Branch: "b", Verdict: "landed", Owner: "t1", OwnerState: "active", Worktrees: []string{at("t1/app")}, ReadyToArchive: true},
			{Branch: "c", Verdict: "merged", PR: &cleanup.PullRequest{Number: 12, State: "merged", Draft: true}},
			{Branch: "d", Verdict: "pushed", PR: &cleanup.PullRequest{Number: 3, State: "open", Draft: true}},
		}}}}, `app (main): 1 active worktree
  BRANCH  OWNER        VERDICT            PR          IN USE
  a       -            unique (1 commit)  -           ~/x, ~/y z
  b       t1 (active)  landed             -           run mh task archive t1
  c       -            merged             #12 merged  -
  d       -            pushed             #3 draft    -
  4 branches: 1 landed, 1 pushed, 1 merged, 1 unique
`},
		{"only worktrees", cleanup.Report{Repos: []*cleanup.Repo{{Repo: "app", DefaultBranch: "main", Worktrees: []cleanup.Worktree{
			{Path: at("x"), Class: "elsewhere", Branch: "x"},
			{Path: at("y"), Class: "archived", Task: "old", Head: strings.Repeat("a", 40), Verdict: "landed", Locked: true, Ignored: 1, IgnoredPaths: []string{".env"}, Error: "missing"},
			{Path: at("z"), Class: "elsewhere", Branch: "z", Ignored: 7, IgnoredPaths: []string{"a\nb", "c", "d", "e", "f/", "g", "h"}, Error: "not a git worktree"},
		}}}}, `app (main): 0 active worktrees
  WORKTREE  CLASS      BRANCH  STATE
  ~/x       elsewhere  x       clean
  ~/y       archived   -       in task old, detached HEAD aaaaaaaaaaaa is landed, locked, 1 ignored path, error: missing
  ~/z       elsewhere  z       7 ignored paths, error: not a git worktree
  ignored files that go with ~/y:
    .env
  ignored files that go with ~/z:
    a b
    c
    d
    e
    f/
    and 2 more
  3 worktrees: 1 archived, 2 elsewhere
`},
		{"control characters", cleanup.Report{Repos: []*cleanup.Repo{{Repo: "app", DefaultBranch: "ma\u009bin",
			Worktrees: []cleanup.Worktree{{Path: at("x"), Class: "prunable", Branch: "a\u009bb", Autostash: "abc"}},
			Branches:  []cleanup.Branch{{Branch: "a\u009bb", Verdict: "landed"}},
		}}}, `app (ma in): 0 active worktrees
  WORKTREE  CLASS     BRANCH  STATE
  ~/x       prunable  a b     only git's record is left, changes set aside by a rebase
  BRANCH  OWNER  VERDICT  PR  IN USE
  a b     -      landed   -   -
  1 branch: 1 landed; 1 worktree: 1 prunable
`},
		{"reviews", cleanup.Report{Repos: []*cleanup.Repo{{Repo: "lib"}}, ReadyReviews: []cleanup.ReadyReview{
			{Task: "r1", Command: "mh task archive r1"}, {Task: "r\u009b2", Command: "mh task archive r\u009b2"}}},
			"nothing to clean up: lib\nreviews that are ready to archive:\n  mh task archive r1\n  mh task archive r 2\n"},
		{"reviews without repos", cleanup.Report{ReadyReviews: []cleanup.ReadyReview{{Task: "r1", Command: "mh task archive r1"}}},
			"no repos registered; add one with mh repo add <path|url>\nreviews that are ready to archive:\n  mh task archive r1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			printCleanup(&out, &tc.rep)
			if out.String() != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", out.String(), tc.want)
			}
		})
	}
}

func TestCleanupCommand(t *testing.T) {
	e, tasks := taskSetup(t)
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatal(errOut)
	}
	app := testutil.Git(t, filepath.Join(tasks, "t1", "app"), "rev-parse", "--path-format=absolute", "--git-common-dir")
	testutil.Git(t, filepath.Dir(app), "worktree", "add", "--quiet", "-b", "try", filepath.Join(e.Root, "try"), "origin/main")

	code, out, errOut := run(t, "cleanup", "--json")
	var rep map[string]any
	if err := json.Unmarshal([]byte(out), &rep); err != nil || code != ExitOK || errOut != "" {
		t.Fatalf("exit %d, stderr %q, %v:\n%s", code, errOut, err, out)
	}
	keys := func(v any, want string) {
		t.Helper()
		var got []string
		for k, v := range v.(map[string]any) {
			got = append(got, k)
			if v == nil && k != "pr" {
				t.Errorf("%s is null", k)
			}
		}
		slices.Sort(got)
		if strings.Join(got, " ") != want {
			t.Errorf("keys %q, want %q", got, want)
		}
	}
	first := func(v any, list string) any { return v.(map[string]any)[list].([]any)[0] }
	repo := first(rep, "repos")
	keys(rep, "ready_reviews repos warnings")
	keys(repo, "active_worktrees branches default_branch missing path repo warnings worktrees")
	keys(rep["repos"].([]any)[1], "active_worktrees branches default_branch missing path repo warnings worktrees")
	keys(first(repo, "worktrees"), "autostash branch class dirty error head ignored ignored_paths locked path task verdict")
	keys(first(repo, "branches"), "branch commits owner owner_state pr ready_to_archive sha verdict worktrees")

	if code, out, errOut = run(t, "cleanup", "--repo", "lib"); code != ExitOK || out != "nothing to clean up: lib\n" || errOut != "" {
		t.Errorf("--repo lib: exit %d, %q, %q", code, out, errOut)
	}
	if _, out, _ = run(t, "__complete", "cleanup", "--repo", ""); !strings.HasPrefix(out, "app\nlib\n") {
		t.Errorf("--repo completion: %q", out)
	}
}

func TestCleanupReviews(t *testing.T) {
	dir, _, _ := reviewSetup(t)
	works := func(want string, args ...string) {
		t.Helper()
		if code, out, errOut := run(t, append([]string{"cleanup"}, args...)...); code != ExitOK || !strings.HasSuffix(out, want) || errOut != "" {
			t.Errorf("%q: exit %d, stderr %q, stdout:\n%s\nwant at the end:\n%s", args, code, errOut, out, want)
		}
	}
	works("nothing to clean up: app, lib\n")
	writeTestFile(t, filepath.Join(dir, "progress.md"), "---\nphase: done\n---\n")
	works("nothing to clean up: app, lib\nreviews that are ready to archive:\n  mh task archive rev\n")
	works("nothing to clean up: app\nreviews that are ready to archive:\n  mh task archive rev\n", "--repo", "app")
	works("nothing to clean up: lib\n", "--repo", "lib")
	_, out, _ := run(t, "cleanup", "--json")
	var rep struct {
		Ready []map[string]string `json:"ready_reviews"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil || len(rep.Ready) != 1 || len(rep.Ready[0]) != 2 ||
		rep.Ready[0]["task"] != "rev" || rep.Ready[0]["command"] != "mh task archive rev" {
		t.Errorf("%v\n%s", err, out)
	}
}

// TestCleanupControlCharacters has a branch name with an 8-bit CSI, which git
// allows. Only the command that restores the branch may print it.
func TestCleanupControlCharacters(t *testing.T) {
	const name = "a\u009bb"
	_, tasks := taskSetup(t)
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatal(errOut)
	}
	app := filepath.Dir(testutil.Git(t, filepath.Join(tasks, "t1", "app"), "rev-parse", "--path-format=absolute", "--git-common-dir"))
	tip := testutil.Git(t, app, "rev-parse", "origin/main")
	testutil.Git(t, app, "branch", name, tip)
	clean := func(args ...string) string {
		t.Helper()
		_, out, errOut := run(t, args...)
		shown, restore, _ := strings.Cut(out, "to restore:\n")
		if shown += errOut; strings.Contains(shown, "\u009b") || !strings.Contains(shown, "a b") {
			t.Errorf("mh %q printed %q", args, shown)
		}
		return restore
	}
	clean("cleanup")
	clean("cleanup", "delete", "app:"+name+"x")

	// git's own message has the name too, here since it can't lock the ref.
	lock := filepath.Join(app, ".git", "refs", "heads", name+".lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	clean("cleanup", "delete", "app:"+name)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}

	if got, want := clean("cleanup", "delete", "app:"+name), "  git -C "+app+" branch '"+name+"' "+tip+"\n"; got != want {
		t.Errorf("restore %q, want %q", got, want)
	}

	var warnings bytes.Buffer
	printCleanupWarnings(&warnings, &cleanup.Report{Warnings: []string{name}, Repos: []*cleanup.Repo{{Repo: "app", Warnings: []string{name + "\nmore"}}}})
	if got := warnings.String(); got != "mh: warning: a b\nmh: warning: app: a b\nmore\n" {
		t.Errorf("warnings %q", got)
	}
}
