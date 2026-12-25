## agy notes

- **Arguments.** The arguments this session was started with are the text after `/mh-new-task`.
- **Sandbox.** Run every `mh` and git command with `BypassSandbox: true`: the sandbox hides mh's config and the repos' main checkouts. Leave builds and tests in the sandbox, unless they need the network or a container; those need `BypassSandbox: true` too.
- **Long output.** When a command's output is cut, read the saved file before relying on it.
- **Subagents.** Start builders with `invoke_subagent` as `mh-builder` and explorers as `mh-explorer`, always with `Workspace: "inherit"`. Never use `branch` or `share`: they work in a copy, outside the task's worktrees. Their instructions and models are set in their definitions, so don't pass another model. Reviews go through `{{.Reviewer.Command}}` only.
- **Brief openings.** The definitions already hold the role's instructions, the task and its folder.
  - Open a builder brief with the step, the worktree and the notes file: "Step N of `design.md`, in worktree `<dir>/`. Hand-off notes: `notes/step-N-impl.md`." For work that isn't a design step (final-review fixes, PR feedback, CI failures), say what it is instead, and name its own notes file, e.g. `notes/final-review-fixes-impl.md`.
  - Open an explorer brief with the question and the worktrees or main checkouts to look in, plus a notes file if you want the full report in one.
- **Parallel starts.** Start independent subagents in the same turn, with one `invoke_subagent` call each.
- **Hand-backs.** A subagent reports with `send_message`, which wakes you. Don't poll.
- **Reviews.** Start `{{.Reviewer.Command}}` with `run_command`, `BypassSandbox: true`, `WaitMsBeforeAsync: 500` and a `NotificationTimeoutSeconds` longer than the review limit of `{{.Reviewer.Timeout}}`. Then do other work or end your turn; you're woken when it exits. Write the command exactly as the `implementing` and `delivering` instructions show it, with paths relative to the task folder and nothing chained to it, so that the user's permission rule matches it.
- **Fixes.** Continue a step's builder with `send_message`, passing the findings file's path. A new step, or later work on a finished one, gets a new subagent.
- **Front matter check.** mh checks the front matter of `progress.md` each time you end your turn. If it's invalid, your turn continues once, with the errors: fix them in `progress.md`, then end your turn again. mh also reminds you once, at the end of a turn, if you changed the phase without loading its instructions.
- **Context resets.** You can't clear your own context. At a wave boundary, in the `implementing` phase, suggest the user runs `/clear` and then `/mh-new-task`, which resumes from `progress.md`. `/compact` is the alternative, but it keeps only a summary of these instructions; mh then tells you to load them again. If you find your earlier conversation replaced by a summary and mh hasn't told you, run `mh role coordinator` before you go on.
