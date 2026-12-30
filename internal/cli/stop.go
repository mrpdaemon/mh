package cli

import (
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
)

func newTaskStopCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "stop <task>",
		Short: "End the task's running sessions, leaving its windows and files alone",
		Long: "End the task's running sessions, leaving its windows and files alone.\n\n" +
			"Each session gets SIGTERM, and SIGKILL if it still runs 10 seconds later. A session\n" +
			"whose process mh can't identify is left alone, and the command exits 1; --force\n" +
			"marks it as ended without a signal. Refused from inside one of the sessions.",
		Args:              taskArgs(1),
		ValidArgsFunction: completeArgs(completeTaskNames),
		RunE: func(cmd *cobra.Command, args []string) error {
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			e, err := findNamedTask(cmd, l.Config, args[0])
			if err != nil {
				return err
			}
			if !e.Managed() {
				return fmt.Errorf("%s isn't managed by mh (no %s/), so it has no session records", e.Dir, task.MetaDir)
			}
			// Ends the sessions that died unnoticed as gone, not stopped.
			if _, err := session.List(e.Dir, e.FullName()); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: checking the task's sessions: %v\n", err)
			}
			res, err := session.Stop(cmd.Context(), e.Dir, e.FullName(), session.StopOptions{Force: force})
			if res == nil {
				return err
			}
			printStop(cmd, e.FullName(), res, err, force)
			known := slices.ContainsFunc(res.Stopped, func(r *session.Record) bool { return r.Role == session.RoleCoordinator })
			if h := coordinatorHarness(l, e); !known && config.HidesSessions(h, e.Dir) {
				fmt.Fprintf(cmd.ErrOrStderr(), "mh: note: %s doesn't report its sessions to mh, so mh can't end a coordinator that runs in it; if one is running, end it yourself\n", h)
			}
			if !res.Done() {
				return &ExitError{Code: ExitFailure}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "mark sessions whose process is unknown as ended")
	return cmd
}

// printStop prints one line per session that session.Stop handled. err is only
// a warning: res says what happened to the sessions.
func printStop(cmd *cobra.Command, name string, res *session.StopResult, err error, forced bool) {
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	if err != nil {
		fmt.Fprintf(errOut, "mh: warning: stopping sessions: %v\n", err)
	}
	if res.Done() && len(res.Stopped) == 0 && len(res.Forced) == 0 {
		fmt.Fprintf(out, "no running session of %s on record\n", name)
	}
	for _, r := range res.Stopped {
		fmt.Fprintf(out, "stopped session %s\n", r.Label())
	}
	for _, r := range res.Forced {
		fmt.Fprintf(out, "marked session %s as ended, without a signal: it may still be running\n", r.Label())
	}
	for _, r := range res.Running {
		fmt.Fprintf(errOut, "mh: session %s is still running\n", r.Label())
	}
	for _, r := range res.Unverified {
		fmt.Fprintf(errOut, "mh: session %s wasn't stopped: mh can't tell which process it is\n", r.Label())
	}
	if len(res.Unverified) > 0 && !forced {
		fmt.Fprintf(errOut, "mh: if it no longer runs, mark it as ended with: mh task stop --force %s\n", name)
	}
}
