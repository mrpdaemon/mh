package task

import (
	"context"
	"fmt"
	"io"
	"path/filepath"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/initrun"
	"github.com/mrpdaemon/mh/internal/repo"
)

// InitLogPath returns the init log for the worktree folder dir in taskDir.
func InitLogPath(taskDir, dir string) string {
	return filepath.Join(taskDir, MetaDir, "init-"+dir+".log")
}

// RunInit re-runs init for the task worktree containing dir (`mh repo init`).
func RunInit(ctx context.Context, c *config.Config, dir string, stdin io.Reader, out io.Writer) error {
	refuse := func(format string, a ...any) error {
		return fmt.Errorf(format+" (nothing was changed)", a...)
	}
	top, err := gitx.TopLevel(ctx, dir)
	if err != nil {
		return refuse("%s is not inside a git worktree", dir)
	}
	if top, err = filepath.EvalSymlinks(top); err != nil {
		return err
	}
	taskDir, ok, err := Containing(c.Paths.TasksDir, top)
	if err != nil {
		return err
	}
	if !ok {
		return refuse("%s is not inside a task folder under %s", top, c.Paths.TasksDir)
	}
	if filepath.Dir(top) != taskDir {
		return refuse("%s is not a worktree directly inside task folder %s", top, taskDir)
	}
	if !IsManaged(taskDir) {
		return refuse("%s isn't managed by mh (no %s); mh repo init only runs in tasks made with mh task new",
			taskDir, filepath.Join(MetaDir, FileName))
	}
	tf, err := Load(taskDir)
	if err != nil {
		return err
	}
	if err := CheckCommand(&Entry{Name: filepath.Base(taskDir), Dir: taskDir, File: tf}, "mh repo init"); err != nil {
		return err
	}
	common, err := gitx.CommonDir(ctx, top)
	if err != nil {
		return err
	}
	main := filepath.Dir(common)
	name, ok := repo.ByPath(c, main)
	if !ok {
		return refuse("%s is a worktree of %s, which isn't a registered repo; add it with mh repo add %s", top, main, main)
	}
	s, err := initrun.NewSpec(c, name, top)
	if err != nil {
		return err
	}
	s.Task, s.TaskDir, s.Log = tf.FullName, taskDir, InitLogPath(taskDir, filepath.Base(top))
	s.Stdin, s.Out = stdin, out
	return initrun.Run(ctx, s)
}
