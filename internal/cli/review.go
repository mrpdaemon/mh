package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/review"
	"github.com/mrpdaemon/mh/internal/table"
)

func newReviewCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "review",
		Short: "Work with tasks that review pull requests",
	}
	cmd.AddCommand(newReviewRefreshCmd())
	return cmd
}

func newReviewRefreshCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "refresh [<task>]",
		Short: "Bring a review task's pull requests up to date",
		Long: "Look up each pull request of a review task, fetch its newest commit, and move its worktree\n" +
			"there. A worktree with changes, or whose HEAD isn't where mh left it, stays where it is.\n" +
			"What GitHub says about the pull request, and its diffs, go to prs/<repo>-pr-<n>/ in the\n" +
			"task's folder.\n\n" +
			"It prints a line per pull request. If one can't be looked up or fetched, the others are\n" +
			"still done, and it exits 1.\n\n" +
			"<task> defaults to the task containing the current directory, else $MH_TASK.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(completeTaskNames),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gates.Refused(cmd.CommandPath()); err != nil {
				return err
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			e, err := findTask(cmd, l.Config, firstArg(args))
			if err != nil {
				return err
			}
			rep, err := review.Refresh(cmd.Context(), l.Config, e)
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
				printRefresh(cmd.OutOrStdout(), rep)
			}
			if err == nil && rep.Failures() > 0 {
				return &ExitError{Code: ExitFailure}
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func printRefresh(out io.Writer, rep *review.Report) {
	if len(rep.PRs) == 0 {
		fmt.Fprintf(out, "%s has no pull requests\n", rep.Task)
	}
	for _, pr := range rep.PRs {
		fmt.Fprintln(out, table.Printable(refreshLine(pr)))
		for _, n := range pr.Notes {
			fmt.Fprintf(out, "  note: %s\n", table.Printable(n))
		}
	}
}

func refreshLine(pr *review.PR) string {
	name, why := fmt.Sprintf("%s#%d: ", pr.Repo, pr.Number), strings.Join(pr.Reasons, ", ")
	var parts []string
	switch pr.Result {
	case review.Failed:
		return name + why
	case review.Moved:
		parts = append(parts, fmt.Sprintf("moved from %s to %s", shortSHA(pr.From), shortSHA(pr.To)))
	case review.Unchanged:
		parts = append(parts, "unchanged at "+shortSHA(pr.From))
		if why != "" {
			parts[0] += ", but its worktree isn't as mh left it: " + why
		}
	case review.NotMoved:
		parts = append(parts, fmt.Sprintf("not moved from %s to %s: %s", shortSHA(pr.From), shortSHA(pr.To), why))
	}
	if pr.State != github.Open {
		parts = append(parts, pr.State)
	}
	switch pr.NewAnswers {
	case 0:
	case 1:
		parts = append(parts, "1 new answer")
	default:
		parts = append(parts, fmt.Sprintf("%d new answers", pr.NewAnswers))
	}
	if pr.Requested {
		parts = append(parts, "your review is requested")
	}
	return name + strings.Join(parts, "; ")
}
