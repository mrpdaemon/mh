package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness/claudecode"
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
	return &tmux.Runner{
		Session: c.Runner.Session, Socket: c.Runner.TmuxSocket,
		Out: cmd.OutOrStdout(), DebugOut: cmd.ErrOrStderr(),
	}
}

// startCoordinator focuses the task's coordinator window if it's open, and
// otherwise opens one with the coordinator typed and submitted, then focuses
// it. The foreground runner execs and doesn't return on success.
func startCoordinator(cmd *cobra.Command, version string, c *config.Config, name, dir, source string) error {
	r := newRunner(cmd, c)
	h, found, err := r.Find(cmd.Context(), name, dir)
	if err != nil {
		return fmt.Errorf("%s runner: %w", r.Name(), err)
	}
	if found {
		fmt.Fprintf(cmd.OutOrStdout(), "coordinator window already open in tmux session %s\n", h.Session)
		return r.Focus(cmd.Context(), h)
	}
	pluginDir, err := claudecode.PluginDir()
	if err != nil {
		return err
	}
	if _, err := claudecode.EnsurePlugin(pluginDir, version); err != nil {
		return fmt.Errorf("generating the Claude Code plugin: %w", err)
	}
	warnMhOnPath(cmd)
	h, err = r.Open(cmd.Context(), runner.SessionSpec{
		Task: name, TaskDir: dir,
		Env:          map[string]string{"MH_TASK": name, "MH_TASK_DIR": dir},
		AgentEnv:     map[string]string{"MH_ROLE": "coordinator"},
		AgentCommand: claudecode.LaunchCommand(c, pluginDir, source),
		Submit:       true,
	})
	if err != nil {
		return fmt.Errorf("%s runner: %w", r.Name(), err)
	}
	if h.Window != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "coordinator started in tmux session %s, window %s\n", h.Session, name)
	}
	return r.Focus(cmd.Context(), h)
}

// warnMhOnPath warns when the plugin's `mh role coordinator` won't run this binary.
func warnMhOnPath(cmd *cobra.Command) {
	w := cmd.ErrOrStderr()
	onPath, err := exec.LookPath("mh")
	if err != nil {
		fmt.Fprintln(w, "mh: warning: mh is not on PATH, so /mh:new-task can't load the coordinator prompt")
		return
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	if !sameFile(onPath, self) {
		fmt.Fprintf(w, "mh: warning: /mh:new-task will run %s, not this mh (%s)\n", onPath, self)
	}
}

func sameFile(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		return a == b
	}
	sa, errA := os.Stat(ra)
	sb, errB := os.Stat(rb)
	return errA == nil && errB == nil && os.SameFile(sa, sb)
}
