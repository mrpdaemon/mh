package testutil

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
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

// OriginOn is Origin with another name for the default branch. Origins with the
// same branch are copies of one repo, so they share commit IDs and times.
func OriginOn(t testing.TB, branch string) string {
	t.Helper()
	return originAt(t, branch, filepath.Join(tempDir(t), "origin.git"))
}

// OriginFor is Origin at a path that ends in <owner>/<name>.git, which is how mh and
// the fake gh tell which GitHub repo it stands for.
func OriginFor(t testing.TB, owner, name string) string {
	t.Helper()
	dir := filepath.Join(tempDir(t), owner)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return originAt(t, "main", filepath.Join(dir, name+".git"))
}

func originAt(t testing.TB, branch, origin string) string {
	t.Helper()
	RequireGit(t)
	writeTree(t, origin, originTemplate(t, branch), nil)
	return origin
}

// treeEntry is a file or folder below a root, with its path relative to the root.
type treeEntry struct {
	path string
	mode fs.FileMode
	data []byte
}

// originTemplates has the origins built so far by branch. They're kept in memory,
// since the temp dir of the test that built one is gone when the next test needs it.
var originTemplates = struct {
	sync.Mutex
	byBranch map[string][]treeEntry
}{byBranch: map[string][]treeEntry{}}

// originTemplate returns an origin's tree.
func originTemplate(t testing.TB, branch string) []treeEntry {
	t.Helper()
	originTemplates.Lock()
	defer originTemplates.Unlock()
	if tree, ok := originTemplates.byBranch[branch]; ok {
		return tree
	}
	origin := buildOrigin(t, branch)
	tree := readTree(t, origin)
	if err := os.RemoveAll(filepath.Dir(origin)); err != nil { // or a Template would copy it too
		t.Fatal(err)
	}
	originTemplates.byBranch[branch] = tree
	return tree
}

// readTree returns the folders and files under root, each folder before what's in it.
func readTree(t testing.TB, root string) []treeEntry {
	t.Helper()
	var tree []treeEntry
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		e := treeEntry{mode: fi.Mode()}
		if e.path, err = filepath.Rel(root, path); err != nil {
			return err
		}
		if !d.IsDir() {
			if !e.mode.IsRegular() {
				return fmt.Errorf("%s is neither a file nor a folder", path)
			}
			if e.data, err = os.ReadFile(path); err != nil {
				return err
			}
		}
		tree = append(tree, e)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// writeTree writes a tree to root. If rewrite isn't nil, it changes the text files.
func writeTree(t testing.TB, root string, tree []treeEntry, rewrite func(string) string) {
	t.Helper()
	for _, e := range tree {
		path := filepath.Join(root, e.path)
		var err error
		if e.mode.IsDir() {
			err = os.MkdirAll(path, e.mode.Perm())
		} else {
			data := e.data
			if rewrite != nil && !isBinary(data) {
				data = []byte(rewrite(string(data)))
			}
			err = os.WriteFile(path, data, e.mode.Perm())
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func buildOrigin(t testing.TB, branch string) string {
	t.Helper()
	root := tempDir(t)
	origin := filepath.Join(root, "origin.git")
	Git(t, root, "init", "--quiet", "--bare", "--initial-branch="+branch, origin)
	seed := filepath.Join(root, "seed")
	Git(t, root, "clone", "--quiet", origin, seed)
	Commit(t, seed, "README.md", "# origin\n", "Initial commit")
	Commit(t, seed, "file.txt", "one\ntwo\nthree\n", "Add file.txt")
	Git(t, seed, "push", "--quiet", "origin", branch)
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
