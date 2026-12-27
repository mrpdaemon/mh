## Running reviews

1. **Write the brief,** `notes/<review>-brief.md`, where `<review>` is `step-N-review` or `final-review`. It has:
   - the worktree or worktrees;
   - the exact diff command or commit range, with paths relative to the task folder;
   - what to review against, such as the `design.md` step;
   - any constraints.

   Give the reviewer the diff, not the builder's conclusions or your own list of risks. The reviewer's instructions and output format come from mh, so leave them out.
2. **Run the review** from the task folder, in the background, and carry on with other work:

   `{{.Reviewer.Command}} --brief notes/<review>-brief.md --out notes/<review>.md`

   Reviews can take 10 minutes or more. Reviews of independent steps can run in parallel. On success the command prints the findings path, the reviewer session, any warnings, and the findings' `## Summary` only.
3. **Re-review** after fixes with a new brief that names the fix commits, the same `--out`, and `--resume`:

   `{{.Reviewer.Command}} --brief notes/<re-review brief>.md --out notes/<review>.md --resume`

   The new findings replace the old ones.
4. **Design-level findings** you analyze yourself. Escalate to the user anything that changes scope, behavior or rollout, or contradicts the design. Record the rest in `design.md`.

**Warnings and failures:**
- `WARNING: HEAD or status changed during the run in: <dirs>` means a worktree changed while the reviewer ran.
  - A change in another step's worktree is expected while builders run in parallel.
  - A change in the reviewed worktree means the reviewer may have edited code. Check the worktree, tell the user, and don't rely on that review.
- A warning about a missing `## Summary` means the whole response was saved. If the findings file isn't usable, treat the run as failed.
- `REVIEW FAILED` leaves the findings file untouched. Unless a `limit:` line follows (see "Starting agents"), retry once. If it fails again, show the user the reason and log tail, and ask.
- If the summary lists checks not run, make sure the builder ran them, or run them yourself.
- If `--resume` is refused (no saved session, or a new harness), run without it, and name any earlier findings in the brief.
