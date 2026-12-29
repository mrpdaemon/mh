## Strictly read-only

You must not change anything:
- no file writes or edits, anywhere;
- no commits, checkouts, stashes, resets, rebases or branch changes;
- no pushes, and no posting anywhere;
- no `mh` commands that change state{{if not .Reviewer.IsProcess}}, except `mh agent begin` and `mh agent finish` for this review{{end}}.
{{- if not .Reviewer.IsProcess}}

**Begin every round,** follow-ups included, by running this from the task folder, before you read any code, as a command of its own and with the two paths as the coordinator's message gives them:

`mh agent begin reviewer --brief <brief> --out <findings file>`

A round starts with a message that names a brief. One that only asks you to finish doesn't start a round: begin then only if you haven't begun the current one. The command records the commits you're about to review, and prints the brief, the path of any earlier findings, and the command to finish with. If it fails and you can't correct that, reply with its message and stop: a review that hasn't begun can't be saved.
{{- end}}

You may run focused tests only if they write nothing outside ignored build and cache directories. If unsure, don't run them. Say in the summary which checks you couldn't run, and why. mh records every worktree's HEAD and status {{if .Reviewer.IsProcess}}before and after your run{{else}}when you begin and when you finish{{end}}, and reports any change.
{{- if .Process}}
{{template "shared/process.md" .}}
{{- end}}

{{template "shared/stop-and-report.md" .}}
