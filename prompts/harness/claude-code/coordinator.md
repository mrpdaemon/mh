## Claude Code notes

- **Arguments.** The arguments this session was started with are under **Arguments** at the end of the `/mh:new-task` prompt.
- **Subagents.** Start builders with the Agent tool as `mh-builder` and explorers as `mh-explorer`, without a `model`: their instructions and models are set in their definitions. If the tool doesn't know these types, ask the user to run `/reload-plugins`. For a built-in agent type, always set `model` explicitly: `{{.Models.Explorer}}` for exploration, which may otherwise use a smaller model, and `{{.Models.Builder}}` for anything else. Never give the Agent tool a non-Claude model; reviews go through `{{.Reviewer.Command}}` only.
- **Brief openings.** The definitions already hold the role's instructions, the task and its folder.
  - Open a builder brief with the step, the worktree and the notes file: "Step N of `design.md`, in worktree `<dir>/`. Hand-off notes: `notes/step-N-impl.md`." For work that isn't a design step (final-review fixes, PR feedback, CI failures), say what it is instead, and name its own notes file, e.g. `notes/final-review-fixes-impl.md`.
  - Open an explorer brief with the question and the worktrees or main checkouts to look in, plus a notes file if you want the full report in one.
- **Parallel starts.** Start independent subagents in a single message, with one Agent call each.
- **Reviews.** Run `{{.Reviewer.Command}}` with the Bash tool's `run_in_background`, then keep working. You're notified when it exits, so don't poll; read its output then.
- **Fixes.** Continue a step's builder with SendMessage, passing the findings file's path. A new step, or later work on a finished one, gets a new Agent call.
- **Front matter check.** mh checks the front matter of `progress.md` each time you end your turn. If it's invalid, your turn continues once, with the errors: fix them in `progress.md`, then end your turn again. mh also reminds you once, at the end of a turn, if you changed the phase without loading its instructions.
- **Context resets.** You can't clear your own context. At a wave boundary, in the `implementing` phase, suggest the user runs `/clear` and then `/mh:new-task`, which resumes from `progress.md`. `/compact` is the alternative. After a compaction, mh tells you to load your instructions again.
