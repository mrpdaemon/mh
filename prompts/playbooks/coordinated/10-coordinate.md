# Playbook: coordinated

## Coordinate

From approval on, each step gets a fresh builder (see "Starting agents").

**Briefs** are self-contained, but point to things instead of copying them: the task folder and worktree paths, "`design.md` § step N", the diff range, the relevant notes files. A brief is a few short paragraphs:
- what to do and where: the step, worktree and branch;
- which other steps are running, and where, so the builder ignores their half-done changes;
- constraints and decisions that aren't in `design.md` yet;
- for an interrupted step, that the builder continues from the worktree's current state.

A builder ends with a report of at most about 15 lines and keeps longer material in `notes/step-N-impl.md`. Open a notes or findings file only when a report flags something you have to decide.

**Bring step branches together.** When a later step or delivery needs a step from an extra worktree, rebase its branch onto the one that needs it, then fast-forward that one from its own worktree with `git merge --ff-only`. Never use merge commits. Do it only when no builder is active in either worktree and both are clean (`mh task status --json`), and tell the builders that start next. Before delivery, all of a repo's work sits on its task branch{{if .Delivers "pr"}}, or, in a `pr` repo, on the layers of the PR plan{{else}}, unless the `pr` flow ships steps as separate PRs{{end}}.

**Then take the worktree out,** once the step is done and its builder has handed back, unless {{if .Delivers "pr"}}it holds a layer{{else}}the step ships as its own PR{{end}}: `mh task rm-worktree <dir>`. Note it in `progress.md`.
{{- if .Delivers "pr"}}

**Layers** are made as `design.md`'s PR plan says, each once the one below has what it builds on. If they share a worktree, check out a step's layer there with `git switch` before its builder starts, with no builder at work and nothing uncommitted. After a change to a lower layer, rebase those above it.
{{- end}}

Handle each hand-back as it arrives: update `progress.md`, then start what it unblocked.
