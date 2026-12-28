package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/launch"
	"github.com/mrpdaemon/mh/internal/runner/tmux"
	"github.com/mrpdaemon/mh/internal/up"
)

func newUpCmd(version string) *cobra.Command {
	o := up.Options{Version: version}
	cmd := &cobra.Command{
		Use:   "up",
		Short: "Open the missing tmux windows: pinned ones and one per active task",
		Long: `Open the tmux windows that are missing, for example after a reboot: the
windows in runner.tmux.pinned, then one per active task, with the coordinator's
command typed but not run. Tasks in phase done get no command, and tasks whose
coordinator is running are skipped. Existing windows are left alone.

With the terminal runner it opens nothing, and its error lists the tasks that
can be resumed.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			r := newTmuxRunner(cmd, l.Config)
			res, err := up.Run(cmd.Context(), l, r, o)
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

// printUp prints the outcomes and returns an error naming the failed windows, or nil.
func printUp(cmd *cobra.Command, res *up.Result, r *tmux.Runner, dryRun bool, tasksDir string) error {
	out := cmd.OutOrStdout()
	for _, w := range res.Warnings {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
	}
	for _, w := range res.Windows {
		if w.HiddenIn != "" {
			name := printable(w.Name)
			fmt.Fprintf(cmd.ErrOrStderr(), "mh: note: %s doesn't report its sessions to mh, and %s had no open window before, so another coordinator of %s may be running elsewhere\n", w.HiddenIn, name, name)
		}
	}
	if len(res.Windows) == 0 {
		fmt.Fprintf(out, "nothing to open: no pinned windows, and no tasks in %s\n", tasksDir)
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
			failed = append(failed, printable(w.Name))
		}
		status := string(w.Outcome)
		if l := labels[w.Outcome]; l != "" {
			status = l
		}
		if w.Reason != "" {
			status += ": " + oneLine.Replace(w.Reason)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", printable(w.Name), printable(orDash(w.Session)), printable(status))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	made := up.Created
	if dryRun {
		made = up.WouldCreate
	}
	fmt.Fprintf(out, "%s %d, already open %d, skipped %d, failed %d\n", made, count[made], count[up.Open], count[up.Skipped], count[up.Failed])
	if !dryRun && !tmux.Inside() && res.Attach != "" {
		fmt.Fprintf(out, "attach with: %s\n", r.AttachCommand(res.Attach))
	}
	if len(failed) > 0 {
		return fmt.Errorf("failed: %s", strings.Join(failed, ", "))
	}
	return nil
}

// printable replaces control characters, which would break the table, with spaces.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}
