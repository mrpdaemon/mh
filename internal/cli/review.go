package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/review"
	"github.com/mrpdaemon/mh/internal/table"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

const prForms = "its URL, owner/repo#12, repo#12 with the owner from identity.github_owner, or 12 inside\n" +
	"a registered repo. In a review task's folder, 12 is the task's pull request with that number"

func newReviewCmd(version string) *cobra.Command {
	var flags runFlags
	var name string
	var noRun bool
	cmd := &cobra.Command{
		Use:   "review [<pr>...]",
		Short: "Review pull requests in a task of their own",
		Long: "Create a task that reviews the pull requests, with a worktree for each, and start its\n" +
			"coordinator. If they're all in one task already, open that, as mh task run does.\n\n" +
			"Give a pull request as " + prForms + ".\n" +
			"Without one, choose from the open ones on GitHub where your review is requested.\n\n" +
			"The pull requests have to be open, and their repos registered. If one isn't, nothing is\n" +
			"created. If a worktree then can't be made, the others stay, the coordinator isn't started,\n" +
			"and mh exits 1.",
		Args: reviewArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 && !isTerminal(cmd.InOrStdin()) {
				return Usagef("name a pull request; only a terminal has the menu of those that wait for your review")
			}
			if cmd.Flags().Changed("name") {
				if err := task.ValidateName(name); err != nil {
					return &UsageError{Err: err}
				}
			}
			if cmd.Flags().Changed("profile") && flags.profile == "" {
				return Usagef("--profile needs a profile name")
			}
			if flags.here && noRun {
				return Usagef("--here starts the coordinator, so it can't be combined with --no-run")
			}
			roles, err := roleFlags(cmd)
			if err != nil {
				return err
			}
			t := tasktype.Review
			if role := missingRole(t, roles, nil); role != "" {
				return Usagef("a %s task has no %s; its roles are %s", t.Name, role, strings.Join(t.Roles, ", "))
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			index, err := review.NewIndex(cmd.Context(), l)
			if err != nil {
				return err
			}
			var targets []review.Target
			if len(args) > 0 {
				targets, err = reviewTargets(cmd, index, args)
			} else {
				targets, err = reviewMenu(cmd, index)
			}
			if err != nil || len(targets) == 0 {
				return err
			}
			e, err := index.Task(targets)
			if err != nil {
				return err
			}
			if e != nil {
				return openReview(cmd, version, l, e, flags)
			}
			if name == "" {
				name = review.Name(targets)
			}
			prs, err := index.CheckNew(cmd.Context(), name, targets)
			if err != nil {
				return err
			}
			return createReview(cmd, l, task.NewOptions{Name: name, Type: t, Profile: flags.profile, Roles: roles}, prs, version, noRun, flags.here)
		},
	}
	f := cmd.Flags()
	f.StringVar(&name, "name", "", "the task's name (default: review-<repo>-<number>, from the first pull request)")
	f.StringVar(&flags.profile, "profile", "", "profile with the task's role overrides (mh task roles changes them later)")
	addRoleFlags(cmd, "role override as <role>.<key>=<value>, on top of --profile (repeatable)")
	f.BoolVar(&noRun, "no-run", false, "don't launch the coordinator")
	f.BoolVar(&flags.here, "here", false, hereUsage)
	_ = cmd.RegisterFlagCompletionFunc("profile", completeProfiles)
	cmd.ValidArgsFunction = completeArgs()
	printableErrors(cmd)
	cmd.AddCommand(newReviewAddCmd(), newReviewRefreshCmd())
	return cmd
}

// reviewArgs refuses what can't be a pull request. Since this isn't a plain group, it's also
// what makes a mistyped subcommand an error.
func reviewArgs(cmd *cobra.Command, args []string) error {
	for i, arg := range args {
		switch {
		case review.IsArgument(arg):
		case i == 0 && cmd.HasSubCommands() && !strings.ContainsAny(arg, "/#:"):
			return unknownSubcommand(cmd, args)
		default:
			return Usagef("%q isn't a pull request; give %s", arg, prForms)
		}
	}
	return nil
}

func reviewTargets(cmd *cobra.Command, index *review.Index, args []string) ([]review.Target, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	targets, err := index.Targets(cmd.Context(), args, cwd)
	if err != nil {
		return nil, &UsageError{Err: err}
	}
	return targets, nil
}

// reviewMenu asks which of the pull requests that wait for the user's review to take. It
// returns none if there are none.
func reviewMenu(cmd *cobra.Command, index *review.Index) ([]review.Target, error) {
	found, leftOut, err := github.Search(cmd.Context(), github.Run)
	if err != nil {
		return nil, fmt.Errorf("looking for pull requests that wait for your review: %s", github.Reason(err))
	}
	return chooseReviews(cmd.InOrStdin(), cmd.ErrOrStderr(), terminalWidth(cmd.ErrOrStderr()), index, found, leftOut)
}

// chooseReviews is reviewMenu after the search.
func chooseReviews(in io.Reader, out io.Writer, width int, index *review.Index, found []github.Found, leftOut int) ([]review.Target, error) {
	hidden := ""
	if leftOut > 0 {
		hidden = fmt.Sprintf("gh has no access to %d more of them\n", leftOut)
	}
	if len(found) == 0 {
		fmt.Fprint(out, "no open pull requests wait for your review\n"+hidden)
		return nil, nil
	}
	targets := make([]review.Target, len(found))
	rows := make([][]string, len(found))
	for i, pr := range found {
		targets[i] = index.Target(pr.PRRef)
		var notes []string
		if names := index.TasksOf(targets[i]); len(names) > 0 {
			notes = append(notes, "task "+strings.Join(names, ", "))
		}
		if targets[i].Repo == "" {
			notes = append(notes, "repo not registered")
		}
		if pr.Draft {
			notes = append(notes, "draft")
		}
		rows[i] = []string{fmt.Sprintf("%d)", i+1), pr.String(), pr.Author, strings.Join(notes, "; "), pr.Title}
		for j := range rows[i] {
			rows[i][j] = table.Printable(rows[i][j])
		}
	}
	fmt.Fprintln(out, "Open pull requests that wait for your review:")
	if err := table.Print(out, []string{"", "PULL REQUEST", "AUTHOR", "NOTE", "TITLE"}, rows, width); err != nil {
		return nil, err
	}
	fmt.Fprint(out, hidden+"Which ones, for one task (numbers from the first column, comma-separated): ")
	line, err := bufio.NewReader(in).ReadString('\n')
	items := splitList(strings.TrimSpace(line))
	if err != nil && line == "" || len(items) == 0 {
		return nil, Usagef("no pull requests chosen")
	}
	var chosen []review.Target
	picked := map[int]bool{}
	for _, item := range items {
		n, err := strconv.Atoi(item)
		if err != nil || n < 1 || n > len(targets) {
			return nil, Usagef("%q isn't a number from 1 to %d", item, len(targets))
		}
		if !picked[n] {
			picked[n] = true
			chosen = append(chosen, targets[n-1])
		}
	}
	return chosen, nil
}

// openReview is mh task run for the task e, which has the pull requests already.
func openReview(cmd *cobra.Command, version string, l *config.Loaded, e *task.Entry, flags runFlags) error {
	for _, flag := range []string{"name", "no-run"} {
		if cmd.Flags().Changed(flag) {
			return Usagef("the task %s has the pull requests already, and --%s is only for a new one", e.FullName(), flag)
		}
	}
	roles, err := roleChangeFlags(cmd, &flags)
	if err != nil {
		return err
	}
	return openTask(cmd, version, l, e, roles, flags)
}

func createReview(cmd *cobra.Command, l *config.Loaded, o task.NewOptions, prs []review.Checked, version string, noRun, here bool) error {
	res, err := task.New(cmd.Context(), l, o)
	if err != nil {
		return err
	}
	if !res.Created {
		return fmt.Errorf("the task %s was created by something else meanwhile; it wasn't changed", o.Name)
	}
	printNewTask(cmd, o.Name, res)
	f, err := task.Load(res.Dir)
	if err != nil {
		return err
	}
	e := &task.Entry{Name: o.Name, Dir: res.Dir, File: f}
	if err := addReviews(cmd, l, e, prs); err != nil {
		if !noRun {
			fmt.Fprintf(cmd.ErrOrStderr(), "mh: not starting the coordinator; once the others are there, run: %s\n", taskRunCommand(o.Name, runFlags{here: here}))
		}
		return err
	}
	if !noRun {
		startNew(cmd, l, o.Name, res, harness.Launch{Version: version}, here)
	}
	return nil
}

// addReviews gives the task a worktree for each of prs and prints what came of it. Its error
// names those that have none.
func addReviews(cmd *cobra.Command, l *config.Loaded, e *task.Entry, prs []review.Checked) error {
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	rep := review.Add(cmd.Context(), l.Config, e, prs)
	for _, w := range rep.Warnings {
		fmt.Fprintf(errOut, "mh: warning: %s\n", table.Printable(w))
	}
	for _, pr := range rep.PRs {
		at := fmt.Sprintf("%s at %s", pr.Worktree, shortSHA(pr.Head))
		switch pr.Outcome {
		case task.Ready:
			at = "ready, " + at
		case task.Adopted:
			at = "adopted the existing worktree " + at
		case task.Skipped:
			at = "there already, " + at
		case task.Failed:
			at = "FAILED: " + pr.Err.Error()
		}
		fmt.Fprintf(out, "  %s: %s\n", pr.Target, table.Printable(at))
		for _, n := range pr.Notes {
			fmt.Fprintf(out, "    note: %s\n", table.Printable(n))
		}
		if len(pr.Also) > 0 {
			fmt.Fprintf(out, "    note: %s is registered more than once; this is %s, not %s\n", pr.Slug, pr.Repo, strings.Join(pr.Also, " or "))
		}
		if pr.DataErr != nil {
			fmt.Fprintf(errOut, "mh: warning: %s has a worktree, but not all of its data: %s; to try again, run: %s\n", pr.Target, table.Printable(pr.DataErr.Error()), review.RefreshLine(e.FullName()))
		}
	}
	failed := rep.Failed()
	if len(failed) == 0 {
		return nil
	}
	var names []string
	for _, t := range failed {
		names = append(names, t.String())
	}
	return fmt.Errorf("no worktree for %s; to try again, run: %s", strings.Join(names, ", "), review.AddLine(e.Dir, failed))
}

func newReviewAddCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add <pr>...",
		Short: "Add pull requests to the review task of the current folder",
		Long: "Add pull requests to the review task whose folder this runs in, each with a worktree at its\n" +
			"newest commit. It also makes a worktree that's missing.\n\n" +
			"Give a pull request as " + prForms + ".\n\n" +
			"They have to be open, and their repos registered. If one isn't, or if it's in another task,\n" +
			"nothing is added. If a worktree then can't be made, the others are still added, and mh\n" +
			"exits 1.",
		Args: func(cmd *cobra.Command, args []string) error {
			if err := cobra.MinimumNArgs(1)(cmd, args); err != nil {
				return err
			}
			return reviewArgs(cmd, args)
		},
		ValidArgsFunction: completeArgs(),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gates.Refused(cmd.CommandPath()); err != nil {
				return err
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			if _, in, err := task.Containing(l.Config.Paths.TasksDir, cwd); err != nil {
				return err
			} else if !in {
				return fmt.Errorf("%s works on the task whose folder it runs in, and %s isn't in one", cmd.CommandPath(), cwd)
			}
			e, err := task.Find(cmd.Context(), l.Config, "", cwd)
			if e, err = managed(fitting(cmd, e, err)); err != nil {
				return err
			}
			if err := task.CheckWindDown(e.Dir, e.FullName()); err != nil {
				return err
			}
			index, err := review.NewIndex(cmd.Context(), l)
			if err != nil {
				return err
			}
			targets, err := reviewTargets(cmd, index, args)
			if err != nil {
				return err
			}
			prs, there, err := index.CheckAdd(cmd.Context(), e, targets)
			if err != nil {
				return err
			}
			for _, t := range there {
				fmt.Fprintf(cmd.OutOrStdout(), "  %s: there already\n", t)
			}
			return addReviews(cmd, l, e, prs)
		},
	}
	printableErrors(cmd)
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
