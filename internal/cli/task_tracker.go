package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/task"
)

func newTaskTrackerCmd() *cobra.Command {
	var use string
	var unset, asJSON bool
	cmd := &cobra.Command{
		Use:   "tracker [<task>]",
		Short: "Show or choose a task's issue tracker",
		Long: "Show or choose a task's issue tracker.\n\n" +
			"Without --use and --unset, it prints the tracker and where it's from, and changes nothing. A task\n" +
			"has the tracker chosen for it with --use or mh task new --tracker, else the one that all of its\n" +
			"repos name (repos.<name>.tracker), else the config's [tracker].\n\n" +
			"--use takes the name of a tracker in the config, or default for [tracker]. --unset drops the\n" +
			"choice, so that the task follows its repos again. <task> defaults to the task containing the\n" +
			"current directory, else $MH_TASK.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(completeTaskNames),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("use") {
				if use == "" {
					return Usagef("--use needs a tracker's name")
				}
				if unset {
					return Usagef("--use and --unset can't be combined")
				}
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			c := l.Config
			if _, ok := c.TrackerNamed(use); !ok {
				return &UsageError{Err: c.UnknownTracker(use)}
			}
			e, err := findTask(cmd, c, firstArg(args))
			if err != nil {
				return err
			}
			if e.Err != nil {
				return e.Err
			}
			out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
			tracker, note := task.TrackerOf(c, e.File), ""
			if use != "" || unset {
				res, err := task.SetTracker(c, e, use)
				if err != nil {
					return err
				}
				for _, w := range res.Warnings {
					fmt.Fprintf(errOut, "mh: warning: %s\n", w)
				}
				tracker, note = res.Now, "nothing to change"
				if res.Changed {
					note = "a running coordinator sees the change the next time it loads its instructions (mh role coordinator)"
				}
			}
			if asJSON {
				if note != "" {
					fmt.Fprintf(errOut, "mh: note: %s\n", note)
				}
				return writeJSON(out, map[string]any{"task": e.FullName(), "tracker": tracker})
			}
			fmt.Fprintf(out, "task %s: tracker %s\n", e.FullName(), trackerText(e.FullName(), tracker))
			if note != "" {
				fmt.Fprintln(out, note)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&use, "use", "", "choose this tracker for the task, whatever its repos name")
	f.BoolVar(&unset, "unset", false, "drop the task's own choice")
	f.BoolVar(&asJSON, "json", false, "print JSON")
	_ = cmd.RegisterFlagCompletionFunc("use", completeTrackers)
	return cmd
}

func completeTrackers(cmd *cobra.Command, _ []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
	l, _ := loadConfig(cmd)
	if l == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return l.Config.TrackerNames(), cobra.ShellCompDirectiveNoFileComp
}

// trackerText says which tracker a task has and why, in one line.
func trackerText(taskName string, t task.TrackerChoice) string {
	s := fmt.Sprintf("%s (kind %s), ", t.Name, t.Tracker.Kind)
	switch {
	case t.From == task.TrackerFromTask:
		s += "chosen for this task"
	case t.From == task.TrackerFromRepos:
		s += "from its repos"
	case len(t.Mixed) > 0:
		s += fmt.Sprintf("since its repos' trackers differ (%s); mh task tracker %s --use <name> picks one", strings.Join(t.Mixed, ", "), taskName)
	default:
		s += "the config's [tracker]"
	}
	if t.Unknown != "" {
		s += fmt.Sprintf("; the one chosen for this task, %q, isn't in the config (mh task tracker %s --unset drops it)", t.Unknown, taskName)
	}
	return s
}
