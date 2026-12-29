package agentrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fakeagent"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// newProcessFixture has a builder and an explorer that run as processes, and
// another harness, "second".
func newProcessFixture(t *testing.T) *fixture {
	t.Helper()
	return newFixture(t, "[harnesses.second.headless]\nargv = [\"{mh}\", \"internal\", \"fake-agent\", \"@resume\", \"@access\"]\nprompt_via = \"stdin\"\naccess.full = []\n"+
		"groups.resume = [\"--session\", \"{session}\"]\n"+
		"output = {format = \"json\", response = [\"response\"], session = \"conversation_id\"}\n",
		"builder.harness=fake", "builder.model=b1", "builder.effort=low", "explorer.harness=fake", "explorer.model=e1")
}

func (f *fixture) runRole(req Request, script string) (*Outcome, error) {
	f.t.Helper()
	scriptFile := filepath.Join(f.root, req.Role+".json")
	write(f.t, scriptFile, script)
	return Run(context.Background(), f.l, f.request(req, scriptFile))
}

func (f *fixture) mustRunRole(req Request, script string) *Outcome {
	f.t.Helper()
	o, err := f.runRole(req, script)
	if err != nil {
		f.t.Fatal(err)
	}
	return o
}

// commit is a shell command that commits a new file in the worktree.
func commit(worktree, name string) string {
	return "cd " + worktree + " && echo x > " + name + " && git add " + name + " && git commit -q -m 'Add " + name + "' -m 'Why.'"
}

func commands(cmds ...string) string {
	var quoted []string
	for _, c := range cmds {
		quoted = append(quoted, jsonString(c))
	}
	return `{"response":"Done.\n\n## Summary\n- Findings: 1 high, 0 medium, 0 low","commands":[` + strings.Join(quoted, ",") + `]}`
}

func printed(o *Outcome) string {
	var b bytes.Buffer
	if o.Failure != "" {
		PrintFailure(&b, o)
	} else {
		PrintSuccess(&b, o)
	}
	return b.String()
}

func TestBuilder(t *testing.T) {
	f := newProcessFixture(t)
	args := filepath.Join(f.root, "args.txt")
	t.Setenv(fakeagent.EnvArgs, args)
	app := filepath.Join(f.taskDir, "app")
	req := Request{Role: "builder", Out: "notes/step-2-report.md", Worktree: "app/", Step: 2}
	first, second := commit("app", "a"), commit("app", "b")
	o := f.mustRunRole(req, commands(first, second))
	out := filepath.Join(f.taskDir, "notes", "step-2-report.md")
	report := "Done.\n\n## Summary\n- Findings: 1 high, 0 medium, 0 low\n" + first + ": ok\n" + second + ": ok\n"
	if o.Failure != "" || len(o.Warnings) != 0 || read(t, out) != report {
		t.Fatalf("outcome %+v, report %q", o, read(t, out))
	}
	log := strings.Fields(testutil.Git(t, app, "log", "-2", "--format=%h", "--abbrev=7"))
	if got, want := printed(o), "report: "+out+"\nsession: fake-session\ncommits: 2 in app\n  "+log[1]+" Add a\n  "+log[0]+" Add b\n\n"+report; got != want {
		t.Errorf("stdout:\n%s\nwant:\n%s", got, want)
	}
	if got := read(t, args); got != "--permissions full\n" {
		t.Errorf("arguments %q", got)
	}

	sent := read(t, f.record)
	for _, want := range []string{"<!-- mh role builder, ", "Your step is step 2 in `design.md`", "Nobody can answer during this run",
		"\n## Brief\n\n- Task folder: " + f.taskDir + "\n- Worktree: " + app + "\n- Report, which mh writes from your final response: " + out + "\n\n"} {
		if !strings.Contains(sent, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
	r := readRecord(t, StatePaths(f.taskDir, out).Record)
	if r.Role != "builder" || r.Model != "b1" || r.Effort != "low" || r.Permissions != "full" || r.Worktree != "app" || r.Step != 2 || r.Commits == nil || *r.Commits != 2 {
		t.Errorf("record %+v", r)
	}
	evs := f.runEvents()
	if len(evs) != 2 {
		t.Fatalf("events %+v", evs)
	}
	if d := decode[events.RunStartedData](t, evs[0]); d.Role != "builder" || d.RunAs != "process" || d.Worktree != "app" || d.Step != 2 {
		t.Errorf("run.started %s", evs[0].Data)
	}
	if d := decode[events.RunFinishedData](t, evs[1]); d.Commits == nil || *d.Commits != 2 || d.Findings != nil {
		t.Errorf("run.finished %s", evs[1].Data)
	}

	// More work in the same session, which adds no commit.
	req.Resume, req.Step = true, 0
	o = f.mustRunRole(req, `{"response":"Nothing to do."}`)
	want := "## Follow-up\n\n- Worktree: " + app + "\n\nReview commit abc in app/.\n\nEnd with a complete report, as before; it replaces `" + out + "`.\n"
	if got := read(t, f.record); o.Failure != "" || got != want {
		t.Errorf("%+v, follow-up prompt %q", o, got)
	}
	if got := read(t, args); got != "--session fake-session --permissions full\n" {
		t.Errorf("resumed: arguments %q", got)
	}
	if got := printed(o); !strings.HasSuffix(got, "\ncommits: 0 in app\n\nNothing to do.\n") {
		t.Errorf("stdout %q", got)
	}
	evs = f.runEvents()
	if s := string(evs[2].Data); strings.Contains(s, `"step"`) {
		t.Errorf("run.started without a step: %s", s)
	}
	if s := string(evs[3].Data); !strings.Contains(s, `"commits":0`) {
		t.Errorf("run.finished without commits: %s", s)
	}
}

func TestBuilderWarnings(t *testing.T) {
	f := newProcessFixture(t)
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "other", filepath.Join(f.taskDir, "other"))
	run := func(cmds ...string) *Outcome {
		t.Helper()
		return f.mustRunRole(Request{Role: "builder", Out: "notes/b.md", Worktree: "app"}, commands(cmds...))
	}
	check := func(o *Outcome, commits int, warnings ...string) {
		t.Helper()
		if o.Failure != "" || len(o.Commits) != commits || strings.Join(o.Warnings, "\n") != strings.Join(warnings, "\n") {
			t.Errorf("%d commits, %+v\nwant %d and %q", len(o.Commits), o, commits, warnings)
		}
	}
	head := func() string { return testutil.Git(t, filepath.Join(f.taskDir, "app"), "rev-parse", "HEAD")[:7] }

	check(run(commit("app", "a")), 1)
	check(run("echo x > app/new", commit("other", "x")), 0,
		"HEAD or status changed during the run in: other", "uncommitted changes in app after the run")
	check(run(), 0, "uncommitted changes in app after the run")
	rewritten := "history was rewritten in app: its HEAD no longer contains " + head() + ", where the run started"
	check(run("cd app && git add new && git commit -q --amend -m Amended"), 1, rewritten)
}

// If mh can't tell a builder's commits, it says so and shows no number.
func TestUnknownCommits(t *testing.T) {
	const cantTell = "can't tell what the builder did in %s: "
	for _, tc := range []struct{ name, command, warning string }{
		{"no .git", "rm %[1]s/.git", cantTell},
		{"no folder", "rm -r %[1]s", cantTell + "missing"},
		{"another repo", "rm %[1]s/.git && git init -q %[1]s && git -C %[1]s add . && git -C %[1]s commit -q -m New", "can't list the builder's commits: "},
	} {
		// task.toml records only app.
		for _, worktree := range []string{"app", "extra"} {
			t.Run(tc.name+", "+worktree, func(t *testing.T) {
				f := newProcessFixture(t)
				testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "extra", filepath.Join(f.taskDir, "extra"))
				o := f.mustRunRole(Request{Role: "builder", Out: "notes/b.md", Worktree: worktree}, commands(fmt.Sprintf(tc.command, worktree)))
				warning := strings.ReplaceAll(tc.warning, "%s", worktree)
				if o.Failure != "" || len(o.Warnings) != 1 || !strings.HasPrefix(o.Warnings[0], warning) || strings.HasSuffix(o.Warnings[0], ": ") {
					t.Fatalf("%+v\nwant the warning %q", o, warning)
				}
				if got := printed(o); strings.Contains(got, "\ncommits: ") || !strings.Contains(got, "\nWARNING: "+o.Warnings[0]+"\n\nDone.\n") {
					t.Errorf("stdout:\n%s", got)
				}
				if r := readRecord(t, StatePaths(f.taskDir, "b.md").Record); r.Commits != nil {
					t.Errorf("record %+v", r)
				}
				if evs := f.runEvents(); strings.Contains(string(evs[len(evs)-1].Data), `"commits"`) {
					t.Errorf("run.finished %s", evs[len(evs)-1].Data)
				}
			})
		}
	}
}

func TestBuilderFailure(t *testing.T) {
	f := newProcessFixture(t)
	out := filepath.Join(f.taskDir, "notes", "b.md")
	write(t, out, "old\n")
	o := f.mustRunRole(Request{Role: "builder", Out: out, Worktree: "app"}, `{"exit_code":3,"commands":[`+jsonString(commit("app", "a"))+`,"echo x > app/new"]}`)
	if got := printed(o); !strings.HasPrefix(got, "RUN FAILED (builder): exit status 3") ||
		!strings.Contains(got, "\nWARNING: uncommitted changes in app after the run\nsession: fake-session\nlog: ") {
		t.Errorf("stderr:\n%s", got)
	}
	if read(t, out) != "old\n" {
		t.Error("the report was replaced")
	}
	if r := readRecord(t, StatePaths(f.taskDir, out).Record); r.Commits == nil || *r.Commits != 1 {
		t.Errorf("record %+v", r)
	}
	if evs := f.runEvents(); len(evs) != 2 || evs[1].Type != events.RunFailed {
		t.Errorf("events %+v", evs)
	}
}

func TestExplorer(t *testing.T) {
	f := newProcessFixture(t)
	args := filepath.Join(f.root, "args.txt")
	t.Setenv(fakeagent.EnvArgs, args)
	req := Request{Role: "explorer", Out: "notes/x-report.md"}
	o := f.mustRunRole(req, `{"response":"It's in a.go:3.\n\n"}`)
	out := filepath.Join(f.taskDir, "notes", "x-report.md")
	if got, want := printed(o), "report: "+out+"\nsession: fake-session\n\nIt's in a.go:3.\n"; got != want || read(t, out) != "It's in a.go:3.\n" {
		t.Errorf("stdout %q, want %q", got, want)
	}
	if got := read(t, args); got != "--permissions auto --read-only\n" {
		t.Errorf("arguments %q", got)
	}
	sent := read(t, f.record)
	if !strings.Contains(sent, "<!-- mh role explorer, ") || !strings.Contains(sent, "\n- Task folder: "+f.taskDir+"\n- Report, which mh writes from your final response: "+out+"\n") {
		t.Errorf("prompt:\n%s", sent)
	}
	if r := readRecord(t, StatePaths(f.taskDir, out).Record); r.Role != "explorer" || r.Model != "e1" || r.Permissions != "auto" || r.Worktree != "" || r.Commits != nil {
		t.Errorf("record %+v", r)
	}

	// It isn't allowed to change any worktree.
	req.Resume = true
	o = f.mustRunRole(req, commands("echo x > app/new"))
	if len(o.Warnings) != 1 || o.Warnings[0] != "HEAD or status changed during the run in: app" || o.Worktree != "" {
		t.Errorf("outcome %+v", o)
	}
	if got := read(t, f.record); !strings.HasPrefix(got, "## Follow-up\n\nReview commit abc in app/.\n\nEnd with") {
		t.Errorf("follow-up prompt %q", got)
	}
	if o := f.mustRunRole(req, `{"status":"ERROR"}`); !strings.HasPrefix(printed(o), "RUN FAILED (explorer): status \"ERROR\"\n") {
		t.Errorf("stderr:\n%s", printed(o))
	}
}

// Each role's timeout is its own.
func TestRoleTimeout(t *testing.T) {
	f := newProcessFixture(t)
	f.set("roles.explorer.timeout=100ms")
	if o := f.mustRunRole(Request{Role: "explorer", Out: "notes/x.md"}, `{"delay":"60s"}`); o.Failure != "timed out after 100ms" {
		t.Errorf("failure %q", o.Failure)
	}
}

func TestWorktreeArgument(t *testing.T) {
	f := newProcessFixture(t)
	extra := filepath.Join(f.taskDir, "extra")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "extra", extra)
	link := filepath.Join(f.root, "link")
	if err := os.Symlink(f.taskDir, link); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		extra:                       "extra", // unrecorded
		filepath.Join(link, "app"):  "app",
		"./app/../app":              "app",
		"notes":                     "",
		".":                         "",
		f.app:                       "",
		filepath.Join("app", "git"): "",
	} {
		o, err := f.runRole(Request{Role: "builder", Out: "notes/b.md", Worktree: path}, "{}")
		switch {
		case want != "" && (err != nil || o.Worktree != want):
			t.Errorf("%s: %+v, %v", path, o, err)
		case want == "" && (err == nil || !strings.HasPrefix(err.Error(), "--worktree "+path+" ")):
			t.Errorf("%s: %+v, %v", path, o, err)
		}
	}
	_, err := f.runRole(Request{Role: "builder", Out: "notes/b.md", Worktree: "notes"}, "{}")
	if want := "--worktree notes isn't one of the task's worktrees: app, extra"; err == nil || err.Error() != want {
		t.Errorf("%v, want %s", err, want)
	}
}

func TestOneBuilderPerWorktree(t *testing.T) {
	f := newProcessFixture(t)
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "other", filepath.Join(f.taskDir, "other"))
	started, finish := filepath.Join(f.root, "started"), filepath.Join(f.root, "finish")
	done := make(chan *Outcome, 1)
	script := filepath.Join(f.root, "first.json")
	write(t, script, commands(fmt.Sprintf("touch %s; until test -e %s; do sleep 0.02; done", started, finish)))
	go func() {
		o, err := Run(context.Background(), f.l, f.request(Request{Role: "builder", Out: "notes/b1.md", Worktree: "app"}, script))
		if err != nil {
			t.Error(err)
		}
		done <- o
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the first builder never started")
		}
	}

	second := Request{Role: "builder", Out: "notes/b2.md", Worktree: "app"}
	const want = "another builder is running in worktree app; wait for it to end, or use another worktree"
	if _, err := f.runRole(second, "{}"); err == nil || err.Error() != want {
		t.Errorf("%v, want %s", err, want)
	}
	if _, err := os.Stat(StatePaths(f.taskDir, "b2.md").Record); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused run left a record: %v", err)
	}
	// Other worktrees and roles aren't affected.
	f.mustRunRole(Request{Role: "builder", Out: "notes/b3.md", Worktree: "other"}, "{}")
	f.mustRunRole(Request{Role: "explorer", Out: "notes/x.md"}, "{}")
	// A run without a record yet counts as the last one for its --out.
	if _, err := f.runRole(Request{Role: "explorer", Out: "notes/b1.md"}, "{}"); err == nil || !strings.Contains(err.Error(), "the last run for it was the builder's") {
		t.Errorf("--out of a running builder: %v", err)
	}

	write(t, finish, "")
	if o := <-done; o == nil || o.Failure != "" {
		t.Fatalf("first builder: %+v", o)
	}
	f.mustRunRole(second, "{}")
}

func TestLastRun(t *testing.T) {
	f := newProcessFixture(t)
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "other", filepath.Join(f.taskDir, "other"))
	refused := func(req Request, want string) {
		t.Helper()
		if _, err := f.runRole(req, "{}"); err == nil || err.Error() != want {
			t.Errorf("%+v: %v\nwant %s", req, err, want)
		}
	}
	const instead = "; run without --resume, and name the earlier report in the brief"
	builder := Request{Role: "builder", Out: "notes/b.md", Worktree: "app"}
	resumed := builder
	resumed.Resume = true
	refused(resumed, "--resume: no saved session for b.md (the earlier run may have failed); run again without --resume")
	f.mustRunRole(builder, "{}")

	for _, resume := range []bool{false, true} {
		refused(Request{Role: "explorer", Out: "notes/b.md", Resume: resume}, "--out notes/b.md: the last run for it was the builder's; pick another name for the explorer")
		refused(Request{Role: "reviewer", Out: "notes/b.md", Resume: resume}, "--out notes/b.md: the last run for it was the builder's; pick another name for the reviewer")
	}

	elsewhere := resumed
	elsewhere.Worktree = "other"
	refused(elsewhere, "--resume: the last run for b.md was in worktree app, and this one is for other"+instead)
	f.set("roles.builder.harness=second")
	refused(resumed, "--resume: the last run for b.md was in fake, and this one is in second"+instead)
	f.set("roles.reviewer.harness=second")
	f.mustRunRole(resumed, "{}") // the refusals left the session alone

	f.set("roles.reviewer.harness=fake")
	f.mustRunRole(Request{Role: "reviewer", Out: "notes/r.md"}, "{}")
	f.set("roles.reviewer.harness=second")
	refused(Request{Role: "reviewer", Out: "notes/r.md", Resume: true},
		"--resume: the last run for r.md was in fake, and this one is in second; run without --resume, and name the earlier findings in the brief")

	// The record of a run that never started names its harness, so the session of the one before has to go.
	f.set(`roles.builder.harness=second;harnesses.second.headless.argv=["/nonexistent/harness", "@resume", "@access"]`)
	if o := f.mustRunRole(builder, "{}"); !strings.Contains(o.Failure, "starting /nonexistent/harness") {
		t.Fatalf("outcome %+v", o)
	}
	f.set("roles.builder.harness=second")
	refused(resumed, "--resume: no saved session for b.md (the earlier run may have failed); run again without --resume")
}

func TestLastRunFromTheLog(t *testing.T) {
	f := newProcessFixture(t)
	req := Request{Role: "builder", Out: "notes/b.md", Worktree: "app"}
	f.mustRunRole(req, "{}")
	out := filepath.Join(f.taskDir, "notes", "b.md")
	check := func(what string, want lastRun) {
		t.Helper()
		if got, err := findLastRun(f.taskDir, out); err != nil || got != want {
			t.Errorf("%s: %+v, %v; want %+v", what, got, err, want)
		}
	}
	logged := func(typ string, data any) {
		t.Helper()
		if err := task.LogEvent(f.taskDir, "t1", typ, data); err != nil {
			t.Fatal(err)
		}
	}
	check("a finished run", lastRun{"builder", "fake", "app"})
	logged(events.RunStarted, events.RunStartedData{Role: "reviewer", Harness: "agy", Out: filepath.Join(f.taskDir, "notes", "else.md")})
	check("another file's run", lastRun{"builder", "fake", "app"})
	logged(events.RunWaiting, events.RunWaitingData{Role: "builder", Out: out, Service: "s"})
	check("a run that only waited", lastRun{"builder", "fake", "app"})
	logged(events.RunStarted, events.RunStartedData{Role: "builder", Harness: "agy", Worktree: "app-2", Out: out})
	check("a run without a record", lastRun{"builder", "agy", "app-2"})
	write(t, StatePaths(f.taskDir, out).Record, "not toml [")
	check("a broken record", lastRun{"builder", "agy", "app-2"})
}

func TestPrintLongRuns(t *testing.T) {
	o := &Outcome{Role: "builder", Out: "/t/notes/b.md", Worktree: "app", CommitsKnown: true}
	for i := 1; i <= 25; i++ {
		o.Commits = append(o.Commits, testCommit(i))
	}
	lines := func(n int) string {
		var b strings.Builder
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&b, "line %d\n", i)
		}
		return b.String()
	}
	for n, cut := range map[int]string{59: "", 60: "", 61: "… 1 more line in /t/notes/b.md\n", 83: "… 23 more lines in /t/notes/b.md\n"} {
		o.Report = lines(n)
		if got := printed(o); !strings.HasPrefix(got, "report: /t/notes/b.md\nsession: none\ncommits: 25 in app\n  … 5 earlier\n  0000006 Commit 6\n") ||
			!strings.HasSuffix(got, "\n  0000025 Commit 25\n\n"+lines(min(n, 60))+cut) {
			t.Errorf("%d lines:\n%s", n, got)
		}
	}
}

// A builder's report on a final review's fixes isn't a final review.
func TestFinalReviewAndABuildersReport(t *testing.T) {
	f := newProcessFixture(t)
	f.mustRunRole(Request{Role: "reviewer", Out: "notes/final-review.md"}, "{}")
	f.mustRunRole(Request{Role: "builder", Out: "notes/final-review-fixes-report.md", Worktree: "app"}, commands(commit("app", "a")))
	rv, err := FinalReview(f.taskDir, f.runEvents())
	if err != nil || rv == nil || rv.Out != "notes/final-review.md" || rv.State != StateFinished || rv.Heads["app"].Head == "" {
		t.Errorf("%+v, %v", rv, err)
	}
}

func testCommit(i int) gitx.Commit {
	return gitx.Commit{SHA: fmt.Sprintf("%07d%033d", i, 0), Message: fmt.Sprintf("Commit %d\n\nWhy.", i)}
}
