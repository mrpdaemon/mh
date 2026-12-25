package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/launch"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/runner/foreground"
	"github.com/mrpdaemon/mh/internal/runner/tmux"
	"github.com/mrpdaemon/mh/internal/session"
)

// foregroundExec replaces the process for the foreground runner; tests swap it.
var foregroundExec func(dir, argv0 string, argv, env []string) error

func newRunner(cmd *cobra.Command, c *config.Config) runner.Runner {
	if c.Runner.Kind == "foreground" {
		return newForegroundRunner(cmd)
	}
	return newTmuxRunner(cmd, c)
}

func newForegroundRunner(cmd *cobra.Command) *foreground.Runner {
	return &foreground.Runner{Exec: foregroundExec, DebugOut: cmd.ErrOrStderr()}
}

func newTmuxRunner(cmd *cobra.Command, c *config.Config) *tmux.Runner {
	return &tmux.Runner{Socket: c.Runner.TmuxSocket, Out: cmd.OutOrStdout(), DebugOut: cmd.ErrOrStderr()}
}

// elsewhereError means that the live coordinator isn't in a tmux window mh can see.
type elsewhereError struct{ task, process string }

func (e *elsewhereError) Error() string {
	return fmt.Sprintf("the coordinator of %s is already running outside tmux windows mh can see (%s); mh task stop %s ends it", e.task, e.process, e.task)
}

// startCoordinator goes to the task's coordinator if one is live. Otherwise it
// starts one, in the task's window if that's open and its agent pane is free,
// else in a new window, and focuses it. The foreground runner execs and doesn't
// return on success.
func startCoordinator(cmd *cobra.Command, l *config.Loaded, in harness.Launch) error {
	r := newRunner(cmd, l.Config)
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
	build := func() (runner.SessionSpec, error) {
		spec, warnings, err := launch.Coordinator(cmd.Context(), l, in, true)
		for _, w := range warnings {
			fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
		}
		return spec, err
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
	if h.Window != "" {
		printStarted(cmd, h, in.Task)
	}
	return r.Focus(cmd.Context(), h)
}

func focusCoordinator(cmd *cobra.Command, r runner.Runner, name string, c *session.Record) error {
	h, found, err := r.FindPane(cmd.Context(), c.TmuxPane)
	if err != nil {
		return fmt.Errorf("%s runner: %w", r.Name(), err)
	}
	if !found {
		return &elsewhereError{task: name, process: c.Process()}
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
		if isTerminal(cmd.InOrStdin()) && isTerminal(cmd.OutOrStdout()) {
			spec, err := build()
			if err != nil {
				return err
			}
			warnPath(cmd)
			_, err = newForegroundRunner(cmd).Open(cmd.Context(), spec)
			return err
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
