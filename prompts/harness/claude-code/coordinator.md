## Claude Code notes

- **Arguments.** The arguments this session was started with are under **Arguments** at the end of the `/mh:new-task` prompt.
- **Subagents.** Start builders and explorers with the Agent tool, and always set `model` explicitly: `{{.Models.Builder}}` for builders and `{{.Models.Explorer}}` for explorers. That includes built-in exploration agent types, which otherwise use a smaller model. Never give the Agent tool a non-Claude model; reviews go through `{{.Reviewer.Command}}` only.
- **Brief openings.**
  - Start every builder brief with: "First run `mh role builder --task {{with .Task}}{{.FullName}}{{else}}<task>{{end}} --step N` and follow it." For work that isn't a design step (final-review fixes, PR feedback, CI failures), leave out `--step` and name the notes file in the brief, e.g. `notes/final-review-fixes-impl.md`.
  - Start every explorer brief with: "First run `mh role explorer --task {{with .Task}}{{.FullName}}{{else}}<task>{{end}}` and follow it."
- **Parallel starts.** Start independent subagents in a single message, with one Agent call each.
- **Reviews.** Run `{{.Reviewer.Command}}` with the Bash tool's `run_in_background`, then keep working. You're notified when it exits, so don't poll; read its output then.
- **Fixes.** Continue a step's builder with SendMessage, passing the findings file's path. A new step, or later work on a finished one, gets a new Agent call.
- **Front matter check.** mh checks the front matter of `progress.md` each time you end your turn. If it's invalid, your turn continues once, with the errors: fix them in `progress.md`, then end your turn again. mh also reminds you once, at the end of a turn, if you changed the phase without loading its instructions.
- **Context resets.** You can't clear your own context. At a wave boundary, in the `implementing` phase, suggest the user runs `/clear` and then `/mh:new-task`, which resumes from `progress.md`. `/compact` is the alternative. After a compaction, mh tells you to load your instructions again.
