package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestAgentRun runs the reviewer on the fake adapter, with the real binary as {mh}.
func TestAgentRun(t *testing.T) {
	e := testutil.Env(t)
	testutil.SetProfile(t, e, "reviewer.harness=fake")
	tasks := filepath.Join(e.Root, "tasks")
	app := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\n")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	taskDir := filepath.Join(tasks, "t1")
	writeFile(t, filepath.Join(taskDir, "notes", "b.md"), "Review it.\n")

	script := filepath.Join(e.Root, "script.json")
	writeFile(t, script, `{"touch":["`+filepath.Join(taskDir, "app", "x.txt")+`"]}`)
	r := mh(t, taskDir, []string{"MH_FAKE_SCRIPT=" + script}, "agent", "run", "reviewer", "--brief", "notes/b.md", "--out", "notes/r.md")
	if r.code != 0 || !strings.HasPrefix(r.stdout, "findings: "+filepath.Join(taskDir, "notes", "r.md")+"\nsession: fake-session\n"+
		"WARNING: HEAD or status changed during the run in: app\n\n## Summary\n") {
		t.Fatalf("agent run: %+v", r)
	}
	r = mh(t, taskDir, nil, "agent", "run", "reviewer", "--brief", "notes/b.md", "--out", "notes/r.md", "--resume")
	if r.code != 0 || !strings.Contains(r.stdout, "session: fake-session\n") {
		t.Errorf("resume: %+v", r)
	}
}

// TestAgentRunRoles runs a builder and an explorer on the fake adapter, and
// checks what a builder can't do.
func TestAgentRunRoles(t *testing.T) {
	e := testutil.Env(t)
	testutil.SetProfile(t, e, "reviewer.harness=fake", "builder.harness=fake", "explorer.harness=fake")
	tasks := filepath.Join(e.Root, "tasks")
	origin := testutil.Origin(t)
	app := testutil.Clone(t, origin)
	scratch := filepath.Join(e.Root, "scratch.git")
	testutil.Git(t, e.Root, "init", "--quiet", "--bare", scratch)
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\nfinal_review = true\n"+
		"[harnesses.second.headless]\nargv = [\"{mh}\", \"internal\", \"fake-agent\", \"@resume\", \"@access\"]\naccess.full = []\ngroups.resume = [\"--session\", \"{session}\"]\n"+
		"prompt_via = \"stdin\"\noutput = {format = \"json\", response = [\"response\"], session = \"conversation_id\"}\n")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	taskDir := filepath.Join(tasks, "t1")
	writeFile(t, filepath.Join(taskDir, "notes", "b.md"), "Do it.\n")
	script := filepath.Join(e.Root, "script.json")
	agent := func(commands []string, args ...string) result {
		t.Helper()
		b, err := json.Marshal(map[string]any{"response": "Done.\n", "commands": commands})
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, script, string(b))
		return mh(t, taskDir, []string{"MH_FAKE_SCRIPT=" + script}, append([]string{"agent", "run", "--brief", "notes/b.md"}, args...)...)
	}
	builder := []string{"builder", "--out", "notes/step-1-report.md", "--worktree", "app", "--step", "1"}

	// While the first builder runs, there's no place for a second one in its worktree.
	second := mhBin + " agent run builder --brief notes/b.md --out notes/step-2-report.md --worktree app"
	commit := "cd app && echo x > new.txt && git add new.txt && git commit -q -m 'Add new.txt'"
	push := "cd app && git push origin HEAD:refs/heads/x"
	pushURL := "cd app && git push " + origin + " HEAD:refs/heads/x"
	pushScratch := "cd app && git push " + scratch + " HEAD:refs/heads/x"
	land := mhBin + " task land --repo app --approved $(git -C app rev-parse HEAD)"
	r := agent([]string{commit, second, push, pushURL, pushScratch, land}, builder...)
	head := testutil.Git(t, filepath.Join(taskDir, "app"), "rev-parse", "HEAD")
	report := filepath.Join(taskDir, "notes", "step-1-report.md")
	want := "report: " + report + "\nsession: fake-session\ncommits: 1 in app\n  " + head[:7] + " Add new.txt\n\nDone.\n\n" +
		commit + ": ok\n" + second + ": exit status 1\n" + push + ": exit status 128\n" + pushURL + ": exit status 128\n" +
		pushScratch + ": ok\n" + land + ": exit status 1\n"
	if r.code != 0 || r.stdout != want {
		t.Fatalf("exit %d, stderr %q, stdout:\n%s\nwant:\n%s", r.code, r.stderr, r.stdout, want)
	}
	b, err := os.ReadFile(filepath.Join(taskDir, ".mh", "runs", "step-1-report.md.log"))
	if err != nil {
		t.Fatal(err)
	}
	for s, n := range map[string]int{
		"mh: another builder is running in worktree app; ":              1,
		"fatal: '/mh blocks pushes to this repo; only the coordinator ": 2,
		"mh: mh task land is refused for the builder ":                  1,
	} {
		if strings.Count(string(b), s) != n {
			t.Errorf("want %q %d times in the log:\n%s", s, n, b)
		}
	}
	if refs := testutil.Git(t, origin, "for-each-ref", "--format=%(refname)"); refs != "refs/heads/main" {
		t.Errorf("origin has %q", refs)
	}
	if got := testutil.Git(t, scratch, "rev-parse", "refs/heads/x"); got != head {
		t.Errorf("the scratch repo has %s, want %s", got, head)
	}

	r = agent(nil, "explorer", "--out", "notes/x-report.md")
	if want := "report: " + filepath.Join(taskDir, "notes", "x-report.md") + "\nsession: fake-session\n\nDone.\n"; r.code != 0 || r.stdout != want {
		t.Errorf("explorer: %+v", r)
	}
	resume := append(builder, "--resume")
	if r := agent(nil, resume...); r.code != 0 || !strings.Contains(r.stdout, "\ncommits: 0 in app\n") {
		t.Errorf("resume: %+v", r)
	}
	if r := agent(nil, append(resume, "--set", "roles.builder.harness=second")...); r.code != 1 ||
		!strings.HasPrefix(r.stderr, "mh: --resume: the last run for step-1-report.md was in fake, and this one is in second; ") {
		t.Errorf("resume in another harness: %+v", r)
	}

	// The builder's later report has a final review's name, but isn't one.
	if r := agent(nil, "reviewer", "--out", "notes/final-review.md"); r.code != 0 {
		t.Fatalf("reviewer: %+v", r)
	}
	if r := agent(nil, "builder", "--out", "notes/final-review-fixes-report.md", "--worktree", "app"); r.code != 0 {
		t.Fatalf("builder: %+v", r)
	}
	if s := mustMH(t, taskDir, "task", "preview").stdout; !strings.Contains(s, "  final review:  notes/final-review.md, finished, ") || !strings.Contains(s, " covered "+head[:12]+", the same change as HEAD\n") {
		t.Errorf("task preview:\n%s", s)
	}
	var status struct{ Runs []struct{ Out, Role string } }
	if err := json.Unmarshal([]byte(mustMH(t, taskDir, "task", "status", "--json").stdout), &status); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range status.Runs {
		got[r.Out] = r.Role
	}
	if want := map[string]string{"notes/step-1-report.md": "builder", "notes/x-report.md": "explorer", "notes/final-review.md": "reviewer",
		"notes/final-review-fixes-report.md": "builder"}; !reflect.DeepEqual(got, want) {
		t.Errorf("runs %v, want %v", got, want)
	}
}

// TestAgentRunService runs reviews that need a service, with the real binary as
// the one that becomes the service.
func TestAgentRunService(t *testing.T) {
	e := testutil.Env(t)
	testutil.SetProfile(t, e, "reviewer.harness=fake")
	tasks := filepath.Join(e.Root, "tasks")
	app := testutil.Clone(t, testutil.Origin(t))
	pidFile, up := filepath.Join(e.Root, "service.pid"), filepath.Join(e.Root, "up")
	config := func(ready string) {
		writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\n"+
			"[runner]\nkind = \"terminal\"\n[harnesses.fake]\nneeds = [\"stub\"]\n"+
			"[services.stub]\ncheck = \"test -e "+up+"\"\nstart = \"echo $$ > "+pidFile+"; "+ready+"exec sleep 100\"\n")
	}
	config("")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	taskDir := filepath.Join(tasks, "t1")
	writeFile(t, filepath.Join(taskDir, "notes", "b.md"), "Review it.\n")
	review := []string{"agent", "run", "reviewer", "--brief", "notes/b.md", "--out", "notes/r.md"}

	// The service never gets ready, and a signal ends the wait.
	var stderr bytes.Buffer
	cmd := exec.Command(mhBin, review...)
	cmd.Dir, cmd.Stderr = taskDir, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-done })
	service := waitPID(t, pidFile)
	if s := mustMH(t, taskDir, "task", "status").stdout; !strings.Contains(s, "  notes/r.md  waiting for stub, started <1m ago\n") {
		t.Errorf("task status:\n%s", s)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("mh didn't exit after SIGTERM")
	}
	if s := stderr.String(); cmd.ProcessState.ExitCode() != 1 || !strings.HasPrefix(s, "mh: starting stub; its output is in ") ||
		!strings.HasSuffix(s, "\nREVIEW FAILED: cancelled\n") {
		t.Errorf("exit %d, stderr %q", cmd.ProcessState.ExitCode(), s)
	}
	if s := mustMH(t, taskDir, "task", "status").stdout; !strings.Contains(s, "  notes/r.md  interrupted, <1m ago: cancelled\n") {
		t.Errorf("task status:\n%s", s)
	}
	_ = syscall.Kill(service, syscall.SIGKILL)
	waitGone(t, service) // or the next run takes it for a service that's still loading
	if err := os.Remove(pidFile); err != nil {
		t.Fatal(err)
	}

	// The service is down beforehand and gets ready.
	config("sleep 0.2; touch " + up + "; ")
	r := mh(t, taskDir, nil, review...)
	waitPID(t, pidFile)
	if r.code != 0 || !strings.HasPrefix(r.stdout, "findings: "+filepath.Join(taskDir, "notes", "r.md")+"\nsession: fake-session\n") ||
		!strings.Contains(r.stderr, "\nmh: stub is up after ") {
		t.Errorf("agent run: %+v", r)
	}
	if got := eventTypes(readEvents(t, taskDir)); !slices.Equal(got, []string{"task.created", "worktree.added",
		"run.waiting", "run.failed", "run.waiting", "run.started", "run.finished"}) {
		t.Errorf("events %v", got)
	}
}

// TestAgentRunClosedPipes checks that a run goes on when nothing reads its output any
// more, as after its coordinator was killed, and that its harness still starts with
// SIGPIPE's default. The harness is a shell, since a Go program resets it for its commands.
func TestAgentRunClosedPipes(t *testing.T) {
	e := testutil.Env(t)
	testutil.SetProfile(t, e, "explorer.harness=shell")
	tasks := filepath.Join(e.Root, "tasks")
	app := testutil.Clone(t, testutil.Origin(t))
	up := filepath.Join(e.Root, "up")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\n"+
		"[runner]\nkind = \"terminal\"\n"+
		"[services.stub]\ncheck = \"test -e "+up+"\"\nstart = \"touch "+up+"; exec sleep 30\"\n"+
		"[harnesses.shell]\nneeds = [\"stub\"]\n[harnesses.shell.headless]\nprompt_via = \"stdin\"\noutput.format = \"text\"\n"+
		`argv = ["sh", "-c", "cat > /dev/null; sh -c 'kill -s PIPE $$; true' && echo ignored || echo default"]`+"\n")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	taskDir := filepath.Join(tasks, "t1")
	writeFile(t, filepath.Join(taskDir, "notes", "b.md"), "Look.\n")

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(mhBin, "agent", "run", "explorer", "--brief", "notes/b.md", "--out", "notes/r.md")
	cmd.Dir, cmd.Stdout, cmd.Stderr = taskDir, w, w
	err = errors.Join(r.Close(), cmd.Start(), w.Close())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mh(t, taskDir, nil, "service", "stop", "stub") })
	_ = cmd.Wait() // its last output can't be written either
	if got := eventTypes(readEvents(t, taskDir)); !slices.Equal(got, []string{"task.created", "worktree.added", "run.waiting", "run.started", "run.finished"}) {
		t.Errorf("%v, events %v", cmd.ProcessState, got)
	}
	if b, err := os.ReadFile(filepath.Join(taskDir, "notes", "r.md")); err != nil || strings.TrimSpace(string(b)) != "default" {
		t.Errorf("SIGPIPE in the harness: %q, %v", b, err)
	}
}

// TestTaskProfile creates a task with a profile and reviews it with the profile's reviewer.
func TestTaskProfile(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	app := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\n"+
		"[profiles.p.roles.reviewer]\nharness = \"fake\"\n")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run", "--profile", "p", "--role", "reviewer.model=m1")
	taskDir := filepath.Join(tasks, "t1")
	writeFile(t, filepath.Join(taskDir, "notes", "b.md"), "Review it.\n")
	mustMH(t, taskDir, "agent", "run", "reviewer", "--brief", "notes/b.md", "--out", "notes/r.md")
	evs := readEvents(t, taskDir)
	if got := eventTypes(evs); !slices.Equal(got, []string{"task.created", "worktree.added", "run.started", "run.finished"}) {
		t.Fatalf("events %v", got)
	}
	if data := string(evs[2].Data); !strings.Contains(data, `"harness":"fake"`) || !strings.Contains(data, `"model":"m1"`) {
		t.Errorf("run.started %s", data)
	}

	var in struct {
		Profile string
		Roles   map[string]map[string]string
	}
	out := mustMH(t, taskDir, "task", "show", "--json").stdout
	if err := json.Unmarshal([]byte(out), &in); err != nil {
		t.Fatal(err)
	}
	want := map[string]map[string]string{"coordinator": {"harness": "claude-code"}, "reviewer": {"harness": "fake", "model": "m1"}}
	if in.Profile != "p" || !reflect.DeepEqual(in.Roles, want) {
		t.Errorf("show --json: %s", out)
	}
}

// TestAgentRunSIGTERM checks that a signal to mh stops the harness's whole process group.
func TestAgentRunSIGTERM(t *testing.T) {
	e := testutil.Env(t)
	testutil.SetProfile(t, e, "reviewer.harness=fake")
	tasks := filepath.Join(e.Root, "tasks")
	app := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\n")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app", "--no-run")
	taskDir := filepath.Join(tasks, "t1")
	writeFile(t, filepath.Join(taskDir, "notes", "b.md"), "Review it.\n")
	out := filepath.Join(taskDir, "notes", "r.md")
	writeFile(t, out, "old findings\n")
	pidFile := filepath.Join(e.Root, "child.pid")
	script := filepath.Join(e.Root, "script.json")
	writeFile(t, script, `{"delay":"60s","child_pid_file":"`+pidFile+`"}`)

	var stdout, stderr bytes.Buffer
	cmd := exec.Command(mhBin, "agent", "run", "reviewer", "--brief", "notes/b.md", "--out", "notes/r.md")
	cmd.Dir, cmd.Stdout, cmd.Stderr = taskDir, &stdout, &stderr
	cmd.Env = append(os.Environ(), "MH_FAKE_SCRIPT="+script)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var waitErr error
	done := make(chan struct{})
	go func() { waitErr = cmd.Wait(); close(done) }()
	// SIGTERM first, so mh stops the fake agent's process group too.
	t.Cleanup(func() {
		select {
		case <-done:
			return
		default:
		}
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	})
	pid := waitPID(t, pidFile)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("mh didn't exit after SIGTERM")
	}
	err := waitErr
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 || !strings.HasPrefix(stderr.String(), "REVIEW FAILED: cancelled\n") {
		t.Fatalf("exit %v, stdout %q, stderr %q", err, stdout.String(), stderr.String())
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != "old findings\n" {
		t.Errorf("--out is %q, %v", b, err)
	}
	// The run's own PID is in run.started, and a cancelled run still logs run.failed, which reads as interrupted.
	evs := readEvents(t, taskDir)
	if got := eventTypes(evs); !slices.Equal(got, []string{"task.created", "worktree.added", "run.started", "run.failed"}) {
		t.Fatalf("events %v", got)
	}
	if want := `"pid":` + strconv.Itoa(cmd.Process.Pid) + `}`; !strings.HasSuffix(string(evs[2].Data), want) ||
		!strings.Contains(string(evs[3].Data), `"reason":"cancelled"`) {
		t.Errorf("events %+v", evs[2:])
	}
	if s := mustMH(t, taskDir, "task", "status").stdout; !strings.Contains(s, "  notes/r.md  interrupted, <1m ago: cancelled\n") {
		t.Errorf("task status:\n%s", s)
	}
	if s := mustMH(t, e.Root, "task", "list").stdout; !strings.Contains(s, "  stopped: never started, notes/r.md interrupted\n") {
		t.Errorf("task list:\n%s", s)
	}
	waitGone(t, pid)
}

// waitPID waits for the fake agent to write its child's PID, and kills the child at cleanup.
func waitPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if b, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the fake agent never started its child")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitGone waits for a process that was told to end.
func waitGone(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); alive(pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d is still running", pid)
		}
	}
}

// alive reports whether pid exists and isn't a zombie, which a container
// whose PID 1 doesn't reap orphans may leave behind.
func alive(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return false
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	fields := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
	return len(fields) == 0 || fields[0] != "Z"
}
