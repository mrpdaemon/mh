## Claude Code notes

- **Arguments.** The arguments this session was started with are under **Arguments** at the end of the `/mh:new-task` prompt.
{{- with .RolesAs "subagent"}}
- **Subagents** ({{.}}). Start one with the Agent tool as {{$.SubagentNames}}, without a `model`: their instructions and models are set in their definitions. If the tool doesn't know the type, ask the user to run `/reload-plugins`.{{if not (and $.Builder.IsProcess $.Explorer.IsProcess)}}
{{- $explore := $.Models.Explorer}}{{$other := $.Models.Builder}}
{{- if $.Builder.IsProcess}}{{$other = $explore}}{{else if $.Explorer.IsProcess}}{{$explore = $other}}{{end}} For a built-in agent type,
{{- if not (or $explore $other)}} leave `model` out too
{{- else if not $explore}} leave `model` out for exploration, and set it explicitly for anything else: `{{$other}}`
{{- else if not $other}} set `model` explicitly for exploration, which may otherwise use a smaller model: `{{$explore}}`. Leave it out for anything else
{{- else if or $.Builder.IsProcess $.Explorer.IsProcess}} always set `model` explicitly: `{{$other}}`
{{- else}} always set `model` explicitly: `{{$explore}}` for exploration, which may otherwise use a smaller model, and `{{$other}}` for anything else
{{- end}}.{{end}}
- **Parallel starts.** Start independent subagents in a single message, with one Agent call each.
{{- if not $.Builder.IsProcess}}
- **Fixes.** Continue a step's builder with SendMessage, passing the findings file's path. A new step, or later work on a finished one, gets a new Agent call.
{{- else if not $.Explorer.IsProcess}}
- **Follow-ups.** Continue an explorer with SendMessage. An unrelated question gets a new Agent call.
{{- end}}
{{- if not $.Reviewer.IsProcess}}
- **Re-reviews.** Continue the same reviewer with SendMessage, passing the paths of the new brief and of the same findings file. A review of another step, or the final review, gets a new Agent call.
{{- end}}
{{- end}}
{{- with .RolesAs "process"}}
- **Processes** ({{.}}). Run each `mh agent run` with the Bash tool's `run_in_background`, then keep working. You're notified when it exits, so don't poll; read its output then.
{{- end}}
- **Front matter check.** mh checks the front matter of `progress.md` each time you end your turn. If it's invalid, your turn continues once, with the errors: fix them in `progress.md`, then end your turn again. mh also reminds you once, at the end of a turn, if you changed the phase without loading its instructions.
- **Context resets.** You can't clear your own context. At a wave boundary, in the `implementing` phase, suggest the user runs `/clear` and then `/mh:new-task`, which resumes from `progress.md`. `/compact` is the alternative. After a compaction, mh tells you to load your instructions again.
