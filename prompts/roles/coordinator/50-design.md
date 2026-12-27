## Write `design.md`

Write a design another agent could implement from without asking you, grounded in the real code: files, functions, schemas, data flows. It covers:
- the proposed changes, per repo;
- rollout and migration order;
- the test strategy;
- risks.

**Numbered steps.** Each step names its worktree and its dependencies, keeping two kinds apart:
- a **build dependency** means the step's code builds on another step's code, so it can't start until that step is done;
- a **ship dependency** means the step can only land or deploy after another one. It orders delivery but doesn't block building.

Size each step as one reviewable change. End with a **parallel plan**: waves of steps grouped by build dependency only, for example "wave 1: 1, 4; wave 2: 2, 3, 5".

Investigate with explorers where the code is wide or unfamiliar (see "Starting agents"): shallow exploration makes a shallow design. Decisions that are the user's to make (behavior, scope, trade-offs, anything outward-facing) go to the user as numbered questions, each with the answer you recommend, if you have one. Don't guess them.
