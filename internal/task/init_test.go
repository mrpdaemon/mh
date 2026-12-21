package task

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/initrun"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRunInit(t *testing.T) {
	e := testutil.Env(t)
	// tasks_dir is reached through a symlink, as on a symlinked mount.
	realTasks := filepath.Join(e.Root, "real-tasks")
	mkdir(t, realTasks)
	tasks := filepath.Join(e.Root, "tasks")
	if err := os.Symlink(realTasks, tasks); err != nil {
		t.Fatal(err)
	}
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	main := testutil.Clone(t, testutil.Origin(t))
	reposFile := filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "repos.toml")
	writeFile(t, reposFile, "[repos.app]\npath = \""+main+"\"\ninit = [\"echo task=$MH_TASK > init-ran\"]\n")
	taskDir := filepath.Join(realTasks, "fix-foo")
	wt := filepath.Join(taskDir, "app")
	testutil.Git(t, main, "worktree", "add", "--quiet", "-b", "fix-foo", wt, "origin/main")
	sub := filepath.Join(wt, "sub")
	writeFile(t, filepath.Join(sub, "x"), "")
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	c := l.Config

	var out bytes.Buffer
	err = RunInit(context.Background(), c, sub, nil, &out)
	if err == nil || !strings.Contains(err.Error(), "isn't managed by mh") || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("unmanaged task: %v", err)
	}

	writeFile(t, FilePath(taskDir), "schema = 1\nname = \"fix-foo\"\nfull_name = \"fix-foo\"\n")
	// Reached through the tasks_dir symlink too.
	if err := RunInit(context.Background(), c, filepath.Join(tasks, "fix-foo", "app", "sub"), nil, &out); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(wt, "init-ran")); err != nil || string(b) != "task=fix-foo\n" {
		t.Errorf("init-ran: %q, %v", b, err)
	}
	if _, err := os.Stat(InitLogPath(taskDir, "app")); err != nil {
		t.Errorf("no log: %v", err)
	}

	c.Repos["app"].Init = []string{"exit 1"}
	var ie *initrun.Error
	if err := RunInit(context.Background(), c, wt, nil, &out); !errors.As(err, &ie) {
		t.Errorf("failing init: %v", err)
	}

	for _, tc := range []struct{ dir, want string }{
		{main, "not inside a task folder"},
		{e.Root, "not inside a git worktree"},
	} {
		if err := RunInit(context.Background(), c, tc.dir, nil, &out); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Init(%s) = %v, want %q", tc.dir, err, tc.want)
		}
	}

	delete(c.Repos, "app")
	if err := RunInit(context.Background(), c, wt, nil, &out); err == nil || !strings.Contains(err.Error(), "isn't a registered repo") {
		t.Errorf("unregistered: %v", err)
	}

	nested := filepath.Join(taskDir, "deeper", "app2")
	testutil.Git(t, main, "worktree", "add", "--quiet", "-b", "other", nested, "origin/main")
	if err := RunInit(context.Background(), c, nested, nil, &out); err == nil || !strings.Contains(err.Error(), "not a worktree directly inside") {
		t.Errorf("nested: %v", err)
	}
}
