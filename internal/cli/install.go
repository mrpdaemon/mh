package cli

import (
	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/harness/claudecode"
)

func newInstallCmd(version string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install mh integrations",
	}
	var global bool
	cc := &cobra.Command{
		Use:   "claude-code",
		Short: "Generate and validate the Claude Code plugin; with --global, install it for your user",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return claudecode.Install(cmd.Context(), version, global, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	cc.Flags().BoolVar(&global, "global", false, "also install the plugin through a local marketplace, so sessions you start by hand get /mh:new-task, /mh:task-summary, /mh:find-task-repos and /mh:cleanup-branches")
	cmd.AddCommand(cc)
	return cmd
}
