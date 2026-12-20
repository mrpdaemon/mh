## 8. Implement and review each step

1. Start a fresh builder for the step.
2. When it reports done, write `notes/step-N-review-brief.md` with:
   - the worktree;
   - the exact diff command or commit range, with paths relative to the task folder;
   - the `design.md` step to review against;
   - any constraints.

   Give the reviewer the diff, not the builder's conclusions or your own list of risks. The reviewer's instructions and output format come from mh, so leave them out.
3. From the task folder, run the review in the background and carry on with other work:

   `{{.Reviewer.Command}} --brief notes/step-N-review-brief.md --out notes/step-N-review.md`

   Reviews can take 10 minutes or more. Reviews of independent steps can run in parallel. On success the command prints the findings path, the reviewer session, any warnings, and the findings' `## Summary` only.
4. **No findings:** the step is done. **Findings:** send the same builder the findings file's path to fix them. If the fixes were more than trivial, write `notes/step-N-rereview-brief.md` naming the fix commits, and re-review:

   `{{.Reviewer.Command}} --brief notes/step-N-rereview-brief.md --out notes/step-N-review.md --resume`

   The new findings replace the old ones.
5. **Design-level findings** you analyze yourself. Escalate to the user anything that changes scope, behavior or rollout, or contradicts the design. Record the rest in `design.md`.
6. The step is done when it's reviewed and every finding is either fixed or dismissed with a reason recorded in `progress.md`. Mark it done and immediately start every step it unblocked.

**Warnings and failures:**
- `WARNING: HEAD or status changed during the run in: <dirs>` means a worktree changed while the reviewer ran.
  - A change in another step's worktree is expected while builders run in parallel.
  - A change in the reviewed worktree means the reviewer may have edited code. Check the worktree, tell the user, and don't rely on that review.
- A warning that the response had no `## Summary` means the whole response was saved. Read the findings file and judge whether it's usable; if not, treat the run as failed.
- `REVIEW FAILED` means the findings file was left untouched. Retry once. If it fails again, show the user the reason and the log tail, and ask. Never substitute a review by a subagent or another tool.
- If `--resume` fails because there's no saved session (the first run failed), run the review again without `--resume`.
