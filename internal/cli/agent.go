package cli

import (
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/prompt"
)

// How often mh agent run says that it's still running: fx calls a command quiet
// after 2 minutes. Tests shorten it.
var heartbeat = time.Minute

// heartbeatFor returns 0, for never, if the lines would go to a terminal.
func heartbeatFor(cmd *cobra.Command) time.Duration {
	if isTerminal(cmd.ErrOrStderr()) {
		return 0
	}
	return heartbeat
}

func newAgentCmd(version string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Run agents headless, and record reviews by subagents",
	}
	var brief, out, worktree string
	var step int
	var resume bool
	run := &cobra.Command{
		Use:   "run <role> --brief <file> --out <file> [--worktree <dir>] [--step <n>] [--resume]",
		Short: "Run a role through its headless harness and save its report or findings",
		Long: `Run a role through its headless harness, from the task folder, with the
role's prompt and the brief. The role is a builder, explorer or reviewer that
runs as a separate process, not as the coordinator's subagent. The response is
written to --out, for a reviewer from its last "## Summary" line on. That file
must be in the notes/ folder of a task made with mh task new. Services that the
role's model or harness needs are started first, and the run waits while all
places in one are taken. --resume continues the session of the last run for the
same --out.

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
			// A run outlives the harness that started it, whose closed pipes would end mh at its next
			// line. Not signal.Ignore, which the run's harness and its commands would inherit.
			pipe := make(chan os.Signal, 1)
			signal.Notify(pipe, syscall.SIGPIPE)
			defer signal.Stop(pipe)
			o, err := agentrun.Run(ctx, l, agentrun.Request{
				Role: role, Brief: brief, Out: out, Worktree: worktree, Step: step, Resume: resume, Cwd: cwd, Version: version,
				Progress:  func(line string) { fmt.Fprintln(cmd.ErrOrStderr(), "mh: "+line) },
				Heartbeat: heartbeatFor(cmd),
				Debug:     cmd.ErrOrStderr(),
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
	cmd.AddCommand(run, newAgentBeginCmd(), newAgentFinishCmd())
	return cmd
}

func newAgentBeginCmd() *cobra.Command {
	var brief, out string
	cmd := &cobra.Command{
		Use:   "begin reviewer --brief <file> --out <file>",
		Short: "Record that a subagent starts a review, and print its brief",
		Long: `Record that a subagent of the coordinator starts a review, with each worktree's
HEAD and status, and print the brief. The reviewer runs this itself, and hands in
its findings with the mh agent finish command that this prints. It's refused for
a reviewer that runs as a separate process, which mh agent run starts. --out must
be in the notes/ folder of a task made with mh task new. Beginning again for the
same --out replaces the review that was begun before, which can't be finished any
more.`,
		Args:      cobra.ExactArgs(1),
		ValidArgs: []string{prompt.RoleReviewer},
		RunE: func(cmd *cobra.Command, args []string) error {
			switch {
			case args[0] != prompt.RoleReviewer:
				return Usagef("mh agent begin is only for the %s, not %q", prompt.RoleReviewer, args[0])
			case brief == "":
				return Usagef("--brief is required")
			case out == "":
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
			b, err := agentrun.Begin(cmd.Context(), l, agentrun.Request{Role: args[0], Brief: brief, Out: out, Cwd: cwd})
			if err != nil {
				return err
			}
			for _, w := range b.Warnings {
				fmt.Fprintln(cmd.ErrOrStderr(), "mh: warning: "+w)
			}
			agentrun.PrintBegun(cmd.OutOrStdout(), b)
			return nil
		},
	}
	cmd.Flags().StringVar(&brief, "brief", "", "the brief of the review (required)")
	cmd.Flags().StringVar(&out, "out", "", "the findings file that mh agent finish will write, in the task's notes/ folder (required)")
	return cmd
}

func newAgentFinishCmd() *cobra.Command {
	var out, review string
	cmd := &cobra.Command{
		Use:   "finish --out <file> --review <id>",
		Short: "Save the findings of a review by a subagent, from stdin",
		Long: `Finish the review that mh agent begin recorded for --out: save the findings on
stdin to --out, from their last "## Summary" line on, record the review, and
print the summary. --review is the ID that begin printed, and is refused if
another review has begun for --out since. Findings without a summary are refused
too, and the review stays open, so they can be sent again.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			switch {
			case out == "":
				return Usagef("--out is required")
			case review == "":
				return Usagef("--review is required; mh agent begin printed the command to use")
			}
			l, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			findings := cmd.InOrStdin()
			if isTerminal(findings) {
				findings = strings.NewReader("") // nobody types them, so don't wait for that
			}
			o, err := agentrun.Finish(cmd.Context(), l, agentrun.Request{Out: out, Review: review, Cwd: cwd}, findings)
			if err != nil {
				return err
			}
			agentrun.PrintSuccess(cmd.OutOrStdout(), o)
			return nil
		},
	}
	cmd.Flags().StringVar(&out, "out", "", "the findings file that was given to mh agent begin (required)")
	cmd.Flags().StringVar(&review, "review", "", "the review's ID, which mh agent begin printed (required)")
	return cmd
}
