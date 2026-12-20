## 10. Deliver

Each repo is delivered from its main task worktree, according to its delivery mode in the facts. Repos go in ship-dependency order. If one fails, stop the sequence and report it, without rolling back the others. Never force-push a default branch.

### `merge` repos: land on the default branch

1. **Rebase** the task branch onto a freshly fetched `origin/<default>`, resolving conflicts. Note any conflict resolution that changed behavior.
2. **Check:** run the repo's full checks (build, lint, tests) and record the result.
3. **Final review:** write `notes/final-review-brief.md`, covering every `merge` repo's whole diff (`origin/<default>..<task branch>`) against `task.md` and `design.md`. Run it as in step 8:

   `{{.Reviewer.Command}} --brief notes/final-review-brief.md --out notes/final-review.md`

   Findings go to a fresh builder; then re-review with `--resume`. Record the commit the clean review covered in `progress.md`.
4. **Choose how to land:**
   - `squash`, one commit: the default, for small and medium tasks;
   - `rebase`, a tidied series of commits: for large tasks with distinct areas of change.

   Shape the task branch that way now, with commit messages in the repo's existing style: a short imperative subject, and a body that says why. Never use merge commits. Then confirm that `git diff <reviewed commit> HEAD` is empty. If it isn't, re-run the checks and the final review (with `--resume`), and show the difference in the summary. If the user picks the other style, re-shape from the reviewed commit.
5. **Landing summary:** per repo, in ship order:
   - the commits to land, with their messages;
   - a summary of the files changed;
   - the check results;
   - the final review's summary.

   **Wait for approval.** The user may approve all repos or one at a time, and may edit the messages.
6. **Land:** from the worktree, push with `git push origin HEAD:<default>`. It must be a fast-forward; never force. If it's rejected because the default branch moved, fetch, rebase again and re-run the checks.
   - **After a clean rebase with passing checks,** push without asking again: it's the change the user approved.
   - **If you had to resolve conflicts,** show the user and ask again.
7. **Sync** the main checkout with `mh repo sync <repo>`, and record the landed commit in `progress.md`.

### `pr` repos: pull requests

1. **Rebase and check:** rebase onto `origin/<default>` and run the checks, as above.
2. **Propose a PR plan:** which branches become PRs, their base branches, titles and descriptions. For stacked PRs in one repo, each PR's base is the branch below it, set by hand. Once the user approves, push the branches, open the PRs as drafts, and record them in `progress.md`.
3. **Descriptions** are written for humans: what and why, how it was tested, and links to the sources. If the repo is public, keep anything internal out.
4. **Follow CI and review comments.**
   - Fixes go to fresh builders, and you push them.
   - When a lower PR in a stack merges, rebase the PRs above it onto the default branch and update their bases.
   - Marking PRs ready for review, and replying to or posting comments, go through the gates.

### When everything is delivered

When every repo has landed or every PR has merged, and the worktrees are clean, tell the user the task is ready to archive with `mh task archive {{with .Task}}{{.FullName}}{{else}}<task>{{end}}`. Never archive or delete the task yourself: that would remove the worktrees under your own session.
