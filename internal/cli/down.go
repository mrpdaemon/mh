package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/down"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/runner/tmux"
	"github.com/mrpdaemon/mh/internal/table"
	"github.com/mrpdaemon/mh/internal/task"
)

func newDownCmd() *cobra.Command {
	var wait string
	var now bool
	cmd := &cobra.Command{
		Use:   "down [--wait <duration> | --now] [<task>...]",
		Short: "Wind tasks down: let agents finish, then stop the coordinators",
		Long: `Wind down every task, or the given ones, for example before you shut the
computer down. mh starts no agents in these tasks any more, and tells each
coordinator to bring progress.md up to date. It stops a task's sessions once the
coordinator is idle and none of its agents runs, or at the time limit, whatever
still runs then: down.wait in the config, 10 minutes by default. Windows and
files are left alone.

Ctrl-C ends the wait and stops nothing more, but the tasks keep winding down.
mh up --resume starts the coordinators again; mh up and mh task run call a
wind-down off.

It exits 1 unless every task is down. Refused from inside a session that it
would stop.`,
		Args: func(_ *cobra.Command, args []string) error {
			for _, name := range args {
				if name == "" { // such as an unset shell variable
					return Usagef("<task> must not be empty")
				}
			}
			return nil
		},
		ValidArgsFunction: completeTaskNames,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gates.Refused("mh down"); err != nil {
				return err
			}
			o := down.Options{Progress: cmd.ErrOrStderr()}
			waits := cmd.Flags().Changed("wait")
			if waits && now {
				return Usagef("--wait and --now can't be used together")
			}
			if waits {
				var err error
				if o.Wait, err = time.ParseDuration(wait); err != nil || o.Wait < 0 {
					return Usagef("--wait %q is not a duration such as 10m, or 0", wait)
				}
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			if !waits && !now {
				o.Wait = l.Config.Down.Limit()
			}
			seen := map[string]bool{}
			for _, name := range args {
				e, err := findNamedTask(cmd, l.Config, name)
				if err != nil {
					return fmt.Errorf("%w (nothing was changed)", err)
				}
				if !seen[e.Dir] {
					o.Tasks = append(o.Tasks, e)
				}
				seen[e.Dir] = true
			}
			o.Pane, o.InCoordinator = coordinatorPane(cmd, l.Config), func(e *task.Entry) bool {
				if underCoordinator(coordinatorHarness(l, e), e.Dir) {
					return true
				}
				// In its own pane, only a harness that runs mh counts as a use.
				if !tmux.InAgentPane(e.Dir) {
					return false
				}
				use, _ := lookAtPane(cmd.Context(), newTmuxRunner(cmd, l.Config), e.FullName(), e.Dir)
				return use.why != ""
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
			defer stop()
			context.AfterFunc(ctx, stop) // so that a second Ctrl-C ends mh at once
			res, err := down.Run(ctx, l, o)
			if err != nil {
				return err
			}
			return printDown(cmd, l.Config, res)
		},
	}
	cmd.Flags().StringVar(&wait, "wait", "", "how long to wait for running agents, such as 30m (default: down.wait in the config)")
	cmd.Flags().BoolVar(&now, "now", false, "stop everything at once, as with --wait 0")
	return cmd
}

// coordinatorPane is agentPaneUse for package down. Without tmux, there's no pane.
func coordinatorPane(cmd *cobra.Command, c *config.Config) func(context.Context, string, string) (down.Pane, error) {
	return func(ctx context.Context, name, taskDir string) (down.Pane, error) {
		if c.Runner.InTerminal() {
			return down.Pane{}, nil
		}
		use, err := lookAtPane(ctx, newTmuxRunner(cmd, c), name, taskDir)
		if errors.Is(err, exec.ErrNotFound) {
			err = nil
		}
		if !use.found {
			return down.Pane{}, err
		}
		return down.Pane{ID: tmux.RecordedPane(taskDir), Use: use.why}, err
	}
}

// printDown prints the outcomes and how to go on, and returns an error unless every task is down.
func printDown(cmd *cobra.Command, c *config.Config, res *down.Result) error {
	out := cmd.OutOrStdout()
	if len(res.Tasks) == 0 {
		fmt.Fprintf(out, "no tasks in %s\n", c.Paths.TasksDir)
		return nil
	}
	count := map[down.Outcome]int{}
	var again []string
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "TASK\tSTATUS\tDETAIL")
	for _, t := range res.Tasks {
		count[t.Outcome]++
		status := string(t.Outcome)
		switch t.Outcome {
		case down.NotStopped:
			status = "NOT STOPPED"
		case down.Stopped, down.Interrupted:
			again = append(again, runner.Quote([]string{"mh", "task", "run", t.Name}))
		}
		row := table.Printable(t.Name) + "\t" + status
		if t.Detail != "" {
			row += "\t" + table.Printable(t.Detail)
		}
		fmt.Fprintln(tw, row)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	var counts []string
	for _, o := range []down.Outcome{down.Stopped, down.Interrupted, down.NotRunning, down.NotStopped, down.StartedAgain, down.WindingDown} {
		if n := count[o]; n > 0 {
			counts = append(counts, fmt.Sprintf("%s %d", o, n))
		}
	}
	fmt.Fprintln(out, strings.Join(counts, ", "))
	if count[down.WindingDown] > 0 {
		fmt.Fprintln(out, "mh down finishes the wind-down, and mh up calls it off")
	}
	switch {
	case len(again) == 0:
	case c.Runner.InTerminal():
		fmt.Fprintf(out, "continue each with:\n  %s\n", strings.Join(again, "\n  "))
	default:
		fmt.Fprintln(out, "continue them with: mh up --resume")
	}
	if !res.OK() {
		return &ExitError{Code: ExitFailure}
	}
	return nil
}
