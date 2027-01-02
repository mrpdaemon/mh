package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/launch"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/runner/terminal"
	"github.com/mrpdaemon/mh/internal/runner/tmux"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/table"
)

// terminalExec replaces the process for the terminal runner; tests swap it.
var terminalExec func(dir, argv0 string, argv, env []string) error

func newRunner(cmd *cobra.Command, c *config.Config) runner.Runner {
	if c.Runner.InTerminal() {
		return newTerminalRunner(cmd)
	}
	return newTmuxRunner(cmd, c)
}

func newTerminalRunner(cmd *cobra.Command) *terminal.Runner {
	return &terminal.Runner{Exec: terminalExec, DebugOut: cmd.ErrOrStderr()}
}

func newTmuxRunner(cmd *cobra.Command, c *config.Config) *tmux.Runner {
	return &tmux.Runner{Socket: c.Runner.Tmux.Socket, Out: cmd.OutOrStdout(), DebugOut: cmd.ErrOrStderr()}
}

// refusedError says why mh starts no coordinator and what the user can do about
// it, so callers add no advice of their own.
type refusedError string

func (e refusedError) Error() string { return string(e) }

// noTerminalError means that the coordinator would run in the current terminal, but there's none.
type noTerminalError struct{ command string }

func (e *noTerminalError) Error() string {
	return "not started: there's no terminal here. In a terminal, run:\n  " + e.command
}

// serviceError means that the coordinator wasn't started in the current terminal,
// since a service that it needs isn't up.
type serviceError struct{ error }

func (e *serviceError) Unwrap() error { return e.error }

// focusError means that only going to the coordinator's window failed. What mh did
// before that, such as starting the coordinator, is done and printed.
type focusError struct{ err error }

func (e *focusError) Error() string { return "couldn't switch to the window: " + e.err.Error() }

func (e *focusError) Unwrap() error { return e.err }

func focus(cmd *cobra.Command, r runner.Runner, h runner.Handle) error {
	if err := r.Focus(cmd.Context(), h); err != nil {
		return &focusError{err}
	}
	return nil
}

// tryAgain is what mh adds to a service's error where a coordinator would have started.
func tryAgain(name, command string) error {
	return fmt.Errorf("the coordinator of %s wasn't started; to try again: %s", name, command)
}

// runFlags are the flags of mh task run.
type runFlags struct {
	cont, here bool
	profile    string
	roleArgs   []string // the flags of addRoleFlags, from repeatRoleFlags
	// created means that the task is new, so it can't have a coordinator yet.
	created bool
}

// withoutRoles returns the flags for a task that has the roles recorded already.
func (f runFlags) withoutRoles() runFlags { return runFlags{cont: f.cont, here: f.here} }

func taskRunCommand(name string, flags runFlags) string {
	argv := []string{"mh", "task", "run"}
	if flags.cont {
		argv = append(argv, "--continue")
	}
	if flags.here {
		argv = append(argv, "--here")
	}
	if flags.profile != "" {
		argv = append(argv, "--profile", flags.profile)
	}
	argv = append(argv, flags.roleArgs...)
	return runner.Quote(append(argv, name))
}

// repeatRoleFlags returns the arguments that give the flags of addRoleFlags again.
func repeatRoleFlags(cmd *cobra.Command) []string {
	f := cmd.Flags()
	var args []string
	for _, role := range config.RoleNames {
		if f.Changed(role) {
			args = append(args, "--"+role, f.Lookup(role).Value.String())
		}
	}
	values, _ := f.GetStringArray("role") // roleFlags reports the error
	for _, v := range values {
		args = append(args, "--role", v)
	}
	return args
}

// startCoordinator goes to the task's coordinator if one is live. Otherwise it
// starts one, in the task's window if that's open and its agent pane is free,
// else in a new window, and focuses it. With --here or the terminal runner, it
// starts one in the current terminal instead.
func startCoordinator(cmd *cobra.Command, l *config.Loaded, in harness.Launch, flags runFlags) error {
	// The mark goes once nothing is in the way any more, so that a start that fails keeps it.
	lift := func(byAgent bool) { liftWindDown(cmd, l, in, byAgent) }
	var said launch.Messages // a launch that waits for services builds twice
	noted := flags.created
	build := func() (runner.SessionSpec, error) {
		if err := refuseAgentStart(l, in); err != nil {
			return runner.SessionSpec{}, err
		}
		spec, msgs, err := launch.Coordinator(cmd.Context(), l, in, true)
		for _, w := range msgs.Warnings {
			if !slices.Contains(said.Warnings, w) {
				fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
			}
		}
		for _, n := range msgs.Notes {
			if !slices.Contains(said.Notes, n) {
				fmt.Fprintf(cmd.ErrOrStderr(), "mh: note: %s\n", n)
			}
		}
		said.Warnings = append(said.Warnings, msgs.Warnings...)
		said.Notes = append(said.Notes, msgs.Notes...)
		if err == nil && !noted {
			noteStart(cmd, l, in)
			noted = true
		}
		return spec, err
	}
	if flags.here || l.Config.Runner.InTerminal() {
		blocked := func() (bool, error) {
			err := checkTerminal(cmd, l.Config, in, flags)
			return err != nil, err
		}
		if stop, err := blocked(); stop {
			return err
		}
		return execCoordinator(cmd, l.Config, build, blocked, lift)
	}
	r := newTmuxRunner(cmd, l.Config)
	focusLive := func() (bool, error) {
		recs, err := session.List(in.TaskDir, in.Task)
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: checking the task's sessions: %v\n", err)
		}
		if c := session.Coordinator(recs); c != nil {
			return true, focusCoordinator(cmd, r, in.Task, c, lift)
		}
		return false, nil
	}
	if live, err := focusLive(); live {
		return err
	}
	h, open, err := r.Find(cmd.Context(), in.Task, in.TaskDir)
	if err != nil {
		return fmt.Errorf("%s runner: %w", r.Name(), err)
	}
	if open {
		return relaunchCoordinator(cmd, r, h, in.Task, in.TaskDir, build, func() error {
			return execCoordinator(cmd, l.Config, build, focusLive, lift)
		}, lift)
	}
	spec, err := build()
	if err != nil {
		return err
	}
	warnPath(cmd)
	h, err = r.Open(cmd.Context(), spec)
	if err != nil {
		return fmt.Errorf("%s runner: %w", r.Name(), err)
	}
	lift(false)
	printStarted(cmd, h, in.Task)
	return focus(cmd, r, h)
}

// errPaneFree keeps a relaunch that only looks at the pane from starting anything.
var errPaneFree = errors.New("the coordinator's pane is free")

// checkLaunch returns why startCoordinator would fail, as far as mh can tell before
// it writes anything, or else whether it would start a coordinator and not just
// focus a window. merged has the roles that aren't recorded yet.
func checkLaunch(cmd *cobra.Command, merged *config.Loaded, in harness.Launch, flags runFlags) (starts bool, err error) {
	c := merged.Config
	inTerminal := flags.here || c.Runner.InTerminal()
	if inTerminal {
		err := checkTerminal(cmd, c, in, flags)
		// Without --here, only a live coordinator is refused.
		if refused, ok := errors.AsType[refusedError](err); ok && !flags.here {
			return false, refusedError(fmt.Sprintf("%s, and mh task roles %s changes the task's roles while it runs", refused, in.Task))
		}
		if err != nil {
			return false, err
		}
	} else if starts, inTerminal, err = startsInTmux(cmd, newTmuxRunner(cmd, c), in); err != nil || !starts {
		return false, err
	}
	if err := refuseAgentStart(merged, in); err != nil {
		return false, err
	}
	argv, err := launch.Command(cmd.Context(), merged, in)
	if err != nil {
		return false, err
	}
	// In another tmux pane, the shell there reports a missing program.
	if inTerminal {
		if _, err := terminal.LookUp(argv); err != nil {
			return false, fmt.Errorf("terminal runner: %w", err)
		}
	}
	return true, nil
}

// startsInTmux is the part of checkLaunch for the tmux runner. own means that the
// coordinator would start in the current terminal, since that's its pane.
func startsInTmux(cmd *cobra.Command, r *tmux.Runner, in harness.Launch) (starts, own bool, err error) {
	recs, _ := session.Live(in.TaskDir) // startCoordinator reports the error
	if c := session.Coordinator(recs); c != nil {
		_, err := findCoordinator(cmd, r, in.Task, c)
		return false, false, err
	}
	h, open, err := r.Find(cmd.Context(), in.Task, in.TaskDir)
	if err != nil {
		return false, false, fmt.Errorf("%s runner: %w", r.Name(), err)
	}
	if !open {
		return true, false, nil
	}
	res, err := r.Relaunch(cmd.Context(), h, in.TaskDir, func() (runner.SessionSpec, error) { return runner.SessionSpec{}, errPaneFree })
	if errors.Is(err, errPaneFree) {
		return true, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("%s runner: %w", r.Name(), err)
	}
	own = res.Outcome == runner.PaneOwn && atTerminal(cmd)
	return own, own, nil
}

// checkTerminal returns why the coordinator can't start in the current terminal:
// there's none, or a coordinator is live or may be.
func checkTerminal(cmd *cobra.Command, c *config.Config, in harness.Launch, flags runFlags) error {
	terminal := atTerminal(cmd)
	var recs []*session.Record
	var err error
	if terminal {
		recs, err = session.List(in.TaskDir, in.Task)
	} else {
		recs, err = session.Live(in.TaskDir) // unlike List, writes nothing
	}
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: checking the task's sessions: %v\n", err)
	}
	var windows *tmux.Runner // where else a coordinator may be
	if flags.here && !c.Runner.InTerminal() {
		windows = newTmuxRunner(cmd, c)
	}
	if live := session.Coordinator(recs); live != nil {
		if windows != nil {
			h, found, err := windows.FindPane(cmd.Context(), live.TmuxPane)
			warnTmux(cmd, err)
			if found {
				return refusedError(fmt.Sprintf("the coordinator of %s is already running in tmux session %s (%s); mh task run %s goes to it", in.Task, h.Session, live.Process(), in.Task))
			}
		}
		return refusedError(fmt.Sprintf("the coordinator of %s is already running (%s); mh task stop %s ends it", in.Task, live.Process(), in.Task))
	}
	if !terminal {
		return &noTerminalError{command: taskRunCommand(in.Task, flags)}
	}
	if windows != nil {
		if use := agentPaneUse(cmd, windows, in.Task, in.TaskDir); use.why != "" {
			return refusedError(fmt.Sprintf("nothing was started: %s; mh task run %s goes to it", use.why, in.Task))
		}
	}
	return nil
}

// paneUse is what the task's recorded coordinator pane is in use for. why and what
// are empty for an idle shell, and for no such pane. possibleCoordinator also returns
// one for a coordinator that it finds without the pane.
type paneUse struct {
	why   string // for a message
	what  string // what to end to free the pane
	found bool   // there's such a pane
}

// stillStarting is why nothing starts in a pane whose shell has yet to run the
// command that mh submitted.
const stillStarting = "the coordinator is still starting in its pane"

func runningInPane(program string) string {
	return table.Printable(program) + " is running in the coordinator's pane"
}

// agentPaneUse looks at the task's recorded coordinator pane. A program there may
// be a coordinator that mh has no record of. In that pane itself, mh is what runs
// there, so only a harness that runs mh counts. After a restart, tmux reuses the
// pane's ID, so it has to be in the task's open window. A failed lookup is a warning.
func agentPaneUse(cmd *cobra.Command, r *tmux.Runner, name, taskDir string) paneUse {
	use, err := lookAtPane(cmd.Context(), r, name, taskDir)
	warnTmux(cmd, err)
	return use
}

// lookAtPane is agentPaneUse with the error of a failed lookup. By that alone, mh
// can't rule out that it runs in the pane.
func lookAtPane(ctx context.Context, r *tmux.Runner, name, taskDir string) (paneUse, error) {
	command, launching, ok, err := r.AgentCommand(ctx, name, taskDir)
	if (ok || err != nil) && tmux.InAgentPane(taskDir) {
		if p, herr := procx.Harness(os.Getpid()); isHarness(p, herr) {
			return paneUse{runningInPane(p.Name), table.Printable(p.Name), true}, err
		}
		return paneUse{found: true}, err
	}
	switch {
	case launching:
		return paneUse{stillStarting, "the coordinator", true}, err
	case command == "" || procx.IsShell(command):
		return paneUse{found: ok}, err
	}
	return paneUse{runningInPane(command), table.Printable(command), true}, err
}

// warnTmux reports a failed lookup of the task's window, unless tmux isn't
// installed: then there's no window.
func warnTmux(cmd *cobra.Command, err error) {
	if err != nil && !errors.Is(err, exec.ErrNotFound) {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: looking for the task's window: %v\n", err)
	}
}

// execCoordinator replaces mh with the coordinator, once the services it needs
// are up. The caller has made sure that nothing is in the way. blocked checks that
// again after the wait, and reports it if so. lift is as in startCoordinator.
func execCoordinator(cmd *cobra.Command, c *config.Config, build func() (runner.SessionSpec, error), blocked func() (bool, error), lift func(byAgent bool)) error {
	spec, err := build()
	if err != nil {
		return err
	}
	warnPath(cmd)
	if len(spec.Services) > 0 {
		if err := startServices(cmd, c, spec.Services); err != nil {
			return &serviceError{err}
		}
		if stop, err := blocked(); stop {
			return err
		}
		// The last conversation and the generated files may have changed too.
		if spec, err = build(); err != nil {
			return err
		}
	}
	r := newTerminalRunner(cmd)
	if _, err := terminal.LookUp(spec.AgentCommand); err == nil { // else Open fails
		lift(false)
	}
	if _, err := r.Open(cmd.Context(), spec); err != nil {
		return fmt.Errorf("%s runner: %w", r.Name(), err)
	}
	return nil
}

// findCoordinator returns the window of the live coordinator c.
func findCoordinator(cmd *cobra.Command, r runner.Runner, name string, c *session.Record) (runner.Handle, error) {
	h, found, err := r.FindPane(cmd.Context(), c.TmuxPane)
	if err != nil {
		return h, fmt.Errorf("%s runner: %w", r.Name(), err)
	}
	if !found {
		return h, refusedError(fmt.Sprintf("the coordinator of %s is already running outside tmux windows mh can see (%s); mh task stop %s ends it", name, c.Process(), name))
	}
	return h, nil
}

func focusCoordinator(cmd *cobra.Command, r runner.Runner, name string, c *session.Record, lift func(byAgent bool)) error {
	h, err := findCoordinator(cmd, r, name, c)
	if err != nil {
		return err
	}
	lift(false)
	fmt.Fprintf(cmd.OutOrStdout(), "coordinator already running in tmux session %s (%s)\n", h.Session, c.Process())
	return focus(cmd, r, h)
}

// relaunchCoordinator starts the coordinator in its open window h, or only
// focuses h when the agent pane isn't free. It calls build, which loads the
// task's config and writes the harness's files, only to start the coordinator.
// If mh itself runs in the agent pane, execHere starts it there. lift is as in
// startCoordinator.
func relaunchCoordinator(cmd *cobra.Command, r runner.Runner, h runner.Handle, name, dir string, build func() (runner.SessionSpec, error), execHere func() error, lift func(byAgent bool)) error {
	var buildErr error
	res, err := r.Relaunch(cmd.Context(), h, dir, func() (s runner.SessionSpec, err error) {
		s, buildErr = build()
		return s, buildErr
	})
	if buildErr != nil {
		return buildErr
	}
	if err != nil {
		return fmt.Errorf("%s runner: %w", r.Name(), err)
	}
	var why string
	byAgent := false
	switch res.Outcome {
	case runner.PaneReused, runner.PaneReplaced:
		lift(false)
		warnPath(cmd)
		printStarted(cmd, h, name)
		return focus(cmd, r, h)
	case runner.PaneOwn:
		// Without a terminal, an agent that mh has no record of probably ran mh as a tool call.
		if atTerminal(cmd) {
			return execHere()
		}
		why, byAgent = "mh itself runs in the coordinator's pane, without a terminal", true
	case runner.PaneBusy:
		why = runningInPane(res.Command)
	case runner.PaneLaunching:
		why = stillStarting
	case runner.PaneUnknown:
		why = "mh doesn't know which pane is the coordinator's. If none is running there, close the window and run mh task run " + name + " again"
	default:
		return fmt.Errorf("%s runner: unknown relaunch outcome %q", r.Name(), res.Outcome)
	}
	lift(byAgent)
	fmt.Fprintf(cmd.OutOrStdout(), "coordinator window already open in tmux session %s; nothing was started: %s\n", h.Session, why)
	return focus(cmd, r, h)
}

func printStarted(cmd *cobra.Command, h runner.Handle, name string) {
	fmt.Fprintf(cmd.OutOrStdout(), "coordinator started in tmux session %s, window %s\n", h.Session, name)
}

func warnPath(cmd *cobra.Command) {
	if w := launch.PathWarning(); w != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
	}
}
