package cli

import (
	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/doctor"
)

// managedDir replaces Claude Code's folder for managed settings; tests set it.
var managedDir string

func newDoctorCmd(version string) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check mh's setup, and say how to fix what's wrong",
		Long: "Check mh's setup, and say how to fix what's wrong. It changes nothing and uses no network.\n" +
			"It exits 1 if a check fails, and 0 if there are only warnings.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sets, err := setFlags(cmd)
			if err != nil {
				return err
			}
			findings := doctor.Run(cmd.Context(), doctor.Options{Version: version, Config: config.Options{Sets: sets}, ManagedDir: managedDir})
			if asJSON {
				err = writeJSON(cmd.OutOrStdout(), findings)
			} else {
				err = doctor.Write(cmd.OutOrStdout(), findings)
			}
			if err == nil && doctor.Failed(findings) {
				err = &ExitError{Code: ExitFailure}
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}
