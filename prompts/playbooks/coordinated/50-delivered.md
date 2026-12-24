## When everything is delivered

When every repo has landed or every PR has merged, and the worktrees are clean, tell the user the task is ready to archive with `mh task archive {{with .Task}}{{.FullName}}{{else}}<task>{{end}}`. Never archive or delete the task yourself: that would remove the worktrees under your own session.
