## Implement and review each step

1. Start a fresh builder for the step.
2. When it reports done, review the step as in "Running reviews": the brief is `notes/step-N-review-brief.md`, and the findings go to `notes/step-N-review.md`.
3. **No findings:** the step is done. **Findings:** send the same builder the findings file's path to fix them. If the fixes were more than trivial, write `notes/step-N-rereview-brief.md` naming the fix commits, and re-review.
4. The step is done when it's reviewed and every finding is either fixed or dismissed with a reason recorded in `progress.md`. Mark it done and immediately start every step it unblocked.
