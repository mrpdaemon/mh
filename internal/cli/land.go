package cli

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/deliver"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/table"
	"github.com/mrpdaemon/mh/internal/task"
)

func newTaskPreviewCmd() *cobra.Command {
	var repos []string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "preview [<task>]",
		Short: "Show what landing a task would push, and what stands in its way",
		Long: "Show what landing a task would push to each repo's default branch: the commits, the\n" +
			"changed files, what the final review covered, and every problem that would stop the\n" +
			"landing. It fetches the default branches and changes nothing else, and it exits 0 even\n" +
			"if there are problems.\n\n" +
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
			rep, err := deliver.Preview(cmd.Context(), l.Config, e, repos)
			if err != nil {
				return err
			}
			for _, r := range rep.Repos {
				for _, w := range r.Warnings {
					fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s: %s\n", r.Repo, w)
				}
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, rep)
			}
			if len(rep.Repos) == 0 {
				fmt.Fprintf(out, "%s has no repos\n", rep.Task)
			}
			for i, r := range rep.Repos {
				if i > 0 {
					fmt.Fprintln(out)
				}
				printPreview(out, r, time.Now())
			}
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&repos, "repo", nil, "only this repo (repeatable)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	_ = cmd.RegisterFlagCompletionFunc("repo", func(cmd *cobra.Command, _ []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return completeRepoNames(true)(cmd, repos, toComplete)
	})
	return cmd
}

// A name such as HEAD would approve whatever is there.
var commitIDArg = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)

func newTaskLandCmd() *cobra.Command {
	var o deliver.Options
	cmd := &cobra.Command{
		Use:   "land [<task>] --repo <r> --approved <sha>",
		Short: "Push a task's approved work to a repo's default branch, and record it",
		Long: "Push HEAD of a task's worktree to the repo's default branch, record the landing, and sync\n" +
			"the main checkout. It never forces. First it runs every check that mh task preview shows,\n" +
			"and checks that HEAD is the approved commit, or the same change with the same commit\n" +
			"messages after a rebase. If anything is wrong, it pushes nothing.\n\n" +
			"On a terminal, --approved can be left out: mh then shows the preview and asks.\n\n" +
			"A frozen task is refused.\n\n" +
			"<task> defaults to the task containing the current directory, else $MH_TASK.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(completeActiveTasks),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gates.Refused(cmd.CommandPath()); err != nil {
				return err
			}
			ask := !cmd.Flags().Changed("approved")
			switch {
			case len(args) == 1 && args[0] == "": // such as an unset shell variable
				return Usagef("<task> must not be empty")
			case o.Repo == "":
				return Usagef("--repo is required")
			case cmd.Flags().Changed("worktree") && o.Worktree == "":
				return Usagef("--worktree must not be empty")
			case ask && (!isTerminal(cmd.InOrStdin()) || !isTerminal(cmd.OutOrStdout())):
				return Usagef("--approved is required when stdin and stdout aren't a terminal")
			case !ask && !commitIDArg.MatchString(o.Approved):
				return Usagef("--approved must be a commit ID of at least 7 hex digits, not %q", o.Approved)
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			e, err := findTask(cmd, l.Config, firstArg(args))
			if err != nil {
				return err
			}
			if err := task.CheckFrozen(e.Dir, e.FullName()); err != nil {
				return err
			}
			if ask {
				r, err := deliver.Check(cmd.Context(), l.Config, e, o)
				if err != nil {
					return fmt.Errorf("%w %s", err, deliver.NothingPushed)
				}
				if err := confirmLanding(cmd, r); err != nil {
					return err
				}
				o.Approved = r.Head
			}
			res, err := deliver.Land(cmd.Context(), l.Config, e, o)
			var refused *deliver.RefusedError
			if errors.As(err, &refused) {
				w := cmd.ErrOrStderr()
				fmt.Fprintf(w, "mh: can't land %s:\n", refused.Repo)
				for _, p := range refused.Problems {
					fmt.Fprintf(w, "  - %s: %s\n", p.Check, table.Printable(p.Message))
				}
				fmt.Fprintln(w, deliver.NothingPushed)
				return &ExitError{Code: ExitFailure}
			}
			if err != nil {
				return err
			}
			printLanding(cmd, res, time.Now())
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.Repo, "repo", "", "the repo to land in (required)")
	f.StringVar(&o.Approved, "approved", "", "ID of the commit the user approved, at least 7 hex digits (default: ask, on a terminal)")
	f.StringVar(&o.Worktree, "worktree", "", "land from this worktree folder of the task (default: the one named after the repo)")
	f.BoolVar(&o.Unreviewed, "unreviewed", false, "land without a final review that covers HEAD")
	_ = cmd.RegisterFlagCompletionFunc("repo", func(cmd *cobra.Command, _ []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return completeRepoNames(true)(cmd, nil, toComplete)
	})
	_ = cmd.RegisterFlagCompletionFunc("worktree", func(cmd *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return taskWorktrees(cmd, firstArg(args), o.Repo), cobra.ShellCompDirectiveNoFileComp
	})
	return cmd
}

func taskWorktrees(cmd *cobra.Command, hint, repo string) []string {
	l, _ := loadConfig(cmd)
	if l == nil {
		return nil
	}
	e, err := findTask(cmd, l.Config, hint)
	if err != nil || e.File == nil {
		return nil
	}
	var dirs []string
	for _, w := range e.File.Worktrees {
		if repo == "" || w.Repo == repo {
			dirs = append(dirs, w.Dir)
		}
	}
	return dirs
}

// confirmLanding shows what would land and asks the user to approve it. It
// returns an error unless they do.
func confirmLanding(cmd *cobra.Command, r *deliver.Repo) error {
	out := cmd.OutOrStdout()
	printPreview(out, r, time.Now())
	if len(r.Problems) > 0 {
		return fmt.Errorf("can't land %s because of the problems above %s", r.Repo, deliver.NothingPushed)
	}
	question := fmt.Sprintf("Land %s on %s?", shortSHA(r.Head), r.DefaultBranch)
	if r.AlreadyLanded {
		if r.Recorded() != nil {
			return nil
		}
		question = fmt.Sprintf("Record %s as landed on %s?", shortSHA(r.Head), r.DefaultBranch)
	}
	if confirm(cmd, question) {
		return nil
	}
	return fmt.Errorf("not approved %s", deliver.NothingPushed)
}

func printLanding(cmd *cobra.Command, res *deliver.Result, now time.Time) {
	out, rec := cmd.OutOrStdout(), res.Record
	for _, w := range res.Warnings {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
	}
	switch {
	case res.Pushed:
		commits := "1 commit"
		if rec.Commits != 1 {
			commits = fmt.Sprintf("%d commits", rec.Commits)
		}
		fmt.Fprintf(out, "%s: landed %s on %s (%s, from %s)\n", rec.Repo, rec.SHA, rec.DefaultBranch, commits, shortSHA(rec.Before))
	case res.Recovered:
		fmt.Fprintf(out, "%s: %s had already landed on %s; added the missing record\n", rec.Repo, rec.SHA, rec.DefaultBranch)
	default:
		fmt.Fprintf(out, "%s: %s already landed on %s, %s ago\n", rec.Repo, rec.SHA, rec.DefaultBranch, age(rec.Landed, now))
	}
	switch s := res.Sync; {
	case s.Err != nil: // a warning
	case s.Pulled:
		fmt.Fprintf(out, "%s: pulled %s in the main checkout\n", s.Repo, s.Branch)
	default:
		fmt.Fprintf(out, "%s: fetched %s in the main checkout\n", s.Repo, s.Branch)
	}
}

func printPreview(out io.Writer, r *deliver.Repo, now time.Time) {
	if r.ByPR {
		fmt.Fprintf(out, "%s: delivered by pull request\n", r.Repo)
		return
	}
	fmt.Fprintf(out, "%s:\n", r.Repo)
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	row := func(label, format string, args ...any) {
		fmt.Fprintf(tw, "  %s\t%s\n", label, table.Printable(fmt.Sprintf(format, args...)))
	}
	if r.Worktree != "" {
		row("worktree:", "%s", r.Worktree)
	}
	if r.Head != "" {
		branch := r.Branch
		if branch == "" {
			branch = "none (detached HEAD)"
		}
		row("branch:", "%s", branch)
		if r.Target == "" {
			row("HEAD:", "%s, origin/%s unknown", r.Head, r.DefaultBranch)
		} else {
			row("HEAD:", "%s, +%d -%d vs origin/%s", r.Head, r.Ahead, r.Behind, r.DefaultBranch)
		}
		previewReview(row, r, now)
	}
	for _, l := range r.Landings {
		row("landed:", "%s, %s ago", shortSHA(l.SHA), age(l.Landed, now))
	}
	_ = tw.Flush()

	if len(r.Commits) > 0 {
		fmt.Fprintln(out, "  commits to land:")
	}
	for _, c := range r.Commits {
		subject, body, _ := strings.Cut(c.Message, "\n")
		fmt.Fprintf(out, "    %s %s\n", shortSHA(c.SHA), table.Printable(subject))
		if body == "" {
			continue
		}
		for line := range strings.SplitSeq(body, "\n") {
			fmt.Fprintln(out, strings.TrimRight("      "+table.Printable(line), " "))
		}
	}
	if len(r.Files) > 0 {
		fmt.Fprintln(out, "  files:")
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		for _, f := range r.Files {
			lines := "binary"
			if f.Added != nil && f.Deleted != nil {
				lines = fmt.Sprintf("+%d -%d", *f.Added, *f.Deleted)
			}
			fmt.Fprintf(tw, "    %s\t%s\n", lines, table.Printable(f.Path))
		}
		_ = tw.Flush()
	}

	switch {
	case len(r.Problems) > 0:
		fmt.Fprintln(out, "  problems:")
		for _, p := range r.Problems {
			fmt.Fprintf(out, "    - %s: %s\n", p.Check, table.Printable(p.Message))
		}
	case r.Recorded() != nil:
		fmt.Fprintln(out, "  already landed")
	case r.AlreadyLanded:
		fmt.Fprintf(out, "  already in origin/%s, but no landing is recorded for it\n", r.DefaultBranch)
	default:
		fmt.Fprintln(out, "  problems: none")
	}
}

func previewReview(row func(label, format string, args ...any), r *deliver.Repo, now time.Time) {
	rv := r.Review
	if rv == nil {
		needed := "not required"
		if r.Required {
			needed = "required"
		}
		row("final review:", "none (%s)", needed)
		return
	}
	row("final review:", "%s, %s", rv.Out, runText(rv.RunStatus, now))
	switch {
	case rv.State != agentrun.StateFinished: // it covers nothing
	case rv.Head == "":
		row("", "covered commit unknown")
	case rv.CoversHead:
		row("", "covered %s, the same change as HEAD", shortSHA(rv.Head))
	case r.AlreadyLanded, r.Target == "":
		row("", "covered %s", shortSHA(rv.Head))
	default:
		row("", "covered %s, which doesn't count for HEAD", shortSHA(rv.Head))
	}
	for _, w := range rv.Warnings {
		row("", "warning: %s", w)
	}
}
