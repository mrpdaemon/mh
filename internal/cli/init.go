package cli

import (
	"os/exec"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/setup"
)

func newInitCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Set up mh: ask for the main settings and the repos, then write the config files",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return setup.Run(cmd.Context(), setup.Options{
				Yes: yes, In: cmd.InOrStdin(), Out: cmd.OutOrStdout(), LookPath: exec.LookPath,
			})
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "take the defaults without asking, and register no repos")
	return cmd
}
