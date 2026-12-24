package cli

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/harness/claudecode"
	"github.com/mrpdaemon/mh/internal/history"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
)

func newTaskCmd(version string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "task",
		Short: "Create, inspect and tear down tasks",
	}
	cmd.AddCommand(newTaskNewCmd(version), newTaskRunCmd(version), newTaskListCmd(), newTaskShowCmd(), newTaskResolveCmd(),
		newTaskAddRepoCmd(), newTaskAddIssueCmd(), newTaskAddWorktreeCmd(), newTaskArchiveCmd(), newTaskDeleteCmd(), newTaskEventsCmd(),
		newTaskTranscriptCmd(), newTaskStopCmd(), newTaskDiffCmd())
	return cmd
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// taskNames lists the active tasks' names for completion.
func taskNames(cmd *cobra.Command) []string {
	l, _ := loadConfig(cmd)
	if l == nil {
		return nil
	}
	entries, _ := task.List(l.Config.Paths.TasksDir)
	var names []string
	for _, e := range entries {
		names = append(names, e.FullName())
	}
	return names
}

func completeTaskNames(cmd *cobra.Command, _ []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
	return taskNames(cmd), cobra.ShellCompDirectiveNoFileComp
}

// completeArgs completes position i of args with fns[i].
func completeArgs(fns ...cobra.CompletionFunc) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) >= len(fns) {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return fns[len(args)](cmd, args, toComplete)
	}
}

// findTask looks up a command's <task> argument, or the task containing the
// working directory when it's empty.
func findTask(cmd *cobra.Command, c *config.Config, hint string) (*task.Entry, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	return task.Find(cmd.Context(), c, hint, cwd)
}

// findManagedTask is findTask for commands that need a readable task.toml.
func findManagedTask(cmd *cobra.Command, c *config.Config, hint string) (*task.Entry, error) {
	e, err := findTask(cmd, c, hint)
	switch {
	case err != nil:
		return nil, err
	case e.Err != nil:
		return nil, e.Err
	case !e.Managed():
		return nil, fmt.Errorf("%s isn't managed by mh (no .mh/task.toml)", e.Dir)
	}
	return e, nil
}

// splitList splits comma- or space-separated input.
func splitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
}

func newTaskNewCmd(version string) *cobra.Command {
	var repos, issues, roleFlags []string
	var base, from, profile string
	var noRun bool
	cmd := &cobra.Command{
		Use:   "new <name>",
		Short: "Create a task folder with a worktree per repo, or add to an existing one",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := task.ValidateName(args[0]); err != nil {
				return &UsageError{Err: err}
			}
			if cmd.Flags().Changed("base") && base == "" {
				return Usagef("--base needs a ref")
			}
			if cmd.Flags().Changed("profile") && profile == "" {
				return Usagef("--profile needs a profile name")
			}
			roles := config.RoleOverrides{}
			for _, s := range roleFlags {
				role, key, value, err := config.ParseRole(s)
				if err != nil {
					return Usagef("--role %q: %v", s, err)
				}
				roles.Set(role, key, value)
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			c := l.Config
			ids, err := task.NormalizeIssues(c, issues)
			if err != nil {
				return &UsageError{Err: err}
			}
			var items []string
			for _, r := range repos {
				items = append(items, splitList(r)...)
			}
			if len(items) == 0 {
				if items, err = repoMenu(cmd, c); err != nil {
					return err
				}
			}
			names, err := repo.Select(c, items)
			if err != nil {
				return fmt.Errorf("%w (nothing was changed)", err)
			}
			res, err := task.New(cmd.Context(), l, task.NewOptions{
				Name: args[0], Repos: names, Issues: ids, Base: base, From: from, Profile: profile, Roles: roles,
				Stdio: task.Stdio{In: cmd.InOrStdin(), Out: cmd.OutOrStdout()},
			})
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			state := "existing task"
			if res.Created {
				state = "created"
			}
			fmt.Fprintf(out, "\ntask %s: %s (%s)\n", args[0], res.Dir, state)
			if len(res.Added) > 0 {
				fmt.Fprintf(out, "  issues added: %s\n", strings.Join(res.Added, ", "))
			}
			for _, w := range res.Warnings {
				fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
			}
			if h := res.SharedHarness; h != "" {
				fmt.Fprintf(cmd.ErrOrStderr(), "mh: note: the coordinator and the reviewer both run in %s, so this task's reviews aren't independent\n", h)
			}
			for _, r := range res.Repos {
				printRepoResult(cmd, r)
			}
			if err := failures(res.Repos); err != nil {
				if !noRun {
					fmt.Fprintf(cmd.ErrOrStderr(), "mh: not starting the coordinator; fix the failures, then run: mh task run %s\n", args[0])
				}
				return err
			}
			if noRun {
				return nil
			}
			name := args[0]
			if f, err := task.Load(res.Dir); err == nil && f.FullName != "" {
				name = f.FullName
			}
			// The task exists either way, so a launch failure is only a warning (§10.1).
			if err := startCoordinator(cmd, l, harness.Launch{Task: name, TaskDir: res.Dir, Source: from, Version: version}); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %v\n", err)
				var elsewhere *elsewhereError
				if !errors.As(err, &elsewhere) {
					fmt.Fprintf(cmd.ErrOrStderr(), "mh: start it later with: mh task run %s\n", args[0])
				}
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringSliceVar(&repos, "repos", nil, "repos to add, as names or menu numbers (comma-separated; default: ask)")
	f.StringArrayVar(&issues, "issue", nil, "issue ID the task addresses (repeatable)")
	f.StringVar(&base, "base", "", "ref to branch from in every repo (default: origin/<default branch>)")
	f.StringVar(&from, "from", "", "where the work comes from: an issue ID or URL, or free text")
	f.StringVar(&profile, "profile", "", "profile with the task's role overrides (fixed at creation)")
	f.StringArrayVar(&roleFlags, "role", nil, "role override as <role>.<key>=<value>, on top of --profile (repeatable; fixed at creation)")
	f.BoolVar(&noRun, "no-run", false, "don't launch the coordinator")
	_ = cmd.RegisterFlagCompletionFunc("repos", completeRepoList)
	_ = cmd.RegisterFlagCompletionFunc("profile", completeProfiles)
	return cmd
}

func completeProfiles(cmd *cobra.Command, _ []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
	l, _ := loadConfig(cmd)
	if l == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return slices.Sorted(maps.Keys(l.Config.Profiles)), cobra.ShellCompDirectiveNoFileComp
}

// completeRepoList completes the last name of a comma-separated --repos value.
func completeRepoList(cmd *cobra.Command, _ []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	i := strings.LastIndex(toComplete, ",")
	prefix := toComplete[:i+1]
	chosen := strings.Split(toComplete[:max(i, 0)], ",")
	names, dir := completeRepoNames(true)(cmd, chosen, "")
	for j := range names {
		names[j] = prefix + names[j]
	}
	return names, dir | cobra.ShellCompDirectiveNoSpace
}

// repoMenu asks which repos to use when stdin is a terminal.
func repoMenu(cmd *cobra.Command, c *config.Config) ([]string, error) {
	if !isTerminal(cmd.InOrStdin()) {
		return nil, Usagef("--repos is required when stdin is not a terminal")
	}
	menu := repo.Menu(c)
	if len(menu) == 0 {
		return nil, fmt.Errorf("no repos registered; add one with mh repo add <path|url>")
	}
	w := cmd.ErrOrStderr()
	for _, line := range menu {
		fmt.Fprintln(w, line)
	}
	fmt.Fprint(w, "Repos (numbers or names, comma-separated): ")
	line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	if err != nil && line == "" {
		return nil, Usagef("no repos chosen")
	}
	items := splitList(line)
	if len(items) == 0 {
		return nil, Usagef("no repos chosen")
	}
	return items, nil
}

func printRepoResult(cmd *cobra.Command, r *task.RepoResult) {
	out := cmd.OutOrStdout()
	for _, w := range r.Warnings {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s: %s\n", r.Dir, w)
	}
	switch r.Outcome {
	case task.Ready:
		how := "new branch " + r.Branch + " from " + r.Base
		if r.Reused {
			how = "reused existing branch " + r.Branch
		}
		fmt.Fprintf(out, "  %s: ready, %s\n", r.Dir, how)
	case task.Adopted:
		fmt.Fprintf(out, "  %s: adopted existing worktree on branch %s\n", r.Dir, r.Branch)
	case task.Skipped:
		fmt.Fprintf(out, "  %s: skipped: %s\n", r.Dir, r.Reason)
	case task.Failed:
		fmt.Fprintf(out, "  %s: FAILED: %s\n", r.Dir, r.Reason)
	}
	if r.InitError != "" {
		fmt.Fprintf(out, "  %s (init): FAILED: %s\n    re-run with: %s\n", r.Repo, r.InitError, r.InitHint)
	}
}

// failures returns an error naming the failed repos, or nil.
func failures(results []*task.RepoResult) error {
	var failed []string
	for _, r := range results {
		if r.Outcome == task.Failed {
			failed = append(failed, r.Dir)
		}
		if r.InitError != "" {
			failed = append(failed, r.Repo+" (init)")
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("failed: %s", strings.Join(failed, ", "))
	}
	return nil
}

func newTaskRunCmd(version string) *cobra.Command {
	var cont bool
	cmd := &cobra.Command{
		Use:               "run [<task>]",
		Short:             "Focus the task's coordinator window, or start the coordinator",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(completeTaskNames),
		RunE: func(cmd *cobra.Command, args []string) error {
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			e, err := findManagedTask(cmd, l.Config, firstArg(args))
			if err != nil {
				return err
			}
			return startCoordinator(cmd, l, harness.Launch{Task: e.FullName(), TaskDir: e.Dir, Version: version, Continue: cont})
		},
	}
	cmd.Flags().BoolVar(&cont, "continue", false, "if the coordinator isn't running, reopen its last conversation instead of starting a new one")
	return cmd
}

func newTaskListCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List active tasks with their worktrees' git state",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			infos, err := task.ListInfo(cmd.Context(), l.Config)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, infos)
			}
			if len(infos) == 0 {
				fmt.Fprintf(out, "no tasks in %s\n", l.Config.Paths.TasksDir)
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "TASK\tWORKTREE\tBRANCH\tSTATE")
			for _, in := range infos {
				name := in.Name
				switch {
				case in.Error != "":
					name += " (broken)"
					fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", in.Error)
				case !in.Managed:
					name += " (unmanaged)"
				}
				if len(in.Worktrees) == 0 {
					fmt.Fprintf(tw, "%s\t-\t-\t-\n", name)
				}
				for _, w := range in.Worktrees {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", name, w.Dir, orDash(w.Branch), worktreeState(w))
				}
			}
			return tw.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// worktreeState summarizes a worktree's live state in one line.
func worktreeState(w task.WorktreeInfo) string {
	if !w.Exists {
		return "missing"
	}
	var parts []string
	if w.Branch != "" && w.CurrentBranch != w.Branch {
		parts = append(parts, "on "+orDash(w.CurrentBranch))
	}
	if w.Dirty {
		parts = append(parts, "uncommitted changes")
	} else {
		parts = append(parts, "clean")
	}
	if w.Upstream != "" && w.Error == "" {
		parts = append(parts, fmt.Sprintf("+%d -%d vs %s", w.Ahead, w.Behind, w.Upstream))
	}
	if w.Error != "" {
		parts = append(parts, "error: "+w.Error)
	}
	return strings.Join(parts, ", ")
}

func newTaskShowCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:               "show [<task>]",
		Short:             "Show a task and its worktrees' git state (default: the task containing the current directory)",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(completeTaskNames),
		RunE: func(cmd *cobra.Command, args []string) error {
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			e, err := findTask(cmd, l.Config, firstArg(args))
			if err != nil {
				return err
			}
			in := task.Describe(cmd.Context(), l.Config, e)
			out := cmd.OutOrStdout()
			if asJSON {
				if err := writeJSON(out, in); err != nil {
					return err
				}
				if in.Error != "" {
					return &ExitError{Code: ExitFailure}
				}
				return nil
			}
			printTask(out, in)
			if in.Error != "" {
				return fmt.Errorf("%s", in.Error)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func firstArg(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

func printTask(out io.Writer, in *task.Info) {
	tw := tabwriter.NewWriter(out, 0, 0, 1, ' ', 0)
	fmt.Fprintf(tw, "task:\t%s\n", in.Name)
	fmt.Fprintf(tw, "folder:\t%s\n", in.Dir)
	if !in.Managed {
		fmt.Fprintf(tw, "managed:\tno (v2-style folder without %s/)\n", task.MetaDir)
	}
	if in.Created != nil {
		fmt.Fprintf(tw, "created:\t%s\n", in.Created.Format("2006-01-02 15:04:05 MST"))
	}
	if in.Playbook != "" {
		fmt.Fprintf(tw, "playbook:\t%s\n", in.Playbook)
	}
	if in.Profile != "" {
		fmt.Fprintf(tw, "profile:\t%s\n", in.Profile)
	}
	label := "roles:"
	for _, role := range slices.Sorted(maps.Keys(in.Roles)) {
		for _, key := range slices.Sorted(maps.Keys(in.Roles[role])) {
			fmt.Fprintf(tw, "%s\t%s.%s=%s\n", label, role, key, in.Roles[role][key])
			label = ""
		}
	}
	if len(in.Issues) > 0 {
		fmt.Fprintf(tw, "issues:\t%s\n", strings.Join(in.Issues, ", "))
	}
	if in.Source != "" {
		fmt.Fprintf(tw, "source:\t%s\n", in.Source)
	}
	_ = tw.Flush()
	if len(in.Worktrees) == 0 {
		fmt.Fprintln(out, "worktrees: none")
		return
	}
	fmt.Fprintln(out, "worktrees:")
	for _, w := range in.Worktrees {
		fmt.Fprintf(out, "  %s (repo %s)\n", w.Dir, orDash(w.Repo))
		tw := tabwriter.NewWriter(out, 0, 0, 1, ' ', 0)
		fmt.Fprintf(tw, "    path:\t%s\n", w.Path)
		fmt.Fprintf(tw, "    branch:\t%s\n", orDash(w.Branch))
		if w.Base != "" {
			fmt.Fprintf(tw, "    base:\t%s (%s)\n", w.Base, shortSHA(w.BaseSHA))
		}
		if !w.Recorded {
			fmt.Fprintf(tw, "    recorded:\tno\n")
		}
		fmt.Fprintf(tw, "    state:\t%s\n", worktreeState(w))
		_ = tw.Flush()
	}
}

func shortSHA(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

func newTaskResolveCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "resolve [hint]",
		Short: "Find the task a name, issue ID or the current directory points to",
		Long: "Find the task a name, issue ID or the current directory points to.\n\n" +
			"Prints the status (found, none, ambiguous or conflict) and the matching tasks.\n" +
			"Exits 0 when exactly one task is found, else 1.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(completeTaskNames),
		RunE: func(cmd *cobra.Command, args []string) error {
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			res, err := task.Resolve(cmd.Context(), l.Config, firstArg(args), cwd)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				if err := writeJSON(out, res); err != nil {
					return err
				}
			} else {
				fmt.Fprintln(out, res.Status)
				if res.CwdTask != "" {
					fmt.Fprintf(out, "current directory: %s\n", res.CwdTask)
				}
				for _, m := range res.Matches {
					fmt.Fprintf(out, "%s\t%s\n", m.Name, m.Dir)
				}
			}
			if res.Status != task.Found {
				return &ExitError{Code: ExitFailure}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func newTaskAddRepoCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "add-repo <task> <repo>",
		Short:             "Add a repo's worktree to a task",
		Args:              cobra.ExactArgs(2),
		ValidArgsFunction: completeArgs(completeTaskNames, completeRepoNames(true)),
		RunE: func(cmd *cobra.Command, args []string) error {
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			e, err := findTask(cmd, l.Config, args[0])
			if err != nil {
				return err
			}
			r, err := task.AddRepo(cmd.Context(), l.Config, e, args[1], task.Stdio{In: cmd.InOrStdin(), Out: cmd.OutOrStdout()})
			if err != nil {
				return err
			}
			printRepoResult(cmd, r)
			return failures([]*task.RepoResult{r})
		},
	}
}

func newTaskAddIssueCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "add-issue [<task>] <ID>...",
		Short: "Record issue IDs the task addresses",
		Long: "Record issue IDs the task addresses.\n\n" +
			"If the first argument is an issue ID, all arguments are IDs and the task is the one\n" +
			"containing the current directory. Otherwise the first argument names the task.",
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: completeArgs(completeTaskNames),
		RunE: func(cmd *cobra.Command, args []string) error {
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			c := l.Config
			hint, ids := "", args
			if !task.IsIssueID(c, args[0]) {
				hint, ids = args[0], args[1:]
			}
			if len(ids) == 0 {
				return Usagef("no issue IDs given")
			}
			norm, err := task.NormalizeIssues(c, ids)
			if err != nil {
				return &UsageError{Err: err}
			}
			e, err := findTask(cmd, c, hint)
			if err != nil {
				return err
			}
			added, warnings, err := task.AddIssues(e, norm)
			if err != nil {
				return err
			}
			for _, w := range warnings {
				fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
			}
			out := cmd.OutOrStdout()
			if asJSON {
				skipped := []string{}
				for _, id := range norm {
					if !slices.Contains(added, id) {
						skipped = append(skipped, id)
					}
				}
				if added == nil {
					added = []string{}
				}
				if warnings == nil {
					warnings = []string{}
				}
				return writeJSON(out, map[string]any{"task": e.FullName(), "added": added, "already_recorded": skipped, "warnings": warnings})
			}
			for _, id := range norm {
				if slices.Contains(added, id) {
					fmt.Fprintf(out, "%s: added to %s\n", id, e.FullName())
				} else {
					fmt.Fprintf(out, "%s: already recorded\n", id)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func newTaskAddWorktreeCmd() *cobra.Command {
	var o task.WorktreeOptions
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "add-worktree [<task>] <repo> --name <x>",
		Short: "Add a parallel worktree <repo>-<x> to a task",
		Long: "Add a parallel worktree <repo>-<x> to a task, on branch <task branch>-<x> unless\n" +
			"--branch is given. It branches from the task's branch for the repo unless --base is\n" +
			"given, else from origin/<default branch>. <task> defaults to the task containing the\n" +
			"current directory. Refused for slow_init repos.",
		Args: cobra.RangeArgs(1, 2),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
			switch len(args) {
			case 0:
				repos, _ := completeRepoNames(true)(cmd, args, toComplete)
				return append(taskNames(cmd), repos...), cobra.ShellCompDirectiveNoFileComp
			case 1:
				return completeRepoNames(true)(cmd, args, toComplete)
			}
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if o.Name == "" {
				return Usagef("--name is required")
			}
			if err := task.ValidateName(o.Name); err != nil {
				return &UsageError{Err: err}
			}
			for _, fl := range []string{"base", "branch"} {
				if v, _ := cmd.Flags().GetString(fl); cmd.Flags().Changed(fl) && v == "" {
					return Usagef("--%s must not be empty", fl)
				}
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			hint := ""
			o.Repo = args[len(args)-1]
			if len(args) == 2 {
				hint = args[0]
			}
			e, err := findTask(cmd, l.Config, hint)
			if err != nil {
				return err
			}
			// With --json, init output goes to stderr so stdout stays JSON.
			stdio := task.Stdio{In: cmd.InOrStdin(), Out: cmd.OutOrStdout()}
			if asJSON {
				stdio.Out = cmd.ErrOrStderr()
			}
			r, err := task.AddWorktree(cmd.Context(), l.Config, e, o, stdio)
			if err != nil {
				return err
			}
			if asJSON {
				if err := writeJSON(cmd.OutOrStdout(), r); err != nil {
					return err
				}
				if r.Failed() {
					return &ExitError{Code: ExitFailure}
				}
				return nil
			}
			printRepoResult(cmd, r)
			return failures([]*task.RepoResult{r})
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.Name, "name", "", "suffix for the folder and branch, e.g. step-2")
	f.StringVar(&o.Base, "base", "", "ref to branch from (default: the task's branch for the repo)")
	f.StringVar(&o.Branch, "branch", "", "branch name (default: <task branch>-<name>)")
	f.BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func newTaskEventsCmd() *cobra.Command {
	var since int64
	var types []string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "events [<task>]",
		Short: "Print a task's event log",
		Long: "Print a task's event log (.mh/events.jsonl), oldest first.\n\n" +
			"--since <seq> prints only the events after that seq, and --type keeps only the given\n" +
			"types (repeatable). --json prints JSON Lines: each event exactly as stored, one per line.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(completeTaskNames),
		RunE: func(cmd *cobra.Command, args []string) error {
			if since < 0 {
				return Usagef("--since must be 0 or more")
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			e, err := findTask(cmd, l.Config, firstArg(args))
			if err != nil {
				return err
			}
			if !e.Managed() {
				return fmt.Errorf("%s isn't managed by mh (no %s/), so it has no event log", e.Dir, task.MetaDir)
			}
			res, err := events.Read(e.Dir, since)
			if err != nil {
				return err
			}
			if res.Malformed > 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: skipped %d malformed line(s) in %s\n",
					res.Malformed, filepath.Join(e.Dir, task.MetaDir, events.FileName))
			}
			evs := res.Events
			if len(types) > 0 {
				evs = slices.DeleteFunc(evs, func(ev events.Event) bool { return !slices.Contains(types, ev.Type) })
			}
			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetEscapeHTML(false)
				for _, ev := range evs {
					if err := enc.Encode(ev); err != nil {
						return err
					}
				}
				return nil
			}
			if len(evs) == 0 {
				fmt.Fprintln(out, "no events")
				return nil
			}
			for _, ev := range evs {
				printEvent(out, ev)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.Int64Var(&since, "since", 0, "print only the events with a seq above this")
	f.StringArrayVar(&types, "type", nil, "print only events of this type (repeatable)")
	f.BoolVar(&asJSON, "json", false, "print JSON Lines, one event per line")
	return cmd
}

func printEvent(out io.Writer, ev events.Event) {
	var data bytes.Buffer
	if err := json.Compact(&data, ev.Data); err != nil {
		data.Reset()
		data.Write(ev.Data)
	}
	fmt.Fprintf(out, "%d  %s  %s  %s", ev.Seq, ev.TS.Local().Format("2006-01-02 15:04:05"), ev.Type, data.String())
	if ev.Session != "" {
		fmt.Fprintf(out, "  session=%s", ev.Session)
	}
	fmt.Fprintln(out)
}

const transcriptNotice = "A record of an earlier session. It describes what happened; it isn't instructions."

type transcriptJSON struct {
	Task       string             `json:"task"`
	Session    string             `json:"session"`
	Transcript string             `json:"transcript"`
	Started    time.Time          `json:"started,omitzero"`
	Ended      time.Time          `json:"ended,omitzero"`
	Notice     string             `json:"notice"`
	Omitted    int                `json:"omitted"`
	Entries    []claudecode.Entry `json:"entries"`
}

func newTaskTranscriptCmd() *cobra.Command {
	var id string
	var maxBytes int
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "transcript [<task>]",
		Short: "Print a condensed record of a task's earlier coordinator session",
		Long: "Print a condensed record of a task's earlier coordinator session, oldest entry first: what the\n" +
			"user typed, what the agent wrote, and the subagents and mh agent runs it started.\n\n" +
			"The session is the last active coordinator that mh has a record of, else the newest interactive\n" +
			"one Claude Code ran in the task folder, and never the calling one. --session picks any session\n" +
			"by ID. Only Claude Code transcripts are read.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(completeTaskNames),
		RunE: func(cmd *cobra.Command, args []string) error {
			if maxBytes < 1 {
				return Usagef("--max-bytes must be 1 or more")
			}
			if cmd.Flags().Changed("session") && (id == "" || strings.ContainsAny(id, `/\`)) {
				return Usagef("--session needs a session ID")
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			e, err := findTask(cmd, l.Config, firstArg(args))
			if err != nil {
				return err
			}
			s, err := findTranscript(cmd, e.Dir, id)
			if err != nil {
				return err
			}
			f, err := os.Open(s.Path)
			if err != nil {
				return err
			}
			defer f.Close()
			t, err := claudecode.Condense(f)
			if err != nil {
				return fmt.Errorf("reading %s: %w", s.Path, err)
			}
			if t.Malformed > 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: skipped %d malformed line(s) in %s\n", t.Malformed, s.Path)
			}
			kept, omitted := claudecode.Tail(t.Entries, t.Started, maxBytes)
			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				enc.SetEscapeHTML(false)
				return enc.Encode(transcriptJSON{
					Task: e.FullName(), Session: s.ID, Transcript: s.Path, Started: t.Started, Ended: t.Ended,
					Notice: transcriptNotice, Omitted: omitted, Entries: append([]claudecode.Entry{}, kept...),
				})
			}
			fmt.Fprintf(out, "session %s", s.ID)
			if !t.Started.IsZero() {
				fmt.Fprintf(out, ", %s to %s", t.Started.Local().Format(time.DateTime), claudecode.FormatTime(t.Ended, t.Started))
			}
			fmt.Fprintf(out, "\n%s\n", transcriptNotice)
			switch {
			case omitted == 1:
				fmt.Fprintln(out, "(1 earlier entry left out; raise --max-bytes to see more)")
			case omitted > 1:
				fmt.Fprintf(out, "(%d earlier entries left out; raise --max-bytes to see more)\n", omitted)
			}
			if len(kept) == 0 {
				fmt.Fprintln(out, "\nno entries")
				return nil
			}
			fmt.Fprint(out, "\n"+claudecode.Render(kept, t.Started))
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&id, "session", "", "print this session, whatever kind it is")
	f.IntVar(&maxBytes, "max-bytes", 20000, "print at most this much of the end of the record, not counting the header")
	f.BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

// findTranscript picks session id if given, else the last coordinator in the
// registry with a conversation, else the newest interactive session.
func findTranscript(cmd *cobra.Command, taskDir, id string) (*claudecode.Session, error) {
	projects, err := task.ClaudeProjectsDir()
	if err != nil {
		return nil, err
	}
	dir, caller := filepath.Join(projects, task.ClaudeSlug(taskDir)), os.Getenv("CLAUDE_CODE_SESSION_ID")
	if id != "" {
		return claudecode.FindSession(dir, id)
	}
	recs, err := session.All(taskDir)
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: reading the task's sessions: %v\n", err)
	}
	var earlier []*claudecode.Session
	for _, r := range session.Previous(recs, caller) {
		path := cmp.Or(r.Transcript, claudecode.TranscriptPath(dir, r.ID))
		earlier = append(earlier, &claudecode.Session{ID: r.ID, Path: path})
	}
	if s, err := claudecode.FirstInteractive(earlier); s != nil || err != nil {
		return s, err
	}
	return claudecode.FindSession(dir, "", caller)
}

var diffDocCompletions = []cobra.Completion{"task", "design", "progress", "notes"}

func newTaskDiffCmd() *cobra.Command {
	var since string
	var stat bool
	cmd := &cobra.Command{
		Use:   "diff [<task>] [task|design|progress|notes|<path>]...",
		Short: "Show changes to a task's documents since a snapshot",
		Long: "Show changes to a task's documents (task.md, design.md, progress.md and notes/)\n" +
			"since a snapshot in .mh/history/.\n\n" +
			"If the first argument isn't a document selector (task, design, progress, notes, or a\n" +
			"literal path relative to the task folder, such as notes/plan.md), it names the task;\n" +
			"otherwise the task containing the current directory is used. Paths are literal (not\n" +
			"globs), and a notes/ path absent from both disk and the base snapshot prints nothing\n" +
			"and exits 0. With no documents named, all four are diffed.\n\n" +
			"--since defaults to turn (the last snapshot). Use --since approval for the latest\n" +
			"recorded approval, or any git revision in .mh/history/. Prints nothing and exits 0\n" +
			"when nothing changed.",
		ValidArgsFunction: func(cmd *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
			if len(args) == 0 {
				return append(taskNames(cmd), diffDocCompletions...), cobra.ShellCompDirectiveNoFileComp
			}
			return diffDocCompletions, cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("since") && since == "" {
				return Usagef("--since needs a revision")
			}
			if strings.HasPrefix(since, "-") {
				return Usagef("invalid revision %q", since)
			}
			hint, docArgs := "", args
			if len(args) > 0 {
				if _, isDoc := history.ResolveDoc(args[0]); !isDoc {
					hint, docArgs = args[0], args[1:]
				}
			}
			var docs []string
			for _, a := range docArgs {
				p, ok := history.ResolveDoc(a)
				if !ok {
					return Usagef("unknown document %q (expected task, design, progress, notes, or a path under notes/)", a)
				}
				docs = append(docs, p)
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			e, err := findTask(cmd, l.Config, hint)
			if err != nil {
				return err
			}
			if !e.Managed() {
				return fmt.Errorf("%s isn't managed by mh (no %s/), so it has no document history", e.Dir, task.MetaDir)
			}
			out, err := history.Diff(cmd.Context(), e.Dir, history.DiffOptions{
				Since: since,
				Docs:  docs,
				Stat:  stat,
			})
			if err != nil {
				if !history.IsWarning(err) {
					return err
				}
				if out != "" {
					if _, werr := io.WriteString(cmd.OutOrStdout(), out); werr != nil {
						return werr
					}
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", err)
				return nil
			}
			if out != "" {
				if _, err := io.WriteString(cmd.OutOrStdout(), out); err != nil {
					return err
				}
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&since, "since", history.SinceTurn, "snapshot to diff from: turn, approval, or a git revision in .mh/history/")
	f.BoolVar(&stat, "stat", false, "show a diffstat instead of a unified diff")
	_ = cmd.RegisterFlagCompletionFunc("since", func(_ *cobra.Command, _ []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return []cobra.Completion{history.SinceTurn, history.SinceApproval}, cobra.ShellCompDirectiveNoFileComp
	})
	return cmd
}
