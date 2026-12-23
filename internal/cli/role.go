package cli

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/prompt"
	"github.com/mrpdaemon/mh/internal/session"
)

func newRoleCmd(version string) *cobra.Command {
	var taskHint string
	var step int
	cmd := &cobra.Command{
		Use:       "role <role>",
		Short:     "Print the prompt for a role: " + strings.Join(prompt.Roles, ", "),
		Args:      cobra.ExactArgs(1),
		ValidArgs: prompt.Roles,
		RunE: func(cmd *cobra.Command, args []string) error {
			role := args[0]
			if !slices.Contains(prompt.Roles, role) {
				return Usagef("unknown role %q; use one of %s", role, strings.Join(prompt.Roles, ", "))
			}
			explicit := cmd.Flags().Changed("task")
			if explicit && taskHint == "" {
				return Usagef("--task needs a task name or issue ID")
			}
			if cmd.Flags().Changed("step") {
				if role != prompt.RoleBuilder && role != prompt.RoleExplorer {
					return Usagef("--step only applies to the builder and explorer roles")
				}
				if step < 1 {
					return Usagef("--step must be 1 or more")
				}
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			d, warnings, err := prompt.Build(cmd.Context(), l, prompt.Request{
				Role: role, Version: version, Step: step,
				Task: taskHint, EnvTask: os.Getenv("MH_TASK"), Cwd: cwd,
			})
			if err != nil {
				return err
			}
			for _, w := range warnings {
				fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
			}
			if role == prompt.RoleCoordinator && d.Task != nil {
				holder, err := claimRole(d.Task)
				if err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: claiming the coordinator role: %v\n", err)
				}
				if holder != nil {
					_, err := fmt.Fprintln(cmd.OutOrStdout(), session.RoleNotice(d.Task.FullName, holder))
					return err
				}
			}
			return prompt.Render(cmd.OutOrStdout(), d)
		},
	}
	cmd.Flags().StringVar(&taskHint, "task", "", "task name or issue ID (default: $MH_TASK, else the task containing the current directory)")
	cmd.Flags().IntVar(&step, "step", 0, "design step number, for builder and explorer briefs")
	_ = cmd.RegisterFlagCompletionFunc("task", completeTaskNames)
	return cmd
}

// claimRole claims the task for the session mh runs in, and returns the live
// coordinator if there's another one. Outside a recorded session, such as in
// your own shell or in agy, it does nothing.
func claimRole(t *prompt.Task) (holder *session.Record, err error) {
	p, err := procx.Harness(os.Getpid())
	if err != nil {
		return nil, nil //nolint:nilerr // without a harness process, there's no session to find
	}
	recs, err := session.All(t.Dir)
	if err != nil {
		return nil, err
	}
	rec := session.ByProcess(recs, p)
	if rec == nil {
		return nil, nil
	}
	// Otherwise an earlier session of this process, whose end mh missed, could hold the role.
	staleErr := session.EndStale(t.Dir, t.FullName, rec.ID, p)
	holder, err = session.Claim(t.Dir, t.FullName, rec.ID)
	return holder, errors.Join(staleErr, err)
}
