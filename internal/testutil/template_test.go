package testutil

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/fakegh"
)

// builtRepo is a clone of acme/app with a second worktree and an open PR.
type builtRepo struct {
	env                      *Environment
	origin, clone, wt, given string
}

func buildRepo(t *testing.T) *builtRepo {
	e := Env(t)
	hub := FakeGH(t)
	b := &builtRepo{env: e, origin: OriginFor(t, "acme", "app"), wt: filepath.Join(e.Root, "wt"), given: t.TempDir()}
	b.clone = Clone(t, b.origin)
	Git(t, b.clone, "worktree", "add", "--quiet", "-b", "topic", b.wt)
	Commit(t, b.wt, "topic.txt", "x\n", "Topic")
	hub.Push(b.wt, "topic")
	hub.Open(b.origin, "topic", "main")
	writeFile(t, e.ConfigFile, "path = \""+b.clone+"\"\n")
	writeFile(t, filepath.Join(b.given, "paths"), strings.Join([]string{b.given, resolve(t, b.given), os.Getenv(fakegh.EnvDir)}, "\n"))
	return b
}

func resolve(t *testing.T, path string) string {
	t.Helper()
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTemplate(t *testing.T) {
	dir := tempDir(t)
	private, other := filepath.Join(dir, "var"), filepath.Join(dir, "link")
	for link, target := range map[string]string{
		private: filepath.Join(dir, "private", private), // as on macOS, the target's path ends with the link's
		other:   filepath.Join(dir, "target"),
	} {
		if err := os.MkdirAll(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	for name, temp := range map[string]string{"plain": dir, "symlink as on macOS": private, "other symlink": other} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("TMPDIR", temp)
			t.Setenv("GOTMPDIR", "")
			builds := 0
			var template Template[*builtRepo]
			for _, name := range []string{"first", "second"} {
				t.Run(name, func(t *testing.T) {
					built, c := template.Copy(t, func() *builtRepo { builds++; return buildRepo(t) })
					if given := c.Path(built.given); (given != resolve(t, given)) != (temp != dir) {
						t.Errorf("%s is %s", given, resolve(t, given))
					}
					testCopy(t, built, c)
				})
			}
			if builds != 1 {
				t.Errorf("built %d times", builds)
			}
		})
	}
}

func testCopy(t *testing.T, built *builtRepo, c *Copy) {
	origin, clone, wt, given := c.Path(built.origin), c.Path(built.clone), c.Path(built.wt), c.Path(built.given)
	parent := filepath.Dir(t.TempDir())
	for _, p := range []string{built.env.Root, built.origin, built.clone, built.given} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("the original %s is still there", p)
		}
	}
	if c.Path(built.env.Root) != c.Env.Root || filepath.Dir(wt) != c.Env.Root {
		t.Errorf("root %s and worktree %s, want them at %s", c.Path(built.env.Root), wt, c.Env.Root)
	}
	// A path keeps its form: with the symlink, or resolved.
	if !within(given, parent) || !within(clone, resolve(t, parent)) {
		t.Errorf("%s and %s aren't in %s", given, clone, parent)
	}
	got, err := os.ReadFile(filepath.Join(given, "paths"))
	if want := strings.Join([]string{given, resolve(t, given), os.Getenv(fakegh.EnvDir)}, "\n"); err != nil || string(got) != want {
		t.Errorf("paths %q, want %q; %v", got, want, err)
	}
	if got, err := os.ReadFile(c.Env.ConfigFile); err != nil || string(got) != "path = \""+clone+"\"\n" {
		t.Errorf("config %q, %v", got, err)
	}

	if got := Git(t, clone, "remote", "get-url", "origin"); got != origin {
		t.Errorf("the clone's origin is %s, want %s", got, origin)
	}
	if got := Git(t, clone, "worktree", "list", "--porcelain"); !strings.Contains(got, "worktree "+clone+"\n") || !strings.Contains(got, "worktree "+wt+"\n") {
		t.Errorf("worktrees:\n%s", got)
	}
	for _, dir := range []string{clone, wt} {
		if got := Git(t, dir, "status", "--porcelain"); got != "" {
			t.Errorf("%s isn't clean:\n%s", dir, got)
		}
		Git(t, dir, "fsck", "--strict")
	}
	// The second copy has none of what the first one did.
	if got := Git(t, wt, "log", "--format=%s", "main..topic"); got != "Topic" {
		t.Errorf("topic has %q", got)
	}
	head := Commit(t, wt, "more.txt", "x\n", "More")
	c.Hub.Push(wt, "topic")
	c.Hub.Edit(1, func(pr *fakegh.PR) {
		if pr.Origin != origin || pr.Head != head {
			t.Errorf("the PR has origin %s and head %s, want %s and %s", pr.Origin, pr.Head, origin, head)
		}
	})
}

func TestTemplateCopiesAll(t *testing.T) {
	var template Template[*builtRepo]
	var left map[string]treeEntry
	for _, name := range []string{"first", "second"} {
		t.Run(name, func(t *testing.T) {
			built, c := template.Copy(t, func() *builtRepo {
				b := buildRepo(t)
				NoProfile(t, b.env)
				Git(t, b.env.Root, "config", "--global", "alias.a", "!"+b.clone+"/a")
				left = tempTree(t, b.env)
				return b
			})
			want := map[string]treeEntry{}
			for path, e := range left {
				if !isBinary(e.data) {
					e.data = []byte(c.Path(string(e.data)))
				}
				if to := c.Path(path); to != path { // not a temp dir from before the build
					want[to] = e
				}
			}
			if _, ok := want[c.Env.GitConfig]; !ok || c.Path(built.env.Root) != c.Env.Root {
				t.Errorf("no git config in the build's tree at %s", built.env.Root)
			}
			got := tempTree(t, c.Env)
			for path, e := range want {
				switch copied, ok := got[path]; {
				case !ok:
					t.Errorf("%s (%v) is missing in the copy", path, e.mode)
				case copied.mode != e.mode:
					t.Errorf("%s: mode %v in the copy, want %v", path, copied.mode, e.mode)
				case !bytes.Equal(copied.data, e.data):
					t.Errorf("%s: %q in the copy, want %q", path, copied.data, e.data)
				}
			}
			for path, e := range got {
				if _, ok := want[path]; !ok && filepath.Dir(path) != filepath.Dir(c.Env.Root) {
					t.Errorf("%s (%v) is only in the copy", path, e.mode)
				}
			}
		})
	}
}

// tempTree returns what's in the temp dirs of the test that e is from, by path, without
// what's on PATH.
func tempTree(t *testing.T, e *Environment) map[string]treeEntry {
	t.Helper()
	var onPath []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir, err := filepath.EvalSymlinks(dir); err == nil {
			onPath = append(onPath, dir)
		}
	}
	parent := filepath.Dir(e.Root)
	tree := map[string]treeEntry{}
	for _, entry := range readTree(t, parent) {
		path := filepath.Join(parent, entry.path)
		if path != parent && !slices.ContainsFunc(onPath, func(dir string) bool { return within(path, dir) }) {
			entry.path = ""
			tree[path] = entry
		}
	}
	return tree
}

func TestTemplateCheckPaths(t *testing.T) {
	const name = "TestX_a_&_b123"
	root := templateRoot{dir: forms{"/var/T/" + name + "/002", "/private/var/T/" + name + "/002"}}
	for path, tc := range map[string]struct {
		data string
		ok   bool
	}{
		"given":              {"at /var/T/" + name + "/002/app\n", true},
		"resolved":           {"at /private/var/T/" + name + "/002/app\n", true},
		"none":               {"\x00 binary, without a path", true},
		"binary":             {"\x00/var/T/" + name + "/002/app", false},
		"third form":         {"/mnt/T/" + name + "/002/app\n", false},
		"parent":             {"/var/T/" + name + "\n", false},
		"escaped":            {`"/var/T/TestX_a_\u0026_b123/002/app"`, false},
		"of/" + name + "/it": {"", false},
	} {
		r := root
		r.tree = []treeEntry{{path: path, data: []byte(tc.data)}}
		err := checkPaths(name, []templateRoot{r})
		if (err == nil) != tc.ok || err != nil && !strings.Contains(err.Error(), filepath.Join(root.dir.given, path)) {
			t.Errorf("%s: %v", path, err)
		}
	}
}

// failing records a test's failure, and panics instead of ending the test.
type failing struct {
	testing.TB
	message string
}

func (f *failing) Fatal(args ...any) {
	f.message = fmt.Sprint(args...)
	panic(f)
}

// failure returns what do fails the test with.
func failure(t *testing.T, do func(t testing.TB)) (message string) {
	t.Helper()
	f := &failing{TB: t}
	defer func() {
		if r := recover(); r != nil && r != any(f) {
			panic(r)
		}
		message = f.message
	}()
	do(f)
	return ""
}

func TestTemplateRefuses(t *testing.T) {
	for want, write := range map[string]func(root string) error{
		"index would keep a path": func(root string) error {
			return os.WriteFile(filepath.Join(root, "index"), []byte("\x00"+root), 0o644)
		},
		"link is neither a file nor a folder": func(root string) error { return os.Symlink(root, filepath.Join(root, "link")) },
	} {
		t.Run(want, func(t *testing.T) {
			var template Template[string]
			message := failure(t, func(tb testing.TB) {
				template.Copy(tb, func() string {
					if err := write(Env(t).Root); err != nil {
						t.Error(err)
					}
					return ""
				})
			})
			if !strings.Contains(message, want) {
				t.Errorf("failed with %q", message)
			}
			if template.roots != nil {
				t.Error("the template counts as built")
			}
		})
	}
}

func TestTemplateRefusesName(t *testing.T) {
	var template Template[string]
	copied := func(t testing.TB) { template.Copy(t, func() string { return Env(t).Root }) }
	t.Run("fine", func(t *testing.T) { copied(t) })
	for _, name := range []string{"a&b", "a#b", "fine"} { // the last one becomes fine#01
		t.Run(name, func(t *testing.T) {
			if message := failure(t, copied); !strings.Contains(message, "rename the test") {
				t.Errorf("failed with %q", message)
			}
		})
	}
}
