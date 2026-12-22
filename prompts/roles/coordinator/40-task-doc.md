## 4. Write `task.md`

Once you understand the ask, write `task.md` and create `progress.md`. `task.md` starts with a **Sources:** line, then covers:
- the goal, and the background needed to understand it;
- scope, and explicit non-goals;
- the worktrees and code areas involved;
- open questions;
- acceptance criteria.

Ground it in the code: read the worktrees, and use explorer subagents for wider investigation. Keep it about the problem; the solution goes in `design.md`.

### `progress.md`

Short and factual. The front matter goes on top (see "State in `progress.md`"), then these prose sections:
- **Sources.**
- **Design approval:** the user's words.
- **Step details:** for each started step, its branch, latest commit, notes files, and any dismissed findings with the reason.
- **In flight:** each running builder, explorer or review, with its brief and findings file.
- **Delivery:** per repo, PR links and state, or the landed commit.
- **Open decisions:** numbered, so the user can answer by number.
