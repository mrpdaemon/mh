## Run the full review

1. **Write the brief,** `notes/round-<n>-brief.md`. It names the worktrees, each PR's folder in `prs/` and the diff to review: `full.diff`, or in a later round `since.diff`, if it's there, with `full.diff` for context. Add what the user wants looked at, and nothing of what you suspect yourself: the review is worth more if it's independent. One review covers all of the task's PRs. Only PRs that have nothing to do with each other may get one each, with files of their own.
{{- if .Reviewer.IsProcess}}
2. **Run it** from the task folder, in the background:

   `{{.Reviewer.Command}} --brief notes/round-<n>-brief.md --out notes/round-<n>.md`

   It can take 10 minutes or more, and prints the findings' path and summary at the end. If it warns that there's no `## Summary`, see whether the file is usable; if not, the run counts as failed.
{{- else}}
2. **Start a new reviewer.** Its message is only: "Brief: `notes/round-<n>-brief.md`. Findings file: `notes/round-<n>.md`."

   It can take 10 minutes or more, and replies with the findings' path and summary. The review counts only if it's `finished` under `runs` in `mh task status --json`. If it isn't, tell the same reviewer to finish, then try once more with a new one. If that fails too, show the user its reply and ask.
{{- end}}
3. **Don't run `mh review refresh` or `mh review add` meanwhile.** You can still answer the user's questions.
4. **Check every finding against the code yourself.** Drop what doesn't hold, what the author or the repo's rules already explain, and what a thread has settled. Write each one that you dropped to `review.md`, with the reason.
5. **Go on to the `choosing` phase,** also if nothing is left.
