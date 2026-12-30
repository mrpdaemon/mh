package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
)

// inCoordinatorEnv reports whether mh runs with the environment that a launch gave
// the task's coordinator. Its subagents have it too, and the shell of its pane.
func inCoordinatorEnv(taskDir string) bool {
	return os.Getenv("MH_ROLE") == session.RoleCoordinator && os.Getenv("MH_TASK_DIR") == taskDir
}

// underCoordinator reports whether the task's coordinator, or a subagent of it, runs
// mh, in a harness that may have no record of it. The caller has looked for a live
// one. At the shell of the coordinator's pane, the environment is the same, but the
// harness isn't above mh.
func underCoordinator(harness, taskDir string) bool {
	if !config.MayHideSessions(harness) || !inCoordinatorEnv(taskDir) {
		return false
	}
	p, err := procx.Harness(os.Getpid())
	return err == nil && p.Name != "" && p.Name == config.InteractiveCommand(harness)
}

// coordinatorHarness returns the harness that the task's coordinator runs in, or
// the config's if task.toml can't be read.
func coordinatorHarness(l *config.Loaded, e *task.Entry) string {
	var roles config.RoleOverrides
	if e.File != nil {
		roles = e.File.Roles
	}
	return l.Harness("coordinator", roles)
}

// possibleCoordinator is agentPaneUse for whether a coordinator without a live
// record may run. If the harness may not report sessions, a coordinator that runs mh
// itself counts too, wherever it is. If neither shows one, and the installed harness
// doesn't report sessions, it tells the user that a coordinator may still run where
// mh can't see it.
func possibleCoordinator(cmd *cobra.Command, c *config.Config, harness, name, taskDir string) paneUse {
	if underCoordinator(harness, taskDir) {
		return paneUse{why: harness + ", which runs this command, is the task's coordinator", what: harness}
	}
	var use paneUse
	if !c.Runner.InTerminal() {
		use = agentPaneUse(cmd, newTmuxRunner(cmd, c), name, taskDir)
	}
	switch {
	case use.why != "" || !config.HidesSessions(harness, taskDir):
	case use.found:
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: note: nothing runs in %s's coordinator pane, but %s doesn't report its sessions to mh, so mh can't tell whether the coordinator runs in another terminal\n", name, harness)
	default:
		noteUnseen(cmd, harness, name, "still")
	}
	return use
}

// noteUnseen tells the user that a coordinator may run, "still" or "already",
// though mh has neither a record nor a pane that could show it.
func noteUnseen(cmd *cobra.Command, harness, name, when string) {
	fmt.Fprintf(cmd.ErrOrStderr(), "mh: note: %s doesn't report its sessions to mh, and %s has no open coordinator pane to look at, so mh can't tell whether its coordinator is %s running\n", harness, name, when)
}

// noteStart is noteUnseen for a coordinator that's about to start, if there's no
// pane that could show another one.
func noteStart(cmd *cobra.Command, l *config.Loaded, in harness.Launch) {
	f, err := task.Load(in.TaskDir)
	if err != nil {
		return // the launch reports it
	}
	h := l.Harness("coordinator", f.Roles)
	if !config.HidesSessions(h, in.TaskDir) {
		return
	}
	if !l.Config.Runner.InTerminal() {
		if _, _, found, _ := newTmuxRunner(cmd, l.Config).AgentCommand(cmd.Context(), in.Task, in.TaskDir); found {
			return
		}
	}
	noteUnseen(cmd, h, in.Task, "already")
}
