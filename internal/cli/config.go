package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
)

// loadConfig loads the layered config, applying --set, and prints warnings to
// stderr. On validation errors it returns both the config and the error.
func loadConfig(cmd *cobra.Command) (*config.Loaded, error) {
	sets, err := cmd.Flags().GetStringArray("set")
	if err != nil {
		return nil, err
	}
	for _, s := range sets {
		if err := config.CheckSet(s); err != nil {
			return nil, Usagef("--set %q: %v", s, err)
		}
	}
	l, err := config.Load(cmd.Context(), config.Options{Sets: sets})
	if l != nil {
		for _, w := range l.Warnings {
			fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
		}
	}
	if err != nil && l != nil {
		err = fmt.Errorf("invalid config:\n%w", err)
	}
	return l, err
}

func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect mh's configuration",
	}
	var asJSON bool
	show := &cobra.Command{
		Use:   "show",
		Short: "Print the effective config and where each value came from",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			l, err := loadConfig(cmd)
			if l == nil {
				return err
			}
			var werr error
			if asJSON {
				werr = l.WriteJSON(cmd.OutOrStdout())
			} else {
				werr = l.WriteTOML(cmd.OutOrStdout())
			}
			if err != nil {
				return err
			}
			return werr
		},
	}
	show.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	cmd.AddCommand(show)
	return cmd
}
