package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/deliver"
	"github.com/mrpdaemon/mh/internal/table"
)

func newTaskSyncCmd() *cobra.Command {
	var repos []string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "sync [<task>]",
		Short: "Move a task's branches to where their pull requests are",
		Long: "Move each branch of a task that has a pull request to where it is on GitHub, or to the\n" +
			"head of its merged pull request if it's gone there, in the repos on GitHub that are\n" +
			"delivered by pull request. GitHub replaces the heads of a stack when a pull request below\n" +
			"them is merged, and the local branches don't follow by themselves.\n\n" +
			"A branch only moves if each of its commits is in its new history, or in an earlier state of\n" +
			"the branch or its pull request that mh knows was replaced. Otherwise it's refused and\n" +
			"stays where it is, as it does if its worktree has uncommitted changes, an unfinished\n" +
			"rebase or merge, or a builder that mh started. mh never rebases. It asks GitHub once,\n" +
			"fetches, and exits 1 if any branch was refused.\n\n" +
			"<task> defaults to the task containing the current directory, else $MH_TASK.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(completeTaskNames),
		RunE: func(cmd *cobra.Command, args []string) error {
			if slices.Contains(repos, "") {
				return Usagef("--repo must not be empty")
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			e, err := findTask(cmd, l.Config, firstArg(args))
			if err != nil {
				return err
			}
			rep, err := deliver.Sync(cmd.Context(), l.Config, e, repos)
			if rep == nil {
				return err
			}
			if asJSON {
				if err := writeJSON(cmd.OutOrStdout(), rep); err != nil {
					return err
				}
			} else {
				for _, w := range rep.Warnings {
					fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
				}
				printSync(cmd.OutOrStdout(), rep)
			}
			if err == nil && rep.Refused() > 0 {
				return &ExitError{Code: ExitFailure}
			}
			return err
		},
	}
	cmd.Flags().StringArrayVar(&repos, "repo", nil, "only this repo (repeatable)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	_ = cmd.RegisterFlagCompletionFunc("repo", func(cmd *cobra.Command, _ []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return completeRepoNames(true)(cmd, repos, toComplete)
	})
	return cmd
}

func printSync(out io.Writer, rep *deliver.SyncReport) {
	if len(rep.Branches) == 0 {
		fmt.Fprintf(out, "%s has no branches in a repo on GitHub that's delivered by pull request\n", rep.Task)
	}
	for _, b := range rep.Branches {
		line := fmt.Sprintf("%s: %s: %s", b.Repo, b.Branch, b.Result)
		if b.Result == deliver.SyncMoved {
			line += fmt.Sprintf(" from %s to %s", shortSHA(b.From), shortSHA(b.To))
		}
		if b.PR != nil {
			line += fmt.Sprintf(", PR #%d %s", b.PR.Number, b.PR.State)
		}
		if b.Reason != "" {
			line += ": " + b.Reason
		}
		fmt.Fprintln(out, table.Printable(line))
		const most = 10
		for _, c := range b.Commits[:min(most, len(b.Commits))] {
			subject, _, _ := strings.Cut(c.Message, "\n")
			fmt.Fprintf(out, "    %s %s\n", shortSHA(c.SHA), table.Printable(subject))
		}
		if more := len(b.Commits) - most; more > 0 {
			fmt.Fprintf(out, "    and %d more\n", more)
		}
		if b.Command != "" {
			them, where := "them", ""
			if len(b.Commits) == 1 {
				them = "it"
			}
			if b.Worktree != "" {
				where = " in " + b.Worktree
			}
			fmt.Fprintf(out, "  to keep %s on top of what's on the remote, run%s: %s\n", them, where, table.Printable(b.Command))
		}
		if b.Note != "" {
			fmt.Fprintf(out, "  note: %s\n", table.Printable(b.Note))
		}
	}
}
