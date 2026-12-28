package e2e

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// result is one mh run's exit code and output.
type result struct {
	code           int
	stdout, stderr string
}

// mh runs the binary in dir with extra environment variables.
func mh(t *testing.T, dir string, env []string, args ...string) result {
	t.Helper()
	return mhInput(t, dir, env, "", args...)
}

// mhInput is mh with stdin.
func mhInput(t *testing.T, dir string, env []string, stdin string, args ...string) result {
	t.Helper()
	cmd := exec.Command(mhBin, args...)
	cmd.Env, cmd.Stdin = append(os.Environ(), env...), strings.NewReader(stdin)
	return runIn(t, dir, cmd)
}

// shell runs a shell command in dir.
func shell(t *testing.T, dir, command string) result {
	t.Helper()
	return runIn(t, dir, exec.Command("sh", "-c", command))
}

func runIn(t *testing.T, dir string, cmd *exec.Cmd) result {
	t.Helper()
	var out, errb bytes.Buffer
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, &out, &errb
	var r result
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatal(err)
		}
		r.code = exitErr.ExitCode()
	}
	r.stdout, r.stderr = out.String(), errb.String()
	return r
}

// mustMH runs mh and fails the test unless it exits 0.
func mustMH(t *testing.T, dir string, args ...string) result {
	t.Helper()
	r := mh(t, dir, nil, args...)
	if r.code != 0 {
		t.Fatalf("mh %q: exit %d\nstdout: %s\nstderr: %s", args, r.code, r.stdout, r.stderr)
	}
	return r
}

// waitFile waits for path to contain want and returns its content.
func waitFile(t *testing.T, path, want string) string {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if b, _ := os.ReadFile(path); strings.Contains(string(b), want) {
			return string(b)
		}
	}
	b, _ := os.ReadFile(path)
	t.Fatalf("%s never contained %q; it holds %q", path, want, b)
	return ""
}

// onTerminal runs mh in a pane of the tmux server at sock, answers its question
// unless answer is "", and returns the screen once it shows want. After mh, the
// screen has its exit code, as "exit 0". No argument may need quoting.
func onTerminal(t *testing.T, sock, answer, want string, args ...string) string {
	t.Helper()
	// A second session keeps the server up between calls: tmux can fail to start one on the socket of one that just ended.
	_ = exec.Command("tmux", "-L", sock, "new-session", "-d", "-s", "keep", "exec sleep 1000").Run()
	cmd := mhBin + " " + strings.Join(args, " ") + "; echo exit $?; exec sleep 1000"
	if b, err := exec.Command("tmux", "-L", sock, "new-session", "-d", "-s", "mh", "-x", "200", "-y", "50", cmd).CombinedOutput(); err != nil {
		t.Fatalf("tmux: %v: %s", err, b)
	}
	defer func() { _ = exec.Command("tmux", "-L", sock, "kill-session", "-t", "=mh").Run() }()
	screen := func(want string) string {
		t.Helper()
		var b []byte
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if b, _ = exec.Command("tmux", "-L", sock, "capture-pane", "-p", "-J", "-t", "=mh:").Output(); strings.Contains(string(b), want) {
				return string(b)
			}
		}
		t.Fatalf("the screen never showed %q:\n%s", want, b)
		return ""
	}
	if answer != "" {
		screen("[y/N]")
		if b, err := exec.Command("tmux", "-L", sock, "send-keys", "-t", "=mh:", answer, "Enter").CombinedOutput(); err != nil {
			t.Fatalf("send-keys: %v: %s", err, b)
		}
	}
	return screen(want)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
