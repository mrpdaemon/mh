## agy notes

- **Arguments.** The arguments this session was started with are the text after `/mh-new-task`.
- **Sandbox.** Run every `mh` and git command with `BypassSandbox: true`: the sandbox hides mh's config and the repos' main checkouts. Leave builds and tests in the sandbox, unless they need the network or a container; those need `BypassSandbox: true` too.
- **Long output.** When a command's output is cut, read the saved file before relying on it.
{{- with .RolesAs "subagent"}}
- **Subagents** ({{.}}). Start one with `invoke_subagent` as {{$.SubagentNames}}, always with `Workspace: "inherit"`. Never use `branch` or `share`: they work in a copy, outside the task's worktrees. Their instructions and models are set in their definitions, so don't pass another model.
- **Parallel starts.** Start independent subagents in the same turn, with one `invoke_subagent` call each.
- **Hand-backs.** A subagent reports with `send_message`, which wakes you. Don't poll.
{{- if not $.Builder.IsProcess}}
- **Fixes.** Continue a step's builder with `send_message`, passing the findings file's path. A new step, or later work on a finished one, gets a new subagent.
{{- else if not $.Explorer.IsProcess}}
- **Follow-ups.** Continue an explorer with `send_message`. An unrelated question gets a new subagent.
{{- end}}
{{- if not $.Reviewer.IsProcess}}
- **Re-reviews.** Continue the same reviewer with `send_message`, passing the paths of the new brief and of the same findings file. A review of another step, or the final review, gets a new subagent.
{{- end}}
{{- end}}
{{- with .RolesAs "process"}}
- **Processes** ({{.}}). Start each `mh agent run` with `run_command`, `BypassSandbox: true`, `WaitMsBeforeAsync: 500` and a `NotificationTimeoutSeconds` longer than the role's limit in the facts. Then do other work or end your turn; you're woken when it exits. Write the command exactly as your instructions show it, with paths relative to the task folder and nothing chained to it, so that the user's permission rule matches it.
{{- end}}
- **Front matter check.** mh checks the front matter of `progress.md` each time you end your turn. If it's invalid, your turn continues once, with the errors: fix them in `progress.md`, then end your turn again. mh also reminds you once, at the end of a turn, if you changed the phase without loading its instructions.
- **Context resets.** You can't clear your own context. At a wave boundary, in the `implementing` phase, suggest the user runs `/clear` and then `/mh-new-task`, which resumes from `progress.md`. `/compact` is the alternative, but it keeps only a summary of these instructions; mh then tells you to load them again. If you find your earlier conversation replaced by a summary and mh hasn't told you, run `mh role coordinator` before you go on.
