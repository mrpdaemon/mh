package cli

import (
	"errors"
	"fmt"
	"os/exec"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/launch"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/runner/terminal"
	"github.com/mrpdaemon/mh/internal/runner/tmux"
	"github.com/mrpdaemon/mh/internal/session"
)

// terminalExec replaces the process for the terminal runner; tests swap it.
var terminalExec func(dir, argv0 string, argv, env []string) error

func newRunner(cmd *cobra.Command, c *config.Config) runner.Runner {
	if c.Runner.InTerminal() {
		return newTerminalRunner(cmd)
	}
	return newTmuxRunner(cmd, c)
}

func newTerminalRunner(cmd *cobra.Command) *terminal.Runner {
	return &terminal.Runner{Exec: terminalExec, DebugOut: cmd.ErrOrStderr()}
}

func newTmuxRunner(cmd *cobra.Command, c *config.Config) *tmux.Runner {
	return &tmux.Runner{Socket: c.Runner.TmuxSocket, Out: cmd.OutOrStdout(), DebugOut: cmd.ErrOrStderr()}
}

// refusedError says why mh starts no coordinator and what the user can do about
// it, so callers add no advice of their own.
type refusedError string

func (e refusedError) Error() string { return string(e) }

// noTerminalError means that the coordinator would run in the current terminal, but there's none.
type noTerminalError struct{ command string }

func (e *noTerminalError) Error() string {
	return "not started: there's no terminal here. In a terminal, run:\n  " + e.command
}

func taskRunCommand(name string, cont, here bool) string {
	argv := []string{"mh", "task", "run"}
	if cont {
		argv = append(argv, "--continue")
	}
	if here {
		argv = append(argv, "--here")
	}
	return runner.Quote(append(argv, name))
}

// startCoordinator goes to the task's coordinator if one is live. Otherwise it
// starts one, in the task's window if that's open and its agent pane is free,
// else in a new window, and focuses it. With here or the terminal runner, it
// starts one in the current terminal instead.
func startCoordinator(cmd *cobra.Command, l *config.Loaded, in harness.Launch, here bool) error {
	build := func() (runner.SessionSpec, error) {
		spec, warnings, err := launch.Coordinator(cmd.Context(), l, in, true)
		for _, w := range warnings {
			fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
		}
		return spec, err
	}
	if here || l.Config.Runner.InTerminal() {
		return startInTerminal(cmd, l.Config, in, here, build)
	}
	r := newTmuxRunner(cmd, l.Config)
	recs, err := session.List(in.TaskDir, in.Task)
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: checking the task's sessions: %v\n", err)
	}
	if c := session.Coordinator(recs); c != nil {
		return focusCoordinator(cmd, r, in.Task, c)
	}
	h, open, err := r.Find(cmd.Context(), in.Task, in.TaskDir)
	if err != nil {
		return fmt.Errorf("%s runner: %w", r.Name(), err)
	}
	if open {
		return relaunchCoordinator(cmd, r, h, in.Task, in.TaskDir, build)
	}
	spec, err := build()
	if err != nil {
		return err
	}
	warnPath(cmd)
	h, err = r.Open(cmd.Context(), spec)
	if err != nil {
		return fmt.Errorf("%s runner: %w", r.Name(), err)
	}
	printStarted(cmd, h, in.Task)
	return r.Focus(cmd.Context(), h)
}

// startInTerminal starts the coordinator in the current terminal, unless one is
// live or may be.
func startInTerminal(cmd *cobra.Command, c *config.Config, in harness.Launch, here bool, build func() (runner.SessionSpec, error)) error {
	terminal := atTerminal(cmd)
	var recs []*session.Record
	var err error
	if terminal {
		recs, err = session.List(in.TaskDir, in.Task)
	} else {
		recs, err = session.Live(in.TaskDir) // unlike List, writes nothing
	}
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: checking the task's sessions: %v\n", err)
	}
	var windows *tmux.Runner // where else a coordinator may be
	if here && !c.Runner.InTerminal() {
		windows = newTmuxRunner(cmd, c)
	}
	if live := session.Coordinator(recs); live != nil {
		if windows != nil {
			h, found, err := windows.FindPane(cmd.Context(), live.TmuxPane)
			warnTmux(cmd, err)
			if found {
				return refusedError(fmt.Sprintf("the coordinator of %s is already running in tmux session %s (%s); mh task run %s goes to it", in.Task, h.Session, live.Process(), in.Task))
			}
		}
		return refusedError(fmt.Sprintf("the coordinator of %s is already running (%s); mh task stop %s ends it", in.Task, live.Process(), in.Task))
	}
	if !terminal {
		return &noTerminalError{command: taskRunCommand(in.Task, in.Continue, here)}
	}
	if windows != nil && !tmux.InAgentPane(in.TaskDir) {
		command, ok, err := windows.AgentCommand(cmd.Context(), in.Task, in.TaskDir)
		warnTmux(cmd, err)
		if ok && !procx.IsShell(command) {
			return refusedError(fmt.Sprintf("nothing was started: %s is running in the coordinator's pane; mh task run %s goes to it", printable(command), in.Task))
		}
	}
	return execCoordinator(cmd, build)
}

// warnTmux reports a failed lookup of the task's window, unless tmux isn't
// installed: then there's no window.
func warnTmux(cmd *cobra.Command, err error) {
	if err != nil && !errors.Is(err, exec.ErrNotFound) {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: looking for the task's window: %v\n", err)
	}
}

// execCoordinator replaces mh with the coordinator, so it only returns on failure.
func execCoordinator(cmd *cobra.Command, build func() (runner.SessionSpec, error)) error {
	spec, err := build()
	if err != nil {
		return err
	}
	warnPath(cmd)
	r := newTerminalRunner(cmd)
	if _, err := r.Open(cmd.Context(), spec); err != nil {
		return fmt.Errorf("%s runner: %w", r.Name(), err)
	}
	return nil
}

func focusCoordinator(cmd *cobra.Command, r runner.Runner, name string, c *session.Record) error {
	h, found, err := r.FindPane(cmd.Context(), c.TmuxPane)
	if err != nil {
		return fmt.Errorf("%s runner: %w", r.Name(), err)
	}
	if !found {
		return refusedError(fmt.Sprintf("the coordinator of %s is already running outside tmux windows mh can see (%s); mh task stop %s ends it", name, c.Process(), name))
	}
	fmt.Fprintf(cmd.OutOrStdout(), "coordinator already running in tmux session %s (%s)\n", h.Session, c.Process())
	return r.Focus(cmd.Context(), h)
}

// relaunchCoordinator starts the coordinator in its open window h, or only
// focuses h when the agent pane isn't free. It calls build, which loads the
// task's config and writes the harness's files, only to start the coordinator.
func relaunchCoordinator(cmd *cobra.Command, r runner.Runner, h runner.Handle, name, dir string, build func() (runner.SessionSpec, error)) error {
	var buildErr error
	res, err := r.Relaunch(cmd.Context(), h, dir, func() (s runner.SessionSpec, err error) {
		s, buildErr = build()
		return s, buildErr
	})
	if buildErr != nil {
		return buildErr
	}
	if err != nil {
		return fmt.Errorf("%s runner: %w", r.Name(), err)
	}
	var why string
	switch res.Outcome {
	case runner.PaneReused, runner.PaneReplaced:
		warnPath(cmd)
		printStarted(cmd, h, name)
		return r.Focus(cmd.Context(), h)
	case runner.PaneOwn:
		// Without a terminal, an agent that mh has no record of probably ran mh as a tool call.
		if atTerminal(cmd) {
			return execCoordinator(cmd, build)
		}
		why = "mh itself runs in the coordinator's pane, without a terminal"
	case runner.PaneBusy:
		why = printable(res.Command) + " is running in the coordinator's pane"
	case runner.PaneUnknown:
		why = "mh doesn't know which pane is the coordinator's. If none is running there, close the window and run mh task run " + name + " again"
	default:
		return fmt.Errorf("%s runner: unknown relaunch outcome %q", r.Name(), res.Outcome)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "coordinator window already open in tmux session %s; nothing was started: %s\n", h.Session, why)
	return r.Focus(cmd.Context(), h)
}

func printStarted(cmd *cobra.Command, h runner.Handle, name string) {
	fmt.Fprintf(cmd.OutOrStdout(), "coordinator started in tmux session %s, window %s\n", h.Session, name)
}

func warnPath(cmd *cobra.Command) {
	if w := launch.PathWarning(); w != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
	}
}
