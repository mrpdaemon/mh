## 4. Write `task.md`

Once you understand the ask, write `task.md` and create `progress.md`. `task.md` starts with a **Sources:** line, then covers:
- the goal, and the background needed to understand it;
- scope, and explicit non-goals;
- the worktrees and code areas involved;
- open questions;
- acceptance criteria.

Ground it in the code: read the worktrees, and use explorer subagents for wider investigation. Keep it about the problem; the solution goes in `design.md`.

### `progress.md`

Short and factual, rewritten in place, never appended to like a log. Update it before every spawn and after every hand-back, so a crash loses at most one step's in-flight state. Sections:
- **Phase:** outline, design, awaiting approval, implementing, delivering, or done.
- **Sources.**
- **Design approval:** the date and the user's words, or "not yet".
- **Steps:** one line each, with status (todo, implementing, in review, fixing, done), worktree, branch, latest commit, and notes files.
- **In flight:** each running builder, explorer or review, with its brief and findings file.
- **Delivery:** per repo, PR links and state, or the landed commit.
- **Open decisions:** numbered, so the user can answer by number.
- **Next action:** every step that's ready.
