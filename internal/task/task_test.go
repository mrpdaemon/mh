package task

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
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

	writeTaskFile(t, dir, "schema = 6\nname = \"x\"\n")
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "schema 6") {
		t.Errorf("newer schema: %v", err)
	}
	if IsManaged(t.TempDir()) {
		t.Error("empty dir is managed")
	}
}

func TestType(t *testing.T) {
	survey := tasktypetest.Register(t)
	const rest = "[roles.coordinator]\nharness = \"claude-code\"\n"
	for _, tc := range []struct {
		content  string
		want     *tasktype.Type // nil for an unknown type
		loadFail bool           // for another reason
	}{
		{"schema = 5\ntype = \"development\"\n" + rest, tasktype.Development, false},
		{"schema = 5\ntype = \"survey\"\n" + rest, survey, false},
		{"schema = 5\n" + rest, tasktype.Development, false},
		{"schema = 5\ntype = \"\"\n" + rest, tasktype.Development, false},
		{"schema = 4\n" + rest, tasktype.Development, false},
		{"schema = 4\ntype = \"survey\"\n" + rest, tasktype.Development, false},
		{"schema = 1\n", tasktype.Development, false},
		{"schema = 5\ntype = \"audit\"\n" + rest, nil, false},
		{"schema = 5\ntype = \"audit\"\nname = 7\n", nil, true},
		{"schema = 6\ntype = \"audit\"\n" + rest, nil, true},
		{"schema = 6\ntype = \"survey\"\n" + rest, survey, true},
		{"schema = 5\ntype = \"survey\"\n[roles.nope]\nharness = \"x\"\n", survey, true},
		{"schema = 5\ntype = 7\n" + rest, tasktype.Development, true},
		{"not toml [", tasktype.Development, true},
	} {
		dir := t.TempDir()
		writeTaskFile(t, dir, tc.content)
		unknown := FilePath(dir) + ` has the unknown type "audit"; this mh knows: development, review, survey`

		f, err := Load(dir)
		switch {
		case tc.loadFail:
			if err == nil {
				t.Errorf("%q: loaded", tc.content)
			}
		case tc.want == nil:
			if err == nil || err.Error() != unknown {
				t.Errorf("%q: Load: %v, want %s", tc.content, err, unknown)
			}
		case err != nil || f.TaskType() != tc.want || f.Type != tc.want.Name:
			t.Errorf("%q: loaded %+v, %v", tc.content, f, err)
		}

		e, _ := entryAt(dir)
		for what, typeOf := range map[string]func() (*tasktype.Type, error){"TypeOf": func() (*tasktype.Type, error) { return TypeOf(dir) }, "Entry.Type": e.Type} {
			got, err := typeOf()
			if tc.want == nil && (err == nil || err.Error() != unknown) || tc.want != nil && (err != nil || got != tc.want) {
				t.Errorf("%q: %s: %v, %v", tc.content, what, got, err)
			}
		}
	}

	if got, err := TypeOf(t.TempDir()); err != nil || got != tasktype.Development {
		t.Errorf("no task.toml: %v, %v", got, err)
	}
}

func TestTypeWritten(t *testing.T) {
	dir := t.TempDir()
	writeTaskFile(t, dir, "schema = 4\nname = \"x\"\n[roles.coordinator]\nharness = \"claude-code\"\n")
	if err := Update(dir, func(*File) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(FilePath(dir)); err != nil || !strings.HasPrefix(string(b), "schema = 5\ntype = \"development\"\n") {
		t.Errorf("%v:\n%s", err, b)
	}

	const unknown = "schema = 5\ntype = \"audit\"\nname = \"x\"\n"
	writeTaskFile(t, dir, unknown)
	if err := Update(dir, func(*File) error { return nil }); err == nil {
		t.Error("changed a task whose type is unknown")
	}
	if b, err := os.ReadFile(FilePath(dir)); err != nil || string(b) != unknown {
		t.Errorf("after the refusal, %v:\n%s", err, b)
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

func TestExtra(t *testing.T) {
	for dir, want := range map[string]bool{"app": false, "app-step": true, "../app-step": false, "": false} {
		w := Worktree{Dir: dir, Repo: "app"}
		if got := (&File{}).Extra(w); got != want {
			t.Errorf("%q: %v, want %v", dir, got, want)
		}
		if (&File{Type: tasktype.Review.Name}).Extra(w) {
			t.Errorf("%q is an extra worktree of a review", dir)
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
