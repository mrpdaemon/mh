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
	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/prompt"
)

func newAgentCmd(version string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Run agents headless",
	}
	var brief, out string
	var resume bool
	run := &cobra.Command{
		Use:   "run <role> --brief <file> --out <file> [--resume]",
		Short: "Run a role through its headless harness and save its findings",
		Long: `Run a role through its headless harness, from the task folder, with the
role's prompt and the brief. Only the reviewer runs this way. The response from its last
"## Summary" line on is written to --out, which must be in the notes/ folder
of a task made with mh task new. Services that its model or harness needs are
started first, and the run waits while all places in one are taken. --resume
continues the session of the last run for the same --out.`,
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
			if role == prompt.RoleBuilder || role == prompt.RoleExplorer {
				return Usagef("%s", config.ProcessPending(role))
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
				Role: role, Brief: brief, Out: out, Resume: resume, Cwd: cwd, Version: version,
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
	run.Flags().StringVar(&out, "out", "", "the findings file to write, in the task's notes/ folder (required)")
	run.Flags().BoolVar(&resume, "resume", false, "continue the session of the last run for --out")
	cmd.AddCommand(run)
	return cmd
}
