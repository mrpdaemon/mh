# Task event log

Every managed task has an append-only event log, `<task>/.mh/events.jsonl`. mh
appends a line whenever it does something to the task, so it can tell what
happened and when without asking the task's agent. This document is the
reference for the log's format. The format is versioned, and the rules below
say what may change without a new version.

Agents don't read `.mh/` directly. They read the log with
`mh task events [<task>] [--since <seq>] [--type <t>]… [--json]`.

## Lines

The log is UTF-8 JSON Lines: one JSON object per line, each ending in `\n`.

```json
{"v":1,"seq":17,"ts":"2026-12-20T18:04:05.123Z","type":"worktree.added","task":"fix-login","data":{"dir":"api","repo":"api","branch":"fix-login","base":"origin/main","base_sha":"4f2c…","outcome":"ready"}}
```

| Field | Meaning |
|---|---|
| `v` | The envelope version, `1`. |
| `seq` | A per-task counter: 1 for the first event, then one more for each event. Use it as a cursor: `--since <seq>` prints the events after it. |
| `ts` | When the event happened, in UTC with milliseconds: `YYYY-MM-DDThh:mm:ss.sssZ`. |
| `type` | The event type: one of the types below. |
| `task` | The task's full name. |
| `session` | The harness session that caused the event. Present only when a session did, such as from a hook. |
| `data` | The type's fields, always a JSON object: `{}` for types without fields. |

## Compatibility

- Readers ignore event types and `data` fields they don't know. Adding a type,
  or a field to a type, is therefore compatible and keeps `v` at 1.
- Renaming or removing a field, or changing what a field or type means, needs
  a new `v`.
- Fields marked optional below are left out when they have no value. Readers
  treat a missing optional field as empty.

## Writing

- Appends are serialized by an exclusive lock on `.mh/events.lock`, so
  concurrent writers never repeat or skip a `seq`. Each append is a single write.
- mh never creates `.mh/` to write an event: a folder with `.mh/` counts as a
  managed task. A task made before the log existed gets `events.jsonl` on its
  first event.
- Logging is best effort. The action an event records has already happened, so
  a failed append is reported as a warning, and the command still succeeds.
- **Line cap.** A line is at most 8 KB, newline included. Free text, such as an
  error message, is cut short with `…` before it's stored. If a line is still
  over 8 KB, it keeps its envelope and its `data` becomes `{"truncated":true}`.
- **Torn lines.** A crash during a write can leave a partial last line.
  Readers skip any line that isn't a valid event, or has no `seq` of 1 or more,
  and report how many they skipped. The next append starts on a new line and
  numbers on from the last valid line.

## Types (v1)

These are the types for `v` 1. Some are written by features not yet in this
release; they're listed so readers can rely on their names and fields.

### Written now

| Type | `data` | Written by |
|---|---|---|
| `task.created` | `source`, `issues`, `playbook` | `mh task new`, when it creates the task |
| `worktree.added` | `dir`, `repo`, `branch`, `base` (optional), `base_sha` (optional), `outcome` | `mh task new`, `add-repo`, `add-worktree` |
| `issues.added` | `ids` | `mh task add-issue`, and `mh task new` when re-run with new issues |
| `run.started` | `role`, `harness`, `model`, `brief`, `out`, `resume`, `pid` | `mh agent run`, just before the harness starts |
| `run.finished` | `out`, `session`, `duration_s`, `findings` (optional), `usage` (optional) | `mh agent run`, when the run succeeds |
| `run.failed` | `out`, `reason`, `session` | `mh agent run`, when the run fails |
| `archived` | `original_path`, `dest` | `mh task archive`, appended in the moved folder |

- **`task.created`:** `source` is the task's initial `--from`, verbatim.
  `issues` holds the issue IDs it starts with (an array, possibly empty), and
  `playbook` names its playbook. A new task logs only `task.created`;
  `issues.added` is for issues added later.
- **`worktree.added`:** `dir` is the worktree's folder, relative to the task
  folder. `base` and `base_sha` are the task's base for the branch, the one it
  was or would have been cut from. `outcome`
  is `ready` (a new worktree), `reused` (an existing branch checked out) or
  `adopted` (an existing worktree recorded as is, which has no base).
- **`issues.added`:** `ids` are the newly added issue IDs, in order.
- **`run.started`:** `role`, `harness` and `model` say what runs; `brief` and
  `out` are the brief and findings paths; `resume` is `true` when the run
  resumes its earlier session. `pid` is the process ID of `mh agent run` itself,
  which lives exactly as long as the run. A run that fails validation logs
  nothing. A run that logged `run.started` ends with `run.finished` or
  `run.failed`, unless mh itself dies.
- **`run.finished`:** `session` is the harness session, and `duration_s` the
  run's length in whole seconds. `findings` holds `high`, `medium` and `low`
  counts, from the `- Findings: <n> high, <n> medium, <n> low` line of the
  findings' `## Summary`; it's left out when there's no such line. `usage` is
  the harness's usage report, as JSON, when it gave one.
- **`run.failed`:** `reason` is why the run failed, cut to 1 KB.
- **`archived`:** `original_path` is where the task folder was, and `dest`
  where it is now.

### Not written yet

| Type | `data` | Written by |
|---|---|---|
| `session.started` | `harness`, `role`, `source`, `transcript`, `pid`, `pane` | a harness session starting in the task |
| `session.claimed` | `role` | a session claiming the coordinator role |
| `session.ended` | `reason`: the harness's, `stopped` or `gone` | a session ending, `mh task stop`, or mh finding it gone |
| `turn.ended` | — | an agent turn ending |
| `permission.requested` | `message` | the harness asking the user for permission |
| `docs.edited` | `files` | the user editing task documents between turns |
| `frontmatter.invalid` | `errors` (at most 10) | a turn ending with invalid front matter |
| `phase.changed` | `from`, `to` | the front matter's phase changing |
| `approval.recorded` | `date` | the front matter recording an approval |
| `step.changed` | `id`, `worktree`, `from`, `to` (`""` when a step is added or removed) | a step's status changing in the front matter |
| `waiting.set` | `kind`, `summary` | the front matter saying the task waits on someone, or changing what for |
| `waiting.cleared` | — | the wait ending |

### Reserved

`pr.changed` and `landed` are reserved for later releases.
