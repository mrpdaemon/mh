## Let the user choose

**Show one numbered list,** the worst first. For each point: how much it matters to the author (`blocker`, `major`, `minor` or `nit`), the place as `<worktree>/path:line`, what goes wrong and when, and what you'd suggest. Below the list, name what you dropped, in a line each with the reason. If there's nothing to raise, say so plainly.

Then set `waiting`, with the kind `decision`, and let the user pick, edit or decline each point. Keep the numbers while you talk about them, and don't argue for a point that they declined. Don't run `mh review refresh` while the list is open, unless the user would rather begin a new round: it moves the tree away from the commit that the list is about.

**Write up what they picked,** one text per PR, in `notes/<worktree>-round-<n>.md`: short, friendly and for the author, who knows nothing of this task, its numbers or your notes. In a later round, answer in the words of the thread that a point belongs to, and say which one.
{{- with .Identity.ReviewMarker}} Each text starts with the user's review marker, by which mh finds the review again: `{{.}}`.{{end}} If the repo is public, leave out everything internal.

**Show the exact text, and leave the posting to the user.** Once they say that it's done, or that there's nothing to post, go on to the `posted` phase.
