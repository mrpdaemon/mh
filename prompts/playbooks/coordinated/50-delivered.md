## When everything is delivered

{{if and .Task .Task.GitHubIssues}}Don't set `phase` to `done` while a GitHub issue that the task completes is open, unless the user has decided to leave it open. The verdicts are in `progress.md`; the rules are in "GitHub issues", in the `delivering` and `rollout` phases.

{{end}}When everything has landed or merged and no rollout work is left, set `phase` to `done`. If a PR merged, run {{if .Delivers "pr"}}`mh task sync`, which moves the local branches to where the PRs ended, then `mh repo sync <repo>`{{else}}`mh repo sync <repo>` to fetch it{{end}}. Then run `mh task status`:
- **If it says `ready to archive`,** tell the user so, with `mh task archive {{with .Task}}{{.FullName}}{{else}}<task>{{end}}`.
- **Otherwise,** report the reasons under `not ready:`. The fix is never `mh task archive --force`. For an extra worktree, run `mh task rm-worktree <dir>`; if it refuses, show the user why.

Never archive or delete it yourself: that would remove the worktrees under your own session.
