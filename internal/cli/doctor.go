package cli

import (
	"errors"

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
		Long: "Check mh's setup, and say how to fix what's wrong. It changes nothing and uses no\n" +
			"network itself. But it asks each harness in use for its models, which can use it,\n" +
			"and runs the check of each service, which is your own command.\n" +
			"It exits 1 if a check fails, and 0 if there are only warnings.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sets, err := setFlags(cmd)
			if err != nil {
				return err
			}
			findings, err := runDoctor(cmd, version, config.Options{Sets: sets})
			if err != nil {
				return err
			}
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

// runDoctor runs the checks. Ctrl-C ends them, and the services' commands too.
func runDoctor(cmd *cobra.Command, version string, opts config.Options) ([]doctor.Finding, error) {
	ctx, stop := untilSignal(cmd)
	defer stop()
	findings := doctor.Run(ctx, doctor.Options{Version: version, Config: opts, ManagedDir: managedDir})
	if ctx.Err() != nil {
		return nil, errors.New("interrupted")
	}
	return findings, nil
}
