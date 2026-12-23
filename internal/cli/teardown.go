package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/runner/tmux"
	"github.com/mrpdaemon/mh/internal/task"
)

func newTaskArchiveCmd() *cobra.Command {
	return newTeardownCmd("archive", "Remove the task's worktrees and branches, and move its folder to .archived-tasks")
}

func newTaskDeleteCmd() *cobra.Command {
	return newTeardownCmd("delete", "Remove the task's worktrees and branches, and delete its folder")
}

func newTeardownCmd(verb, short string) *cobra.Command {
	var o task.TeardownOptions
	cmd := &cobra.Command{
		Use:               verb + " <task>",
		Short:             short,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeArgs(completeTaskNames),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTeardown(cmd, verb, args[0], o)
		},
	}
	cmd.Flags().BoolVar(&o.Force, "force", false, "go ahead despite uncommitted changes or unmerged branches")
	cmd.Flags().BoolVar(&o.Stop, "stop", false, "end the task's running sessions first")
	return cmd
}

func runTeardown(cmd *cobra.Command, verb, hint string, o task.TeardownOptions) error {
	l, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	c := l.Config
	e, err := findTask(cmd, c, hint)
	if err != nil {
		return err
	}
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	fmt.Fprintf(out, "task %s: %s\n", e.FullName(), e.Dir)

	// Before the teardown: the runner state and the working directory go with the folder.
	r := newRunner(cmd, c)
	h, open, err := r.Find(cmd.Context(), e.FullName(), e.Dir)
	if err != nil {
		fmt.Fprintf(errOut, "mh: warning: %s runner: %v\n", r.Name(), err)
	}
	// A window that only shares the task's name may be anything; leave it.
	ours := open && h.Window == tmux.RecordedWindow(e.Dir)
	cwd, _ := os.Getwd()
	inside := cwd != "" && task.Within(e.Dir, cwd)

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
		printRefusal(errOut, verb, o, res)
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
	switch {
	case ours:
		if err := r.Close(cmd.Context(), h); err != nil {
			fmt.Fprintf(errOut, "mh: warning: closing the task's window: %v\n", err)
		}
	case open:
		fmt.Fprintf(out, "note: left tmux window %s in session %s open, since mh didn't record it for this task\n", e.FullName(), h.Session)
	}
	return nil
}

// printRefusal prints the live sessions that stopped the teardown, and what to do.
func printRefusal(w io.Writer, verb string, o task.TeardownOptions, res *task.TeardownResult) {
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
	case live && o.Force && o.Stop:
		advice = fmt.Sprintf("re-run with --stop --force to %s", verb)
	case live && o.Force:
		advice = fmt.Sprintf("--force doesn't end sessions, so re-run with --stop --force to %s", verb)
	case live:
		advice = fmt.Sprintf("re-run with --stop to %s", verb)
	default:
		advice = fmt.Sprintf("fix the problems, or re-run with --force to %s anyway", verb)
	}
	fmt.Fprintf(w, "mh: %s; %s\n", state, advice)
}
