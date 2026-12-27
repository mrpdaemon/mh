package cli

import (
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/prompt"
)

func newAgentCmd(version string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Run agents headless",
	}
	var brief, out, worktree string
	var step int
	var resume bool
	run := &cobra.Command{
		Use:   "run <role> --brief <file> --out <file> [--worktree <dir>] [--step <n>] [--resume]",
		Short: "Run a role through its headless harness and save its report or findings",
		Long: `Run a role through its headless harness, from the task folder, with the
role's prompt and the brief. The role is the reviewer, or a builder or explorer
that's configured to run as a separate process. The response is written to --out,
for a reviewer from its last "## Summary" line on. That file must be in the
notes/ folder of a task made with mh task new. Services that the role's model or
harness needs are started first, and the run waits while all places in one are
taken. --resume continues the session of the last run for the same --out.

A builder needs --worktree, one of the task's worktrees, and only one builder can
run in each at a time. It can't push to the task's repos.`,
		Args:      cobra.ExactArgs(1),
		ValidArgs: prompt.Roles,
		RunE: func(cmd *cobra.Command, args []string) error {
			role := args[0]
			if !slices.Contains(prompt.Roles, role) {
				return Usagef("unknown role %q; use one of %s", role, strings.Join(prompt.Roles, ", "))
			}
			if role == prompt.RoleCoordinator {
				return Usagef("the coordinator runs interactively, not through mh agent run")
			}
			if role == prompt.RoleTaskSummary || role == prompt.RoleFindTaskRepos {
				return Usagef("%s runs in the session that asks for it, not through mh agent run", role)
			}
			if brief == "" {
				return Usagef("--brief is required")
			}
			if out == "" {
				return Usagef("--out is required")
			}
			switch flags := cmd.Flags(); {
			case role != prompt.RoleBuilder && (flags.Changed("worktree") || flags.Changed("step")):
				return Usagef("--worktree and --step are only for a builder")
			case role == prompt.RoleBuilder && worktree == "":
				return Usagef("--worktree is required for a builder")
			case flags.Changed("step") && step < 1:
				return Usagef("--step must be 1 or more")
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			// The harness runs in its own process group, so a terminal's
			// signals reach only mh, which passes them on.
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
			defer stop()
			o, err := agentrun.Run(ctx, l, agentrun.Request{
				Role: role, Brief: brief, Out: out, Worktree: worktree, Step: step, Resume: resume, Cwd: cwd, Version: version,
				Progress: func(line string) { fmt.Fprintln(cmd.ErrOrStderr(), "mh: "+line) },
				Debug:    cmd.ErrOrStderr(),
			})
			if err != nil {
				return err
			}
			if o.Failure != "" {
				agentrun.PrintFailure(cmd.ErrOrStderr(), o)
				return &ExitError{Code: ExitFailure}
			}
			agentrun.PrintSuccess(cmd.OutOrStdout(), o)
			return nil
		},
	}
	run.Flags().StringVar(&brief, "brief", "", "the brief to send (required)")
	run.Flags().StringVar(&out, "out", "", "the report or findings file to write, in the task's notes/ folder (required)")
	run.Flags().StringVar(&worktree, "worktree", "", "the task's worktree that a builder works in (required for a builder)")
	run.Flags().IntVar(&step, "step", 0, "the design step that a builder works on")
	run.Flags().BoolVar(&resume, "resume", false, "continue the session of the last run for --out")
	cmd.AddCommand(run)
	return cmd
}
