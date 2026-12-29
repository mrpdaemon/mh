package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestCoordinatorServices starts coordinators that need a service that's down.
func TestCoordinatorServices(t *testing.T) {
	e := testutil.Env(t)
	testutil.SetProfile(t, e, "coordinator.model=served")
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	t.Setenv("PATH", filepath.Dir(mhBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	app := testutil.Clone(t, testutil.Origin(t))
	file := func(name string) string { return filepath.Join(e.Root, name) }
	// The service gets ready once the file "go" exists, and its check needs the file up.
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+file("tasks")+"\"\n[repos.app]\npath = \""+app+"\"\n"+
		"[runner.tmux]\nsocket = \""+sock+"\"\n[models]\nserved = { id = \"opus\", needs = [\"llama\"] }\n"+
		"[services.llama]\ncheck = 'read -r pid < \""+file("up")+"\" && kill -0 \"$pid\"'\n"+
		"start = 'echo loading; until test -f \""+file("go")+"\"; do sleep 0.05; done; echo $$ > \""+file("up")+"\"; exec sleep 1000'\n")
	tmux := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("tmux", append([]string{"-L", sock}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	pane := "=home:t1.1"
	wait := func(want string) {
		t.Helper()
		var screen string
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if screen = tmux("capture-pane", "-p", "-J", "-t", pane); strings.Contains(screen, want) {
				return
			}
		}
		t.Fatalf("the coordinator's pane never showed %q:\n%s", want, screen)
	}
	type info struct {
		State string
		PID   int
	}
	list := func() info {
		t.Helper()
		r := mustMH(t, e.Root, "service", "list", "--json")
		var infos []info
		if err := json.Unmarshal([]byte(r.stdout), &infos); err != nil || len(infos) != 1 {
			t.Fatalf("service list --json: %v: %+v", err, r)
		}
		return infos[0]
	}

	// Dispatching the task doesn't wait; its window does. Ctrl-C there starts no coordinator.
	r := mustMH(t, e.Root, "task", "new", "t1", "--repos", "app")
	if !strings.Contains(r.stdout, "coordinator started in tmux session home, window t1") || r.stderr != "" {
		t.Errorf("task new: %+v", r)
	}
	wait("mh: starting llama; its output is in tmux session home, window llama")
	var first info
	for deadline := time.Now().Add(10 * time.Second); first.State != "starting"; time.Sleep(50 * time.Millisecond) {
		if first = list(); time.Now().After(deadline) {
			t.Fatalf("llama never started: %+v", first)
		}
	}
	tmux("send-keys", "-t", pane, "C-c")
	wait("mh: interrupted while waiting for llama. If it has started, it keeps running; mh service stop llama ends it\n" +
		"the coordinator of t1 wasn't started; to try again: mh task run t1\n")
	tmux("send-keys", "-t", pane, "clear; echo the shell is $((40+2))", "Enter")
	wait("the shell is 42")
	if exists(log) {
		t.Error("claude ran after Ctrl-C")
	}

	// Typed in the coordinator's own pane, task run waits there for the same process.
	tmux("send-keys", "-t", pane, "mh task run t1", "Enter")
	wait("mh: llama is already starting")
	if exists(log) {
		t.Error("claude ran before llama was up")
	}
	writeFile(t, file("go"), "")
	waitFile(t, log, "ENV coordinator t1\n")
	if got := list(); got.State != "up" || got.PID != first.PID || got.PID == 0 {
		t.Errorf("llama = %+v, first %+v", got, first)
	}

	mustMH(t, e.Root, "task", "new", "t2", "--repos", "app")
	waitFile(t, log, "ENV coordinator t2\n")
	if r := mustMH(t, e.Root, "service", "stop", "llama"); r.stdout != "stopped llama\n" {
		t.Errorf("stop: %+v", r)
	}
	if got := list(); got.State != "down" || got.PID != 0 {
		t.Errorf("llama after stop = %+v", got)
	}
	if r := mustMH(t, e.Root, "service", "start", "llama"); r.stdout != "" || !strings.Contains(r.stderr, "mh: llama is up after ") {
		t.Errorf("start: %+v", r)
	}
}

// TestHereServices starts coordinators with --here in a real terminal, and
// presses Ctrl-C while the service that they need is loading.
func TestHereServices(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	file := func(name string) string { return filepath.Join(e.Root, name) }
	terminalSetup(t, e, "kind = \"terminal\"\n[harnesses.claude-code]\nneeds = [\"llama\"]\n"+
		"[services.llama]\ncheck = 'read -r pid < \""+file("up")+"\" && kill -0 \"$pid\"'\n"+
		"start = 'echo $$ > \""+file("pid")+"\"; until test -f \""+file("go")+"\"; do sleep 0.05; done; echo $$ > \""+file("up")+"\"; exec sleep 1000'")
	t.Cleanup(func() { mh(t, e.Root, nil, "service", "stop", "llama") })
	p := openPane(t, sock, false)
	screen := func() string { return tmuxOut(t, sock, "capture-pane", "-p", "-J", "-t", p.id) }
	wait := func(want string) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); !strings.Contains(screen(), want); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the terminal never showed %q:\n%s", want, screen())
			}
		}
	}
	const interrupted = "interrupted while waiting for llama. If it has started, it keeps running; mh service stop llama ends it\n"

	p.typeLine(t, "clear; mh task new t1 --repos app --here; echo new=$?")
	wait("mh: starting llama; its output is in ~/.local/state/mh/services/llama/log")
	pid := waitPID(t, file("pid"))
	tmuxOut(t, sock, "send-keys", "-t", p.id, "C-c")
	wait("mh: warning: " + interrupted + "mh: start it later with: mh task run --here t1\nnew=0\n")
	p.typeLine(t, "clear; mh task run --here t1; echo run=$?")
	wait("mh: llama is already starting")
	tmuxOut(t, sock, "send-keys", "-t", p.id, "C-c")
	wait("mh: " + interrupted + "the coordinator of t1 wasn't started; to try again: mh task run --here t1\nrun=1\n")
	if exists(log) {
		t.Error("claude ran after Ctrl-C")
	}

	p.typeLine(t, "clear; mh task run --here t1")
	wait("mh: llama is already starting")
	writeFile(t, file("go"), "")
	waitFile(t, log, "ENV coordinator t1\n")
	if got := waitPID(t, file("up")); got != pid {
		t.Errorf("llama is process %d, was %d", got, pid)
	}
	if got := tmuxOut(t, sock, "list-windows", "-a", "-F", "#{window_name}"); got != "mine" {
		t.Errorf("windows = %q", got)
	}
}
