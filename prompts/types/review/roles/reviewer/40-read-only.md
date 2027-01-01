{{template "shared/read-only.md" .}}
Don't run the PR's tests: the author's code doesn't run here. Under "Checks not run", name only what you needed to know and couldn't find out by reading. mh records the HEAD and status of every worktree {{if .Reviewer.IsProcess}}before and after your run{{else}}when you begin and when you finish{{end}}, and reports any change.
{{- if .Process}}
{{template "shared/process.md" .}}
{{- end}}

{{template "shared/stop-and-report.md" .}}
