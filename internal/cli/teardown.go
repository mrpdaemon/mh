package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/runner/tmux"
	"github.com/mrpdaemon/mh/internal/task"
)

func newTaskArchiveCmd() *cobra.Command {
	return newTeardownCmd("archive", "Remove the task's worktrees and its own branches, and move its folder to .archived-tasks")
}

func newTaskDeleteCmd() *cobra.Command {
	return newTeardownCmd("delete", "Remove the task's worktrees and its own branches, and delete its folder")
}

func newTeardownCmd(verb, short string) *cobra.Command {
	var o task.TeardownOptions
	var absorbedBy string
	absorbed := ""
	if verb == "archive" {
		absorbed = `

For such a task, --absorbed-by only records which task it continues in. It doesn't make
that task's commits safe to lose here.`
	}
	cmd := &cobra.Command{
		Use:   verb + " <task>",
		Short: short,
		Long: short + `.

It first checks that nothing would be lost, such as uncommitted changes or commits that
are nowhere else. If something would, it changes nothing.

A task with worktrees of pull requests owns no branch, so none is deleted, not even one
that you checked out there. Such a worktree is safe to lose while it's at the commit
that mh moved it to, or at one that was reviewed.` + absorbed,
		Args:              taskArgs(1),
		ValidArgsFunction: completeArgs(completeTaskNames),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gates.Refused(cmd.CommandPath()); err != nil {
				return err
			}
			if cmd.Flags().Changed("absorbed-by") && absorbedBy == "" {
				return Usagef("--absorbed-by must not be empty")
			}
			return runTeardown(cmd, verb, args[0], absorbedBy, o)
		},
	}
	cmd.Flags().BoolVar(&o.Force, "force", false, "go ahead despite uncommitted changes, or commits that would be lost")
	cmd.Flags().BoolVar(&o.Stop, "stop", false, "end the task's running sessions first")
	if verb == "archive" {
		cmd.Flags().StringVar(&absorbedBy, "absorbed-by", "", "the active `task` this one continues in, whose commits are safe too")
		_ = cmd.RegisterFlagCompletionFunc("absorbed-by", completeTaskNames)
	}
	return cmd
}

func runTeardown(cmd *cobra.Command, verb, hint, absorbedBy string, o task.TeardownOptions) error {
	l, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	c := l.Config
	e, err := findNamedTask(cmd, c, hint)
	if err != nil {
		return err
	}
	if absorbedBy != "" {
		if o.AbsorbedBy, err = findNamedTask(cmd, c, absorbedBy); err != nil {
			return fmt.Errorf("--absorbed-by: %w (nothing was changed)", err)
		}
	}
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	fmt.Fprintf(out, "task %s: %s\n", e.FullName(), e.Dir)

	// Before the teardown: the runner state and the working directory go with the folder.
	window := findTaskWindow(cmd, c, e)
	cwd, _ := os.Getwd()
	inside := cwd != "" && task.Within(e.Dir, cwd)

	var pane paneUse
	if harness := coordinatorHarness(l, e); e.Managed() && config.MayHideSessions(harness) {
		o.PaneProgram = func() string {
			pane = possibleCoordinator(cmd, c, harness, e.FullName(), e.Dir)
			harness = "" // so that a second check, after --stop, doesn't repeat the note
			return pane.what
		}
	}

	o.PRs = findPRs(c)
	teardown := task.Delete
	if verb == "archive" {
		teardown = task.Archive
	}
	res, err := teardown(cmd.Context(), c, e, o)
	if res.StopResult != nil {
		printStop(cmd, e.FullName(), res.StopResult, res.StopErr, false)
	}
	if err != nil {
		return err
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(errOut, "mh: warning: %s\n", w)
	}
	for _, n := range res.Notes {
		fmt.Fprintf(out, "  %s\n", n)
	}
	if len(res.Problems) > 0 {
		head := "mh: problems:"
		switch {
		case o.Force && res.Refused:
			head = "mh: problems (skipped by --force):"
		case o.Force:
			head = "mh: problems (going ahead because of --force):"
		}
		fmt.Fprintln(errOut, head)
		for _, p := range res.Problems {
			fmt.Fprintf(errOut, "  %s\n", p)
		}
	}
	if res.Refused {
		printRefusal(errOut, verb, o, res, pane.why)
		return &ExitError{Code: ExitFailure}
	}
	for _, w := range res.Worktrees {
		var did []string
		if w.Removed {
			did = append(did, "removed worktree")
		}
		if len(w.Branches) > 0 {
			did = append(did, "deleted branch "+strings.Join(w.Branches, ", "))
		}
		if len(did) == 0 {
			did = append(did, "nothing to remove")
		}
		fmt.Fprintf(out, "  %s: %s\n", w.Dir, strings.Join(did, ", "))
	}
	if len(res.Errors) > 0 {
		for _, msg := range res.Errors {
			fmt.Fprintf(errOut, "mh: %s\n", msg)
		}
		return fmt.Errorf("%s failed; the task folder %s was kept", verb, e.Dir)
	}
	if res.ArchivedTo != "" {
		fmt.Fprintf(out, "archived to %s\n", res.ArchivedTo)
		if o.AbsorbedBy != nil {
			printAbsorbed(out, c, o.AbsorbedBy, res)
		}
	} else {
		fmt.Fprintf(out, "deleted %s\n", e.Dir)
	}
	if inside {
		where := "it no longer exists"
		if res.ArchivedTo != "" {
			where = "it moved to " + res.ArchivedTo
		}
		fmt.Fprintf(out, "note: your working directory was inside the task folder, and %s; cd elsewhere\n", where)
	}
	// Last, since the window may hold the shell running this mh.
	window.close(cmd)
	return nil
}

// taskWindow is the open window with a task's name, if there's one.
type taskWindow struct {
	name       string
	runner     runner.Runner
	handle     runner.Handle
	open, ours bool
}

func findTaskWindow(cmd *cobra.Command, c *config.Config, e *task.Entry) taskWindow {
	w := taskWindow{name: e.FullName(), runner: newRunner(cmd, c)}
	var err error
	if w.handle, w.open, err = w.runner.Find(cmd.Context(), w.name, e.Dir); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s runner: %v\n", w.runner.Name(), err)
	}
	w.ours = w.open && w.handle.Window == tmux.RecordedWindow(e.Dir)
	return w
}

// close closes the window if mh recorded it for the task. One that only shares the
// task's name may be anything, and stays.
func (w taskWindow) close(cmd *cobra.Command) {
	switch {
	case w.ours:
		if err := w.runner.Close(cmd.Context(), w.handle); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: closing the task's window: %v\n", err)
		}
	case w.open:
		fmt.Fprintf(cmd.OutOrStdout(), "note: left tmux window %s in session %s open, since mh didn't record it for this task\n", w.name, w.handle.Session)
	}
}

// findPRs looks up the merged pull requests of repos on GitHub, whatever their delivery.
func findPRs(c *config.Config) task.FindPRs {
	return func(q task.PRQuery) landing.PRs {
		if name, ok := repo.ByPath(c, q.Main); !ok || c.Repos[name].Kind != repo.KindGitHub {
			return nil
		}
		return github.Evidence(github.Run, github.Offer{Main: q.Main, Branches: q.Branches, Warn: q.Warn})
	}
}

// printAbsorbed prints which task absorbed the archived one, and how to add the
// issues that it lacks.
func printAbsorbed(w io.Writer, c *config.Config, by *task.Entry, res *task.TeardownResult) {
	if len(res.MissingIssues) == 0 {
		fmt.Fprintf(w, "absorbed by task %s\n", res.AbsorbedBy)
		return
	}
	add := []string{"mh", "task", "add-issue"}
	cd := ""
	if task.IsIssueID(c, res.AbsorbedBy) {
		// add-issue would take the task's name for an issue reference.
		cd = runner.Quote([]string{"cd", by.Dir}) + " && "
	} else {
		add = append(add, res.AbsorbedBy)
	}
	fmt.Fprintf(w, "absorbed by task %s, which doesn't have these issues yet: %s\n  %s%s\n",
		res.AbsorbedBy, strings.Join(res.MissingIssues, ", "), cd, runner.Quote(append(add, res.MissingIssues...)))
}

// printRefusal prints the live sessions, or the coordinator without a record, that
// stopped the teardown, and what to do. unseen says why mh takes that one to run.
func printRefusal(w io.Writer, verb string, o task.TeardownOptions, res *task.TeardownResult, unseen string) {
	state := "nothing was changed"
	stop := res.StopResult
	if stop != nil {
		state = "nothing was removed"
		if len(stop.Stopped) > 0 {
			state = "sessions were stopped, but " + state
		}
		if !stop.Done() {
			fmt.Fprintf(w, "mh: %s, since a session couldn't be stopped\n", state)
			return
		}
	}
	held := res.PaneProgram != ""
	if held {
		note := ""
		if o.Stop {
			note = ", and --stop can't end it"
		}
		fmt.Fprintf(w, "mh: %s%s\n", unseen, note)
	}
	hint := "is still running"
	switch {
	case stop != nil:
		hint = "started meanwhile"
	case !o.Stop:
		hint += "; use --stop to end it"
	}
	for _, r := range res.Sessions {
		fmt.Fprintf(w, "mh: session %s %s\n", r.Label(), hint)
	}
	live := len(res.Sessions) > 0
	var advice string
	switch problems := len(res.Problems) > 0 && !o.Force; {
	case live && problems:
		advice = fmt.Sprintf("fix the problems and re-run with --stop, or with --stop --force to %s anyway", verb)
	case live && o.Force && (o.Stop || held):
		advice = fmt.Sprintf("re-run with --stop --force to %s", verb)
	case live && o.Force:
		advice = fmt.Sprintf("--force doesn't end sessions, so re-run with --stop --force to %s", verb)
	case live:
		advice = fmt.Sprintf("re-run with --stop to %s", verb)
	case held && !problems:
		advice = "run this command again"
	default:
		advice = fmt.Sprintf("fix the problems, or re-run with --force to %s anyway", verb)
	}
	if held {
		advice = "end " + res.PaneProgram + ", then " + advice
	}
	fmt.Fprintf(w, "mh: %s; %s\n", state, advice)
}
