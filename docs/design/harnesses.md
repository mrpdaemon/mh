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
  - `agy`: any non-empty value, passed through as written. Item N may tighten this after probe A3.

  `Loaded.Models` comes from that rule. `.Models` in the prompts (M0 §11.3) already means "as the coordinator's harness names it".
- The capability table and the model rules live in `config`, so validation never imports the harness packages.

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

`adapters/claude-code.toml` adds a built-in headless table to `claude-code`. The shape below is a starting point; probes C1–C4 (§13) settle the flags.

```toml
[harnesses.claude-code.headless]
argv = [
  "claude", "-p", "--output-format", "json", "@model", "@effort", "@resume",
  # read-only flags from probe C3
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

- **Read-only** works as it does for agy (M0 §18, step 12): the harness refuses its file-editing tools for the run, while shell commands still run, so the reviewer can run tests. A shell command can still write, so the tamper check stays the backstop.
- **Failure detection.** Probe C1 may show that a failed run can report `subtype: success` with `is_error: true`. If so, the output schema gains an optional `failed` path, naming a boolean that marks the run as failed.
- **The prompt goes through stdin,** so there's no argument size limit.
- **Nested runs.** Probe C4 may show that `claude -p` refuses or misbehaves when started from inside a Claude Code session. If so, the engine drops the variables that cause it from the harness's environment.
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
- **The coordinator's harness is always recorded** (spec §6.8), because `task run` depends on it, and later so do resuming and transcripts. Every other key appears only if a profile or `--role` set it.
- **Values are recorded as given.** An alias stays an alias, so a change to `[models]` still reaches the task. A later edit to the profile doesn't.
- **Schema 1 tasks** (made by M0 and M1) read as a `claude-code` coordinator with no overrides. The first write to one, such as an `add-worktree`, upgrades it to schema 2 and records `claude-code`.
- **An older mh refuses schema 2** (M0 §9.1). That's the point: otherwise it would silently ignore the overrides.

### 6.2 The task layer
- **Two-pass load** (spec §8): a command finds its task with the normal config, then loads again with the task's `[roles]` as a layer.
  - The layer sits after `config.d` and before `MH_SET` and `--set` (spec §6.1), so a one-off `--set` still wins.
  - Its source in `mh config show` is `task <full name>`.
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
- A profile holds only the keys §6.2 allows.
- **Each profile is validated at load,** merged over the base config, so a broken profile shows up before any task uses it. Errors name `profiles.<name>.…`.
- **There's no default profile.** Tasks without one follow the config, as today.

### 6.4 Commands
- **`mh task new … [--profile <name>] [--role <role>.<key>=<value>]…`**
  - `--role` takes the keys of §6.2 and applies on top of the profile.
  - Everything is checked before anything is created (spec §6.3):
    - the profile exists;
    - each harness exists and can do what its role needs;
    - each subagent model passes the coordinator harness's rule.

    A failure exits 1 with nothing changed.
  - **A re-run of `task new`** on an existing task refuses a different `--profile` or `--role`, since roles are fixed at creation. The same values, or none, are fine.
  - When the task's reviewer runs in the same harness as its coordinator, `task new` prints a note that its reviews aren't independent.
- **`mh task show`** prints the recorded roles and profile. `--json` adds `roles` and `profile` keys and keeps every M0 key.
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
`agy [--model <coordinator model>] [--effort <effort>] [launch_args…] -i '<initial prompt>'`
- `-i` starts an interactive session with an initial prompt. agy sends it only once the workspace is trusted (A1).
- The initial prompt is `/mh-new-task [source]` (§7.3).
- `harnesses.agy.launch_args` holds the permission mode. The README recommends whatever probe A7 shows lets `mh`, git and the repo's checks run.
- The runner and panes are as for Claude Code:
  - `MH_TASK` and `MH_TASK_DIR` in both panes;
  - `MH_ROLE=coordinator` in the agent pane.

### 7.2 Per-task agy files
agy has no `--plugin-dir`. A global plugin would carry one set of models for every task and go stale after each landing (M1 decision 11). So mh writes agy's customizations into the task folder, where agy reads them as the workspace's own:
```
<task>/.agents/
  agents/mh-builder.md          builder subagent
  agents/mh-explorer.md         explorer subagent
  skills/mh-new-task/SKILL.md   loads the coordinator prompt
```
- **The agents** carry a `name`, a `description`, and a `model` from `.Models`.
  - **Their body is M0's stand-in:** the brief starts with an `mh role builder` (or `explorer`) command; run it first and follow its output.
  - **The explorer is read-only by its prompt,** as with Claude Code. Probe A3 may show that a `tools` list can remove file editing while keeping the shell. If so, the explorer gets one, and the harness notes stop naming a notes file in explorer briefs.
- **The skill** tells the agent to run `mh role coordinator` and follow its output as its instructions, and that whatever follows the command is the session's arguments.
- **`Prepare` regenerates the files** when their content differs, atomically, as it does for the Claude Code plugin (M0 §18, step 9). They depend on the task's config, so every launch checks them.
- **Never written:** `AGENTS.md`, `GEMINI.md`, `.agents/rules/`, or anything else agy reads as ambient instructions. Assembled prompts stay mh's only channel for context (spec §6.6); the agent and skill files only point at `mh role`.
- **Only agy tasks get them.** They're written only for tasks whose coordinator runs in agy, and they move with the folder when it's archived.

### 7.3 Loading the coordinator prompt
- **One tool call.** agy skills don't appear to splice a command's output into their text the way Claude Code's `!` block does. So the coordinator loads its prompt with one tool call, M0 §12.2's fallback.
- **Fallback.** If skills can't take arguments, or don't load from the task folder (A2), the launch prompt becomes plain text: "Run `mh role coordinator` and follow its output. Arguments: <source>".
- **After a context reset,** the user runs `/mh-new-task` again (A8).

### 7.4 Harness notes (`prompts/harness/agy/`)
`coordinator.md`, `builder.md` and `explorer.md` mirror the Claude Code notes. They're the only place agy's tool names appear (M0 §11.4).
- **Arguments:** what follows `/mh-new-task`.
- **Subagents:**
  - start builders as `mh-builder` and explorers as `mh-explorer`, never as another agent or with another model;
  - their models are set in those definitions;
  - reviews go only through `mh agent run`.
- **Workspace:** subagents work in the task's worktrees, never in a copy of a repository (A4).
- **Brief openings, parallel starts, and continuing a builder** with its findings file, as in the Claude Code notes.
- **Reviews:** run `mh agent run` as a background command, keep working, and act on it once its completion wakes you (A6).
- **Context resets:** what the user runs at a wave boundary (A8).

The user reviews the notes before item N lands, as in M0's step 4 and M1 §12.6.

### 7.5 Models
- The coordinator's `--model` gets the resolved model as written, in agy's naming.
- **Builder and explorer models** go into the agent files as written.
  - Probe A3 finds which values agy accepts: tiers such as `pro` and `flash`, `inherit`, or model IDs.
  - Validation may then reject values that can't work.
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

agy's hooks can live in `.agents/hooks.json`, so only task folders get them. They cover four of M1's six events: `SessionStart`, `UserPromptSubmit`, `Stop` and `PostToolUse`. There's no `SessionEnd` or `Notification`.

Item O:
- writes `.agents/hooks.json` calling `mh hook <event>`, and maps agy's payloads onto M1's pipelines (M1 §8);
- records agy sessions. Since nothing reports a session's end, liveness relies on the PID check (M1 §9.3);
- never shows `permission` activity for agy;
- adds `mh task run --continue` for agy (`--conversation <id>`), and a transcript reader for `mh task transcript`;
- delivers the phase reminder by blocking agy's `Stop` (M1 §12.3).

It depends on M1's items F and I. Until it lands, agy-coordinated tasks run without hooks (§9).

## 9. Changes to M1

Approved by the user on 2026-12-21, and recorded in M1 §21:
- **Order:** items K–N land before wave 2. E waits for them, and C waits for K.
- **C (`mh up`) and F (`task run`, `--continue`):** coordinator commands come from the task's interactive harness, through §3.3's helper, not from the `claudecode` package directly. F's `--continue` is Claude Code only; agy's comes with item O.
- **E, F and D (hooks, sessions, transcript) are Claude Code only in M1.** A task whose coordinator runs in agy has no hooks until item O:
  - it has no session records, so `status` shows its coordinator as stopped, and `mh task run` falls back to M0's window check;
  - its front matter is checked whenever mh reads it, as spec §6.8 says for harnesses without hooks.
- **H (status):** keeps the `roles` and `profile` keys that item M adds to `show --json`.
- **I (phase prompts):** the phase sections are harness-neutral. The `Stop` reminder and the `compact` context are Claude Code only until item O.
- **M1 §1 and §5:** `task.toml` becomes schema 2 with item M, and per-task overrides are no longer deferred to M3.
- **J (exit):** the reboot drill uses Claude Code tasks.

## 10. Config and CLI additions

```toml
[harnesses.agy]
launch_args = []                   # e.g. a permission mode (§7.1)

[harnesses.claude-code.headless]   # built in (§4)

[profiles.<name>.roles.<role>]     # §6.3
harness = "…"
model   = "…"
effort  = "…"
```

| Command | Change |
|---|---|
| `mh task new … [--profile <name>] [--role <role>.<key>=<value>]…` | new flags (§6.4) |
| `mh task show [--json]` | recorded roles and profile (§6.4) |
| `mh task run` | launches the recorded coordinator harness (§6.4) |
| `mh config show --task <task>` | includes the task layer (§6.2) |
| `mh agent run`, `mh role` | use the task's roles (§6.2) |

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

## 14. Risks

- **agy changes quickly.** Its changelog shows frequent behavior changes, including to subagents and hooks.
  - The probes record the version, and the README states it as the minimum.
  - agy-specific code and text stay in `internal/harness/agy` and the harness notes.
- **Subagents in a forked workspace** would commit outside mh's worktrees. The trial and probe A4 check this first, and the notes say where to work.
- **The prompts were tuned with Claude Code,** and agy may follow them differently. The trial, the goldens and the user's review of the notes are the checks.
- **No hooks for agy until item O.** During M1, agy-coordinated tasks show as stopped in `status`, and their front matter is only checked when mh reads it.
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
