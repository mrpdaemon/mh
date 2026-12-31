package cli

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/harness/claudecode"
	"github.com/mrpdaemon/mh/internal/launch"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/prompt"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

func newRoleCmd(version string) *cobra.Command {
	var taskHint, phase string
	var step int
	var sections bool
	cmd := &cobra.Command{
		Use:   "role <role>",
		Short: "Print the prompt for a role: " + strings.Join(prompt.Roles, ", "),
		Long: `Print the prompt for a role: ` + strings.Join(prompt.Roles, ", ") + `.

The prompts of the builder, explorer and reviewer are for how the role runs, as
a subagent or a separate process, in the task or, without one, in your config.
--set roles.<role>.run_as=process or =subagent prints the other version, if the
role can run that way.`,
		Args:      cobra.ExactArgs(1),
		ValidArgs: prompt.Roles,
		RunE: func(cmd *cobra.Command, args []string) error {
			role := args[0]
			if !slices.Contains(prompt.Roles, role) {
				return Usagef("unknown role %q; use one of %s", role, strings.Join(prompt.Roles, ", "))
			}
			explicit := cmd.Flags().Changed("task")
			if explicit {
				if role == prompt.RoleFindTaskRepos {
					return Usagef("--task does not apply to the %s role", prompt.RoleFindTaskRepos)
				}
				if taskHint == "" {
					return Usagef("--task needs a task name or issue reference")
				}
			}
			if cmd.Flags().Changed("step") {
				if role != prompt.RoleBuilder && role != prompt.RoleExplorer {
					return Usagef("--step only applies to the builder and explorer roles")
				}
				if step < 1 {
					return Usagef("--step must be 1 or more")
				}
			}
			if cmd.Flags().Changed("phase") {
				if role != prompt.RoleCoordinator {
					return Usagef("--phase only applies to the coordinator role")
				}
			}
			if sections && (cmd.Flags().Changed("step") || cmd.Flags().Changed("phase")) {
				return Usagef("--sections lists the whole prompt; it can't be combined with --step or --phase")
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
				Role: role, Version: version, Step: step, Phase: phase,
				Task: taskHint, EnvTask: os.Getenv("MH_TASK"), Cwd: cwd,
			})
			if err != nil {
				return err
			}
			for _, w := range warnings {
				fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
			}
			if cmd.Flags().Changed("phase") {
				if phases := phaseValues(d.TaskType()); !slices.Contains(phases, phase) {
					return Usagef("unknown phase %q; use one of %s", phase, strings.Join(phases, ", "))
				}
			}
			if sections {
				return prompt.WriteSections(cmd.OutOrStdout(), d)
			}
			if role == prompt.RoleCoordinator && d.Task != nil {
				if err := task.CheckFrozen(d.Task.Dir, d.Task.FullName); err != nil {
					return err
				}
			}
			var self *session.Record
			if role == prompt.RoleCoordinator && d.Task != nil {
				var holder *session.Record
				self, holder, err = claimRole(d.Task)
				if err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: claiming the coordinator role: %v\n", err)
				}
				if holder != nil {
					_, err := fmt.Fprintln(cmd.OutOrStdout(), session.RoleNotice(d.Task.FullName, holder, newTaskCommand(self)))
					return err
				}
			}
			d.Recorded = self != nil
			if err := prompt.Render(cmd.OutOrStdout(), d); err != nil {
				return err
			}
			if self != nil && self.Role == session.RoleCoordinator {
				loaded := &prompt.Loaded{Phase: d.Phase, Session: self.ID, At: time.Now()}
				if err := prompt.SaveLoaded(d.Task.Dir, loaded); err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: recording the loaded phase: %v\n", err)
				}
				if !cmd.Flags().Changed("phase") {
					if self.RolesChanged || self.Reload {
						if err := clearReminders(d.Task.Dir, self.ID); err != nil {
							fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: recording that the instructions are loaded: %v\n", err)
						}
					}
					return updateTaskFiles(cmd, l, d, warnings)
				}
				return checkTaskFiles(cmd, l, d)
			}
			// No record can say that this is the coordinator, or one of its subagents, so
			// this goes by the environment.
			if self == nil && role == prompt.RoleCoordinator && d.Task != nil && config.MayHideSessions(d.Harness) && inCoordinatorEnv(d.Task.Dir) {
				if cmd.Flags().Changed("phase") {
					return checkTaskFiles(cmd, l, d)
				}
				return updateTaskFiles(cmd, l, d, warnings)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&taskHint, "task", "", "task name or issue reference (default: $MH_TASK, else the task containing the current directory)")
	cmd.Flags().IntVar(&step, "step", 0, "design step number, for builder and explorer briefs")
	cmd.Flags().StringVar(&phase, "phase", "", "for the coordinator: print only this phase's instructions, or everything with \"all\" (default: the core instructions plus the current phase's)")
	cmd.Flags().BoolVar(&sections, "sections", false, "list the prompt's sections with their phases and source instead, for writing customizations")
	_ = cmd.RegisterFlagCompletionFunc("task", completeTaskNames)
	_ = cmd.RegisterFlagCompletionFunc("phase", cobra.FixedCompletions(phaseValues(tasktype.All()...), cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

// clearReminders keeps the hooks from telling a session to load its instructions
// again, after a change of roles or a compaction, now that it has.
func clearReminders(taskDir, id string) error {
	return session.Update(taskDir, id, func(r *session.Record, exists bool) (bool, error) {
		r.RolesChanged, r.Reload = false, false
		return exists, nil
	})
}

// updateTaskFiles writes the harness's files in the task folder, so that /clear
// and new-task pick up a new mh or config, and tells the coordinator if it has
// to act on that. A failure is only a warning, since the prompt has been printed.
// warned are the warnings already shown.
func updateTaskFiles(cmd *cobra.Command, l *config.Loaded, d *prompt.Data, warned []string) error {
	files, err := launch.WriteTaskFiles(cmd.Context(), l, harness.Launch{Task: d.Task.FullName, TaskDir: d.Task.Dir, Version: d.Version})
	for _, w := range files.Warnings {
		if !slices.Contains(warned, w) {
			fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %s\n", w)
		}
	}
	for _, n := range files.Notes {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: note: %s\n", n)
	}
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: %v\n", err)
	}
	if files.DefinitionsChanged && d.Harness == config.HarnessClaudeCode {
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "\n%s\n", claudecode.DefinitionsChangedNote)
		return err
	}
	return nil
}

// checkTaskFiles tells the coordinator if updateTaskFiles has something to write.
// A failure is only a warning, since the prompt has been printed.
func checkTaskFiles(cmd *cobra.Command, l *config.Loaded, d *prompt.Data) error {
	stale, _, err := launch.CheckTaskFiles(cmd.Context(), l, harness.Launch{Task: d.Task.FullName, TaskDir: d.Task.Dir, Version: d.Version, Refresh: true})
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "mh: warning: checking the generated files: %v\n", err)
	}
	if len(stale) > 0 {
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "\n%s\n", launch.StaleFilesNote)
		return err
	}
	return nil
}

// phaseValues are the values of --phase in tasks of the given types.
func phaseValues(types ...*tasktype.Type) []string {
	var out []string
	for _, t := range types {
		for _, p := range t.Phases {
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return append(out, prompt.PhaseAll)
}

// newTaskCommand is that of the session's harness, or Claude Code's if unknown.
func newTaskCommand(self *session.Record) string {
	if self != nil {
		if h, err := launch.Harness(self.Harness); err == nil {
			return h.NewTaskCommand()
		}
	}
	return claudecode.NewTaskCommand
}

// claimRole claims the task for the session mh runs in, and returns that
// session's record, plus the live coordinator if there's another one. Outside a
// recorded session, such as in your own shell or in agy's sandbox, it does nothing.
func claimRole(t *prompt.Task) (self, holder *session.Record, err error) {
	p, err := procx.Harness(os.Getpid())
	if err != nil {
		return nil, nil, nil //nolint:nilerr // without a harness process, there's no session to find
	}
	recs, err := session.All(t.Dir)
	if err != nil {
		return nil, nil, err
	}
	rec := session.ByProcess(recs, p)
	if rec == nil {
		return nil, nil, nil
	}
	// Otherwise an earlier session of this process, whose end mh missed, could hold the role.
	staleErr := session.EndStale(t.Dir, t.FullName, rec.ID, p)
	holder, err = session.Claim(t.Dir, t.FullName, rec.ID)
	// Loaded again, since a claim can fail with the role taken.
	self, loadErr := session.Load(t.Dir, rec.ID)
	var liftErr error
	if self != nil && self.Role == session.RoleCoordinator && rec.Role != session.RoleCoordinator {
		_, liftErr = task.LiftWindDown(t.Dir, t.FullName, events.LiftedBySession)
	}
	return self, holder, errors.Join(staleErr, err, loadErr, liftErr)
}
