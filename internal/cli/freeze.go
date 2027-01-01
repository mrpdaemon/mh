package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/down"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/table"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

func newTaskFreezeCmd() *cobra.Command {
	var note string
	var wait waitFlags
	cmd := &cobra.Command{
		Use:   "freeze <task> [--note <text>] [--wait <duration> | --now]",
		Short: "Set a task aside for a long time, with all that it has",
		Long: `Set a task aside for a long time. mh winds it down as mh down does, marks it as
frozen and closes its window. Its folder, worktrees, branches and uncommitted
changes stay as they are, and mh starts nothing in it until mh task unfreeze.

If the task can't be wound down, or Ctrl-C ends the wait, it isn't frozen, and the
command exits 1. Run it again to finish. If mh only can't tell whether a coordinator
runs, since its harness doesn't report its sessions and there's no pane to look at,
the task is frozen, with a warning.

On a frozen task, --note replaces the note. Refused from inside a session that it
would stop.`,
		Args:              taskArgs(1),
		ValidArgsFunction: completeArgs(completeActiveTasks),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gates.Refused(cmd.CommandPath()); err != nil {
				return err
			}
			var newNote *string
			if cmd.Flags().Changed("note") {
				newNote = &note
			}
			if strings.ContainsAny(note, "\r\n") {
				return Usagef("--note must be a single line")
			}
			if err := wait.parse(cmd); err != nil {
				return err
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			e, err := findManagedTask(cmd, l.Config, args[0])
			if err != nil {
				return fmt.Errorf("%w (nothing was changed)", err)
			}
			return freezeTask(cmd, l, e, newNote, downOptions(cmd, l, wait))
		},
	}
	cmd.Flags().StringVar(&note, "note", "", "why the task is set aside, in one line")
	wait.add(cmd)
	return cmd
}

// freezeTask winds e down with o, marks it as frozen and closes its window. A nil
// note is one that wasn't given.
func freezeTask(cmd *cobra.Command, l *config.Loaded, e *task.Entry, note *string, o down.Options) error {
	if frozen, err := keepFrozen(cmd, e, note); frozen {
		return err
	}
	out, name := cmd.OutOrStdout(), e.FullName()
	o.Command, o.Tasks, o.AllowUnseen = cmd.CommandPath(), []*task.Entry{e}, true
	ctx, stop := untilInterrupted(cmd)
	defer stop()
	res, err := down.Run(ctx, l, o)
	if err != nil {
		return err
	}
	// Another mh task freeze can have been faster, which looks like a wind-down that was called off.
	if frozen, err := keepFrozen(cmd, e, note); frozen {
		return err
	}
	t := &res.Tasks[0]
	why := whyNotDown(ctx, e, t)
	if why != "" || t.Outcome == down.Interrupted {
		if err := printOutcomes(out, res); err != nil {
			return err
		}
	}
	if why != "" {
		return fmt.Errorf("%s isn't frozen: %s", name, why)
	}

	text := ""
	if note != nil {
		text = *note
	}
	mark, err := task.Freeze(e.Dir, name, text, time.Now())
	if mark.Since.IsZero() {
		return fmt.Errorf("%s isn't frozen: %w", name, err)
	}
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: freezing %s: %v\n", name, err)
	}
	fmt.Fprintf(out, "%s is frozen: %s\n", name, e.Dir)
	printNote(out, mark)
	fmt.Fprintf(out, "bring it back with: %s\n", runner.Quote([]string{"mh", "task", "unfreeze", name}))
	if t.Unseen != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s doesn't report its sessions, so mh can't tell whether a coordinator of %s still runs: if one does, quit it yourself\n", t.Unseen, name)
	}
	// Last, since the window may hold the shell running this mh.
	findTaskWindow(cmd, l.Config, e).close(cmd)
	return nil
}

// keepFrozen reports whether the task is frozen already, and then only replaces its
// note, if there's a new one. A mark that can't be read is for task.Freeze to replace.
func keepFrozen(cmd *cobra.Command, e *task.Entry, note *string) (frozen bool, err error) {
	old, _ := task.ReadFrozen(e.Dir)
	if old == nil {
		return false, nil
	}
	mark, name := *old, e.FullName()
	if note != nil {
		if mark, err = task.SetFrozenNote(e.Dir, name, *note); mark.Since.IsZero() {
			return true, err
		}
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: changing the note of %s: %v\n", name, err)
		}
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "%s is already frozen since %s\n", name, mark.SinceText(time.Now()))
	printNote(out, mark)
	return true, nil
}

// whyNotDown says why the task can't be marked as frozen after its wind-down, or
// returns "". It changes t's outcome if something has started since.
func whyNotDown(ctx context.Context, e *task.Entry, t *down.Task) string {
	again := "; run " + runner.Quote([]string{"mh", "task", "freeze", t.Name}) + " again "
	settled := again + "once that's settled"
	startedAgain := "it was started again meanwhile" + settled
	switch {
	case t.Outcome == down.NotStopped:
		return "something in it still runs, or may" + settled
	case t.Outcome == down.StartedAgain:
		return startedAgain
	case t.Outcome == down.WindingDown || ctx.Err() != nil:
		return "the command was cancelled" + again + "to finish"
	}
	live, err := session.Live(e.Dir)
	if err != nil {
		return fmt.Sprintf("mh can't tell whether a session runs in it (%v)", err) + settled
	}
	calledOff := false
	if t.Outcome != down.NotRunning {
		mark, err := task.ReadWindDown(e.Dir)
		calledOff = mark == nil && err == nil
	}
	if len(live) == 0 && !calledOff {
		return ""
	}
	if t.Outcome == down.Stopped {
		t.Detail = "" // what comes next in the task, as if it were down
	}
	t.Outcome = down.StartedAgain
	return startedAgain
}

func printNote(out io.Writer, f task.Frozen) {
	if f.Note != "" {
		fmt.Fprintf(out, "  note: %s\n", table.Printable(f.Note))
	}
}

func newTaskUnfreezeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "unfreeze <task>",
		Short: "Bring a frozen task back, and show the state of its worktrees",
		Long: `Bring a frozen task back. It starts nothing: mh task run continues the task.

It fetches the default branch of each of the task's repos, and shows how far each
worktree is behind it. For a task with worktrees of pull requests, it fetches nothing:
it shows the commit that each is at, and names the command that looks for new ones.

Refused if one of the task's own agents runs it.`,
		Args:              taskArgs(1),
		ValidArgsFunction: completeArgs(completeFrozenTasks),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gates.Refused(cmd.CommandPath()); err != nil {
				return err
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			e, err := findNamedTask(cmd, l.Config, args[0])
			if err != nil {
				return fmt.Errorf("%w (nothing was changed)", err)
			}
			return unfreezeTask(cmd, l, e)
		},
	}
}

func unfreezeTask(cmd *cobra.Command, l *config.Loaded, e *task.Entry) error {
	name, out, errOut := e.FullName(), cmd.OutOrStdout(), cmd.ErrOrStderr()
	byAgent, err := agentRunsMH(l, e.Dir)
	switch {
	case byAgent:
		return fmt.Errorf("an agent of %s runs this command, and only the user brings the task back: run it in another terminal (nothing was changed)", name)
	case err != nil:
		return fmt.Errorf("mh can't tell whether an agent of %s runs this command: %w (nothing was changed)", name, err)
	}
	mark, err := task.Unfreeze(e.Dir, name)
	switch {
	case mark == nil && err != nil:
		return fmt.Errorf("unfreezing %s: %w", name, err)
	case mark == nil:
		fmt.Fprintf(out, "%s isn't frozen\n", name)
		return nil
	case err != nil:
		fmt.Fprintf(errOut, "mh: warning: unfreezing %s: %v\n", name, err)
	}
	now, since := time.Now(), ""
	if !mark.Since.IsZero() { // else mh couldn't read the mark
		since = fmt.Sprintf(" (since %s, %s)", mark.SinceText(now), age(mark.Since, now))
	}
	fmt.Fprintf(out, "%s is no longer frozen%s\n", name, since)
	printNote(out, *mark)

	ctx, c := cmd.Context(), l.Config
	for _, w := range task.FetchDefaults(ctx, task.Describe(ctx, c, e)) {
		fmt.Fprintf(errOut, "mh: warning: %s\n", w)
	}
	in := task.Describe(ctx, c, e)
	if in.Error != "" {
		fmt.Fprintf(errOut, "mh: warning: %s\n", in.Error)
	}
	if t := in.TaskType(); t != nil && t.Worktrees == tasktype.WorktreesPRHead {
		if len(in.Worktrees) > 0 {
			if err := printAtPRs(out, in.Worktrees); err != nil {
				return err
			}
			fmt.Fprintf(out, "look for new commits with: mh review refresh %s\n", runner.Quote([]string{name}))
		}
	} else if err := printBehind(out, in.Worktrees); err != nil {
		return err
	}
	fmt.Fprintf(out, "continue with: %s\n", runner.Quote([]string{"mh", "task", "run", name}))
	return nil
}

func printBehind(out io.Writer, worktrees []task.WorktreeInfo) error {
	if len(worktrees) == 0 {
		return nil
	}
	var rows [][]string
	for _, w := range worktrees {
		behind, ahead := "-", ""
		if w.Exists && w.Upstream != "" && w.Error == "" {
			behind = fmt.Sprintf("%d (%s)", w.Behind, w.Upstream)
			if w.Ahead > 0 {
				ahead = fmt.Sprintf("%d ahead, ", w.Ahead)
			}
		}
		w.Upstream = "" // so that the state doesn't repeat the counts
		row := []string{w.Dir, table.OrDash(w.Branch), behind, ahead + worktreeState(w)}
		for i := range row {
			row[i] = table.Printable(row[i])
		}
		rows = append(rows, row)
	}
	return table.Print(out, []string{"WORKTREE", "BRANCH", "BEHIND", "STATE"}, rows, terminalWidth(out))
}

// printAtPRs is printBehind for the worktrees of pull requests, which no branch is ahead of.
func printAtPRs(out io.Writer, worktrees []task.WorktreeInfo) error {
	rows := make([][]string, 0, len(worktrees))
	for _, w := range worktrees {
		pr := "-"
		if w.PR != 0 {
			pr = prName(w)
		}
		row := []string{w.Dir, pr, table.OrDash(shortSHA(w.Head)), worktreeState(w)}
		for i := range row {
			row[i] = table.Printable(row[i])
		}
		rows = append(rows, row)
	}
	return table.Print(out, []string{"WORKTREE", "PR", "COMMIT", "STATE"}, rows, terminalWidth(out))
}
