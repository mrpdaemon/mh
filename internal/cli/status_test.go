package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/status"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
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
type:         development
playbook:     coordinated
profile:      none, default profile test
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

	writeTestFile(t, filepath.Join(dir, "progress.md"), "---\nphase: design\nsteps: [{id: 1, status: done}]\n---\n")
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
              mh task rm-worktree t1 app-step-2 takes a step worktree out of the task
phase:        done (approved 2026-12-18)
`
	if _, out, _ := run(t, "task", "status", "t1"); !strings.Contains(out, want) {
		t.Errorf("not ready:\n%s\nwant:\n%s", out, want)
	}
	if _, out, _ := run(t, "task", "list"); !strings.Contains(out, " idle, 3h: not ready to archive: app: uncommitted changes") {
		t.Errorf("list:\n%s", out)
	}
	if _, out, _ := run(t, "task", "status", "t1", "--json"); strings.Contains(out, "rm-worktree") {
		t.Errorf("a hint in the JSON:\n%s", out)
	}

	testutil.Git(t, filepath.Join(dir, "app-step-2"), "reset", "--quiet", "--hard", "origin/main")
	if _, out, _ := run(t, "task", "status", "t1"); !strings.Contains(out, "not ready:    app: uncommitted changes\nphase:  ") {
		t.Errorf("only the main worktree:\n%s", out)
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

	long := strings.Repeat("é", 150)
	writeTestFile(t, filepath.Join(dir, "progress.md"), "---\nphase: design\nnext: "+long+"\n---\n")
	if _, out, _ := run(t, "task", "list"); !strings.Contains(out, " idle, 3h: "+long[:2*119]+"…\n") {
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

// typeSetup makes the development tasks dev and iced, the surveys sur and shelf, of which iced
// and shelf are frozen, and next, whose type this mh doesn't know.
func typeSetup(t *testing.T) (tasks string) {
	t.Helper()
	e, tasks := taskSetup(t)
	survey := tasktypetest.Register(t)
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for name, typ := range map[string]*tasktype.Type{"dev": nil, "iced": nil, "sur": survey, "shelf": survey} {
		if _, err := task.New(context.Background(), l, task.NewOptions{Name: name, Type: typ}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"iced", "shelf"} {
		if _, err := task.Freeze(filepath.Join(e.Root, "tasks", name), name, "", time.Now().Add(-49*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, filepath.Join(tasks, "next", ".mh", "task.toml"), "schema = 5\ntype = \"audit\"\n")
	return tasks
}

// newReview creates a review task without pull requests.
func newReview(t *testing.T, name string) {
	t.Helper()
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := task.New(context.Background(), l, task.NewOptions{Name: name, Type: tasktype.Review}); err != nil {
		t.Fatal(err)
	}
}

func TestTaskStatusType(t *testing.T) {
	tasks := typeSetup(t)
	typeOf := func(name string, wantCode int) string {
		t.Helper()
		code, out, errOut := run(t, "task", "status", name, "--json")
		var s struct{ Type string }
		if err := json.Unmarshal([]byte(out), &s); code != wantCode || err != nil {
			t.Errorf("%s: exit %d, %v, stderr %q", name, code, err, errOut)
		}
		return s.Type
	}
	if _, out, _ := run(t, "task", "status", "sur"); !strings.Contains(out, "\ntype:         survey\nplaybook:     solo\n") || typeOf("sur", ExitOK) != "survey" {
		t.Errorf("a survey:\n%s", out)
	}
	code, out, errOut := run(t, "task", "status", "next")
	want := "mh: " + filepath.Join(tasks, "next", ".mh", "task.toml") + ` has the unknown type "audit"; this mh knows: development, review, survey` + "\n"
	if code != ExitFailure || strings.Contains(out, "type: ") || errOut != want {
		t.Errorf("an unknown type: exit %d, stderr %q, want %q, stdout:\n%s", code, errOut, want, out)
	}
	if got := typeOf("next", ExitFailure); got != "" {
		t.Errorf("an unknown type is %q in the JSON", got)
	}

	writeTestFile(t, filepath.Join(tasks, "next", ".mh", "task.toml"), "not toml")
	if got := typeOf("next", ExitFailure); got != "development" {
		t.Errorf("a file that can't be parsed: type %q", got)
	}
	writeTestFile(t, filepath.Join(tasks, "v2", "app", ".git"), "gitdir: /nonexistent\n")
	if got := typeOf("v2", ExitOK); got != "development" {
		t.Errorf("an unmanaged folder: type %q", got)
	}
}

func TestTaskListType(t *testing.T) {
	tasks := typeSetup(t)
	list := func(want string, args ...string) {
		t.Helper()
		if code, out, errOut := run(t, append([]string{"task", "list"}, args...)...); code != ExitOK || out != want {
			t.Errorf("%q: exit %d, stderr %q, stdout:\n%s\nwant:\n%s", args, code, errOut, out, want)
		}
	}
	const (
		count  = "2 frozen tasks (mh task list --frozen)\n"
		header = "TASK  PHASE  STEPS  LAST  ATTENTION\n"
		dev    = header + "dev   -      -      <1m   stopped: never started\n"
		sur    = header + "sur   -      -      <1m   stopped: never started\n"
	)
	list(`TASK           TYPE         PHASE  STEPS  LAST  ATTENTION
dev            development  -      -      <1m   stopped: never started
next (broken)  -            -      -      -     unknown
sur            survey       -      -      <1m   stopped: never started
` + count)
	list(`TASK           TYPE         WORKTREE  BRANCH  STATE
dev            development  -         -       -
next (broken)  -            -         -       -
sur            survey       -         -       -
`+count, "--verbose")
	list(`TASK   TYPE         PHASE  STEPS  FROZEN  NOTE
iced   development  -      -      2d      -
shelf  survey       -      -      2d      -
`, "--frozen")

	list(dev+"1 frozen task of type development (mh task list --frozen --type development)\n", "--type", "development")
	list(sur+"\nfrozen:\nTASK   PHASE  STEPS  FROZEN  NOTE\nshelf  -      -      2d      -\n", "--type", "survey", "--all")
	list(`TASK  TYPE         PHASE  STEPS  LAST  ATTENTION
dev   development  -      -      <1m   stopped: never started
sur   survey       -      -      <1m   stopped: never started
2 frozen tasks of type survey or development (mh task list --frozen --type survey --type development)
`, "--type", "survey", "--type", "development", "--type", "survey")

	// Only a frozen task differs, and both tables have the column.
	if err := os.RemoveAll(filepath.Join(tasks, "next")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(tasks, "sur")); err != nil {
		t.Fatal(err)
	}
	list(dev + count)
	list(`TASK  TYPE         PHASE  STEPS  LAST  ATTENTION
dev   development  -      -      <1m   stopped: never started

frozen:
TASK   TYPE         PHASE  STEPS  FROZEN  NOTE
iced   development  -      -      2d      -
shelf  survey       -      -      2d      -
`, "--all")
	list("no active tasks of type survey in "+tasks+"\n1 frozen task of type survey (mh task list --frozen --type survey)\n", "--type", "survey")
	if err := os.RemoveAll(filepath.Join(tasks, "shelf")); err != nil {
		t.Fatal(err)
	}
	list("no frozen tasks of type survey in "+tasks+"\n", "--type", "survey", "--frozen")
	list("[]\n", "--type", "survey", "--json", "--all")

	for _, name := range []string{"audit", ""} {
		code, out, errOut := run(t, "task", "list", "--type", name)
		if want := fmt.Sprintf("mh: --type: unknown type %q; the types are: development, review, survey\n", name); code != ExitUsage || out != "" || !strings.HasPrefix(errOut, want) {
			t.Errorf("--type %q: exit %d, stdout %q, stderr %q", name, code, out, errOut)
		}
	}
	completes(t, "development\nreview\nsurvey\n:4\n", "task", "list", "--type", "")
}

func TestTaskListSteps(t *testing.T) {
	tasks := typeSetup(t)
	writeTestFile(t, filepath.Join(tasks, "dev", "progress.md"), "---\nphase: implementing\napproved: 2026-12-18\nsteps: [{id: 1, status: done}, {id: 2, status: todo}]\n---\n")
	writeTestFile(t, filepath.Join(tasks, "sur", "progress.md"), "---\nphase: sort\napproved: 2026-12-18\n---\n")
	want := `TASK  TYPE         PHASE         STEPS  LAST  ATTENTION
dev   development  implementing  1/2    <1m   stopped: never started
sur   survey       sort          -      <1m   stopped: never started
`
	if code, out, errOut := run(t, "task", "list", "--type", "development", "--type", "survey"); code != ExitOK || !strings.HasPrefix(out, want) {
		t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", code, errOut, out, want)
	}
}

// TestRegisteredTypeInChild checks that a type of tasktypetest also exists in an mh that a test starts.
func TestRegisteredTypeInChild(t *testing.T) {
	typeSetup(t)
	t.Setenv("MH_TEST_AS_MH", "1")
	out, err := exec.Command(os.Args[0], "task", "list", "--type", "survey").Output()
	if err != nil || !strings.Contains(string(out), "\nsur ") {
		t.Errorf("%v:\n%s", err, out)
	}
}

func TestTaskStatusPRs(t *testing.T) {
	for _, command := range []string{"status", "list"} {
		if code, _, errOut := run(t, "task", command, "--refresh", "--cached"); code != ExitUsage || !strings.Contains(errOut, "can't be used together") {
			t.Errorf("task %s with both flags: exit %d, stderr %q", command, code, errOut)
		}
	}

	e := testutil.Env(t)
	hub, tasks := testutil.FakeGH(t), filepath.Join(e.Root, "tasks")
	app, lib := testutil.OriginFor(t, "acme", "app"), testutil.OriginFor(t, "acme", "lib")
	config := "[paths]\ntasks_dir = \"" + tasks + "\"\n"
	for _, origin := range []string{app, lib} {
		clone := testutil.Clone(t, origin)
		config += "[repos." + filepath.Base(clone) + "]\npath = \"" + clone + "\"\nkind = \"github\"\n"
	}
	writeTestFile(t, e.ConfigFile, config)
	t.Chdir(e.Root)
	for _, args := range [][]string{{"new", "t1", "--repos", "app,lib", "--no-run"}, {"add-worktree", "t1", "app", "--name", "low"}} {
		if code, _, errOut := run(t, append([]string{"task"}, args...)...); code != ExitOK {
			t.Fatalf("task %v: %s", args, errOut)
		}
	}
	push := func(worktree, branch, title string) {
		t.Helper()
		testutil.Commit(t, filepath.Join(tasks, "t1", worktree), worktree+".txt", "one\n", title)
		hub.Push(filepath.Join(tasks, "t1", worktree), branch)
	}
	push("app", "t1", "Use\tthe event log for everything that a person may want to know later on")
	push("app-low", "t1-low", "Add an event log")
	upper, lower := hub.Open(app, "t1", "t1-low"), hub.Open(app, "t1-low", "main")
	hub.Stack(lower, upper)
	hub.SetReview(lower, "APPROVED")
	hub.SetChecks(lower, "SUCCESS")
	hub.SetReview(upper, "CHANGES_REQUESTED")
	hub.SetChecks(upper, "PENDING")
	hub.Edit(upper, func(pr *fakegh.PR) { pr.Draft = true })

	block := func(args ...string) string {
		t.Helper()
		code, out, errOut := run(t, append([]string{"task", "status", "t1"}, args...)...)
		if code != ExitOK || errOut != "" {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut)
		}
		if i := strings.Index(out, "pull requests"); i >= 0 {
			return out[i:strings.Index(out, "worktrees:")]
		}
		return ""
	}
	if got := block("--cached"); got != "" {
		t.Errorf("--cached at first: %s", got)
	}
	want := `pull requests:
  #2  open   approved           checks passing  t1-low -> main  Add an event log
  #1  draft  changes requested  checks pending  t1 -> t1-low    Use the event log for everything that a person may want to …
`
	if got := block(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	push("lib", "t1", "Add a parser")
	other := hub.Open(lib, "t1", "main")
	hub.SetReview(other, "REVIEW_REQUIRED")
	hub.Edit(lower, func(pr *fakegh.PR) { pr.Mergeable = "CONFLICTING" })
	want = `pull requests:
  app  #2  open   approved           checks passing  conflicts  t1-low -> main  Add an event log
  app  #1  draft  changes requested  checks pending             t1 -> t1-low    Use the event log for everything that a person may want to …
  lib  #4  open   review required    no checks                  t1 -> main      Add a parser
`
	if got := block("--refresh"); got != want {
		t.Errorf("--refresh, got:\n%s\nwant:\n%s", got, want)
	}

	hub.AddReview(lower, "octocat", "COMMENTED", 3)
	hub.AddReview(other, "hubot", "COMMENTED", 1)
	hub.SetReview(other, "")
	want = `pull requests:
  app  #2  open   approved            checks passing  conflicts  review by octocat, 3 comments  t1-low -> main  Add an event log
  app  #1  draft  changes requested   checks pending                                            t1 -> t1-low    Use the event log for everything that a person may want to …
  lib  #4  open   no review required  no checks                  review by hubot, 1 comment     t1 -> main      Add a parser
`
	if got := block("--refresh"); got != want {
		t.Errorf("new reviews, got:\n%s\nwant:\n%s", got, want)
	}
	hub.AddComment(lower, fakegh.DefaultLogin)
	hub.AddComment(other, fakegh.DefaultLogin)
	hub.SetReview(other, "REVIEW_REQUIRED")

	hub.Edit(lower, func(pr *fakegh.PR) { pr.Mergeable = "MERGEABLE" })
	hub.Edit(upper, func(pr *fakegh.PR) { pr.State = "CLOSED" })
	hub.SetReview(lower, "REVIEW_REQUIRED")
	writeTestFile(t, filepath.Join(tasks, "t1", "progress.md"), "---\nphase: delivering\napproved: 2026-12-18\n---\n")
	const inReview = "in review, <1m: app PR #2: waiting for review\n"
	if code, out, _ := run(t, "task", "status", "t1", "--refresh"); code != ExitOK || !strings.Contains(out, "attention:    "+inReview) {
		t.Errorf("status in review: exit %d\n%s", code, out)
	}
	if code, out, _ := run(t, "task", "list", "--cached"); code != ExitOK || !strings.HasSuffix(out, "  "+inReview) {
		t.Errorf("list in review: exit %d\n%s", code, out)
	}
	if code, out, _ := run(t, "task", "status", "t1", "--cached", "--json"); code != ExitOK || !strings.Contains(out, `"state": "in-review"`) {
		t.Errorf("--json in review: exit %d\n%s", code, out)
	}
	hub.SetChecks(lower, "FAILURE")
	hub.AddReview(lower, "copilot-pull-request-reviewer", "COMMENTED", 3)
	const longSummary = ": app PR #2: checks failing, review by copilot-pull-request-reviewer, 3 comments\n"
	if code, out, _ := run(t, "task", "list", "--refresh"); code != ExitOK || !strings.HasSuffix(out, longSummary) {
		t.Errorf("list with a long login: exit %d\n%s", code, out)
	}

	cache := filepath.Join(tasks, "t1", ".mh", "cache", "prs.json")
	c := github.LoadCache(cache)
	c.AsOf = c.AsOf.Add(-3 * time.Minute)
	if err := github.SaveCache(cache, c); err != nil {
		t.Fatal(err)
	}
	if got := block("--cached"); !strings.HasPrefix(got, "pull requests (as of 3m ago):\n") {
		t.Errorf("old facts:\n%s", got)
	}
}

func TestTaskListWidth(t *testing.T) {
	dir, _ := statusSetup(t)
	// testutil.Env unsets COLUMNS, so these are the no-width outputs.
	_, full, _ := run(t, "task", "list")
	_, fullVerbose, _ := run(t, "task", "list", "--verbose")

	// A width far above the output changes nothing.
	t.Setenv("COLUMNS", "200")
	if _, out, _ := run(t, "task", "list"); out != full {
		t.Errorf("COLUMNS=200 changed the plain list:\n%s\nwant:\n%s", out, full)
	}
	if _, out, _ := run(t, "task", "list", "--verbose"); out != fullVerbose {
		t.Errorf("COLUMNS=200 changed --verbose:\n%s\nwant:\n%s", out, fullVerbose)
	}

	// A width that leaves room for the fixed columns: every line is valid UTF-8
	// no wider than the width, and the widest line is exactly that wide — the
	// cut last column fills the room the fixed columns left.
	checkFit := func(width int, out string) {
		widest := 0
		for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
			if !utf8.ValidString(line) {
				t.Errorf("invalid UTF-8: %q", line)
			}
			if n := utf8.RuneCountInString(line); n > width {
				t.Errorf("line wider than %d: %q", width, line)
			} else if n > widest {
				widest = n
			}
		}
		if widest != width {
			t.Errorf("widest line is %d runes, want %d:\n%s", widest, width, out)
		}
	}
	t.Setenv("COLUMNS", "60")
	_, out, _ := run(t, "task", "list")
	checkFit(60, out)
	if !strings.HasSuffix(strings.TrimSuffix(out, "\n"), "…") {
		t.Errorf("no cut ATTENTION:\n%s", out)
	}
	t.Setenv("COLUMNS", "50")
	_, out, _ = run(t, "task", "list", "--verbose")
	checkFit(50, out)
	if !strings.HasSuffix(strings.TrimSuffix(out, "\n"), "…") {
		t.Errorf("no cut STATE:\n%s", out)
	}

	// The fixed columns with the tabwriter's padding of 2 total 33 for the
	// plain list (TASK 4, PHASE 12, STEPS 5, LAST 4) and 29 for --verbose
	// (TASK 4, WORKTREE 10, BRANCH 9). At or below that, nothing changes and
	// the line wraps as before.
	for _, width := range []int{20, 32, 33} {
		t.Setenv("COLUMNS", strconv.Itoa(width))
		if _, out, _ := run(t, "task", "list"); out != full {
			t.Errorf("COLUMNS=%d changed the plain list:\n%s\nwant:\n%s", width, out, full)
		}
	}
	for _, width := range []int{20, 28, 29} {
		t.Setenv("COLUMNS", strconv.Itoa(width))
		if _, out, _ := run(t, "task", "list", "--verbose"); out != fullVerbose {
			t.Errorf("COLUMNS=%d changed --verbose:\n%s\nwant:\n%s", width, out, fullVerbose)
		}
	}

	// Just above the fixed sum, only the last column is cut — the fixed
	// headers stay whole — and every data line fills the width exactly.
	plainPrefix, _, _ := strings.Cut(strings.SplitN(full, "\n", 2)[0], "ATTENTION")
	verbosePrefix, _, _ := strings.Cut(strings.SplitN(fullVerbose, "\n", 2)[0], "STATE")
	for _, c := range []struct {
		verbose bool
		width   int
		prefix  string
		tail    string // the last header cell: whole while it fits, else cut
	}{
		{false, 34, plainPrefix, "…"},
		{false, 36, plainPrefix, "AT…"},
		{false, 40, plainPrefix, "ATTENT…"},
		{true, 30, verbosePrefix, "…"},
		{true, 33, verbosePrefix, "STA…"},
		{true, 36, verbosePrefix, "STATE"}, // the header fits; the cells still cut
	} {
		args := []string{"task", "list"}
		if c.verbose {
			args = append(args, "--verbose")
		}
		t.Setenv("COLUMNS", strconv.Itoa(c.width))
		_, out, _ := run(t, args...)
		if header, _, _ := strings.Cut(out, "\n"); header != c.prefix+c.tail {
			t.Errorf("COLUMNS=%d %v: header %q, want %q", c.width, c.verbose, header, c.prefix+c.tail)
		}
		for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n")[1:] {
			if n := utf8.RuneCountInString(line); n != c.width {
				t.Errorf("COLUMNS=%d %v: line %q is %d runes, want %d", c.width, c.verbose, line, n, c.width)
			}
		}
	}

	// Non-ASCII attention text at a narrow width: the cut is rune-based. The
	// 150-rune summary is first capped by listAttention to 119 é + …, and the
	// 130-rune cell is then cut to the 33 the fixture's fixed columns leave at
	// COLUMNS=60 (27 now that the phase is design): the line ends with exactly
	// 22 é and the mark. A byte-based cut would land somewhere else.
	writeTestFile(t, filepath.Join(dir, "progress.md"), "---\nphase: design\nnext: "+strings.Repeat("é", 150)+"\n---\n")
	t.Setenv("COLUMNS", "60")
	_, out, _ = run(t, "task", "list")
	want := "t1    design  -      3h    idle, 3h: " + strings.Repeat("é", 22) + "…"
	if lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n"); len(lines) != 2 || lines[1] != want {
		t.Errorf("non-ASCII list:\n%s\nwant the row:\n%s", out, want)
	}
}

func TestTaskListWidthJSON(t *testing.T) {
	_, _ = statusSetup(t)
	// testutil.Env unset COLUMNS, so this run has no known width. It must come
	// first: the t.Setenv below is in effect until the test returns.
	_, plain, errOut := run(t, "task", "list", "--json")
	if errOut != "" {
		t.Fatalf("stderr %q", errOut)
	}
	t.Setenv("COLUMNS", "40")
	_, narrow, errOut := run(t, "task", "list", "--json")
	if errOut != "" {
		t.Fatalf("stderr %q", errOut)
	}
	if narrow != plain {
		t.Errorf("--json changed with COLUMNS=40:\n%s\nwant:\n%s", narrow, plain)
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

	// A name or issue reference wins over the working directory and $MH_TASK.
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

// A control character in a cell — a multi-line git error from worktreeState, a
// tab — would split a row across lines or open a column the fit never counted, so
// the table would run past the width it was fitted to. table.Printable
// around every cell keeps one row to one line. The test asserts the sanitized
// text stays contiguous in the row, which a dropped Printable breaks either way.
func TestPrintListSanitizesControlCharacters(t *testing.T) {
	now := time.Now()
	verbose := &status.Status{}
	verbose.Info = &task.Info{Name: "t1", Managed: true}
	verbose.Worktrees = []task.WorktreeInfo{{Dir: "app", Branch: "t1", CurrentBranch: "t1", Exists: true, Error: "fatal:\n\tbad rev"}}
	plain := &status.Status{}
	plain.Info = &task.Info{Name: "t1", Managed: true}
	plain.FrontMatter.Phase = "design\nin review\ttoday"
	// A non-empty last column, so a narrow width has something to cut.
	plain.Attention = status.Attention{State: "idle", Summary: "waiting on review"}

	for _, c := range []struct {
		print func(w io.Writer) error
		text  string // the cell's text once the control characters are spaces
	}{
		{func(w io.Writer) error { return printWorktreeList(w, []*status.Status{verbose}, false, 100) }, "clean, error: fatal:  bad rev"},
		{func(w io.Writer) error { return printList(w, []*status.Status{plain}, false, now, 100) }, "design in review today"},
	} {
		var b strings.Builder
		if err := c.print(&b); err != nil {
			t.Fatal(err)
		}
		out := b.String()
		if lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n"); len(lines) != 2 {
			t.Errorf("%d lines, want a header and one row:\n%s", len(lines), out)
		}
		if !strings.Contains(out, c.text) {
			t.Errorf("no %q in:\n%s", c.text, out)
		}
	}

	// Narrow widths, each strictly below that list's full width, so the fit
	// really does cut the last column: the row is then exactly the width and
	// ends with the cut mark, while the fixed columns and the whole header
	// cell stay as they were. The fixtures' fixed columns total 24 for
	// --verbose (TASK 4, WORKTREE 8, BRANCH 6, plus the tabwriter's padding of
	// 2) and 43 for the plain list (TASK 4, PHASE 22, STEPS 5, LAST 4), and
	// their last cells are 29 and 23 runes wide — wider than what is left of
	// 40 and 55, so each cut row is exactly that wide.
	for _, c := range []struct {
		name   string
		print  func(w io.Writer) error
		width  int
		header string // the whole header row: the last column is not cut at these widths
	}{
		{"--verbose", func(w io.Writer) error { return printWorktreeList(w, []*status.Status{verbose}, false, 40) }, 40,
			"TASK  WORKTREE  BRANCH  STATE"},
		{"", func(w io.Writer) error { return printList(w, []*status.Status{plain}, false, now, 55) }, 55,
			"TASK  PHASE                   STEPS  LAST  ATTENTION"},
	} {
		var b strings.Builder
		if err := c.print(&b); err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
		if len(lines) != 2 {
			t.Fatalf("%s: %d lines, want a header and one row:\n%s", c.name, len(lines), b.String())
		}
		if lines[0] != c.header {
			t.Errorf("%s: header %q, want %q", c.name, lines[0], c.header)
		}
		for _, line := range lines {
			if !utf8.ValidString(line) {
				t.Errorf("%s: invalid UTF-8: %q", c.name, line)
			}
			if n := utf8.RuneCountInString(line); n > c.width {
				t.Errorf("%s: line wider than %d (%d runes): %q", c.name, c.width, n, line)
			}
		}
		if n := utf8.RuneCountInString(lines[1]); n != c.width {
			t.Errorf("%s: row %q is %d runes, want %d", c.name, lines[1], n, c.width)
		} else if !strings.HasSuffix(lines[1], "…") {
			t.Errorf("%s: row is not cut:\n%s", c.name, b.String())
		}
	}
}
