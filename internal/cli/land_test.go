package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestTaskPreview(t *testing.T) {
	e, tasks := taskSetup(t)
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app,lib", "--no-run"); code != ExitOK {
		t.Fatal(errOut)
	}
	dir := filepath.Join(tasks, "t1")
	wt := filepath.Join(dir, "app")
	first := testutil.Commit(t, wt, "work.txt", "one\n", "Step 1\n\nWhy it's \x1b[31mneeded.\n\n- a list")
	head := testutil.Commit(t, wt, "a.bin", "\x00\x01", "Step 2")

	for _, args := range [][]string{{"--repo", ""}, {"t1", "t2"}, {"--worktree", "app"}} {
		if code, _, errOut := run(t, append([]string{"task", "preview"}, args...)...); code != ExitUsage {
			t.Errorf("%q: exit %d, stderr %q", args, code, errOut)
		}
	}
	if code, _, errOut := run(t, "task", "preview", "nope"); code != ExitFailure || !strings.Contains(errOut, "no task matches") {
		t.Errorf("unknown task: exit %d, stderr %q", code, errOut)
	}
	if _, out, _ := run(t, "__complete", "task", "preview", "--repo", "app", "--repo", ""); !strings.HasPrefix(out, "lib\n") {
		t.Errorf("--repo completion: %q", out)
	}

	commits := "  commits to land:\n    " + first[:12] + " Step 1\n\n      Why it's  [31mneeded.\n\n      - a list\n    " + head[:12] + " Step 2\n" +
		"  files:\n    binary  a.bin\n    +1 -0   work.txt\n"
	code, out, errOut := run(t, "task", "preview", "t1", "--repo", "app")
	want := "app:\n" +
		"  worktree:      app\n" +
		"  branch:        t1\n" +
		"  HEAD:          " + head + ", +2 -0 vs origin/main\n" +
		"  final review:  none (required)\n" + commits +
		"  problems:\n    - final-review: there's no final review; run a final review of HEAD, with notes/final-review.md as its --out\n"
	if code != ExitOK || out != want || errOut != "" {
		t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errOut, out, want)
	}

	writeTestFile(t, filepath.Join(dir, ".mh", "runs", "final-review.md.toml"), "role = \"reviewer\"\nout = \""+filepath.Join(dir, "notes", "final-review.md")+
		"\"\nfinished = "+time.Now().Add(-2*time.Hour).UTC().Format(time.RFC3339)+"\nwarnings = [\"look out\"]\n[worktrees.app]\nhead = \""+head+"\"\ndirty = false\n")
	sha := testutil.Git(t, wt, "rev-parse", "HEAD~2")
	writeTestFile(t, filepath.Join(dir, ".mh", "landings.toml"), "[[landings]]\nrepo = \"app\"\nworktree = \"app\"\nsha = \""+sha+
		"\"\nlanded = "+time.Now().Add(-26*time.Hour).UTC().Format(time.RFC3339)+"\n")
	cfg, err := os.ReadFile(e.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, e.ConfigFile, strings.Replace(string(cfg), "slow_init = true", "delivery = \"pr\"", 1))
	t.Chdir(wt)
	code, out, errOut = run(t, "task", "preview")
	want = "app:\n" +
		"  worktree:      app\n" +
		"  branch:        t1\n" +
		"  HEAD:          " + head + ", +2 -0 vs origin/main\n" +
		"  final review:  notes/final-review.md, finished, 2h ago\n" +
		"                 covered " + head[:12] + ", the same change as HEAD\n" +
		"                 warning: look out\n" +
		"  landed:        " + sha[:12] + ", 1d ago\n" + commits +
		"  problems: none\n\nlib: delivered by pull request\n"
	if code != ExitOK || out != want || errOut != "" {
		t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errOut, out, want)
	}

	code, out, errOut = run(t, "task", "preview", "--json")
	var rep struct {
		Task  string
		Repos []map[string]any
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil || code != ExitOK || errOut != "" || rep.Task != "t1" || len(rep.Repos) != 2 {
		t.Fatalf("exit %d, stderr %q, %v:\n%s", code, errOut, err, out)
	}
	app, lib := rep.Repos[0], rep.Repos[1]
	keys := func(m map[string]any) (out []string) {
		for k := range m {
			out = append(out, k)
		}
		slices.Sort(out)
		return out
	}
	all := []string{"ahead", "already_landed", "behind", "branch", "commits", "default_branch", "delivery", "files", "head", "landings",
		"merge_style", "problems", "repo", "review", "review_required", "worktree"}
	for _, r := range rep.Repos {
		if !slices.Equal(keys(r), all) {
			t.Errorf("keys %q, want %q", keys(r), all)
		}
	}
	if got := app["files"]; !reflect.DeepEqual(got, []any{
		map[string]any{"path": "a.bin", "added": nil, "deleted": nil}, map[string]any{"path": "work.txt", "added": 1.0, "deleted": 0.0}}) {
		t.Errorf("files %v", got)
	}
	if got := app["commits"].([]any); len(got) != 2 || !reflect.DeepEqual(got[1], map[string]any{"sha": head, "message": "Step 2"}) {
		t.Errorf("commits %v", got)
	}
	if rv := app["review"].(map[string]any); rv["out"] != "notes/final-review.md" || rv["head"] != head || rv["covers_head"] != true || rv["state"] != "finished" || rv["findings"] != nil {
		t.Errorf("review %v", rv)
	}
	if l := app["landings"].([]any); len(l) != 1 || l[0].(map[string]any)["sha"] != sha || l[0].(map[string]any)["default_branch"] != "" {
		t.Errorf("landings %v", l)
	}
	if p := lib["problems"].([]any); len(p) != 1 || p[0].(map[string]any)["check"] != "repo" || lib["review"] != nil {
		t.Errorf("lib %v", lib)
	}
	for _, k := range []string{"commits", "files", "landings"} {
		if l, ok := lib[k].([]any); !ok || len(l) != 0 {
			t.Errorf("lib's %s: %v, want an empty list", k, lib[k])
		}
	}

	previewed := func(want, not string) {
		t.Helper()
		if code, out, errOut := run(t, "task", "preview", "--repo", "app"); code != ExitOK || !strings.Contains(out, want) || strings.Contains(out, not) {
			t.Errorf("exit %d, stderr %q, want %q and not %q in:\n%s", code, errOut, want, not, out)
		}
	}
	testutil.Git(t, wt, "commit", "--quiet", "--amend", "-m", "Step 2, reworded")
	t.Setenv("MH_SET", "repos.app.default_branch=trunk")
	previewed(testutil.Git(t, wt, "rev-parse", "HEAD")+", origin/trunk unknown\n", " vs origin/")
	previewed("                 covered "+head[:12]+"\n", "final-review:")
	t.Setenv("MH_SET", "")
	testutil.Git(t, wt, "reset", "--quiet", "--hard", head)
	finalOut := filepath.Join(dir, "notes", "final-review.md")
	pid, _ := testutil.Sleeper(t)
	appendEvents(t, dir, 0, events.RunStarted, events.RunStartedData{Role: "reviewer", Out: finalOut, PID: pid})
	previewed("final-review.md, running, started <1m ago\n", "covered")
	appendEvents(t, dir, 0, events.RunStarted, events.RunStartedData{Role: "reviewer", RunAs: "subagent", Out: finalOut, PID: pid})
	previewed("final-review.md, running (subagent), started <1m ago\n", "covered")
	appendEvents(t, dir, 0, events.RunWaiting, events.RunWaitingData{Role: "reviewer", Out: finalOut, Service: "llama", Reason: events.WaitStart, PID: pid})
	previewed("final-review.md, waiting for llama, started <1m ago\n", "covered")
	appendEvents(t, dir, 0, events.RunFailed, events.RunFailedData{Out: finalOut, Reason: "exit status 1"})
	previewed("final-review.md, failed, <1m ago: exit status 1\n", "covered")

	// Landed by hand.
	testutil.Git(t, wt, "push", "--quiet", "origin", "HEAD:main")
	if _, out, _ = run(t, "task", "preview", "--repo", "app"); !strings.HasSuffix(out, "  already in origin/main, but no landing is recorded for it\n") {
		t.Errorf("landed by hand:\n%s", out)
	}
	writeTestFile(t, filepath.Join(dir, ".mh", "landings.toml"), "[[landings]]\nrepo = \"app\"\nworktree = \"app\"\nsha = \""+head+"\"\nlanded = 2026-12-24T18:04:05Z\n")
	if _, out, _ = run(t, "task", "preview", "--repo", "app"); !strings.HasSuffix(out, "  already landed\n") {
		t.Errorf("landed:\n%s", out)
	}
}

func TestTaskLandCompletion(t *testing.T) {
	taskSetup(t)
	if code, _, errOut := run(t, "task", "new", "app", "--repos", "app,lib", "--no-run"); code != ExitOK {
		t.Fatal(errOut)
	}
	if _, out, _ := run(t, "__complete", "task", "land", "app", "--repo", ""); !strings.HasPrefix(out, "app\nlib\n") {
		t.Errorf("--repo: %q", out)
	}
	if _, out, _ := run(t, "__complete", "task", "land", "app", "--repo", "lib", "--worktree", ""); !strings.HasPrefix(out, "lib\n:") {
		t.Errorf("--worktree: %q", out)
	}
}
