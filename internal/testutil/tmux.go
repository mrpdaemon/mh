package testutil

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Tmux returns the name of a private tmux socket (-L) for the test, and kills
// that server and its pane processes on cleanup. It skips the test when tmux is
// missing or MH_TEST_TMUX=0. Call it after Env, whose PATH guard only lets
// -L mh-test-… calls through. TMUX_TMPDIR goes to a short temp folder, since
// socket paths are limited to about 100 bytes.
func Tmux(t testing.TB) string {
	t.Helper()
	if !HaveTmux() {
		t.Skip("tmux not installed, or MH_TEST_TMUX=0")
	}
	dir, err := os.MkdirTemp("/tmp", "mh-tmux-")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_TMPDIR", dir)
	// tmux starts panes as login shells, and a login profile may reset PATH and
	// drop the guards. The wrapper runs a plain, non-login sh instead.
	shell := filepath.Join(dir, "sh")
	writeFile(t, shell, "#!/bin/sh\nexec /bin/sh \"$@\"\n")
	if err := os.Chmod(shell, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	t.Setenv("HISTFILE", "/dev/null")
	Unsetenv(t, "ENV")
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	socket := "mh-test-" + hex.EncodeToString(b)
	t.Cleanup(func() {
		KillTmux(socket)
		_ = os.RemoveAll(dir)
	})
	return socket
}

// HaveTmux reports whether tmux tests may run: tmux is installed and MH_TEST_TMUX isn't 0.
func HaveTmux() bool {
	return os.Getenv("MH_TEST_TMUX") != "0" && exec.Command("tmux", "-L", "mh-test-probe", "-V").Run() == nil
}

// InsideTmux creates session, attaches a client to it, and points TMUX and
// TMUX_PANE at it, so that mh believes it runs there. The client itself runs in
// a session called client.
func InsideTmux(t testing.TB, socket, session string) {
	t.Helper()
	tmux := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("tmux", append([]string{"-L", socket}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// Without -n, tmux renames a window after its running command, at any time.
	pane := tmux("new-session", "-d", "-s", session, "-n", "shell", "-P", "-F", "#{pane_id}")
	tmux("new-session", "-d", "-s", "client", "-n", "client", "env -u TMUX -u TMUX_PANE tmux -L "+socket+" attach -t "+session)
	for deadline := time.Now().Add(10 * time.Second); TmuxClientSession(t, socket) != session; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no client attached to " + session)
		}
	}
	t.Setenv("TMUX", "inside")
	t.Setenv("TMUX_PANE", pane)
}

// TmuxClientSession returns the session shown by the client InsideTmux attached.
func TmuxClientSession(t testing.TB, socket string) string {
	t.Helper()
	out, err := exec.Command("tmux", "-L", socket, "list-clients", "-F", "#{client_session}").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// KillTmux kills the server and waits for its processes, so none outlive the
// test or write into its temp dirs during cleanup.
func KillTmux(socket string) {
	var pids []int
	for _, args := range [][]string{{"list-panes", "-a", "-F", "#{pane_pid}"}, {"display-message", "-p", "#{pid}"}} {
		out, _ := exec.Command("tmux", append([]string{"-L", socket}, args...)...).Output()
		for f := range strings.FieldsSeq(string(out)) {
			if pid, err := strconv.Atoi(f); err == nil && pid > 0 {
				pids = append(pids, pid)
			}
		}
	}
	_ = exec.Command("tmux", "-L", socket, "kill-server").Run()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		alive := pids[:0]
		for _, pid := range pids {
			if !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
				alive = append(alive, pid)
			}
		}
		pids = alive
		if len(pids) == 0 {
			return
		}
		if time.Now().After(deadline) {
			for _, pid := range pids {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
			return
		}
	}
}
