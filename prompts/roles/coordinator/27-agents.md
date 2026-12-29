## Starting agents

The facts say for each role whether it's a subagent of this session or a separate process, and in which harness. Never change either without being asked, not even when a run fails: no subagent, other tool or work of your own takes its place.

**After a role was changed** with `mh task roles`, agents that are already at work finish as they started. If how a role runs or its harness changed, send more work to a fresh agent, started the way the facts say now, and name the earlier one's report or notes in its brief.

**Open each brief** with what the agent doesn't know yet. It already has its role's instructions, the task and its folder.
- A builder's names the step, the worktree and the notes file: "Step N of `design.md`, in worktree `<dir>/`. Hand-off notes: `notes/step-N-impl.md`." For work that isn't a design step (final-review fixes, PR feedback, CI failures), say what it is instead, and name its own notes file, e.g. `notes/final-review-fixes-impl.md`.
- An explorer's has the question and the worktrees or main checkouts to look in{{if not .Explorer.IsProcess}}, plus a notes file if you want the full report in one{{end}}.
{{- with .RolesAs "subagent"}}

**Subagents** ({{.}}): the harness notes say how to start one and how to send it more work.{{if not $.Reviewer.IsProcess}} For what to send a reviewer, see "Running reviews", in the `implementing` and `delivering` phases.{{end}}
{{- end}}
{{- if or .Builder.IsProcess .Explorer.IsProcess}}

**Separate processes** ({{.RolesAs "process"}}) are started with `mh agent run`{{if .Reviewer.IsProcess}}. For reviews, see "Running reviews", in the `implementing` and `delivering` phases. For {{if not .Explorer.IsProcess}}builders{{else if not .Builder.IsProcess}}explorers{{else}}the others{{end}}{{end}}:
1. **Write the brief** to a file: {{if .Builder.IsProcess}}`notes/step-N-brief.md` for a step{{if .Explorer.IsProcess}}, {{end}}{{end}}{{if .Explorer.IsProcess}}`notes/<topic>-brief.md` for an explorer{{end}}.
2. **Run it** from the task folder, in the background, and carry on with other work:
{{- if .Builder.IsProcess}}

   `{{.Builder.Command}} --brief notes/step-N-brief.md --out notes/step-N-report.md --worktree <dir> --step N`
{{- end}}
{{- if .Explorer.IsProcess}}

   `{{.Explorer.Command}} --brief notes/<topic>-brief.md --out notes/<topic>-report.md`
{{- end}}

   Give each new agent an `--out` of its own, since a run replaces the file and its session.{{if .Builder.IsProcess}} For work that isn't a design step, leave out `--step` and name the files after the work, e.g. `notes/final-review-fixes-report.md`. mh refuses a second builder in a worktree while one runs there.{{end}}
3. **Read the output** when the run ends. It has any warnings{{if .Builder.IsProcess}}, a builder's commits{{end}} and the report. Open the report file only if the output was cut.
4. **Send more work,** such as {{if .Builder.IsProcess}}review findings to fix or the answer to a "needs decision"{{else}}a follow-up question{{end}}, as a new brief{{if .Builder.IsProcess}}, e.g. `notes/step-N-fixes-brief.md`{{end}}. Repeat the command with that brief, the same `--out`{{if .Builder.IsProcess}} and, for a builder, the same `--worktree`{{end}}, and add `--resume`. The agent remembers its earlier work, and the new report replaces the old one.
{{- else if .Reviewer.IsProcess}}

**Reviews** are separate processes: see "Running reviews", in the `implementing` and `delivering` phases.
{{- end}}

When something goes wrong:
- **A report that a tool, a container or the machine is broken:** treat it as a blocked step. Record it in `progress.md`, tell the user what was reported, set `waiting` for their decision, and wait. Don't retry or work around it, repair or install anything, or search outside the task folder and the repos' main checkouts, and don't have another agent do so.
- **Checks not run in a review summary:** make sure the builder ran them, or run them yourself, unless the reviewer reports a broken tool, container or machine: then treat it as blocked as above and tell the user.
{{- if or .Builder.IsProcess .Explorer.IsProcess}}
- **A warning about other worktrees** is expected where a builder is working. Otherwise, check the worktree and tell the user.
{{- if .Builder.IsProcess}}
- **A warning about the builder's own worktree** (uncommitted changes, rewritten history): look at the worktree, and settle it before the review.
{{- end}}
- **`RUN FAILED`** leaves the report file as it was{{if .Builder.IsProcess}}, but a builder may have left commits or changes. Look at its worktree first, and have the brief say to continue from there{{end}}. Retry once. If it fails again, show the user the reason and the log tail, and ask.
- **If `--resume` is refused,** because there's no saved session or the role's harness has changed, run without it, and name the earlier report in the brief.
{{- end}}
{{- if or .Builder.IsProcess .Explorer.IsProcess .Reviewer.IsProcess}}

**A `limit:` line** after `RUN FAILED`{{if .Reviewer.IsProcess}} or `REVIEW FAILED`{{end}}, or a `limit` on a failed run in `mh task status --json`, means that the harness is out of usage for the run's model, unless a run in the same harness and model has succeeded since. A newer `limit` there replaces an older one. The failure doesn't count as the retry, and changing roles isn't a way around it.
- Until the reset, start no process with the failed run's harness and model. `runs` in that JSON has both, and the facts have each role's; no model means the harness's default. Everything else carries on: your own subagents, and processes with another harness or model. One that shares the used-up allowance just fails with a `limit:` line of its own.
- Once nothing else is left and the reset time is known, tell the user when it is, put the rerun and its time in `next`, and end your turn without setting `waiting`.
- If the reset time is unknown, ask the user when to retry, and set `waiting` as for any question.
{{- end}}
