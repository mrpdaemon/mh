# mh: Per-task Harnesses and the agy Coordinator

Status: draft 0.1 (2026-12-21). Pulls three parts of the product spec ahead of M1's wave 2:
- a second interactive harness, agy, for the coordinator (spec §8 had it in v3.3). This settles spec §11's open question 2;
- per-task role overrides, `task.toml` schema 2 and the two-pass config load (spec §6.3 and §8, M3);
- Claude Code as a headless reviewer (spec §3 and §8, v3.1).

"Spec §6.3" points to the product spec, "M0 §9.1" to `docs/design/m0.md`, and "M1 §8" to `docs/design/m1.md`. The decisions in §15 were made by the user or approved with this design. The work items in §12 are issues in the tracker's `mh` project, under the "Harnesses" milestone.

This document lives in the repo as `docs/design/harnesses.md`, so it contains nothing machine- or person-specific.

---

## 1. Goal and scope

**Goal:** each task chooses its harnesses. A task can run its coordinator in agy, with builders and explorers as agy subagents and reviews by Claude Code, while other tasks keep Claude Code coordinators and agy reviews.

**Exit criterion:** a real task created with `mh task new … --profile <agy profile>`:
- launches an agy coordinator in its tmux window, which loads its prompt from mh and reaches design approval;
- completes one step: an agy builder commits in the task's worktree, and `mh agent run reviewer` reviews it with Claude Code;
- meanwhile, a Claude Code task on the same machine still gets agy reviews.

**In scope**
- Harness capabilities, and one interface for interactive harnesses (§3).
- Claude Code as a headless adapter for reviews (§4).
- A hand-run agy trial before any agy code is written (§5).
- Per-task roles: `task.toml` schema 2, the task config layer, profiles, and `task new --profile` and `--role` (§6).
- agy as an interactive harness for the coordinator, with builders and explorers as agy subagents (§7).

**Deferred** (milestone in brackets)
- agy in M1's state layer: hooks, session records, `mh task run --continue` and transcripts for agy coordinators. That's item O, after M1's sessions and phase prompts (§8).
- Changing a task's roles after it's created.
- Generated full-prompt subagents, for either harness [M2]. Both harnesses keep M0's stand-in, where the brief tells the subagent to run `mh role`.
- `mh doctor`'s per-role capability report [M2].
- The `solo` playbook, ACP and further harnesses [v3.3]. Planner harnesses [v3.1].

## 2. How it's built

- **The process is M1's** (M1 §2):
  - each item in §12 is an issue, and runs as an mh task;
  - this document is the shared contract, committed to `main` before the first item starts;
  - changing a contract needs the user's approval and an entry in §16.
- **These items are coordinated by Claude Code.** Their reviews follow the config, so they stay on agy. The first agy-coordinated task is item N's exit run.
- **Ordering against M1:**
  - K, and L's trial and probes, start right away, beside M1's wave 1.
  - M1 item C (`mh up`) waits for K, so it launches coordinators through the new interface.
  - M follows K. N follows K, L and M.
  - M1's wave 2 (item E) waits for K–N.
  - O comes after M1's items F and I.
- **M1's bootstrapping rules hold.** Coordinators run the installed mh, and the user runs `make install` after each landing. Schema 2 makes that strict: an mh older than item M refuses tasks a newer mh created (§6.1).

## 3. Harness capabilities (item K)

### 3.1 Capabilities
A harness declares what it can do by what it has, not by `kind`:
- **Interactive:** mh has built-in code that launches a coordinator in it. `claude-code` is the only one until item N adds `agy`.
- **Headless:** it has a `[harnesses.<name>.headless]` table (M0 §13.1), so `mh agent run` can drive it.

A harness may be both. Item L gives `claude-code` a headless table, so each tool has one name.

### 3.2 Config and validation
- `kind` becomes optional. If it's set, it must still be `headless`, and the table must exist. The built-in adapters drop it.
- `claude-code` may now have a `headless` table. M0's rule "claude-code is built in; only launch_args can be set" goes away.
- `launch_args` is allowed only on interactive harnesses.
- `roles.coordinator.harness` must be interactive, and `roles.reviewer.harness` must be headless.
- **The coordinator's harness checks the subagent models.** Each interactive harness has a rule that turns a resolved builder or explorer model into the name its subagents take, or rejects it:
  - `claude-code`: a family name, or a `claude-<family>-…` ID reduced to its family (M0 §5.2, unchanged);
  - `agy`: `inherit`, `flash_lite`, `flash` or `pro`, passed through as written, or empty, which the agent file spells as `inherit` (§7.5). Anything else is rejected.

  `Loaded.Models` comes from that rule. `.Models` in the prompts (M0 §11.3) already means "as the coordinator's harness names it".
- **An empty coordinator model means the harness's own default,** for every harness: validation accepts it, and the launch leaves out `--model`. Builder and explorer models stay up to the rule above, so `claude-code` still rejects an empty one.
- **Each interactive harness declares a default model,** for roles moved to it without one (§6.2): `opus` for `claude-code`, whose subagents need a named model, and empty for `agy`.
- The capability table, with the model rules and default models, lives in `config`, so validation never imports the harness packages.

### 3.3 The interactive interface
```go
// Launch describes one coordinator launch.
type Launch struct {
    Task, TaskDir string // full name and folder
    Source        string // the initial source; empty resumes from the task's files
    Version       string // mh version, for generated files
}

// Interactive is a harness that can run the coordinator in a terminal.
type Interactive interface {
    Name() string
    // Prepare writes the files a launch needs: the Claude Code plugin, or agy's per-task files (§7.2).
    Prepare(ctx context.Context, l *config.Loaded, in Launch) error
    // Command returns the coordinator's argv.
    Command(l *config.Loaded, in Launch) ([]string, error)
}
```
- **A registry maps names to implementations.** `claude-code` wraps today's `claudecode` package, and item N adds `agy`.
- **One launch path.**
  - `task new` and `task run` build the coordinator through one helper. It loads the task's config (item M adds the task layer there), picks the implementation by the coordinator's harness, and calls `Prepare` and `Command`. Then it hands the argv to the runner.
  - M1 item C's `mh up` uses the same helper with `Submit = false`.
  - M1 item F adds a continue command to the interface.
- **The PATH warning** (M0 decision 28) applies to every interactive harness, since all of them load the prompt by running `mh`.
- **Tests** register a stub interactive harness, so the seam has two implementations before agy exists.

**Done when:**
- Claude Code tasks behave exactly as in M0, with goldens and e2e tests unchanged;
- validation tests cover the capability rules;
- launch tests cover the stub harness.

## 4. Claude Code as a headless reviewer (item L)

`adapters/claude-code.toml` adds a built-in headless table to `claude-code`. Probes C1–C4 (§13) settled the flags; §16 has their results.

```toml
[harnesses.claude-code.headless]
argv = [
  "claude", "-p", "--output-format", "json", "@model", "@effort", "@resume",
  "--tools", "Bash,Read,Grep,Glob",
  "--permission-mode", "dontAsk",
  "--allowedTools", "Bash,Read,Grep,Glob",
  "--strict-mcp-config",
  "--settings", '{"autoMemoryEnabled":false,"verbose":false}',
]
prompt_via = "stdin"

[harnesses.claude-code.headless.groups]
model  = ["--model", "{model}"]
effort = ["--effort", "{effort}"]
resume = ["--resume", "{session}"]

[harnesses.claude-code.headless.output]
format   = "json"
response = ["result"]
session  = "session_id"
status   = "subtype"
success  = ["success"]
usage    = "usage"
```

- **Read-only** works as it does for agy (M0 §18, step 12): the harness refuses its file-editing tools for the run, while shell commands still run, so the reviewer can run tests. A shell command can still write, so the tamper check stays the backstop. `--tools` names the only tools the reviewer has, so it has no subagents either, and nothing a later Claude Code adds. `dontAsk` with `--allowedTools` lets those tools run and refuses anything else instead of asking.
- **Isolation.** The reviewer gets no MCP servers (`--strict-mcp-config`), so it can't post through the user's connected services, and no auto-memory. Claude Code keys its memory by working directory, and the reviewer runs in the task folder, so it would otherwise read a Claude Code coordinator's notes.
- **One JSON object.** Verbose output is an array of messages, which the engine can't read, so the adapter turns off a `verbose` setting.
- **Failure detection.** A failed run can report `subtype: success` with `is_error: true` (probe C1), but every such run exited 1, and the engine checks the exit code first. So the output schema gains no `failed` path.
- **The prompt goes through stdin,** so there's no argument size limit.
- **Nested runs.** `claude -p` works when started from inside a Claude Code session, and so does resuming it (probe C4), so the engine leaves its environment alone. It only removes the variables in a harness's `unset_env` (§10), which `claude-code` has none of by default.
- The reviewer gets no harness notes, as with agy.
- **README:** using Claude Code as the reviewer, for one task (§6) or in the config.

**Done when:**
- probes C1–C4 are recorded in §16;
- an `mh agent run` test with a stub `claude` that prints a recorded `-p` result passes, including `--resume`;
- a real review with the Claude Code reviewer finds a planted bug, with `## Summary` and the tamper warning working, as M0 §16 checked for agy.

## 5. The agy trial (item L)

Before any agy code is written, a hand-run trial checks how agy coordinates with mh's current prompts. It needs no code, and its findings shape item N's harness notes.

**Setup.** It uses a scratch config (`MH_CONFIG`) and tasks folder, as M0's probes did:
- a scratch repo with a small, real change to make, touching a few files and tests;
- a Claude Code headless adapter under another name, such as `[harnesses.claude]`, since `claude-code` can't hold a headless table before item K lands. `roles.reviewer.harness` points at it;
- `mh task new … --no-run`.

**Run.**
- The user starts `agy` in the task folder, on a private tmux server, with `MH_TASK`, `MH_TASK_DIR` and `MH_ROLE=coordinator` set.
- They ask it to run `mh role coordinator` and follow its output, using its own tools wherever the prompt names Claude Code's.
- Then they take the user's part through design approval, one builder step and its review.

**Record** these findings in §16 and the item's notes:
- whether agy follows the flow: the phases, the task files, the approval gate and `progress.md`;
- how it starts subagents, which model they run, and whether they work in the task's worktree or in a copy of it (probe A4);
- whether a background `mh agent run` wakes it when the review ends (A6);
- which permission mode let `mh`, git and the checks run, and whether the `MH_*` variables reached its shell (A1, A7);
- what in the prompts confused it;
- rough time and usage, compared with a Claude Code task of similar size if one exists.

Every real `agy` or `claude` run needs the user's go-ahead.

## 6. Per-task roles (item M)

### 6.1 `task.toml` schema 2
```toml
schema  = 2
profile = "agy"                     # display only; empty without a profile

[roles.coordinator]
harness = "agy"                     # always recorded
model   = "<model>"
effort  = "high"

[roles.builder]
model = "<model>"

[roles.reviewer]
harness = "claude-code"
model   = "opus"
```
- **The coordinator's harness is always recorded** (spec §6.8), because `task run` depends on it, and later so do resuming and transcripts. It's the effective one at creation, including one from `MH_SET` or `--set`.
- **A recorded reviewer model comes with its harness.** If a profile or `--role` sets `reviewer.model`, `reviewer.harness` is recorded too: the one they give, else the effective one at creation, including one from `MH_SET` or `--set`. §6.2's model rule then covers a later change to the config's reviewer harness. The exception is a model that only the profile gives, without a harness, when `MH_SET` or `--set` changes the reviewer's harness from the config files' one: the model was chosen for the config files' harness, so neither is recorded. A file with a model and no harness is still valid.
- **Every other key appears only if a profile or `--role` set it.**
- **Values are recorded as given.** An alias stays an alias, so a change to `[models]` still reaches the task. A later edit to the profile doesn't.
- **Schema 1 tasks** (made by M0 and M1) read as a `claude-code` coordinator with no overrides. The first write to one, such as an `add-worktree`, upgrades it to schema 2 and records `claude-code`.
- **An older mh refuses schema 2** (M0 §9.1). That's the point: otherwise it would silently ignore the overrides.

### 6.2 The task layer
- **Two-pass load** (spec §8): a command finds its task with the normal config, then loads again with the task's `[roles]` as a layer.
  - The layer sits after `config.d` and before `MH_SET` and `--set` (spec §6.1), so a one-off `--set` still wins.
  - Its source in `mh config show` is `task <full name>`.
- **A model never carries over to another harness.** This applies when role overrides (a profile, `--role` or a task's `[roles]`) give a role a different harness from the layer below. Models they don't set are then reset:
  - for the coordinator, its own model and the builder's and explorer's become the new harness's default (§3.2);
  - for the reviewer, the model becomes empty, which means the harness's own.

  Effort carries over, since the harnesses use the same level names. The source of a reset model is `default for <harness>`. The rule runs at load, against the current config files, so a task recorded as `claude-code` keeps working after the config's coordinator moves to agy. It doesn't apply to `config.toml`, `config.d`, `MH_SET` or `--set`, which merge key by key.
- **The layer may only set** `roles.<role>.harness`, `.model` and `.effort` for the coordinator and reviewer, and `.model` for builders and explorers. Any other key in a task's `[roles]` is an error that names the file.
- **Commands that load it:**
  - `mh agent run`, whose task comes from `--out`;
  - `mh role` (`--task`, `$MH_TASK` or the working directory), so builder and explorer prompts get the task's coordinator harness notes;
  - the coordinator launch in `task new` and `task run`, and in `mh up` once M1 item C lands, all through §3.3's helper;
  - `mh config show --task <task>`, new, for debugging.
- **Validation runs on the merged config,** so `.Models` follows the task's coordinator harness.

### 6.3 Profiles
A profile is a named set of role overrides in config:
```toml
[profiles.agy.roles.coordinator]
harness = "agy"
model   = "<agy model>"

[profiles.agy.roles.builder]
model = "<agy subagent model>"

[profiles.agy.roles.explorer]
model = "<agy subagent model>"

[profiles.agy.roles.reviewer]
harness = "claude-code"
model   = "opus"
```
- A profile holds only the keys §6.2 allows. Because models reset with the harness (§6.2), one can be as small as `[profiles.agy.roles.coordinator]` with `harness = "agy"`.
- **Each profile is validated at load,** merged over the config files, so a broken profile shows up before any task uses it. Profiles that `MH_SET` or `--set` add or change are checked too, but the other keys set there are left out, so an unrelated `--set` can't break a profile. Errors name `profiles.<name>.…` and where the key came from.
- **There's no default profile.** Tasks without one follow the config, as today.

### 6.4 Commands
- **`mh task new … [--profile <name>] [--role <role>.<key>=<value>]…`**
  - `--role` takes the keys of §6.2 and applies on top of the profile.
  - Everything is checked before anything is created (spec §6.3):
    - the profile exists;
    - each harness exists and can do what its role needs;
    - each subagent model passes the coordinator harness's rule.

    A failure exits 1 with nothing changed.
  - **A re-run of `task new`** on an existing task refuses a different `--profile` or `--role`, since roles are fixed at creation. The same values, or none, are fine. Only the flags given are compared, with what `task.toml` records.
  - When the task's reviewer runs in the same harness as its coordinator, `task new` prints a note that its reviews aren't independent.
- **`mh task show`** prints the recorded roles and profile. `--json` adds `roles` and `profile` keys and keeps every M0 key, and so does `mh task list --json`. Each is left out if nothing is recorded, as for unmanaged tasks.
- **`mh task run`** launches the recorded coordinator harness.
- **README:** profiles, `--profile`, `--role` and `config show --task`.

**Done when:**
- every `task.toml` writer round-trips schema 2;
- tests cover the layer's position, its key limits and its source;
- profile validation and `task new`'s checks are tested, including the refused re-run;
- `agent run`, `role` and the launch use the task's roles;
- schema 1 tasks read as `claude-code`.

## 7. The agy coordinator (item N)

### 7.1 Launch
`agy --no-server [--model <coordinator model> [--effort <effort>]] [launch_args…] -i '<initial prompt>'`

`mh task run --continue` ends it with `--conversation <id>` instead of `-i` and a prompt (§8.4).
- **`--no-server`** gives each window its own agy process, even if the user's agy settings share one server between windows. Otherwise `mh task stop`, which ends the process that the hooks ran under, could end every window (item O, A4).
- **`--effort` goes only with `--model`.** On its own, agy ignores it and only logs an error (A1). So with an empty model, the config's effort has no effect.
- `-i` starts an interactive session with an initial prompt. agy sends it only once the workspace is trusted (A1).
- The initial prompt is `/mh-new-task [source]` (§7.3).
- `harnesses.agy.launch_args` holds the permission mode and rules; mh adds none itself. The README recommends `--mode auto` and a `--settings` value with two `allow` rules, which last for the session and reach its subagents (A7):
  - **the review command,** `command(regex:mh\s+agent\s+run\s+reviewer\s+--brief\s+notes/[A-Za-z0-9._-]+\s+--out\s+notes/[A-Za-z0-9._-]+(\s+--resume)?)`;
  - **`mh role`,** `command(regex:mh\s+role\s+(coordinator|builder|explorer)(\s+--task\s+[A-Za-z0-9._-]+)?(\s+--step\s+[0-9]+)?(\s+--phase\s+[a-z-]+)?)`. M1's item I added `--phase`, which the coordinator uses at each phase change.

  The README has more rules by now, and matches spaces with `\x20+`, since `\s+` also lets a second command through after a line break (M2.5 §19, item AJ).

  The patterns have no plain spaces, so agy matches them against the whole command. With spaces it matches word by word, as a prefix, which lets `--set` through. A command the rules don't match isn't blocked: in Auto mode agy's own review checks it, and may approve it without asking.
- The runner and panes are as for Claude Code:
  - `MH_TASK` and `MH_TASK_DIR` in both panes;
  - `MH_ROLE=coordinator` in the agent pane.
- **The variables in `harnesses.agy.unset_env` (§10) are removed for agy only.** In tmux, the typed command starts with `env -u <name> …`: `tmux -e` can't remove a variable, and has no effect on a pane that's already open. The pane's shell keeps them, and it works in any shell. The foreground runner leaves them out of the environment it execs with.

### 7.2 Per-task agy files
agy has no `--plugin-dir`. A global plugin would carry one set of models for every task and go stale after each landing (M1 decision 11). So mh writes agy's customizations into the task folder, where agy reads them as the workspace's own:
```
<task>/.agents/
  agents/mh-builder.md          builder subagent, with its full prompt
  agents/mh-explorer.md         explorer subagent, with its full prompt
  skills/mh-new-task/SKILL.md   loads the coordinator prompt
  hooks.json                    runs mh's hooks (§8.1, item O), the gate hook included (M2 §8.2)
```
- **The agents** carry a `name`, a `description`, a `model` from `.Models` (§7.5) and a `tools` list.
  - **Their body is the full prompt** that `mh role builder` (or `explorer`) prints for the task without a step, but without the list of worktrees (M2 §8.1). Until M2 it was a stand-in that ran the `mh role …` command its brief started with.
  - **The `tools` list is required.** Without one, a custom agent has no shell and no file editing (A3). The builder gets `read_file`, `write_file`, `edit_file`, `run_command`, `manage_task` and `send_message`; the explorer gets `read_file`, `run_command` and `send_message`.
  - **The explorer is still read-only by its prompt,** as with Claude Code, because its shell can write files. It has no tool for writing files, so its harness notes tell it to write a notes file that the brief names with the shell (M2 §8.1).
  - `commandExecutionPolicy` is left out: no value made a difference in Auto mode (A4).
- **The skill** tells the agent to run `mh role coordinator` outside the sandbox, read the saved output to its end if it was cut, stop if the command fails, and follow the output as its instructions. Whatever follows `/mh-new-task` is the session's arguments.
- **`WriteTaskFiles` regenerates the files** when their content differs, atomically (M2 §8.1; until M2, `Prepare` did). They depend on the task's config, so every launch checks them, and so does `mh role coordinator` in the coordinator's session.
- **Never written:** `AGENTS.md`, `GEMINI.md`, `.agents/rules/`, or anything else agy reads as ambient instructions. Assembled prompts stay mh's only channel for context (spec §6.6); the skill file only points at `mh role`, and the agent files hold what `mh role` prints.
- **Only agy tasks get them.** They're written only for tasks whose coordinator runs in agy, and they move with the folder when it's archived.

### 7.3 Loading the coordinator prompt
- **With tool calls.** agy skills don't appear to splice a command's output into their text the way Claude Code's `!` block does. So the coordinator runs `mh role coordinator` itself, M0 §12.2's fallback. agy cuts the output and saves it to a file, so it takes a second call to read the rest (A2).
- **Skills load from the task folder and take arguments** (A2), so the plain-text launch prompt planned as a fallback isn't needed.
- **After `/clear`,** the user runs `/mh-new-task` again (A8). After `/compact`, mh tells the coordinator to load its instructions again (§8.3).

### 7.4 Harness notes (`prompts/harness/agy/`)
`coordinator.md`, `builder.md` and `explorer.md` mirror the Claude Code notes. They're the only place agy's tool names appear (M0 §11.4).
- **Arguments:** what follows `/mh-new-task`.
- **Sandbox:** every `mh` and git command runs with `BypassSandbox: true`. Builds and tests stay in the sandbox unless they need the network or a container.
- **Long output:** read the saved file when a command's output is cut.
- **Subagents:**
  - start builders as `mh-builder` and explorers as `mh-explorer`, never as another agent or with another model;
  - their models are set in those definitions;
  - reviews go only through `mh agent run`.
- **Workspace:** subagents work in the task's worktrees, never in a copy of a repository (A4).
- **Brief openings, parallel starts, and continuing a builder** with its findings file, as in the Claude Code notes.
- **Reviews:** run `mh agent run` as a background command, with a notification timeout above `roles.reviewer.timeout`, and act on it once its completion wakes you (A6). The command is written exactly as the playbook shows it, so that the user's rule matches (§7.1).
- **Front matter check:** what mh checks at the end of a turn, and how to fix it (item O).
- **Context resets:** what the user runs at a wave boundary (A8), and what the agent does when it finds its conversation replaced by a summary.

The user reviews the notes before item N lands, as in M0's step 4 and M1 §12.6.

### 7.5 Models
- The coordinator's `--model` gets the resolved model as written, in agy's naming.
- **Builder and explorer models** go into the agent files as written: `inherit`, `flash_lite`, `flash` or `pro`. mh rejects anything else, because agy drops an agent whose file names another model, `gemini-…` IDs included, without saying so (A3).
- **An empty model is written as `inherit`.** Both mean the coordinator's model. But when the file has no model, agy lets the coordinator pick one per call; with one, it doesn't.
- The Claude Code rule "never give the subagent tool a non-Claude model" stays in the Claude Code notes only.

### 7.6 Archive
Unchanged. `archive.toml` already lists the task's Claude Code transcript folders, which also hold the Claude Code reviewer's sessions. agy keeps its conversations in one folder that isn't named after the task (§8), so there's nothing per task to record.

### 7.7 Tests
- Unit tests for the argv and the generated files.
- Goldens for the coordinator, builder and explorer prompts with an agy coordinator.
- **An e2e launch test** on the private tmux socket with a stub `agy`, like M0's stub `claude`. It checks:
  - the typed command;
  - the panes' environment;
  - the `.agents/` files.

  `testutil.Env`'s guard already refuses a real `agy`.

**Done when:**
- the tests pass;
- probes A1–A9 are recorded in §16;
- the user has approved the harness notes;
- the exit run (§1) passes.

## 8. agy in the state layer (item O, after M1)

agy coordinators get the state tracking that M1 built for Claude Code: session records, claims, `mh task stop`, activity in `status`, the checks at the end of a turn, and the document history. The pipelines (M1 §8.3) and the registry (M1 §9) are shared. This section has what differs. The first plan expected a prompt-submit and a tool-use event; §16 lists what changed.

### 8.1 Hooks
`WriteTaskFiles` writes `<task>/.agents/hooks.json` with the other files (§7.2), so only agy tasks have hooks:

| agy event | Fires | Runs | Timeout |
|---|---|---|---|
| `SessionStart` | at the first prompt of a new conversation, also after `/clear` | `mh hook session-start agy` | 10 s |
| `PreInvocation` | before every model call | `mh hook model-call agy` | 10 s |
| `PreToolUse`, for `run_command` | before every shell command, also a subagent's | `mh hook pre-tool agy` | 10 s |
| `Stop` | at the end of a turn | `mh hook stop agy` | 30 s |

`PreToolUse` wraps its handlers in a group with a `matcher`, here `run_command`. The other events list them directly.

- **`mh hook <event> [<harness>]`:** without the second argument, the harness is `claude-code`, so the plugin's hooks didn't change.
- **A dialect per harness** in `internal/hook` reads the payload into mh's own fields, picks the pipeline, and writes the answer in the harness's format.
- **agy's payload:**
  - `rootConversationId` is the session. Without it, mh logs an error and does nothing, since each subagent would look like a session of its own.
  - A `conversationId` that differs from it is a subagent's, which mh leaves out.
  - `invocationNum` is 0 at a turn's first model call, and counts on after a block.
  - `lastUserInput` is the last prompt the user typed. It stays the same when background work wakes the agent.
  - `fullyIdle: true` means that no subagent runs. `false` can be a command or a subagent, so mh then doesn't know.
  - `toolCall.args.CommandLine` is the command that `PreToolUse` is about.
- **agy's answers:** `{"decision": "continue", "reason": "…"}` blocks, and `{"injectSteps": [{"systemMessage": {"systemMessage": "…"}}]}` adds context. To `PreToolUse`, mh answers `{"decision": "force_ask", "reason": "…"}` for a gated command, so that agy asks the user, and `{}` for any other.
- **The gate hook** (M2 §8.2) stands apart from the pipelines. It needs no session record or `rootConversationId`, answers for subagents and whatever `MH_ROLE` is, and records nothing.

### 8.2 Turns and conversations
- **A turn starts** at `invocationNum: 0`. Later calls of a turn return at once, before mh loads the config or takes a lock, unless the user typed something in mid-turn, or the record is missing or has no open turn.
- **No tool-use hook for the state.** `PreToolUse` runs only the gate hook (§8.1). M1's `post-tool` clears `permission`, which agy never shows, and catches a missed turn start, which the next `PreInvocation` does.
- **`USER_CANCELED` and `ERROR`** as a `Stop`'s `terminationReason` run `turn-aborted`. That's from agy's docs; no run has shown either.
- **`/resume` and `--conversation`** fire no `SessionStart`, so `model-call` also ends the sessions that this one replaces. The conversation takes the role from the other one in its process, whose record ends as `gone`.
- **A replaced conversation can wake up.** After `/clear`, background work of the old conversation still wakes it, in the same process. mh tells that from `/resume` by `lastUserInput`: the record keeps a SHA-256 of it (`last_input`), never the text. If the record has ended, another session of the process runs and the hash is the same, then:
  - `model-call` changes nothing, and adds one line saying that a newer conversation coordinates the task, so start nothing, change nothing and end the turn;
  - `stop` does nothing.

  Typing the very same prompt again right after `/resume` looks like a wake-up too. Any other prompt takes the role back.

### 8.3 Compaction
`/compact` shows as a `PreInvocation` and a `Stop` with `lastUserInput: "/compact"`. It isn't a turn, so there's no event and no check. Its `Stop` sets `reload` in the record, and the next turn's start tells the coordinator to run `mh role coordinator` again. Since item AJ (M2.5 §7), it also sets the number of subagents from its `fullyIdle`: 0, or unknown. Otherwise the number from before a turn that Esc ended, which had no `Stop`, would still count. An automatic compaction hasn't been seen, so the notes also tell the agent what to do when it finds a summary in place of its conversation.

### 8.4 Conversations
- **The harness interface** (§3.3) gets `NewTaskCommand`, `ContinueCommand`, `FindTranscript` and `Condense`. The harness-neutral half of M1's transcript reader is in `internal/transcript`.
- **Only sessions of the task's coordinator harness count** for `--continue` and `mh task transcript`. Someone can run Claude Code by hand in an agy task, and its session ID means nothing to agy.
- **`--continue`** reopens the last active recorded conversation in which the model has replied, without a prompt. mh checks that first, because agy opens an empty conversation for an ID it doesn't know. With none, it fails and names `mh task run`.
- **`mh task transcript`** reads `transcript_full.jsonl`, at the path the hooks recorded or else in agy's own folder. agy keeps the conversations of all folders together, so mh can't search them for the task's: without a record, only `--session` finds one. The shortened `transcript.jsonl` isn't read, since it writes tool arguments differently.

### 8.5 What agy doesn't report
- **Anything before the first prompt.** Until then, mh knows no running coordinator, also in a reopened conversation.
- **Esc.** `status` says `working` until the next turn ends, and a set `waiting` doesn't show as `needs-you`. The next prompt surfaces the coordinator's own edits from the interrupted turn as the user's.
- **The end of a session.** It's `stopped` if mh ended it, else `gone`, when mh next looks (M1 §9.3).
- **Permission prompts.** They never show as `needs-you`, since `status` doesn't change for them. During the coordinator's own, it says `working`. During a subagent's, after the coordinator's turn has ended, it says what it said before, such as `waiting-on-agents` or `idle`.

## 9. Changes to M1

Approved by the user on 2026-12-21, and recorded in M1 §21:
- **Order:** items K–N land before wave 2. E waits for them, and C waits for K.
- **C (`mh up`) and F (`task run`, `--continue`):** coordinator commands come from the task's interactive harness, through §3.3's helper, not from the `claudecode` package directly. F's `--continue` was Claude Code only until item O (§8.4).
- **E, F and D (hooks, sessions, transcript) were Claude Code only in M1.** Item O brought them to agy (§8). Until then, a task whose coordinator ran in agy had no hooks:
  - it had no session records, so `status` showed it as `unknown` (at first "stopped"; changed by the user on 2026-12-22), and `mh task run` fell back to M0's window check;
  - its front matter was checked whenever mh read it, as spec §6.8 says for harnesses without hooks. That still holds for any later harness without them.
- **H (status):** keeps the `roles` and `profile` keys that item M adds to `show --json`.
- **I (phase prompts):** the phase sections are harness-neutral. The `Stop` reminder works the same in agy since item O. The line after a compaction comes with the next prompt there (§8.3).
- **M1 §1 and §5:** `task.toml` becomes schema 2 with item M, and per-task overrides are no longer deferred to M3.
- **J (exit):** the reboot drill uses Claude Code tasks.

## 10. Config and CLI additions

```toml
[harnesses.agy]
launch_args = []                   # e.g. a permission mode (§7.1)
unset_env   = ["SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"]   # built in; any harness can have it

[harnesses.claude-code.headless]   # built in (§4)

[profiles.<name>.roles.<role>]     # §6.3
harness = "…"
model   = "…"
effort  = "…"
```

| Command | Change |
|---|---|
| `mh task new … [--profile <name>] [--role <role>.<key>=<value>]…` | new flags (§6.4) |
| `mh task show [--json]`, `mh task list --json` | recorded roles and profile (§6.4) |
| `mh task run` | launches the recorded coordinator harness (§6.4) |
| `mh config show --task <task>` | includes the task layer (§6.2) |
| `mh agent run`, `mh role` | use the task's roles (§6.2) |

`unset_env` lists the variables that mh removes wherever it starts the harness, for reviews and coordinators. A user's list replaces the built-in one, and `[]` removes nothing. Only agy has a default. Names starting with `MH_` are rejected, since mh's hooks need them.

The README-sync rule applies to every item.

## 11. Testing

M0's hermetic rules hold (M0 §14, `AGENTS.md`). In addition:
- **No test starts a real `claude` or `agy`.** Stubs print recorded output and log their arguments.
- **Probe recordings become fixtures** once real paths are removed.
- **Config tests** cover profiles, the task layer and the capability rules without reading the real config.

## 12. Work items

| | Item | Scope | Needs | Done when |
|---|---|---|---|---|
| K | Harness capabilities and one launch path | §3 | — | §3's list |
| L | Claude Code headless reviewer, and the agy trial | §4, §5; probes C1–C4 | K, for landing only | §4's list; the trial recorded |
| M | Per-task roles and profiles | §6 | K | §6's list |
| N | agy coordinator | §7; probes A1–A9 | K, L, M | §7's list, including the exit run |
| O | agy in the state layer | §8 | N; M1's F and I | in a real agy coordinator session, `session.started`, `turn.ended` and `phase.changed` appear in the event log, and broken front matter blocks one turn end |

**Issues** (created 2026-12-21, milestone "Harnesses"): K MAR-53, L MAR-54, M MAR-55, N MAR-56, O MAR-57.

**Relations** ("blocked by"), matching the Needs column:
- K, L, M and N block M1's E (MAR-47), so they land before wave 2;
- K blocks M1's C (MAR-45);
- M1's F (MAR-48) and I (MAR-51) block O;
- L is related to K rather than blocked by it, so its trial and probes can start at once; its adapter lands after K.

**Waves:**
- **Now, beside M1's wave 1:** K, plus L's trial and probes.
- **Then:** L's adapter, M, and M1's C, once K lands.
- **Then:** N.
- **Then:** M1's wave 2.
- **After M1's F and I:** O.

## 13. Probes

Each probe runs against the installed version on a private tmux server, as in M0 and M1, and every real run needs the user's go-ahead. The trial (§5) covers parts of A1, A4, A6 and A7 before any code exists.

| # | Item | Check |
|---|---|---|
| C1 | L | `claude -p --output-format json` with the prompt on stdin: the output fields on success and on failure, and whether `subtype: success` can come with `is_error: true` |
| C2 | L | `--resume <id>` in `-p` mode keeps the context; whether the reported session ID changes |
| C3 | L | Which flags refuse file edits while shell commands still run |
| C4 | L | `claude -p` started from an agy coordinator's shell, and from a Claude Code session's shell |
| A1 | N | `agy -i '<prompt>'` typed into a tmux pane in a new task folder: the trust prompt, then the prompt runs; the `MH_*` variables reach agy's shell |
| A2 | N | `.agents/` in a task folder that isn't a git repo: agents and skills load; how text after `/mh-new-task` reaches the agent |
| A3 | N | Which `model` values custom agents take, and whether a `tools` list can remove file editing |
| A4 | N | Subagents work in the shared workspace (the task's worktrees), not in a forked copy; how to ask for that if it isn't the default |
| A5 | N | Parallel subagents; messaging a finished subagent continues it with its context |
| A6 | N | A background command running 10 minutes or more wakes the coordinator when it ends |
| A7 | N | Which permission settings let `mh`, git and the repo's checks run without prompts, including anything the checks start, such as a container; whether `claude -p` gets network access and can write its own state |
| A8 | N | Resetting context (`/clear` or its equivalent), then `/mh-new-task` resumes; `/compact` |
| A9 | N | What a launch leaves outside the task folder, such as trust records or workspace entries in agy's config |
| O1 | O | Which hook events fire, with which payloads, for the coordinator and subagents: tool calls, background work, Esc, `/compact`, `/clear` |
| O2 | O | Blocking a turn end: whether `continue` works, how often, and the size limits of `reason` and `injectSteps` |
| O3 | O | `--conversation`, an unknown ID, `/resume`, and SIGTERM |
| O4 | O | Two agy windows at once: one process each, or a shared server; whether hooks and shell commands find the same agy process |

## 14. Risks

- **agy changes quickly.** Its changelog shows frequent behavior changes, including to subagents and hooks.
  - The probes record the version, and the README states it as the minimum.
  - agy-specific code and text stay in `internal/harness/agy` and the harness notes.
- **Subagents in a forked workspace** would commit outside mh's worktrees. The trial and probe A4 check this first, and the notes say where to work.
- **The prompts were tuned with Claude Code,** and agy may follow them differently. The trial, the goldens and the user's review of the notes are the checks.
- **agy's hooks report less than Claude Code's** (§8.5), so `status` can be behind, mostly after Esc. If an agy update breaks the hooks, its tasks show no running coordinator and `.mh/hooks.log` says why, unless agy no longer runs them at all. Until item O, agy tasks had no hooks and read as `unknown`.
- **A process per model call.** agy waits for the hook before each one. It took about 3 ms, and 11–13 ms at the start of a turn (§16). Since M2, there's also one per shell command, for the gate hook. It loads the whole config only for a push.
- **Ambient customizations.** The user's global agy rules and skills reach the coordinator, as `CLAUDE.md` files do for Claude Code. That's documented, not relied on.
- **Same-harness reviews.** A profile or the config can put a task's reviewer in its coordinator's harness. `task new` notes it but allows it, since that's the fallback when only one harness is installed.
- **Schema 2 and the installed mh.** Until the user reinstalls after item M lands, the old mh refuses tasks the new one created. The after-landing reminder covers this.
- **M1's critical path grows** by K, M and N before wave 2. That's the trade the user chose.

## 15. Decisions

Made by the user on 2026-12-21:
1. **Harnesses are chosen per task,** not by one global switch. This pulls spec §6.3's overrides forward: reviewer, builder and explorer from M3, and the coordinator from v3.3.
2. **K–N land before M1's wave 2;** agy's state-layer integration (O) comes after M1.
3. **The hand-run agy trial is part of item L.**
4. **The second interactive harness is agy** (spec §11, open question 2).

Approved with this design:

5. **Profiles** name a set of role overrides, so choosing agy is one flag rather than several `--role` flags.
6. **Per-task `.agents/` files** replace a global agy plugin. agy has no per-session plugin flag, and per-task files carry each task's models.
7. **One harness name per tool.** `claude-code` gains a headless table instead of a second harness named `claude`.
8. **Overrides are recorded as given, and fixed at creation.** The profile name is kept for display only.

## 16. Deviations and clarifications

Filled in during implementation, one entry per change, naming the item and the section, as in M1 §21. Probe and trial results go here too.

- **Item K (decided by the user):** the PATH warning is harness-neutral, since it applies to every interactive harness, so it no longer names `/mh:new-task`. It reads "mh is not on PATH, so the coordinator can't load its prompt" or "the coordinator will run <path>, not this mh (<self>)" (§3.3).
- **Item K:** the registry, the launch helper (`launch.Coordinator`) and the PATH warning live in `internal/launch`; `Launch` and `Interactive` are in `internal/harness`. The registry can't be in `harness`, because `claudecode` imports `harness` for `Launch`, which would be an import cycle. It isn't in `cli`, because `mh up` is its own package, `internal/up`, and can't import `cli`. `Submit` is the helper's `submit` parameter, not a field of `Launch` (§3.3).
- **Item L (decided by the user):** the Claude Code reviewer runs isolated: no MCP servers (`--strict-mcp-config`) and no auto-memory (`autoMemoryEnabled: false`). The user's `CLAUDE.md` files still load (§4, §14).
- **Item L (decided by the user):** `mh agent run coordinator` is refused by role, like the builder and explorer, and exits 2: "the coordinator runs interactively, not through mh agent run". It was refused with exit 1 only because `claude-code` had no headless table, so the built-in one would have made it start working. This changes M0 §13.3, where the check was the harness's, and the "(the coordinator's)" case in M0 §18's step 11 entry.
- **Item L (decided by the user):** when a run exits non-zero, the reason in `REVIEW FAILED: <reason>`, the run record and the `run.failed` event is `exit status N: <message>`. The message is the first non-blank line of the response, trimmed and cut to 200 characters. For an unknown model or an unreachable API, Claude Code puts its error message there (probe C1), but until this change mh gave the reason as just `exit status 1`. The log had a one-line hint for the unknown model and nothing for the unreachable API. It stays `exit status N` when the output has no response or can't be parsed, and for `text` output, whose first line may be part of a normal answer. Other reasons don't change. This changes M0 §13.3, step 8.
- **Item L:** probes C1–C3, and C4 from a Claude Code session, ran with Claude Code 2.1.355 on `haiku` at low effort (§13).
  - **C1:** on success, stdout is one JSON object with `result`, `session_id`, `subtype: success` and `usage`. An unknown model and an unreachable API both give `subtype: success` with `is_error: true` and exit 1, with the message in `result`. The unreachable API takes about 3 minutes to fail and prints nothing until then. An exceeded budget gives `subtype: error_max_budget_usd`, no `result`, and exit 1. No failure exited 0, so there's no `failed` path. An expired login, a usage limit and a failure midway through a run weren't tried. With verbose on, from the flag or from settings, stdout is an array; `"verbose":false` in `--settings` overrides a project's setting.
  - **C2:** `--resume` keeps the context and the session ID. An unknown ID exits 1 with an empty stdout.
  - **C3:** `--tools`, `--disallowedTools` and `dontAsk` with `--allowedTools` each refuse file edits, including a subagent's, while tests and compound commands run. The adapter combines the first and the last. `dontAsk` alone still lets subagents start, and a review could end before a background one does. A shell command could still write a file outside the working folder.
  - **C4:** a run and its resume work with every `CLAUDE*` variable of the parent session kept, and the nested session is saved under its own ID. So the engine drops no variables. C4 ran before `dontAsk` and `"verbose":false` were added to the flags.
  - The effect of `autoMemoryEnabled: false` wasn't tested; Claude Code accepts the setting.
- **Item L:** the real check (§4, "Done when") ran the built-in reviewer with Claude Code 2.1.355 on `opus` at high effort, through `mh agent run` from a Claude Code session's shell with its `CLAUDE*` variables kept. It took two runs, a review and its `--resume`, on a small Python repo.
  - **The planted bug:** a new "at least N" option compared with `>` instead of `>=`, and the commit's own tests passed. The brief gave the commit and the intended behavior, and didn't mention a bug. The review reported it as its one high finding, and the missing boundary test as a medium one. The findings started at `## Summary`.
  - **The tamper warning:** a tracked file edited during the second run gave `WARNING: HEAD or status changed during the run in: words`. The first run, with no edit, gave no warning. The reviewer also noticed the edit itself and reported it as a low finding.
  - **`--resume`:** after a commit that fixed the bug, the second run kept the session ID and dropped the fixed findings. It kept the one the brief said was still open.
  - The final flags work nested in a Claude Code session, which C4 had tested only with the earlier ones. Neither run had a permission denial.
- **Item L:** the agy trial (§5) ran on 2026-12-21 with agy 1.6.1, its coordinator on `gemini-4-neon-high`, and the prompts as printed for a Claude Code coordinator (mh 02a1c87). It was one small task: a new option in a small Python repo, with one builder step, a step review and a final review, both clean. So it shows what can happen, not what usually does. Below, everything was observed unless it's marked as inferred, untried, or from agy's own text (its changelog and tool descriptions).
  - **The sandbox hid mh's config and the main checkouts.** agy runs commands in a sandbox that hides files outside the workspace, which was the task folder. The first `mh role` failed because it couldn't read the config. The first git command failed because a worktree's `.git` points into the main checkout. Both worked when rerun with `BypassSandbox: true`. The builder then hit the same two failures. The tests ran fine inside.
  - **With the normal config, the first `mh role coordinator` would go wrong silently (inferred).** The trial got a clear error only because `MH_CONFIG` was set. agy's changelog says the sandbox also hides `~/.config`. Outside agy, with no config to be found, `mh role coordinator` exits 0 and prints a full prompt with the default folders, saying that mh found no task. Only a warning on stderr hints at the cause.
  - **The coordinator prompt was cut.** agy showed about 10,000 characters of its 21.9 KB and saved the rest to a file, which the coordinator then read. The builder's 4.5 KB prompt arrived whole.
  - **Claude models aren't available to subagents.** The tool's `Model` is a fixed list: `inherit`, three tiers (`flash_lite`, `flash`, `pro`) and named Gemini models. The prompt asked for `opus`. agy used `inherit` and didn't say so.
  - **Permissions.** agy was in Auto mode, which its changelog calls the default. File edits and sandboxed commands ran without asking. agy's own reviewer first checks commands that leave the sandbox. Those took 4–23 s, and it approved all but one, including git's fetch, rebase and commit. **The exception was the first `mh agent run reviewer`, which waited for the user.** Its prompt described a permission mode the command didn't use; agy probably read the user's mh config instead of the scratch one (inferred).
  - **"Always allow"** on that prompt saved a `command(mh)` rule in agy's global settings. The second review then ran with no check and no prompt. The rule is permanent and covers every `mh` command in every folder, including `mh task delete`.
  - **The builder** was started with `invoke_subagent`, `Workspace: "inherit"` and `Model: "inherit"`. It ran on the coordinator's model, committed in the task's worktree, and reported with `send_message`, which woke the coordinator.
  - **The flow held.** agy wrote the three task files, stopped for design approval before starting a builder, kept `progress.md` current around each hand-off, ran both reviews, and stopped again before pushing. That took about 12 minutes and at least 36 model calls. There's no Claude Code run of the same task to compare with.
- **Item L, C4 from agy:** `claude -p` worked from an agy coordinator's shell, both times through `mh agent run`: exit 0, no permission denials, and findings starting at `## Summary`. Both runs were outside agy's sandbox. Inside it they'd probably fail, since agy's tool description says it has no network (inferred). The `CLAUDE*` variables weren't recorded, but the trial's launcher had unset them, so an agy started from a Claude Code session isn't covered. Neither is `--resume`.
- **Item L, recommendations for item N (§7):** none is decided, and the ones that change §7 need the user's approval.
  1. **Run `mh` and git with `BypassSandbox: true` from the first call,** since both failed without it in both agents. The harness notes (§7.4) arrive too late for the first call, so the skill and the agent files (§7.2) and the plain-text fallback (§7.3) must say it for `mh role`. The notes then say it for every `mh` and git command, and leave builds and tests in the sandbox. Untried: a sandbox rule that exposes mh's config and the main checkouts, which would avoid the checks. git would also need to write there.
  2. **Tell the coordinator to read the whole prompt (§7.3).** "One tool call" doesn't hold at 10,000 characters. The skill should say that when the output is cut, the agent reads the saved file in full before acting.
  3. **Take builder and explorer models from what agy accepts (§7.5),** and reject others at launch, because agy dropped `opus` without a word. The coordinator prompt's facts name these models too, so they need the same values.
  4. **Plan for the first review's permission prompt (§7.1),** since a review otherwise waits until the user answers or saves a rule. `command(mh)` works but is too broad. `command(mh agent run)` and `command(mh role)` are untried; agy's tool description suggests rules match by prefix. The README should give the rule for the user to add, and mh shouldn't edit agy's settings.
  5. **Pass the mode explicitly in `launch_args` (§7.1).** Auto was enough, but it was only the default, and a saved mode could replace it. `--mode auto` is from the changelog, untried.
  6. **Harness notes (§7.4):**
     - Start subagents with `Workspace: "inherit"`, never `branch` or `share`. `inherit` committed in the task's worktree; the tool description says the others make copies.
     - Leave the model to the agent definition. Check first that its `model` wins over the tool's default, which is untested.
     - Start reviews with `run_command` and `WaitMsBeforeAsync: 500`, then keep working or end the turn, without polling. The completion message woke the coordinator both times.
     - Set `NotificationTimeoutSeconds` above the reviewer's timeout, 30 minutes by default. agy chose 900 s; what happens at that limit wasn't seen.
     - Builders report to the coordinator with `send_message`.
- **Item L, item N's probes after the trial (§13):** five are partly answered, and all still need their own run.
  - **A1:** `MH_CONFIG`, `MH_TASK` and `MH_ROLE` reached agy's shell, and `MH_CONFIG` the builder's. agy ran its own server; a shared one wasn't tried. Open: `agy -i`, and the trust prompt, which wasn't recorded.
  - **A4:** with `Workspace: "inherit"`, which the tool description calls the default, a subagent works in the task's worktree. Open: agents defined in `.agents/`, and several worktrees.
  - **A6:** a finished background command wakes the coordinator, but both reviews took 9 s. Open: a wait of 10 minutes or more.
  - **A7:** Auto mode let git and the checks run without prompts, and `mh` too except for the first review. `claude -p` had network access and saved its session, outside the sandbox. Open: checks that start a container or need the network.
  - **A9:** agy added the task folder to its trusted workspaces and kept its conversations and logs in its own folder. The reviews left Claude Code transcripts, as usual. Open: what a launch through mh leaves.
  - **Not covered at all:** `.agents/` agents and skills (A2, A3); parallel subagents and continuing a finished one (A5); context resets (A8). Nor were review fixes, explorers, landing, larger tasks or other models.
  - **Model names:** `agy -p` accepted `--model gemini-4-neon-high`, with and without `--effort high`, and `--model gemini-4-neon --effort high`. All three ran `gemini-4-neon-high`, so this doesn't show whether `--effort` does anything. The trial passed no model flags, and agy chose Gemini Neon High: every recorded coordinator and builder call ran on `gemini-4-neon-high`, and none on `gemini-4-neon-low`. But 36 of agy's 72 model requests, some of them its own command checks, don't record their model, so what runs on `gemini-4-neon-low` is still unknown.
- **Item L, open suggestions for any harness:** the trial raised two points that aren't specific to agy. Item N decided the second (D3 below); the first is open.
  - **A bare approval of a design with an open question.** agy asked its question and asked for approval in one message. The user answered only "Approved, go ahead.", and agy took its own recommendation as the answer. The prompts say not to guess the user's decisions, but not what such an approval means. The approval section could say either that it accepts the recommendation or that the question stays open.
  - **`mh role` when `$MH_TASK` matches no task.** `mh role coordinator` exits 0 and prints the no-task prompt, while `mh role builder --task` with an unknown task fails. Failing in the first case too would expose a hidden config, whatever the prompt says.
- **Item M (decided by the user, 2026-12-21):** a model never carries over to another harness. When role overrides change a role's harness without giving a model, the models chosen for the old harness are replaced by the new harness's default, which is part of its capability entry. Before, switching only the harness would have run `agy --model opus` (§3.2, §6.2).
- **Item M (decided by the user, 2026-12-21):** an empty coordinator model is valid and means the harness's own default. agy's model rule accepts an empty builder or explorer model too, and then leaves `model` out of the agent file; item N implements that (§3.2).
- **Item M:** profiles, including ones that `MH_SET` or `--set` add or change, are validated over the config files only, without the other `MH_SET` and `--set` keys. They aren't validated at all while the config files' own roles are invalid, since that would repeat the same errors for each profile (§6.3).
- **Item M:** the harness that `task new` records counts as a role override even when it came from `MH_SET` or `--set`. So `task new --set roles.coordinator.harness=X` launches with X's default models from the start, as a later `task run` does, and not with the models the config or a profile chose for another harness. The reviewer's harness from `MH_SET` or `--set` likewise drops a reviewer model that only the profile gives, unless the profile gives the reviewer's harness too. That harness isn't recorded then either. A model from `--role` is always kept, and recorded with that harness (§6.1, §6.2).
- **Item M (decided by the user, 2026-12-21):** when a new task's overrides set `reviewer.model`, `task new` also records `reviewer.harness`, even if nothing set it. Before, a later change to the config's reviewer harness would have run the recorded model in the new harness (§6.1).
- **Item N (decided by the user, 2026-12-21),** with the design:
  - **D1:** agy runs every `mh` and git command outside its sandbox, from the first call. The alternative was sandbox rules that open mh's config and the main checkouts. But git writes to each main checkout's `.git`, so any sandboxed command could then plant a git hook that later runs outside the sandbox (§7.4).
  - **D2:** the README recommends session rules in `launch_args`, with a regex for the review command, rather than a saved `command(mh)` rule. A `command(mh agent run)` rule would be too broad: it matches by prefix, and `--set` works on every mh command, so it would let a review start any program (§7.1).
  - **D3:** `mh role` exits 1 when `$MH_TASK` matches no task, for every harness, with a hint that a sandbox may hide mh's config. Before, it warned and printed a prompt for no task, which an agent would follow. This changes M0 §18's step 6 decision. With `$MH_TASK` unset, nothing changes.
  - **D4:** mh rejects builder and explorer models that agy can't run. This narrows §3.2, which let any value through (§7.5).
- **Item N (decided by the user, 2026-12-22),** after the probes:
  - **Agent files get a `tools` list,** and no `commandExecutionPolicy` (§7.2).
  - **The accepted subagent models** are `inherit`, `flash_lite`, `flash`, `pro` and empty. The first version also took `gemini-…` names (§3.2, §7.5).
  - **An empty model is written as `inherit`.** This changes item M's decision that it leaves `model` out of the agent file (§7.5).
  - **`--effort` is passed only with a model** (§7.1).
  - **The recommended rules** are whole-line regexes, written with `\s+` instead of spaces. The README says that they block nothing. An `ask` rule could force a prompt for `--set`, but it only works for an exact position in the command, so the README doesn't recommend one (§7.1).
  - **The notes** say that the user runs `/mh-new-task` after `/compact` too, and that containers need `BypassSandbox: true` (§7.4).
- **Item N:** the template data gets `.Reviewer.Timeout`, from `roles.reviewer.timeout`, for the harness notes. This adds to M0 §11.3's `.Reviewer`. The coordinator's facts say "the harness's default" for an empty subagent model.
- **Item N:** probes A1–A9 ran on 2026-12-21 and 22 with agy 1.6.2, in four interactive sessions, all in Auto mode, and one real Claude Code review through `mh agent run` (§13). The `.agents/` files were written by hand. Everything below was observed unless it's marked otherwise.
  - **A1, launch:** every new task folder gets the trust prompt, even below a folder that's already trusted, and the `-i` prompt runs once it's answered. The `MH_*` variables reach the shells of the coordinator and its subagents. `--effort high` without `--model` only logs an error; `--model gemini-4-neon --effort low` ran on `gemini-4-neon-low`.
  - **A2, `.agents/`:** agents and the skill load from a task folder that isn't a git repo, and an agent file edited during a session is picked up. The agent sees the typed `/mh-new-task` line with its arguments. Following the skill, it ran `mh role coordinator` outside the sandbox first, and then read the cut output's file to the end.
  - **A3, agent files:** `inherit` or no `model` gives the coordinator's model, and `flash_lite`, `flash` and `pro` work. A file with a `gemini-…` name or `opus` was dropped without an error. The call's own model argument works only when the file has no `model`. Without a `tools` list, the builder had no shell and no file editing. The explorer's list removes the file-writing tools, but its shell still created a file. Both the builder without a list and the explorer, whose list names no MCP tools, still had the user's MCP tools. agy's changelog names an `inheritMcp` field, which wasn't tried.
  - **A4, workspace:** with `Workspace: "inherit"`, subagents from `.agents/` committed in the task's own worktrees, in several at once. `off`, `auto`, `eager` and `sandbox` as `commandExecutionPolicy` all behaved the same.
  - **A5, several subagents:** two started in one turn ran in parallel, and each report woke the coordinator. A finished one that got a message still had its context.
  - **A6, long commands:** an 11-minute background command woke the coordinator when it ended, without polling. When `NotificationTimeoutSeconds` runs out first, agy is told that the command is still running, and its end wakes agy again. 2147483647 was accepted.
  - **A7, permissions:** `--settings` takes `permissions` for one session, passes them on to subagents, and saves nothing. The review rule let the review through with and without `--resume`. It didn't match `--set`, a redirect, a chained command or a `cd … &&` prefix. Those went to agy's review, which approved every harmless `--set` that reached it and asked about two of the others. The Claude Code review ran without a prompt, had network access and saved its session. `podman run` failed in the sandbox and worked outside it.
  - **A8, context resets:** after `/clear` and `/mh-new-task`, the coordinator resumed from the task files and waited at the open decision, and the session's rules still applied. `/compact` kept the task's state but only a summary of the coordinator prompt.
  - **A9, traces:** outside the task folder, a launch adds the folder to agy's trusted workspaces, and leaves the conversation, its logs and cache entries in agy's own folder. agy itself wrote nothing in the task folder. Only agy's and Claude Code's own folders were compared.
  - **Not tried, here or in the exit run below:** modes other than Auto; a `--set` that replaces the reviewer's command; the `mh role` rule for an explorer; `/mh-new-task` after `/compact`; a real review of 10 minutes or more; Docker; and a source with control characters.
- **Item N:** the exit run (§1) passed on 2026-12-22 with agy 1.6.3 and Claude Code 2.1.357, using a build of this item and the README's agy profile and `launch_args` as written. It was one small bug fix in a small Python repo, with one builder step. The user approved the design, and the run ended when agy asked for approval to land. It's one run, so it shows that the flow works, not how reliably.
  - **The flow:** `mh task new --profile agy` started agy, and the source arrived with its single and double quotes intact. The coordinator wrote the three task files and waited. It started the builder only after "approved, go ahead". An `mh-builder` subagent made the commit in the task's worktree and reported with `send_message`. The step review and the final review ran in the background, and each one's end woke the coordinator, without polling.
  - **The reviews** were real Claude Code runs on Opus, of 10 and 12 seconds, for a change of about 40 lines. Both read the whole repo, ran the tests and tried their own inputs. They had no findings. The final one noticed a wrong statement in `design.md`, which the coordinator corrected.
  - **The rules worked.** `mh role coordinator`, `mh role builder --task … --step 1` and both reviews ran without agy's safety review. The other 14 commands outside the sandbox were all reviewed and approved. In the probes, without the rules, `mh role` was reviewed too. No command asked the user for permission, and the reviews didn't use `--resume`.
  - **The harness notes were followed:** every `mh` and git command ran outside the sandbox from the first call, the tests ran inside it, and the coordinator read its cut prompt to the end.
  - **Where the coordinator strayed,** without effect: it tried `mh status`, which doesn't exist, its builder brief repeated rules that builders already get from mh, and it rebased after the step review before recording the result in `progress.md`.
  - **A misleading line in agy's log:** with `--model gemini-4-neon --effort high`, it says at startup that `--effort` isn't supported for that model. Moments later the name resolved to `gemini-4-neon-high`, which is also agy's default. The probe on 1.6.2 logged the same line and still ran at the low effort it asked for.
  - **Traces:** the only change to agy's settings was the task folder in its trusted workspaces.
  - **A Claude Code task in the same config** shows `agy` as its reviewer in `mh config show --task`.
  - **Agent files on 1.6.3:** `agy agents` still leaves out the files that name a `gemini-…` model, as on 1.6.2 (A3).
- **Item O (decided by the user, 2026-12-24, with the design):** these change §8's first plan:
  - **C1:** a turn's start comes from `PreInvocation`, which fires before every model call. agy has no prompt-submit event, though §8 named one.
  - **C2:** there's no tool-use hook (§8.2). It would have added a process per tool call and recorded nothing more.
  - **C3:** turns that end in `USER_CANCELED` or `ERROR` run `turn-aborted`, so mh never keeps an interrupted turn going.
  - **C4:** `--continue` and `mh task transcript` consider only sessions of the task's coordinator harness, for Claude Code tasks too (§8.4).
  - **Without a recorded conversation, `--continue` fails** and names `mh task run`. `agy --continue` takes the folder's last conversation, which can be a review, and starts an empty one if there's none.
  - **A reopened conversation isn't known to run until the first prompt,** since no hook fires before it. The alternative was to send `/mh-new-task`, which starts a turn that the user didn't ask for.
- **Item O (decided by the user, 2026-12-24, after the probes):**
  - **A1:** a turn starts at `invocationNum: 0`, not when the record has no open turn. Esc runs no hook, so the record's turn stays open after it (§8.2, §8.5).
  - **A2:** a conversation that `/clear` replaced doesn't take the role back when its background work wakes it (§8.2).
  - **A3:** after `/compact`, the coordinator is told to load its instructions again, and the notes no longer ask the user to run `/mh-new-task` (§8.3). This changes item N's decision about the notes.
  - **A4:** mh starts agy with `--no-server` (§7.1). agy has had the flag since 1.6.0, by its changelog, so the minimum version didn't change.
- **Item O:** details of §8 that the design left open:
  - The "replaced" line comes with every model call of the wake-up, not only its first, and is left out if the newer conversation isn't the coordinator.
  - A prompt typed in mid-turn updates `last_input`, so that a later wake-up isn't taken for `/resume`. Edits aren't surfaced then.
  - A wake-up after `/compact` is a normal turn, though it repeats `/compact` as `lastUserInput`.
  - `mh task transcript --session` with an ID that the task's harness doesn't find looks in Claude Code too, as before.
- **Item O, known limit:** if `/clear` and the new conversation's first prompt come while git looks for the user's edits for the old one's wake-up, those edits reach neither conversation. `mh task diff --since <rev>` still shows them. Closing the gap would mean holding the session lock while git runs.
- **Item O:** probes O1–O4 ran on 2026-12-24 with agy 1.6.4 on `gemini-4-neon` at low effort, in six launches (§13). Their hooks ran a recorder, not mh. The recorded payloads, with private data replaced, are the tests' fixtures. Everything below was observed unless it's marked otherwise.
  - **O1, events:** `SessionStart` fires with a new conversation's first prompt, about 20 ms before the first `PreInvocation`, and for each subagent. `/clear` gives a new conversation ID; `/compact`, `/resume` and `--conversation` keep it and fire no `SessionStart`. Subagents fire all three events with their own `conversationId`, and with `MH_ROLE=coordinator` in the environment.
  - **O1, the end of a turn:** `Stop` fires with `fullyIdle: false` while a command or subagent runs, and their end starts a new turn. If a subagent ends after the coordinator's last `Stop`, no further one follows. Esc fired nothing, in two tries. `/exit` and SIGTERM fire nothing either.
  - **O1, `/clear` with work running:** the old conversation woke in the same process when its background command ended.
  - **O2:** `continue` works 10 times per turn, and the 11th is ignored. The next `Stop` has `continuationActive: true`. 12,000 characters arrived whole in both fields. An `injectSteps` text of 60,000 was cut to about 49,000. So M1's limit of 9,000 bytes stays.
  - **O3:** an unknown ID opens an empty conversation with a warning. SIGTERM ended agy in about 0.2 s, with exit code 0 and the terminal restored, also in mid-turn.
  - **O4:** each window had its own process, which was the parent of its hooks and the closest non-shell ancestor of shell commands outside the sandbox. In the sandbox, a command can't see it. The hooks run outside the sandbox with the `MH_*` variables, and in `.agents/`, not the task folder. A shared server is an agy setting, off by default.
  - **`hooks.json` is read again during a session:** an edit applied to the next turn. A session that started without the file wasn't tried.
  - **Transcripts:** the payload names `transcript_full.jsonl`. The shortened file next to it cuts long texts and writes each tool argument as JSON in a string.
- **Item O:** the real check ran on 2026-12-24 with agy 1.6.4 on `gemini-4-neon` at low effort, and a build of this item. It was one scratch task without real work, in three launches: `mh task new`, a second agy started by hand, and `mh task run --continue`. Everything checked worked at the first try. Each case ran once or twice, so this shows that it works, not how reliably.
  - **The end of a turn:** invalid front matter kept the turn going once with the errors, and the agent fixed it. Told to leave it broken, its second try ended the turn. A phase change without its instructions was blocked once, with the instructions inline.
  - **`status`** went from `working` to `idle`, and to `stopped` after `mh task stop`. With `waiting` set, a stopped task reads `needs-you`, as in M1 §11.1. At a real permission prompt it said `working`.
  - **`--continue`** reopened the conversation with its context and the role. `mh task transcript` showed prompts, replies, a subagent dispatch and the compaction.
  - **`--no-server`** worked alone and with `--conversation`. What it does while a shared server is on wasn't tried.
  - **An extra session** got its notice through `SessionStart` before its first reply, and repeated it word for word.
  - **A replaced conversation** woke after `/clear` with an instruction to edit `progress.md` and start another command. It got the "replaced" line, did neither, and ended its turn. The new one kept the role. `/resume` and a new prompt gave the role back to the old one.
  - **After `/compact`,** the next prompt carried the reload line, together with a user edit to `task.md`, and the agent ran `mh role coordinator` first.
  - **The cost of `model-call`,** process start included, on a Linux desktop: 11–13 ms for a turn's first call, 18 ms with a surfaced edit, and 2.4–3.1 ms for later ones. `stop` mostly took 11–21 ms, and 30 ms with a phase's instructions.
  - **Outside Auto mode:** in the mode that agy's status line shows no name for, reached with Shift+Tab, one `run_command` call with `BypassSandbox`, which the harness notes tell the coordinator to use, was rejected as invalid. The agent repeated it without the argument, and the command ran after agy asked for permission. `mh` and git weren't tried there, and plan and accept-edits modes weren't tried at all. mh itself sets no mode; the README says to use `--mode auto`.
  - **Not tried:** automatic compaction, an API error, and a real review.
- **MAR-82 (decided by the user, 2026-12-25): mh removes the SSH variables from agy's environment** (§4, §7.1, §10). mh used to pass its environment on unchanged. With an SSH variable set, often a stale one from tmux, agy skipped the keyring that had its login, and reviews failed after 60 seconds at a login prompt that nobody could answer.
  - **Coordinators too,** not only reviews. For one that's really used over SSH, agy's login may then try to open a browser on the remote machine, and copying may go to that machine's clipboard. That's inferred from agy's changelog, not tested.
  - **A config key,** not a fixed list in the code, so that a later agy with other SSH checks doesn't need a new mh. `SSH_AUTH_SOCK` isn't in the list, so git over SSH keeps working.
  - **What agy starts inherits its environment,** so reviews started by an agy coordinator don't get the variables either, whichever harness they run in.
  - **A shell alias or function named `agy`** is bypassed in the tmux pane, because `env` runs the program on `PATH`.
- **MAR-82, probes:** run on 2026-12-25 with agy 1.6.4 and `agy login --status`, which starts no login. All but the last ran in a throwaway `HOME` with an unreachable keyring.
  - **No SSH variable:** agy tries the keyring. When it's unreachable, it logs `falling back to file`. The file is `~/.gemini/antigravity-cli/antigravity-oauth-token`.
  - **Any one of `SSH_CONNECTION`, `SSH_CLIENT` and `SSH_TTY`** makes it skip the keyring. An empty `SSH_CONNECTION` counts as unset.
  - **`AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1`** makes it skip the keyring too; `0` or empty counts as unset. mh passes it on, for logins that are in the file.
  - **With a real login in the keyring,** agy was signed in with the SSH variables empty, and `not signed in` with `SSH_CONNECTION` set.
  - **Not tried:** loading a real login from the file, and a keyring that works but has no login while the file has one. For the second, `AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1` and `unset_env = []` are the ways out.
