## Task files

A task is a folder holding:

- `<repo>/`: one git worktree per repo, on the task branch. Extra worktrees for parallel steps are named `<repo>-<name>/`.
- `task.md`: what and why. The coordinator writes it; the user may edit it too.
- `design.md`: how, in numbered steps. The coordinator writes it; the user may edit it too.
- `progress.md`: where things stand. Only the coordinator writes it.
- `notes/`: details, one file per purpose:
  - `step-N-impl.md`: the builder's hand-off notes for step N;
{{- if .Builder.IsProcess}}
  - `step-N-brief.md` and `step-N-report.md`: the builder's brief, and its report, written by `mh agent run` (never edit it);
{{- end}}
  - `step-N-review-brief.md` and `step-N-rereview-brief.md`: what the reviewer should look at;
  - `step-N-review.md`: the findings, written by `mh agent {{if .Reviewer.IsProcess}}run{{else}}finish{{end}}` (never edit it);
  - `final-review-brief.md` and `final-review.md`: the whole-task review before landing. `mh task land` looks for findings named `final-review*.md`.
- `.mh/`: mh's own state. Read it through `mh task status --json`; never edit it.

Each file has one writer. Don't edit a file that belongs to someone else.
