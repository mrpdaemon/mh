// Package cli wires the mh cobra commands. Commands stay thin and call into
// the other internal packages.
package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
)

// Exit codes (design §4).
const (
	ExitOK      = 0
	ExitFailure = 1
	ExitUsage   = 2
)

// UsageError marks an error as a command-line usage error, which exits with ExitUsage.
type UsageError struct{ Err error }

func (e *UsageError) Error() string { return e.Err.Error() }
func (e *UsageError) Unwrap() error { return e.Err }

// Usagef returns a UsageError with a formatted message.
func Usagef(format string, a ...any) error {
	return &UsageError{Err: fmt.Errorf(format, a...)}
}

// usageArgs wraps a cobra argument validator so its errors count as usage errors.
func usageArgs(v cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		err := v(cmd, args)
		var ue *UsageError
		if err != nil && !errors.As(err, &ue) {
			return &UsageError{Err: err}
		}
		return err
	}
}

func newRoot(version string, stdout, stderr io.Writer) *cobra.Command {
	root := &cobra.Command{
		Use:           "mh",
		Short:         "Run software work as tasks: one folder per task, one git worktree per repo",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	// Set before InitDefaultCompletionCmd, which captures the output writer.
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &UsageError{Err: err}
	})
	root.PersistentFlags().StringArray("set", nil, "override a config key, as key=value (repeatable)")
	root.AddCommand(newVersionCmd(version), newInitCmd(version), newConfigCmd(), newProfileCmd(), newRepoCmd(), newTaskCmd(version), newReviewCmd(version), newCleanupCmd(), newDoctorCmd(version), newUpCmd(version), newDownCmd(), newRoleCmd(version), newAgentCmd(version), newServiceCmd(),
		newInstallCmd(version), newHookCmd(version), newInternalCmd())
	// Add cobra's built-in commands now so enforceUsageErrors covers them too.
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	enforceUsageErrors(root)
	return root
}

// enforceUsageErrors makes argument errors and unknown subcommands exit with
// ExitUsage across the command tree. Without it, cobra prints help and exits 0
// for an unknown subcommand of a group. It only covers commands added before it
// runs, so every command is added inside newRoot, and groups have no RunE, or Args of their own.
func enforceUsageErrors(c *cobra.Command) {
	switch {
	case !c.Runnable() && c.HasSubCommands():
		c.Args = unknownSubcommand
		c.RunE = func(cmd *cobra.Command, _ []string) error { return cmd.Help() }
	case c.Args != nil:
		c.Args = usageArgs(c.Args)
	}
	for _, sub := range c.Commands() {
		enforceUsageErrors(sub)
	}
}

func unknownSubcommand(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	msg := fmt.Sprintf("unknown command %q for %q", args[0], cmd.CommandPath())
	if s := cmd.SuggestionsFor(args[0]); len(s) > 0 {
		msg += "\n\nDid you mean this?\n\t" + strings.Join(s, "\n\t")
	}
	return &UsageError{Err: errors.New(msg)}
}

// Execute runs mh with args and returns the process exit code.
func Execute(version string, args []string, stdout, stderr io.Writer) int {
	return execute(version, args, nil, stdout, stderr)
}

// execute is Execute with stdin; nil means os.Stdin.
func execute(version string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	root := newRoot(version, stdout, stderr)
	if stdin != nil {
		root.SetIn(stdin)
	}
	root.SetArgs(args)
	cmd, err := root.ExecuteC()
	if err == nil {
		return ExitOK
	}
	var xe *ExitError
	if errors.As(err, &xe) {
		return xe.Code
	}
	fmt.Fprintf(stderr, "mh: %v\n", err)
	var ue *UsageError
	if errors.As(err, &ue) {
		fmt.Fprintf(stderr, "Run '%s --help' for usage.\n", cmd.CommandPath())
		return ExitUsage
	}
	return ExitFailure
}
