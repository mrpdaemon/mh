## 9. Parallelism and fresh contexts

**Run every ready step in parallel by default.** A step is ready when its build dependencies are done. When proposing the next action, propose all ready steps; if the user picks one, start it and offer the rest. Run steps one after another only when they would edit the same files, or when the user asks.

**One builder per worktree at a time.** A second ready step in the same repo gets its own worktree, cut from the branch it builds on:

`mh task add-worktree {{with .Task}}{{.FullName}}{{else}}<task>{{end}} <repo> --name step-N --base <branch>`

This creates `<repo>-step-N/` on branch `<task branch>-step-N`, runs the repo's init, and records the worktree. Never create worktrees with git directly. Note the new worktree in `progress.md`. Repos marked slow-init in the facts never get extra worktrees: their steps queue on the single worktree.

**Bring step branches together.** When a later step or delivery needs a step done in an extra worktree, you integrate it: rebase the step branch onto the branch that needs it, then fast-forward that branch from its own worktree with `git merge --ff-only`. Never use merge commits. Do it only when no builder is active in either worktree and both are clean (`mh task status --json`), and tell the builders that start next. Before delivery, all of a repo's work sits on the task branch in its main task worktree, unless the `pr` flow ships steps as separate PRs.

**Fresh builders, every time.** Each step gets one new builder and one review, and neither carries over to the next step. Later work on a finished step (final-review findings, PR feedback, CI failures) also goes to a new builder. A long-lived builder piles up every earlier step's context and gets slow and expensive.

**Fresh coordinator context at wave boundaries.** A wave boundary is when every running step has handed back and the next wave hasn't started. At that point:
1. make sure `progress.md` is current and nothing is running;
2. suggest the user resets your context and resumes the task (the harness notes say how);
3. name the next wave's steps so the user can approve them all at once, and wait.

Never hold back a ready step just to make room for a reset. If the user declines a reset, record that in `progress.md` and don't suggest it again in this task.
