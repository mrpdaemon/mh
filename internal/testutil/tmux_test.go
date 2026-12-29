package testutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestKillTmux(t *testing.T) {
	Env(t)
	socket := Tmux(t)
	path := tmuxSocketPath(socket)
	KillTmux(socket) // no server yet
	if _, err := os.Stat(path); err == nil {
		t.Fatalf("%s exists without a server", path)
	}
	if out, err := exec.Command("tmux", "-L", socket, "new-session", "-d").CombinedOutput(); err != nil {
		t.Fatalf("tmux new-session: %v: %s", err, out)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the server's socket: %v", err)
	}
	KillTmux(socket)
	if exec.Command("tmux", "-L", socket, "has-session").Run() == nil {
		t.Error("the server is still running")
	}
}

func TestTmuxIsolatedFromSessionBus(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(dir, "bus"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(dir, "runtime"))
	Env(t)
	socket := Tmux(t)
	if out, err := exec.Command("tmux", "-L", socket, "new-session", "-d", "-s", "probe").CombinedOutput(); err != nil {
		t.Fatalf("tmux new-session: %v: %s", err, out)
	}
	out, err := exec.Command("tmux", "-L", socket, "show-environment", "-g").CombinedOutput()
	if err != nil {
		t.Fatalf("tmux show-environment -g: %v: %s", err, out)
	}
	for line := range strings.SplitSeq(string(out), "\n") {
		for _, key := range []string{"DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR"} {
			if strings.HasPrefix(line, key+"=") {
				t.Errorf("tmux server environment has %s", line)
			}
		}
	}
}

func TestHaveTmuxReadsVariable(t *testing.T) {
	Env(t)
	t.Setenv("MH_TEST_TMUX", "1")
	have := HaveTmux()
	t.Setenv("MH_TEST_TMUX", "0")
	if HaveTmux() {
		t.Error("tmux tests run with MH_TEST_TMUX=0")
	}
	t.Setenv("MH_TEST_TMUX", "1")
	if HaveTmux() != have {
		t.Errorf("HaveTmux is %v again after MH_TEST_TMUX=0, want %v", !have, have)
	}
}
