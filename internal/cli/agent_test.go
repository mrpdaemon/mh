package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
