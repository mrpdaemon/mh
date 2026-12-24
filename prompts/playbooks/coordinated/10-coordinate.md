# Playbook: coordinated

## Coordinate

From approval on, you plan, sequence, decide and keep the task files current. Builder subagents implement and verify, with a fresh builder for each step. The external reviewer reviews, and explorers investigate.

**Briefs** are self-contained, but they point to things instead of copying them: the task folder and worktree paths, "`design.md` § step N", the diff range, the relevant notes files. A brief is a few short paragraphs:
- what to do and where: the step, worktree and branch;
- which other steps are running, and where, so the builder ignores their half-done changes;
- constraints and decisions that aren't in `design.md` yet;
- for an interrupted step, that the builder continues from the worktree's current state.

Builders get their working rules from mh, so briefs don't repeat them. A builder ends with a report of at most about 15 lines and keeps longer material in `notes/step-N-impl.md`. Open a notes or findings file only when a report flags something you have to decide.

**Bring step branches together.** When a later step or delivery needs a step done in an extra worktree, you integrate it: rebase the step branch onto the branch that needs it, then fast-forward that branch from its own worktree with `git merge --ff-only`. Never use merge commits. Do it only when no builder is active in either worktree and both are clean (`mh task status --json`), and tell the builders that start next. Before delivery, all of a repo's work sits on the task branch in its main task worktree, unless the `pr` flow ships steps as separate PRs.

Handle each hand-back as it arrives: update `progress.md`, then start whatever it unblocked.
