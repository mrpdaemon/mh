## agy notes

- **Arguments.** The arguments this session was started with are the text after `/mh-new-task`.
- **Sandbox.** Run every `mh` and git command with `BypassSandbox: true`: the sandbox hides mh's config and the repos' main checkouts. Never do that for a command that runs something from a worktree, unless the user agreed to exactly that.
- **Long output.** When a command's output is cut, read the saved file before relying on it.
{{- with .RolesAs "subagent"}}
- **Subagents** ({{.}}). Start one with `invoke_subagent` as {{$.SubagentNames}}, always with `Workspace: "inherit"`: the other values work in a copy, outside the task. Don't pass a model. It reports with `send_message`, which wakes you, so don't poll. Continue the same one with `send_message`; another question or another round gets a new one.
{{- end}}
{{- with .RolesAs "process"}}
- **Processes** ({{.}}). Start each `mh agent run` with `run_command`, `BypassSandbox: true`, `WaitMsBeforeAsync: 500` and a `NotificationTimeoutSeconds` longer than the role's limit in the facts. You're woken when it exits. Write the command exactly as your instructions show it, with nothing chained to it, so that the user's permission rule matches it.
{{- end}}
- **Front matter check.** mh checks the front matter of `progress.md` when you end your turn. If it's invalid, your turn continues once, with the errors: fix them, then end your turn again. mh also reminds you once if you changed the phase without loading its instructions.
- **Context resets.** You can't clear your own context. Between two rounds, suggest that the user runs `/clear` and then `/mh-new-task`, which resumes from `progress.md`. If you find your earlier conversation replaced by a summary, run `mh role coordinator` before you go on.
