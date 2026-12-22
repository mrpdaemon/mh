package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestTaskNewLaunch opens the coordinator on a private tmux server, with a stub claude.
func TestTaskNewLaunch(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	// The plugin runs `mh` from PATH, so put this binary there; mh warns otherwise.
	t.Setenv("PATH", filepath.Dir(mhBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	codeDir := filepath.Join(e.Root, "code")
	app := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ncode_dir = \""+codeDir+"\"\n[repos.app]\npath = \""+app+"\"\n"+
		"[runner]\ntmux_socket = \""+sock+"\"\n")
	dir := filepath.Join(codeDir, "tasks", "t1")

	r := mh(t, e.Root, nil, "task", "new", "t1", "--repos", "app", "--from", "ABC-1 it's; urgent")
	if r.code != 0 || !strings.Contains(r.stdout, "coordinator started in tmux session home, window t1") || r.stderr != "" {
		t.Fatalf("task new: %+v", r)
	}
	plugin := filepath.Join(e.DataHome, "mh", "claude-code", "plugin")
	want := "ARGS [--plugin-dir] [" + plugin + "] [--model] [opus] [--effort] [high] [/mh:new-task ABC-1 it's; urgent]\nPWD " + dir + "\nENV coordinator t1\n"
	if got := waitFile(t, log, "ENV coordinator t1\n"); got != want {
		t.Errorf("claude log = %q\nwant %q", got, want)
	}

	// The shell pane gets the task's variables but not MH_ROLE.
	panes, err := exec.Command("tmux", "-L", sock, "list-panes", "-t", "=home:t1", "-F", "#{pane_index}\t#{pane_id}\t#{pane_current_path}").Output()
	lines := strings.Split(strings.TrimSpace(string(panes)), "\n")
	if err != nil || len(lines) != 2 {
		t.Fatalf("panes: %q, %v", panes, err)
	}
	shell := strings.SplitN(lines[0], "\t", 3)
	if len(shell) != 3 || shell[0] != "0" {
		t.Fatalf("first pane: %q", lines[0])
	}
	envFile := filepath.Join(e.Root, "shell-env")
	if err := exec.Command("tmux", "-L", sock, "send-keys", "-t", shell[1], "-l",
		"{ env; echo END; } > "+envFile+"\n").Run(); err != nil {
		t.Fatal(err)
	}
	env := waitFile(t, envFile, "END\n")
	if !strings.Contains(env, "MH_TASK=t1\n") || !strings.Contains(env, "MH_TASK_DIR="+dir+"\n") || strings.Contains(env, "MH_ROLE=") {
		t.Errorf("shell pane env:\n%s", env)
	}
	if shell[2] != dir {
		t.Errorf("shell pane cwd = %s, want %s", shell[2], dir)
	}

	// Archiving closes the recorded window, and only that one.
	if err := exec.Command("tmux", "-L", sock, "new-window", "-d", "-t", "=home:", "-n", "other").Run(); err != nil {
		t.Fatal(err)
	}
	r = mh(t, e.Root, nil, "task", "archive", "t1")
	if r.code != 0 || r.stderr != "" {
		t.Fatalf("archive: %+v", r)
	}
	out, err := exec.Command("tmux", "-L", sock, "list-windows", "-a", "-F", "#{window_name}").Output()
	if err != nil || strings.TrimSpace(string(out)) != "other" {
		t.Errorf("windows after archive: %q, %v; want only other", out, err)
	}
}
