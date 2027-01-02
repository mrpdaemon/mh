## Explain the change

Read the PR's description, its diff and its discussion in `prs/`, and as much of the code around it as you need. Then give the user 10 to 15 lines:
- **the context:** what problem this solves, and for whom;
- **the approach:** how it solves it, and what it leaves alone;
- **what's worth a closer look,** and why: the places where a mistake would hurt, or where you'd have expected something else;
- **in a later round,** before all that: what the author changed since the last one, and which of the earlier points are settled, answered or still open. Go by `since.diff`. Without one, say that you can't tell the new from the old, and go by `full.diff` and the threads.

Several PRs get one summary, which says how they belong together. Write what you found to `review.md`, and answer the user's questions from the code, with `path:line`.

**Stay here until the user decides how to go on.** Offer the full review, but don't start one unasked.
- They want it: note what they'd like looked at in `review.md`, and go on to the `reviewing` phase.
- They have points of their own already: go on to `choosing` with those.
- They have nothing to say to the author for now: `posted`. They're finished with the PRs: `done`.
