// Package terminal is the terminal runner (design §10.2): mh execs into the
// agent command in the task folder.
package terminal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"syscall"

	"github.com/mrpdaemon/mh/internal/runner"
)

type Runner struct {
	// Exec replaces the process with argv run in dir; nil means chdir and
	// syscall.Exec. Tests swap it.
	Exec func(dir, argv0 string, argv, env []string) error
	// DebugOut receives the agent command when MH_DEBUG=1.
	DebugOut io.Writer
}

func (r *Runner) Name() string { return "terminal" }

// LookUp returns the path of the program that Open runs for the agent command argv.
func LookUp(argv []string) (string, error) {
	if len(argv) == 0 {
		return "", errors.New("no agent command")
	}
	return exec.LookPath(argv[0])
}

// Open execs the agent command and only returns on failure.
func (r *Runner) Open(_ context.Context, s runner.SessionSpec) (runner.Handle, error) {
	path, err := LookUp(s.AgentCommand)
	if err != nil {
		return runner.Handle{}, err
	}
	argv := s.AgentCommand
	if len(s.AgentWrapper) > 0 {
		argv = slices.Concat(s.AgentWrapper, argv)
		if path, err = LookUp(argv); err != nil {
			return runner.Handle{}, err
		}
	}
	env := runner.Environ(runner.Unset(runner.Outside(), s.AgentUnset), s.Env, s.AgentEnv)
	if os.Getenv("MH_DEBUG") == "1" && r.DebugOut != nil {
		fmt.Fprintln(r.DebugOut, "+ "+runner.Quote(argv))
	}
	execFn := r.Exec
	if execFn == nil {
		execFn = execIn
	}
	return runner.Handle{}, execFn(s.TaskDir, path, argv, env)
}

func execIn(dir, argv0 string, argv, env []string) error {
	if err := os.Chdir(dir); err != nil {
		return err
	}
	return syscall.Exec(argv0, argv, env)
}

func (r *Runner) Find(context.Context, string, string) (runner.Handle, bool, error) {
	return runner.Handle{}, false, nil
}

func (r *Runner) FindPane(context.Context, string) (runner.Handle, bool, error) {
	return runner.Handle{}, false, nil
}

func (r *Runner) Relaunch(context.Context, runner.Handle, string, func() (runner.SessionSpec, error)) (runner.Relaunched, error) {
	return runner.Relaunched{}, errors.New("the terminal runner has no windows to relaunch in")
}

func (r *Runner) Focus(context.Context, runner.Handle) error { return nil }

func (r *Runner) Close(context.Context, runner.Handle) error { return nil }
