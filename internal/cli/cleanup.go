package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/cleanup"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/table"
	"github.com/mrpdaemon/mh/internal/xdg"
)

func newCleanupCmd() *cobra.Command {
	var repos []string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "cleanup",
		Short: "List the worktrees and local branches that no active task owns, and finished reviews",
		Long: "List the worktrees and local branches of the registered repos that no active task owns,\n" +
			"and whether deleting each branch would lose work. It fetches every branch of each repo,\n" +
			"asks GitHub about the pull requests of repos there, and changes nothing else. It exits 0\n" +
			"whatever it finds.\n\n" +
			"It also lists the review tasks that are ready to archive. With --repo, those are the ones\n" +
			"with a pull request in one of these repos.\n\n" +
			"mh cleanup delete deletes those that you name.",
		// Also what makes a mistyped subcommand a usage error, since this isn't a plain group.
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if slices.Contains(repos, "") {
				return Usagef("--repo must not be empty")
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			rep, err := cleanup.Inspect(cmd.Context(), l.Config, repos)
			if err != nil {
				return err
			}
			printCleanupWarnings(cmd.ErrOrStderr(), rep)
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), rep)
			}
			printCleanup(cmd.OutOrStdout(), rep)
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&repos, "repo", nil, "only this repo (repeatable)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	_ = cmd.RegisterFlagCompletionFunc("repo", func(cmd *cobra.Command, _ []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return completeRepoNames(true)(cmd, repos, toComplete)
	})
	printableErrors(cmd)
	cmd.AddCommand(newCleanupDeleteCmd())
	return cmd
}

func printCleanupWarnings(w io.Writer, rep *cleanup.Report) {
	for _, msg := range rep.Warnings {
		fmt.Fprintf(w, "mh: warning: %s\n", printableLines(msg))
	}
	for _, r := range rep.Repos {
		for _, msg := range r.Warnings {
			fmt.Fprintf(w, "mh: warning: %s: %s\n", r.Repo, printableLines(msg))
		}
	}
}

func printCleanup(out io.Writer, rep *cleanup.Report) {
	printRepos(out, rep)
	if len(rep.ReadyReviews) > 0 {
		fmt.Fprintln(out, "reviews that are ready to archive:")
		for _, r := range rep.ReadyReviews {
			fmt.Fprintf(out, "  %s\n", table.Printable(r.Command))
		}
	}
}

func printRepos(out io.Writer, rep *cleanup.Report) {
	if len(rep.Repos) == 0 {
		fmt.Fprintln(out, "no repos registered; add one with mh repo add <path|url>")
		return
	}
	var clean, missing []string
	for _, r := range rep.Repos {
		switch {
		case r.Missing:
			missing = append(missing, r.Repo+" ("+shownPath(r.Path)+")")
		case len(r.Worktrees) == 0 && len(r.Branches) == 0:
			clean = append(clean, r.Repo)
		default:
			printLeftovers(out, r)
		}
	}
	if len(clean) > 0 {
		fmt.Fprintf(out, "nothing to clean up: %s\n", strings.Join(clean, ", "))
	}
	if len(missing) > 0 {
		fmt.Fprintf(out, "missing checkouts: %s\n", strings.Join(missing, ", "))
	}
}

func printLeftovers(out io.Writer, r *cleanup.Repo) {
	fmt.Fprintf(out, "%s (%s): %s\n", r.Repo, table.Printable(r.DefaultBranch), count(r.ActiveWorktrees, "active worktree"))
	var totals []string
	if len(r.Branches) > 0 {
		var verdicts []string
		for _, b := range r.Branches {
			verdicts = append(verdicts, b.Verdict)
		}
		totals = append(totals, count(len(r.Branches), "branch")+": "+tally(verdicts,
			string(landing.Landed), string(landing.Pushed), string(landing.Contained), string(landing.Merged), string(landing.Unique)))
	}
	if len(r.Worktrees) > 0 {
		var classes []string
		for _, w := range r.Worktrees {
			classes = append(classes, w.Class)
		}
		leftoverWorktrees(out, r.Worktrees)
		totals = append(totals, count(len(r.Worktrees), "worktree")+": "+tally(classes,
			cleanup.ClassArchived, cleanup.ClassElsewhere, cleanup.ClassPrunable))
	}
	if len(r.Branches) > 0 {
		leftoverBranches(out, r.Branches)
	}
	ignoredFiles(out, r.Worktrees)
	fmt.Fprintf(out, "  %s\n", strings.Join(totals, "; "))
}

func leftoverWorktrees(out io.Writer, worktrees []cleanup.Worktree) {
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  WORKTREE\tCLASS\tBRANCH\tSTATE")
	for _, w := range worktrees {
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", shownPath(w.Path), w.Class, table.Printable(table.OrDash(w.Branch)), table.Printable(leftoverState(w)))
	}
	_ = tw.Flush()
}

// shownIgnored is how many ignored paths are listed per worktree.
const shownIgnored = 5

func ignoredFiles(out io.Writer, worktrees []cleanup.Worktree) {
	for _, w := range worktrees {
		if len(w.IgnoredPaths) == 0 {
			continue
		}
		fmt.Fprintf(out, "  ignored files that go with %s:\n", shownPath(w.Path))
		for _, p := range w.IgnoredPaths[:min(shownIgnored, len(w.IgnoredPaths))] {
			fmt.Fprintf(out, "    %s\n", table.Printable(p))
		}
		if more := len(w.IgnoredPaths) - shownIgnored; more > 0 {
			fmt.Fprintf(out, "    and %d more\n", more)
		}
	}
}

func leftoverBranches(out io.Writer, branches []cleanup.Branch) {
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  BRANCH\tOWNER\tVERDICT\tPR\tIN USE")
	for _, b := range branches {
		owner := "-"
		if b.Owner != "" {
			owner = fmt.Sprintf("%s (%s)", b.Owner, b.OwnerState)
		}
		verdict := b.Verdict
		if b.Commits > 0 {
			verdict += " (" + count(b.Commits, "commit") + ")"
		}
		var paths []string
		for _, p := range b.Worktrees {
			paths = append(paths, shownPath(p))
		}
		use := table.OrDash(strings.Join(paths, ", "))
		if b.ReadyToArchive {
			use = "run mh task archive " + b.Owner
		}
		pr := "-"
		if b.PR != nil {
			pr = fmt.Sprintf("#%d %s", b.PR.Number, prState(b.PR.State, b.PR.Draft))
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", table.Printable(b.Branch), table.Printable(owner), verdict, pr, table.Printable(use))
	}
	_ = tw.Flush()
}

// leftoverState says what there is to know before removing a worktree.
func leftoverState(w cleanup.Worktree) string {
	var parts []string
	if w.Task != "" {
		parts = append(parts, "in task "+w.Task)
	}
	if w.Dirty {
		parts = append(parts, "uncommitted changes")
	}
	if w.Verdict != "" {
		parts = append(parts, "detached HEAD "+shortSHA(w.Head)+" is "+w.Verdict)
	}
	if w.Locked {
		parts = append(parts, "locked")
	}
	if w.Ignored > 0 {
		parts = append(parts, count(w.Ignored, "ignored path"))
	}
	if w.Class == cleanup.ClassPrunable {
		parts = append(parts, "only git's record is left")
	}
	if w.Autostash != "" && !w.Dirty {
		parts = append(parts, "changes set aside by a rebase")
	}
	if w.Error != "" {
		parts = append(parts, "error: "+w.Error)
	}
	if len(parts) == 0 {
		return "clean"
	}
	return strings.Join(parts, ", ")
}

// printableErrors makes the command's errors safe to print, since they can have
// branch names in them, also in what git says.
func printableErrors(cmd *cobra.Command) {
	runE := cmd.RunE
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := runE(cmd, args); err != nil {
			return printableError{err}
		}
		return nil
	}
}

type printableError struct{ error }

func (e printableError) Error() string { return printableLines(e.error.Error()) }
func (e printableError) Unwrap() error { return e.error }

// printableLines is table.Printable that keeps line breaks.
func printableLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = table.Printable(line)
	}
	return strings.Join(lines, "\n")
}

func shownPath(p string) string { return table.Printable(xdg.ShortenHome(p)) }

// count is n with its noun, in the plural unless n is 1.
func count(n int, noun string) string {
	switch {
	case n == 1:
	case strings.HasSuffix(noun, "ch"):
		noun += "es"
	default:
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}

// tally counts how often each of keys is in values, leaving out zeros.
func tally(values []string, keys ...string) string {
	var parts []string
	for _, k := range keys {
		n := 0
		for _, v := range values {
			if v == k {
				n++
			}
		}
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, k))
		}
	}
	return strings.Join(parts, ", ")
}
