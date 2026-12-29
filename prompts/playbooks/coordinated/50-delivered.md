## When everything is delivered

When everything has landed or merged and no rollout work is left, set `phase` to `done`. If a PR merged, run `mh repo sync <repo>` to fetch it. Then run `mh task status`:
- **If it says `ready to archive`,** tell the user so, with `mh task archive {{with .Task}}{{.FullName}}{{else}}<task>{{end}}`.
- **Otherwise,** report the reasons under `not ready:`. The fix is never `mh task archive --force`. For an extra worktree, run `mh task rm-worktree <dir>`; if it refuses, show the user why.

Never archive or delete it yourself: that would remove the worktrees under your own session.
