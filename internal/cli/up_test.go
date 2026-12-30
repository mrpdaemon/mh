package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestUp(t *testing.T) {
	e, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	testutil.StubClaude(t)
	up := func(args ...string) (int, string, string) {
		t.Helper()
		return run(t, append([]string{"up", "--set", "runner.tmux.socket=" + sock}, args...)...)
	}
	if code, out, errOut := up(); code != ExitOK || out != "nothing to open: no pinned windows, and no active tasks in "+tasks+"\n" || errOut != "" {
		t.Errorf("without targets: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	for _, name := range []string{"t1", "t2"} {
		if code, _, errOut := run(t, "task", "new", name, "--repos", "app", "--no-run"); code != ExitOK {
			t.Fatalf("task new: %s", errOut)
		}
	}
	pin := []string{"--set", `runner.tmux.pinned=[{name="notes", dir="` + e.Home + `"}]`}
	attach := "attach with: tmux -L " + sock + " attach -t home\n"

	code, out, errOut := up(append(pin, "--dry-run")...)
	if want := "WINDOW  SESSION  STATUS\nnotes   home     would create\nt1      home     would create\nt2      home     would create\n" +
		"would create 3, already open 0, skipped 0, failed 0\n"; code != ExitOK || out != want || errOut != "" {
		t.Errorf("dry run: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, out, errOut = up(pin...)
	if want := "WINDOW  SESSION  STATUS\nnotes   home     created\nt1      home     created\nt2      home     created\n" +
		"created 3, already open 0, skipped 0, failed 0\n" + attach; code != ExitOK || out != want {
		t.Errorf("up: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if strings.Count(errOut, "mh: warning: ") != 1 {
		t.Errorf("want one PATH warning, got stderr %q", errOut)
	}

	writeTestFile(t, tasks+"/done/.mh/task.toml", "schema = 2\nname = \"done\"\n[roles.coordinator]\nharness = \"claude-code\"\n")
	writeTestFile(t, tasks+"/done/progress.md", "---\nphase: done\napproved: 2026-01-01\n---\n")
	code, out, errOut = up("--resume")
	if code != ExitOK || !strings.Contains(out, "\ndone    home     created: phase done\n") || errOut != "" {
		t.Errorf("a done task: exit %d, stdout %q, stderr %q, want no PATH warning", code, out, errOut)
	}
	if err := os.RemoveAll(tasks + "/done"); err != nil {
		t.Fatal(err)
	}

	writeTestFile(t, tasks+"/t3/.mh/task.toml", "schema = 2\nname = \"t3\"\n[roles.coordinator]\nharness = \"gone\"\n")
	t.Setenv("TMUX", "inside")
	code, out, errOut = up(pin...)
	if code != ExitFailure || !strings.Contains(out, "\nt2      home     already open\n") || !strings.Contains(out, "FAILED: invalid config with the roles in ") ||
		!strings.HasSuffix(out, "\ncreated 0, already open 3, skipped 0, failed 1\n") || errOut != "mh: failed: t3\n" {
		t.Errorf("with a broken task, inside tmux: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if n := strings.Count(out, "\n"); n != 6 {
		t.Errorf("%d lines, want one per window: %q", n, out)
	}

	testutil.Unsetenv(t, "TMUX")
	// The NUL makes opening d e fail before tmux runs, whatever its version.
	code, out, errOut = up("--set", "paths.tasks_dir="+tasks+"-none", "--set",
		`runner.tmux.pinned=[{name="a\tb\nc", dir="`+e.Home+`-gone"}, {name="d\u0000e", dir="`+e.Home+`"}]`)
	if code != ExitFailure || !strings.HasPrefix(out, "WINDOW  SESSION  STATUS\na b c   home     skipped: "+e.Home+"-gone does not exist\nd e     home     FAILED: ") ||
		!strings.HasSuffix(out, "\ncreated 0, already open 0, skipped 1, failed 1\n") || strings.ContainsAny(out, "\t\x00") || strings.Count(out, "\n") != 4 ||
		!strings.HasSuffix(errOut, "\nmh: failed: d e\n") {
		t.Errorf("control characters, nothing open: exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	if code, out, errOut := up("--set", "runner.kind=foreground"); code != ExitFailure || out != "" ||
		errOut != "mh: mh up opens tmux windows, but runner.kind is \"foreground\". Tasks you can resume, each in its own terminal:\n  mh task run t3\n  mh task run t1\n  mh task run t2\n" {
		t.Errorf("foreground: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if code, _, _ := up("extra"); code != ExitUsage {
		t.Errorf("extra argument: exit %d", code)
	}
}

func TestUpSweepWarning(t *testing.T) {
	_, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	testutil.StubClaude(t)
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatalf("task new: %s", errOut)
	}
	pid, stop := testutil.Sleeper(t)
	dir := filepath.Join(tasks, "t1")
	recordCoordinator(t, dir, pid, "")
	stop()
	lock := filepath.Join(dir, ".mh", "sessions", "lock")
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(lock, 0o755); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := run(t, "up", "--set", "runner.tmux.socket="+sock)
	if code != ExitOK || !strings.Contains(out, "created 1,") || !strings.Contains(errOut, "mh: warning: checking the sessions of t1: ") {
		t.Errorf("up: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}
