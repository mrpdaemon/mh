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
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/frontmatter"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/status"
	"github.com/mrpdaemon/mh/internal/task"
)

func newTaskStatusCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:     "status [<task>]",
		Aliases: []string{"show"},
		Short:   "Show where a task stands: what it needs, its phase and steps, agent runs and worktrees",
		Long: "Show where a task stands: whether it needs you, its phase and steps, its coordinator and\n" +
			"agent runs, and its worktrees' git state. Nothing is fetched.\n\n" +
			"<task> defaults to the task containing the current directory, else $MH_TASK.",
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
			now := time.Now()
			s := status.Describe(cmd.Context(), l.Config, e, now)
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
	return cmd
}

func newTaskListCmd() *cobra.Command {
	var asJSON, verbose bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List active tasks with their phase, progress and what they need",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			now := time.Now()
			tasks, err := status.List(cmd.Context(), l.Config, now)
			if err != nil {
				return err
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
			switch {
			case asJSON:
				return writeJSON(out, tasks)
			case len(tasks) == 0:
				fmt.Fprintf(out, "no tasks in %s\n", l.Config.Paths.TasksDir)
				return nil
			}
			width := terminalWidth(out)
			if verbose {
				return printWorktreeList(out, tasks, width)
			}
			return printList(out, tasks, now, width)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON, one status object per task")
	cmd.Flags().BoolVar(&verbose, "verbose", false, "list every worktree with its git state instead")
	return cmd
}

func printList(out io.Writer, tasks []*status.Status, now time.Time, width int) error {
	rows := make([][]string, 0, len(tasks))
	for _, s := range tasks {
		name := s.Name
		if s.Error != "" {
			name += " (broken)"
		}
		steps := "-"
		if n := len(s.FrontMatter.Steps); n > 0 {
			steps = fmt.Sprintf("%d/%d", stepsDone(s), n)
		}
		last := "-"
		if t := lastActivity(s); !t.IsZero() {
			last = age(t, now)
		}
		rows = append(rows, []string{printable(name), printable(listPhase(s)), printable(steps), printable(last), printable(listAttention(s, now))})
	}
	header := []string{"TASK", "PHASE", "STEPS", "LAST", "ATTENTION"}
	return printFitted(out, header, rows, width)
}

// printFitted prints a table, with its last column shortened to fit width.
func printFitted(out io.Writer, header []string, rows [][]string, width int) error {
	fitLastColumn(rows, header, width)
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(header, "\t"))
	for _, row := range rows {
		fmt.Fprintln(tw, strings.Join(row, "\t"))
	}
	return tw.Flush()
}

// fitLastColumn shortens the last column — the last header cell included — to
// what is left of width once the fixed columns have taken their share, marking
// each cut with "…". A fixed column is as wide as its widest cell plus the
// tabwriter's padding of 2; the last column of a line is not padded. The fixed
// headers stay whole: shortening one would narrow a column the fit already
// counted. When the width is unknown or too narrow to leave one column of
// room, nothing changes and the line wraps as before.
func fitLastColumn(rows [][]string, header []string, width int) {
	if width <= 0 {
		return
	}
	fixed := 0
	for i := range header[:len(header)-1] {
		w := utf8.RuneCountInString(header[i])
		for _, row := range rows {
			if n := utf8.RuneCountInString(row[i]); n > w {
				w = n
			}
		}
		fixed += w + 2
	}
	available := width - fixed
	if available < 1 {
		return
	}
	header[len(header)-1] = truncateToWidth(header[len(header)-1], available)
	for _, row := range rows {
		row[len(row)-1] = truncateToWidth(row[len(row)-1], available)
	}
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

func listAttention(s *status.Status, now time.Time) string {
	const maxSummary = 60
	a := s.Attention
	if a.State == status.Unknown {
		if s.Error != "" {
			return "unknown" // the error is on stderr
		}
		return "unknown (no hooks)"
	}
	if r := []rune(a.Summary); len(r) > maxSummary {
		a.Summary = string(r[:maxSummary-1]) + "…"
	}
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

func printWorktreeList(out io.Writer, tasks []*status.Status, width int) error {
	header := []string{"TASK", "WORKTREE", "BRANCH", "STATE"}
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
			rows = append(rows, []string{printable(name), "-", "-", "-"})
		}
		for _, w := range s.Worktrees {
			rows = append(rows, []string{printable(name), printable(w.Dir), printable(orDash(w.Branch)), printable(worktreeState(w))})
		}
	}
	return printFitted(out, header, rows, width)
}

func printStatus(out io.Writer, s *status.Status, now time.Time) {
	tw := tabwriter.NewWriter(out, 14, 0, 1, ' ', 0)
	row := func(label, format string, args ...any) {
		fmt.Fprintf(tw, "%s\t%s\n", label, printable(fmt.Sprintf(format, args...)))
	}
	fm, stale := s.FrontMatter, ""
	if fm.Stale {
		stale = " (stale: " + frontmatter.FileName + " has errors)"
	}
	row("task:", "%s", s.Name)
	row("folder:", "%s", s.Dir)
	row("attention:", "%s", attentionText(s.Attention, now))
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
	if ev := s.LastEvent; ev != nil {
		row("last event:", "%s, %s ago", ev.Type, age(ev.TS.Time, now))
	}
	_ = tw.Flush()

	if len(fm.Steps) > 0 {
		fmt.Fprintf(out, "steps: %d of %d done%s\n", stepsDone(s), len(fm.Steps), stale)
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		for _, st := range fm.Steps {
			fmt.Fprintf(tw, "  %d\t%s\t%s\t%s\n", st.ID, st.Status, printable(orDash(st.Worktree)), printable(stepText(st)))
		}
		_ = tw.Flush()
	}
	if len(s.Runs) > 0 {
		fmt.Fprintln(out, "runs:")
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		for _, r := range s.Runs {
			fmt.Fprintf(tw, "  %s\t%s\n", printable(r.Out), printable(runText(r, now)))
		}
		_ = tw.Flush()
	}
	printWorktrees(out, s.Worktrees, now)
}

func printWorktrees(out io.Writer, worktrees []task.WorktreeInfo, now time.Time) {
	if len(worktrees) == 0 {
		fmt.Fprintln(out, "worktrees: none")
		return
	}
	fmt.Fprintln(out, "worktrees:")
	for _, w := range worktrees {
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
		if l := w.Landing; l != nil {
			fmt.Fprintf(tw, "    landed:\t%s, %s ago\n", shortSHA(l.SHA), age(l.Landed, now))
		}
		_ = tw.Flush()
	}
}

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

func attentionText(a status.Attention, now time.Time) string {
	s := strings.ReplaceAll(a.State, "-", " ")
	if a.Since != nil {
		s += ", " + age(*a.Since, now)
	}
	if a.Summary != "" {
		s += ": " + printable(a.Summary)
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
	return orDash(strings.TrimSpace(s))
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

// age is how long ago t was, in its largest whole unit.
func age(t, now time.Time) string {
	switch d := now.Sub(t); {
	case d < time.Minute:
		return "<1m"
	case d < time.Hour:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", d/time.Hour)
	default:
		return fmt.Sprintf("%dd", d/(24*time.Hour))
	}
}
