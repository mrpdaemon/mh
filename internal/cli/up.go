package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/launch"
	"github.com/mrpdaemon/mh/internal/runner/tmux"
	"github.com/mrpdaemon/mh/internal/table"
	"github.com/mrpdaemon/mh/internal/up"
)

func newUpCmd(version string) *cobra.Command {
	o := up.Options{Version: version}
	cmd := &cobra.Command{
		Use:   "up",
		Short: "Open the missing tmux windows: pinned ones and one per active task",
		Long: `Open the tmux windows that are missing, for example after a reboot: the
windows in runner.tmux.pinned, then one per active task, with the coordinator's
command typed but not run. A task gets no command in a phase that needs no session,
such as done in a development task, and tasks whose coordinator is running are
skipped. Frozen tasks get no window. Existing windows are left alone, except as
follows.

It also calls off mh down: agents can start again in every task. Where mh down
stopped the coordinator, its command is typed into the task's open window, if
its pane is free. An agent can't call off the wind-down of its own task.

With the terminal runner it opens nothing, and its error lists the tasks that
can be resumed. It still calls off mh down.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			r := newTmuxRunner(cmd, l.Config)
			o.ByAgent = func(name, taskDir string) (bool, error) {
				// An agent that mh has no session of, as for mh task run. The recorded pane
				// only counts in an open window: after a restart, tmux reuses its ID.
				if tmux.InAgentPane(taskDir) && !atTerminal(cmd) {
					if _, _, open, err := r.AgentCommand(cmd.Context(), name, taskDir); open || err != nil {
						return open, err
					}
				}
				return agentRunsMH(l, taskDir)
			}
			res, err := up.Run(cmd.Context(), l, r, o)
			if res != nil {
				printUpNotes(cmd, res, o.DryRun)
			}
			if err != nil && (res == nil || len(res.Windows) == 0) {
				return err
			}
			if perr := printUp(cmd, res, r, o.DryRun, l.Config.Paths.TasksDir); err == nil {
				err = perr
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&o.Resume, "resume", false, "run the coordinators' commands instead of only typing them")
	cmd.Flags().BoolVar(&o.DryRun, "dry-run", false, "print what would be opened, and change nothing")
	return cmd
}

// printUpNotes prints to stderr what isn't in the table.
func printUpNotes(cmd *cobra.Command, res *up.Result, dryRun bool) {
	errOut := cmd.ErrOrStderr()
	for _, w := range res.Warnings {
		fmt.Fprintf(errOut, "mh: warning: %s\n", w)
	}
	for _, n := range res.Notes {
		fmt.Fprintf(errOut, "mh: note: %s\n", n)
	}
	for _, name := range res.Lifted {
		note := noLongerWindingDown(table.Printable(name))
		if dryRun {
			note = table.Printable(name) + " would no longer be winding down"
		}
		fmt.Fprintf(errOut, "mh: %s\n", note)
	}
	for _, name := range res.Kept {
		fmt.Fprintf(errOut, "mh: %s\n", stillWindingDown(table.Printable(name)))
	}
	for _, w := range res.Windows {
		if w.HiddenIn == "" {
			continue
		}
		missing := "window"
		if w.Outcome == up.Restarted {
			missing = "coordinator pane"
		}
		name := table.Printable(w.Name)
		fmt.Fprintf(errOut, "mh: note: %s doesn't report its sessions to mh, and %s had no open %s before, so another coordinator of %s may be running elsewhere\n", w.HiddenIn, name, missing, name)
	}
}

// printUp prints the outcomes and returns an error naming the failed windows, or nil.
func printUp(cmd *cobra.Command, res *up.Result, r *tmux.Runner, dryRun bool, tasksDir string) error {
	out := cmd.OutOrStdout()
	if len(res.Windows) == 0 {
		fmt.Fprintf(out, "nothing to open: no pinned windows, and no active tasks in %s\n", tasksDir)
		return nil
	}
	if res.CommandTyped {
		if w := launch.PathWarning(); w != "" {
			fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
		}
	}
	oneLine := strings.NewReplacer(":\n", ": ", "\n", "; ")
	labels := map[up.Outcome]string{up.Open: "already open", up.Failed: "FAILED"}
	count := map[up.Outcome]int{}
	var failed []string
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "WINDOW\tSESSION\tSTATUS")
	for _, w := range res.Windows {
		count[w.Outcome]++
		if w.Outcome == up.Failed {
			failed = append(failed, table.Printable(w.Name))
		}
		status := string(w.Outcome)
		if l := labels[w.Outcome]; l != "" {
			status = l
		}
		if w.Reason != "" {
			status += ": " + oneLine.Replace(w.Reason)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", table.Printable(w.Name), table.Printable(table.OrDash(w.Session)), table.Printable(status))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	made, restarted := up.Created, up.Restarted
	if dryRun {
		made, restarted = up.WouldCreate, up.WouldRestart
	}
	restarts := ""
	if n := count[restarted]; n > 0 {
		restarts = fmt.Sprintf(", %s %d", restarted, n)
	}
	fmt.Fprintf(out, "%s %d%s, already open %d, skipped %d, failed %d\n", made, count[made], restarts, count[up.Open], count[up.Skipped], count[up.Failed])
	if !dryRun && !tmux.Inside() && res.Attach != "" {
		fmt.Fprintf(out, "attach with: %s\n", r.AttachCommand(res.Attach))
	}
	if len(failed) > 0 {
		return fmt.Errorf("failed: %s", strings.Join(failed, ", "))
	}
	return nil
}
