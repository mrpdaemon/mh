package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every run sets the reviewer harness to the fake adapter; nothing here may reach a real harness.
func agentRun(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	return run(t, append([]string{"agent", "run", "--set", "roles.reviewer.harness=fake"}, args...)...)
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

	for _, args := range [][]string{
		{"reviewer", "--out", "notes/r.md"},
		{"reviewer", "--brief", "notes/b.md"},
		{"nobody", "--brief", "notes/b.md", "--out", "notes/r.md"},
		{"--brief", "notes/b.md", "--out", "notes/r.md"},
		{"builder", "--brief", "notes/b.md", "--out", "notes/r.md"},
		{"explorer", "--brief", "notes/b.md", "--out", "notes/r.md"},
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
}
