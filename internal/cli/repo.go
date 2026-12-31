package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/task"
)

func newRepoCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "repo",
		Short: "Manage the registered repos",
	}
	cmd.AddCommand(newRepoAddCmd(), newRepoListCmd(), newRepoRmCmd(), newRepoSyncCmd(), newRepoInitCmd())
	return cmd
}

// completeRepoNames completes registered repo names, leaving out ones already given.
func completeRepoNames(multi bool) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if !multi && len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		l, _ := loadConfig(cmd)
		if l == nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		var names []string
		for n := range l.Config.Repos {
			if !slices.Contains(args, n) {
				names = append(names, n)
			}
		}
		slices.Sort(names)
		return names, cobra.ShellCompDirectiveNoFileComp
	}
}

func newRepoAddCmd() *cobra.Command {
	var o repo.AddOptions
	cmd := &cobra.Command{
		Use:   "add <path|url>",
		Short: "Register a main checkout, cloning it into code_dir first if given a URL",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if o.Kind != "" && o.Kind != repo.KindGit && o.Kind != repo.KindGitHub {
				return Usagef("--kind must be git or github")
			}
			if o.Delivery != "" && o.Delivery != repo.DeliveryMerge && o.Delivery != repo.DeliveryPR {
				return Usagef("--delivery must be merge or pr")
			}
			if o.Stacking != "" && o.Stacking != config.StackingManual && o.Stacking != config.StackingGhStack {
				return Usagef("--stacking must be manual or gh-stack")
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			o.Source = args[0]
			o.Out = cmd.ErrOrStderr()
			a, err := repo.Add(cmd.Context(), l, o)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "added repo %s: %s (%s, delivery %s) in %s\n", a.Name, a.Path, a.Kind, a.Delivery, l.ReposFile)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.Name, "name", "", "repo name (default: the folder or URL basename)")
	f.StringVar(&o.Kind, "kind", "", "git or github (default: detected from origin)")
	f.StringVar(&o.Delivery, "delivery", "", "merge or pr (default: pr for github, else merge)")
	f.StringVar(&o.Stacking, "stacking", "", "manual, or gh-stack for a GitHub repo: how its stacked pull requests are made (default: manual)")
	f.StringVar(&o.Label, "label", "", "label shown in menus (default: the name)")
	f.StringVar(&o.DefaultBranch, "default-branch", "", "default branch (default: detected from origin/HEAD at use time)")
	return cmd
}

func newRepoListCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the registered repos",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			infos := repo.List(cmd.Context(), l.Config)
			out := cmd.OutOrStdout()
			if asJSON {
				if infos == nil {
					infos = []repo.Info{}
				}
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(infos)
			}
			if len(infos) == 0 {
				fmt.Fprintln(out, "no repos registered; add one with mh repo add <path|url>")
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tLABEL\tKIND\tDELIVERY\tDEFAULT\tPATH")
			for _, i := range infos {
				path := i.Path
				if !i.Exists {
					path += " (missing)"
				}
				branch := i.DefaultBranch
				if branch == "" {
					branch = "-"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", i.Name, i.Label, i.Kind, i.Delivery, branch, path)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func newRepoRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "rm <name>",
		Short:             "Unregister a repo; its checkout is left alone",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeRepoNames(false),
		RunE: func(cmd *cobra.Command, args []string) error {
			l, err := loadConfig(cmd)
			if l == nil {
				return err
			}
			// Validation errors don't block removal, which may be how they get fixed.
			if err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %v\n", err)
			}
			r := l.Config.Repos[args[0]]
			if err := l.RemoveRepo(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "removed repo %s from %s; %s is untouched\n", args[0], l.ReposFile, r.Path)
			return nil
		},
	}
}

func newRepoSyncCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "sync [name...]",
		Short:             "Update each repo's default branch from origin",
		Args:              cobra.ArbitraryArgs,
		ValidArgsFunction: completeRepoNames(true),
		RunE: func(cmd *cobra.Command, args []string) error {
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			results, err := repo.Sync(cmd.Context(), l.Config, args)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			var failed []string
			for _, r := range results {
				switch {
				case r.Err != nil:
					failed = append(failed, r.Repo)
					fmt.Fprintf(cmd.ErrOrStderr(), "%s: FAILED: %v\n", r.Repo, r.Err)
				case r.Pulled:
					fmt.Fprintf(out, "%s: pulled %s\n", r.Repo, r.Branch)
				default:
					fmt.Fprintf(out, "%s: fetched %s\n", r.Repo, r.Branch)
				}
			}
			if len(failed) > 0 {
				return fmt.Errorf("sync failed for: %s", strings.Join(failed, ", "))
			}
			return nil
		},
	}
}

func newRepoInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Re-run init for the task worktree containing the current directory",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			return task.RunInit(cmd.Context(), l.Config, cwd, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
}
