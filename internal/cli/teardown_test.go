package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestTaskArchiveDelete(t *testing.T) {
	_, tasks := taskSetup(t)
	sock := testutil.Tmux(t)
	set := []string{"--set", "runner.tmux_socket=" + sock}
	for _, name := range []string{"t1", "t2", "t3"} {
		if code, _, errOut := run(t, "task", "new", name, "--repos", "app", "--no-run"); code != ExitOK {
			t.Fatalf("task new %s: %s", name, errOut)
		}
	}
	for _, args := range [][]string{{"task", "archive"}, {"task", "delete", "t1", "t2"}} {
		if code, _, _ := run(t, args...); code != ExitUsage {
			t.Errorf("%v: exit %d", args, code)
		}
	}
	// t1 and t3 have windows mh recorded; t2's only shares its name.
	tmuxOutput(t, sock, "new-session", "-d", "-s", "mh", "-n", "keep")
	for _, name := range []string{"t1", "t2", "t3"} {
		id := tmuxOutput(t, sock, "new-window", "-d", "-P", "-F", "#{window_id}", "-t", "=mh:", "-n", name)
		if name != "t2" {
			writeTestFile(t, filepath.Join(tasks, name, ".mh", "runner.toml"), "session = \"mh\"\nwindow = \""+id+"\"\n")
		}
	}
	windows := func() string { return tmuxOutput(t, sock, "list-windows", "-a", "-F", "#{window_name}") }

	testutil.Commit(t, filepath.Join(tasks, "t2", "app"), "work.txt", "work\n", "Unmerged")
	testutil.Commit(t, filepath.Join(tasks, "t1", "app"), "work.txt", "work\n", "Unmerged")
	code, _, errOut := run(t, append([]string{"task", "archive", "t1"}, set...)...)
	if code != ExitFailure || !strings.Contains(errOut, "mh: problems:\n  app: branch t1 has commits") ||
		!strings.Contains(errOut, "mh: nothing was changed; fix the problems, or re-run with --force to archive anyway") {
		t.Errorf("refused archive: exit %d, stderr %q", code, errOut)
	}
	if got := windows(); got != "keep\nt1\nt2\nt3" {
		t.Errorf("after a refusal, windows = %q", got)
	}
	code, out, errOut := run(t, append([]string{"task", "delete", "--force", "t2"}, set...)...)
	if code != ExitOK || !strings.Contains(errOut, "mh: problems (going ahead because of --force):") ||
		!strings.Contains(out, "  app: removed worktree, deleted branch t2\n") || !strings.Contains(out, "deleted "+filepath.Join(tasks, "t2")) ||
		!strings.Contains(out, "note: left tmux window t2 in session mh open, since mh didn't record it for this task") {
		t.Errorf("delete --force: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(tasks, "t2")); !os.IsNotExist(err) {
		t.Error("delete left the folder")
	}

	testutil.Git(t, filepath.Join(tasks, "t1", "app"), "push", "--quiet", "origin", "HEAD:main")
	t.Chdir(filepath.Join(tasks, "t1", "app"))
	code, out, errOut = run(t, append([]string{"task", "archive", "t1"}, set...)...)
	archived := filepath.Join(tasks, ".archived-tasks", "t1")
	if code != ExitOK || !strings.Contains(out, "archived to "+archived+"\n") ||
		!strings.Contains(out, "note: your working directory was inside the task folder, and it moved to "+archived) {
		t.Errorf("archive: exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	t.Chdir(filepath.Join(tasks, "t3"))
	code, out, errOut = run(t, append([]string{"task", "delete", "t3"}, set...)...)
	if code != ExitOK || !strings.Contains(out, "note: your working directory was inside the task folder, and it no longer exists") {
		t.Errorf("delete: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if got := windows(); got != "keep\nt2" {
		t.Errorf("windows = %q, want keep and t2", got)
	}
}
