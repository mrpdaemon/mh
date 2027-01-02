# Task event log

Every managed task has an append-only event log, `<task>/.mh/events.jsonl`. mh
appends a line whenever it does something to the task, and when its hooks in
Claude Code, agy, pi or fx see something happen in a session (a stable fx has none). So
it can tell what happened and when without asking the task's agent. This document is the
reference for the log's format. The format is versioned, and the rules below say
what may change without a new version.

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
| `session` | The harness session that caused the event, or for `session.ended` the one that ended. Present only on events from hooks, and on `session.claimed` and `session.ended`. |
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

These are the types for `v` 1.

| Type | `data` | Written by |
|---|---|---|
| `task.created` | `type` (optional), `source`, `issues`, `playbook`, `tracker` (optional) | `mh task new` or `mh review`, when it creates the task |
| `worktree.added` | `dir`, `repo`, `branch`, `base` (optional), `base_sha` (optional), `pr` (optional), `head` (optional), `outcome` | `mh task new`, `add-repo`, `add-worktree`; `mh review`, `mh review add` |
| `worktree.removed` | `dir`, `repo`, `branch`, `branches`, `detached_head` (optional), `autostash` (optional), `forced` | `mh task rm-worktree`, once the worktree is gone and no longer recorded |
| `branch.added` | `repo`, `dir`, `branch`, `base`, `base_sha` | `mh task add-branch`, once the branch is checked out and recorded |
| `branch.moved` | `repo`, `branch`, `from`, `to`, `number` | `mh task sync`, for each branch that it moved after its pull request |
| `issues.added` | `ids` | `mh task add-issue`, and `mh task new` when re-run with new issues |
| `roles.changed` | `from`, `to` | `mh task roles`, or `mh task run` with `--profile`, `--role` or a per-role flag, when it changes the task's roles |
| `tracker.changed` | `from`, `to` | `mh task tracker`, when it changes the tracker chosen for the task |
| `run.waiting` | `role`, `out`, `service`, `reason`, `pid` | `mh agent run`, when it starts to wait for a service that the run needs |
| `run.started` | `role`, `run_as` (optional), `harness`, `model`, `brief`, `out`, `resume`, `worktree` (optional), `step` (optional), `pid` | `mh agent run`, just before the harness starts; or `mh agent begin`, when a subagent begins a review |
| `run.finished` | `out`, `session`, `duration_s`, `findings` (optional), `commits` (optional), `usage` (optional) | `mh agent run`, when the run succeeds; or `mh agent finish`, when a subagent has handed in its findings |
| `run.failed` | `harness`, `model`, `out`, `reason`, `session`, `limit` (optional) | `mh agent run`, when the run fails |
| `winddown.started` | `since` | `mh down`, when it marks the task as winding down |
| `winddown.lifted` | `by` | `mh up`, `mh task run`, or a hook or `mh role coordinator`, when it ends that |
| `task.frozen` | `since`, `note` | `mh task freeze`, when it marks the task as frozen, or changes the note |
| `task.unfrozen` | `since` (optional) | `mh task unfreeze`, when it removes that mark |
| `pr.changed` | `repo`, `branch`, `number`, `url`, `changes`, `reviews` | `mh task status`, `mh task list` or `mh task sync`, when GitHub reports something new about a pull request |
| `landed` | `repo`, `worktree`, `branch`, `default_branch`, `before`, `sha`, `commits`, `approved`, `reviewed` | `mh task land`, once the work is on the default branch and recorded |
| `archived` | `original_path`, `dest`, `absorbed_by` (optional) | `mh task archive`, appended in the moved folder |
| `session.started` | `harness`, `role`, `source`, `transcript`, `pid`, `pane` | a hook, when a session starts, resumes or is compacted |
| `session.claimed` | `role` | a hook or `mh role coordinator`, when a session becomes the task's coordinator |
| `session.ended` | `reason` | a hook, when a session ends; or mh, when it finds it gone or stops it |
| `turn.ended` | — | a hook, when an agent's turn ends normally |
| `permission.requested` | `message`, `tool` (optional), `agent_type` (optional) | a hook, when the harness says it's waiting for permission |
| `docs.edited` | `files` | a hook, when the user changed a document whose edits the task's type shows, such as `task.md`, before a coordinator turn |
| `frontmatter.invalid` | `errors` (at most 10) | a hook, when the coordinator ends a turn with invalid front matter |
| `phase.changed` | `from`, `to` | a hook, when the coordinator ends a turn and the front matter's phase changed |
| `approval.recorded` | `date` | the same, for a new or different `approved` date |
| `step.changed` | `id`, `worktree`, `from`, `to` | the same, for each step whose status changed |
| `waiting.set` | `kind`, `summary` | the same, when `waiting` was added or changed |
| `waiting.cleared` | — | the same, when `waiting` was removed |

- **`task.created`:** `type` is the task's type, such as `development`. Events from
  before mh recorded it have none; they're a development task's.
  `source` is the task's initial `--from`, verbatim.
  `issues` holds the issue references it starts with (an array, possibly empty):
  tracker IDs and GitHub issues as `owner/repo#12`. `playbook` names its playbook.
  `tracker` is the name given with `--tracker`, if any: a tracker of the config, or
  `default` for `[tracker]`.
  A new task logs only `task.created`; `issues.added` is for issues added later.
- **`worktree.added`:** `dir` is the worktree's folder, relative to the task
  folder. `base` and `base_sha` are the task's base for the branch, the one it
  was or would have been cut from. `outcome`
  is `ready` (a new worktree), `reused` (an existing branch checked out) or
  `adopted` (an existing worktree recorded as is, which has no base). The worktree of a pull
  request, in a task of the type `review`, has no branch and no base: `branch` is `""`, `pr`
  is the pull request's number, and `head` the commit that the worktree was made at. If its
  folder is gone and `mh review add` makes it again, the event is logged again. `mh review
  refresh`, which moves it to newer commits, logs nothing.
- **`worktree.removed`:** `dir` and `repo` are as in `worktree.added`, and `branch`
  is the branch that the task recorded for the worktree. `branches` are the ones
  that were deleted (an array, possibly empty), each with its `name` and `sha`, the
  commit it was at. `detached_head` is the commit of a worktree that had no branch
  checked out. `autostash` is the commit with the changes that an unfinished rebase
  had set aside, for a worktree whose folder was already gone. `forced` is `true` if
  `--force` was needed, since mh didn't find all the commits anywhere else.
  `mh task archive` and `delete` don't log this event.
- **`branch.added`:** the task has another branch in an existing worktree. `dir` is that
  worktree's folder, which has the branch checked out now. `base` is what the branch
  started from, as given or else the branch that was checked out before, and `base_sha`
  the commit it was at. The branch may have existed already, when no task recorded it.
- **`branch.moved`:** a local branch of the task followed its pull request. `repo` is mh's
  name for the repo. `from` and `to` are the commits it was at before and after, `to` being
  where it is on GitHub, or the head of pull request `number` if it's gone there.
  `git branch <name> <from>` brings the old commits back under another name, until git's
  garbage collection drops them.
- **`issues.added`:** `ids` are the newly added issue references, tracker IDs and
  `owner/repo#12` as recorded, in order.
- **`roles.changed`:** `from` and `to` are what `task.toml` recorded before and
  after. Each has `profile`, a name or `""`, and `roles`, an object with the
  recorded keys of each role, such as
  `{"coordinator":{"harness":"agy"},"reviewer":{"effort":"low"}}`. If the task has
  a copy of the config's default profile, `default_profile` is that copy, an object
  with its `name` and `roles`; otherwise it's left out. Model aliases are as
  written. Changing the config logs nothing.
- **`tracker.changed`:** `from` and `to` are the names that `task.toml` recorded before
  and after, as in `task.created`, or `""` for none. A task without one follows its repos.
  Changing the config or the task's repos logs nothing here.
- **`run.waiting`:** the run waits for a service of the config before its harness
  starts. `role`, `out` and `pid` are as in `run.started`, and `service` is the
  service's name. `reason` is `place` when as many processes use the service as
  its `max_parallel` allows, or `start` when it isn't up yet. A run can log
  several: for each service, one of each reason at most. A run that doesn't have
  to wait logs none.
- **`run.started`:** `role`, `harness` and `model` say what runs. `model` is `""`
  for the harness's default, and `inherit` for a subagent on the coordinator's
  model. `role` is `builder`, `explorer` or `reviewer`. `run_as` is `process` if mh starts the
  role as a process of its own, or `subagent` for a reviewer that's a subagent
  of the coordinator. Events from before mh recorded that have no `run_as`;
  they're a process's. `brief` and `out` are the paths of the brief and of the
  report, or a reviewer's findings; `resume` is `true` when the run resumes its
  earlier session. Only a builder's run has `worktree`, the folder it works in,
  relative to the task folder, and `step`, the design step, if the command named
  one. `pid` is the process ID of `mh agent run` itself, which lives exactly as
  long as the run. For a subagent, it's the process ID of the harness that the
  coordinator runs in, which outlives the run. For a reviewer that's a subagent in
  fx, `run_as` is `subagent`, `harness` is `fx`, and `pid` is fx itself, not the
  short-lived process that fx runs each command through. A run that fails
  validation logs nothing, and neither does one that's refused because the task is
  winding down or frozen. A process's run that logged `run.waiting` or `run.started` ends with
  `run.finished` or `run.failed`, unless mh itself dies. A subagent's ends with
  `run.finished`, or logs nothing more if the reviewer never finishes; another
  `run.started` with the same `out` then replaces it.
- **`run.finished`:** `session` is the harness session, or `""` for a subagent,
  and `duration_s` the run's length in whole seconds. `findings` holds `high`,
  `medium` and `low` counts, from the
  `- Findings: <n> high, <n> medium, <n> low` line of the findings'
  `## Summary`; it's left out when there's no such line, and for a builder or
  explorer. `commits` is how many commits a builder's
  run added to its worktree: those in HEAD afterwards that weren't in it before,
  so a rebase or an amend counts too. It's left out for other roles, and if mh
  can't tell. `usage` is the harness's usage report, as JSON, when it gave one.
- **`run.failed`:** `harness` and `model` are as in `run.started`; events from
  before mh recorded them here have neither. `reason` is why the run failed, cut
  to 1 KB. It's `cancelled` when a signal ended the run, and mh reports such a
  run as `interrupted`. If a service that the run needs can't be used, or the
  signal came or the task began to wind down during the wait for one, there's no
  `run.started` before it, and `session` is `""`. A run whose task began to wind down
  just before its harness would have started has a `run.started`, and `reason` says so. There may be no `run.waiting` either, as when a service has
  no start command. `limit` is there only if the harness is out of usage:
  `{"reset":"2026-01-15T23:09:46Z"}` has the time when its usage resets, in UTC,
  and `{}` means that the harness didn't say.
- **`winddown.started`:** from here until `winddown.lifted` or `task.frozen`, mh starts no harness for
  a run and adds no worktrees or branches in the task. `since` is the time that mh recorded
  for it, in the format of `ts`. Marking a task that's already winding down logs nothing.
- **`winddown.lifted`:** `by` is `up` or `run` for `mh up` or `mh task run`, or
  `session` if a session became the task's coordinator. That session is the one of
  the `session.claimed` before it.
- **`task.frozen`:** from here until `task.unfrozen`, mh starts nothing in the task. It also
  ends a wind-down, without a `winddown.lifted`. `since` is the time that mh recorded for
  it, in the format of `ts`, and `note` says why the task was set aside, cut to 1 KB, or
  is `""`. If only the note changes, the event is logged again with the same `since`.
- **`task.unfrozen`:** `since` is that of the removed mark. It's left out if mh couldn't
  read the mark.
- **`pr.changed`:** what's new about a pull request of one of the task's branches since
  mh last asked GitHub. `repo` is mh's name for the repo, and `branch` the pull request's
  head branch. `changes` is an array of objects with `field`, `from` and `to`, all
  strings. The fields are `state`, `draft` (`true` or `false`), `review`, `checks`,
  `base` and `head`, with the values that `mh task status --json` has. The first time mh
  sees a pull request, all six are there, and `from` is `""`. That includes older pull
  requests of the same branch, if they're among the twenty newest with that branch name,
  those from forks included. `ts` is when mh noticed, and what changed back before that
  doesn't show. `reviews` is an array of the reviews and comments that are new since then
  and still wait for the user, oldest first. Each is an object with the fields of
  `new_reviews` in `mh task status --json`: `kind`, `url`, `author`, `own`, `state`,
  `commit`, `comments` and `at`. `url` tells one from another. One that the user or a push
  dealt with before mh noticed it isn't there. The first time an mh that knows of reviews
  asks about a pull request, all that wait at that time are. Either array can be empty, but
  not both. If one lookup finds more reviews than fit into a line, the rest are in further
  `pr.changed` events of the same pull request right after it, with an empty `changes`.
  Events from before mh knew of reviews have no `reviews`.
- **`landed`:** the landing's entry in `.mh/landings.toml`, which is the source of
  truth; its time is the event's `ts`. `worktree` is relative to the task folder,
  and `branch` is `""` for a detached HEAD. `sha` is the commit that was pushed,
  `before` where `origin/<default_branch>` was until then, and `commits` how many
  commits landed. `approved` is the commit the user approved, and `reviewed` the
  one the final review covered, or `""` if none covered this change. Both differ
  from `sha` after a rebase or a squash. If mh found the work already landed and
  only added the record, `before` is `""` and `commits` is 0.
- **`archived`:** `original_path` is where the task folder was, and `dest`
  where it is now. `absorbed_by` is the full name of the task that this one
  continues in, as given with `--absorbed-by`.

The types below come from hooks. They run in Claude Code sessions that have mh's
plugin, in agy sessions in the folder of a task with an agy coordinator, in
pi sessions that have mh's extension, and in fx sessions in the folder of a task with an
fx coordinator, if fx has hooks and they're on. A coordinator in another fx logs none
of these types: no `session.*`, `turn.ended`, `permission.requested` or
`docs.edited`, and no changes of the front matter. Subagents' turns and tool calls
aren't logged, but their permission prompts are, except in fx, where the user isn't
asked. fx's `permission.requested` has an empty `message`. agy reports less than Claude Code
and pi:

- a session logs nothing before its first prompt;
- nothing tells mh that a session ended, a turn was interrupted with Esc, or the
  agent waits for permission.

- **`session.started`:** one session can log it several times.
  - `role` is the session's role once it has claimed what it can: `coordinator`;
    `extra` when another coordinator is live; or `""`.
  - `source` is Claude Code's: `startup`, `resume`, `clear` or `compact`. It's
    `""` when mh missed the real start, or had wrongly taken the session for
    gone, and noticed at a later hook. For agy it's always `""`. pi's words are
    translated: `new` is `clear`, and `fork` is `resume`. In pi, a conversation
    that's reopened as pi starts has `startup`, and `/reload` logs nothing.
  - `transcript` is the path of the session's transcript. `pid` is the harness
    process, or 0 if mh couldn't tell, and `pane` its tmux pane, or `""`.
- **`session.claimed`:** `role` is `coordinator`. It's logged when a session gets
  the role, and not again while it keeps it. A session gets it when it starts, if
  mh launched it, if it continues an ended coordinator session, or if it follows
  one in the same process, as after `/clear`; or later, when it runs
  `/mh:new-task` (`/mh-new-task` in agy and pi). None of these work while
  another coordinator is live.
- **`session.ended`:** `reason` is the harness's or one of mh's own. Claude Code's
  are such as `prompt_input_exit`, `clear`, `resume` or `other`, pi's are
  `quit`, `new`, `resume` or `fork`, and fx's are `exit` or `other`. Events with
  mh's own carry the ended session's ID, though another session or command
  logged them.
  - `gone`: the process no longer runs, or has moved on to another session. `ts`
    is when mh noticed, not when the process died. In agy, every session that
    `mh task stop` didn't end gets this reason. After `/clear` or `/resume`, it's
    logged at the first prompt of the other conversation.
  - `stopped`: `mh task stop`, or `--stop` of `mh task archive` or `delete`,
    ended the session. If the harness reports the end first, its reason stands.
    `mh task stop --force` also logs it for a session whose process mh can't
    identify, which may still run.
  - `exit`, in fx: also logged when fx only restarts itself for an update. The
    session goes on in the same process, and its next turn logs `session.started`,
    but not `session.claimed`. If `/clear`, `mh task stop` or another conversation
    in that process ends it before that, `session.ended` is logged again, with
    another reason. After `/exit`, or if the process just dies, nothing more is
    logged, and the `exit` from the restart stands.
- **`turn.ended`:** left out when the turn is interrupted, fails with an API
  error, or goes on because the front matter is invalid, the coordinator hasn't
  loaded the current phase's instructions, or it has to load them all again after
  `mh task roles` changed another role. In agy, `/compact` isn't a turn, and
  neither is a conversation that background work wakes after `/clear` has replaced
  it.
- **`permission.requested`:** never logged for agy. `message` is Claude Code's
  text, cut to 1 KB. It names neither the tool nor the agent, so `tool` is the tool of the last
  permission request, and `agent_type` the type of the subagent that made it.
  Without `agent_type`, the session itself asked; without `tool` too, mh doesn't
  know who did. Claude Code sends the message some seconds after the prompt
  appears, so a prompt answered at once isn't logged. pi has no permission prompts
  of its own, so for pi it's mh's question before a command that's gated or that mh
  couldn't check: `message` is mh's text, which says which of the two, `tool` is
  `bash`, and it's logged as soon as the question appears.
- **`docs.edited`:** `files` lists the documents that changed since the last
  snapshot, of those whose edits the task's type shows. In a development task
  that's `task.md`, `design.md`, or both, in that order, and in a review task
  `review.md`. The other documents, such as `progress.md` and `notes/`, don't trigger it, and
  neither do mid-turn background-task notifications and messages from agents. After an interrupted turn (where
  `Stop` did not run), the coordinator's own edits from that turn are included.
- **`frontmatter.invalid`:** `errors` are the messages the agent gets, each cut
  to 500 bytes. The first time, the turn goes on so that the agent can fix them.
  If it doesn't, the event is logged again when the turn does end.
- **`phase.changed`, `approval.recorded`, `step.changed`, `waiting.set` and
  `waiting.cleared`** come from comparing the front matter of `progress.md` with
  the last valid one mh saw at the end of a coordinator's turn. Changes undone
  within a turn don't show. The first comparison is with empty front matter, so
  the log starts with the task's current state.
  - `from` is `""` for the first phase and for an added step, and `to` is `""`
    for a removed step.
  - Removing `approved` logs nothing.
