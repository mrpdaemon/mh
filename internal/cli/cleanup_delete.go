package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/cleanup"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/table"
	"github.com/mrpdaemon/mh/internal/task"
)

const nothingDeleted = "(nothing was deleted)"

func newCleanupDeleteCmd() *cobra.Command {
	var worktrees []string
	var force bool
	cmd := &cobra.Command{
		Use:   "delete <repo>:<branch>... [--worktree <path>]...",
		Short: "Delete leftover branches and worktrees by name",
		Long: "Delete the named local branches and worktrees, and print the command that restores each\n" +
			"branch. If anything speaks against deleting one of them, mh deletes nothing. It never\n" +
			"touches a remote. It first shows what will go, and on a terminal it asks.\n\n" +
			"mh refuses, also with --force: default branches, anything that an active task owns, a\n" +
			"branch in use in a worktree that isn't named too, and a worktree that is locked, that\n" +
			"has modified or untracked files, or that mh can't inspect.\n\n" +
			"Files that git ignores, such as .env, go with a worktree and can't be restored. mh cleanup\n" +
			"lists them.",
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gates.Refused(cmd.CommandPath()); err != nil {
				return err
			}
			req, err := cleanupRequest(args, worktrees)
			if err != nil {
				return err
			}
			req.Force = force
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			plan, err := cleanup.Check(cmd.Context(), l.Config, req)
			if err != nil {
				return fmt.Errorf("%w %s", err, nothingDeleted)
			}
			printCleanupWarnings(cmd.ErrOrStderr(), plan.Report)
			if len(plan.Problems) > 0 {
				return refuseCleanup(cmd, plan.Problems)
			}
			// Also without a terminal: ignored files can't be restored, so say which ones go.
			printPlan(cmd.OutOrStdout(), plan)
			if !isTerminal(cmd.InOrStdin()) || !isTerminal(cmd.OutOrStdout()) {
				fmt.Fprintln(cmd.OutOrStdout())
			} else if !confirm(cmd, planQuestion(plan)) {
				return fmt.Errorf("not approved %s", nothingDeleted)
			}
			cwd, _ := os.Getwd()
			inside := map[string]bool{} // checked while the folders are still there
			for _, w := range plan.Worktrees {
				inside[w.Path] = cwd != "" && task.Within(w.Path, cwd)
			}
			res, err := cleanup.Delete(cmd.Context(), plan)
			if len(res.Problems) > 0 {
				return refuseCleanup(cmd, res.Problems)
			}
			printDeleted(cmd.OutOrStdout(), res)
			for _, w := range res.Worktrees {
				if inside[w.Path] {
					fmt.Fprintln(cmd.OutOrStdout(), "note: your working directory was inside a removed worktree; cd elsewhere")
				}
			}
			switch {
			case err == nil:
				return nil
			case res.Partial:
				return fmt.Errorf("%w (stopped here; that worktree may have lost files)", err)
			case len(res.Worktrees)+len(res.Branches) == 0:
				return fmt.Errorf("%w %s", err, nothingDeleted)
			}
			return fmt.Errorf("%w (stopped here; the rest wasn't deleted)", err)
		},
	}
	cmd.Flags().StringArrayVar(&worktrees, "worktree", nil, "remove the worktree at this `path` (repeatable)")
	cmd.Flags().BoolVar(&force, "force", false, "also delete commits that are nowhere else")
	printableErrors(cmd)
	return cmd
}

func cleanupRequest(args, worktrees []string) (cleanup.Request, error) {
	var req cleanup.Request
	if len(args)+len(worktrees) == 0 {
		return req, Usagef("name at least one <repo>:<branch> or --worktree")
	}
	for _, a := range args {
		repo, branch, _ := strings.Cut(a, ":")
		if repo == "" || branch == "" {
			return req, Usagef("%q isn't <repo>:<branch>", a)
		}
		req.Branches = append(req.Branches, cleanup.Target{Repo: repo, Branch: branch})
	}
	for _, path := range worktrees {
		if path == "" {
			return req, Usagef("--worktree must not be empty")
		}
		if !filepath.IsAbs(path) {
			cwd, err := os.Getwd()
			if err == nil {
				// $PWD can lead through a symlink, where ".." is another folder.
				cwd, err = filepath.EvalSymlinks(cwd)
			}
			if err != nil {
				return req, err
			}
			path = filepath.Join(cwd, path)
		}
		req.Worktrees = append(req.Worktrees, path)
	}
	return req, nil
}

func refuseCleanup(cmd *cobra.Command, problems []cleanup.Problem) error {
	w := cmd.ErrOrStderr()
	fmt.Fprintln(w, "mh: problems:")
	for _, p := range problems {
		fmt.Fprintf(w, "  - %s: %s\n", shownPath(p.Item), table.Printable(p.Message))
	}
	fmt.Fprintln(w, nothingDeleted)
	return &ExitError{Code: ExitFailure}
}

func printPlan(out io.Writer, plan *cleanup.Plan) {
	for _, r := range plan.Report.Repos {
		var worktrees []cleanup.Worktree
		var branches []cleanup.Branch
		for _, w := range plan.Worktrees {
			if w.Repo == r {
				worktrees = append(worktrees, w.Worktree)
			}
		}
		for _, b := range plan.Branches {
			if b.Repo == r {
				branches = append(branches, b.Branch)
			}
		}
		fmt.Fprintf(out, "to delete in %s:\n", r.Repo)
		if len(worktrees) > 0 {
			leftoverWorktrees(out, worktrees)
		}
		if len(branches) > 0 {
			leftoverBranches(out, branches)
		}
		ignoredFiles(out, worktrees)
	}
}

func planQuestion(plan *cleanup.Plan) string {
	var parts []string
	if n := len(plan.Branches); n > 0 {
		parts = append(parts, count(n, "branch"))
	}
	if n := len(plan.Worktrees); n > 0 {
		parts = append(parts, count(n, "worktree"))
	}
	return "Delete " + strings.Join(parts, " and ") + "?"
}

func printDeleted(out io.Writer, res *cleanup.Result) {
	for _, w := range res.Worktrees {
		fmt.Fprintf(out, "removed worktree %s\n", shownPath(w.Path))
	}
	if len(res.Branches) > 0 {
		fmt.Fprintln(out, "deleted branches:")
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		for _, b := range res.Branches {
			fmt.Fprintf(tw, "  %s\t%s\t%s\n", b.Repo.Repo, table.Printable(b.Branch.Branch), b.SHA)
		}
		_ = tw.Flush()
	}
	if lines := res.Restore(); len(lines) > 0 {
		fmt.Fprintln(out, "to restore:")
		for _, line := range lines {
			fmt.Fprintf(out, "  %s\n", line)
		}
	}
}
