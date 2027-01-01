package testutil

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/fakegh"
)

// Template is a fixture that many tests of a package need. The first test that
// asks for it builds it, and every test gets a copy with its own paths, which
// takes no processes.
type Template[T any] struct {
	value T
	roots []templateRoot // nil until it's built
}

// templateRoot is one of the temp dirs that the build made.
type templateRoot struct {
	kind rootKind
	dir  forms
	tree []treeEntry
}

type rootKind int

const (
	otherRoot rootKind = iota
	envRoot            // Environment.Root
	hubRoot            // the fake gh's state
)

// forms is a temp dir's path as t.TempDir gives it and with symlinks resolved. On
// macOS they differ: /var/folders/... and /private/var/folders/...
type forms struct{ given, resolved string }

func formsOf(t testing.TB, dir string) forms {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return forms{dir, resolved}
}

// Copy is what a test gets along with a Template's value.
type Copy struct {
	Env   *Environment
	Hub   *fakegh.Hub // nil if the build didn't call FakeGH
	paths *strings.Replacer
}

// Path returns where the copy has a path of the Template's value.
func (c *Copy) Path(p string) string { return c.paths.Replace(p) }

// Copy returns the value that build returned, which all tests share, and the
// test's copy of the files behind it. The caller clones the value and passes its
// paths through Copy.Path.
//
// The build has to call Env, can call FakeGH, and may change nothing else outside
// the temp dirs that it makes, such as variables. What it does to Env's files is in
// the copies too, but another SetProfile in a test starts from Env's default
// profile, not from the one that the build set.
//
// Files may contain paths of the temp dirs only as plain text, and absolute: a copy
// has the dirs in other places relative to each other. Most other paths fail the
// test that builds, but not relative ones, or ones in compressed files such as git's
// objects.
func (p *Template[T]) Copy(t testing.TB, build func() T) (T, *Copy) {
	t.Helper()
	rest := formsOf(t, t.TempDir())
	parent := filepath.Dir(rest.given) // of all temp dirs of this test
	// git's config and JSON escape these, so a path with one can't be replaced as it is.
	if name := filepath.Base(parent); strings.ContainsAny(name, "#&") {
		t.Fatal("testutil.Template: rename the test, so that its temp folder " + name + " has no # or & in its name; Go adds a #01 to a subtest whose name isn't unique, and #00 to one without a name")
	}
	if p.roots == nil {
		p.build(t, parent, build)
	}
	c := &Copy{Env: Env(t)}
	emptyEnv(t, c.Env)
	to := map[rootKind]forms{}
	// Env only has the resolved form of its folder.
	to[envRoot] = forms{filepath.Join(parent, filepath.Base(c.Env.Root)), c.Env.Root}
	if slices.ContainsFunc(p.roots, func(r templateRoot) bool { return r.kind == hubRoot }) {
		c.Hub = FakeGH(t)
		to[hubRoot] = formsOf(t, os.Getenv(fakegh.EnvDir))
	}
	var pairs []string
	dirs := make([]string, len(p.roots))
	for i, r := range p.roots {
		dir, ok := to[r.kind]
		if !ok {
			name := filepath.Base(r.dir.given)
			dir = forms{filepath.Join(rest.given, name), filepath.Join(rest.resolved, name)}
		}
		dirs[i] = dir.resolved
		pairs = append(pairs, r.dir.resolved, dir.resolved, r.dir.given, dir.given)
	}
	c.paths = strings.NewReplacer(pairs...)
	for i, r := range p.roots {
		writeTree(t, dirs[i], r.tree, c.Path)
	}
	return p.value, c
}

// emptyEnv removes what Env wrote, except for the guards, since the build may have
// deleted some of it.
func emptyEnv(t testing.TB, e *Environment) {
	t.Helper()
	for _, name := range dirNames(t, e.Root) {
		if name == guardDir {
			continue
		}
		if err := os.RemoveAll(filepath.Join(e.Root, name)); err != nil {
			t.Fatal(err)
		}
	}
}

// build runs build and moves the temp dirs that it makes in parent into memory.
func (p *Template[T]) build(t testing.TB, parent string, build func() T) {
	t.Helper()
	before := dirNames(t, parent)
	value := build()
	var roots []templateRoot
	for _, name := range dirNames(t, parent) {
		if !slices.Contains(before, name) {
			roots = append(roots, templateRoot{dir: formsOf(t, filepath.Join(parent, name))})
		}
	}
	env, hub := os.Getenv("GIT_CONFIG_GLOBAL"), os.Getenv(fakegh.EnvDir)
	var skip []string // the guards and the fake gh, which Env and FakeGH write for each copy
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir != "" {
			skip = append(skip, dir)
		}
	}
	for i := range roots {
		r := &roots[i]
		switch {
		case r.dir.resolved == filepath.Dir(env):
			r.kind = envRoot
		case r.dir.given == filepath.Clean(hub):
			r.kind = hubRoot
		}
		r.tree = slices.DeleteFunc(readTree(t, r.dir.resolved), func(e treeEntry) bool {
			return slices.ContainsFunc(skip, func(s string) bool {
				return within(filepath.Join(r.dir.resolved, e.path), s) || within(filepath.Join(r.dir.given, e.path), s)
			})
		})
	}
	if !slices.ContainsFunc(roots, func(r templateRoot) bool { return r.kind == envRoot }) {
		t.Fatal("testutil.Template: the build has to call Env")
	}
	if err := checkPaths(filepath.Base(parent), roots); err != nil {
		t.Fatal(err)
	}
	// Later tests won't have them either.
	for _, r := range roots {
		if err := os.RemoveAll(r.dir.given); err != nil {
			t.Fatal(err)
		}
	}
	p.value, p.roots = value, roots
}

// checkPaths returns an error for each file that would still have a path of the
// build in a copy: in a form that isn't rewritten, or in a binary file. It looks for
// the end of the build's temp folder's name, which no escaping changes.
func checkPaths(name string, roots []templateRoot) error {
	mark := regexp.MustCompile(`[0-9A-Za-z]+$`).FindString(name)
	if mark == "" {
		return fmt.Errorf("testutil.Template: can't tell paths in %q", name)
	}
	var pairs []string
	for _, r := range roots {
		pairs = append(pairs, r.dir.resolved, "", r.dir.given, "")
	}
	known := strings.NewReplacer(pairs...)
	var errs []error
	for _, r := range roots {
		for _, e := range r.tree {
			data := string(e.data)
			if !isBinary(e.data) {
				data = known.Replace(data)
			}
			if strings.Contains(e.path, mark) || strings.Contains(data, mark) {
				errs = append(errs, fmt.Errorf("testutil.Template: a copy of %s would keep a path of the original", filepath.Join(r.dir.given, e.path)))
			}
		}
	}
	return errors.Join(errs...)
}

func isBinary(data []byte) bool { return bytes.IndexByte(data, 0) >= 0 }

// within reports whether path is dir or in it.
func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

func dirNames(t testing.TB, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}
