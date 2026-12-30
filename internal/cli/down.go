package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	var wait waitFlags
	cmd := &cobra.Command{
		Use:   "down [--wait <duration> | --now] [<task>...]",
		Short: "Wind tasks down: let agents finish, then stop the coordinators",
		Long: `Wind down every task, or the given ones, for example before you shut the
computer down. mh starts no agents in these tasks any more, and tells each
coordinator to bring progress.md up to date. It stops a task's sessions once the
coordinator is idle and none of its agents runs, or at the time limit, whatever
still runs then: down.wait in the config, 10 minutes by default. Windows and
files are left alone, and so are frozen tasks.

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
		ValidArgsFunction: completeActiveTasks,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gates.Refused("mh down"); err != nil {
				return err
			}
			if err := wait.parse(cmd); err != nil {
				return err
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			o := downOptions(cmd, l, wait)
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
			if len(args) > 0 {
				if o.Tasks = withoutFrozen(cmd, o.Tasks); len(o.Tasks) == 0 {
					return nil // without tasks, down.Run would take all of them
				}
			}
			ctx, stop := untilInterrupted(cmd)
			defer stop()
			res, err := down.Run(ctx, l, o)
			if err != nil {
				return err
			}
			return printDown(cmd, l.Config, res)
		},
	}
	wait.add(cmd)
	return cmd
}

// withoutFrozen returns the tasks that aren't frozen, and prints a note for each other one.
func withoutFrozen(cmd *cobra.Command, tasks []*task.Entry) []*task.Entry {
	active, frozen, errs := task.SplitFrozen(tasks)
	for _, err := range errs {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %v\n", err)
	}
	for _, e := range frozen {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: %s is frozen, so there's nothing to wind down\n", table.Printable(e.FullName()))
	}
	return active
}

// waitFlags are --wait and --now.
type waitFlags struct {
	text  string
	now   bool
	limit *time.Duration // nil for the config's
}

func (w *waitFlags) add(cmd *cobra.Command) {
	cmd.Flags().StringVar(&w.text, "wait", "", "how long to wait for running agents, such as 30m (default: down.wait in the config)")
	cmd.Flags().BoolVar(&w.now, "now", false, "stop everything at once, as with --wait 0")
}

func (w *waitFlags) parse(cmd *cobra.Command) error {
	waits := cmd.Flags().Changed("wait")
	switch {
	case waits && w.now:
		return Usagef("--wait and --now can't be used together")
	case waits:
		d, err := time.ParseDuration(w.text)
		if err != nil || d < 0 {
			return Usagef("--wait %q is not a duration such as 10m, or 0", w.text)
		}
		w.limit = &d
	case w.now:
		w.limit = new(time.Duration)
	}
	return nil
}

// downOptions returns what every wind-down needs, except for its tasks.
func downOptions(cmd *cobra.Command, l *config.Loaded, wait waitFlags) down.Options {
	o := down.Options{Progress: cmd.ErrOrStderr(), Wait: l.Config.Down.Limit(), Pane: coordinatorPane(cmd, l.Config)}
	if wait.limit != nil {
		o.Wait = *wait.limit
	}
	o.InCoordinator = func(e *task.Entry) bool {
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
	return o
}

// untilInterrupted returns a context that Ctrl-C cancels. A second one ends mh at once.
func untilInterrupted(cmd *cobra.Command) (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	context.AfterFunc(ctx, stop)
	return ctx, stop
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
		fmt.Fprintf(out, "no active tasks in %s\n", c.Paths.TasksDir)
		return nil
	}
	if err := printOutcomes(out, res); err != nil {
		return err
	}
	count := map[down.Outcome]int{}
	var again []string
	for _, t := range res.Tasks {
		count[t.Outcome]++
		if t.Outcome == down.Stopped || t.Outcome == down.Interrupted {
			again = append(again, runner.Quote([]string{"mh", "task", "run", t.Name}))
		}
	}
	var counts []string
	for _, o := range []down.Outcome{down.Stopped, down.Interrupted, down.NotRunning, down.Frozen, down.NotStopped, down.StartedAgain, down.WindingDown} {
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

func printOutcomes(out io.Writer, res *down.Result) error {
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "TASK\tSTATUS\tDETAIL")
	for _, t := range res.Tasks {
		status := string(t.Outcome)
		if t.Outcome == down.NotStopped {
			status = "NOT STOPPED"
		}
		row := table.Printable(t.Name) + "\t" + status
		if t.Detail != "" {
			row += "\t" + table.Printable(t.Detail)
		}
		fmt.Fprintln(tw, row)
	}
	return tw.Flush()
}
