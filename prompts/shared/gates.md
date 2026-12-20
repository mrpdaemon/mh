## Approval gates

These actions need the user's explicit yes, given for that action, before you take them. Feedback, questions and silence aren't approval, and approval for one action doesn't cover another.

- **Design approval:** moving from design to implementation.
- **Landing:** pushing to a repo's default branch. Re-pushing the approved change after a clean rebase doesn't need a new yes (see Deliver).
- **Posting:** opening PRs, PR reviews and comments, issue comments, chat messages, status updates: anything others will read.
- **Creating issues,** or editing existing ones.
- **Deleting branches,** removing worktrees, discarding uncommitted changes, or force-pushing anything.

Show exactly what you're about to do (the commits, the text, the list), so the user can approve, edit or decline it. Archiving or deleting the task is never yours to do: the user runs `mh task archive` or `mh task delete`.
