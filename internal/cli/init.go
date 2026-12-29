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
	var o setup.Options
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Set up mh: ask for the main settings, the roles and the repos, then write the config files",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			o.In, o.Out, o.Width, o.LookPath = cmd.InOrStdin(), out, terminalWidth(out), exec.LookPath
			if err := setup.Run(cmd.Context(), o); err != nil {
				return err
			}
			// What doctor finds doesn't change the exit code: the config is written, and the rest may come later.
			fmt.Fprint(out, "\nChecking the setup:\n\n")
			findings, err := runDoctor(cmd, version, config.Options{FilesOnly: true})
			if err != nil {
				return err
			}
			return doctor.Write(out, findings)
		},
	}
	cmd.Flags().BoolVar(&o.Yes, "yes", false, "take the defaults without asking, and register no repos")
	cmd.Flags().BoolVar(&o.WithoutTmux, "without-tmux", false, "if tmux isn't installed, set up mh without it")
	return cmd
}
