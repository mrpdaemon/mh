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
)

// foregroundExec replaces the process for the foreground runner; tests swap it.
var foregroundExec func(dir, argv0 string, argv, env []string) error

func newRunner(cmd *cobra.Command, c *config.Config) runner.Runner {
	if c.Runner.Kind == "foreground" {
		return &foreground.Runner{Exec: foregroundExec, DebugOut: cmd.ErrOrStderr()}
	}
	return newTmuxRunner(cmd, c)
}

func newTmuxRunner(cmd *cobra.Command, c *config.Config) *tmux.Runner {
	return &tmux.Runner{Socket: c.Runner.TmuxSocket, Out: cmd.OutOrStdout(), DebugOut: cmd.ErrOrStderr()}
}

// startCoordinator focuses the task's coordinator window if it's open, and
// otherwise opens one with the coordinator typed and submitted, then focuses
// it. The foreground runner execs and doesn't return on success.
func startCoordinator(cmd *cobra.Command, version string, l *config.Loaded, name, dir, source string) error {
	r := newRunner(cmd, l.Config)
	h, found, err := r.Find(cmd.Context(), name, dir)
	if err != nil {
		return fmt.Errorf("%s runner: %w", r.Name(), err)
	}
	if found {
		fmt.Fprintf(cmd.OutOrStdout(), "coordinator window already open in tmux session %s\n", h.Session)
		return r.Focus(cmd.Context(), h)
	}
	in := harness.Launch{Task: name, TaskDir: dir, Source: source, Version: version}
	spec, err := launch.Coordinator(cmd.Context(), l, in, true)
	if err != nil {
		return err
	}
	if w := launch.PathWarning(); w != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
	}
	h, err = r.Open(cmd.Context(), spec)
	if err != nil {
		return fmt.Errorf("%s runner: %w", r.Name(), err)
	}
	if h.Window != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "coordinator started in tmux session %s, window %s\n", h.Session, name)
	}
	return r.Focus(cmd.Context(), h)
}
