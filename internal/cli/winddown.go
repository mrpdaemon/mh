package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
)

func noLongerWindingDown(name string) string {
	return name + " is no longer winding down, so agents can start in it again"
}

func stillWindingDown(name string) string {
	return fmt.Sprintf("%s is still winding down (mh down): only the user lifts that, with `mh task run %s` in another terminal", name, name)
}

// refuseAgentStart returns an error if one of the task's agents runs mh while the
// task is winding down, or if mh can't tell. The coordinator that it would start
// lifts the mark itself, as its session claims the role.
func refuseAgentStart(l *config.Loaded, in harness.Launch) error {
	if w, err := task.ReadWindDown(in.TaskDir); w == nil && err == nil {
		return nil
	}
	byAgent, err := agentRunsMH(l, in.TaskDir)
	switch {
	case byAgent:
		return refusedError(stillWindingDown(in.Task))
	case err != nil:
		return fmt.Errorf("%s is winding down (mh down), and mh can't tell whether one of its agents runs this command, so it starts no coordinator: %w", in.Task, err)
	}
	return nil
}

// liftWindDown ends the task's wind-down, if there's one, unless one of its
// agents runs mh. byAgent means that the caller knows that already. A failure is
// only a warning, since the coordinator can start or get the focus anyway.
func liftWindDown(cmd *cobra.Command, l *config.Loaded, in harness.Launch, byAgent bool) {
	if w, err := task.ReadWindDown(in.TaskDir); w == nil && err == nil {
		return
	}
	errOut := cmd.ErrOrStderr()
	var err error
	if !byAgent {
		byAgent, err = agentRunsMH(l, in.TaskDir)
	}
	lifted := false
	switch {
	case byAgent:
		fmt.Fprintf(errOut, "mh: %s\n", stillWindingDown(in.Task))
	case err == nil:
		lifted, err = task.LiftWindDown(in.TaskDir, in.Task, events.LiftedByRun)
	}
	if lifted {
		fmt.Fprintf(errOut, "mh: %s\n", noLongerWindingDown(in.Task))
	}
	if err != nil {
		fmt.Fprintf(errOut, "mh: warning: ending the wind-down of %s: %v\n", in.Task, err)
	}
}

// agentRunsMH reports whether mh runs inside a live session of the task, or in
// one of its agents that mh has no session of.
func agentRunsMH(l *config.Loaded, taskDir string) (bool, error) {
	if gates.Refused("mh") != nil {
		return true, nil
	}
	if f, err := task.Load(taskDir); err == nil && underCoordinator(l.Harness("coordinator", f.Roles), taskDir) {
		return true, nil
	}
	live, err := session.Live(taskDir)
	own, insideErr := session.Inside(live, 0)
	return own != nil, errors.Join(err, insideErr)
}
