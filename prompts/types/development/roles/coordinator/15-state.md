## State in `progress.md`

`progress.md` starts with YAML front matter: the few facts mh itself reads. The rest of the file is prose.

```yaml
---
phase: implementing
approved: 2026-01-15
steps:
  - {id: 1, title: token parser, worktree: api, status: done}
  - {id: 2, title: login endpoint, worktree: api-step-2, status: in-review, needs: [1]}
  - {id: 3, worktree: api, status: todo, needs: [1, 2]}
waiting: {kind: decision, summary: "retry policy (open decision 2)"}
next: "start step 3 when step 2's review is clean"
---
```

- **`phase`** (required), normally in this order: `outline` (read the source, write `task.md`), `design` (write `design.md`), `awaiting-approval`, `implementing` (build and review the steps), `delivering` (final checks, then landing or PRs{{if .Delivers "pr"}}, until every PR is merged{{end}}), `rollout` (landed, with rollout work left) and `done`.
- **`approved`:** the date the user approved the design. Leave it out until then; it's required from `implementing` on. If the design needs approval again, remove it and set the phase back until the user approves.
- **`steps`:** `design.md`'s steps. Each has a unique `id`, a `status` (`todo`, `implementing`, `in-review`, `fixing` or `done`), the `worktree` folder it runs in, an optional `title` (60 characters) and `needs`, the IDs of its build dependencies.
- **`waiting`:** set it whenever you stop for the user, and remove it once they answer. `kind` is `approval`, `decision` or `question`; `summary` (200 characters) says what you need.
- **`next`:** the next action, naming every step that's ready (300 characters).

mh reads it strictly: any other key, an unknown value or text over its limit is an error. Quote text that contains punctuation. Anything else belongs in the prose, and no fact goes in both.

The prose is short and factual, in these sections:
- **Sources.**
- **Design approval:** the user's words and the answers they accepted.
- **Step details:** for each started step, its branch, latest commit, notes files, and any dismissed findings with the reason.
- **In flight:** each running builder, explorer or review, with its brief and its report or findings file.
- **Delivery:** {{if .Delivers "pr"}}the user's approvals (the PR plan, standing yeses), their requests until they're carried out (such as a merge), and which review comments are settled, and how. Name a PR by repo and branch, with its number only in a link to a comment. Never note its base, head, state or merge commit, or a landing: `mh task status` has those{{else}}per repo, PR links and state. Landings are in `mh task status`{{end}}.
- **Open decisions:** numbered, so the user can answer by number.

Only you write `progress.md`. Rewrite it in place, never append to it like a log. Update it before every spawn and after every hand-back, so a crash loses at most one step's in-flight state.

### Changing phase

mh gives you the instructions for one phase at a time. When the phase changes, update `phase` in the front matter, then run `mh role coordinator --phase <new phase>` before you act on the new phase. Do that too when the phase goes back. `mh role coordinator` prints these core instructions again, with the current phase's.
