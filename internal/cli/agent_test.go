package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// Every run sets the harnesses to the fake adapter; nothing here may reach a real harness.
func agentRun(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	return run(t, append([]string{"agent", "run", "--set", "roles.reviewer.harness=fake", "--set", "roles.builder.harness=fake"}, args...)...)
}

func TestAgentRun(t *testing.T) {
	e, tasks := taskSetup(t)
	cfg, err := os.ReadFile(e.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, e.ConfigFile, string(cfg)+"[roles.reviewer]\nharness = \"fake\"\n")
	t.Setenv("MH_TEST_AS_MH", "1")
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("new: %s", errOut)
	}
	t.Chdir(filepath.Join(tasks, "t1"))
	writeTestFile(t, filepath.Join(tasks, "t1", "notes", "b.md"), "Review it.\n")

	files := []string{"--brief", "notes/b.md", "--out", "notes/r.md"}
	for _, args := range [][]string{
		{"reviewer", "--out", "notes/r.md"},
		{"reviewer", "--brief", "notes/b.md"},
		append(files, "nobody"),
		files,
		append(files, "builder"),
		append(files, "builder", "--worktree", ""),
		append(files, "builder", "--worktree", "app", "--step", "0"),
		append(files, "builder", "--worktree", "app", "--step", "-1"),
		append(files, "builder", "--worktree", "app", "--step", "x"),
		append(files, "explorer", "--worktree", "app"),
		append(files, "reviewer", "--worktree", ""),
		append(files, "reviewer", "--step", "1"),
	} {
		if code, _, errOut := agentRun(t, args...); code != ExitUsage {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut)
		}
	}
	if code, _, _ := run(t, "agent", "nope"); code != ExitUsage {
		t.Errorf("unknown subcommand: exit %d", code)
	}
	if code, _, errOut := agentRun(t, "coordinator", "--brief", "notes/b.md", "--out", "notes/r.md"); code != ExitUsage || !strings.Contains(errOut, "runs interactively") {
		t.Errorf("coordinator: exit %d, stderr %q", code, errOut)
	}
	for _, role := range []string{"task-summary", "find-task-repos"} {
		if code, _, errOut := agentRun(t, role, "--brief", "notes/b.md", "--out", "notes/r.md"); code != ExitUsage || !strings.Contains(errOut, "runs in the session that asks for it") {
			t.Errorf("%s: exit %d, stderr %q", role, code, errOut)
		}
	}
	if code, _, errOut := agentRun(t, "reviewer", "--brief", "notes/b.md", "--out", "r.md"); code != ExitFailure || !strings.Contains(errOut, "must be in the notes/ folder") {
		t.Errorf("out outside notes: exit %d, stderr %q", code, errOut)
	}

	want := "mh: the explorer runs as a subagent (the coordinator's harness), so the coordinator starts it, not mh agent run; roles.explorer.run_as = \"process\" makes it a separate process\n"
	if code, _, errOut := agentRun(t, append(files, "explorer")...); code != ExitFailure || errOut != want {
		t.Errorf("a subagent: exit %d, stderr %q", code, errOut)
	}
	if code, _, errOut := agentRun(t, append(files, "builder", "--worktree", "notes")...); code != ExitFailure || !strings.Contains(errOut, "isn't one of the task's worktrees: app") {
		t.Errorf("another folder: exit %d, stderr %q", code, errOut)
	}

	code, out, errOut := agentRun(t, "reviewer", "--brief", "notes/b.md", "--out", "notes/r.md")
	r := filepath.Join(tasks, "t1", "notes", "r.md")
	if code != ExitOK || !strings.HasPrefix(out, "findings: "+r+"\nsession: fake-session\n\n## Summary\n- Findings: 0 high") || strings.Contains(out, "## Findings") {
		t.Fatalf("run: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if b, err := os.ReadFile(r); err != nil || !strings.Contains(string(b), "## Findings") {
		t.Errorf("findings %q, %v", b, err)
	}

	script := filepath.Join(e.Root, "script.json")
	writeTestFile(t, script, `{"exit_code":4,"response":"no quota left","stderr":"boom\n"}`)
	t.Setenv("MH_FAKE_SCRIPT", script)
	code, out, errOut = agentRun(t, "reviewer", "--brief", "notes/b.md", "--out", "notes/r.md", "--resume")
	if code != ExitFailure || out != "" || !strings.HasPrefix(errOut, "REVIEW FAILED: exit status 4: no quota left\n") || !strings.Contains(errOut, "  boom\n") {
		t.Errorf("failed run: exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	b := filepath.Join(tasks, "t1", "notes", "b-report.md")
	if code, _, errOut := agentRun(t, "builder", "--brief", "notes/b.md", "--out", b, "--worktree", "app", "--step", "3"); code != ExitFailure ||
		!strings.HasPrefix(errOut, "RUN FAILED (builder): exit status 4: no quota left\n") {
		t.Errorf("failed builder: exit %d, stderr %q", code, errOut)
	}

	testutil.StubAgent(t, "agy")
	quota := filepath.Join(e.Root, "quota.json")
	writeTestFile(t, quota, `{"status":"ERROR","response":"","error":"Individual quota reached."}`)
	t.Setenv("STUB_RESULT", quota)
	t.Setenv("STUB_EXIT", "3")
	code, out, errOut = agentRun(t, "reviewer", "--set", "roles.reviewer.harness=agy", "--brief", "notes/b.md", "--out", "notes/limit.md")
	if want := "REVIEW FAILED: exit status 3: Individual quota reached.\nlimit: out of agy usage, reset time unknown\nlog: "; code != ExitFailure || out != "" || !strings.HasPrefix(errOut, want) {
		t.Errorf("out of usage: exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	writeTestFile(t, script, `{"response":"Done."}`)
	code, out, errOut = agentRun(t, "builder", "--brief", "notes/b.md", "--out", b, "--worktree", "app", "--step", "3")
	if want := "report: " + b + "\nsession: fake-session\ncommits: 0 in app\n\nDone.\n"; code != ExitOK || out != want {
		t.Errorf("builder: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestAgentRunHeartbeat(t *testing.T) {
	e, tasks := taskSetup(t)
	t.Setenv("MH_TEST_AS_MH", "1")
	defer func(d time.Duration) { heartbeat = d }(heartbeat)
	heartbeat = 20 * time.Millisecond
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("new: %s", errOut)
	}
	t.Chdir(filepath.Join(tasks, "t1"))
	writeTestFile(t, filepath.Join("notes", "b.md"), "Review it.\n")
	script := filepath.Join(e.Root, "script.json")
	writeTestFile(t, script, `{"delay":"300ms"}`)
	t.Setenv("MH_FAKE_SCRIPT", script)

	for harness, want := range map[string]bool{"fx": true, "claude-code": false, "pi": false} {
		code, out, errOut := agentRun(t, "reviewer", "--set", "roles.coordinator.harness="+harness, "--set", "roles.explorer.harness=fake", "--brief", "notes/b.md", "--out", "notes/r.md")
		if code != ExitOK || !strings.HasPrefix(out, "findings: ") || strings.Contains(out, "still running") {
			t.Errorf("%s: exit %d, stdout %q", harness, code, out)
		}
		if strings.HasPrefix(errOut, "mh: still running after ") != want || !want && errOut != "" {
			t.Errorf("%s: stderr %q", harness, errOut)
		}
	}
}

// Only stderr counts, since that's where the lines go: stdout may be a pipe to tee.
func TestNoHeartbeatOnTerminal(t *testing.T) {
	tty, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skip(err)
	}
	defer tty.Close()
	if !isTerminal(tty) {
		t.Skip("/dev/ptmx isn't a terminal here")
	}
	for _, tt := range []struct {
		name        string
		out, stderr io.Writer
		want        time.Duration
	}{
		{"no terminal", &bytes.Buffer{}, &bytes.Buffer{}, heartbeat},
		{"stderr", &bytes.Buffer{}, tty, 0},
		{"stdout", tty, &bytes.Buffer{}, heartbeat},
	} {
		cmd := &cobra.Command{}
		cmd.SetOut(tt.out)
		cmd.SetErr(tt.stderr)
		if got := heartbeatFor(cmd); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

// TestRolePrintsWhatAgentRunSends compares mh role with the prompt that reaches the harness.
func TestRolePrintsWhatAgentRunSends(t *testing.T) {
	e, tasks := taskSetup(t)
	t.Setenv("MH_TEST_AS_MH", "1")
	t.Setenv("MH_SET", "roles.builder.harness=fake;roles.explorer.harness=fake;roles.reviewer.harness=fake")
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("new: %s", errOut)
	}
	writeTestFile(t, filepath.Join(filepath.Dir(e.ConfigFile), "roles", "_all.d", "house.md"), "House rules.\n")
	writeTestFile(t, filepath.Join(tasks, "t1", "notes", "b.md"), "Do it.\n")
	script, record := filepath.Join(e.Root, "script.json"), filepath.Join(e.Root, "prompt.txt")
	writeTestFile(t, script, `{"response":"Done.\n\n## Summary\n- Findings: 0 high, 0 medium, 0 low"}`)
	t.Setenv("MH_FAKE_SCRIPT", script)
	t.Setenv("MH_FAKE_RECORD", record)

	for _, tt := range []struct {
		role           string
		roleArgs, args []string
	}{
		{"builder", []string{"--step", "3"}, []string{"--step", "3", "--worktree", "app"}},
		{"builder", nil, []string{"--worktree", "app"}},
		{"explorer", nil, nil},
		{"reviewer", nil, nil},
	} {
		code, printed, errOut := run(t, append([]string{"role", tt.role, "--task", "t1"}, tt.roleArgs...)...)
		if code != ExitOK || errOut != "" {
			t.Fatalf("role %s: exit %d, stderr %q", tt.role, code, errOut)
		}
		t.Chdir(filepath.Join(tasks, "t1"))
		args := append([]string{"agent", "run", tt.role, "--brief", "notes/b.md", "--out", "notes/" + tt.role + ".md"}, tt.args...)
		if code, _, errOut := run(t, args...); code != ExitOK {
			t.Fatalf("%q: exit %d, stderr %q", args, code, errOut)
		}
		sent, err := os.ReadFile(record)
		if err != nil {
			t.Fatal(err)
		}
		if got, _, ok := strings.Cut(string(sent), "\n\n## Brief\n"); !ok || got != printed {
			t.Errorf("mh role %s %q printed\n%s\nbut %q sent\n%s", tt.role, tt.roleArgs, printed, args, sent)
		}
		t.Chdir(e.Root)
	}
}

// finishCommand returns the finish command that begin printed, its --out and its --review.
func finishCommand(t *testing.T, begun string) []string {
	t.Helper()
	m := regexp.MustCompile(`(?s)mh agent finish --out (\S+) --review ([0-9a-f]{8}) <<'MHEND'\n<findings>\nMHEND\n$`).FindStringSubmatch(begun)
	if m == nil || m[1] != "notes/r.md" {
		t.Fatalf("begin printed no command to finish with:\n%s", begun)
	}
	return m
}

func TestAgentBeginFinish(t *testing.T) {
	e, tasks := taskSetup(t)
	cfg, err := os.ReadFile(e.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, e.ConfigFile, string(cfg)+"[roles.reviewer]\nharness = \"claude-code\"\nrun_as = \"subagent\"\nmodel = \"opus\"\n")
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("new: %s", errOut)
	}
	dir := filepath.Join(tasks, "t1")
	writeTestFile(t, filepath.Join(dir, "notes", "b.md"), "Review it.\n")
	t.Chdir(filepath.Join(dir, "notes"))

	for _, args := range [][]string{
		{"begin", "--brief", "b.md", "--out", "r.md"},
		{"begin", "builder", "--brief", "b.md", "--out", "r.md"},
		{"begin", "nobody", "--brief", "b.md", "--out", "r.md"},
		{"begin", "reviewer", "--out", "r.md"},
		{"begin", "reviewer", "--brief", "b.md"},
		{"finish", "--review", "1a2b3c4d"},
		{"finish", "--out", "r.md"},
		{"finish", "reviewer", "--out", "r.md", "--review", "1a2b3c4d"},
	} {
		if code, _, errOut := run(t, append([]string{"agent"}, args...)...); code != ExitUsage {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut)
		}
	}

	p := startHarness(t)
	if err := session.Update(dir, "s1", func(r *session.Record, _ bool) (bool, error) {
		*r = session.Record{Role: session.RoleCoordinator, PID: p.PID, PIDStart: p.Start}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	review := "1a2b3c4d"
	finishFrom := func(stdin io.Reader) (code int, stdout, stderr string) {
		var out, errb bytes.Buffer
		code = execute("test", []string{"agent", "finish", "--out", "r.md", "--review", review}, stdin, &out, &errb)
		return code, out.String(), errb.String()
	}
	finish := func(findings string) (code int, stdout, stderr string) {
		return finishFrom(strings.NewReader(findings))
	}
	if code, out, errOut := finish("## Summary\n- ok\n"); code != ExitFailure || out != "" || !strings.Contains(errOut, "no review is open") {
		t.Errorf("finish without begin: exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	code, out, errOut := run(t, "agent", "begin", "reviewer", "--brief", "b.md", "--out", "r.md")
	if code != ExitOK || errOut != "" || !strings.HasPrefix(out, "- Task folder: "+dir+"\n") || !strings.Contains(out, "\n\n## Brief\n\nReview it.\n\n") {
		t.Errorf("begin: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if code, _, errOut := finish("## Summary\n- ok\n"); code != ExitFailure || !strings.Contains(errOut, "another review has begun") {
		t.Errorf("finish with another ID: exit %d, stderr %q", code, errOut)
	}
	command := finishCommand(t, out)
	review = command[2]
	if code, out, _ := run(t, "task", "status", "t1"); code != ExitOK || !strings.Contains(out, "runs:\n  notes/r.md  running (subagent), started <1m ago\n") {
		t.Errorf("status: exit %d, %s", code, out)
	}
	if code, out, _ := run(t, "task", "events", "t1", "--json"); code != ExitOK || !strings.Contains(out, `"run_as":"subagent"`) {
		t.Errorf("events: exit %d, %s", code, out)
	}
	if code, out, errOut := finish("Fine.\n"); code != ExitFailure || out != "" || !strings.Contains(errOut, `no "## Summary" line`) {
		t.Errorf("finish without a summary: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	// Reading a new pseudoterminal would block.
	if tty, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0); err == nil {
		defer tty.Close()
		if isTerminal(tty) {
			if code, out, errOut := finishFrom(tty); code != ExitFailure || out != "" || !strings.Contains(errOut, "no findings on stdin") {
				t.Errorf("finish at a terminal: exit %d, stdout %q, stderr %q", code, out, errOut)
			}
		}
	}

	// The printed command, as a shell runs it in the task folder.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(exe, filepath.Join(bin, "mh")); err != nil {
		t.Fatal(err)
	}
	const findings = "## Summary\n- `x` $HOME $(false) \\ 'q' \"q\"\nEOF\n MHEND\n"
	cmd := exec.Command("sh", "-c", strings.Replace(command[0], "<findings>\n", findings, 1))
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "MH_TEST_AS_MH=1", "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := filepath.Join(dir, "notes", "r.md")
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "findings: "+r+"\n\n"+findings {
		t.Errorf("finish: %v, output %q", err, out)
	}
	if b, err := os.ReadFile(r); err != nil || string(b) != findings {
		t.Errorf("findings %q, %v", b, err)
	}

	// A change of the findings file in between is a warning, also in the status.
	code, out, errOut = run(t, "agent", "begin", "reviewer", "--brief", "b.md", "--out", "r.md")
	if code != ExitOK {
		t.Fatalf("a second begin: exit %d, stderr %q", code, errOut)
	}
	review = finishCommand(t, out)[2]
	writeTestFile(t, r, "by hand\n")
	if code, _, errOut := finish("## Summary\n- ok\n"); code != ExitOK {
		t.Fatalf("a second finish: exit %d, stderr %q", code, errOut)
	}
	_, out, _ = run(t, "task", "status", "t1", "--json")
	var st struct {
		Runs []struct {
			State    string   `json:"state"`
			RunAs    string   `json:"run_as"`
			Warnings []string `json:"warnings"`
		} `json:"runs"`
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Runs) != 1 || st.Runs[0].State != "finished" || st.Runs[0].RunAs != "subagent" || !slices.Equal(st.Runs[0].Warnings, []string{r + " was modified during the run"}) {
		t.Errorf("runs %+v", st.Runs)
	}
}
