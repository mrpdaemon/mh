package agentrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/fakeagent"
	"github.com/mrpdaemon/mh/internal/harness/headless"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/service"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// The test binary stands in for mh when the fake adapter runs it as
// `{mh} internal fake-agent …`, and when a service starts as
// `mh internal run-service <file>`.
func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == "internal" && os.Args[2] == "run-service" {
		fmt.Fprintln(os.Stderr, "mh:", service.RunProcess(os.Args[3]))
		os.Exit(1)
	}
	if os.Getenv("MH_TEST_FAKEAGENT") == "1" {
		args := os.Args[1:]
		if len(args) < 2 || args[0] != "internal" || args[1] != "fake-agent" {
			os.Exit(99)
		}
		os.Exit(fakeagent.Run(args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

type fixture struct {
	t       *testing.T
	root    string
	taskDir string
	app     string // the app repo's main checkout
	l       *config.Loaded
	record  string // where the fake agent records its prompt
	review  string // the ID of the review that begin began last
}

// newFixture makes task t1 with a worktree of repo app and a brief in notes/.
// extraConfig is appended to the config file. The reviewer runs in the fake
// harness, and settings change the default profile further.
func newFixture(t *testing.T, extraConfig string, settings ...string) *fixture {
	t.Helper()
	e := testutil.Env(t)
	testutil.SetProfile(t, e, append([]string{"reviewer.harness=fake"}, settings...)...)
	f := &fixture{t: t, root: e.Root, app: testutil.Clone(t, testutil.Origin(t))}
	tasks := filepath.Join(e.Root, "tasks")
	write(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+f.app+"\"\n"+
		"[roles.reviewer]\ntimeout = \"30s\"\n"+extraConfig)
	f.load()
	res, err := task.New(context.Background(), f.l, task.NewOptions{Name: "t1", Repos: []string{"app"}})
	if err != nil || res.Failed() {
		t.Fatalf("task new: %v %+v", err, res)
	}
	f.taskDir = res.Dir
	write(t, filepath.Join(f.taskDir, "notes", "brief.md"), "Review commit abc in app/.\n")
	f.record = filepath.Join(e.Root, "prompt.txt")
	return f
}

func (f *fixture) load() {
	f.t.Helper()
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		f.t.Fatal(err)
	}
	f.l = l
}

// set reloads the config with MH_SET. Changes made to f.l.Config directly are
// lost when Run applies the task's roles.
func (f *fixture) set(kv string) {
	f.t.Helper()
	f.t.Setenv("MH_SET", kv)
	f.load()
}

func (f *fixture) out() string { return filepath.Join(f.taskDir, "notes", "review.md") }

// run runs the reviewer from the task folder with the fake agent following script.
func (f *fixture) run(script string, resume bool) (*Outcome, error) {
	f.t.Helper()
	return f.runCtx(context.Background(), script, resume)
}

func (f *fixture) runCtx(ctx context.Context, script string, resume bool) (*Outcome, error) {
	f.t.Helper()
	scriptFile := filepath.Join(f.root, "script.json")
	write(f.t, scriptFile, script)
	return Run(ctx, f.l, f.request(Request{Role: "reviewer", Out: "notes/review.md", Resume: resume}, scriptFile))
}

// request completes a request with the fixture's brief and the fake agent's environment.
func (f *fixture) request(req Request, scriptFile string) Request {
	req.Brief, req.Cwd, req.Version, req.KillGrace, req.ServiceInterval = "notes/brief.md", f.taskDir, "1.2.3-test", time.Second, interval
	req.Env = []string{"MH_TEST_FAKEAGENT=1", "MH_FAKE_SCRIPT=" + scriptFile, "MH_FAKE_RECORD=" + f.record}
	return req
}

func (f *fixture) mustRun(script string, resume bool) *Outcome {
	f.t.Helper()
	o, err := f.run(script, resume)
	if err != nil {
		f.t.Fatal(err)
	}
	return o
}

func (f *fixture) paths() Paths { return StatePaths(f.taskDir, f.out()) }

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func readRecord(t *testing.T, path string) Record {
	t.Helper()
	var r Record
	if _, err := toml.DecodeFile(path, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestSuccess(t *testing.T) {
	f := newFixture(t, "")
	resp := "Let me look.\n## Summary\ndraft\n\n## Summary  \n- Findings: 1 high\n\n## Findings\n### 1. [high] x\nBad.\n"
	o := f.mustRun(`{"response":`+jsonString(resp)+`,"session_id":"s-1"}`, false)
	if o.Failure != "" || len(o.Warnings) != 0 {
		t.Fatalf("failure %q, warnings %q", o.Failure, o.Warnings)
	}
	findings := "## Summary  \n- Findings: 1 high\n\n## Findings\n### 1. [high] x\nBad.\n"
	if got := read(t, f.out()); got != findings {
		t.Errorf("findings %q", got)
	}
	if o.Out != f.out() || o.Session != "s-1" || o.Summary != "## Summary  \n- Findings: 1 high\n" {
		t.Errorf("outcome %+v", o)
	}
	p := f.paths()
	if s := read(t, p.Session); s != "s-1\n" {
		t.Errorf("session file %q", s)
	}
	sent := read(t, f.record)
	if saved := read(t, p.Prompt); saved != sent {
		t.Errorf("saved prompt differs from the one sent:\n%s\n---\n%s", saved, sent)
	}
	for _, want := range []string{"<!-- mh role reviewer, mh 1.2.3-test -->", "## Facts", "## Brief",
		"- Task folder: " + f.taskDir, "- Findings file, which mh writes from your final response: " + f.out(), "Review commit abc in app/.",
		"Don't start any agents of your own."} {
		if !strings.Contains(sent, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if !strings.HasSuffix(sent, "\n\nReview commit abc in app/.\n") {
		t.Errorf("prompt doesn't end with the brief: %q", sent[max(0, len(sent)-200):])
	}
	if j := read(t, p.JSON); !strings.Contains(j, `"conversation_id":"s-1"`) {
		t.Errorf(".json %q", j)
	}
	r := readRecord(t, p.Record)
	if r.Role != "reviewer" || r.Harness != "fake" || r.Permissions != "auto" || r.Worktree != "" || r.Commits != nil || r.ExitCode != 0 || r.Session != "s-1" || r.Resume ||
		r.Failure != "" || !strings.Contains(r.Usage, "input_tokens") || r.Started.IsZero() || r.Finished.Before(r.Started) {
		t.Errorf("record %+v", r)
	}

	var b bytes.Buffer
	PrintSuccess(&b, o)
	want := "findings: " + f.out() + "\nsession: s-1\n\n## Summary  \n- Findings: 1 high\n"
	if b.String() != want {
		t.Errorf("stdout:\n%s\nwant:\n%s", b.String(), want)
	}
}

func TestCustomizedPrompt(t *testing.T) {
	f := newFixture(t, "")
	roles := f.l.Config.Paths.RolesDir
	write(t, filepath.Join(roles, "reviewer.d", "strict.md"), "Check the tests twice.\n")
	write(t, filepath.Join(roles, "development", "reviewer", "sections", "format.md"), "Reply in verse.\n")
	o := f.mustRun(`{}`, false)
	if o.Failure != "" || len(o.Warnings) != 1 || !strings.Contains(o.Warnings[0], `section "format" is protected`) {
		t.Errorf("failure %q, warnings %q", o.Failure, o.Warnings)
	}
	sent := read(t, f.record)
	if !strings.Contains(sent, "\n\n<!-- from roles/reviewer.d/strict.md -->\nCheck the tests twice.\n\n\n## Brief\n") || strings.Contains(sent, "verse") {
		t.Errorf("prompt:\n%s", sent)
	}
}

func TestMisplacedReplacement(t *testing.T) {
	f := newFixture(t, "")
	write(t, filepath.Join(f.l.Config.Paths.RolesDir, "reviewer.md"), "Mine.\n")
	_, err := f.run(`{}`, false)
	if err == nil || !strings.Contains(err.Error(), "reviewer.md isn't in the folder of a type of task: move it to roles/development/reviewer.md") {
		t.Errorf("error %v", err)
	}
	if _, err := os.Stat(f.record); err == nil {
		t.Error("the agent started")
	}
}

func TestResume(t *testing.T) {
	f := newFixture(t, "")
	f.mustRun(`{"session_id":"s-1"}`, false)
	write(t, filepath.Join(f.taskDir, "notes", "brief.md"), "Re-check fix def.\n")
	o := f.mustRun(`{}`, true)
	if o.Failure != "" || o.Session != "s-1" {
		t.Fatalf("resume outcome %+v", o) // the fake agent echoes the --session it was given
	}
	want := "## Follow-up review round\n\nRe-check fix def.\n\nReply with the complete current findings; they replace `" + f.out() + "`.\n"
	if sent := read(t, f.record); sent != want {
		t.Errorf("resume prompt %q", sent)
	}
	if r := readRecord(t, f.paths().Record); !r.Resume {
		t.Errorf("record %+v", r)
	}

	// A fresh run drops the old session, so a failure without one leaves nothing to resume.
	if o := f.mustRun(`{"stdout":"","exit_code":1}`, false); o.Failure == "" {
		t.Fatal("expected a failure")
	}
	if _, err := os.Stat(f.paths().Session); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stale session kept: %v", err)
	}
}

func TestResumeWithoutSession(t *testing.T) {
	f := newFixture(t, "")
	_, err := f.run(`{}`, true)
	if err == nil || !strings.Contains(err.Error(), "no saved session for review.md") {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(f.record); !errors.Is(err, os.ErrNotExist) {
		t.Error("the harness ran")
	}
	if _, err := os.Stat(f.out()); !errors.Is(err, os.ErrNotExist) {
		t.Error("--out was written")
	}
}

func TestFailures(t *testing.T) {
	var noisy strings.Builder
	for i := 1; i <= 20; i++ {
		noisy.WriteString("\x1b[31mline " + strconv.Itoa(i) + "\x1b[0m\n")
	}
	for _, tc := range []struct {
		name, script, failure string
	}{
		{"exit", `{"exit_code":3,"response":"no quota left","session_id":"s-x","stderr":` + jsonString(noisy.String()) + `}`, "exit status 3: no quota left"},
		{"status", `{"status":"ERROR","session_id":"s-x"}`, `status "ERROR"`},
		{"empty", `{"response":"  \n","session_id":"s-x"}`, "empty response"},
		{"unparseable", `{"stdout":"not json"}`, "unparseable output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "")
			write(t, f.out(), "old findings\n")
			o := f.mustRun(tc.script, false)
			// The JSON decoder's error follows "unparseable output".
			if o.Failure != tc.failure && (tc.name != "unparseable" || !strings.HasPrefix(o.Failure, tc.failure+": ")) {
				t.Fatalf("failure %q, want %q", o.Failure, tc.failure)
			}
			if got := read(t, f.out()); got != "old findings\n" {
				t.Errorf("--out changed to %q", got)
			}
			if strings.Contains(tc.script, "s-x") {
				if o.Session != "s-x" || read(t, f.paths().Session) != "s-x\n" {
					t.Errorf("session %q not saved", o.Session)
				}
			}
			if r := readRecord(t, f.paths().Record); r.Failure != o.Failure {
				t.Errorf("record %+v", r)
			}
			var b bytes.Buffer
			PrintFailure(&b, o)
			if !strings.HasPrefix(b.String(), "REVIEW FAILED: "+o.Failure+"\n") || !strings.Contains(b.String(), "log: "+f.paths().Log+"\n") {
				t.Errorf("report:\n%s", b.String())
			}
			if tc.name == "exit" {
				if len(o.LogTail) != 15 || o.LogTail[0] != "line 6" || o.LogTail[14] != "line 20" {
					t.Errorf("log tail %q", o.LogTail)
				}
				if strings.Contains(b.String(), "\x1b") || !strings.Contains(b.String(), "last 15 log lines:\n  line 6\n") {
					t.Errorf("report:\n%s", b.String())
				}
			}
		})
	}
}

func TestMissingSummary(t *testing.T) {
	f := newFixture(t, "")
	o := f.mustRun(`{"response":"Looks fine to me."}`, false)
	if o.Failure != "" || len(o.Warnings) != 1 || !strings.Contains(o.Warnings[0], "no \"## Summary\" line") || o.Summary != "" {
		t.Fatalf("outcome %+v", o)
	}
	if got := read(t, f.out()); got != "Looks fine to me.\n" {
		t.Errorf("findings %q", got)
	}
	var b bytes.Buffer
	PrintSuccess(&b, o)
	if !strings.HasSuffix(b.String(), "\nWARNING: the response has no \"## Summary\" line; saved the whole response\n") {
		t.Errorf("stdout %q", b.String())
	}
}

func TestTimeoutKillsChild(t *testing.T) {
	f := newFixture(t, "")
	f.set("roles.reviewer.timeout=1s")
	pidFile := filepath.Join(f.root, "child.pid")
	start := time.Now()
	o := f.mustRun(`{"delay":"60s","child_pid_file":"`+pidFile+`"}`, false)
	if o.Failure != "timed out after 1s" || time.Since(start) > 15*time.Second {
		t.Fatalf("failure %q after %s", o.Failure, time.Since(start))
	}
	if _, err := os.Stat(f.out()); !errors.Is(err, os.ErrNotExist) {
		t.Error("--out was written")
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	deadline := time.Now().Add(5 * time.Second)
	for alive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("child %d survived the timeout", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestCancel(t *testing.T) {
	f := newFixture(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(f.record); err == nil { // the agent runs, and has its prompt
				cancel()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	o, err := f.runCtx(ctx, `{"delay":"60s","session_id":"s-1"}`, false)
	if err != nil || o.Failure != "cancelled" || len(o.Warnings) != 0 {
		t.Fatalf("outcome %+v, err %v", o, err)
	}
	runs, warnings := Runs(f.taskDir, f.runEvents())
	if len(runs) != 1 || runs[0].State != StateInterrupted || runs[0].Reason != "cancelled" || len(warnings) != 0 {
		t.Errorf("runs %+v, warnings %q", runs, warnings)
	}
}

func TestFailureReason(t *testing.T) {
	ok := &headless.Result{Output: &headless.Output{Response: "Done.", StatusOK: true}}
	exited := &headless.Result{ExitCode: 3}
	unparseable := &headless.Result{ParseErr: errors.New("not JSON")}
	timedOut := &headless.Result{ExitCode: -1, TimedOut: true, Timeout: time.Minute}
	cancelled := &headless.Result{ExitCode: -1, Cancelled: true}
	for _, tc := range []struct {
		name       string
		res        *headless.Result
		runErr     error
		want, over string // over is with the context over
	}{
		{"success", ok, nil, "", ""},
		{"harness exit", exited, nil, "exit status 3", "cancelled"},
		{"unparseable output", unparseable, nil, "unparseable output: not JSON", "cancelled"},
		{"start error", nil, errors.New("no such file"), "no such file", "cancelled"},
		{"timeout", timedOut, nil, "timed out after 1m0s", "timed out after 1m0s"},
		{"cancelled", cancelled, nil, "cancelled", "cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := failureReason(nil, tc.res, tc.runErr); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if got := failureReason(context.Canceled, tc.res, tc.runErr); got != tc.over {
				t.Errorf("with the context over: got %q, want %q", got, tc.over)
			}
		})
	}
}

// alive reports whether pid runs. A zombie doesn't, which procx can tell on macOS too.
func alive(pid int) bool {
	_, err := procx.Get(pid)
	return !errors.Is(err, procx.ErrGone)
}

func TestTamperWarning(t *testing.T) {
	f := newFixture(t, "")
	// An unrecorded linked worktree counts too.
	extra := filepath.Join(f.taskDir, "extra")
	testutil.Git(t, f.app, "worktree", "add", "-b", "extra", extra)

	o := f.mustRun(`{}`, false)
	if o.Failure != "" || len(o.Warnings) != 0 {
		t.Fatalf("untouched run: %+v", o)
	}
	o = f.mustRun(`{"touch":["`+filepath.Join(f.taskDir, "app", "new.txt")+`","`+filepath.Join(extra, "README.md")+`"]}`, false)
	if o.Failure != "" || len(o.Warnings) != 1 || o.Warnings[0] != "HEAD or status changed during the run in: app, extra" {
		t.Fatalf("outcome %+v", o)
	}
	var b bytes.Buffer
	PrintSuccess(&b, o)
	if !strings.Contains(b.String(), "\nWARNING: HEAD or status changed during the run in: app, extra\n") {
		t.Errorf("stdout %q", b.String())
	}
	// Already-dirty worktrees only warn when their status changes again.
	if o := f.mustRun(`{}`, false); len(o.Warnings) != 0 {
		t.Errorf("warnings %q", o.Warnings)
	}
}

func TestArgSizeRefusal(t *testing.T) {
	f := newFixture(t, `[harnesses.small]
kind = "headless"
[harnesses.small.headless]
argv = ["{mh}", "internal", "fake-agent", "{prompt}"]
prompt_via = "arg"
max_arg_bytes = 100
[harnesses.small.headless.output]
format = "text"
`)
	f.set("roles.reviewer.harness=small")
	o := f.mustRun(`{}`, false)
	if !strings.Contains(o.Failure, "max_arg_bytes") {
		t.Fatalf("failure %q", o.Failure)
	}
	if _, err := os.Stat(f.record); !errors.Is(err, os.ErrNotExist) {
		t.Error("the harness ran")
	}
	if p := read(t, f.paths().Prompt); !strings.Contains(p, "## Brief") {
		t.Errorf("saved prompt %q", p)
	}
	var b bytes.Buffer
	PrintFailure(&b, o)
	if !strings.HasPrefix(b.String(), "REVIEW FAILED: the prompt is ") || !strings.Contains(b.String(), "(the log is empty)") {
		t.Errorf("report:\n%s", b.String())
	}

	write(t, f.paths().Session, "s-1\n")
	if _, err := f.run(`{}`, true); err == nil || !strings.Contains(err.Error(), `harness "small" never passes {session}`) {
		t.Errorf("resume without {session}: %v", err)
	}
}

func TestStartFailureKeepsSession(t *testing.T) {
	f := newFixture(t, "")
	f.mustRun(`{"session_id":"s-1"}`, false)
	f.set(`harnesses.fake.headless.argv=["/nonexistent/harness"]`)
	if o := f.mustRun(`{}`, false); !strings.Contains(o.Failure, "starting /nonexistent/harness") {
		t.Fatalf("failure %q", o.Failure)
	}
	if s := read(t, f.paths().Session); s != "s-1\n" {
		t.Errorf("session %q after a start failure", s)
	}
}

func TestOutModifiedWarning(t *testing.T) {
	f := newFixture(t, "")
	write(t, f.out(), "old findings\n")
	o := f.mustRun(`{"touch":["`+f.out()+`"],"exit_code":2,"response":""}`, false)
	if o.Failure != "exit status 2" || len(o.Warnings) != 1 || o.Warnings[0] != f.out()+" was modified during the run" {
		t.Fatalf("outcome %+v", o)
	}
	var b bytes.Buffer
	PrintFailure(&b, o)
	if !strings.Contains(b.String(), "\nWARNING: "+f.out()+" was modified during the run\n") {
		t.Errorf("report:\n%s", b.String())
	}
	o = f.mustRun(`{"touch":["`+f.out()+`"]}`, false)
	if o.Failure != "" || len(o.Warnings) != 1 || !strings.HasSuffix(o.Warnings[0], "was modified during the run") {
		t.Errorf("success outcome %+v", o)
	}
}

func TestSnapshotWorktreesComeAndGo(t *testing.T) {
	f := newFixture(t, "")
	ctx := context.Background()
	before := snapshot(ctx, f.taskDir)
	added := filepath.Join(f.taskDir, "app-new")
	testutil.Git(t, f.app, "worktree", "add", "-b", "new", added)
	after := snapshot(ctx, f.taskDir)
	if got := before.changed(after); strings.Join(got, ",") != "app-new" {
		t.Errorf("added worktree: changed %q", got)
	}
	testutil.Git(t, f.app, "worktree", "remove", added)
	if got := after.changed(snapshot(ctx, f.taskDir)); strings.Join(got, ",") != "app-new" {
		t.Errorf("removed worktree: changed %q", got)
	}
	// A recorded worktree that goes away shows up too.
	testutil.Git(t, f.app, "worktree", "remove", filepath.Join(f.taskDir, "app"))
	if got := before.changed(snapshot(ctx, f.taskDir)); strings.Join(got, ",") != "app" {
		t.Errorf("removed recorded worktree: changed %q", got)
	}
}

func TestValidation(t *testing.T) {
	f := newFixture(t, "")
	unmanaged := filepath.Join(f.root, "loose")
	write(t, filepath.Join(unmanaged, "notes", "b.md"), "x")
	write(t, task.FilePath(filepath.Join(filepath.Dir(f.taskDir), "t2")), "schema = 1\nname = \"t2\"\n")
	for _, tc := range []struct {
		name, role, brief, out, want string
	}{
		{"out outside notes", "reviewer", "notes/brief.md", "review.md", "must be in the notes/ folder"},
		{"out in unmanaged folder", "reviewer", "notes/brief.md", filepath.Join(unmanaged, "notes", "r.md"), "must be in the notes/ folder"},
		{"notes missing", "reviewer", "notes/brief.md", "../t2/notes/r.md", "notes is not a folder"},
		{"out is a folder", "reviewer", "notes/brief.md", "notes", "must be in the notes/ folder"},
		{"missing brief", "reviewer", "notes/nope.md", "notes/r.md", "--brief notes/nope.md: no such file"},
		{"brief is a folder", "reviewer", "notes", "notes/r.md", "no such file"},
		{"interactive role", "coordinator", "notes/brief.md", "notes/r.md", "runs interactively"},
		{"subagent role", "builder", "notes/brief.md", "notes/r.md", "the builder runs as a subagent (the coordinator's harness), so the coordinator starts it, not mh agent run; roles.builder.run_as = \"process\" makes it a separate process"},
		{"prompt-only role", "task-summary", "notes/brief.md", "notes/r.md", "runs in the session that asks for it"},
		{"find-task-repos role", "find-task-repos", "notes/brief.md", "notes/r.md", "runs in the session that asks for it"},
		{"cleanup-branches role", "cleanup-branches", "notes/brief.md", "notes/r.md", "runs in the session that asks for it"},
	} {
		_, err := Run(context.Background(), f.l, Request{Role: tc.role, Brief: tc.brief, Out: tc.out, Cwd: f.taskDir})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want %q", tc.name, err, tc.want)
		}
	}
	if _, err := os.Stat(filepath.Join(f.taskDir, task.MetaDir, "runs")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused run wrote state")
	}

	write(t, filepath.Join(f.taskDir, "notes", "dir", "x"), "")
	_, err := Run(context.Background(), f.l, Request{Role: "reviewer", Brief: "notes/brief.md", Out: "notes/dir", Cwd: f.taskDir})
	if err == nil || !strings.Contains(err.Error(), "isn't a regular file") {
		t.Errorf("--out folder: %v", err)
	}
}

// The task's reviewer beats the config's.
func TestTaskRoles(t *testing.T) {
	f := newFixture(t, `[harnesses.second.headless]
argv = ["{mh}", "internal", "fake-agent"]
prompt_via = "stdin"
[harnesses.second.headless.output]
format = "text"
`)
	setRole := func(key, value string) {
		t.Helper()
		if err := task.Update(f.taskDir, func(tf *task.File) error {
			tf.Roles.Set("reviewer", key, value)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	setRole("harness", "second")
	setRole("model", "m1")
	setRole("effort", "low")
	if o := f.mustRun(`{}`, false); o.Failure != "" {
		t.Fatalf("outcome %+v", o)
	}
	if r := readRecord(t, f.paths().Record); r.Harness != "second" || r.Model != "m1" || r.Effort != "low" {
		t.Errorf("record %+v", r)
	}

	setRole("harness", "gone")
	for _, resume := range []bool{false, true} {
		if _, err := f.run(`{}`, resume); err == nil || !strings.Contains(err.Error(), task.FilePath(f.taskDir)) ||
			!strings.Contains(err.Error(), `no harness named "gone"`) {
			t.Errorf("resume %v, roles that don't fit the config: %v", resume, err)
		}
	}
	write(t, task.FilePath(f.taskDir), "schema = 2\n")
	if _, err := f.run(`{}`, true); err == nil || !strings.Contains(err.Error(), task.FilePath(f.taskDir)) {
		t.Errorf("broken task.toml: %v", err)
	}
}

func TestRoleHarnessNeedsHeadlessTable(t *testing.T) {
	hl := &config.Headless{Argv: []string{"claude", "-p", "{prompt}"}}
	h := &config.Harness{Headless: hl}
	l := &config.Loaded{Config: &config.Config{Harnesses: map[string]*config.Harness{config.HarnessClaudeCode: h}}}
	l.Config.Roles.Reviewer.Harness = config.HarnessClaudeCode
	if name, got, err := roleHarness(l, "reviewer"); err != nil || name != config.HarnessClaudeCode || got != hl {
		t.Errorf("with a headless table: %q, %v, %v", name, got, err)
	}
	h.Headless = nil
	if _, _, err := roleHarness(l, "reviewer"); err == nil || !strings.Contains(err.Error(), `harness "claude-code" isn't headless`) {
		t.Errorf("without a headless table: %v", err)
	}
}

func TestFindingsAndSummary(t *testing.T) {
	for _, tc := range []struct{ in, findings, summary string }{
		{"## Summary\n- a\n## Findings\nx", "## Summary\n- a\n## Findings\nx\n", "## Summary\n- a\n"},
		{"intro\n## Summary\r\n- a\r\n\n### sub\n- b\n\n## Next\n", "## Summary\r\n- a\r\n\n### sub\n- b\n\n## Next\n", "## Summary\r\n- a\r\n\n### sub\n- b\n"},
		{"## Summaryx\nbody", "## Summaryx\nbody\n", ""},
		{"## Summary", "## Summary\n", "## Summary\n"},
	} {
		got, _ := Findings(tc.in)
		if got != tc.findings {
			t.Errorf("Findings(%q) = %q, want %q", tc.in, got, tc.findings)
		}
		if s := Summary(got); s != tc.summary {
			t.Errorf("Summary(%q) = %q, want %q", got, s, tc.summary)
		}
	}
}

// TestAgyReview runs the built-in agy adapter with a stub agy.
func TestAgyReview(t *testing.T) {
	f := newFixture(t, "")
	log := testutil.StubAgent(t, "agy")
	testutil.SetSSHVars(t)
	result := filepath.Join(f.root, "result.json")
	write(t, result, `{"response":"## Summary\n- Findings: none","conversation_id":"c-1","status":"SUCCESS"}`)
	t.Setenv("STUB_RESULT", result)
	const readOnly = ` [--settings] [{"permissions":{"deny":["write_file(*)"]}}]`
	for _, c := range []struct {
		set     string
		resume  bool
		args    string // between the effort and the prompt
		sshVars bool
	}{
		{"", false, " [--mode] [auto]" + readOnly, false},
		{"", true, " [--mode] [auto]" + readOnly + " [--conversation] [c-1]", false},
		{";roles.reviewer.permissions=full", false, " [--dangerously-skip-permissions]" + readOnly, false},
		{";harnesses.agy.unset_env=[]", false, " [--mode] [auto]" + readOnly, true},
	} {
		f.set("roles.reviewer.harness=agy" + c.set)
		write(t, log, "")
		o := f.mustRun("{}", c.resume)
		if o.Failure != "" || o.Session != "c-1" {
			t.Fatalf("%q: outcome %+v", c.set, o)
		}
		want := "ARGS [--output-format] [json] [--effort] [high]" + c.args + " [-p] [" + read(t, f.paths().Prompt) + "]\nPWD "
		if got := read(t, log); !strings.HasPrefix(got, want) {
			t.Errorf("%q, resume %v: argv\n got %s\nwant %s", c.set, c.resume, got, want)
		}
		env := read(t, log+".env")
		testutil.CheckSSHVars(t, "agy"+c.set, env, c.sshVars)
		if !strings.Contains(env, "MH_ROLE=reviewer\n") {
			t.Errorf("%q: MH_ROLE isn't the run's role", c.set)
		}
	}
}

func TestPermissions(t *testing.T) {
	f := newFixture(t, "")
	args := filepath.Join(f.root, "args.txt")
	t.Setenv(fakeagent.EnvArgs, args)
	for _, tc := range []struct{ set, want string }{
		{"", "--permissions auto --read-only\n"},
		{"roles.reviewer.permissions=full", "--permissions full --read-only\n"},
		{`harnesses.fake.headless.argv=["{mh}", "internal", "fake-agent", "@resume"]`, "\n"},
	} {
		f.set(tc.set)
		if o := f.mustRun(`{}`, false); o.Failure != "" {
			t.Fatalf("%q: %+v", tc.set, o)
		}
		if got := read(t, args); got != tc.want {
			t.Errorf("%q: arguments %q, want %q", tc.set, got, tc.want)
		}
	}
	f.set("roles.reviewer.permissions=full")
	f.mustRun(`{}`, true)
	if got, want := read(t, args), "--session fake-session --permissions full --read-only\n"; got != want {
		t.Errorf("resumed: arguments %q, want %q", got, want)
	}

	// The task's value beats the config files'.
	f.set("")
	if err := task.Update(f.taskDir, func(tf *task.File) error {
		tf.Roles.Set("reviewer", "permissions", "full")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.mustRun(`{}`, false)
	if got, want := read(t, args), "--permissions full --read-only\n"; got != want {
		t.Errorf("the task's: arguments %q, want %q", got, want)
	}
}
