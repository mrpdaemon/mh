package launch

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/task"
)

// TreeCommand is the subcommand of mh internal that runs ExecInTree.
const TreeCommand = "task-env"

// treeWrapper returns the command in front of a session's own that sets its environment.
// The launcher can't do that: a tmux pane that's reused keeps the environment it has, and mh
// doesn't know which GIT_CONFIG_* entries are in it.
func treeWrapper(taskDir string) ([]string, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("can't block pushes in the session: %w", err)
	}
	return []string{self, "internal", TreeCommand, taskDir, "--"}, nil
}

// checkTree returns why ExecInTree would fail for the task, so that mh can say it before it
// opens a window. Which entries the environment there has doesn't matter for that.
func checkTree(ctx context.Context, c *config.Config, taskDir string) error {
	_, err := gates.TreeEnv(ctx, c, taskDir, nil)
	return err
}

// CheckTree returns what would keep Coordinator from starting a session in the task's
// worktrees, whose record is f. It writes nothing, and there's none for a task whose
// worktrees are its own.
func CheckTree(ctx context.Context, c *config.Config, taskDir string, f *task.File) error {
	if !gates.Untrusted(f) {
		return nil
	}
	return checkTree(ctx, c, taskDir)
}

// ExecInTree replaces mh with argv, in the environment of gates.TreeEnv. It only returns
// on failure.
func ExecInTree(ctx context.Context, c *config.Config, taskDir string, argv []string) error {
	env, err := gates.TreeEnv(ctx, c, taskDir, os.Environ())
	if err != nil {
		return err
	}
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return err
	}
	return syscall.Exec(path, argv, env)
}
