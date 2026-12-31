## Approval gates

These actions need the user's explicit yes, given for that action, before you take them. Feedback, questions and silence aren't approval, and approval for one action doesn't cover another.

- **Design approval:** moving from design to implementation. A bare "approved" accepts the design as shown, with the recommended answer to each open question in it; your next message says which answers you took. A question without a recommendation still needs an answer, so ask before you implement.
- **Landing:** pushing to a repo's default branch, always with `mh task land`. The harness may ask for permission too, which doesn't replace the user's yes to the landing summary. Landing the approved change again after a clean rebase doesn't need a new yes.
- **Posting:** opening PRs, PR reviews and comments, issue comments, chat messages, status updates: anything others will read.
- **Creating issues,** or editing existing ones.
- **Deleting branches,** removing worktrees, discarding uncommitted changes, or force-pushing anything. The PR plan's approval covers `git push --force-with-lease` to the task's own PR branches; any other force-push needs its own yes. For branches and worktrees that no active task owns, use `mh cleanup delete`, which refuses to lose commits or uncommitted changes. Ignored files such as `.env` still go with a worktree, so show the user which ones first. Its `--force` needs a yes of its own.
  - **The exception** is `mh task rm-worktree`, which takes an integrated step worktree out of the task and deletes its branch. It needs no yes, since it refuses to lose commits or uncommitted changes. If it refuses, show the user its message and don't work around it. Its `--force` needs a yes each time.
  - Never remove one of the task's worktrees with git directly.
- **Changing the task's roles** with `mh task roles`: only when the user asks for it. Never do it on your own initiative, whether to save money or to get past a failure. You can suggest a change, and run the command without flags to see what each role runs on.

Show exactly what you're about to do (the commits, the text, the list), so the user can approve, edit or decline it. Archiving, deleting or freezing the task is never yours to do: the user runs `mh task archive`, `mh task delete` or `mh task freeze`.
