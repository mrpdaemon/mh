package testutil

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Git runs git in dir, which must be inside a temp dir, and returns trimmed
// stdout. It fails the test on error.
func Git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		var stderr string
		if ee := (*exec.ExitError)(nil); errors.As(err, &ee) {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("git -C %s %s: %v\n%s", dir, strings.Join(args, " "), err, stderr)
	}
	return strings.TrimSpace(string(out))
}

// RequireGit skips the test when git isn't installed.
func RequireGit(t testing.TB) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

// Origin creates a bare repo whose main branch has two commits. Call Env first.
func Origin(t testing.TB) string {
	t.Helper()
	return OriginOn(t, "main")
}

// OriginOn is Origin with another name for the default branch.
func OriginOn(t testing.TB, branch string) string {
	t.Helper()
	RequireGit(t)
	root := tempDir(t)
	origin := filepath.Join(root, "origin.git")
	Git(t, root, "init", "--quiet", "--bare", "--initial-branch="+branch, origin)
	seed := filepath.Join(root, "seed")
	Git(t, root, "clone", "--quiet", origin, seed)
	Commit(t, seed, "README.md", "# origin\n", "Initial commit")
	Commit(t, seed, "file.txt", "one\ntwo\nthree\n", "Add file.txt")
	Git(t, seed, "push", "--quiet", "origin", branch)
	if err := os.RemoveAll(seed); err != nil {
		t.Fatal(err)
	}
	return origin
}

// Clone makes a main checkout of origin, with origin/HEAD set, and returns its path.
func Clone(t testing.TB, origin string) string {
	t.Helper()
	root := tempDir(t)
	dir := filepath.Join(root, strings.TrimSuffix(filepath.Base(origin), ".git"))
	Git(t, root, "clone", "--quiet", origin, dir)
	return dir
}

// Commit writes content to file in dir, commits it, and returns the commit ID.
func Commit(t testing.TB, dir, file, content, msg string) string {
	t.Helper()
	path := filepath.Join(dir, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, content)
	Git(t, dir, "add", "--", file)
	Git(t, dir, "commit", "--quiet", "-m", msg)
	return Git(t, dir, "rev-parse", "HEAD")
}

func tempDir(t testing.TB) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
