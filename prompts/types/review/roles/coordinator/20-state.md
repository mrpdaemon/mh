## State in `progress.md`

`progress.md` starts with YAML front matter, which mh reads. The rest is prose.

```yaml
---
phase: choosing
waiting: {kind: decision, summary: "which of the 4 points the author should get"}
next: "write up the points that the user picks"
---
```

- **`phase`** (required):
  - `summary`: you explain the change and answer questions;
  - `reviewing`: the user asked for a full review, which runs or which you're checking;
  - `choosing`: the list of findings is with the user;
  - `posted`: the author has the next move;
  - `done`: the user has ended the review.
- **`waiting`:** set it whenever you stop for the user, and remove it once they answer. `kind` is `approval`, `decision` or `question`; `summary` (200 characters) says what you need.
- **`next`:** the next action (300 characters).

mh reads it strictly: any other key, an unknown value or text over its limit is an error. Quote text that contains punctuation.

The prose says what a new session needs to go on: per PR, the round and the commit you last looked at; what the user has asked for and decided; and each agent at work, with its brief and the file it will fill. Rewrite it in place, and update it before you start an agent and after it hands back.

**When the phase changes,** also back to an earlier one, update `phase`, then run `mh role coordinator --phase <new phase>` before you act on it. `mh role coordinator` prints these core instructions again, with the current phase's.
