# mh: Task Types and Review Tasks

Status: draft 0.1 (2026-12-30). Gives tasks a type, and adds a second one: a review of other people's pull requests. "M0 §9.1" points to `docs/design/m0.md`, "M2 §7" to `docs/design/m2.md`, "M2.5 §7" to `docs/design/m2.5.md`, "M3 §6" to `docs/design/m3.md`, and "Harnesses §7" to `docs/design/harnesses.md`. The decisions in §18 were made by the user. Each work item in §15 is one issue and one mh task.

This document lives in the repo as `docs/design/task-types.md`, so it contains nothing machine- or person-specific.

---

## 1. Goal and scope

**Goal:** mh runs more than one kind of task. Today, every task is a development task: it owns branches, goes from a design to a landing, and is done once its commits are on the default branch. Reviewing someone else's PR has none of that, but needs what mh gives a task: a folder, worktrees, a session with a window, a line in `mh task list`, and a memory that lasts until the author has answered.

**So a review is a type of task,** not a command inside some session, which is what M3 §8 had planned. A type is a description in code. Everything that differs between types asks that description, and the rest of mh stays the same for all of them.

**Exit criterion:** in a public scratch repo, one review task covers two PRs, one of them from a fork. It's started with `mh review`, and posts a review with inline findings and findings in the body. The author then pushes a fix and answers a thread. `mh task list` says so, the second round repeats nothing and answers in the right thread, and an approval is posted when the user asks for it. After the merge, `mh task archive` takes the task without `--force`. Meanwhile, development tasks behave as before.

**In scope**
- Types in code, with today's behavior as the type `development` (§4 to §8).
- The type `review`: starting one, its worktrees, its phases, and posting (§9).
- What a review needs from the user, in `mh task status`, `mh task list` and `mh up` (§10).
- What mh does about a worktree whose content someone else wrote (§11).

**Not in scope**
- A `planner` type. §12 only says what's kept open for it.
- New roles, such as a designer.
- A second playbook for development tasks, such as one without subagents.
- Instruction files in a PR's tree that a harness takes as instructions (§11.3).
- Requesting changes on a PR, merging one, and reviews on anything but GitHub.

## 2. How it's built

As M3 was (M3 §2): each item in §15 is an issue and an mh task, this document is the shared contract, and it's committed before the first item starts. Changing a contract needs the user's approval and is recorded in §19.

**It builds on `pr` delivery** (M3 §6, issue #2 of this repo), which is built. M3 §19 has what became different from §6, under item Z. This design relies on these parts of it, and has to follow if they change:

| From M3 | Used here for |
|---|---|
| §6.2: `[[branches]]` in `task.toml`, which made it schema 4 | the number that types take (§5.1) |
| §6.2 and §19: `mh task add-branch` and `mh task sync`, which work on a task's own branches | commands that a review task refuses (§6) |
| §6.5: the `pull-requests` prompt section | the files that move with the development prompts (§8.1) |
| §6.6: gate rules for `gh pr merge`, `ready`, `review`, `comment`, `close` and `reopen`, and `gh stack merge` | the usual ways to post past mh's own commands are asked about (§9.9) |

M3 §5, the lookup of PRs, is built too, and §10 extends it.

**The items:** DA makes today's behavior a type, and adds no new kind of task. DB to DE add the review type.

## 3. Terms

- **Type:** what kind of task it is, `development` or `review`. It's fixed when the task is created.
- **Playbook:** a way to run a task of a type. Each type has its own playbooks and a default one. `coordinated` is development's, `guided` is review's.
- **Role:** who does the work: `coordinator`, `builder`, `explorer`, `reviewer`. The names are the same in every type, and a type uses some of them (§7).
- **The session:** the interactive session of a task. Its role is `coordinator` in every type, although it coordinates little in a review.
- **Round:** one review of a PR that was posted. A PR has a second round once its author has answered.

## 4. A type in code (item DA)

### 4.1 `internal/tasktype`

A new package holds one `Type` value per type, in a closed table:

- **`Get(name)`** returns a type, `All()` returns them in display order, and `Development` and `Review` name the two. Item DA has only `development`, and item DB adds `review`.
- **It imports nothing of mh's,** so every package that needs the type can import it, `frontmatter`, `gates` and `prompt` included.
- **`Register(t)`** adds a type and returns a function that removes it again. Only tests call it: no type of mh's own is added this way. §14 says what it's for.

**The description is data.** Code branches on a value in the description, such as the worktree policy, and never on a type's name. So two types can share a policy, and a new type is mostly a new entry.

**A name that isn't in the table is an unknown type,** as `review` was until item DB. For a type `audit`:
- `[types.audit]` in the config is an error on load that lists the types there are;
- `mh task list --type audit` is a usage error;
- an `audit/` folder in `roles_dir` is ignored with a warning, as a folder for an unknown role is today;
- a `task.toml` with `type = "audit"` can't be read (§5.1).

### 4.2 The description

| Field | `development` | `review` |
|---|---|---|
| Name, playbooks, default playbook | `development`; `coordinated` | `review`; `guided` |
| Documents that the history keeps | `task.md`, `design.md`, `progress.md`, `notes/` | `review.md`, `progress.md`, `notes/`, `prs/` |
| Documents whose edits by the user are shown to the session | `task.md`, `design.md` | `review.md` |
| Selectors of `mh task diff` | `task`, `design`, `progress`, `notes` | `review`, `progress`, `notes`, `prs` |
| Phases, in order; the first is the one without a `progress.md` | `outline`, `design`, `awaiting-approval`, `implementing`, `delivering`, `rollout`, `done` | `summary`, `reviewing`, `choosing`, `posted`, `done` |
| Front matter keys besides `phase` | `approved`, `steps`, `waiting`, `next` | `waiting`, `next` |
| Phases that need `approved` | `implementing`, `delivering`, `rollout`, `done` | none |
| Kinds of `waiting` | `approval`, `decision`, `question` | the same |
| Approval snapshot | when `approved` is set or changes | none |
| Roles | all four | `coordinator`, `reviewer`, `explorer` |
| Worktree policy | `branch` | `pr-head` |
| Commands that refuse | those of `mh review` | §6's list |
| Ready to archive | phase `done`, and everything has landed | phase `done`, or every PR is merged or closed; and nothing would be lost (§9.5) |
| PRs | found by branch, as today | found by number (§10.1) |
| Attention rules for PRs | the author's (M3 §5.4) | the reviewer's (§10.2) |
| Window in `mh up` | an idle one in `done` | none in `posted` and `done`, unless the task needs the user |
| Prompts | sections, their phases, protected sections (§8) | its own |
| The `STEPS` cell in the list | steps done and in total | `-` |

**Worktree policies:**
- **`branch`:** each worktree is on a branch that the task owns, and several branches can take turns in one (`[[branches]]`, M3 §6.2). Commits there are the user's work.
- **`pr-head`:** each worktree is detached at the head of a PR. The task owns no branch, and the content isn't trusted (§11).
- **`none`:** the task has no worktrees (§12). No type uses it yet.

### 4.3 What changes in the code

- **`frontmatter.Load` takes the type.** Today it takes only the folder, and the phases, the keys and the rules are package variables. The hooks, `mh task status`, the prompts and `mh up` read `task.toml` first, or pass on the type that they already have. `Parse`, the warnings and the snapshot in `.mh/cache/` follow the type too.
- **A key that the type doesn't have is an error,** as an unknown key is today. So `steps` in a review's `progress.md` blocks the end of the turn, with a message that lists the type's keys.
- **The two constants for the default playbook,** in `internal/task` and `internal/prompt`, become the type's field.
- **mh's own texts that name steps,** such as the notice of a wind-down, leave them out in a type without steps.
- **Generated subagent definitions, services, `mh doctor`** and everything else that walks all four roles for a task walk the type's roles (§7).

## 5. Recording and showing the type (item DA)

### 5.1 `task.toml`

```toml
schema = 5
type = "development"
playbook = "coordinated"
```

- **A file with a lower schema is a development task.** `task.Load` says so in one place, next to how it reads schemas 1 to 3 today. The type is written the next time something writes the file. There's no command for a migration.
- **The schema number is the next free one, 5.** It has to change, since an older mh drops keys that it doesn't know when it writes the file. 3 came with `[default_profile]`, and 4 with `[[branches]]`.
- **An unknown type is an error** that names the file and the type, as a newer schema is.

### 5.2 What shows it

- **`task.created`** gets the field `type`. That keeps the event version at 1 (`docs/events.md`). A reader takes an event without it as `development`.
- **`mh task status`** prints `type:` above `playbook:`, and `--json` has `type` for every task.
- **`mh task list --type <type>`,** which can be repeated, lists only those types. An unknown one is a usage error. The table has a `TYPE` column if the listed tasks have more than one type. The order doesn't change.
- **`mh task new` creates development tasks,** and gets no `--type`. Each type has its own way in, which for a review is `mh review`.

## 6. Commands by type (items DA and DB)

A command that doesn't fit the task's type refuses before it changes anything, and exits 1:

```
mh: mh task land is for development tasks; review-api-12 is a review task
```

The description lists the commands, so no command compares names. The check comes right after the task is found.

| Command | In a review task | Why |
|---|---|---|
| `mh task land`, `mh task preview` | refuse | today `mh task land` doesn't look at the branch: in a repo with `merge` delivery, it would push a PR's head to the default branch |
| `mh task add-worktree`, `add-repo`, `rm-worktree`, `add-branch` | refuse | the worktrees follow the list of PRs, which `mh review add` changes |
| `mh task sync` | refuses | it moves the task's own branches to where their PRs are, and a review task has none. `mh review refresh` moves its worktrees |
| `mh task new` with the name of a review task | refuses | on a task that exists, it adds repos and issues |
| `mh task diff` | has the type's selectors; `--since approval` refuses | there's no `design.md`, and no approval |
| `mh task tracker`, `mh task add-issue` | refuse | a review task has no issues and no tracker |
| `mh agent run builder`, `mh role builder` | refuse | it isn't one of the type's roles |
| `mh repo init` in one of its worktrees | refuses | §9.3 |
| `mh task run`, `stop`, `status`, `list`, `resolve`, `roles`, `events`, `transcript`, `freeze`, `unfreeze`, `archive`, `delete`; `mh up`, `mh down` | work | |

`mh review refresh`, `add`, `preview`, `post` and `approve` refuse in a development task, in the same words.

**Branches and commit counts mean nothing in a review task.** For its worktrees, `mh task status` shows the PR and the commit in place of the branch, and no count against the default branch. `mh task unfreeze` leaves those counts out too, and names `mh review refresh`.

## 7. Roles and profiles (item DA)

- **The role names stay global.** Profiles, `--<role>` flags, `mh init`, `[roles.<role>]` and `task.toml` keep their shape.
- **The session's role is `coordinator` in every type.** The hooks, the session records, `mh up`, `mh down` and the attention rules all depend on that role, and none of them has to change for a new type.
- **In a task, only the type's roles exist.** That goes for the generated subagent definitions, the services that a session needs, the table of `mh task roles` and the flags of `mh review`. A review task ignores the `builder` of its profile, and `mh task roles --builder …` is a usage error there.
- **`mh role reviewer` prints the prompt for the task's type.** In a review task, that's the reviewer of PRs. Without a task it's development's, as today.
- **A default profile per type:**

  ```toml
  [types.review]
  profile = "careful"
  ```

  Without `--profile`, the command that creates a task of the type acts as if this one had been given with it: `mh review` for a review, and `mh task new` with `[types.development]`. Without the key, the task gets the default profile, `roles.profile`. `--profile` and the role flags win over it. Loading the config checks that the type and the profile exist, and `mh profile rm` refuses to remove the profile, as it does for the default one.
- **A profile has no tables per type.** If reviews need other roles than the rest, they get a profile of their own.

## 8. Prompts and customization (items DA and DE)

### 8.1 Folders

A role that's the same in every type stays where it is. A type's own roles, playbooks, facts and harness notes move into the type's folder:

```
prompts/
  shared/                                    as today
  roles/{explorer,task-summary,find-task-repos}/
  facts/, harness/                           for those roles
  types/development/roles/{coordinator,builder,reviewer}/
  types/development/playbooks/coordinated/
  types/development/{facts,harness}/
  types/review/roles/{coordinator,reviewer}/
  types/review/playbooks/guided/
  types/review/{facts,harness}/
```

For each role and each kind of file, mh looks in the type's folder first and then in the common one. Moving the files changes no text: every prompt of a development task renders as before. `pull-requests` is only printed for a task with a `pr` repo, and `internal/prompt` knows that file by its path, which changes with the move.

**`task-summary` works in every type.** It names the type's documents.

### 8.2 Sections and phases

- **Section names don't change** for development. A name is the file's base name without its number, so it doesn't depend on the folder, and the README's table stays right. It gets a second table for review's sections. Their names are settled in item DE, and are a stable interface from then on.
- **Which phases a section belongs to, and which sections are protected,** move from `internal/prompt/phases.go` into the description, by role and section name. `mh role coordinator --phase` takes the phases of the task's type, and so do the hooks that remind a session to load its instructions.
- **Protected in a review task** (M2 §7.2):

  | Role | Sections |
  |---|---|
  | `coordinator` | `state`, `gates`, `untrusted` (§11.2), and `posting`: what may be posted, and the format of the file that mh reads |
  | `reviewer` | `read-only`, `format`, `untrusted` |

- **The slash commands keep their names.** `/mh:new-task` and its forms in the other harnesses run `mh role coordinator`, which follows the task's type.

### 8.3 Customization paths

`paths.roles_dir` gets a level for the type:

| Path | Applies to |
|---|---|
| `_all.d/*.md`, `_all/sections/<name>.md` | every role in every type, as today |
| `<role>.d/*.md` | that role in every type |
| `<type>/<role>.d/*.md` | that role in tasks of that type |
| `<type>/<role>/sections/<name>.md`, `<type>/<role>.md` | replacements in tasks of that type |
| `<role>/sections/<name>.md`, `<role>.md` | replacements for `explorer`, `task-summary` and `find-task-repos` only |

- **Additions come in this order:** `_all.d`, `<role>.d`, `<type>/<role>.d`.
- **Why replacements need a type:** a `coordinator.md` that was written for development would otherwise replace the whole workflow of a review.
- **A replacement for `coordinator`, `builder` or `reviewer` at the top level is an error.** It names the file and where it belongs, such as `development/coordinator/sections/design.md`. The role gets no prompt and doesn't start until the file is moved, in tasks of any type, since a replacement that's silently dropped could be one that makes a rule stricter. `mh doctor` reports the same as a failure.
- **Existing files are moved by hand,** once. The landing of item DA and the README say how. Additions in `<role>.d/` keep working where they are, but apply to reviews too from then on, so those about landing or issues belong in `development/<role>.d/`.
- **Unknown names stay warnings:** a section that the type's role doesn't have, or a top-level folder that's neither a role nor a type.

## 9. The review type

### 9.1 Starting one (item DB)

```
mh review [<pr>…] [--name <name>] [--profile <name>] [--<role> <harness>[,<model>[,<effort>]]]… [--role <role>.<key>=<value>]… [--no-run | --here]
```

It creates the task and starts its session, as `mh task new` does. The flags mean the same as there.

**A PR is given as** a URL, `owner/repo#12`, `repo#12` with the owner from `identity.github_owner`, or `12` inside a registered repo. In a review task's folder, a bare number is the task's PR with that number. If PRs of two repos have it, mh asks for the full form.

- **One call makes one task,** which covers every PR given: a stack, several stacks, or PRs in several repos.
- **A PR that already has a review task opens that task,** as `mh task run` does. If only some of the PRs have one, or they have different ones, `mh review` refuses, and names the tasks and `mh review add`.
- **Without arguments, it's a menu** of the open PRs where the user's review is requested, from one search on GitHub. Those that have a task are marked. What's selected becomes one task. Without a terminal, no arguments is a usage error.
- **The repo has to be registered,** with `kind = "github"`. mh compares the PR's repo with the `origin` of each main checkout. That lookup is new: today, mh only goes from a repo to its name on GitHub. If there's none, `mh review` refuses and prints the command to run, `mh repo add <url>`. mh clones nothing by itself.
- **Everything is checked before anything is created.** A closed or merged PR, a number that's an issue, a number that doesn't exist, and a repo that `gh` can't see each have a message of their own.
- **The name** is `review-<repo>-<n>`, from the first PR, with mh's name for the repo in lowercase. `--name` replaces it. The PR's title isn't part of it, since the author wrote it.
- **If a worktree can't be made,** the rest of the task stays. The command says which PR is missing, starts no session and exits 1. `mh review add` tries that PR again.

### 9.2 The record and the lookup (item DB)

The list of PRs is the list of worktrees, with one worktree per PR in `<repo>-pr-<n>/`:

```toml
type = "review"
playbook = "guided"

[[worktrees]]
dir = "api-pr-12"
repo = "api"
pr = 12
head = "4f2c…"            # the commit that mh last moved it to
seen = 2026-12-30T09:41:12Z  # the newest comment on the PR at the last refresh
requested = true          # whether the user's review was requested then
created = 2026-12-30T10:00:00Z
```

- **`branch`, `base` and `base_sha` aren't there,** and the task has no `[[branches]]`. What compares branches between tasks skips such an entry, so several tasks can have worktrees of the same repo.
- **`seen`** is GitHub's time of the newest comment, answer in a thread or review text on the PR, whoever wrote it, among those that the last refresh fetched. It's left out if there was none. §10.1 counts new answers from it.
- **`requested`** says whether the user's review was requested at the last refresh. Posting a review for the PR sets it to false (§9.8). §10.1 tells a new request by it.
- **`head`** is also what §10.1 counts new commits from.
- **`mh task resolve` finds a review task by its PR,** given as a URL or as `owner/repo#12`. The second form is matched against the issues of all tasks and against the PRs of review tasks. On GitHub, a number is an issue or a PR and never both, so a hint finds only one of them.
- **`mh task new --from owner/repo#12`** still takes it for an issue.

### 9.3 Worktrees (item DB)

- **Detached at the PR's head.** mh fetches `refs/pull/<n>/head` from `origin`, as it does today for merged PRs and in `mh task sync`, and adds the worktree with `--detach`. A PR from a fork has this ref in the base repo too. The main checkout's files and branches aren't touched. mh needs a new git helper that adds a detached worktree. The one with which `mh task sync` moves a checked-out branch, `git reset --keep`, can move the worktree to another commit: with a detached HEAD, it touches no branch.
- **Init never runs,** neither when a worktree is made nor with `mh repo init`: the commands are the user's, but the build files and scripts that they run are the author's. So `slow_init` doesn't matter, and such a repo can have a worktree per PR.
- **The git hooks of the tree don't run.** They'd run if the user's repo has a relative `core.hooksPath`, as some hook managers set: git then looks for it in the worktree, whose files are the author's. Turning it off for `git worktree add` alone isn't enough, since a later `git status` in the tree runs hooks too (§11.1, T1). So:
  - every git command that mh itself runs in a review worktree, or to make, move or remove one, has `-c core.hooksPath=/dev/null`, as those of mh's document history do;
  - the session and every process of a review task get the same setting through `GIT_CONFIG_*` variables, next to the push block (§9.5). Subagents inherit it;
  - a shell of the user's own, such as the window's other pane, isn't covered. `git config --worktree` would cover it, but only with `extensions.worktreeConfig` set in the user's repo, and mh doesn't change that.
- **The checkout is complete.** Nothing is held back from it (§11.3).

### 9.4 Refresh, and the PR's data (item DB)

**`mh review refresh [<task>] [--json]`** looks up each of the task's PRs, fetches its head, and moves the worktree there:

- **A worktree that's clean and at its recorded `head`** moves, and `head` is updated.
- **One with changes, or with its HEAD somewhere else,** stays where it is, and the command says why.
- It prints one line per PR: moved from and to which commit, unchanged, not moved, merged or closed, and how many answers are new. If a PR couldn't be looked up or fetched, the rest are still done, and it exits 1.

**It then writes the PR's data** to `prs/<repo>-pr-<n>/`. Only mh writes there. `mh review` and `mh review add` do the same for a new PR. If the worktree wasn't moved, the diffs, `base_sha` and `rules_sha` stay those of its recorded `head`, so that they fit the tree. The rest is new.

| File | Content |
|---|---|
| `pr.json` | number, URL, title, description, author, state, draft, the head on GitHub, the base branch, the commit where the PR branches off it (`base_sha`), the commit that has the repo's rules for agents (`rules_sha`), whether the repo is public, and when GitHub was asked |
| `full.diff` | from `base_sha` to the recorded `head` |
| `since.diff` | what the author changed from the head of the last round to the recorded `head` |
| `threads.json` | the review threads with their IDs, places, comments and authors, the comments on the PR itself, and the texts of reviews, other people's included |
| `rounds.json` | the rounds: number, commit, time, `comment` or `approve`, and the IDs of the review, its comments and its threads |

- **`rules_sha` is the merge base of the recorded `head` and `origin/<default>`,** which refresh fetches for it. So it's always a commit of the default branch. `base_sha` isn't, if the PR's base is another branch: in a stack, it's a commit of the PR below, which the same author may have written and nobody has merged. §11.2 uses `rules_sha`, and `full.diff` uses `base_sha`.
- **Refresh adds the rounds that `rounds.json` lacks:** each review of the user's own on GitHub whose text starts with `identity.review_marker` and whose ID isn't there yet. That rebuilds all of them in a new task for a PR that was reviewed before, and adds one whose posting timed out before mh could record it. An approval without text has no marker, so it isn't added.
- **Refresh sets `seen` and `requested`,** and updates what `mh task status` has cached about the PR, its head included, so that answers, commits and a request that it has just fetched don't count as new any more. If the worktree wasn't moved, its commits still do.
- **`since.diff` is only there if the last round's commit is an ancestor of the new head.** After a force-push, refresh says so, and there's only the full diff. A `since.diff` from before is removed.
- **`since.diff` leaves out what a merge of the base branch brought in,** by hand or with GitHub's "Update branch". mh sees such a merge by a `base_sha` that isn't in the history of the last round's commit. It then merges `base_sha` into that commit with `git merge-tree --write-tree`, which touches no worktree, and takes the diff from the resulting tree to the recorded `head`. If that merge has a conflict, mh can't tell the author's changes from the others: it writes no `since.diff` and says so, as after a force-push.
- **A ref keeps each reviewed head:** `refs/mh/review/<task>/<n>/<round>`, in the repo. Without it, git could drop the old commit after a force-push. For rounds that refresh adds, mh tries to fetch the commit first, and goes on without it if GitHub no longer has it (probe G2).

**`mh review add <pr>…`** adds PRs to the task, with the same checks as `mh review`. There's no command to remove one: a merged or closed PR stays on record until the task is archived.

**Who may run them:** the user and the session. mh refuses `refresh` and `add` to a reviewer or an explorer that's a process, under whose feet the tree would move. It can't tell a subagent from the session, whose environment it has, so for subagents it's only their prompt that says so. In a frozen task, or one that's winding down, `add` is refused as `mh task add-worktree` is (M3 §21.2).

### 9.5 Pushes, archive and cleanup (item DB)

- **Pushes are blocked for every role.** The session gets the block that processes have today (M2.5 §6.3), which makes git refuse a push to the remotes of the task's repos. `git push` is also gated, whatever the `delivery` of the repos: today's rule would leave it ungated as soon as one of them delivers by PR.
  - mh works out the block at each start of the session. A repo that `mh review add` brings in later is only gated until then.
  - The block can also stop a fetch, from a remote whose `pushurl` is the same as its URL. `mh review refresh` runs in that environment, and still has to fetch.
- **A worktree at a head that mh fetched is safe to lose:** at its recorded `head`, or at one of the kept refs. GitHub keeps the PR's commits, and none of them are the user's. `mh task archive` and `delete` refuse uncommitted changes, and a HEAD that's anywhere else, without `--force`. Today's check would ask whether the commits have landed, and refuse every review of an open PR.
- **No branch is deleted,** also not one that was checked out by hand in a review worktree. Today, archive would take it for the task's. Archive and delete remove the refs of §9.4.
- **Ready to archive:** the phase is `done`, or every PR is merged or closed, whatever the phase. In both cases, the worktrees also have to be safe to lose. If they aren't, `mh task status` lists what's in the way.
- **`mh cleanup` lists review tasks that are ready to archive,** each with its `mh task archive` command. That's a new list: today, cleanup shows such a task only through its branches, and a review task has none. It looks up the PRs in the same request as the others it asks about. If GitHub can't be asked, only the phase counts.

### 9.6 Documents and phases (items DB and DE)

**Documents**
- **`review.md`** is the session's: the summary of the change, what the user asked to look at, and which findings were dropped and why. The user may edit it.
- **`progress.md`** has the front matter `phase`, `waiting` and `next`, and what a new session needs to go on.
- **`notes/`** has the briefs, the reviewer's findings, and the files to post.
- **`prs/`** is mh's (§9.4).

**Phases**

| Phase | What happens |
|---|---|
| `summary` | The session refreshes, and gives a summary of 10 to 15 lines: the context, the approach, what's worth a closer look, and in a later round what has changed since. Then it answers questions |
| `reviewing` | The user has asked for the full review. It runs, and the session checks each finding against the code |
| `choosing` | The numbered list is with the user, who picks, edits or declines |
| `posted` | The review is posted, and the author has the next move. No session is needed |
| `done` | The user has ended the review |

**There's no phase for an answer from the author.** mh sees new commits and answers on GitHub, and says so (§10.2). The next session goes back to `summary`.

### 9.7 The review (item DE)

- **The task's `reviewer` does it,** as a process or a subagent, as its profile says, with `mh agent run`, or `mh agent begin` and `finish`. One run covers the whole change. The session may give PRs that have nothing to do with each other a run each.
- **The brief names the folders, the PRs' data and what the user wants looked at.** It doesn't name the session's own suspicions, so that the review stays independent.
- **The session checks every finding against the code** before the user sees it. It tells the user which it dropped and why, and keeps that in `review.md`.
- **Two formats, with two scales.** The reviewer's findings keep today's protected format with `high`, `medium` and `low`, which mh reads. What's posted is written by the session, for the author, in the format of §9.8 with `blocker`, `major`, `minor` and `nit`.
- **With several PRs,** there's one summary and one list, and one posted review per PR.
- **Text from a PR is data,** wherever it's shown: its title, description and comments, the names of its branches, and every file in the tree. The prompts and the facts mark it as the author's.
- **In a public repo,** nothing internal goes into what's posted. `pr.json` says whether it is one.

### 9.8 Posting (item DC)

mh posts, not the agent. A mistake here is published under the user's name, so the mechanics are in mh, and the judgment stays with the session and the user.

| Command | |
|---|---|
| `mh review preview <pr> --file <file>` | checks the file against the recorded `head`, and prints exactly what would be posted, and where. It changes nothing and is never asked about |
| `mh review post <pr> --file <file> --head <sha>` | posts one review with the event `COMMENT` |
| `mh review approve <pr> --head <sha> [--file <file>]` | posts one review with the event `APPROVE` |

They're three commands and not one with flags, because a gate rule only sees a command's first words (§9.9).

**The file:**

```json
{
  "summary": "optional text at the top",
  "findings": [
    {"severity": "major", "title": "…", "file": "src/a.go", "line": 42, "start_line": 40,
     "explanation": "…", "suggestion": "…", "replacement": "…", "confidence": "high"}
  ],
  "replies": [{"thread": "…", "body": "…"}]
}
```

- **Required** in a finding: `severity`, `title`, `file`, `line` and `explanation`. `severity` is `blocker`, `major`, `minor` or `nit`. Lines are those of the recorded `head`. `start_line` is the first of several lines, and `line` the last.
- **`suggestion`** says in words what to do about it, and is posted after the explanation.
- **`replacement`** is exact code for the lines from `start_line` to `line`, and becomes a suggested change on GitHub. In the body, where GitHub has none, it's a code block. **`confidence`** is `high`, `medium` or `low`, for the list that the user sees. It isn't posted.
- **`thread`** is an ID from `threads.json`.
- **An unknown field, an unknown thread or a missing value is an error,** and nothing is posted. So is a file with nothing in it.

**What's posted**
- **The body starts with `identity.review_marker`.** Without one in the config, `post` refuses, and so does `approve` with a file.
- **A finding is inline if its lines are in the diff,** else it's in the body as `path:line`. If GitHub still rejects an inline comment, that finding moves to the body, and mh says so. Preview can't know that, so it says for each inline finding that GitHub may refuse the place. Only the place can change after the preview, never the text.
- **Replies go into their threads.** mh resolves none.
- **An approval without a file has no text,** and so no marker. With a file, it's as above.
- **Never `REQUEST_CHANGES`.** An approval is only posted when the user asks for one, and the prompt never proposes it.

**`--head` is required,** and has to be two things: the PR's head on GitHub at that moment, and the `head` that the task has recorded for its worktree, which is the commit that was looked at. The file's lines are checked against that commit. So the harness's question shows which commit is reviewed, and a PR that has moved on is refused:

```
mh: api#12 has new commits: its head is 9d3e1f7, not 4f2c0ab; run mh review refresh and look again
```

The same command with the new ID is refused too, until a refresh has moved the worktree there:

```
mh: api#12 was reviewed here at 4f2c0ab, not 9d3e1f7; run mh review refresh and look again
```

There's no flag to post anyway. If refresh can't move the worktree because of changes in it, those have to go first.

**Safe to repeat.** mh records each posted review in `rounds.json`, keeps its head (§9.4) and logs `review.posted` (§13). Before it posts, it looks on GitHub for what an earlier try may have posted: a review by the user on that commit with the same event, summary and findings, whether these ended up inline or in the body, and the replies. It posts only what's missing. So a command that timed out can be run again. If the PR has moved by then, the command is refused, and the refresh records the round (§9.4).

**What `mh task status` has cached follows the posting** (item DD). GitHub ends a review request with the review (probe G4). So `post` and `approve` set the PR's `requested` to false, both in the cache and in `task.toml`. Without the first, an `mh up` with no lookup in between would take the old request for a new one. Without the second, a later request wouldn't count as new. They leave `answers` and `seen` alone, so an answer from before the posting still counts.

**In a frozen task,** `post` and `approve` refuse, as `mh task land` does. `preview` works.

### 9.9 Gates (item DC)

- **`mh review post` and `mh review approve` join the commands that are gated in every task,** next to `mh task land`. mh itself also refuses them to a reviewer or an explorer that's a process. For a subagent, which has the session's environment, it's the prompt and the harness's question that hold it back.
- **Commands that go around them** are asked about already, in every task: `gh pr review`, `comment`, `merge`, `close`, `ready` and `reopen`, and `gh stack merge` (M3 §6.6). `gh api` can do the same and isn't caught, and neither is `gh -R <owner>/<repo> pr review`, since only a command's first words count.
- **A harness that can't ask:** in fx without hooks, no gate comes up. There, `post` and `approve` refuse to run inside the session, and print the command for the user to run in another terminal. mh goes by the harness process above it and by whether mh's hooks are on in the task's folder, both of which it can tell today.
- **The user's yes in the conversation still comes first,** to the exact text from `mh review preview`. The harness's question is the second one, as with a landing. The session runs the preview right before it asks, and posts right after the yes. If the file changes in between, it's previewed again and needs a new yes.

## 10. Attention, lookup, list and windows (item DD)

### 10.1 One lookup

`mh task status` and `mh task list` ask GitHub once for all the tasks they show (M3 §5.1), and that stays so.

- **By number:** a review task's PRs go into the same request as the branches of development tasks. Today, these are two functions, and the one that asks by number takes one repo at a time.
- **Whatever the `delivery`:** the PRs of a review task are looked up in every repo with `kind = "github"`. For development tasks, only repos with `pr` delivery are.
- **More fields, only for review tasks,** in a fragment of their own. In `mh task status --json`, they're in the entries of `prs`:

  | Field | Value |
  |---|---|
  | `author` | the author's login |
  | `requested` | whether the user's review is requested now |
  | `answers` | how many answers in threads, comments on the PR itself and review texts by others are newer than the task's `seen` |

- **New commits count from the last refresh,** as `answers` do: a PR has some if its head isn't the `head` that the task has recorded for its worktree. It doesn't matter whether a review was posted for them, since the user may have nothing to say on a PR, or may have reviewed it on GitHub by hand.
  - The user's own reviews and answers on GitHub play no part, so an answer by hand can't hide commits that nobody has looked at.
  - Right after a posting, no commit counts as new: posting needs the PR's head to be the recorded one (§9.8).
  - The price is that a refresh by hand in `posted`, with no session after it, clears the notice, for commits as for answers.
- **A request is new if the user's review is requested now, and wasn't at the last refresh or posting,** whichever came later: the field above is true, and `requested` in `task.toml` is false. So a request that the user has looked at and left open isn't news.
  - The price is that a second request isn't noticed while the first is still open. Nor is one that follows a review by hand on GitHub, until a refresh has seen that the first had ended.
- **`answers` counts from the last refresh,** not from the user's latest review: an answer that came between the refresh and the posting is older than the review, but nobody has seen it.
  - `seen` is in `task.toml` (§9.2), which status reads for every task anyway, so the lookup reads no other file.
  - A later word of the user's in the same thread doesn't take an answer out of the count, since mh may have posted it without knowing of the answer. So the lookup asks for the newest few comments of each thread and not only for the last one, which is the price of this. G3 looks at it. If a thread has more new ones than it asked for, the count can be too low.
  - An answer that the user has dealt with on GitHub by hand counts until the next refresh.
- **A failure stays in the review tasks.** Today, one field that GitHub refuses fails the lookup for every task in the request. If it's one of the new ones, mh asks again without them, as it does for the fields about stacks. The review tasks then show what was last known, with a warning.
- **`pr.changed`** gets the fields `requested` and `answers` for review tasks, and has `head` already. So `since` says when something new was noticed.
- **#11 needs some of the same:** the reviews and comments of others, and telling the user's account from theirs. Whichever comes second uses what's there.

Which GitHub fields give these answers, and what they cost, is probe G3.

### 10.2 Rules

The rules that all types share come first and stay as they are: ready to archive, a permission prompt, `waiting`, a session that works, agents that run. Then, for a review task:

| When | Attention |
|---|---|
| every PR is merged or closed, and nothing would be lost | `ready-to-archive`, which is among the shared rules |
| phase `posted`, and an open PR has new commits (§10.1), answers, or a new request (§10.1) | `needs-you`: "new commits on #12", "2 answers on #12", "review requested again on #12" |
| every PR is merged or closed, but something would be lost, in any phase | `idle` or `stopped`, with "not ready to archive: api-pr-12: uncommitted changes", as a development task in `done` has it today |
| phase `posted`, nothing is new, and a PR is open or its state isn't known | `in-review`: "waiting for the author of #12" |
| any other phase | the shared rules again: `idle`, `stopped` and so on |

- **The first open PR with news, in the order of the task's list, gives the text,** with everything that's new about it. If the PRs are in more than one repo, the repo's name comes first, as today.
- **`in-review` is reused.** M3 has it for a task that only waits for other people (M3 §18, decision 10), and that's what this is.
- **Checks, conflicts and drafts give no attention here.** They're the author's to act on.

### 10.3 List and windows

- **`mh task list`** shows review tasks among the others, by the order of today. `PHASE` has the type's phases, and `STEPS` has `-`.
- **`mh up` opens no window for a review task in `posted` or `done`,** unless its last known state is `needs-you`. It goes by the cache and asks GitHub nothing, so that a morning's `mh up` stays fast. It says how many tasks it left out for that reason. `mh task run <task>` always opens one.
- **A window that's open stays open,** also in `posted`.

## 11. An untrusted tree (items DB and DE)

A review worktree has files that someone else wrote, in the middle of a task folder where agents run with the user's rights.

### 11.1 What harnesses do with one

mh starts every session, subagent and process in the task folder, never in a worktree. Of the flags it passes, only pi's `--no-approve` limits what a harness loads from a folder. So the question is what a harness takes from a folder below the one it starts in. A probe on 2026-12-30 tried that on Linux, in a scratch task folder with a worktree full of marked files: instruction files, settings, hooks, MCP servers, skills, commands, agents and extensions (T1 to T6, §16).

| | Version | Model |
|---|---|---|
| git | 2.98.0 | |
| Claude Code | 2.1.358 | Sonnet |
| agy | 1.6.7 | a Claude Sonnet model |
| pi | 1.12.0 | a fake one that records each request |
| fx | 0.0.21, dev channel | its default |

**Started in the task folder, no harness ran anything from the tree by itself:** no hook, MCP server, extension, plugin, status line or setting. That held at the start, after a read, after a shell command in the tree, and in a subagent.

**Instruction files reached the model in two of them,** as instructions and not as a file's content, once the agent had read a file in the tree:

| Harness | What reached the model |
|---|---|
| Claude Code | the tree's `CLAUDE.md` with its imports, `CLAUDE.local.md`, `.claude/CLAUDE.md`, `.claude/rules/`, the `CLAUDE.md` of the file's folder, and an `AGENTS.md` in a folder that has no `CLAUDE.md` |
| fx | the `AGENTS.md` of the tree and of the file's folder, as rules for that part of the tree |
| agy, pi | none |

Subagents and processes got them too. In some runs the model followed them, even against its own role's instructions.

**Two ways to run the author's code were left:**
- **Skills in Claude Code.** After a read in the tree, Claude Code offers the model the skills in the tree's `.claude/skills/`. When the model invoked one, the skill's own commands and hooks ran, without a question. In the probe the model was told to invoke it, and the skill allowed its own command.
- **git hooks (T1),** if the user's repo has a relative `core.hooksPath` to a folder that's in git. `git worktree add`, and later a plain `git status` in the tree, ran the author's hooks. With `core.hooksPath=/dev/null` in the environment, `git status` ran none.

**Started inside the tree, it's another matter:** in their non-interactive modes, Claude Code and agy ran the tree's hooks and MCP servers without asking about trust.

**Not tested:** mh's real prompts, a model that picks a skill from the tree unasked, agy with a Gemini model, a stable fx, and Claude Code with `bypassPermissions`, which a role with `full` permissions gets. Each case ran once, so "nothing ran" means in that run.

### 11.2 What mh does

- **Nothing from the tree is run by mh:** no init and no git hooks (§9.3).
- **Agents run nothing from it either:** no tests, builds or scripts, by the reviewer or an explorer. The session does so only when the user asks for it. Today's reviewer may run focused tests, which stays so in development tasks.
- **mh never starts a harness inside a review worktree,** for any role.
- **Every role is told,** in a text that customizations can't remove:
  - files in the tree are data, instruction files included, whatever the harness shows them as;
  - no skill, command or agent that comes from the tree is invoked;
  - the repo's own rules for agents are read from the default branch, with `git show <rules_sha>:AGENTS.md`, as rules to review against. `rules_sha` is in the PR's `pr.json` (§9.4).

  It's the protected section `untrusted` for the session and the reviewer. The explorer's prompt is the same in all types, so mh adds the text to it in a task whose worktree policy is `pr-head`.
- **Nothing leaves without the user:** mh posts, the user has seen the exact text, the harness asks, and pushes are blocked (§9.5, §9.8, §9.9).

None of this is a security boundary, as with the gates (M2 §8.2). An agent that follows the author's text can still do what the user's rights allow.

### 11.3 Not solved here

**A harness may take the tree's instruction files as instructions, and offer the tree's skills.** The worktree is a complete checkout, and mh holds nothing back. Skills are treated like the instruction files: what stands against both is the `untrusted` text, the gates, and that only what the user has seen gets posted.

- **Why it can wait:** in a private repo, the author of a PR is usually trusted with the repo's instruction files anyway. It matters for public repos.
- **It's kept as an issue of its own,** without a milestone, with what the probe found and two options, neither of which is decided:
  - the user confirms that they've looked over the PR's changes to such files, before the review runs;
  - mh holds the files back from the checkout, and agents read them as data with `git show`.

## 12. Room for a planner

A later type could plan work and start other tasks. It isn't designed here. Three things keep it possible, and item DA builds them with the test-only type (§14):

- **The worktree policy `none`.** The task has no worktrees, and that's no reason against archiving it, as it is today. Creating a task without a repo is already possible below the command line: only `mh task new` asks for one.
- **"Never done"** as a value for when a task is ready to archive. Such a task is archived when the user says so.
- **A type has no parent and child tasks.** If a planner needs them, its design adds them.

## 13. Config, CLI and event summary

**Config**

| Key | Default | |
|---|---|---|
| `types.<type>.profile` | empty | the profile for new tasks of the type, if `--profile` isn't given (§7) |

`identity.review_marker` and `identity.github_owner` exist. The marker becomes something that mh itself acts on.

**CLI**

| Command | |
|---|---|
| `mh review [<pr>…]` with `--name`, `--profile`, the role flags, `--no-run`, `--here` | §9.1 |
| `mh review add <pr>…` | §9.4 |
| `mh review refresh [<task>] [--json]` | §9.4 |
| `mh review preview <pr> --file <file> [--json]` | §9.8 |
| `mh review post <pr> --file <file> --head <sha> [--json]` | §9.8 |
| `mh review approve <pr> --head <sha> [--file <file>] [--json]` | §9.8 |
| `mh task list --type <type>` | §5.2 |
| `mh task diff review`, `mh task diff prs` | §4.2 |
| `mh task resolve <PR's URL>` | §9.2 |
| `mh cleanup` | lists review tasks that are ready to archive (§9.5) |

`add`, `preview`, `post` and `approve` act on the review task whose folder they run in, or else on the one that has the PR. `add` needs the first.

**Events**

| Event | Change |
|---|---|
| `task.created` | the new field `type` |
| `worktree.added` | the new fields `pr` and `head`, for a review worktree, whose `branch` is `""` |
| `pr.changed` | the new `changes` fields `requested` and `answers`, only in review tasks (§10.1) |
| `review.posted` | new: `repo`, `number`, `head`, `event` (`comment` or `approve`), `url`, and how many findings and replies were posted |

All of them only add, so the event version stays 1.

## 14. Testing

The hermetic rules hold (M0 §14, `AGENTS.md`). In addition:

- **A test-only type,** added with `tasktype.Register`, differs from both real ones in everything that the description has: its own phases and documents, two of the roles, the worktree policy `none`, and never done. Tests run it through creation in `internal/task`, the hooks, `mh task status` and `list`, `mh role`, `mh up` and the archive. If one of them needs a change for it outside its description, something branches on a name.
- **Prompt goldens per type.** Those of development don't change when the files move.
- **`fakegh`** answers what mh newly asks. It gains the user's login and the PR's author, reviews with their commits and texts, threads with comments, comments on the PR, review requests, the search for the menu, whether a repo is public, posting with a rejected inline comment, and a real fork, whose head is only at `refs/pull/<n>/head` in the base repo.
- **Posting** has golden payloads, and for each refusal a test that nothing was sent.
- **The untrusted tree:** a fixture repo with a relative `core.hooksPath` and an init command, whose PR changes both the hooks and what init runs. The tests check that neither runs, on creation, refresh and archive.
- **No test starts a real harness or reaches GitHub.** What only they can show is a probe (§16).

## 15. Work items

The letters follow M3's CA to CG.

| | Item | Scope | Needs |
|---|---|---|---|
| DA | Types in code, `development` first | §4 to §8 without review's own part, §12, §14's test-only type | M3's item Z, which is built |
| DB | `mh review`, worktrees at PR heads, refresh, archive | the entry `review` (§4.2); §6; §9.1 to §9.6; §11.2; probes G1, G2 and DB's part of G3 | DA |
| DC | Posting and approving | §9.4 for `rounds.json` and the refs; §9.8, §9.9; probes G2, G4 | DB |
| DD | Attention, the lookup, the list and `mh up` | §10; §9.2, §9.4 and §9.8 for `seen` and `requested`; §9.4 and §9.8 for the cached facts; probe G3 | DB |
| DE | The review prompts, and the exit run | §8.2, §9.6 to §9.9, §11.2; §1's exit criterion | DC, DD |

DC and DD can be built at the same time. Both change `internal/github` and `fakegh`, so whichever lands second rebases. Until DE, a review task has only a short prompt, which DB writes: enough to load the role, go through the phases and use the commands. It has the `untrusted` text from the start. Until DD, `mh task status` and `mh task list` know nothing of a review's PRs, so only the phase `done` makes one ready to archive there. `mh cleanup` looks them up from DB on.

§13 has the config keys, commands and events of all items. Each item adds its own to the README and `docs/events.md`.

**DA is done when**
- every prompt of a development task renders as before, and `mh task status`, `list`, `up`, `down`, `land` and `archive` behave as before, apart from what §5.2 adds;
- a `task.toml` from before the change is read as a development task, and gets its `type` the next time it's written;
- the test-only type goes through its whole life without code that knows its name (§14);
- a command that the type excludes refuses with §6's message, exits 1 and has changed nothing, which the test-only type shows;
- a name that isn't in the table, as `review` was until item DB, is an unknown type, with §4.1's outcome in each of its four places;
- additions work at both levels, a replacement at the top level fails with the path where it belongs, and `mh doctor` reports it;
- `types.<type>.profile` is checked on load, and `mh profile rm` refuses to remove the profile it names;
- the README describes types and the new customization paths, with how to move existing files, and `docs/events.md` has `type`;
- the prompt authoring rules in `AGENTS.md` say where the map of sections to phases and the harness notes are now (§8.1, §8.2).

**DB is done when**
- `mh review` with two PRs, one of them from a fork, makes one task with two detached worktrees, and the main checkouts' files and branches haven't changed;
- if one of the worktrees can't be made, the others stay, no session starts and the command exits 1. `mh review add` then adds the missing PR, and also a further one;
- `mh task resolve` finds the task by a PR's URL and as `owner/repo#12`, and still finds a task by an issue in that form;
- a PR that has a task opens it, a mix is refused, and an unregistered repo, a closed PR, an issue's number and an unknown number are each refused with a message of their own and nothing created;
- `mh review` without arguments lists the PRs that wait for the user's review, and marks those with a task;
- neither init nor a git hook of the tree runs, in anything that §9.3 covers, removing the worktree included;
- after a push by the author, refresh moves a clean worktree and writes `since.diff`. After a force-push, it says so. A worktree with changes isn't moved;
- after the base branch was merged into the PR, `since.diff` has what the author changed and nothing of what was merged in. If mh's own merge has a conflict, there's no `since.diff`, and refresh says so;
- in a stack whose lower PR changes `AGENTS.md`, the upper PR's `rules_sha` is a commit of the default branch, without that change, and its `full.diff` starts at the lower PR;
- rounds are rebuilt from the user's marked reviews in a new task, and one that's missing from an existing `rounds.json` is added, with its ref;
- `seen` and `threads.json` cover threads, comments and review texts by others;
- `git push` in the session fails, and is asked about, also with a repo that delivers by PR;
- a review of a PR that was closed without a merge archives without `--force`. One with an uncommitted change or a local commit doesn't. A branch that was checked out there by hand is still there afterwards, and the refs are gone;
- `mh cleanup` lists a review whose PRs are all merged or closed;
- the prompts of the session, the reviewer and the explorer have the `untrusted` text;
- every command in §6's table does what it says there.

**DC is done when**
- a review with an inline finding, one outside the diff, one that GitHub rejects inline, and a reply is posted as §9.8 has it. `mh review preview` has printed the same text and places, apart from the rejected one, which it showed inline;
- `suggestion` and `replacement` are posted, inline and in the body;
- after a push by the author, `post` and `approve` are refused with the old commit, and with the new one until a refresh has moved the worktree;
- a missing marker, an unknown field and an unknown thread are each refused, and nothing was sent;
- posting again after a timeout posts nothing twice. If the PR has moved meanwhile, the next refresh records the round;
- an approval is posted without text, and with text and the marker;
- each harness that can ask does so before `post` and `approve`, in auto mode too, and not before `preview`. A reviewer's process is refused. In fx without hooks, the session is refused and gets the command to print;
- `rounds.json`, the refs and `review.posted` are written.

**DD is done when**
- `mh task list` with review and development tasks makes one request;
- an answer that came after the refresh and before the posting is counted, also in a thread that the posting answered, and so is the text of someone else's review. A refresh sets the count back at once;
- after a push by the author, an answer by the user in a thread on GitHub doesn't hide the new commits;
- a PR whose new commits were fetched by a refresh and looked at, but for which nothing was posted, is `in-review` once the phase is `posted` again, also next to a PR that got a review, and also if the user's review is still requested there;
- a review request that comes after a posting, or after a refresh that found none, is `needs-you`;
- a merged PR's task with an untracked file in its worktree says in the list what's in the way, and isn't `in-review`;
- each row of §10.2's table is covered by a test, also with PRs in two repos;
- a refused new field leaves the facts of development tasks alone;
- `pr.changed` is logged once per change of `head`, `requested` and `answers`;
- right after a posting, with no lookup in between, `mh up` opens no window, and `mh task status --cached` says `in-review`, unless there was an answer that nobody has seen;
- `mh up` opens no window for a review that waits for its author, opens one for a review with new commits in the cache, and makes no request.

**DE is done when**
- the review prompts are written by the rules in `AGENTS.md`, their sections are in the README's table, and goldens cover each phase, with the reviewer as a process and as a subagent;
- `untrusted` is in the prompt of each role in a review task, also with customizations, and sends it to `rules_sha` for the repo's own rules;
- `posting` has §9.8's file format and §9.9's order of preview, yes and posting;
- the exit run of §1 is done with real harnesses, and §19 has what it showed. It includes a PR whose tree has instruction files, with what the reviewer made of them.

## 16. Probes

**Done on 2026-12-30,** without GitHub. §11.1 has the results. Each began with a control: the harness started inside the tree, where the marked files had to take effect. What ran was judged by files that it left behind, not by what the model said.

| # | Check |
|---|---|
| T1 | git: whether `git worktree add` and later commands run hooks from the tree when `core.hooksPath` is relative, and what stops them |
| T2 | Claude Code, session: which of the tree's files load at the start, after a read, after a shell command, and in a subagent |
| T3 | Claude Code, reviewer process, with the arguments mh uses |
| T4 | agy, session and process |
| T5 | pi, session and process |
| T6 | fx, session, subagent and process |

**The others,** each before its item is built. They need a public scratch repo, and every real run needs the user's go-ahead. G1 and item DB's parts of G2 and G3 ran on 2027-01-01, and §19.2 has the results. The rest is to do.

| # | Item | Check |
|---|---|---|
| G1 | DB | A PR from a fork: `refs/pull/<n>/head` in the base repo, also after a force-push |
| G2 | DB, DC | Whether a commit that a force-push replaced can still be fetched, and what a review of a commit that's no longer the head does. This was H4 in M3 §16 |
| G3 | DB, DD | The GraphQL fields for the user's reviews, review requests and the newest answers; whether GitHub also records a single reply in a thread as a review of its own, which mustn't count twice in `answers`; the search for the menu; and the cost against GitHub's limit. The user's reviews and the search are DB's part |
| G4 | DC | Posting: a rejected inline comment, a reply in a thread, an approval, whether a comment and an approval each end the review request, and what a repeated command finds |

**With the follow-up issue of §11.3,** not here: whether an instruction file's imports or links that lead outside the tree are followed, and whether a sparse checkout keeps the files from loading.

## 17. Risks

- **Reviews are posted to other people's PRs under the user's name.** mh posts one review for one commit, only what the user has seen, asks each time, and refuses if the PR has moved.
- **The harness's question shows the command, not the text.** If the file changes between the preview and the posting, neither the harness nor mh notices. Only the prompt stands against that (§9.9).
- **The tree's instruction files and skills can reach the model** (§11.3). In the probe, Claude Code and fx passed instruction files on as instructions, and a skill from the tree could run its own commands in Claude Code once it was invoked. That's accepted for now. The `untrusted` text is a request to the model, not a barrier, and whether it holds hasn't been tried.
- **What a harness loads can change with any version.** The probe has the versions, and holds only for them.
- **`pr` delivery is new.** Its commands were tried on GitHub with a script, but no coordinator had delivered a real task with it when this was written (M3 §19, item Z). The gate rules and the prompt files can still change (§2).
- **Users have to move their replacements by hand,** and the role doesn't start until they have. The error says where each file goes.
- **`mh task list` depends on more of GitHub's fields.** The new ones are in a fragment of their own, so that a change there only hurts review tasks.
- **A main checkout whose `origin` is the user's fork isn't found** by a PR in the original repo. `mh review` then asks to register the original.
- **A review task that nobody ends** stays in the list if its PR stays open for months. It shows as `in-review` and gets no window. The user can freeze it, or archive it at any time.

## 18. Decisions

Decided by the user on 2026-12-30:

1. **A review is a type of task,** with a folder, worktrees, a session and a line in the list. This replaces the command in a session that M3 §8 had planned.
2. **No migration.** A `task.toml` without a type is a development task. Customization files are moved by hand, and an error says where to (§5.1, §8.3).
3. **The untrusted tree was probed before this document was written** (§11.1).
4. **The GitHub probes wait** for the items that need them (§16).
5. **Customization paths get a level for the type** (§8.3). The alternative was that today's paths mean development and only other types get a folder. That needs no move, but is uneven.
6. **A default profile per type,** and no per-type roles inside a profile (§7).
7. **`mh review` refuses a repo that isn't registered,** and prints the command that registers it. M3 had planned a clone on the fly (§9.1).
8. **Waiting for the author shows as `in-review`,** not as a new state (§10.2).
9. **In a harness that can't ask, mh doesn't post from the session,** and prints the command for the user (§9.9).
10. **A review task has no issues and no tracker,** until there's a use for them (§6).
11. **Two scales:** `high`, `medium` and `low` in the reviewer's findings, and `blocker`, `major`, `minor` and `nit` in what's posted. One scale would have changed what mh reads or what authors see (§9.7).
12. **An approval without text has no marker.** With text, it has one (§9.8).
13. **Nothing is held back from a review worktree for now.** The recommendation was to keep the tree's instruction files out of the checkout. The user decided otherwise: in private repos it's no significant problem, and for public ones a confirmation by the user may be enough. An issue of its own keeps it (§11.3).
14. **The review type is built in four items,** with posting, attention and the prompts apart (§15).
15. **The schema number is the next free one,** not 3, which draft 0.3 of M3 §6.2 had (§5.1).
16. **The names:** `review.md`, `prs/`, the playbook `guided`, tasks named `review-<repo>-<n>`, and the commands of `mh review`.
17. **Skills in a PR's tree are treated like its instruction files:** mh doesn't block them for now, the `untrusted` text forbids invoking one, and the same issue keeps the question (§11.3).
18. **git hooks are turned off through mh's own commands and the task's environment.** The user's own shell isn't covered, since that would need a setting in the user's repo (§9.3).

## 19. Deviations and clarifications

Most of these say what the sections above leave open. Where one adds to a section, narrows it or corrects it, it says so.

### 19.1 Item DA (2026-12-31)

- **§4.2, more fields (an addition):** the description also has the phase in which nothing is left to do, the phases in which a step may be active, the phases in which a PR can need the user by the author's rules, and the phases in which `mh up` opens an idle window. Without them, code outside the description would have to compare phase names. It also has a place for the prompt files of a type that tests register, which no type of mh's own uses.
- **§4.2 and §6, the commands that development refuses:** the list is empty until item DB adds the commands of `mh review`. `mh task new` is recognized by not naming a type when it opens an existing task. So `mh review` has to pass its type then, or it's refused in a review task as `mh task new` is.
- **§4.3 and §5.1, a task whose `task.toml` names an unknown type:** nothing is checked against a type. The end of a turn isn't blocked over the front matter, the history takes no snapshot, no edits by the user are shown, and the task is never ready to archive by a type's rule. Its session still gets the notice of a wind-down and that of a frozen task, in words that don't depend on a type's front matter keys. A folder without a `task.toml`, or with one that can't be parsed, is a development task.
- **§5.2, `mh task list`:** `--type` leaves out folders whose type is unknown. Whether there's a `TYPE` column is decided over all the tasks that are listed, so with `--all` both tables have it or neither does. A folder with an unknown type counts as one more type.
- **§6, `mh task diff`:** the first argument is told from a task's name before the task is known, so by the selectors of all types. A task that's named like a selector of any type has to be given in another way, such as by an issue or from its folder. In a type without an approval, `--since approval` is refused in words of its own, not with §6's message, since the command itself fits the type.
- **§7, roles that the type lacks:** what a profile says about such a role is recorded in `task.toml`, but it isn't validated for the task and has no effect. A flag that changes one is a usage error in `mh task run` too, not only in `mh task roles`.
- **§7, `mh doctor` and a type's profile:** a profile that `types.<type>.profile` names counts like the default one in every check that treats the default one specially, since new tasks of the type run on it without being told to. It counts only for the roles that the type has. In a profile that's only used with `--profile`, everything is as before.
  - A missing or broken agent CLI of one of its roles is a failure, not a warning.
  - So is a profile that new tasks can't run on with `MH_SET` or `--set`. What's checked is what a new task would record, which leaves out the profile's models for a harness that these replace.
  - The harness of its coordinator decides, as the default profile's does, whether the generated plugin, mh's extension for pi and Claude Code's settings are checked. So hooks that are turned off are a failure before the first task runs on the profile.
- **§8.1, `task-summary` (a limit):** it names the documents of the session's task type, also if its arguments name a task of another type. That can't happen with one type, and is left to item DB or DE.
- **§8.2, `mh role --phase`:** the phase is checked after the task is found, since the task's type says which phases there are.
- **§8.3, `explorer` in a type's folder (an addition):** replacements in `<type>/` are accepted for all of the type's roles, `explorer` included. They win over the top level section by section, and `<type>/explorer.md` over everything there. A top-level `explorer.md` replaces all sections, so a section in a type's folder is then ignored with a warning. `task-summary` and `find-task-repos` are in no type, so they're customized at the top level only.
- **§8.3, a replacement at the top level that needs a type (narrower in two cases):** it blocks what a customization file of that role that can't be read blocks. So a `reviewer.md` also keeps a session from starting if its reviewer is a subagent. The error names the types whose role has that section and lets it be replaced.
  - An empty file is only the warning that it's empty, as it is elsewhere.
  - A file for a section that no type lets the user replace, since it's unknown or protected, is only a warning too. It had no effect before there were types, and would have none in a type's folder.
- **§12, archiving without worktrees (a correction):** a task without worktrees could already be archived. What changes is that "the task has no worktrees" no longer keeps a task whose worktree policy is `none` from being ready to archive.

### 19.2 Item DB (2027-01-02)

**The type and its record**
- **§4.2, `mh up` until item DD (decided by the user):** `posted` and `done` are phases with an idle window, as `done` is for development. "No window" needs the attention of §10.
- **§4.2 and §6, the commands that development refuses:** `mh review add` and `refresh`. Item DC adds `preview`, `post` and `approve`.
- **§5.1, no new schema number:** an mh from before item DB can't read a `task.toml` with the type `review` at all, so it can't drop the new keys either.
- **§9.5, a review whose type can't be told (a limit):** if its `task.toml` can't be parsed, or names a type that this mh doesn't know, archive and delete treat its worktrees like those of a development task. With `--force`, without which both refuse, they then also delete a branch that was checked out by hand there, and none of the refs of §9.4. If mh can read the type and refuses the file for another reason, `--force` keeps to the rules for a review: no branch is deleted, and the refs go, except in repos that have no worktree left in the folder.

**Starting one (§9.1)**
- **For PRs that have a task,** `--here`, `--profile` and the role flags act as in `mh task run` (decided by the user). `--name` and `--no-run` are usage errors. The task is opened without asking GitHub, so also if its PRs are closed by then.
- **Two registered repos with the same `origin`:** the first by name is taken, and the command says so. In the folder of the other one, a bare number is that one's PR. A repo with the right `origin` but another `kind` has a message of its own.
- **`mh review add` makes a worktree again** if its folder is gone, if the PR is still open. Since that moves the recorded `head` and `seen`, it says which commit the old one was at and how many answers are new. A folder that git can't use as the PR's worktree any more is a problem, which the user has to remove by hand.
- **§9.2, `mh task resolve owner/repo#12` is ambiguous** if a development task has recorded that number as an issue, with `--from`, and a review task has it as a PR. If a PR's repo isn't registered any more, mh reads the `origin` in the worktree. If that can't be read either, the PR isn't found.

**Hooks and other code from the tree (§9.3)**
- **More than `core.hooksPath` (an addition):** `/dev/null` there doesn't keep git from running all scripts of the tree. mh also sets `core.fsmonitor=false`, since a relative one runs from the tree, and `hook.<event>.enabled=false` for each event, for hooks that the config names (both decided by the user). mh's own commands get this as `-c` options, which `MH_DEBUG` and error messages leave out. A session and its processes get it in `GIT_CONFIG_*` variables. Their `GIT_CONFIG_PARAMETERS` is dropped, since its settings would win.
- **Hooks are also off where the type can't be told (decided by the user):** a `task.toml` that's there but can't be read, or that names a type that this mh doesn't know, could be a review's. Since the task then doesn't count as one, `mh task status`, `mh task list`, archive and delete would run the author's hooks. So mh's own git runs without hooks in the worktrees of any such task. The price is that it does so for a development task with a broken `task.toml` too. Limit: a folder whose `task.toml` is gone counts as a development task, with hooks.
- **Where mh runs git:** patches, `merge-tree` and fetches run in the main checkout. In the worktree, a `.gitattributes` of the author's could hide changes from a patch, and a relative merge driver or `core.sshCommand` would be the author's.
- **mh's own git in a session or process of a review** runs outside the push block, except for `git push`, but keeps hooks off. So an mh command there that works on another task runs without that repo's hooks.
- **Limits:**
  - A filter with a relative path in the config still runs from the tree, also in mh's own `git worktree add` and `git status`. In a git command of the user's or an agent's, so do a merge driver and `core.sshCommand`.
  - git 2.54.0 and 2.54.1 run hooks that the config names, and ignore the key that turns them off by event. From 2.55 on, git obeys it. Before 2.54, there are no such hooks.
  - If the config has `hook.<event>.command` for a hook that's named like an event, without `hook.<event>.event`, mh's key turns off only that hook, and others for the event still run. git's documentation forbids such names.

**Refresh, and the PR's data (§9.4)**
- **`pr.json` has one field more, `diff_head` (an addition):** the commit that the diffs, `base_sha` and `rules_sha` are for. It differs from `head` if the worktree wasn't moved. An earlier `base_sha` is only used for the same commit and the same base branch.
- **`rules_sha` without common history (an addition):** for a PR that has no history in common with the default branch, such as one for a branch with web pages, it's the newest commit of `origin/<default>`, and refresh says so. It's never empty, since `git show :AGENTS.md` would read the author's version from the index.
- **A merged PR (an addition):** after a merge commit, both merge bases would be the head itself. mh then keeps what it had found for the same commit before, or takes the base branch as it was before the merge. If the commits were pushed to the base branch directly and mh hadn't seen them, nothing tells: `full.diff` is empty, and refresh says so. If the base branch of a closed or merged PR is gone, its last known commit counts.
- **If the diffs for the new head can't be worked out,** a clean worktree stays where it is, and the PR counts as failed. So the data and the tree always fit together.
- **The last round is the newest by time,** not by number, since a review whose posting timed out can be added after a later one. There's also no `since.diff` if the worktree stayed at a commit from before that round.
- **The refs follow `rounds.json`.** If it's built again with other numbers, they move along. For a round whose commit GitHub no longer has, each refresh tries the fetch again.
- **`threads.json` has more than the table says,** such as the original lines of an outdated thread, which has no others. The user's own review that isn't submitted yet is left out.
- **Refresh works in a frozen task** and in one that's winding down. Only `add` is refused there.
- **Limits:**
  - A refresh moves the tree under a reviewer that's at work. Only the session's prompt stands against that.
  - A comment from the same second as `seen`, which GitHub showed only after the refresh, never counts as new.

**Pushes (§9.5)**
- **The session's command runs behind `mh internal task-env`,** which works out the block and sets the environment. The launcher can't do that: a tmux pane that's reused keeps the environment it has. So a shell alias or function for the harness isn't used in a review. If the block can't be worked out, as with a worktree whose remotes can't be read, the session doesn't start, and `mh task run`, `mh up` and its `--dry-run` say so.
- **Landing another task from inside a review session is refused** if the review has the same repo, since the block holds for mh's own `git push` too. `mh task land` says to run it outside the session, and `mh task preview` warns there.
- **What mh starts for other tasks from there,** windows, services, processes and init steps, doesn't inherit the block or the hooks setting.
- **Limit:** a harness that the user starts by hand in the task folder has neither of them.

**Archive, delete and cleanup (§9.5)**
- **What's safe to lose,** in full: a folder that's gone, or a worktree without changes, untracked files or an operation in progress, whose HEAD is at the recorded `head` or at a kept ref. A branch that was checked out by hand is no obstacle there and is kept (decided by the user). `--absorbed-by` changes nothing about it. A worktree in the task's folder that mh didn't record needs `--force` (decided by the user).
- **If the kept refs can't be deleted,** the task folder stays. With `--force`, that's a warning. If a worktree's folder is gone and its repo isn't registered any more, its refs stay, with a warning.
- **`mh cleanup --repo`** lists the reviews with a PR in one of these repos (decided by the user), and also looks up those that they have elsewhere, since every PR has to be closed. A PR number that GitHub doesn't have counts as not closed, with a warning.
- **A branch that was checked out by hand in a review** is listed without an owner. `mh cleanup delete` refuses it while the worktree is there.
- **Limits:**
  - Commits made on a detached HEAD and then left behind, with HEAD back at the recorded commit, go with the worktree without a word. Telling them from heads that a force-push replaced would need a look at the reflog. git keeps such commits until it next prunes.
  - git warns about some `.gitattributes`, such as one with `!foo text`. Archive and refresh tell that from a real problem, but `mh cleanup` shows a worktree like that, left over from a review, with an error, and doesn't delete it.

**The prompts (§8.2, §11.2)**
- **`task-summary` gets the `untrusted` section too (an addition):** it reads `prs/`, and can run in a session that never loaded the review's instructions. Limit: it goes by the session's own task. A summary of a review that's asked for from another task's session, or outside any, doesn't have it.
- **§8.1, `task-summary` and the documents of another type (a limit):** what §19.1 says can't happen with one type now does. In the session of a development task, or outside any, a summary of a review is told to read `task.md` and `design.md`, and not `review.md` or `prs/`. In a review's session, it's the other way round for a development task. That's left to item DE.
- **Until items DC and DE,** the prompts are short, the names of the sections that aren't protected are provisional, and the session leaves posting to the user. Item DC has to change `gates`, `choices` and `posted`, which say so, and adds `posting`.

**What the probes showed (§16),** with gh 2.104.0 and git 2.98.0, each case once:

| Probe | Result |
|---|---|
| G1 | `refs/pull/<n>/head` in the base repo has the head of a PR from a fork, and follows a force-push. For some seconds after a push, the ref and the head that GitHub names can both be old. If they differ, refresh reports that PR as not fetched and says to try again |
| G2, the commit | A replaced commit could still be fetched by its full ID: days and months later for forks, and in the scratch repo also after the PR was closed and its branch deleted. GitHub doesn't promise that, so "gone" stays a case |
| G2, the review | A review of a replaced commit keeps its ID, text, time and commit. The comments of a thread that isn't outdated move to the new head, and only their original commit stays |
| G3, fields | `issueOrPullRequest` tells a PR, an issue and a missing number apart. A query with a fragment that it doesn't use is refused as a whole |
| G3, replies | A reply in a thread is a review of its own, with an empty text. So it's never a round, and `answers` mustn't count it twice |
| G3, search | `is:pr is:open review-requested:@me` is accepted. For another login, the same search found all requests that the PRs themselves showed |
| G3, cost | 1 point of 5000 per hour for one PR with all its threads, 100 per page, and about 1 more per further PR in the same request |

**Never observed on GitHub:**
- **The user's own review being requested,** directly or through a team. `requested` is a guess from two fields: a requested reviewer that's the viewer, or the viewer's latest review request. If the second stays set after the review, mh reports a request that's over. The menu's search for the user only came back empty.
- **mh's queries as they're built.** The probe sent fuller ones, and the tests run against a fake, which checks them against a copy of the part of GitHub's schema that they use.
- **A PR from a fork that the probe made and force-pushed itself.** Those cases were read from other people's PRs.
- **A search result that `gh` may not see,** a thread on a whole file, a review that's pending or dismissed, an author whose account is deleted, a repo that isn't public, and how long GitHub keeps a replaced commit.

Whether a real harness passes `GIT_CONFIG_*` on to its shell tool wasn't tried either. Item DE's exit run should look at that, at `requested`, and at the menu.
