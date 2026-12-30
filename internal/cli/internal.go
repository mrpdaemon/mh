package cli

import (
	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/fakeagent"
	"github.com/mrpdaemon/mh/internal/fakegh"
	"github.com/mrpdaemon/mh/internal/service"
)

// ExitError ends a command with a specific exit code and no message.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return "" }

func newInternalCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:    "internal",
		Short:  "Commands for mh's own use and tests",
		Hidden: true,
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "fake-agent",
		Short: "A fake headless harness for tests, scripted by $MH_FAKE_SCRIPT",
		// The fake agent parses its own flags.
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if code := fakeagent.Run(args, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()); code != 0 {
				return &ExitError{Code: code}
			}
			return nil
		},
	}, &cobra.Command{
		Use:                "fake-gh",
		Short:              "A fake gh for tests, with its state in the folder $MH_FAKE_GH",
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if code := fakegh.Run(args, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()); code != 0 {
				return &ExitError{Code: code}
			}
			return nil
		},
	}, &cobra.Command{
		Use:   "run-service <file>",
		Short: "Become a service, with the start command that mh service start wrote to <file>",
		Args:  cobra.ExactArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return service.RunProcess(args[0]) },
	})
	return cmd
}
