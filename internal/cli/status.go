package cli

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/frontmatter"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/status"
	"github.com/mrpdaemon/mh/internal/table"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// lookupFlags are --refresh and --cached.
type lookupFlags struct{ refresh, cached bool }

func (f *lookupFlags) add(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&f.refresh, "refresh", false, "ask GitHub about pull requests, however recent the last answer is")
	cmd.Flags().BoolVar(&f.cached, "cached", false, "show the pull requests as last seen, without asking GitHub")
}

func (f *lookupFlags) lookup() (status.Lookup, error) {
	switch {
	case f.refresh && f.cached:
		return 0, Usagef("--refresh and --cached can't be used together")
	case f.refresh:
		return status.LookupAlways, nil
	case f.cached:
		return status.LookupNever, nil
	}
	return status.LookupStale, nil
}

func newTaskStatusCmd() *cobra.Command {
	var asJSON bool
	var prs lookupFlags
	cmd := &cobra.Command{
		Use:     "status [<task>]",
		Aliases: []string{"show"},
		Short:   "Show where a task stands: what it needs, its phase and steps, agent runs and worktrees",
		Long: "Show where a task stands: whether it needs you, its phase and steps, its coordinator and\n" +
			"agent runs, its pull requests, and its worktrees' git state. Nothing is fetched from git\n" +
			"remotes. GitHub is asked about pull requests at most once per github.max_age.\n\n" +
			"<task> defaults to the task containing the current directory, else $MH_TASK.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(completeTaskNames),
		RunE: func(cmd *cobra.Command, args []string) error {
			how, err := prs.lookup()
			if err != nil {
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
			now := time.Now()
			s := status.Describe(cmd.Context(), l.Config, e, how, now)
			for _, w := range s.Warnings {
				fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
			}
			out := cmd.OutOrStdout()
			if asJSON {
				if err := writeJSON(out, s); err != nil {
					return err
				}
				if s.Error != "" {
					return &ExitError{Code: ExitFailure}
				}
				return nil
			}
			printStatus(out, s, now)
			if s.Error != "" {
				return errors.New(s.Error)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	prs.add(cmd)
	return cmd
}

func newTaskListCmd() *cobra.Command {
	var asJSON, verbose, frozen, all bool
	var typeNames []string
	var prs lookupFlags
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List active tasks with their phase, progress and what they need",
		Long: "List active tasks with their phase, progress and what they need. Nothing is fetched from\n" +
			"git remotes. GitHub is asked about pull requests at most once per github.max_age, for all\n" +
			"tasks together.\n\n" +
			"Frozen tasks (mh task freeze) are only counted, in the last line. --frozen lists those\n" +
			"instead, with since when and why they're set aside, and --all lists both. GitHub is only\n" +
			"asked about their pull requests with --refresh.\n\n" +
			"--type lists and counts only tasks of the types given. The types are: " + strings.Join(tasktype.Names(), ", ") + ".\n" +
			"A TYPE column shows each task's type if the listed ones have more than one.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sel := status.SelectActive
			switch {
			case frozen && all:
				return Usagef("--frozen and --all can't be used together")
			case frozen:
				sel = status.SelectFrozen
			case all:
				sel = status.SelectAll
			}
			types, err := typesNamed(typeNames)
			if err != nil {
				return err
			}
			how, err := prs.lookup()
			if err != nil {
				return err
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			now := time.Now()
			list, err := status.List(cmd.Context(), l.Config, sel, types, how, now)
			if err != nil {
				return err
			}
			tasks := append([]*status.Status{}, list.Active...) // not nil, for the JSON
			tasks = append(tasks, list.Frozen...)
			for _, w := range list.Warnings {
				fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
			}
			for _, s := range tasks {
				if s.Error != "" && !asJSON {
					fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", s.Error)
				}
				for _, w := range s.Warnings {
					fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s: %s\n", s.Name, w)
				}
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, tasks)
			}
			return printListing(out, list, sel, types, verbose, l.Config.Paths.TasksDir, now)
		},
	}
	cmd.Flags().BoolVar(&frozen, "frozen", false, "list the frozen tasks instead")
	cmd.Flags().BoolVar(&all, "all", false, "list the frozen tasks too, in a section of their own")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON, one status object per task")
	cmd.Flags().BoolVar(&verbose, "verbose", false, "list every worktree with its git state instead")
	cmd.Flags().StringArrayVar(&typeNames, "type", nil, "list only tasks of this `type` (repeatable)")
	_ = cmd.RegisterFlagCompletionFunc("type", func(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return tasktype.Names(), cobra.ShellCompDirectiveNoFileComp
	})
	prs.add(cmd)
	return cmd
}

// typesNamed returns the types with those names.
func typesNamed(names []string) ([]*tasktype.Type, error) {
	var types []*tasktype.Type
	for _, n := range names {
		t, ok := tasktype.Get(n)
		if !ok {
			return nil, Usagef("--type: unknown type %q; the types are: %s", n, strings.Join(tasktype.Names(), ", "))
		}
		if !slices.Contains(types, t) {
			types = append(types, t)
		}
	}
	return types, nil
}

// printListing prints the selected tasks, and in the default list how many are frozen.
// types are those given with --type.
func printListing(out io.Writer, l *status.Listing, sel status.Selection, types []*tasktype.Type, verbose bool, tasksDir string, now time.Time) error {
	width := terminalWidth(out)
	ofType, typeFlags := "", ""
	if len(types) > 0 {
		var names []string
		for _, t := range types {
			names = append(names, t.Name)
		}
		ofType = " of type " + strings.Join(names, " or ")
		typeFlags = " --type " + strings.Join(names, " --type ")
	}
	list, listFrozen := printList, printFrozenList
	if verbose {
		list = func(out io.Writer, tasks []*status.Status, withType bool, _ time.Time, width int) error {
			return printWorktreeList(out, tasks, withType, width)
		}
		listFrozen = list
	}
	withType := severalTypes(l)
	if sel != status.SelectFrozen {
		if len(l.Active) == 0 {
			fmt.Fprintf(out, "no active tasks%s in %s\n", ofType, tasksDir)
		} else if err := list(out, l.Active, withType, now, width); err != nil {
			return err
		}
	}
	switch n := l.FrozenCount; {
	case n == 0:
		if sel == status.SelectFrozen {
			fmt.Fprintf(out, "no frozen tasks%s in %s\n", ofType, tasksDir)
		}
		return nil
	case sel == status.SelectActive:
		tasks := "tasks"
		if n == 1 {
			tasks = "task"
		}
		fmt.Fprintf(out, "%d frozen %s%s (mh task list --frozen%s)\n", n, tasks, ofType, typeFlags)
		return nil
	case sel == status.SelectAll:
		fmt.Fprint(out, "\nfrozen:\n")
	}
	return listFrozen(out, l.Frozen, withType, now, width)
}

// severalTypes reports whether the listed tasks differ in their type. One that this mh
// doesn't know counts as another type.
func severalTypes(l *status.Listing) bool {
	tasks := slices.Concat(l.Active, l.Frozen)
	return slices.ContainsFunc(tasks, func(s *status.Status) bool { return s.Type != tasks[0].Type })
}

func printList(out io.Writer, tasks []*status.Status, withType bool, now time.Time, width int) error {
	rows := make([][]string, 0, len(tasks))
	for _, s := range tasks {
		last := "-"
		if t := lastActivity(s); !t.IsZero() {
			last = age(t, now)
		}
		rows = append(rows, append(listCells(s, withType), table.Printable(last), table.Printable(listAttention(s, now))))
	}
	header := append(taskHeader(withType), "PHASE", "STEPS", "LAST", "ATTENTION")
	return table.Print(out, header, rows, width)
}

func printFrozenList(out io.Writer, tasks []*status.Status, withType bool, now time.Time, width int) error {
	rows := make([][]string, 0, len(tasks))
	for _, s := range tasks {
		since, note := "-", "" // the mark can't be read
		if f := s.Frozen; f != nil {
			since, note = age(f.Since, now), f.Note
		}
		rows = append(rows, append(listCells(s, withType), since, table.Printable(table.OrDash(note))))
	}
	header := append(taskHeader(withType), "PHASE", "STEPS", "FROZEN", "NOTE")
	return table.Print(out, header, rows, width)
}

// taskHeader and taskCells are the columns that every table begins with.
func taskHeader(withType bool) []string {
	if withType {
		return []string{"TASK", "TYPE"}
	}
	return []string{"TASK"}
}

func taskCells(name string, s *status.Status, withType bool) []string {
	if withType {
		return []string{table.Printable(name), table.OrDash(s.Type)}
	}
	return []string{table.Printable(name)}
}

// listCells are the columns that both lists begin with.
func listCells(s *status.Status, withType bool) []string {
	name := s.Name
	if s.Error != "" {
		name += " (broken)"
	}
	steps := "-"
	if n := len(s.FrontMatter.Steps); n > 0 {
		steps = fmt.Sprintf("%d/%d", stepsDone(s), n)
	}
	return append(taskCells(name, s, withType), table.Printable(listPhase(s)), steps)
}

func listPhase(s *status.Status) string {
	fm := s.FrontMatter
	switch {
	case !s.Managed:
		return "unmanaged"
	case fm.Stale:
		return fm.Phase + " (stale)"
	case fm.Phase != "":
		return fm.Phase
	case fm.State == frontmatter.Missing:
		return "unstructured"
	case fm.State == frontmatter.Invalid:
		return "invalid"
	}
	return "-"
}

// How much is shown of a text that can be long, in characters.
const (
	maxTitle   = 60  // of a pull request
	maxSummary = 120 // in the list; that of a pull request has its number of comments at the end
)

func listAttention(s *status.Status, now time.Time) string {
	a := s.Attention
	if a.State == status.Unknown {
		if s.Error != "" {
			return "unknown" // the error is on stderr
		}
		if s.NeedsTrust {
			return "unknown (hooks not trusted)"
		}
		return "unknown (no hooks)"
	}
	a.Summary = table.Truncate(a.Summary, maxSummary)
	return attentionText(a, now)
}

// lastActivity is the last event or change of a session's activity, or zero.
func lastActivity(s *status.Status) time.Time {
	var last time.Time
	if s.LastEvent != nil {
		last = s.LastEvent.TS.Time
	}
	for _, se := range s.Sessions {
		if se.Since != nil && se.Since.After(last) {
			last = *se.Since
		}
	}
	return last
}

func printWorktreeList(out io.Writer, tasks []*status.Status, withType bool, width int) error {
	header := append(taskHeader(withType), "WORKTREE", "BRANCH", "STATE")
	rows := make([][]string, 0, len(tasks))
	for _, s := range tasks {
		name := s.Name
		switch {
		case s.Error != "":
			name += " (broken)"
		case !s.Managed:
			name += " (unmanaged)"
		}
		if len(s.Worktrees) == 0 {
			rows = append(rows, append(taskCells(name, s, withType), "-", "-", "-"))
		}
		for _, w := range s.Worktrees {
			branch := w.Branch
			if w.PR != 0 {
				branch = prName(w) + " at " + shortSHA(w.Head)
			}
			rows = append(rows, append(taskCells(name, s, withType), table.Printable(w.Dir), table.Printable(table.OrDash(branch)), table.Printable(worktreeState(w))))
		}
	}
	return table.Print(out, header, rows, width)
}

func printStatus(out io.Writer, s *status.Status, now time.Time) {
	tw := tabwriter.NewWriter(out, 14, 0, 1, ' ', 0)
	row := func(label, format string, args ...any) {
		fmt.Fprintf(tw, "%s\t%s\n", label, table.Printable(fmt.Sprintf(format, args...)))
	}
	fm, stale := s.FrontMatter, ""
	if fm.Stale {
		stale = " (stale: " + frontmatter.FileName + " has errors)"
	}
	row("task:", "%s", s.Name)
	row("folder:", "%s", s.Dir)
	row("attention:", "%s", attentionText(s.Attention, now))
	if f := s.Frozen; f != nil {
		note := ""
		if f.Note != "" {
			note = ": " + f.Note
		}
		row("frozen:", "since %s (mh task freeze)%s; mh task unfreeze %s brings it back", f.SinceText(now), note, s.Name)
	} else if w := s.WindDown; w != nil {
		row("winding down:", "since %s (mh down); mh task run %s or mh up lifts it", w.SinceText(now), s.Name)
	}
	label := "not ready:"
	for _, b := range s.ArchiveBlockers {
		row(label, "%s", b)
		label = ""
	}
	if s.RemovableWorktree != "" {
		row("", "%s", task.RmWorktreeHint(s.Name, s.RemovableWorktree))
	}
	switch {
	case fm.Approved != "":
		row("phase:", "%s (approved %s)%s", fm.Phase, fm.Approved, stale)
	case fm.Phase != "":
		row("phase:", "%s%s", fm.Phase, stale)
	case fm.State == frontmatter.Invalid:
		row("phase:", "invalid")
	}
	for _, e := range fm.Errors {
		row("", "error: %s", e)
	}
	for _, w := range fm.Warnings {
		row("", "warning: %s", w)
	}
	if fm.Next != "" {
		row("next:", "%s%s", fm.Next, stale)
	}
	if c := s.Coordinator; c != nil {
		row("coordinator:", "%s", coordinatorText(c, now))
	}
	if len(s.Issues) > 0 {
		row("issues:", "%s", strings.Join(s.Issues, ", "))
	}
	if !s.Managed {
		row("managed:", "no (v2-style folder without %s/)", task.MetaDir)
	}
	if s.Created != nil {
		row("created:", "%s", s.Created.Format("2006-01-02 15:04:05 MST"))
	}
	if s.Type != "" {
		row("type:", "%s", s.Type)
	}
	if s.Playbook != "" {
		row("playbook:", "%s", s.Playbook)
	}
	switch {
	case s.DefaultProfile != "":
		row("profile:", "%s, default profile %s", cmp.Or(s.Profile, "none"), s.DefaultProfile)
	case s.Profile != "":
		row("profile:", "%s", s.Profile)
	}
	label = "roles:"
	for _, role := range slices.Sorted(maps.Keys(s.Roles)) {
		for _, key := range slices.Sorted(maps.Keys(s.Roles[role])) {
			row(label, "%s.%s=%s", role, key, s.Roles[role][key])
			label = ""
		}
	}
	if s.Source != "" {
		row("source:", "%s", s.Source)
	}
	if t := s.Tracker; t != nil && !t.Plain() {
		row("tracker:", "%s", trackerText(s.Name, *t))
	}
	if ev := s.LastEvent; ev != nil {
		row("last event:", "%s, %s ago", ev.Type, age(ev.TS.Time, now))
	}
	_ = tw.Flush()

	if len(fm.Steps) > 0 {
		fmt.Fprintf(out, "steps: %d of %d done%s\n", stepsDone(s), len(fm.Steps), stale)
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		for _, st := range fm.Steps {
			fmt.Fprintf(tw, "  %d\t%s\t%s\t%s\n", st.ID, st.Status, table.Printable(table.OrDash(st.Worktree)), table.Printable(stepText(st)))
		}
		_ = tw.Flush()
	}
	if len(s.Runs) > 0 {
		fmt.Fprintln(out, "runs:")
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		for _, r := range s.Runs {
			fmt.Fprintf(tw, "  %s\t%s\n", table.Printable(r.Out), table.Printable(runText(r, now)))
		}
		_ = tw.Flush()
	}
	printPRs(out, s, now)
	printWorktrees(out, s.Worktrees, s.Branches, now)
}

func printPRs(out io.Writer, s *status.Status, now time.Time) {
	if len(s.PRs) == 0 {
		return
	}
	heading := "pull requests"
	if !s.PRsAsOf.IsZero() {
		heading += " (as of " + age(s.PRsAsOf, now) + " ago)"
	}
	fmt.Fprintln(out, heading+":")
	severalRepos := slices.ContainsFunc(s.PRs, func(pr github.PR) bool { return pr.Repo != s.PRs[0].Repo })
	conflicts := slices.ContainsFunc(s.PRs, func(pr github.PR) bool { return pr.Conflicts })
	reviews := slices.ContainsFunc(s.PRs, func(pr github.PR) bool { return len(pr.NewReviews) > 0 })
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, pr := range s.PRs {
		var cells []string
		if severalRepos {
			cells = append(cells, pr.Repo)
		}
		cells = append(cells, fmt.Sprintf("#%d", pr.Number), prState(pr.State, pr.Draft), prReview(pr), prChecks(pr))
		switch {
		case pr.Conflicts:
			cells = append(cells, "conflicts")
		case conflicts:
			cells = append(cells, "")
		}
		if reviews {
			cells = append(cells, status.NewReviews(pr))
		}
		cells = append(cells, pr.Branch+" -> "+pr.Base, table.Truncate(pr.Title, maxTitle))
		for i := range cells {
			cells[i] = table.Printable(cells[i])
		}
		fmt.Fprintf(tw, "  %s\n", strings.Join(cells, "\t"))
	}
	_ = tw.Flush()
}

func prState(state string, draft bool) string {
	if state == github.Open && draft {
		return "draft"
	}
	return state
}

func prReview(pr github.PR) string {
	switch pr.Review {
	case github.ReviewNone:
		return "no review required"
	case github.ReviewRequired:
		return "review required"
	}
	return strings.ReplaceAll(pr.Review, "-", " ")
}

func prChecks(pr github.PR) string {
	if pr.Checks == github.ChecksNone {
		return "no checks"
	}
	return "checks " + pr.Checks
}

func printWorktrees(out io.Writer, worktrees []task.WorktreeInfo, branches []task.BranchInfo, now time.Time) {
	var homeless []string // repos of branches without a worktree to list them under
	for _, b := range branches {
		if !slices.Contains(homeless, b.Repo) && !slices.ContainsFunc(worktrees, func(w task.WorktreeInfo) bool { return w.Dir == b.Repo }) {
			homeless = append(homeless, b.Repo)
		}
	}
	if len(worktrees)+len(homeless) == 0 {
		fmt.Fprintln(out, "worktrees: none")
		return
	}
	fmt.Fprintln(out, "worktrees:")
	for _, w := range worktrees {
		fmt.Fprintf(out, "  %s (repo %s)\n", w.Dir, table.OrDash(w.Repo))
		tw := tabwriter.NewWriter(out, 0, 0, 1, ' ', 0)
		fmt.Fprintf(tw, "    path:\t%s\n", w.Path)
		if w.PR != 0 {
			fmt.Fprintf(tw, "    pr:\t%s\n", prName(w))
			fmt.Fprintf(tw, "    commit:\t%s\n", table.OrDash(shortSHA(w.Head)))
		} else {
			fmt.Fprintf(tw, "    branch:\t%s\n", table.OrDash(w.Branch))
		}
		if w.Base != "" {
			fmt.Fprintf(tw, "    base:\t%s (%s)\n", w.Base, shortSHA(w.BaseSHA))
		}
		if !w.Recorded {
			fmt.Fprintf(tw, "    recorded:\tno\n")
		}
		fmt.Fprintf(tw, "    state:\t%s\n", worktreeState(w))
		if l := w.Landing; l != nil {
			fmt.Fprintf(tw, "    landed:\t%s, %s ago\n", shortSHA(l.SHA), age(l.Landed, now))
		}
		printShared(tw, "also has:", branches, w.Dir)
		_ = tw.Flush()
	}
	for _, repo := range homeless {
		fmt.Fprintf(out, "  %s (no worktree)\n", table.Printable(repo))
		tw := tabwriter.NewWriter(out, 0, 0, 1, ' ', 0)
		printShared(tw, "has:", branches, repo)
		_ = tw.Flush()
	}
}

// printShared prints a row for each of branches that shares the worktree dir.
func printShared(tw io.Writer, label string, branches []task.BranchInfo, dir string) {
	for _, b := range branches {
		if b.Repo == dir {
			fmt.Fprintf(tw, "    %s\t%s\n", label, sharedBranch(b, dir))
			label = ""
		}
	}
}

// sharedBranch describes a recorded branch that shares the worktree dir, in one line.
func sharedBranch(b task.BranchInfo, dir string) string {
	s := fmt.Sprintf("%s from %s (%s)", b.Branch, b.Base, shortSHA(b.BaseSHA))
	switch {
	case b.Error != "":
		s += ", error: " + b.Error
	case !b.Exists:
		s += ", deleted"
	case b.Worktree == dir:
		s += ", checked out"
	case b.Worktree != "":
		s += ", checked out in " + b.Worktree
	}
	return table.Printable(s)
}

// prName names the pull request that the worktree is for.
func prName(w task.WorktreeInfo) string { return fmt.Sprintf("%s#%d", w.Repo, w.PR) }

func shortSHA(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// worktreeState summarizes a worktree's live state in one line.
func worktreeState(w task.WorktreeInfo) string {
	if !w.Exists {
		return "missing"
	}
	var parts []string
	switch {
	case w.PR != 0:
		if w.CurrentBranch != "" {
			parts = append(parts, "on branch "+w.CurrentBranch)
		}
		if w.CurrentHead != "" && w.CurrentHead != w.Head {
			parts = append(parts, "HEAD at "+shortSHA(w.CurrentHead))
		}
	case w.Branch != "" && w.CurrentBranch != w.Branch:
		parts = append(parts, "on "+table.OrDash(w.CurrentBranch))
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

func attentionText(a status.Attention, now time.Time) string {
	s := strings.ReplaceAll(a.State, "-", " ")
	if a.Since != nil {
		s += ", " + age(*a.Since, now)
	}
	if a.Summary != "" {
		s += ": " + table.Printable(a.Summary)
	}
	return s
}

func coordinatorText(c *status.Coordinator, now time.Time) string {
	s := c.Activity
	if s == session.Permission {
		s = "waiting for permission"
	}
	if c.Since != nil {
		s += ", " + age(*c.Since, now)
	}
	where := "unknown process"
	if c.PID != 0 {
		where = fmt.Sprintf("process %d", c.PID)
	}
	if c.Pane != "" {
		where += ", pane " + c.Pane
	}
	return s + " (" + where + ")"
}

func stepsDone(s *status.Status) int {
	n := 0
	for _, st := range s.FrontMatter.Steps {
		if st.Status == frontmatter.StatusDone {
			n++
		}
	}
	return n
}

func stepText(st frontmatter.Step) string {
	s := st.Title
	if len(st.Needs) > 0 {
		var ids []string
		for _, id := range st.Needs {
			ids = append(ids, strconv.Itoa(id))
		}
		s += " (needs " + strings.Join(ids, ", ") + ")"
	}
	return table.OrDash(strings.TrimSpace(s))
}

func runText(r agentrun.RunStatus, now time.Time) string {
	s := r.Activity()
	if r.RunAs == config.RunSubagent {
		s += " (subagent)"
	}
	s += ", "
	// A run that a signal ended has a reason, and At is its end.
	if r.Active() || r.State == agentrun.StateInterrupted && r.Reason == "" {
		s += "started "
	}
	s += age(r.At, now) + " ago"
	if f := r.Findings; f != nil {
		s += fmt.Sprintf(": %d high, %d medium, %d low", f.High, f.Medium, f.Low)
	}
	if r.Reason != "" {
		s += ": " + r.Reason
	}
	return s
}

func age(t, now time.Time) string { return status.Age(t, now) }
