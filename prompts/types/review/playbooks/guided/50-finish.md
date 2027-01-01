## End the review

The user has ended the review, so start nothing new. Bring `review.md` and `progress.md` up to date, and make sure that no agent is at work.

Then tell the user that {{with .Task}}`mh task archive {{.FullName}}`{{else}}`mh task archive`{{end}} removes the worktrees and keeps the files. If `mh task status` lists something in the way, explain it, and let them decide. If they want to go on after all, go back to the `summary` phase.
