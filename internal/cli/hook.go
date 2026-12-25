package cli

import (
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/hook"
)

// newHookCmd always succeeds: the harness takes exit code 2, which usage errors
// and Go's panics have, as an order to block the agent. So it parses no flags
// and takes any arguments.
func newHookCmd(version string) *cobra.Command {
	return &cobra.Command{
		Use:                "hook <event> [<harness>]",
		Short:              "Handle a harness hook: " + strings.Join(hook.Events(), ", "),
		Hidden:             true,
		DisableFlagParsing: true,
		Args:               cobra.ArbitraryArgs,
		Run: func(cmd *cobra.Command, args []string) {
			defer func() { _ = recover() }()
			in := hook.Input{
				Stdin: cmd.InOrStdin(), Stdout: cmd.OutOrStdout(),
				Getenv: os.Getenv, PID: os.Getpid(), Now: time.Now(), Version: version,
			}
			if len(args) > 0 {
				in.Event = args[0]
			}
			if len(args) > 1 {
				in.Harness = args[1]
			}
			hook.Run(cmd.Context(), in)
		},
	}
}
