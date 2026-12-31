package cli

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/deliver"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/gitx"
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
		"  problems: none\n\nlib: delivered by pull request\n  no branch has anything to deliver\n"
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
		"layers", "merge_style", "problems", "repo", "review", "review_required", "worktree"}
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
	if rv := lib["review"].(map[string]any); rv["head"] != "" || rv["covers_head"] != false {
		t.Errorf("lib's review %v", rv)
	}
	if l, ok := app["layers"].([]any); !ok || len(l) != 0 {
		t.Errorf("app's layers: %v, want an empty list", app["layers"])
	}
	for _, k := range []string{"commits", "files", "landings", "layers", "problems"} {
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

func TestTaskPreviewLayers(t *testing.T) {
	e := testutil.Env(t)
	hub, origin := testutil.FakeGH(t), testutil.OriginFor(t, "acme", "app")
	tasks := filepath.Join(e.Root, "tasks")
	writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+testutil.Clone(t, origin)+
		"\"\nkind = \"github\"\ndelivery = \"pr\"\nfinal_review = true\n")
	t.Chdir(e.Root)
	mustRun := func(args ...string) string {
		t.Helper()
		code, out, errOut := run(t, args...)
		if code != ExitOK || errOut != "" {
			t.Fatalf("%q: exit %d, stderr %q", args, code, errOut)
		}
		return out
	}
	mustRun("task", "new", "t1", "--repos", "app", "--no-run")
	wt := filepath.Join(tasks, "t1", "app")
	low := testutil.Commit(t, wt, "low.txt", "one\n", "Low\n\nWhy.")
	hub.Push(wt, "t1")
	hub.Edit(hub.Open(origin, "t1", "main"), func(pr *fakegh.PR) { pr.Draft = true })
	mustRun("task", "add-branch", "t1", "app", "--name", "api")
	api := testutil.Commit(t, wt, "api.txt", "one\n", "API")
	other := testutil.Clone(t, origin)
	testutil.Commit(t, other, "theirs.txt", "theirs\n", "Theirs")
	testutil.Git(t, other, "push", "--quiet", "origin", "main")
	writeTestFile(t, filepath.Join(wt, "new.txt"), "x")

	layers := "  t1 -> main:\n" +
		"    pull request:  #1, open, draft, https://github.com/acme/app/pull/1\n" +
		"    head:          " + low + ", 1 behind origin/main\n" +
		"    commits:\n      " + low[:12] + " Low\n\n        Why.\n" +
		"    files:\n      +1 -0  low.txt\n" +
		"    problems: none\n" +
		"  t1-api -> t1:\n" +
		"    worktree:      app\n" +
		"    pull request:  none\n" +
		"    head:          " + api + "\n" +
		"    commits:\n      " + api[:12] + " API\n" +
		"    files:\n      +1 -0  api.txt\n" +
		"    problems:\n      - worktree: app has uncommitted changes; commit or remove them\n"
	want := "app: delivered by pull request\n" +
		"  final review:  none (required)\n" +
		"  problems:\n    - final-review: there's no final review; run a final review of all layers, with notes/final-review.md as its --out\n" + layers
	if out := mustRun("task", "preview", "t1"); out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
	writeTestFile(t, filepath.Join(tasks, "t1", ".mh", "runs", "final-review.md.toml"), "role = \"reviewer\"\nout = \""+filepath.Join(tasks, "t1", "notes", "final-review.md")+
		"\"\nfinished = "+time.Now().Add(-2*time.Hour).UTC().Format(time.RFC3339)+"\n[worktrees.app]\nhead = \""+api+"\"\ndirty = false\n")
	want = "app: delivered by pull request\n" +
		"  final review:  notes/final-review.md, finished, 2h ago\n" +
		"                 covers every layer\n" + layers
	if out := mustRun("task", "preview", "t1"); out != want {
		t.Errorf("reviewed, got:\n%s\nwant:\n%s", out, want)
	}

	var rep struct {
		Repos []struct{ Layers []map[string]any }
	}
	if err := json.Unmarshal([]byte(mustRun("task", "preview", "t1", "--json")), &rep); err != nil || len(rep.Repos) != 1 || len(rep.Repos[0].Layers) != 2 {
		t.Fatalf("%v, %+v", err, rep)
	}
	bottom, top := rep.Repos[0].Layers[0], rep.Repos[0].Layers[1]
	for _, l := range []map[string]any{bottom, top} {
		if got, want := slices.Sorted(maps.Keys(l)), []string{"base", "branch", "commits", "files", "head", "pr", "problems", "worktree"}; !slices.Equal(got, want) {
			t.Errorf("a layer's keys %q, want %q", got, want)
		}
	}
	if want := map[string]any{"number": 1.0, "url": "https://github.com/acme/app/pull/1", "state": "open", "draft": true}; !reflect.DeepEqual(bottom["pr"], want) || top["pr"] != nil {
		t.Errorf("PRs %v and %v", bottom["pr"], top["pr"])
	}

	hub.Offline()
	if code, _, errOut := run(t, "task", "preview", "t1"); code != ExitOK || errOut != "mh: warning: pull requests: error connecting to api.github.com; nothing is known yet\n" {
		t.Errorf("offline: exit %d, stderr %q", code, errOut)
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

func TestTaskSync(t *testing.T) {
	taskSetup(t)
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatal(errOut)
	}
	for _, args := range [][]string{{"t1", "x"}, {"t1", "--repo", ""}} {
		if code, _, errOut := run(t, append([]string{"task", "sync"}, args...)...); code != ExitUsage {
			t.Errorf("%v: exit %d, %q", args, code, errOut)
		}
	}
	const none = "t1 has no branches in a repo on GitHub that's delivered by pull request\n"
	if code, out, errOut := run(t, "task", "sync", "t1"); code != ExitOK || out != none || errOut != "" {
		t.Errorf("exit %d, %q, %q", code, out, errOut)
	}
	if code, out, _ := run(t, "task", "sync", "t1", "--json"); code != ExitOK || !strings.Contains(out, "\"branches\": []") || !strings.Contains(out, "\"warnings\": []") {
		t.Errorf("--json: exit %d, %q", code, out)
	}
	if code, out, errOut := run(t, "task", "sync", "t1", "--repo", "app"); code != ExitFailure || out != "" || !strings.HasSuffix(errOut, " (no branch was moved)\n") {
		t.Errorf("a repo without pull requests: exit %d, %q, %q", code, out, errOut)
	}
	completes(t, "app\nlib\n:4\n", "task", "sync", "t1", "--repo", "")
}

func TestPrintSyncControlCharacters(t *testing.T) {
	var out strings.Builder
	printSync(&out, &deliver.SyncReport{Branches: []*deliver.SyncedBranch{{Repo: "app", Branch: "a\u009bb", Result: deliver.SyncRefused,
		Reason: "a\u009bb", Commits: []gitx.Commit{{SHA: "1", Message: "a\u009bb"}}, Command: "a\u009bb", Note: "a\u009bb"}}})
	if strings.Contains(out.String(), "\u009b") {
		t.Errorf("%q", out.String())
	}
}
