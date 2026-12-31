package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestTypeLife takes a survey from its creation to the archive: its windows, a session with
// mh's hooks in each phase, what shows it, and what it refuses (docs/design/task-types.md §14).
// TestCommandsByType has every refusal.
func TestTypeLife(t *testing.T) {
	_, tasks := taskSetup(t)
	survey := tasktypetest.Register(t)
	sock, log := testutil.Tmux(t), testutil.StubClaude(t)
	t.Setenv("MH_SET", "runner.tmux.socket="+sock)
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	newSurvey := func(name string) {
		t.Helper()
		if _, err := task.New(context.Background(), l, task.NewOptions{Name: name, Type: survey}); err != nil {
			t.Fatal(err)
		}
	}
	newSurvey("birds")
	dir := filepath.Join(tasks, "birds")

	mh := func(args ...string) string {
		t.Helper()
		code, out, errOut := run(t, args...)
		if code != ExitOK {
			t.Fatalf("mh %q: exit %d, stderr %q\n%s", args, code, errOut, out)
		}
		return out
	}
	shows := func(out string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("no %q in:\n%s", w, out)
			}
		}
	}
	// hook returns the reason to go on, or the context for the session.
	hook := func(event, fields string) string {
		t.Helper()
		var out, errb bytes.Buffer
		in := `{"session_id":"s-1","cwd":"` + dir + `"` + fields + `}`
		if code := execute("test", []string{"hook", event}, strings.NewReader(in), &out, &errb); code != ExitOK || errb.Len() > 0 {
			t.Fatalf("hook %s: exit %d, stderr %q", event, code, &errb)
		}
		if out.Len() == 0 {
			return ""
		}
		var o struct {
			Reason             string
			HookSpecificOutput struct{ AdditionalContext string }
		}
		if err := json.Unmarshal(out.Bytes(), &o); err != nil {
			t.Fatalf("hook %s: %v: %s", event, err, &out)
		}
		return o.Reason + o.HookSpecificOutput.AdditionalContext
	}
	stop := func() string { t.Helper(); return hook("stop", `,"stop_hook_active":false`) }
	quiet := func(got string) {
		t.Helper()
		if got != "" {
			t.Errorf("a hook said: %s", got)
		}
	}
	progress := func(frontMatter string) {
		writeTestFile(t, filepath.Join(dir, "progress.md"), "---\n"+frontMatter+"\n---\n")
	}

	shows(mh("task", "status", "birds"), "\ntype:         survey\nplaybook:     solo\n", "attention:    stopped: never started\n")
	shows(mh("up"), "\nbirds   home     created\n")
	tmuxOutput(t, sock, "kill-window", "-t", "=home:birds")

	startHarness(t)
	t.Setenv("MH_ROLE", "coordinator")
	t.Setenv("MH_TASK_DIR", dir)
	quiet(hook("session-start", `,"source":"startup"`))
	shows(mh("role", "coordinator", "--task", "birds"), "\n# Survey `birds`\n", "\n## Collect\n")
	writeTestFile(t, filepath.Join(dir, "survey.md"), "One.\n")
	writeTestFile(t, filepath.Join(dir, "finds", "owl.md"), "An owl.\n")
	quiet(stop()) // without a progress.md

	progress("phase: implementing\nsteps: [{id: 1, status: todo}]")
	if got, want := stop(), "progress.md front matter, line 2: unknown phase \"implementing\"; use one of collect, sort, shelved\n"+
		"progress.md front matter, line 3: unknown key \"steps\"; the allowed keys are phase, approved and waiting\n"+
		"Fix the front matter in progress.md, then end your turn."; got != want {
		t.Errorf("invalid front matter: %q, want %q", got, want)
	}
	progress("phase: collect\nwaiting: {kind: question, summary: which owls}")
	quiet(stop())
	shows(mh("task", "list"), "\nbirds  collect  -      <1m   needs you, <1m: question: which owls\n")
	progress("phase: sort\napproved: 2026-12-18")
	shows(stop(), "The phase in progress.md is now `sort`", "\n## Sort\n")
	quiet(stop())

	writeTestFile(t, filepath.Join(dir, "survey.md"), "One.\nTwo.\n")
	shows(mh("task", "diff", "birds", "survey"), "\n+Two.\n")
	shows(hook("prompt-submit", `,"prompt":"go on"`), "The user changed survey.md since ", "\n+Two.")
	quiet(stop())
	shows(mh("role", "coordinator", "--task", "birds", "--phase", "shelved"), "\n## Shelve\n")
	progress("phase: shelved\napproved: 2026-12-18")
	quiet(stop())
	quiet(hook("session-end", `,"reason":"other"`))
	t.Setenv("MH_ROLE", "")
	t.Setenv("MH_TASK_DIR", "")

	before := testutil.Tree(t, tasks)
	for command, args := range map[string][]string{
		"mh task land":    {"task", "land", "birds", "--repo", "app", "--approved", "0123456789"},
		"mh task new":     {"task", "new", "birds", "--repos", "app", "--no-run"},
		"mh role builder": {"role", "builder", "--task", "birds"},
	} {
		want := "mh: " + command + " is for development tasks; birds is a survey task\n"
		if code, out, errOut := run(t, args...); code != ExitFailure || out != "" || errOut != want {
			t.Errorf("%q: exit %d, stderr %q, want %q\n%s", args, code, errOut, want, out)
		}
	}
	if !maps.Equal(testutil.Tree(t, tasks), before) {
		t.Error("the refusals changed something")
	}

	// The coordinator of trees starts last, so one in the idle window would be in the log too.
	newSurvey("trees")
	shows(mh("up", "--resume"), "\nbirds   home     created: phase shelved\ntrees   home     created\n")
	if got := waitCalls(t, log, 1); !strings.HasSuffix(got, "ENV coordinator trees\n") || strings.Count(got, "ENV ") != 1 {
		t.Errorf("a coordinator ran in the idle window:\n%s", got)
	}

	var s struct {
		Type            string
		ReadyToArchive  bool     `json:"ready_to_archive"`
		ArchiveBlockers []string `json:"archive_blockers"`
	}
	if err := json.Unmarshal([]byte(mh("task", "status", "birds", "--json")), &s); err != nil || s.Type != "survey" || s.ReadyToArchive || len(s.ArchiveBlockers) > 0 {
		t.Errorf("shelved: %v, %+v", err, s)
	}
	archived := filepath.Join(tasks, ".archived-tasks", "birds")
	shows(mh("task", "archive", "birds"), "archived to "+archived+"\n")
	if _, err := os.Stat(filepath.Join(archived, "finds", "owl.md")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(archived, ".mh", "hooks.log")); err == nil {
		t.Error("hooks.log was written")
	}
	logged, err := events.Read(archived, 0)
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, ev := range logged.Events {
		types = append(types, ev.Type)
	}
	want := []string{"task.created", "session.started", "session.claimed", "turn.ended", "frontmatter.invalid",
		"phase.changed", "waiting.set", "turn.ended", // collect
		"phase.changed", "approval.recorded", "waiting.cleared", "turn.ended", // sort
		"docs.edited", "turn.ended", "phase.changed", "turn.ended", "session.ended", "archived"}
	if !slices.Equal(types, want) {
		t.Errorf("events %q\nwant   %q", types, want)
	}
}

// A development task without worktrees isn't ready to archive, but can be.
func TestArchiveWithoutWorktrees(t *testing.T) {
	tasks := typeSetup(t)
	t.Setenv("MH_SET", "runner.tmux.socket="+testutil.Tmux(t))
	writeTestFile(t, filepath.Join(tasks, "dev", "progress.md"), "---\nphase: done\napproved: 2026-12-18\n---\n")
	if _, out, _ := run(t, "task", "status", "dev"); !strings.Contains(out, "\nnot ready:    the task has no worktrees\n") {
		t.Errorf("status:\n%s", out)
	}
	if code, out, errOut := run(t, "task", "archive", "dev"); code != ExitOK || !strings.Contains(out, "archived to ") {
		t.Errorf("exit %d, stderr %q\n%s", code, errOut, out)
	}
}
