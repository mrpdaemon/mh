package agentrun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/task"
)

// findWorktree returns the folder name of the task's worktree at path. Its error
// completes "--worktree <path>".
func findWorktree(taskDir, path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", errors.New("doesn't exist")
	}
	dirs := worktreeDirs(taskDir)
	for _, d := range dirs {
		// Either path may go through a symlink to the task folder.
		if other, err := os.Stat(filepath.Join(taskDir, d)); err == nil && os.SameFile(fi, other) {
			return d, nil
		}
	}
	if len(dirs) == 0 {
		return "", errors.New("isn't one of the task's worktrees; it has none")
	}
	return "", fmt.Errorf("isn't one of the task's worktrees: %s", strings.Join(dirs, ", "))
}

// lockWorktree keeps other builder processes out of the worktree until unlock,
// or until mh dies. For other roles it does nothing.
func (r *run) lockWorktree() (unlock func(), err error) {
	if r.worktree == "" {
		return func() {}, nil
	}
	if err := os.MkdirAll(runsDir(r.taskDir), 0o755); err != nil {
		return nil, err
	}
	lock, ok, err := fsx.TryLock(task.BuilderLockPath(r.taskDir, r.worktree))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("another builder is running in worktree %s; wait for it to end, or use another worktree", r.worktree)
	}
	return func() { _ = lock.Close() }, nil
}

// checkWork records the commits that a builder added to its worktree, and warns
// about anything it left there that needs a look.
func (r *run) checkWork(ctx context.Context, o *Outcome, rec *Record, before, after worktreeState) {
	warn := func(format string, a ...any) { o.Warnings = append(o.Warnings, fmt.Sprintf(format, a...)) }
	for _, s := range []worktreeState{before, after} {
		if s.unreadable != "" {
			warn("can't tell what the builder did in %s: %s", r.worktree, s.unreadable)
			return
		}
	}
	if after.dirty {
		warn("uncommitted changes in %s after the run", r.worktree)
	}
	dir := filepath.Join(r.taskDir, r.worktree)
	kept, err := gitx.IsAncestor(ctx, dir, before.head, after.head)
	if err == nil {
		o.Commits, err = gitx.Log(ctx, dir, before.head, after.head)
	}
	if err != nil {
		warn("can't list the builder's commits: %v", err)
		return
	}
	if !kept {
		warn("history was rewritten in %s: its HEAD no longer contains %s, where the run started", r.worktree, short(before.head))
	}
	n := len(o.Commits)
	rec.Commits, o.CommitsKnown = &n, true
}
