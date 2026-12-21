package task

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestResolve(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	main := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+main+"\"\n")

	writeFile(t, FilePath(filepath.Join(tasks, "fix-foo")),
		"schema = 1\nname = \"fix-foo\"\nissues = [\"ABC-12\"]\n[[worktrees]]\ndir = \"app\"\nrepo = \"app\"\nbranch = \"fix-foo\"\n")
	writeFile(t, FilePath(filepath.Join(tasks, "other")), "schema = 1\nname = \"other\"\nissues = [\"ABC-7\"]\n")
	writeFile(t, FilePath(filepath.Join(tasks, "dup")), "schema = 1\nname = \"dup\"\nissues = [\"abc-7\"]\n")
	// A v2-style task: a worktree but no .mh/, found by its abc-99- prefix.
	legacy := filepath.Join(tasks, "abc-99-legacy")
	mkdir(t, legacy)
	testutil.Git(t, main, "worktree", "add", "--quiet", "-b", "legacy", filepath.Join(legacy, "app"), "origin/main")
	mkdir(t, filepath.Join(tasks, "not-a-task"))
	writeFile(t, FilePath(filepath.Join(tasks, ArchivedDir, "fix-foo")), "schema = 1\nname = \"fix-foo\"\n")

	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	c := l.Config

	entries, err := List(tasks)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
	}
	if got := fmtList(names); got != "abc-99-legacy dup fix-foo other" {
		t.Errorf("List = %s", got)
	}

	inFoo := filepath.Join(tasks, "fix-foo", "notes")
	mkdir(t, inFoo)
	for _, tc := range []struct {
		name, hint, cwd string
		status, cwdTask string
		matches         string
	}{
		{"name", "fix-foo", "", Found, "", "fix-foo"},
		{"issue", "abc-12", "", Found, "", "fix-foo"},
		{"issue in two tasks", "ABC-7", "", Ambiguous, "", "dup other"},
		{"folder prefix", "ABC-99", "", Found, "", "abc-99-legacy"},
		{"cwd", "", inFoo, Found, "fix-foo", "fix-foo"},
		{"hint agrees with cwd", "ABC-12", inFoo, Found, "fix-foo", "fix-foo"},
		{"hint conflicts with cwd", "other", inFoo, Conflict, "fix-foo", "other"},
		{"unknown hint falls back to cwd", "nope", inFoo, Found, "fix-foo", "fix-foo"},
		{"nothing", "nope", e.Root, None, "", ""},
		{"archived isn't active", "", filepath.Join(tasks, ArchivedDir, "fix-foo"), None, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := Resolve(context.Background(), c, tc.hint, tc.cwd)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, m := range r.Matches {
				got = append(got, m.Name)
			}
			if r.Status != tc.status || r.CwdTask != tc.cwdTask || fmtList(got) != tc.matches {
				t.Errorf("Resolve(%q, %q) = %s, cwd_task %q, matches %q; want %s, %q, %q",
					tc.hint, tc.cwd, r.Status, r.CwdTask, fmtList(got), tc.status, tc.cwdTask, tc.matches)
			}
		})
	}

	r, err := Resolve(context.Background(), c, "fix-foo", "")
	if err != nil {
		t.Fatal(err)
	}
	if w := r.Matches[0].Worktrees; len(w) != 1 || w[0].Path != filepath.Join(tasks, "fix-foo", "app") || w[0].Branch != "fix-foo" {
		t.Errorf("managed worktrees %+v", w)
	}
	r, err = Resolve(context.Background(), c, "abc-99-legacy", "")
	if err != nil {
		t.Fatal(err)
	}
	if w := r.Matches[0].Worktrees; len(w) != 1 || w[0].Repo != "app" || w[0].Branch != "legacy" || r.Matches[0].Entry.Managed() {
		t.Errorf("unmanaged worktrees %+v", w)
	}

	r, err = ResolveDir(context.Background(), c, filepath.Join(tasks, "fix-foo"))
	if err != nil || r.Status != Found || r.Matches[0].Name != "fix-foo" {
		t.Errorf("ResolveDir: %+v, %v", r, err)
	}
	if _, err := ResolveDir(context.Background(), c, filepath.Join(tasks, "not-a-task")); err == nil {
		t.Error("ResolveDir accepted a plain folder")
	}

	// .mh/ without task.toml is a managed task with an error, not a v2 task.
	mkdir(t, filepath.Join(tasks, "half", MetaDir))
	r, err = Resolve(context.Background(), c, "half", "")
	if err != nil || r.Status != Found || r.Matches[0].Entry.Err == nil || !r.Matches[0].Entry.Managed() {
		t.Errorf("half-made task: %+v, %v", r, err)
	}

	if entries, err := List(filepath.Join(e.Root, "missing")); err != nil || entries != nil {
		t.Errorf("missing tasks_dir: %v, %v", entries, err)
	}
}

func fmtList(s []string) string { return strings.Join(s, " ") }
