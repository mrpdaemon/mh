package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const statusFrontMatter = `---
phase: implementing
approved: 2026-12-18
steps:
  - {id: 1, title: event log, worktree: app, status: done}
  - {id: 2, title: emitters, worktree: app-step-2, status: in-review, needs: [1]}
  - {id: 3, status: todo, needs: [1, 2]}
waiting: {kind: decision, summary: retry policy (open decision 2)}
next: start step 3 when step 2's review is clean
---
`

// statusSetup creates task t1, waiting for the user with a coordinator that
// has been idle for 3 hours, and returns its folder and coordinator's PID.
func statusSetup(t *testing.T) (dir string, pid int) {
	t.Helper()
	_, tasks := taskSetup(t)
	for _, args := range [][]string{
		{"new", "t1", "--repos", "app", "--issue", "ABC-12", "--no-run"},
		{"add-worktree", "t1", "app", "--name", "step-2"},
	} {
		if code, _, errOut := run(t, append([]string{"task"}, args...)...); code != ExitOK {
			t.Fatalf("task %v: %s", args, errOut)
		}
	}
	dir = filepath.Join(tasks, "t1")
	writeTestFile(t, filepath.Join(dir, "progress.md"), statusFrontMatter)
	pid, _ = testutil.Sleeper(t)
	recordCoordinator(t, dir, pid, "%12")
	setActivity(t, dir, session.Idle, 3*time.Hour)
	appendEvents(t, dir, 4*time.Hour, events.RunFinished, events.RunFinishedData{
		Out: filepath.Join(dir, "notes", "step-2-review.md"), Findings: &events.Findings{Medium: 1, Low: 2}})
	appendEvents(t, dir, 3*time.Hour, events.TurnEnded, nil)
	return dir, pid
}

func setActivity(t *testing.T, dir, activity string, ago time.Duration) {
	t.Helper()
	err := session.Update(dir, "coord", func(r *session.Record, _ bool) (bool, error) {
		r.Activity, r.ActivitySince = activity, time.Now().Add(-ago)
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func appendEvents(t *testing.T, dir string, ago time.Duration, typ string, data any) {
	t.Helper()
	ev, err := events.New("t1", typ, data)
	if err != nil {
		t.Fatal(err)
	}
	ev.TS = events.Time{Time: time.Now().Add(-ago)}
	if err := events.Append(dir, ev); err != nil {
		t.Fatal(err)
	}
}

func TestTaskStatus(t *testing.T) {
	dir, pid := statusSetup(t)
	code, out, errOut := run(t, "task", "status", "t1")
	want := `task:         t1
folder:       ` + dir + `
attention:    needs you, 3h: decision: retry policy (open decision 2)
phase:        implementing (approved 2026-12-18)
next:         start step 3 when step 2's review is clean
coordinator:  idle, 3h (process ` + fmt.Sprint(pid) + `, pane %12)
issues:       ABC-12
created:      CREATED
playbook:     coordinated
roles:        coordinator.harness=claude-code
last event:   turn.ended, 3h ago
steps: 1 of 3 done
  1  done       app         event log
  2  in-review  app-step-2  emitters (needs 1)
  3  todo       -           (needs 1, 2)
runs:
  notes/step-2-review.md  finished, 4h ago: 0 high, 1 medium, 2 low
worktrees:
  app (repo app)
    path:   ` + dir + `/app
`
	got := regexp.MustCompile(`(?m)^(created: +).*$`).ReplaceAllString(out, "${1}CREATED")
	if code != ExitOK || errOut != "" || !strings.HasPrefix(got, want) || !strings.Contains(got, "state:  clean, +0 -0 vs origin/main\n") {
		t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errOut, got, want)
	}

	if strings.Contains(out, "landed:") {
		t.Errorf("a landing without a record:\n%s", out)
	}
	writeTestFile(t, filepath.Join(dir, ".mh", "landings.toml"), "[[landings]]\nrepo = \"app\"\nworktree = \"app\"\nsha = \""+strings.Repeat("3f2a", 10)+
		"\"\nlanded = "+time.Now().Add(-26*time.Hour).UTC().Format(time.RFC3339)+"\n")
	if _, out, _ = run(t, "task", "status", "t1"); strings.Count(out, "    landed: 3f2a3f2a3f2a, 1d ago\n") != 1 {
		t.Errorf("no landing in:\n%s", out)
	}

	for _, flags := range [][]string{nil, {"--json"}} {
		_, a, _ := run(t, append([]string{"task", "status", "t1"}, flags...)...)
		_, b, _ := run(t, append([]string{"task", "show", "t1"}, flags...)...)
		if a != b || a == "" {
			t.Errorf("show %v differs from status:\n%s\n%s", flags, b, a)
		}
	}

	setActivity(t, dir, session.Permission, 5*time.Minute)
	appendEvents(t, dir, 2*time.Hour, events.RunFailed, events.RunFailedData{Out: filepath.Join(dir, "notes", "b.md"), Reason: "exit\nstatus 1"})
	appendEvents(t, dir, 48*time.Hour, events.RunStarted, events.RunStartedData{Out: filepath.Join(dir, "notes", "c.md"), PID: 1 << 30})
	appendEvents(t, dir, 2*time.Hour, events.RunFailed, events.RunFailedData{Out: filepath.Join(dir, "notes", "d.md"), Reason: "cancelled"})
	waiting, _ := testutil.Sleeper(t)
	appendEvents(t, dir, 0, events.RunWaiting, events.RunWaitingData{Role: "reviewer", Out: filepath.Join(dir, "notes", "e.md"), Service: "llama", Reason: events.WaitPlace, PID: waiting})
	_, out, _ = run(t, "task", "status", "t1")
	for _, want := range []string{
		"attention:    needs you, 5m: permission prompt\n",
		"coordinator:  waiting for permission, 5m (process ",
		"  notes/b.md              failed, 2h ago: exit status 1\n",
		"  notes/c.md              interrupted, started 2d ago\n",
		"  notes/d.md              interrupted, 2h ago: cancelled\n",
		"  notes/e.md              waiting for llama, started <1m ago\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

func TestTaskStatusProblems(t *testing.T) {
	dir, _ := statusSetup(t)
	// The stop hook would save this snapshot.
	snapshot := `{"phase":"implementing","approved":"2026-12-18","steps":[{"id":1,"title":"one","worktree":"app","status":"done","needs":[]}],"waiting":null,"next":"go on"}`
	writeTestFile(t, filepath.Join(dir, "progress.md"), "---\nphase: nope\n---\n")

	_, out, _ := run(t, "task", "status", "t1")
	if !strings.Contains(out, "phase:        invalid\n              error: progress.md front matter, line 2: ") {
		t.Errorf("no snapshot:\n%s", out)
	}
	if _, out, _ = run(t, "task", "list"); !strings.Contains(out, "\nt1    invalid  -      3h    idle, 3h\n") {
		t.Errorf("list without a snapshot:\n%s", out)
	}

	writeTestFile(t, filepath.Join(dir, ".mh", "cache", "frontmatter.json"), snapshot)
	_, out, _ = run(t, "task", "status", "t1")
	const stale = " (stale: progress.md has errors)\n"
	for _, want := range []string{
		"phase:        implementing (approved 2026-12-18)" + stale + "              error: progress.md front matter, line 2: ",
		"next:         go on" + stale,
		"steps: 1 of 1 done" + stale,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if _, out, _ = run(t, "task", "list"); !strings.Contains(out, "\nt1    implementing (stale)  1/1    3h    idle, 3h: go on\n") {
		t.Errorf("list with a snapshot:\n%s", out)
	}

	writeTestFile(t, filepath.Join(dir, "progress.md"), "---\nphase: design\nsteps: [{id: 1, worktree: gone, status: done}]\n---\n")
	if _, out, _ = run(t, "task", "status", "t1"); !strings.Contains(out, "phase:        design\n              warning: progress.md front matter, line 3: ") {
		t.Errorf("front matter warning:\n%s", out)
	}

	writeTestFile(t, filepath.Join(dir, ".mh", "runs", "bad.toml"), "not toml [")
	code, out, errOut := run(t, "task", "status", "t1", "--json")
	var s struct{ Warnings []string }
	if code != ExitOK || json.Unmarshal([]byte(out), &s) != nil || len(s.Warnings) != 1 || errOut != "mh: warning: "+s.Warnings[0]+"\n" {
		t.Errorf("warnings: exit %d, stderr %q, stdout:\n%s", code, errOut, out)
	}
	if _, _, listErr := run(t, "task", "list"); listErr != "mh: warning: t1: "+s.Warnings[0]+"\n" {
		t.Errorf("list warnings: %q", listErr)
	}
}

func TestTaskStatusNotReady(t *testing.T) {
	dir, _ := statusSetup(t)
	writeTestFile(t, filepath.Join(dir, "progress.md"), "---\nphase: done\napproved: 2026-12-18\nnext: archive it\n---\n")
	if _, out, _ := run(t, "task", "status", "t1"); !strings.Contains(out, "attention:    ready to archive\nphase:  ") {
		t.Errorf("ready:\n%s", out)
	}

	writeTestFile(t, filepath.Join(dir, "app", "dirty.txt"), "")
	testutil.Commit(t, filepath.Join(dir, "app-step-2"), "a.txt", "a\n", "A")
	want := `attention:    idle, 3h: not ready to archive: app: uncommitted changes (and 1 more)
not ready:    app: uncommitted changes
              app-step-2: branch t1-step-2 has commits that haven't landed on origin/main
phase:        done (approved 2026-12-18)
`
	if _, out, _ := run(t, "task", "status", "t1"); !strings.Contains(out, want) {
		t.Errorf("not ready:\n%s\nwant:\n%s", out, want)
	}
	if _, out, _ := run(t, "task", "list"); !strings.Contains(out, " idle, 3h: not ready to archive: app: uncommitted changes") {
		t.Errorf("list:\n%s", out)
	}
}

func TestTaskList(t *testing.T) {
	dir, _ := statusSetup(t)
	tasks := filepath.Dir(dir)
	for _, args := range [][]string{{"fresh"}, {"old"}, {"port", "--role", "coordinator.harness=agy", "--role", "builder.model=", "--role", "explorer.model="}} {
		if code, _, errOut := run(t, append([]string{"task", "new", "--repos", "app", "--no-run"}, args...)...); code != ExitOK {
			t.Fatalf("new %v: %s", args, errOut)
		}
	}
	writeTestFile(t, filepath.Join(tasks, "old", "progress.md"), "# Progress\n")
	if err := os.Remove(filepath.Join(tasks, "old", ".mh", "events.jsonl")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(tasks, "port", "progress.md"), "---\nphase: implementing\napproved: 2026-12-18\nsteps: [{id: 1, status: todo}, {id: 2, status: todo}]\n---\n")
	writeTestFile(t, filepath.Join(tasks, "v2", "app", ".git"), "gitdir: /nonexistent\n")
	writeTestFile(t, filepath.Join(tasks, "zz", ".mh", "task.toml"), "not toml")

	code, out, errOut := run(t, "task", "list")
	want := `TASK         PHASE         STEPS  LAST  ATTENTION
fresh        -             -      <1m   stopped: never started
old          unstructured  -      -     unstructured
port         implementing  0/2    <1m   stopped: never started
t1           implementing  1/3    3h    needs you, 3h: decision: retry policy (open decision 2)
v2           unmanaged     -      -     unstructured
zz (broken)  -             -      -     unknown
`
	if code != ExitOK || out != want || strings.Count(errOut, "\n") != 1 || !strings.HasPrefix(errOut, "mh: warning: ") || !strings.Contains(errOut, "zz") {
		t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errOut, out, want)
	}

	long := strings.Repeat("é", 100)
	writeTestFile(t, filepath.Join(dir, "progress.md"), "---\nphase: design\nnext: "+long+"\n---\n")
	if _, out, _ := run(t, "task", "list"); !strings.Contains(out, " idle, 3h: "+long[:2*59]+"…\n") {
		t.Errorf("long summary:\n%s", out)
	}

	code, out, _ = run(t, "task", "list", "--verbose")
	for _, want := range []string{
		"TASK            WORKTREE    BRANCH     STATE\n",
		"\nt1              app         t1         clean, +0 -0 vs origin/main\n",
		"\nt1              app-step-2  t1-step-2  clean, +0 -0 vs origin/main\n",
		"\nv2 (unmanaged)  app         -          clean, error: ",
		"\nzz (broken)     -           -          -\n",
	} {
		if code != ExitOK || !strings.Contains(out, want) {
			t.Errorf("--verbose: exit %d, no %q in:\n%s", code, want, out)
		}
	}

	_, plain, errOut := run(t, "task", "list", "--json")
	_, verbose, _ := run(t, "task", "list", "--json", "--verbose")
	var list []struct {
		Name      string
		Attention struct{ State string }
	}
	if err := json.Unmarshal([]byte(plain), &list); err != nil || len(list) != 6 || list[3].Name != "t1" || list[3].Attention.State != "idle" ||
		plain != verbose || errOut != "" {
		t.Errorf("--json: %v, stderr %q\n%s", err, errOut, plain)
	}
}

func TestTaskEnvFallback(t *testing.T) {
	e, tasks := taskSetup(t)
	for _, name := range []string{"t1", "t2"} {
		if code, _, errOut := run(t, "task", "new", name, "--repos", "app", "--issue", "ABC-1", "--no-run"); code != ExitOK {
			t.Fatal(errOut)
		}
	}
	name := func(out string) string {
		return strings.TrimSpace(strings.TrimPrefix(strings.SplitN(out, "\n", 2)[0], "task:"))
	}

	t.Setenv("MH_TASK", "t1")
	if code, out, errOut := run(t, "task", "status"); code != ExitOK || name(out) != "t1" {
		t.Errorf("outside a task: exit %d, %q\n%s", code, errOut, out)
	}
	if code, out, _ := run(t, "task", "status", "t2"); code != ExitOK || name(out) != "t2" {
		t.Errorf("an argument: exit %d\n%s", code, out)
	}
	for _, args := range [][]string{{"events"}, {"add-worktree", "app", "--name", "x"}, {"add-issue", "ABC-2"}} {
		if code, _, errOut := run(t, append([]string{"task"}, args...)...); code != ExitOK {
			t.Errorf("%v: exit %d, %q", args, code, errOut)
		}
	}
	if f, err := task.Load(filepath.Join(tasks, "t1")); err != nil || len(f.Worktrees) != 2 || len(f.Issues) != 2 {
		t.Errorf("t1 after add-worktree and add-issue: %+v, %v", f, err)
	}
	if code, out, _ := run(t, "task", "resolve"); code != ExitFailure || out != "none\n" {
		t.Errorf("resolve: exit %d, %q", code, out)
	}
	t.Chdir(filepath.Join(tasks, "t2", "app"))
	if code, out, _ := run(t, "task", "status"); code != ExitOK || name(out) != "t2" {
		t.Errorf("inside t2: exit %d\n%s", code, out)
	}
	t.Chdir(e.Root)
	for env, want := range map[string]string{
		"nope":  `$MH_TASK: no task matches "nope"`,
		"ABC-1": `$MH_TASK: "ABC-1" matches several tasks: t1, t2`,
	} {
		t.Setenv("MH_TASK", env)
		for _, verb := range []string{"status", "run", "transcript"} {
			if code, _, errOut := run(t, "task", verb); code != ExitFailure || !strings.Contains(errOut, want) {
				t.Errorf("%s with MH_TASK=%s: exit %d, %q", verb, env, code, errOut)
			}
		}
	}
}

func TestRequiredTaskArgument(t *testing.T) {
	e, tasks := taskSetup(t)
	for name, issue := range map[string]string{"t1": "ABC-1", "t2": "ABC-2", "t3": "ABC-3"} {
		if code, _, errOut := run(t, "task", "new", name, "--repos", "app", "--issue", issue, "--no-run"); code != ExitOK {
			t.Fatal(errOut)
		}
	}
	t2 := filepath.Join(tasks, "t2")
	pid, _ := testutil.Sleeper(t)
	recordCoordinator(t, t2, pid, "")

	t.Setenv("MH_TASK", "t2")
	for _, dir := range []string{e.Root, t2, filepath.Join(t2, "app")} {
		t.Chdir(dir)
		for _, args := range [][]string{{"stop", ""}, {"stop", "--force", ""}, {"archive", "--force", "--stop", ""},
			{"delete", "--force", "--stop", ""}, {"add-repo", "", "lib"}} {
			code, out, errOut := run(t, append([]string{"task"}, args...)...)
			if code != ExitUsage || out != "" || !strings.HasPrefix(errOut, "mh: <task> must not be empty\n") {
				t.Errorf("%q in %s: exit %d, %q, %q", args, dir, code, out, errOut)
			}
		}
	}
	if r, err := session.Load(t2, "coord"); err != nil || !r.Live() {
		t.Errorf("t2's session after the refusals: %+v, %v", r, err)
	}
	if f, err := task.Load(t2); err != nil || len(f.Worktrees) != 1 {
		t.Errorf("t2 after the refusals: %+v, %v", f, err)
	}

	// A name or issue ID wins over the working directory and $MH_TASK.
	for _, args := range [][]string{{"add-repo", "ABC-1", "lib"}, {"stop", "t1"}, {"archive", "ABC-1"}, {"delete", "t3"}} {
		args = append([]string{"task", "--set", "runner.kind=terminal"}, args...)
		if code, _, errOut := run(t, args...); code != ExitOK {
			t.Errorf("%q: exit %d, %q", args, code, errOut)
		}
	}
	for name, want := range map[string]bool{"t1": false, "t2": true, "t3": false} {
		if _, err := os.Stat(filepath.Join(tasks, name)); (err == nil) != want {
			t.Errorf("%s: %v, want it kept: %v", name, err, want)
		}
	}
}
