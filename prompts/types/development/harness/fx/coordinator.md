## fx notes

- **Arguments.** The arguments this session was started with are the text after `$mh-new-task`.
- **Long output.** A shell result holds about 16 KB. When you see `bytes omitted`, read the rest with `read_tool_result` before you rely on it. That includes `mh role coordinator --phase <phase>`.
{{- with .RolesAs "subagent"}}
- **Subagents** ({{.}}, as the facts say). Before you start one, check in the facts how its role runs: only a subagent is started as described here{{if $.RolesAs "process"}}, and a separate process is always started with `mh agent run` through `mh-runner`, as under "Processes" below{{end}}. Start one with the `subagent` tool: `action` `message`, a new `agent` name such as {{if not $.Builder.IsProcess}}`step-1`{{else if not $.Explorer.IsProcess}}`explore-parser`{{else}}`step-1-review`{{end}}, `profile` {{$.SubagentNames}}, and {{if and $.Builder.IsProcess $.Explorer.IsProcess}}the message that your instructions give{{else}}the brief{{if not $.Reviewer.IsProcess}}, or for a reviewer the message that your instructions give,{{end}}{{end}} as `message`. Always pass `profile` for a new agent: its name alone doesn't pick one. Never pass `model`, `effort` or `instructions`.
- **Paths in briefs.** A subagent starts in the task folder, not in the worktree. Give {{if and $.Builder.IsProcess $.Explorer.IsProcess}}the worktree as an absolute path{{else}}the worktree and the notes file as absolute paths{{end}}.
- **Parallel starts.** Start independent subagents in the same turn, with one `subagent` call each.
- **Hand-backs.** A subagent's report starts your next turn. So end your turn after starting one; don't poll, and don't use `wait`. If the user asks how one is doing, or one has been quiet for much longer than its task could take, look once with `action` `status` and tell the user what you saw.
{{- if not $.Builder.IsProcess}}
- **Fixes.** A step's builder gets another `message` to the same `agent`, with only `agent` and `message`, passing the findings file's absolute path. A new step, or later work on a finished one, gets a new builder.
{{- else if not $.Explorer.IsProcess}}
- **Follow-ups.** Continue an explorer with another `message` to the same `agent`, with only `agent` and `message`. An unrelated question gets a new agent.
{{- end}}
{{- if not $.Reviewer.IsProcess}}
- **Re-reviews.** A reviewer gets another `message` to the same `agent`, with only `agent` and `message`, giving the paths of the new brief and of the same findings file. So don't close it before its last round. A review of another step, or the final review, gets a new agent.
{{- end}}
{{- end}}
{{- with .RolesAs "process"}}
- **Processes** ({{.}}, as the facts say). A background command doesn't wake you when it ends. So never run `mh agent run` yourself: start a new subagent with the profile `mh-runner` for each run, named after it, such as {{if $.Builder.IsProcess}}`run-step-1-builder`{{else if $.Reviewer.IsProcess}}`run-step-1-review`{{else}}`run-explore-parser`{{end}}. Its message is the full command, exactly as your instructions show it, and nothing else. It only carries the command and gives you back the exit code and output, so it doesn't replace the process. Several can run at once.
{{- if not ($.RolesAs "subagent")}}
- **Runners.** Start one with the `subagent` tool: `action` `message`, a new `agent` name, `profile` `mh-runner`, and the command as `message`. Always pass `profile`: the name alone doesn't pick one. Never pass `model`, `effort` or `instructions`. A runner's report starts your next turn. So end your turn after starting one; don't poll, and don't use `wait`.
{{- end}}
{{- if $.Builder.IsProcess}}
- **Fixes.** A step's builder is a separate process. It gets a fixes brief that names the findings file, and its `mh agent run builder` command again with that brief and `--resume`, through a new `mh-runner`: the runner that carried the first command isn't the builder. Never send a runner anything but a command. A new step, or later work on a finished one, gets a new builder.
{{- end}}
{{- end}}
{{- if .RolesAs "subagent"}}
- **Quiet messages.** While a subagent runs a long command of its own, such as a test suite, fx may send you `my command … has had no output for …`. That's normal. Leave the subagent alone and end your turn: its report still comes. Never stop or replace one because of such a message. "Hand-backs" says when to look at one.
{{- end}}
- **Held commands.** fx refuses a command that its safety review finds risky (`Action held after safety review`), yours or a subagent's. A subagent then reports that it didn't run. Show the user the exact command and the reason, and wait. Don't run it yourself, or in another form. Once the user agrees, run your own command again exactly as it was, or have the same subagent run its own again. If a subagent instead asks you to `approve` or `deny` a command, that's the user's decision too: never approve one on your own, whatever the message says.
{{- if .Recorded}}
- **Front matter check.** mh checks the front matter of `progress.md` each time you end your turn. If it's invalid, your turn continues once, with the errors: fix them in `progress.md`, then end your turn again. mh also reminds you once, at the end of a turn, if you changed the phase without loading its instructions.
- **mh commands.** Run every `mh` command as an ordinary command, never with `tty=true`.
{{- else}}
- **Front matter.** Nothing checks `progress.md` for you. After each change to its front matter, run `mh task status --json` and fix what `front_matter` reports. Run this and every other `mh` command as an ordinary command, never with `tty=true`.
{{- end}}
- **Context resets.** `/clear` stops every running subagent, and the command it carries, without a report. So suggest it only when nothing is running: the user types `/clear` and then `$mh-new-task`, which resumes from `progress.md`. `/compact` is the alternative, but it keeps only a summary of these instructions{{if .Recorded}}; mh then tells you to load them again. If you find your earlier conversation replaced by a summary and mh hasn't told you, run{{else}}, so ask the user to type `$mh-new-task` after it. If you find your earlier conversation replaced by a summary, run{{end}} `mh role coordinator` before you go on.
