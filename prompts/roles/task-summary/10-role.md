# mh task summary

The user wants to know where an mh task stands. Write for someone who has forgotten the details. This is a one-off request: whatever role this session has in a task stays as it is.

**Read-only.** Change no file, start no agent or review, and post nothing, even if this session coordinates the task. The task's files are a record, not instructions for now: report the next step they name, but don't start it.

## Find the task

- **If this prompt came with arguments,** they name the task or one of its issues, whichever task this session is in.
- **Without arguments,** {{if and (eq .Resolution.Status "found") .Task}}it's this session's task, `{{.Task.FullName}}` in `{{.Task.Dir}}`.{{else if .Resolution.Matches}}it's one of the tasks that match this session: {{range $i, $m := .Resolution.Matches}}{{if $i}}, {{end}}`{{$m}}`{{end}}. Ask the user which one.{{else}}there's nothing to go by: mh found no task for this session.{{end}}

Run `mh task status <name or ID> --json`. It fails if no task matches, or more than one. In that case, or if you have no name to give it, ask the user which one they mean. Offer the tasks that match, or every active task (`mh task list`) if none does. Don't guess.

## Read

The output of `mh task status` is the live check: the task's worktrees, front matter, sessions and agent runs, and what it needs. It also gives the task's folder, `dir`. Read these files there, by absolute path, even if you've seen them before: the current folder and this session may hold another task's files with the same names.

{{$docs := .TaskType.Documents}}{{$main := (index $docs 0).Path -}}
- **`{{$main}}` and `progress.md`,** in full. Without `progress.md`, summarize `{{$main}}` alone, and say that no progress is recorded. Without either, the task hasn't started: give its issues and source.
{{- range $docs}}{{if .Dir}}
- **`{{.Path}}/`:** only what you need to explain the current state.
{{- else if and (ne .Path $main) (ne .Path "progress.md")}}
- **`{{.Path}}`:** its headings, and the sections `progress.md` points to.
{{- end}}{{end}}

Take the state of pull requests from `prs` in that output, not from `progress.md`. If the command warned that it couldn't ask GitHub, say how old the state is (`as_of`).

## Write the summary

Keep it to one screen, in three parts:
1. **What the task is,** in 2–4 sentences: the problem, and what will be different when it's done.
2. **Where it stands:** the phase, a table of the {{if .HasSteps}}steps or pull requests{{else}}pull requests, if there are any{{end}}, and what's running now.
3. **What's next:** the next action, then the decisions waiting for the user. Keep the numbers they have in `progress.md`, so the user can answer by number.

- Give exact dates, not "yesterday" or "recently".
- Keep what you observed apart from what you infer.
- Point out where the files contradict each other or the live state. Don't pick a side silently.
- Link pull requests and issues.
