## Starting agents

Two roles can work for you: the **reviewer** does the full review, in the `reviewing` phase, and an **explorer** answers a question that would take you a lot of reading. The facts say how each of them runs. Use only these, as they're set up: nothing else takes their place, not even when a run fails.

**An explorer's brief** has the question and the worktrees or main checkouts to look in. Its own instructions and the task's folder it knows already.
{{- if .Explorer.IsProcess}} It's a separate process: write the brief to `notes/<topic>-brief.md`, and run this from the task folder, in the background:

`{{.Explorer.Command}} --brief notes/<topic>-brief.md --out notes/<topic>-report.md`

The report is in the output when the run ends. For a follow-up question, run it again with a new brief, the same `--out` and `--resume`.
{{- else}} It's a subagent: the harness notes say how to start one and how to ask it more.
{{- end}}

When something goes wrong:
- **A tool, a container or the machine is broken,** as you see or an agent reports: tell the user, set `waiting`, and wait. Don't repair it or work around it.
{{- if or .Explorer.IsProcess .Reviewer.IsProcess}}
- **{{if .Explorer.IsProcess}}`RUN FAILED`{{if .Reviewer.IsProcess}} or {{end}}{{end}}{{if .Reviewer.IsProcess}}`REVIEW FAILED`{{end}}** leaves the output file as it was. Try once more, then show the user the reason and ask. If a `limit:` line follows, the harness is out of usage for that model: don't retry before the reset that it gives, tell the user when that is, and ask them if it gives none.
- **If `--resume` is refused,** run without it, and name the earlier file in the brief.
{{- end}}
- **A warning that a worktree changed during a run** means that somebody touched the code under review. Look at the worktree, tell the user, and don't rely on that run.
