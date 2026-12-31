package task

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeTaskFile(t *testing.T, taskDir, content string) {
	t.Helper()
	mkdir(t, filepath.Join(taskDir, MetaDir))
	if err := os.WriteFile(FilePath(taskDir), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	writeTaskFile(t, dir, `schema = 1
name = "fix-foo"
created = 2026-12-20T10:00:00Z
playbook = "coordinated"
issues = ["ABC-12"]
source = "ABC-12"

[[worktrees]]
dir = "mh"
repo = "mh"
branch = "fix-foo"
base = "origin/main"
base_sha = "4f1c"
created = 2026-12-20T10:00:05Z
`)
	if !IsManaged(dir) {
		t.Error("IsManaged = false")
	}
	f, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if f.FullName != "fix-foo" || len(f.Worktrees) != 1 || f.Worktrees[0].BaseSHA != "4f1c" || f.Issues[0] != "ABC-12" {
		t.Errorf("loaded %+v", f)
	}

	writeTaskFile(t, dir, "schema = 5\nname = \"x\"\n")
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "schema 5") {
		t.Errorf("newer schema: %v", err)
	}
	if IsManaged(t.TempDir()) {
		t.Error("empty dir is managed")
	}
}

func TestContaining(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tasks := filepath.Join(root, "tasks")
	deep := filepath.Join(tasks, "fix-foo", "mh", "sub")
	mkdir(t, deep)
	mkdir(t, filepath.Join(tasks, ArchivedDir, "old", "mh"))
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(tasks, "fix-foo"), link); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(tasks, "fix-foo")
	for _, dir := range []string{deep, want, filepath.Join(link, "mh")} {
		got, ok, err := Containing(tasks, dir)
		if err != nil || !ok || got != want {
			t.Errorf("Containing(%s) = %q, %v, %v; want %q", dir, got, ok, err, want)
		}
	}
	for _, dir := range []string{tasks, root, filepath.Join(tasks, ArchivedDir, "old", "mh")} {
		if got, ok, err := Containing(tasks, dir); err != nil || ok {
			t.Errorf("Containing(%s) = %q, %v, %v; want none", dir, got, ok, err)
		}
	}
	if _, ok, err := Containing(filepath.Join(root, "missing"), deep); err != nil || ok {
		t.Errorf("missing tasks_dir: %v, %v", ok, err)
	}
}

func TestWorktreeExtra(t *testing.T) {
	for dir, want := range map[string]bool{"app": false, "app-step": true, "../app-step": false, "": false} {
		if got := (Worktree{Dir: dir, Repo: "app"}).Extra(); got != want {
			t.Errorf("Extra() of %q = %v, want %v", dir, got, want)
		}
	}
}

func TestTryLocked(t *testing.T) {
	dir := t.TempDir()
	calls := 0
	try := func(within func()) (ran bool, err error) {
		return TryLocked(dir, func() error {
			calls++
			within()
			return errors.New("from fn")
		})
	}
	if ran, err := try(func() {}); ran || err == nil {
		t.Errorf("unmanaged: ran %v, %v", ran, err)
	}
	if _, err := os.Stat(filepath.Join(dir, MetaDir)); !os.IsNotExist(err) {
		t.Errorf("it created %s: %v", MetaDir, err)
	}
	if err := os.Mkdir(filepath.Join(dir, MetaDir), 0o755); err != nil {
		t.Fatal(err)
	}
	ran, err := try(func() {
		if ran, err := try(func() {}); ran || err != nil {
			t.Errorf("while it's held: ran %v, %v", ran, err)
		}
	})
	if !ran || err == nil || err.Error() != "from fn" || calls != 1 {
		t.Errorf("ran %v, %v, %d calls", ran, err, calls)
	}
}
