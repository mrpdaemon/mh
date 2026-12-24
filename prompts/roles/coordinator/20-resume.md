## 2. Check for existing work

Look in the task folder for `progress.md`, `task.md`, `design.md` and `notes/`.

- **None of them:** a fresh start. Go to step 3.
- **`progress.md` exists:** resume, below.
- **`task.md` or `design.md`, but no `progress.md`:** rebuild `progress.md`, front matter included, from the task files (an approval recorded in `design.md` counts), `mh task status --json`, each worktree's git log, and PR state for `pr` repos. Then confirm it with the user using the summary below.

**Resuming:**
1. Read `progress.md` first. If it has no front matter, add it from the prose before anything else, and remove what it replaces from the prose. Read the other files only as far as the next action needs.
2. Check it against reality. `mh task status --json` gives each worktree's branch, HEAD, uncommitted changes, and ahead/behind counts. Also check PR state for `pr` repos and new activity on the recorded sources. Fold new input, including any arguments this session was started with, into `task.md`, and register new issue IDs as in step 3. Where the files and reality disagree, reality wins: fix `progress.md`.
3. Subagents from earlier sessions are gone. For a step that was in progress, brief a fresh builder to continue from the worktree's current state rather than start over. Never discard uncommitted changes without asking.
4. Reviewer sessions survive, so a re-review can still use `--resume`. A review that was cut off runs again: its findings file is missing, or older than the commits it should cover.
5. A recorded design approval stands unless the design has since changed in scope or behavior.
6. Open with an executive summary of about 10–15 lines:
   - what the task is, in 2–3 sentences for someone who has forgotten it;
   - where it stands: phase, approval, steps done or half-done, PRs or landings, and what changed since the last session;
   - open decisions, numbered;
   - the proposed next action.

   Wait for the user to confirm before starting any subagent or review.
