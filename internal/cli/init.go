package cli

import (
	"fmt"
	"os/exec"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/doctor"
	"github.com/mrpdaemon/mh/internal/setup"
)

func newInitCmd(version string) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Set up mh: ask for the main settings and the repos, then write the config files",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			if err := setup.Run(cmd.Context(), setup.Options{Yes: yes, In: cmd.InOrStdin(), Out: out, LookPath: exec.LookPath}); err != nil {
				return err
			}
			// What doctor finds doesn't change the exit code: the config is written, and the rest may come later.
			fmt.Fprint(out, "\nChecking the setup:\n\n")
			return doctor.Write(out, doctor.Run(cmd.Context(), doctor.Options{
				Version: version, Config: config.Options{FilesOnly: true}, ManagedDir: managedDir,
			}))
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "take the defaults without asking, and register no repos")
	return cmd
}
