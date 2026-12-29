package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/service"
	"github.com/mrpdaemon/mh/internal/table"
)

func newServiceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "service",
		Short: "List, start and stop the services that models and harnesses need",
	}
	cmd.AddCommand(newServiceListCmd(), newServiceStartCmd(), newServiceStopCmd())
	return cmd
}

// serviceInfo is an entry of mh service list --json.
type serviceInfo struct {
	Name        string        `json:"name"`
	State       service.State `json:"state"`
	StartedByMh bool          `json:"started_by_mh"`
	PID         int           `json:"pid,omitempty"`
	MaxParallel int           `json:"max_parallel"`
	Failure     string        `json:"failure,omitempty"` // of the check
}

func newServiceListCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the configured services and whether they're up",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			m, err := newServices(cmd, l.Config)
			if err != nil {
				return err
			}
			ctx, stop := untilSignal(cmd)
			defer stop()
			infos := []serviceInfo{}
			for _, r := range m.StatusAll(ctx) {
				if r.Err != nil {
					return r.Err
				}
				infos = append(infos, serviceInfo{
					Name: r.Name, State: r.State, StartedByMh: r.PID != 0, PID: r.PID,
					MaxParallel: m.Services[r.Name].MaxParallel, Failure: r.Failure,
				})
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), infos)
			}
			return printServices(cmd, infos)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func printServices(cmd *cobra.Command, infos []serviceInfo) error {
	out := cmd.OutOrStdout()
	if len(infos) == 0 {
		_, err := fmt.Fprintln(out, "no services are configured")
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SERVICE\tSTATE\tSTARTED BY\tMAX PARALLEL")
	for _, s := range infos {
		by, limit := "-", "no limit"
		switch {
		case s.StartedByMh:
			by = fmt.Sprintf("mh (PID %d)", s.PID)
		case s.State == service.StateUp:
			by = "not mh"
		}
		if s.MaxParallel > 0 {
			limit = strconv.Itoa(s.MaxParallel)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", s.Name, s.State, by, limit)
	}
	return tw.Flush()
}

func newServiceStartCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "start <name>...",
		Short: "Start services that aren't up, and wait until they're ready",
		Long: `Start the services whose check fails, one after the other in the order of
their names, and wait until each is ready. It stops at the first one that
doesn't get ready. Ctrl-C ends the wait, but not a service that has started.`,
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: completeServiceNames,
		RunE: func(cmd *cobra.Command, args []string) error {
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			if err := checkServiceNames(l, args); err != nil {
				return err
			}
			if err := startServices(cmd, l.Config, args); err != nil {
				return errors.Join(err, coordinatorHint(cmd))
			}
			return nil
		},
	}
}

// coordinatorHint is for the coordinator's pane, where this command comes before
// the harness's. An agent that runs it as a tool call isn't at the user's terminal.
func coordinatorHint(cmd *cobra.Command) error {
	task := os.Getenv("MH_TASK")
	if task == "" || os.Getenv("MH_ROLE") != "coordinator" || !atTerminal(cmd) {
		return nil
	}
	return tryAgain(task, taskRunCommand(task, runFlags{}))
}

func newServiceStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop <name>",
		Short: "Stop a service that mh started",
		Long: `Stop a service that mh started, also while it's still starting. It gets
SIGTERM, and SIGKILL if it still runs 10 seconds later. mh doesn't check whether
something still uses it, and refuses to stop a service that it didn't start.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeArgs(completeServiceNames),
		RunE: func(cmd *cobra.Command, args []string) error {
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			if err := checkServiceNames(l, args); err != nil {
				return err
			}
			m, err := newServices(cmd, l.Config)
			if err != nil {
				return err
			}
			ctx, stop := untilSignal(cmd)
			defer stop()
			stopped, err := m.Stop(ctx, args[0])
			if err != nil {
				return withOutput(err)
			}
			text := "%s isn't running\n"
			if stopped {
				text = "stopped %s\n"
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), text, args[0])
			return err
		},
	}
}

// newServices returns a manager that reports its progress on stderr.
func newServices(cmd *cobra.Command, c *config.Config) (*service.Manager, error) {
	m, err := service.New(c, cmd.ErrOrStderr())
	if err == nil {
		m.Progress = func(line string) { fmt.Fprintf(cmd.ErrOrStderr(), "mh: %s\n", line) }
	}
	return m, err
}

// untilSignal returns a context that ends on Ctrl-C. A service's check runs in a
// process group of its own, so only mh gets the terminal's signals.
func untilSignal(cmd *cobra.Command) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}

// startServices returns once the named services are up, in the order of their
// names, and starts those that aren't. The first failure ends it.
func startServices(cmd *cobra.Command, c *config.Config, names []string) error {
	if len(names) == 0 {
		return nil
	}
	m, err := newServices(cmd, c)
	if err != nil {
		return err
	}
	ctx, stop := untilSignal(cmd)
	defer stop()
	for _, name := range slices.Compact(slices.Sorted(slices.Values(names))) {
		waited := false
		err := m.Up(ctx, name, func() { waited = true })
		switch {
		case ctx.Err() != nil: // also if it got ready just then
			return fmt.Errorf("interrupted while waiting for %s. If it has started, it keeps running; mh service stop %s ends it", name, name)
		case err != nil:
			return withOutput(err)
		case !waited:
			fmt.Fprintf(cmd.ErrOrStderr(), "mh: %s is already up\n", name)
		}
	}
	return nil
}

// withOutput adds a service's last lines of output to its error, which leaves them out.
func withOutput(err error) error {
	var e *service.Error
	if !errors.As(err, &e) || len(e.Output) == 0 {
		return err
	}
	var b strings.Builder
	for _, line := range e.Output {
		b.WriteString("\n  " + table.Printable(line))
	}
	return fmt.Errorf("%w. It ends with:%s", err, b.String())
}

// checkServiceNames names the configured services if one of names isn't, since
// the window that shows it may not have the config that the name came from.
func checkServiceNames(l *config.Loaded, names []string) error {
	for _, name := range names {
		if l.Config.Services[name] != nil {
			continue
		}
		known := "no services are configured"
		if len(l.Config.Services) > 0 {
			known = "configured: " + strings.Join(serviceNames(l.Config), ", ")
		}
		return fmt.Errorf("unknown service %q; %s (%s)", name, known, l.ConfigFile)
	}
	return nil
}

func serviceNames(c *config.Config) []string { return slices.Sorted(maps.Keys(c.Services)) }

func completeServiceNames(cmd *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
	l, _ := loadConfig(cmd)
	if l == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	names := slices.DeleteFunc(serviceNames(l.Config), func(name string) bool { return slices.Contains(args, name) })
	return names, cobra.ShellCompDirectiveNoFileComp
}
