package testutil

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
	return os.Getenv("MH_TEST_TMUX") != "0" && tmuxRuns()
}

var tmuxRuns = sync.OnceValue(func() bool {
	return exec.Command("tmux", "-L", "mh-test-probe", "-V").Run() == nil
})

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

// InsideDetachedTmux is InsideTmux without a client: it creates session and only
// points TMUX and TMUX_PANE at it.
func InsideDetachedTmux(t testing.TB, socket, session string) {
	t.Helper()
	out, err := exec.Command("tmux", "-L", socket, "new-session", "-d", "-s", session, "-n", "shell", "-P", "-F", "#{pane_id}").CombinedOutput()
	if err != nil {
		t.Fatalf("tmux new-session: %v: %s", err, out)
	}
	t.Setenv("TMUX", "inside")
	t.Setenv("TMUX_PANE", strings.TrimSpace(string(out)))
}

// FailTmux makes one tmux subcommand of mh fail with "boom". The test's own calls
// still work.
func FailTmux(t testing.TB, sub string) {
	t.Helper()
	wrapTmux(t, sub, "echo boom >&2; exit 1")
}

// EndingTmux makes one tmux subcommand of mh fail as it does for a moment after
// the server was told to end: the first times calls, or all of them if times is 0.
// The test's own calls still work.
func EndingTmux(t testing.TB, sub string, times int) {
	t.Helper()
	script := "echo 'server exited unexpectedly' >&2; exit 1"
	if times > 0 {
		calls := "'" + filepath.Join(t.TempDir(), "calls") + "'"
		script = "echo >>" + calls + "; [ $(wc -l <" + calls + ") -gt " + strconv.Itoa(times) + " ] || { " + script + "; }"
	}
	wrapTmux(t, sub, script)
}

// wrapTmux puts a wrapper first on PATH that runs script before one tmux
// subcommand of mh. mh passes -u, and the tests' own calls don't.
func wrapTmux(t testing.TB, sub, script string) {
	t.Helper()
	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	path := filepath.Join(bin, "tmux")
	writeFile(t, path, "#!/bin/sh\n[ \"$4\" = "+sub+" ] && { "+script+"; }\nexec '"+real+"' \"$@\"\n")
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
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

// tmuxSocketPath is where tmux puts the socket of -L.
func tmuxSocketPath(socket string) string {
	return filepath.Join(cmp.Or(os.Getenv("TMUX_TMPDIR"), "/tmp"), "tmux-"+strconv.Itoa(os.Getuid()), socket)
}

// KillTmux kills the server and waits for its processes, so none outlive the
// test or write into its temp dirs during cleanup. Then it waits until tmux finds
// no server, since for a moment the socket can still take a connection and drop it.
func KillTmux(socket string) {
	// Most tests with a socket never start its server.
	if _, err := os.Stat(tmuxSocketPath(socket)); errors.Is(err, fs.ErrNotExist) {
		return
	}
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
			break
		}
		if time.Now().After(deadline) {
			for _, pid := range pids {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
			break
		}
	}
	for deadline := time.Now().Add(5 * time.Second); !noTmuxServer(socket) && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
}

func noTmuxServer(socket string) bool {
	out, _ := exec.Command("tmux", "-L", socket, "list-sessions").CombinedOutput()
	return strings.Contains(string(out), "no server running") || strings.Contains(string(out), "error connecting to")
}
