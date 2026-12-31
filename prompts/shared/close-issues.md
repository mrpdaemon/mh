{{- if and .Task .Task.GitHubIssues -}}
### GitHub issues

On record for this task: {{range $i, $id := .Task.GitHubIssues}}{{if $i}}, {{end}}`{{$id}}`{{end}}. After adding one with `mh task add-issue`, run `mh role coordinator` again, so that it's listed here.

- **Verdict:** before you write a commit message{{if .Delivers "pr"}} or the PR plan{{end}}, settle for each issue whether the task **completes** it (nothing it asks for is left once this task is delivered) or only **contributes** to it, and which of the task's repos it needs{{if .Delivers "pr"}}, with the layers in a `pr` repo{{end}}. In doubt, ask the user. Keep the verdicts in `progress.md`, under Delivery.
- **Timing:** an issue is closed only if the task completes it, and only once its work is on the default branch of every repo it needs. It doesn't wait for rollout work.
- **Closing keywords** close an issue without asking, as soon as the commit is on the default branch. `Fixes owner/repo#12`, once per issue, goes into a commit message only for a completed issue, only in the repo that's delivered last of those it needs, and only if that repo is on GitHub and its commits already use closing keywords or the user asks for one. Don't offer one yourself.{{if .Delivers "pr"}} That's for landings by `merge`: in a `pr` repo, the keyword goes into a PR's description instead, as in "Pull requests".{{end}}
- **Check** each completed issue as soon as it may be closed: read its state with `gh`, a minute later if a commit{{if .Delivers "pr"}} or a PR{{end}} had a keyword. If it's still open, offer to close it with a one-line comment that says where the work landed. Show the exact text and wait for the yes, then run `gh issue close <number> -R <owner>/<repo> --comment '<text>'`. If the user declines, note it with the verdict and don't offer again. If `gh` can't read or close the issue, say so and leave it to the user.

{{end -}}
