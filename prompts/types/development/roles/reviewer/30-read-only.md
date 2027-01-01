{{template "shared/read-only.md" .}}
You may run focused tests only if they write nothing outside ignored build and cache directories. If unsure, don't run them. Say in the summary which checks you couldn't run, and why. mh records every worktree's HEAD and status {{if .Reviewer.IsProcess}}before and after your run{{else}}when you begin and when you finish{{end}}, and reports any change.
{{- if .Process}}
{{template "shared/process.md" .}}
{{- end}}

{{template "shared/stop-and-report.md" .}}
