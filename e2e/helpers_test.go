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
	var out, errb bytes.Buffer
	cmd := exec.Command(mhBin, args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, &out, &errb
	cmd.Env, cmd.Stdin = append(os.Environ(), env...), strings.NewReader(stdin)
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
