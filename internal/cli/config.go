package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
)

// loadConfig loads the layered config, applying --set, and prints warnings to
// stderr. On validation errors it returns both the config and the error.
func loadConfig(cmd *cobra.Command) (*config.Loaded, error) {
	sets, err := setFlags(cmd)
	if err != nil {
		return nil, err
	}
	return loadConfigWith(cmd, config.Options{Sets: sets})
}

// setFlags returns the --set values, after checking their shape.
func setFlags(cmd *cobra.Command) ([]string, error) {
	sets, err := cmd.Flags().GetStringArray("set")
	if err != nil {
		return nil, err
	}
	for _, s := range sets {
		if err := config.CheckSet(s); err != nil {
			return nil, Usagef("--set %q: %v", s, err)
		}
	}
	return sets, nil
}

// loadConfigWith is loadConfig with explicit options instead of --set.
func loadConfigWith(cmd *cobra.Command, opts config.Options) (*config.Loaded, error) {
	l, err := config.Load(cmd.Context(), opts)
	if l != nil {
		printWarnings(cmd, l.Warnings)
	}
	if err != nil && l != nil {
		err = invalidConfig(err)
	}
	return l, err
}

// withTaskError returns what to print of err, loadConfig's, and terr, task.Config's
// on top of the same config. terr repeats err's errors, except for those about
// profiles, which come first.
func withTaskError(err, terr error) error {
	var loaded, merged interface{ Unwrap() []error }
	if !errors.As(err, &loaded) || !errors.As(terr, &merged) {
		return cmp.Or(terr, err)
	}
	var own []error
	for _, e := range loaded.Unwrap() {
		if !slices.ContainsFunc(merged.Unwrap(), func(t error) bool { return t.Error() == e.Error() }) {
			own = append(own, e)
		}
	}
	if len(own) == 0 {
		return terr
	}
	return errors.Join(invalidConfig(errors.Join(own...)), terr)
}

func printWarnings(cmd *cobra.Command, warnings []config.Warning) {
	for _, w := range warnings {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
	}
}

// invalidConfig introduces err, config.Load's. A check that was cut short doesn't show
// that the config is invalid.
func invalidConfig(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("the config wasn't fully checked:\n%w", err)
	}
	return fmt.Errorf("invalid config:\n%w", err)
}

func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect and edit mh's configuration",
	}
	var taskHint string
	var asJSON bool
	show := &cobra.Command{
		Use:   "show",
		Short: "Print the effective config and where each value came from",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("task") && taskHint == "" {
				return Usagef("--task needs a task name or issue reference")
			}
			l, err := loadConfig(cmd)
			if l == nil {
				return err
			}
			if taskHint != "" {
				e, terr := findManagedTask(cmd, l.Config, taskHint)
				if terr != nil {
					return errors.Join(err, terr)
				}
				merged, terr := task.Config(cmd.Context(), l, e.Dir, e.File)
				if merged == nil {
					return errors.Join(err, terr)
				}
				err = withTaskError(err, terr)
				l = merged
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
	show.Flags().StringVar(&taskHint, "task", "", "print the config as this task sees it, with its recorded roles (name or issue reference)")
	show.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	_ = show.RegisterFlagCompletionFunc("task", completeTaskNames)
	cmd.AddCommand(show, newConfigGetCmd(), newConfigListCmd(), newConfigSetCmd(), newConfigEditCmd())
	return cmd
}

func newConfigGetCmd() *cobra.Command {
	var source bool
	cmd := &cobra.Command{
		Use:   "get <key>",
		Short: "Print one effective value: strings as is, everything else as TOML",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := config.SplitKey(args[0])
			if err != nil {
				return Usagef("%q: %v", args[0], err)
			}
			l, err := loadConfig(cmd)
			if l == nil {
				return err
			}
			v, gerr := l.Get(path)
			if gerr != nil {
				return errors.Join(err, gerr)
			}
			out := v.Raw()
			if source {
				out += "  # " + v.Source
			}
			fmt.Fprintln(cmd.OutOrStdout(), out)
			return err
		},
	}
	cmd.Flags().BoolVar(&source, "source", false, "also print where the value came from, as value  # source")
	return cmd
}

func newConfigListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list [<prefix>]",
		Short: "Print the effective config one key per line, with where each value came from",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var prefix []string
			if len(args) > 0 {
				var err error
				if prefix, err = config.SplitKey(args[0]); err != nil {
					return Usagef("%q: %v", args[0], err)
				}
			}
			l, err := loadConfig(cmd)
			if l == nil {
				return err
			}
			found := false
			for _, v := range l.Values() {
				if len(v.Path) >= len(prefix) && slices.Equal(v.Path[:len(prefix)], prefix) {
					found = true
					fmt.Fprintf(cmd.OutOrStdout(), "%s = %s  # %s\n", v.Key(), v.TOML(), v.Source)
				}
			}
			if r := config.Renamed(prefix); r != nil {
				return errors.Join(err, r)
			}
			if !found {
				return errors.Join(err, fmt.Errorf("nothing is set at %s", config.KeyPath(prefix...)))
			}
			return err
		},
	}
}

func newConfigSetCmd() *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:   "set <key> <value>",
		Short: "Set one key in a config file, keeping the file's comments and order",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := config.SplitKey(args[0])
			if err != nil {
				return Usagef("%q: %v", args[0], err)
			}
			if cmd.Flags().Changed("file") && file == "" {
				return Usagef("--file needs a file name")
			}
			res, err := config.Set(cmd.Context(), path, args[1], file)
			if errors.Is(err, config.ErrNotConfigFile) {
				return Usagef("--file: %v", err)
			}
			if err != nil {
				return err
			}
			printWarnings(cmd, res.Warnings)
			format := "%s is already %s in %s\n"
			if res.Changed {
				format = "set %s = %s in %s\n"
			}
			fmt.Fprintf(cmd.OutOrStdout(), format, res.Value.Key(), res.Value.TOML(), res.Value.Source)
			return nil
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "the file to change: config.toml, or a .toml file in config.d/ (default: the one that sets the key)")
	return cmd
}

func newConfigEditCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "edit",
		Short: "Open config.toml in $VISUAL or $EDITOR, then check the config",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			file, _, err := config.Files()
			if err != nil {
				return err
			}
			editor := os.Getenv("VISUAL")
			if editor == "" {
				editor = os.Getenv("EDITOR")
			}
			if editor == "" {
				return fmt.Errorf("neither $VISUAL nor $EDITOR is set; set one, or edit %s yourself", file)
			}
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				return err
			}
			eerr := runEditor(cmd, editor, file)
			_, err = loadConfigWith(cmd, config.Options{FilesOnly: true})
			return errors.Join(eerr, err)
		},
	}
}

// runEditor runs editor, a shell command such as "code --wait", on file.
func runEditor(cmd *cobra.Command, editor, file string) error {
	// Ctrl-C in the editor also reaches mh, which must outlive it. Ignoring the
	// signals instead would make the editor ignore them too.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGQUIT)
	defer signal.Stop(sigs)

	c := exec.CommandContext(cmd.Context(), "sh", "-c", editor+` "$1"`, "sh", file)
	c.Stdin, c.Stdout, c.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
	if err := c.Run(); err != nil {
		return fmt.Errorf("editor %q: %w", editor, err)
	}
	return nil
}
