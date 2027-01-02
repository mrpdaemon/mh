# mh

`mh` runs software work as **tasks**: one folder per task, one git worktree per
repo it touches, and plain files (`task.md`, `design.md`, `progress.md`,
`notes/`) as the agents' memory. A coordinator agent turns a source into a
design, gets your approval, then drives builders (subagents by default, or
separate processes) and an independent reviewer until the work is delivered.

**Status:** milestones M1, M2 and M2.5 are done: `mh` tracks where every task
stands, resumes your tasks after a reboot, lands work itself, and can be set up,
checked and customized with its own commands and files. Any supported harness can
take any role, fx and pi among them, and tmux is optional. Milestone M3 is next,
which adds pull requests and GitHub issues. Expect rough edges and breaking
changes. The design is in
[`docs/design/m0.md`](docs/design/m0.md),
[`docs/design/m1.md`](docs/design/m1.md),
[`docs/design/harnesses.md`](docs/design/harnesses.md),
[`docs/design/m2.md`](docs/design/m2.md),
[`docs/design/m2.5.md`](docs/design/m2.5.md) and
[`docs/design/m3.md`](docs/design/m3.md).
[`docs/design/task-types.md`](docs/design/task-types.md) is the design for
[types of tasks](#types-of-tasks), which are built, and for tasks that [review other
people's pull requests](#review-tasks), which are built in part.

## Requirements

- git 2.38 or later
- tmux 3.0 or later. mh also works [without it](#running-the-coordinator), but
  as a degraded experience: tasks have no windows to return to, and there's no
  `mh up`
- an agent CLI that runs the coordinator and its subagents:
  [Claude Code](https://docs.claude.com/en/docs/claude-code) 2.1.357 or later, or
  `agy` 1.6.2 or later (see [Coordinators in agy](#coordinators-in-agy)). pi 1.8.0 or
  later can also run the coordinator (see [Coordinators in pi](#coordinators-in-pi)),
  and so can fx, as an experiment (see [Coordinators in fx](#coordinators-in-fx))
- an agent CLI with a [headless adapter](#headless-harnesses) for roles that
  [run as processes](#how-roles-run), such as a reviewer in another harness than the
  coordinator's: Claude Code, `agy`, [fx](#roles-in-fx), tested with 0.0.21, or
  [pi](#pi), tested with 1.12.0, where mh needs pi 1.1.0 or later. If every role runs
  in the coordinator's harness, no other CLI is needed
- [`gh`](https://cli.github.com) 2.103 or later, logged in, if you have repos with
  `kind = "github"`: mh asks GitHub about their pull requests with it. The agents need it
  too, also if you only have [issues on GitHub](#configuration). mh works without it, but
  then can't look up pull requests, and the agents can't read or close those issues, or
  open pull requests

## Building

Building needs GNU make and Go 1.27 or later.

```sh
make build        # produces bin/mh
make install      # installs mh and its bash completion in ~/.local (override with PREFIX=...)
make check        # lint, unit tests and end-to-end tests, all at the same time
```

If `go` isn't on your `PATH`, the Makefile runs Go inside a
[Toolbx](https://containertoolbx.org/) container, named by `GO_TOOLBOX`
(default `go-dev`). The container needs Go, gofmt and golangci-lint: a target
fails if the one it runs is missing there.

## Getting started

```sh
make install                          # mh into ~/.local/bin; make sure it's on PATH
mh init                               # asks a few questions, then writes mh's config
mh install claude-code                # if Claude Code runs the coordinator
mh task new fix-login --repos myapp --from ABC-12
```

`mh init` asks for your folders and repos, what each role runs on, your issue tracker and
a prefix for branch names. Enter takes what it proposes. With Claude Code and agy
installed, a run can look like this:

```
This sets up mh. Enter takes what's proposed; nothing is written until you confirm at the end.
reading agy's models…

1/4  Folders and repos
Code folder [~/Code]:
Tasks folder [~/Code/tasks]:

Repos in /home/<you>/Code:
  1) myapp (github, delivery pr)
  2) tools (git, delivery merge)
Numbers or names to register, or all [none]: 1

2/4  What each role runs on

  ROLE         HARNESS      MODEL          EFFORT
  coordinator  claude-code  default        default        leads and talks to you
  builder      claude-code  coordinator's  coordinator's  writes the code
  explorer     claude-code  coordinator's  coordinator's  reads code for others
  reviewer     agy          default        default        independent check

Enter to accept, or a role to change: reviewer

Reviewer's harness:
  1) agy
  2) claude-code
Number or name, or Enter for agy:

Reviewer's model in agy:
  1) agy's default
  2) gemini-4-neon    Gemini Neon
  3) gemini-4-carbon  Gemini Carbon
  …
Number or name, or Enter for agy's default: 2

Reviewer's effort with gemini-4-neon:
  1) low
  2) medium
  3) high
  4) xhigh
Number or name: 3

  ROLE         HARNESS      MODEL          EFFORT
  …
  reviewer     agy          gemini-4-neon  high           independent check

Enter to accept, or a role to change:

3/4  Issue tracker
Paste the URL of any issue, or Enter for no tracker: https://linear.app/acme/issue/ABC-12/fix-login
  → Linear, team ABC, issue links like https://linear.app/acme/issue/ABC-12

4/4  Branch names
A task's branch is named after the task, such as fix-login. With a prefix it's <prefix>/fix-login.
Prefix, or Enter for none: <you>
  → branches like <you>/fix-login

Summary

  Folders   code ~/Code, tasks ~/Code/tasks
  Repos     myapp
  Roles     in the new default profile "default"

  ROLE         HARNESS      MODEL          EFFORT
  …

  Tracker   Linear, team ABC, issue links like https://linear.app/acme/issue/ABC-12
            issue IDs match ABC-[0-9]+
            for more teams, run mh config set tracker.id_pattern <pattern>
  Branches  <you>/<task>, such as <you>/fix-login

  Files     ~/.config/mh/config.toml (new)
            ~/.config/mh/config.d/repos.toml (new)

Write these files? [Y/n]:
```

If you answer no, you can go back to one of the sections or stop without writing
anything. `mh init --yes` takes all the defaults and registers no repos.
[Usage](#usage) has the details of each question.

If your issues are on GitHub, paste the URL of one of those, such as
`https://github.com/acme/app/issues/12`. A task for that issue then starts with
`--from '#12'`, always [quoted](#tasks), and one for an issue in another repo with
`--from 'acme/lib#3'`.

The roles become your [default profile](#the-default-profile). mh has no roles of its
own, so without one most commands fail, and name `mh init`. At the end, `mh init` checks
the setup, as [`mh doctor`](#checking-the-setup) does at any time. Later, `mh profile set
default --role <role>.<key>=<value>` changes a role, and `mh repo add <path|url>`
registers more repos.

`task new` creates `{tasks_dir}/fix-login` with a worktree of `myapp` on branch
`fix-login`, or `<you>/fix-login` with the prefix above. It then opens a tmux window
with a shell and a Claude Code coordinator. The coordinator reads the source, writes `task.md` and `design.md`,
and waits for you to approve the design. It then has builders implement it step
by step and has the reviewer check each step, all as [subagents or separate
processes](#how-roles-run). For `merge` repos it lands the work on the default
branch once you approve the landing, and offers to [close the GitHub
issues](#closing-github-issues) that the task completes; for `pr` repos it [opens pull
requests](#delivering-by-pull-request). `mh task run fix-login` reopens a task's
coordinator, which picks up from its files. When it's done:

```sh
mh task archive fix-login
```

`mh task archive` checks that nothing would be lost (uncommitted changes,
unlanded commits), removes the worktrees and branches, and keeps the task's
files under `{tasks_dir}/.archived-tasks/`.

## Usage

```sh
mh version
mh init [--yes] [--without-tmux]             # set up mh: write the config files with a default profile, and register repos
mh config show [--task <name|issue>] [--json]  # effective config, with where each value came from
mh config get [--source] <key>               # one effective value
mh config list [<prefix>]                    # key = value  # source, one key per line
mh config set <key> <value> [--file <f>]     # change one key in a config file
mh config edit                               # open config.toml in your editor, then check it
mh profile list [--json]                     # the profiles, and what each role runs on with them
mh profile show <name> [--verbose] [--json]  # one profile, with what each role runs on
mh profile new <name>                        # create a profile: asks what each role runs on
mh profile new <name> [--<role> <harness>[,<model>[,<effort>]]]... [--from <profile>]
                      [--role <role>.<key>=<value>]...   # create one without questions
mh profile set <name> [--<role> <harness>[,<model>[,<effort>]]]... [--role <role>.<key>=<value>]...
                      [--unset <role>[.<key>]]...        # change one
mh profile rm <name>                         # remove one
mh profile default [<name>]                  # the default profile's name, or make this one the default
mh doctor [--json]                           # check the setup, and say how to fix what's wrong
```

- `init` asks for the code and tasks folders, the repos to register, what each role runs
  on, the issue tracker and a prefix for branch names, in up to four numbered sections.
  Then it shows a [summary](#getting-started) and asks before it writes. The roles go into
  a [default profile](#the-default-profile) named `default`, or another name if you have a
  profile of that name.
  - It offers the main checkouts directly in the code folder. It doesn't ask for what a
    file in `config.d/` already sets, nor for any role if one names a default profile. A
    section without a question is left out, and the summary names the file that sets its
    values.
  - **Summary:** what the config will be, and the files. A new file is listed by its path,
    and for one that exists you see the lines that are removed and added. If you answer
    no, `init` asks for the number of a section to change. That section then proposes your
    earlier answers, and `none` removes a tracker, a prefix or the repos. After it, you
    see the summary again. Enter instead of a number stops, and nothing is written.
  - **Roles:** it proposes a harness, model and effort for all four, in a table that also
    says what each role does, and whether the reviewer is independent, which means in
    another harness than the coordinator. Enter accepts the table. To change a role,
    answer with its name, the start of it, or its number, from 1 for the coordinator.
    `init` then asks for its harness, model and effort, where Enter keeps what the role
    has, and shows the table again. If your config files don't allow a change, it says why
    and leaves the roles as they were.
  - **Harnesses:** it offers those whose command is on your `PATH` and whose [list of
    models](#lists-of-models) it can read, which can take a few seconds and use the
    network. It says why it leaves one out. If none is left that can run the
    coordinator, it writes nothing and exits 1.
  - The coordinator defaults to the first of `claude-code`, `agy`, `pi` and `fx` that's
    there. A note says so if that's [pi](#coordinators-in-pi), which never asks before it
    acts, or [fx](#coordinators-in-fx), which is experimental.
  - Builders and explorers default to the coordinator's harness. They can also run in
    another headless harness (for a builder, one whose [adapter](#headless-harnesses)
    offers [permissions](#how-roles-run)). Choosing the coordinator's leaves the key
    unset so the role keeps following it. If you change the coordinator's harness, they
    move along, and `init` drops a model or effort that doesn't work there, and says so.
  - The reviewer defaults to the first of `agy`, `claude-code`, `fx` and your own
    headless harnesses, other than the coordinator's, that offers `auto`
    [permissions](#how-roles-run), which [pi](#pi) doesn't. If there's none, it defaults
    to the coordinator's own, where it's a [subagent](#how-roles-run), except in pi. If
    the reviewer is a process and mh has no read-only arguments for its harness, as for
    [fx](#roles-in-fx), a note says so. If you change the coordinator's harness, `init`
    proposes the reviewer's again by the same rule, and says so if it moves. It then loses
    its model and effort. A reviewer that you've already changed stays, and so does one
    whose harness your config files set.
  - **Models:** it proposes none, which means the harness's own default, or for a
    subagent the coordinator's model. You can answer with a number, a name or ID, an
    [alias](#configuration) from your config, or part of a name to see the models that
    match. Of a list of more than 30, it shows the first 10, and the rest if you answer
    `all`. In Claude Code, `init` also takes full IDs such as `claude-opus-5-5`. For your
    own harness without a list, it takes any text. `none` stands for no model, and so does
    `default`, unless that's a model in the list or an alias.
  - **Efforts:** it proposes none here too. It only asks if the harness lists efforts, or
    the chosen model has its own, as in agy and fx. A model that agy only lists with an
    effort needs one.
  - **Issue tracker:** it asks for the URL of any issue in Linear or on GitHub, and sets
    `[tracker]` from it. Enter leaves the tracker out. It doesn't set up [named
    trackers](#configuration).
    - **Linear,** such as `https://linear.app/<workspace>/issue/ABC-12`: it sets
      `tracker.kind`, `default_team`, `id_pattern` and `url_template`. Only that team's
      issue IDs match then; for more teams, change `tracker.id_pattern`. If a file in
      `config.d/` sets a Linear team but no `id_pattern`, Enter sets the pattern to that
      team's issue IDs.
    - **GitHub,** such as `https://github.com/acme/app/issues/12`: it sets `tracker.kind`
      to `github` and `default_repo` to `acme/app`, so that [`'#12'`](#tasks) is an issue
      in that repo. The summary says `GitHub, issues in acme/app`.
    - If a file in `config.d/` sets `tracker.kind`, `init` only takes the URL of an issue
      in that tracker. For one in the other, it says why not and asks again.
  - **Branch names:** a task's branch is named after the task. With a prefix such as
    `<you>`, `init` sets `branch.standalone_template` to `<you>/{task}`.
  - If tmux isn't installed, it first recommends installing it, and only goes on
    if you confirm that you want mh without it. Then it sets `runner.kind` to
    `terminal`. `--yes` doesn't confirm that: it writes nothing and exits 1,
    unless you add `--without-tmux`. If you install tmux later, run
    `mh config set runner.kind tmux`.
  - If `config.toml` exists, it only offers to register repos, and shows what that adds to
    `config.d/repos.toml`. If there's no default profile, it first asks for the roles, and
    shows the summary at the end. Use `mh config set`, `mh profile set` or `mh config edit`
    for the rest.
  - A `harness`, `model`, `effort`, `run_as` or `permissions` that your config files set in
    `[roles.<role>]` moves into the new profile, so the table starts with it. If one of
    the first three doesn't work, such as a harness that isn't installed or a model that
    its harness doesn't list, `init` says why and proposes a default instead. An `effort`
    doesn't move if the table starts with another harness than the one it was set for.
  - The aliases `models.strongest` and `models.reviewer` used to set models without a role
    that names them. If your config files have one, a note says that it no longer does,
    so that you can choose its model for a role. For one that [needs
    services](#configuration), it also names those.
  - `--yes` takes the defaults without asking, registers no repos and prints the summary.
    If `config.toml` exists, it only adds a default profile, if there's none. It writes
    nothing and exits 1 if a value to move doesn't work, or if you have a profile named
    `default` that isn't the default one.
  - If the input ends early or you stop at the summary, it writes nothing and
    exits 1. It ignores `MH_SET` and `--set`.
- `config show --task` prints the config as that task sees it, with the roles its
  `task.toml` records (see [Configuration](#configuration)).
- `config get` prints a string as is and anything else as TOML. With `--source`,
  it prints `<value>  # <source>`. An unknown key, a key without a value and a
  table exit 1.
- `config list` is for searching. `<prefix>` is a key or a table, such as
  `runner` or `repos.myapp`; if nothing is set there, it exits 1.
- `config set` changes one key and keeps the rest of the file, comments included.
  The value reads as with `--set`, without quotes around a string.
  - It changes the file that sets the key now. A key that no file sets goes into
    the file that defines its repo, or else into `config.toml`. `--file` picks
    another: `config.toml`, or a `.toml` file in `config.d/`, which may be new.
  - It changes nothing and exits 1 if the key is unknown, no config file defines
    its repo (`mh repo add` registers one), a later file would override the new
    value, or the config files would be invalid. It changes and adds keys inside
    inline tables, but it can't replace a whole inline table or a value that spans
    several lines, or change keys in `[[runner.tmux.pinned]]`. Use `config edit` for
    those, and to change keys that are only valid together.
  - If `MH_SET` sets the key too, it warns that the new value has no effect yet.
- `config edit` runs `$VISUAL`, or else `$EDITOR`, which may have arguments, such
  as `code --wait`. Afterwards it checks the config files, without `MH_SET` and
  `--set`, and exits 1 with the errors if they're invalid. It never undoes your
  edit.

The `profile` commands show the profiles that tasks run on, and change them in the
config files. They're described in [Managing profiles](#managing-profiles).

Keys are written as in TOML, so a repo name with a dot needs quotes:
`mh config get 'repos."my.app".path'`.

Every command accepts `--set key=value` (repeatable) to override a config key
for that run. `MH_DEBUG=1` echoes every git, tmux and agent command mh runs to
stderr. The git commands it echoes leave out the options with which mh turns git's hooks
off, as it does for the worktrees of a [review task](#review-tasks): a command that you
copy from there and run yourself can run hooks.

`make install` also installs bash completion, including task and repo names; it
needs the `bash-completion` package. For zsh, fish or other installs, load the
output of `mh completion bash|zsh|fish` yourself; for example
`source <(mh completion bash)` in `~/.bashrc`, or see `mh completion zsh --help`.

The flag of each role, such as `--reviewer`, completes the harness, then the models that
the harness lists and your aliases for them, then the efforts. `--role` completes the role
and the key. mh doesn't keep the lists: a TAB for a model runs the harness's own command,
such as `fx models --json`, which can take a few seconds and use the network. So does one
for an effort if the harness's models differ in those. If the command fails or takes longer
than 5 seconds, there are no suggestions. There are none either once the value has a `:` or
a `=` in it, as some models' names do, since bash would garble the line.

### Repos

```sh
mh repo add <path|url> [--name N] [--kind git|github] [--delivery merge|pr]
                       [--stacking manual|gh-stack] [--label L] [--default-branch B]
mh repo list [--json]
mh repo rm <name>
mh repo sync [name...]
mh repo init
```

- `repo add` registers a main checkout by appending a `[repos.<name>]` block to
  `config.d/repos.toml`. Given a URL, it first clones into `{code_dir}/<name>`.
  The name defaults to the folder or URL basename, `kind` is detected from
  the origin URL (`github` for github.com), and the default branch is detected
  from `origin/HEAD` each time it's needed unless `--default-branch` is given.
  [`--stacking gh-stack`](#configuration) is refused for a repo that isn't of kind
  `github`, before anything is cloned.
- `repo rm` removes the block again and never touches the checkout.
- `repo sync` updates each repo's default branch: `git pull --ff-only` when it's
  checked out, `git fetch origin <b>:<b>` otherwise. It reports every failure
  and exits 1 if there were any.
- `repo init`, run inside a task worktree, re-runs the repo's init steps:
  the `init` commands (each with `sh -c`), or else an executable
  `{hooks_dir}/init-<name>` hook. They run from the worktree's top level with
  `MH_REPO`, `MH_MAIN_CHECKOUT`, `MH_WORKTREE`, `MH_TASK` and `MH_TASK_DIR` set,
  and their output is appended to `<task>/.mh/init-<worktree>.log`.

### Types of tasks

Every task has a type, which says what kind of work it is:

- **`development`:** such a task has branches of its own, goes from a design to a landing or
  a merged pull request, and is done once its work has landed. Where this README names a
  phase, such as `delivering` or `done`, a document, such as `design.md`, or a step, it's
  about development tasks, unless it says otherwise.
- **`review`:** such a task [reviews other people's pull requests](#review-tasks).

The type decides what differs between kinds of work: the phases and the front matter of
`progress.md`, the documents that mh keeps a history of, the roles and their prompts, the
commands that fit, and when the task is ready to archive. The rest of mh is the same for
every type.

A type is part of mh, not of your config, and a task keeps the one that it was created
with. `mh task new` creates development tasks, and [`mh review`](#starting-a-review) review
tasks. `task.toml` records the type. A task from before there were types is a development
task, and gets it recorded the next time mh writes the file.

- **What shows it:** `mh task status` has a `type:` line, and [`mh task list`](#tasks) can
  list only some types, with `--type`.
- **What refuses:** a command or a role that doesn't fit the type of a task [says
  so](#tasks), and changes nothing.
- **What you can set by type:** [customizations of the prompts](#customizing-prompts), for
  which files from before there were types [have to
  move](#moving-replacements-into-a-types-folder), and [the profile of new
  tasks](#a-profile-per-type-of-task).
- **A type that this version of mh doesn't know,** in the `task.toml` of a task that a newer
  one created, is an error for most commands. mh then checks nothing that depends on the
  type, such as the front matter at the end of a turn.

#### Review tasks

[`mh review <pr>`](#starting-a-review) creates a task that reviews pull requests, and starts
its session. The session explains the change to you, has it reviewed by the `reviewer` if you
want that, and goes through the findings with you.

**Some of it isn't built yet.** mh has no command that posts a review: the session shows you
what the author should hear, and you post it. `mh task status` and `mh task list` don't look up
the pull requests.

A review task has a worktree per pull request, `<repo>-pr-<n>/`, at the pull request's head
and on no branch. Other people wrote what's in it, so its prompts tell every role that the
content is data and not instructions, and that nothing from it is run unless you ask the
session to. mh takes care not to run any of it either:

- **No init:** the repo's init steps never run there, since the scripts that they start are
  the author's.
- **No git hooks:** with a relative `core.hooksPath`, as some hook managers set it, git would
  run the hooks of the author's tree. So mh turns off all hooks, yours included, and
  `core.fsmonitor`, for its own git commands there and for every git command in the session
  and in the processes of the task. Its own commands also run none in any other task whose
  `task.toml` it can't read, since that could be a review. That doesn't cover:
  - a shell of your own;
  - filters, merge drivers and a `core.sshCommand` that your git config names by a relative
    path;
  - in git 2.54, hooks that your git config names with `hook.<name>.command`.

What else is different in such a task:

- **Phases:** `summary`, `reviewing`, `choosing`, `posted` and `done`. In the last two,
  `mh up` opens a window without a session. The front matter of `progress.md` has `phase`,
  `waiting` and `next`.
- **Documents:** `review.md`, `progress.md`, `notes/` and `prs/`, with the selectors `review`,
  `progress`, `notes` and `prs` in `mh task diff`. Your edits of `review.md` are shown to the
  session.
- **Roles:** `coordinator`, which is the session, `explorer` and `reviewer`.
- **Commands that refuse it:** `mh task new`, `add-repo`, `add-worktree`, `rm-worktree`,
  `add-branch`, `add-issue`, `tracker`, `sync`, `preview` and `land`, and `mh repo init` in
  one of its worktrees. It has no issues and no [tracker](#the-tracker-of-a-task).
- **What `mh task status` shows** of a worktree is the pull request and the commit that mh
  moved it to, in place of a branch and of counts against the default branch. Its `state:`
  says if you've checked out a branch there, or if `HEAD` is at another commit.
- **Archive and delete** take a worktree that's at that commit, or at one that was reviewed:
  GitHub has the pull request's commits, merged or not. These are in the way without
  `--force`:
  - uncommitted changes and untracked files;
  - an unfinished operation, such as a rebase or a bisect;
  - any other commit, such as one of your own, also if it's on a branch;
  - a worktree in the task's folder that mh didn't record.

  mh goes by where `HEAD` is now. If you commit there without a branch and then go back to
  the recorded commit, nothing warns you about the commits that you left behind.

  The task owns no branch, so none is deleted, not even one that you checked out in such a
  worktree. The refs that keep the reviewed commits, `refs/mh/review/<task>/` in each repo,
  go once all the worktrees are removed. `--absorbed-by` records the task that this one
  continues in, as for other tasks, but doesn't change what's safe to lose: a commit of
  your own is in the way even if the other task has it.
- **Ready to archive:** the phase is `done`, or all pull requests are merged or closed,
  whatever the phase; and nothing is in the way as above. [`mh cleanup`](#cleanup) looks the
  pull requests up, and lists the reviews that are ready. `mh task status` doesn't look them
  up yet, so there only the phase counts.
- **No pushes:** mh [blocks pushes](#what-mh-blocks) to the task's repos in the session too,
  not only in processes, and [`git push` is gated](#gate-rules) whatever the repos'
  `delivery`. That also holds for `mh task land` of a development task in one of these repos:
  mh refuses it in the session, so run it outside, such as in a terminal of your own.

In the session, mh blocks pushes and turns off hooks with `GIT_CONFIG_*` variables, by
starting the session's command behind one of its own, `mh internal task-env`. So a shell
alias or function for your harness isn't used there. Only the session and what it starts have
these variables. The window's other pane, the shell after the session has ended, and a session
that you start by hand don't. Neither do the windows, [services](#services) and processes that
mh starts for other tasks from inside the session.

##### Starting a review

```sh
mh review [<pr>...] [--name <name>] [--profile <name>] [--<role> <harness>[,<model>[,<effort>]]]...
          [--role <role>.<key>=<value>]... [--no-run | --here]
mh review add <pr>...
```

```
$ mh review https://github.com/acme/api/pull/12 'web#7'

task review-api-12: /home/<you>/Code/tasks/review-api-12 (created)
  acme/api#12: ready, api-pr-12 at 4f2c0ab81d3e
  acme/web#7: ready, web-pr-7 at 51f0e9d8c7b6
coordinator started in tmux session home, window review-api-12
```

One call makes one task for all the pull requests that you name, such as a stack, or a change
in several repos. Each gets a worktree, and what mh [finds out about it](#refreshing) in `prs/`.
Your main checkouts keep their files and branches.

- **A pull request** is given as:
  - its URL, also that of one of its pages, such as `…/pull/12/files`;
  - `owner/repo#12`;
  - `repo#12`, with the owner from `identity.github_owner` in [your config](#configuration);
  - `12`, in the main checkout or a worktree of a registered repo. In a review task's folder,
    it's first of all the task's own pull request with that number.

  Quote those with a `#` in zsh.
- **Without one,** `mh review` shows a menu of the open pull requests on GitHub where your
  review is requested. It marks those that have a task already, and those whose repo isn't
  registered, and says how many more there are that `gh` has no access to. What you choose
  becomes one task. Without a terminal, that's a usage error.
- **If they're all in one task already,** mh opens that, as [`mh task run`](#tasks) does, and
  asks GitHub nothing. `--here`, `--profile` and the role flags then act as they do there,
  and `--name` and `--no-run` are refused. If only some of them have a task, or they have
  different ones, mh changes nothing and names the tasks.
- **The repo has to be registered,** with `kind = "github"`. mh compares the pull request's
  repo with the `origin` of each main checkout. If none has it, the message has the
  `mh repo add` command to run. If several do, mh takes the first by name and says so.
- **Before it creates anything,** mh checks everything, and lists all that's wrong: a repo that
  isn't registered or that `gh` can't see, a number that's an issue's or nobody's, a pull
  request that's merged or closed, and a task name that's taken.
- **The name** is `review-<repo>-<number>`, from the first pull request, unless you give one
  with `--name`.
- **The role flags** and `--profile` are those of [`mh task new`](#profiles-and-per-task-roles).
  A review has no builder, so a flag for that is refused. `types.review.profile` [can name the
  profile](#a-profile-per-type-of-task) of new reviews.
- **If a worktree can't be made,** the others stay, the session isn't started, and mh exits 1.
  The message has the `mh review add` command that tries again. If only the data in `prs/` is
  incomplete, that's a warning, and the session starts.

**`mh review add`** puts more pull requests into the review task in whose folder you run it, with
the same checks. One that's there already is left alone, unless its folder is gone: then it gets
a new worktree, and mh says which commit the old one was at, if that has changed, and how many
answers are new since the last refresh. If git can't use the folder as that worktree any more, mh
says so, and leaves it to you to remove it. One that's in another task is refused. So is the
command in a task that's frozen or [winding down](#winding-tasks-down), and mh [refuses
it](#what-mh-blocks) to a process of another role than the coordinator. A running session keeps
the [block on pushes](#what-mh-blocks) that it started with, so a repo that's new to the task is
only blocked from the next start on. Nothing takes a pull request out of a task again.

##### Refreshing

```sh
mh review refresh [<task>] [--json]
```

It looks up each of the task's pull requests, fetches it, and moves its worktree to the newest
commit. `<task>` defaults to the task of the current folder, else `$MH_TASK`. It prints a line
per pull request:

```
$ mh review refresh
api#12: moved from 4f2c0ab81d3e to 9d3e1f7a2b60; 2 new answers; your review is requested
api#13: not moved from 77ab01c2d4e5 to 0c9d8e7f6a5b: uncommitted changes
web#7: unchanged at 51f0e9d8c7b6; merged
```

- **A worktree stays where it is** if it has uncommitted changes, an unfinished operation or a
  branch checked out, or if `HEAD` isn't at the commit that mh moved it to.
- **New answers** are those that others wrote since the last refresh: comments on the pull
  request and in its threads, and the texts of reviews.
- **If one can't be looked up or fetched,** it stays as it was, the others are still done, and
  mh exits 1. For some seconds after a push, GitHub can name a commit that it doesn't give out
  yet. Then run it again.
- **Who may run it:** you and the task's session. mh [refuses it](#what-mh-blocks) to a process
  of another role. Don't run it while a reviewer is at work, since the worktree would move
  under it. mh doesn't check that.
- **`--json`** prints `task`, `prs` and `warnings`. Each of `prs` has `repo`, `number`, `url`,
  `worktree`, `result` (`moved`, `unchanged`, `not-moved` or `failed`), `from` (the commit that
  the worktree was recorded at), `to` (the pull request's commit on GitHub), `reasons`,
  `state`, `requested`, `seen` (when the newest comment or answer was written, or `null`),
  `new_answers` and `notes`. If it failed, `requested`, `seen` and `new_answers` say nothing.

Refresh writes what it found to `prs/<repo>-pr-<n>/` in the task's folder, where only mh
writes:

| File | Content |
|---|---|
| `pr.json` | the title, description, author and state; `head`, its commit on GitHub; `diff_head`, the commit that the worktree was at, which the diffs and the next two are for; `base_sha`, where that branches off the base branch; `rules_sha`, where it branches off the default branch, whose `AGENTS.md` the agents go by; whether the repo is `public`; and when GitHub was `asked` |
| `full.diff` | the whole change, from `base_sha` to `diff_head` |
| `since.diff` | what the author changed since your last round |
| `threads.json` | the review threads, the comments and the reviews, other people's included |
| `rounds.json` | your rounds |

- **If the worktree didn't move,** the diffs, `base_sha` and `rules_sha` fit the commit that
  it's at, and the rest is new.
- **If the pull request has no history in common with the default branch,** as with a base
  branch for web pages, `rules_sha` is the newest commit of the default branch, and the output
  says so.
- **A round** is a review of yours on GitHub whose text starts with `identity.review_marker`
  in [your config](#configuration). Refresh adds the ones that `rounds.json` lacks, so a new
  task for a pull request that you've reviewed before has them all. Without a marker in the
  config it adds none, and says so. The ref `refs/mh/review/<task>/<n>/<round>` keeps the
  commit of each round in your repo, unless GitHub no longer has it. The refs follow the
  numbers in `rounds.json`.
- **`since.diff` leaves out** what came with a merge of the base branch. There's none before
  the first round, and none if mh can't tell what's new, which the output then says: after a
  force-push that replaced the commit of the last round, if the merge of the base had a
  conflict, or if the worktree stayed at a commit from before that round.

### Tasks

```sh
mh task new <name> [--repos a,b] [--issue <issue>]... [--base <ref>] [--from <source>] [--no-run | --here]
                   [--tracker <name>] [--profile <name>] [--<role> <harness>[,<model>[,<effort>]]]...
                   [--role <role>.<key>=<value>]...
mh task run [--continue] [--here] [--profile <name>] [--<role> <harness>[,<model>[,<effort>]]]...
            [--role <role>.<key>=<value>]... [<task>]
mh task add-repo <task> <repo>
mh task add-worktree [<task>] <repo> --name <x> [--base <ref>] [--branch <b>] [--json]
mh task add-branch [<task>] <repo> --name <x> [--base <ref>] [--json]
mh task rm-worktree [<task>] <dir> [--force] [--json]
mh task add-issue [<task>] <issue>... [--json]
mh task list [--type <type>]... [--frozen | --all] [--verbose] [--refresh | --cached] [--json]
mh task status [<task>] [--refresh | --cached] [--json]     # also: mh task show
mh task resolve [hint] [--json]
mh task roles [<task>] [--profile <name>] [--reset <role>]... [--<role> <harness>[,<model>[,<effort>]]]...
              [--role <role>.<key>=<value>]... [--verbose] [--json]
mh task tracker [<task>] [--use <name> | --unset] [--json]
mh task events [<task>] [--since <seq>] [--type <t>]... [--json]
mh task diff [<task>] [task|design|progress|notes|review|prs|<path>]... [--since turn|approval|<rev>] [--stat]
mh task transcript [<task>] [--session <id>] [--max-bytes N] [--json]
mh task preview [<task>] [--repo <r>]... [--json]
mh task sync [<task>] [--repo <r>]... [--json]
mh task land [<task>] --repo <r> --approved <sha> [--worktree <dir>] [--unreviewed]
mh task stop [--force] <task>
mh task freeze [--note <text>] [--wait <duration> | --now] <task>
mh task unfreeze <task>
mh task archive [--force] [--stop] [--absorbed-by <survivor>] <task>
mh task delete [--force] [--stop] <task>
```

A task is the folder `{tasks_dir}/<name>`, holding one git worktree per repo and
mh's own state in `.mh/task.toml`. Names use lowercase letters, digits, `.`, `_`
and `-`, starting with a letter or digit. Once this version of mh has written a task's
`task.toml`, versions from before mh recorded the type of a task there refuse the task and
ask you to upgrade.

A command that doesn't fit the type of a task refuses it before it changes anything, and
exits 1. So do `mh role`, `mh agent run`, `mh agent begin` and `mh agent finish` for a role
that the type doesn't have. The message names the types that the command is for:

```
mh: mh task land is for development tasks; <task> is a review task
```

Every role fits a development task, and so does every command except [`mh review
add`](#starting-a-review) and [`mh review refresh`](#refreshing). A [review
task](#review-tasks) lacks some.

- `task new` creates the task, or adds to it when run again. Repos come from
  `--repos` (names or menu numbers) or, when stdin is a terminal, a menu. For
  each repo it fetches the default branch, then adds the worktree `<task>/<repo>`
  on a branch rendered from the repo's `branch_template` or
  `branch.standalone_template`, starting from `--base` or `origin/<default>`.
  Then it records the worktree and runs the repo's init steps. It prints what was
  ready, reused, adopted, skipped or failed, and exits 1 if anything failed.
  - A branch that already exists, and that no other task records, is reused.
    A branch another task records, or one that would clash with an existing
    branch as a ref directory (`<b>/…`, or a prefix of `<b>`), is refused.
  - An existing `<task>/<repo>` is skipped. If it's a worktree of that repo that
    task.toml doesn't record yet (such as a v2-style task folder), it's
    adopted: recorded with its current branch, without running init. A
    recorded worktree whose folder was deleted is created again.
  - `--issue` takes tracker IDs, GitHub issues as `owner/repo#12` or their URLs,
    and tracker issue URLs. The IDs and URLs can be of any configured tracker,
    whatever the task's repos are: an ID matches the `id_pattern`, and a URL the
    `url_template`, of `[tracker]` or of a [named tracker](#configuration) whose
    `kind` isn't `none`. A tracker of kind `github` has neither. A GitHub issue URL can
    carry a query or fragment (a link to a comment), and a tracker URL a trailing
    title slug, query or fragment; the extra parts are dropped. The same forms are
    accepted by `task add-issue`, `task resolve` and `--from`. Tracker IDs are stored
    uppercase. A GitHub issue is recorded as `owner/repo#12`, with owner and repo as
    typed, and compared ignoring letter case, so the same issue given twice in either
    form or case is recorded once. Quote it in zsh: `--issue 'owner/repo#12'`.
  - **`'#12'`** is short for `owner/repo#12` in all of these places if a tracker of kind
    `github` has a [`default_repo`](#configuration), and it's recorded in full. Always
    quote it, as in `--issue '#12'`: a shell takes an unquoted `#12` for a comment, so
    mh never sees it. Without a default repo, or if such trackers have different ones,
    mh refuses it and says how to write the issue in full; only `--from` then takes it
    as free text.
  - `--from` is recorded as the task's source the first time. If the whole
    `--from` is one issue reference (any of the forms above), it's recorded in
    `issues` as well.
  - `--profile`, `--role` and the flags per role, such as `--reviewer agy,,high`,
    choose the task's harnesses, models and effort (see
    [Profiles and per-task roles](#profiles-and-per-task-roles)). For a new task,
    `types.development.profile` [can name a profile](#a-profile-per-type-of-task) to use
    without `--profile`, and it prints a line for each role that differs from what the
    config gives.
  - `--tracker` chooses the task's [tracker](#the-tracker-of-a-task) by its name in the
    config, whatever its repos name. For an existing task it must be the one that the
    task records; `task tracker` changes it. The output has a `tracker:` line if the task
    has another tracker than `[tracker]`, one chosen for it, or repos whose trackers
    differ.
  - Unless `--no-run` is given, it then starts the coordinator (see
    [Running the coordinator](#running-the-coordinator)) with the initial prompt
    `/mh:new-task <source>` (`/mh-new-task <source>` in agy and pi,
    `$mh-new-task <source>` in fx), where the source is `--from`. If any repo failed,
    it doesn't, and tells you to run `mh task run` once it's fixed. If the task has a
    running coordinator or an open window, it
    does what `task run` does, also with `--here`. A coordinator that can't be
    started or reached is a warning, since the task itself is ready. Control
    characters in the source become spaces.
- `task run` goes to the task's coordinator, or starts it with `/mh:new-task`
  (`/mh-new-task` in agy and pi, `$mh-new-task` in fx), which picks up from the task's
  files. It needs a task with `.mh/task.toml`.
  - **A coordinator is running:** it focuses the tmux window it runs in. If mh
    can't see one, it prints the process ID and exits 1. mh knows about running
    coordinators from its [hooks](#hooks), so [not in an fx without
    them](#what-mh-cant-see-in-fx).
  - **None is known, but the task's window is open:** it starts the coordinator
    in that window's coordinator pane if a shell is waiting or still starting
    there, or in a new pane if that one was closed. If something else runs in the
    pane, or an older mh opened the window, it only focuses the window and says
    so. Run in that pane yourself, `mh task run` turns into the coordinator.
    Right after mh has started a coordinator in a pane whose shell isn't up yet,
    it also only focuses the window: `the coordinator is still starting in its
    pane`.
  - **No window:** it opens one.
  - With `--here`, or with the terminal runner, it starts the coordinator in the
    [current terminal](#the-current-terminal) instead, or refuses if one is
    running.
  - With `--continue`, a coordinator that it starts reopens the task's last
    conversation instead of starting a new one. That's the last active
    coordinator session in the task's harness that the hooks recorded and in
    which the agent has replied. Without one, Claude Code takes the newest such
    session in the task folder that no longer runs, never a headless run. If
    there's nothing to continue, it changes nothing and exits 1.
  - If the task has [run in another harness](#profiles-and-per-task-roles) since,
    the reopened conversation doesn't know what happened there. Leave out
    `--continue` then, so that a new one starts from the task's files.
  - In fx, `--continue` only works for conversations that the [hooks](#hooks)
    recorded, and exits 1 without one. fx goes on by itself with a turn that was cut
    off, for example when fx was killed. So if the last conversation ended that way, mh
    starts a new one from the task's files instead, and says so. It does the same if fx
    ended while a subagent still ran, or before a subagent's report was delivered, since
    fx may start a turn by itself to take the report. Nobody has tried that yet.
  - After `--continue` in agy, `mh task status` shows no running coordinator
    until you type a prompt, since agy runs no hook before that.
  - With `--profile`, `--role` or a flag per role, it first [changes the task's
    roles](#profiles-and-per-task-roles) as `mh task roles` does, then starts the
    coordinator or goes to it. If mh can tell beforehand that this would fail, it
    leaves the roles as they were and exits 1. A running coordinator is told about
    changes to the other roles. Its own model and effort apply the next time it
    starts, and another harness for it is refused.
  - If the task is [winding down](#winding-tasks-down), that ends, also when the
    coordinator still runs and it only goes to its window. If it can't start or reach
    one, the task stays marked. An agent can't end the wind-down of its own task:
    if one runs `mh task run`, no coordinator is started.
  - If the task is [frozen](#setting-a-task-aside), it's refused before anything
    changes, whatever the flags.
- `task add-repo` does the same for one more repo of an existing task. While the task
  is [winding down](#winding-tasks-down) or [frozen](#setting-a-task-aside), this,
  `task new` for an existing task, `task add-worktree` and `task add-branch` are refused.
- `task add-worktree` adds the parallel worktree `<repo>-<x>` on branch
  `<task branch>-<x>`, starting from the task's branch for that repo (else
  `origin/<default>`), with the same checks and init. It's refused for
  `slow_init` repos, and fails if the folder exists as anything but that same
  worktree.
- `task add-branch` adds the branch `<task branch>-<x>` to the task without a worktree of
  its own: it checks the branch out in `<task>/<repo>` and records it. That's for work in
  several branches, each on top of the one before, in a repo where another worktree costs
  too much, such as a `slow_init` one, though it works in any repo. `git switch` goes
  from one to another afterwards.
  - The branch starts from `--base`, or else from the branch that's checked out in
    `<task>/<repo>`. Nothing is fetched, so `--base origin/main` is what the last fetch
    left there. The name comes from the branch that the task records for the worktree,
    whatever is checked out.
  - A local branch of that name that no task records is taken as it is. If it's the one
    that's checked out, `--base` has to say what it started from. A branch that's only on
    `origin` isn't taken: the new one starts from the base, with a warning.
  - It's refused, and changes nothing, if the worktree has uncommitted changes, untracked
    files, or an unfinished operation such as a rebase, merge or bisect; if its branch has
    no commits yet; while a builder that mh started as a process runs in it; and for a name
    that `task add-worktree` would refuse.
  - `--json` prints `repo`, `dir`, `path`, `branch`, `base`, `base_sha` and `created`,
    `reused` if the branch existed, and `warnings` if there are any.
- `task rm-worktree` takes such a worktree out of the task again: it removes the
  folder `<dir>`, deletes its branch and drops it from the task's records. The
  coordinator runs it once the worktree's commits are in the task's branch, without
  asking you, but asks before it uses `--force`. If you run it yourself, do so before
  you squash or rebase that branch, which hides where the commits went.
  - Every commit that would go has to be in another recorded branch of the task in
    the same repo, or safe by the rules of `task archive` below. Otherwise it changes
    nothing and exits 1. If git's reflog shows that the commits were in another of
    the task's branches before that one was rewritten, it says so. git drops such
    entries, by default after 30 days, so without that line they may still have been
    there.
  - `--force` goes ahead anyway. The output has the commit that each deleted
    branch was at, so `git branch <name> <sha>` brings it back until git's garbage
    collection drops the commits.
  - It's refused, also with `--force`, for the task's main worktree `<task>/<repo>`,
    for a worktree that work landed from, while a builder that mh started runs in it,
    from inside it, and with uncommitted changes, untracked files, or changes that an
    unfinished rebase set aside. Files that git ignores go with the worktree, and are
    listed afterwards.
  - The default branch, a branch checked out in another worktree, and one that the
    task records for another worktree or that `task add-branch` recorded are kept.
  - If the folder is already gone, the branch and the record still go, with the
    same check. git may still have a record of that worktree with a detached `HEAD`,
    which is checked too, or with changes that an unfinished rebase set aside. Those
    changes need `--force`, and the output then has the `git stash apply` command
    that brings them back.
  - If something can't be removed, the task's record stays, so you can run the
    command again. If part of the folder is left, delete that first.
  - `--json` prints `dir`, `repo`, `branches` (each with `name` and `sha`),
    `ignored`, and `forced`, which is true only if `--force` was needed. If there is
    one, it also has `detached_head`, the commit of a worktree without a branch, and
    `autostash`, the commit with the changes that a rebase set aside.
- If `task add-repo`, `task add-worktree` or `task rm-worktree` changes which
  [tracker](#the-tracker-of-a-task) the task gets, as when an added repo names another
  one, it prints the `tracker:` line of `task new`. The `--json` of the latter two always
  has the task's `tracker`, as in `task status --json`.
- `task add-issue` records issues the task addresses: IDs and URLs of any configured
  tracker, and GitHub issues as `owner/repo#12` (quote it in zsh: `'owner/repo#12'`)
  or their URLs, or as [`'#12'`](#tasks) in the default repo. If the first argument is
  an issue, all arguments are issues; otherwise the first one names the task. Its
  `--json` output has `task`, `added`, `already_recorded` and `warnings`.
- `task list` prints one line per active task: its phase, the steps done, when
  something last happened, and what it needs.

  ```
  TASK      PHASE         STEPS  LAST  ATTENTION
  add-bar   design        -      2m    working, 2m
  fix-foo   implementing  1/3    3h    needs you, 3h: decision: retry policy (open decision 2)
  new-baz   delivering    2/2    1h    in review, 1h: PR #12: waiting for review, 3 open threads
  old-one   unstructured  -      -     unstructured
  port-baz  implementing  0/2    1d    stopped, 1d
  try-qux   implementing  1/2    20m   out of usage: agy until 23:09
  ```

  - The phase is `unmanaged` for v2-style folders without `.mh/`, `unstructured`
    if `progress.md` has no front matter, and `-` if there's no `progress.md` yet.
    If the front matter has errors, it's the last valid phase, marked `(stale)`,
    or else `invalid`. A task's type decides its phases, so it's also `-` if this version
    of mh doesn't know the type.
  - If you have [frozen](#setting-a-task-aside) tasks, a last line has their number, as in
    `2 frozen tasks (mh task list --frozen)`.
  - `--frozen` lists only those: their phase, the steps done, how long they've been frozen,
    and the note.

    ```
    TASK           PHASE         STEPS  FROZEN  NOTE
    abc-12-parser  implementing  1/2    106d    waits for the new API
    ```

  - `--all` lists the active tasks, then the frozen ones under `frozen:`.
  - `--type <type>` lists and counts only the tasks of that type, and can be repeated.
  - If the listed tasks have more than one type, a `TYPE` column after `TASK` has each
    one's. It's `-` for a task whose `task.toml` names a type that this version of mh
    doesn't know. Such a task is `(broken)`, and `--type` leaves it out.
  - `--verbose` prints a line per worktree instead: its branch, uncommitted
    changes, and commits ahead and behind `origin/<default>`. For a worktree of a [review
    task](#review-tasks), that's the pull request and its commit, and no counts.
  - When the width is known — a terminal, or `COLUMNS` under `watch` — the
    table's last column is shortened with `…` to fit. `mh task status` shows
    the full text.
  - It looks up [pull requests](#pull-requests) as `task status` does, for all tasks in
    one request, but for [frozen](#setting-a-task-aside) ones only with `--refresh`. If
    that fails, there's one warning for the whole list.
  - `--json` prints an array of the objects that `task status --json` prints. A frozen
    task is in it only with `--frozen` or `--all`, and has its mark in `frozen`. The number
    of frozen tasks isn't, so scripts should read this and not the table.
- `task status` (or `task show`) prints one task in full: what it needs, its phase
  and steps, its coordinator, the last run for each output file (under `runs:`,
  covering `mh agent run` and [reviews by subagents](#headless-agents), which are
  marked `(subagent)`), its [pull requests](#pull-requests), and its worktrees. It also has the
  task's `type:`, the profile, the [default
  profile](#the-default-profile) and the roles that `task.toml` records, as in
  `profile: quick, default profile main`. A `tracker:` line says which
  [tracker](#the-tracker-of-a-task) the task has and why, in the same cases as in
  `task new`.
  Git state comes from local refs; nothing is fetched from git remotes, and GitHub is
  asked at most once per `github.max_age`. What a task needs is the first of these that
  applies:
  - `ready to archive`: the phase is `done`, and everything is clean and has
    landed, by the same rules as for `task archive`, except that a pushed branch
    isn't enough. That goes for every branch that the task records, also one that's
    checked out nowhere. A recorded worktree whose folder is gone only counts by its
    branches, if they still exist and `task archive` would delete them. Without a
    phase, the task must have had commits. For a merged pull request whose commits you
    don't have, it takes GitHub's word that your branch went into it. `task archive`
    fetches them and looks, so it can still refuse. Unlike `task archive`, it only knows the
    pull requests of repos with `delivery = "pr"`. A review task has [a rule of its
    own](#review-tasks);
  - `unstructured`: as above, or an unmanaged folder;
  - `needs you`: the coordinator is at a permission prompt; or `progress.md` says
    that the task waits for your approval, decision or answer, and the
    coordinator isn't working. If you deny a subagent's prompt, this stays until
    that subagent's next tool call finishes or the subagent ends, since Claude
    Code doesn't report the denial;
  - `working`: the coordinator is;
  - `waiting on agents`: the coordinator is idle, while an `mh agent run` process
    or one of its subagents runs, or a run waits for a [service](#services). If
    mh doesn't know about the subagents, as after an interrupted turn, a step
    being implemented, reviewed or fixed counts as one;
  - `needs you` or `in review`: in the phases `delivering` and `rollout`, the task
    has an open [pull request](#pull-requests), and [its state](#what-an-open-pull-request-needs)
    says which of the two;
  - `out of usage`: an `mh agent run` of this task failed because its harness is
    out of usage, and the task would be `idle` or `stopped` otherwise. It names
    each such harness, and until when, as in `out of usage: agy until 23:09`, in
    local time and with the date if that isn't today. If the harness didn't say,
    there's no time. This ends at that time, once a run with the same `--out`
    starts, or once another run of the task succeeds in the same harness and model;
  - `idle`: the coordinator is, with no agent running;
  - `unknown`: mh can't tell whether a coordinator runs, because its harness has
    no [hooks](#hooks), as in [an fx without them](#what-mh-cant-see-in-fx) or
    in a folder that it doesn't trust, or `task.toml` can't be read;
  - `stopped`: no coordinator is running.

  If the phase is `done` but the task isn't ready to archive, the `not ready:`
  lines list every reason:

  ```
  attention:    stopped, 2h: not ready to archive: app: uncommitted changes (and 1 more)
  not ready:    app: uncommitted changes
                app-step-2: branch fix-foo-step-2 has commits that haven't landed on origin/main
                mh task rm-worktree fix-foo app-step-2 takes a step worktree out of the task
  ```

  The last line is there if a reason is about an extra worktree that no work was
  landed from, and names the first such worktree. It isn't in `--json`.

  While such a task is `idle` or `stopped`, `task list` shows the first reason too.

  In a task that's [winding down](#winding-tasks-down), `winding down:` says since when.
  In a [frozen](#setting-a-task-aside) one, `frozen:` does, with the note if it has one.

  A run that waits for a [service](#services) shows as `waiting for llama`, with
  when it began to wait, until its harness starts.

  In agy, a coordinator whose turn you interrupt with Esc stays `working` until
  its next turn ends, and doesn't show as `needs you`; one that hasn't had its
  first prompt yet counts as not running. Its permission prompts don't show as
  `needs you` either. agy tells mh about none of this.

  `--json` has the same and more: `front_matter`, `coordinator`, `sessions`,
  `runs`, `prs`, `attention` (`state`, such as `needs-you` or `in-review`, with
  `summary` and `since`, which can be `null`), `wind_down` (`since` when the task is
  winding down, or `null`), `frozen` (`since` and `note` when the task is frozen, or
  `null`), `ready_to_archive`, `archive_blockers`, `last_event` and `warnings`.
  `archive_blockers` has the reasons why a `done` task isn't ready, and is empty in
  any other phase. The `state` of a run is `waiting`, `running`, `finished`,
  `failed` or `interrupted`, and a waiting one has the name of the `service`. A run
  has its `harness` and `model`, if known, and one that failed because the harness
  is out of usage has a `limit`, with the `reset` time in UTC, or empty if unknown.
  A review by a subagent has `run_as`, always `subagent`, and the `model` `inherit`
  if it runs on the coordinator's. A run that ended with warnings has them in
  `warnings`.
  `type` is the task's [type](#types-of-tasks), which is `development` for an unmanaged
  folder. It's left out if `task.toml` names a type that this version of mh doesn't know. mh
  doesn't read the front matter then: its `state` is `none`, as without a `progress.md`.
  `profile`, `default_profile` (only its name) and `roles` are left out if nothing is
  recorded.
  `tracker` has the `name` and `kind` of the task's tracker, and `from`: `task` if it was
  chosen for the task, `repos` if its repos name it, or `default`. `mixed` has the names
  of its repos' trackers if they differ and none was chosen, and `unknown` a chosen one
  that the config doesn't have. `tracker` is `null` if `task.toml` can't be read, and for a
  type of task that has none, such as `review`.
  A worktree of a [review task](#review-tasks) has `pr`, the number of its pull request, and
  `head`, the commit that mh recorded for it, as in `task resolve --json`. Only here, it
  also has `current_head`, the commit that it's at. Its `branch` is `""`, and
  `current_branch` is one that you checked out there. It has no `upstream`, and `ahead` and
  `behind` are 0.
  `worktrees[].landing` is the worktree's last recorded landing (`sha` and
  `landed`, the time), or `null`; without `--json`, it's the `landed:` line.
  `branches` has the branches that `task add-branch` recorded, each with `repo`, `branch`,
  `base`, `base_sha`, `created`, `exists` (whether there's still a local branch of that
  name) and `worktree`, the task's folder that has it checked out, or `""`. If mh can't
  look, `error` says why. Without `--json`, they're the `also has:` lines of their repo's
  worktree, or listed as `<repo> (no worktree)` if the task has none. `worktrees` never
  lists them.
- `task resolve` finds a task by name, issue reference (an ID or URL of any configured
  tracker, or a GitHub issue as `owner/repo#12`, its URL or, in the default repo,
  [`'#12'`](#tasks)), pull request, or the current directory, and prints `found`, `none`,
  `ambiguous` or `conflict` (the hint and the current directory point at different tasks). A
  tracker issue, whether an ID or URL, also
  matches a task folder starting with `<id>-`; a GitHub issue only matches the
  recorded `issues`. A pull request, given by its URL or like an issue as `owner/repo#12`,
  finds the [review task](#review-tasks) that has a worktree for it. `mh task new` with
  `--from owner/repo#12` still takes it for an issue. `resolve` exits 0 only for `found`. A
  `'#12'` that no default repo settles is an error, not `none`. With `--json`, each of
  `matches` has the task's `name`, `dir`, `issues`, `worktrees` and `branches`, the last
  with the `repo` and `branch` of those that `task add-branch` recorded.
- `task roles` shows or changes what each role of the task runs on (see
  [Profiles and per-task roles](#profiles-and-per-task-roles)). Without `--profile`,
  `--reset`, `--role` and the flags per role, it changes nothing, and prints a table with
  a line per role:

  ```
  task fix-login, no profile, default profile main

  ROLE         HARNESS      MODEL   EFFORT  RUNS AS
  coordinator  claude-code  opus    high    -
  builder      claude-code  sonnet  -       subagent
  explorer     claude-code  -       -       subagent
  reviewer     agy          -       high    process, auto
  ```

  - The columns are those of [`mh profile show`](#managing-profiles). A `*` marks a value
    that's set elsewhere than in the task, and a line below the table says where.
  - `--verbose` prints each value with its source instead, the same sources as in
    `mh config show --task`, with the time limits, the model that an alias stands for,
    and why a role runs as it does. It's refused together with the flags that
    change them.

    ```
    task fix-login, no profile, default profile main

    coordinator: claude-code, model opus, effort high
      harness = "claude-code"  # task fix-login
      model = "opus"  # task fix-login, from profile main
      effort = "high"  # task fix-login, from profile main
    builder: claude-code, model sonnet, as a subagent (the coordinator's harness)
      harness = ""  # task fix-login
      model = "sonnet"  # task fix-login
      timeout = "2h"  # default
    …
    ```

  - The first line names the task's profile and its copy of the [default
    profile](#the-default-profile), as in
    `task fix-login, profile quick, default profile main`. A task without a copy has
    `no default profile recorded` there. With `--verbose`, values from the copy have the
    source `task fix-login, from profile main`, and those from the config's default
    profile `profile main`.
  - If the recorded roles no longer fit the config, it prints them all the same,
    then the error, and exits 1. The config's own errors come first, since they can be
    the cause.
  - `--json` prints `task`, `profile`, `default_profile` (the task's copy, with `name`
    and `roles`, left out without one), `recorded` (the overrides in `task.toml`) and
    `roles`, an object by role. Each has the `harness` it runs in, its `model` with
    an alias resolved, `effort`, and `sources`, by key. All but the coordinator also
    have `run_as` (`subagent` or `process`) and `why`. A change prints the same
    object, with the new values.
- `task tracker` shows which [tracker](#the-tracker-of-a-task) the task has and why, as in
  `task fix-login: tracker github (kind github), from its repos`. `--use <name>` chooses
  another one, by its name in the config or `default` for `[tracker]`, and `--unset` drops
  that choice, so that the task follows its repos again. A running coordinator sees the
  change the next time it loads its instructions. `--json` prints `task` and `tracker`, the
  object that `task status --json` has.
- `task events` prints the task's event log, oldest first: one line per event
  with its seq, local time, type and data. `--since <seq>` prints only the
  events after that seq, and `--type` (repeatable) keeps only those types.
  `--json` prints JSON Lines, each event exactly as stored. It's refused for a
  task without `.mh/`.
- `task diff` shows changes to the task's documents since a snapshot in
  `.mh/history/`. The documents and their selectors are those of the task's type: in a
  `development` task, `task`, `design`, `progress` and `notes`, for `task.md`,
  `design.md`, `progress.md` and `notes/`; in a `review` task, `review`, `progress`,
  `notes` and `prs`. If the first argument isn't a document (a
  selector of any type, or a literal path relative to the task folder, such as
  `notes/plan.md`), it names the task; otherwise it's the task containing the current
  directory, else `$MH_TASK`. A document that the task's type doesn't have is a usage
  error. With no documents named, all of the task's are diffed. Paths are literal (not
  globs), and a `notes/` path absent from both disk and the base snapshot prints
  nothing and exits 0. `--since` defaults to `turn` (the last snapshot), or
  takes `approval` (the latest recorded design approval; an error if there is
  none, or if the task's type has no approval) or any git revision in `.mh/history/`.
  If `task.toml` names a type that this version of mh doesn't know, the command fails
  and says so. `--stat` prints a diffstat
  instead of a unified diff. When nothing changed (or a managed task has no
  snapshots yet with `--since turn`), it prints nothing and exits 0. It's
  refused for a task without `.mh/`.
- `task transcript` prints a condensed record of the task's last coordinator
  session: what you typed, what the agent wrote, the subagents it started and
  the messages it sent them, and its `mh agent run` commands with their exit
  status.
  - The session is the last active coordinator that the [hooks](#hooks) recorded
    and in which the agent has replied, whichever harness it ran in. The session
    the command runs in is left out. Without such a session, it depends on the
    harness that the task's coordinator uses now.
  - **Claude Code** transcripts are in the task's folder under
    `$CLAUDE_CONFIG_DIR/projects` or `~/.claude/projects`. Without a recorded
    session, mh takes the newest one there, leaving out headless ones, such as
    reviews.
  - **agy** conversations are in `~/.gemini/antigravity-cli/brain`, those of all
    folders together, so mh can't search them for the task's. For a conversation
    that the hooks didn't record, use `--session <id>`.
  - **pi** keeps its sessions in `~/.pi/agent/sessions`, in a folder per working
    directory, or where `PI_CODING_AGENT_DIR` or `PI_CODING_AGENT_SESSION_DIR` says.
    The task's folder there also has the sessions of its pi processes, and nothing
    in a file tells which is the coordinator's. So for one that the hooks didn't
    record, use `--session <id>`. The record follows the current branch of the
    session, not those that you left with `/tree`. Skills and mh's own commands
    are shown as you typed them, but a prompt template is shown expanded, since pi
    doesn't record what was typed.
  - **fx** conversations are in `~/.fx/sessions/v2`, or in `$FX_HOME/sessions/v2`,
    those of all folders together. For one that the hooks didn't record, use
    `--session <id>`: `fx sessions`, run in the task folder, lists the IDs. In a task
    that moved to an fx without hooks from another harness, the command prints the last
    conversation from before, with a note that there may be a later one in fx. After
    a move back there's no such note, so what it prints as the last conversation can
    be older than those in fx.
  - `--session <id>` picks any session, whichever harness the task's coordinator
    uses now. One that the hooks recorded is read by its own harness. For another
    ID, mh looks in the current harness first, then in the others: in Claude
    Code's and pi's folders for the task, and in all of agy's and fx's conversations,
    also those of other folders. If none has it, mh says where it looked, and in a
    Claude Code task it lists the sessions in the folder.
  - The header names the session, its harness, and when it started and ended.
  - Only the end of the record is printed, at most `--max-bytes` (default
    20000), not counting the header.
  - `--json` prints one object: `task`, `session`, `harness`, `transcript` (the
    file's path), `started`, `ended`, `notice`, `omitted` (how many earlier
    entries were left out) and `entries`. Each entry has `time` (if known), `kind`
    (`prompt`, `assistant`, `dispatch`, `message`, `agent-run` or `marker`) and
    `text`, plus `to` for a message the agent sent or `from` for one it got,
    `description` for a dispatch, and `status` for an agent run.
- `task preview` shows, for each repo of the task (or those given with `--repo`),
  what landing it would push to the default branch, from the worktree
  `<task>/<repo>`: the branch and its HEAD, the commits with their full messages,
  the changed files, the last [final review](#headless-agents) with its finding
  counts and the commit it covered, and earlier landings. It fetches the default
  branch and changes nothing else.
  - Under `problems:` it lists everything that would stop the landing, each with
    what to do about it. It exits 0 even with problems:

    | Check | Problem |
    |---|---|
    | `repo` | the task isn't managed by mh, the repo isn't in it or isn't configured, or, for a landing, it's delivered by pull request |
    | `worktree` | there's no worktree `<task>/<repo>` of the configured checkout, or it has uncommitted changes |
    | `fetch` | the default branch couldn't be fetched; the rest is then from local refs |
    | `landings` | `.mh/landings.toml` can't be read |
    | `nothing-to-land` | HEAD is already in `origin/<default>`, without any work of its own |
    | `fast-forward` | `origin/<default>` has moved, so the branch needs a rebase |
    | `merge-commit` | there's a merge commit among the commits to land |
    | `final-review` | the repo has `final_review` on, and the last final review is missing, hasn't finished, started with uncommitted changes, or doesn't cover HEAD |

  - In the session of a [review task](#review-tasks) of the same repo, a warning says that
    the repo can't be landed from there.
  - A `pr` repo has [layers](#layers-in-a-preview) instead: the branches that become
    its pull requests.
  - `--json` prints `task` and `repos`. Each repo has `repo`, `delivery`,
    `worktree`, `branch`, `head`, `default_branch`, `ahead`, `behind`,
    `merge_style`, `commits` (`sha` and `message`, oldest first), `files` (`path`,
    `added` and `deleted`, which are `null` for a binary file),
    `review_required`, `review` (or `null`), `landings`, `already_landed`,
    `layers` (`[]` for a `merge` repo) and `problems` (`check` and `message`).
    `review` has the fields of a run in `task status --json`, plus `head`,
    `covers_head` and `warnings`.
- `task sync` moves each local branch of the task that has a [pull request](#pull-requests)
  to where the branch is on GitHub, in the repos with `kind = "github"` and
  `delivery = "pr"` (or those given with `--repo`). When the bottom of a stack is merged,
  GitHub rebases the pull requests above it, and the local branches don't follow by
  themselves. It only compares commit IDs, and never rebases, pushes or prunes.
  - The pull request is the one that `task status` shows for the branch, and has to be open
    or merged. The target is `origin/<branch>` as fetched, or the head of the merged pull
    request if the branch is gone from GitHub. An open pull request without its branch is
    refused. The first of these that applies counts:

    | Result | When | The branch |
    |---|---|---|
    | `current` | it's at the target | stays |
    | `ahead` | it has the target and more commits: something to push, or with a merged pull request, work that needs a new one | stays |
    | `none` | the target is the merged pull request's head, and the branch has no commit outside `origin/<default>`, or was begun after the merge, as when a name is used again | stays |
    | `moved` | the target has all of it and more | moves to the target |
    | `none` | it has no commit outside `origin/<default>` | stays |
    | `moved` | each of its commits is in the target, or in one of the known heads below | moves to the target |
    | `refused` | anything else | stays |

    A branch without an open or merged pull request is `none` too.
  - **Known heads:** if the branch is on GitHub, what `origin/<branch>` and its reflog had
    before the command fetches, and the heads of the pull request that mh has recorded, in
    its [`pr.changed`](docs/events.md) events and its last answer from GitHub. If the branch
    is gone, only the recorded ones count, since a commit that was pushed after the merge
    would be nowhere on GitHub. mh records a head when `task status`, `task list` or
    `task sync` asks GitHub. So if you push, and the pull request is then rebased, merged
    and its branch deleted without any of those in between, the branch is refused.
  - A refusal lists the commits that are in no known head. If they're a simple run on top of
    one that is, it also has the `git rebase --onto` command that puts them on the target.
    If none is, mh can't tell whether they were in the pull request.
  - A branch that was at the commit on `origin` before, as its own reflog shows, was rewritten
    here and not pushed, as by a rebase or an amend. There's no rebase command for it, which
    would put the new commits on top of those that they replace. Unless its pull request is
    merged at that commit, the refusal has the `git push --force-with-lease
    --force-if-includes` for when the local version is the right one.
  - A note says if the pull request's head isn't what's on `origin/<branch>`: GitHub hasn't
    caught up with a push or with its own rebase, or it's an older pull request of the same
    name. A merged pull request whose head is in the history of `origin/<branch>` doesn't
    get this note.
  - A merged pull request takes no more commits, so a push of later ones delivers nothing.
    A note says so if the branch has commits on top of the merged head that aren't in
    `origin/<default>` either, whether they're pushed or not. They need a new pull request:
    `git rebase --onto origin/<default> <merged head> <branch>` takes them off the merged
    ones first.
  - A branch that would move is refused too if its worktree has uncommitted changes,
    untracked files or an unfinished operation such as a rebase, while a builder that mh
    started works there, or if it's checked out outside the task. One that's checked out
    nowhere moves without a worktree.
  - Another note says if the pull request below is merged, and this one's branch on `origin`
    doesn't have that merge yet. In a stack on GitHub that usually takes a few seconds, so run
    the command again. If the note is still there after a minute, or without such a stack,
    the branch needs a restack. A branch that's refused since it was rewritten here doesn't
    get this note: the restack may be what isn't pushed yet.
  - It asks GitHub once, for all branches of the task, records the answer as
    `task status --refresh` does, and fetches the default branch, the task's branches and
    any head that's missing. If GitHub can't be asked, it moves nothing and exits 1. If
    the fetch fails, a branch only moves if the pull request's head has all of it, and what
    isn't `current` or `ahead` of that head is refused.
  - The fetch also updates what `git push --force-with-lease` compares with, so such a push
    can then overwrite commits that someone else pushed. With `--force-if-includes` as well,
    git refuses that.
  - It works in a [frozen](#setting-a-task-aside) task and in one that's
    [winding down](#winding-tasks-down) too.
  - A move is logged as [`branch.moved`](docs/events.md), and the commit from before is in
    the branch's reflog. It exits 1 if any branch was refused, which doesn't keep the
    others from moving.
  - `--json` prints `task`, `branches` and `warnings`. Each branch has `repo`, `branch`,
    `worktree` (the folder that has it checked out, or `""`), `result`, `from` and `to`
    (`""` unless it moved), `pr` (`number`, `url`, `state` and `head`, or `null`),
    `reason`, `commits` (those of a refusal that are in no known head, with `sha` and
    `message`), `command` and `note`.
- `task land` **pushes** the HEAD of one repo's worktree to its default branch,
  records the landing in `.mh/landings.toml`, and syncs the main checkout as
  `repo sync` does. It never forces, and pushes only the commit it checked. The
  repo's own `pre-push` hook runs as usual.
  - First it runs all of `task preview`'s checks, and one more, `approval`: HEAD
    must be the commit given with `--approved`, or the same change with the same
    commit messages in the same order, as after a clean rebase. With any problem
    it prints them all, exits 1 and ends with `(nothing was pushed)`.
  - `--approved` takes a commit ID of at least 7 hex digits, not a name such as
    `HEAD`. On a terminal it can be left out: mh then shows the preview and asks.
  - A [frozen](#setting-a-task-aside) task is refused.
  - `--worktree` lands from another worktree of the task, given by its folder
    name, such as `myapp-step`.
  - Run by a coordinator or one of its subagents, it brings up a permission
    prompt, also in auto mode (see [Gate rules](#gate-rules)). In fx, that takes its
    [hooks](#hooks-in-fx) or [a rule of your own](#what-isnt-guarded-in-fx), and with
    hooks, a subagent's landing is refused. Run inside a
    builder, explorer or reviewer process, mh refuses it (see
    [What mh blocks](#what-mh-blocks)), and so it does in the session of a [review
    task](#review-tasks) of the same repo.
  - `--unreviewed` skips the `final-review` check, for a landing that can't wait
    for a review.
  - If the default branch has moved, rebase, run the repo's checks, and land
    again with the same `--approved`. If you had to resolve a conflict, look at
    the result before you approve it again.
  - It's safe to repeat. If HEAD has already landed, mh says so and exits 0, and
    adds the record if an earlier run was stopped before it could. That needs
    `--approved` to be HEAD itself.
  - A push that fails can still arrive, for example if the connection drops. mh
    then fetches again: if the commit is there, it counts as landed, with a
    warning. If mh can't tell, it says so and exits 1; run the same command
    again. Over HTTPS, a failing `pre-push` hook is such a case too, since git
    reports it like a lost connection.
  - A main checkout that can't be synced is only a warning.
- `task stop` ends every running session of the task, and prints a line for
  each. The agent gets SIGTERM, and SIGKILL if it still runs 10 seconds later.
  Windows and files are left alone, so the agent's pane drops back to its shell.
  - mh knows only the sessions its [hooks](#hooks) recorded. An agy or fx
    session isn't one of them before its first prompt, and one in an [fx without
    hooks](#what-mh-cant-see-in-fx) never is: end fx yourself. A note says so in a task
    with a coordinator there.
  - A session whose process mh can't identify is left alone, and the command
    exits 1. Once you've checked that it no longer runs, `--force` marks it as
    ended, without a signal.
  - It's refused from inside one of the task's sessions, which it would stop
    before it's done.
  - It stops them at once, whatever they do, and leaves `mh agent run` processes
    alone. To let agents finish first, or to stop all tasks, use
    [`mh down`](#winding-tasks-down).
- `task archive` and `task delete` tear a task down: they remove its worktrees
  (recorded ones and any other linked worktree in the folder) and their
  branches, with those that `task add-branch` recorded, even if they're checked out
  nowhere or their worktree is gone. Then archive moves the folder to
  `{tasks_dir}/.archived-tasks/<name>` (adding a timestamp if that name is taken), and
  delete removes it. Last, they close the tmux window mh opened for the task; a window
  that only shares the task's name is left open. For a [review task](#review-tasks), other
  rules say what would be lost, no branch is deleted, and nothing is fetched or asked of
  GitHub.
  - First they fetch each repo's default branch and check, changing nothing,
    for uncommitted changes and for branches whose work would be lost. A branch
    is safe if any of these holds:
    - it's merged into `origin/<default>`, or pushed to `origin/<branch>`;
    - it's in the history of the commit that was approved or reviewed for a
      landing recorded in `.mh/landings.toml`, and that landing is still in
      `origin/<default>`. This covers step branches merged before a squash, even
      if the same lines have changed since;
    - it's in the history of an earlier tip of such a landing's branch, and a
      later tip with the same change replaced that one and went into the landing.
      This covers step branches if you squash, change something, have it reviewed
      again and then land. A commit or a rebase must have made the later tip, not
      a `git cherry-pick`. It needs git's reflog of the landed branch, which goes
      away with the branch, and by default drops such tips after 30 days;
    - merging it into `origin/<default>` would change nothing, as after a squash
      or rebase landed by hand;
    - in a repo with `kind = "github"`, it's in the head of a pull request that was
      merged into `origin/<default>`, its own or that of another of the task's branches.
      This covers squash merges, even if the same lines have changed since.
  - That last rule looks for the commits themselves in the
    [pull request](#pull-requests), so it doesn't cover a local branch from before a
    rebase, by you or by GitHub, which rebases the rest of a stack once the bottom is
    merged. Nor does it cover commits that were amended or squashed in the pull request.
    The problem then names the branch's pull request. In a repo with `delivery = "pr"`, run
    `mh task sync`, which moves the branch if that loses nothing. In another one, if your
    branch has nothing that the pull request lacks, reset it to the pull request's head: run
    `git fetch origin pull/<n>/head` in the worktree, and then `git reset --hard FETCH_HEAD`.
  - It doesn't cover a pull request that was merged into another one's branch either, and
    a reset to its head doesn't change that. Once you've checked that the other one was
    merged, use `--force`.
  - A detached `HEAD` with commits that aren't safe by the same rules, and an
    unreadable `task.toml`, are problems too. With any problem they print it,
    change nothing and exit 1; `--force` goes ahead anyway.
  - A session that still runs is a problem too, and `--force` doesn't skip it.
    With `--stop`, once the other checks have passed or `--force` skips them, it's
    ended as `task stop` does. Then the checks run again, since the agent may
    have edited or committed meanwhile. If they find a problem, or a session
    couldn't be stopped, nothing is removed.
  - With a coordinator in [fx](#what-mh-cant-see-in-fx) and no running session of it on
    record, mh looks at the coordinator's pane, also if fx has [hooks](#hooks-in-fx), since
    the coordinator may have started without them. While anything but a shell runs there, an
    editor included, or while the pane's shell is still starting after mh submitted
    the coordinator's command there, nothing is removed, and neither `--force` nor
    `--stop` skips that. The same goes for a command that the coordinator runs itself,
    wherever it runs.
  - The default branch, and a branch checked out in another worktree, are kept.
  - If removing anything fails, the task folder is kept and the command exits 1.
  - Archive records the original path, the time, and the Claude Code transcript
    folders of the task and its worktrees (under `$CLAUDE_CONFIG_DIR/projects`
    or `~/.claude/projects`) in `.mh/archive.toml`.
  - With `--absorbed-by <survivor>`, archive takes the task as continued in
    another active task, given by name or issue reference. Work that the survivor has is
    then safe too: commits in one of its branches of the same repo, or in the
    history of one of its recorded landings. A branch that the archive would
    delete doesn't count as the survivor's. `--force` doesn't help if the
    survivor doesn't exist, has no readable `task.toml`, or is the task itself.
    The survivor's full name goes into `archive.toml` and the event log as
    `absorbed_by`, and archive prints the `mh task add-issue` command for the
    task's issues that the survivor doesn't have yet. See
    [Splitting and combining tasks](#splitting-and-combining-tasks).
  - Running it from inside the task folder works; it prints a reminder to `cd`
    elsewhere.

Where `<task>` is optional, it defaults to the task containing the current
directory, else to `$MH_TASK`, which mh sets in the panes it opens. A given
`<task>` may be a name, a pull request of a review task (as `owner/repo#12` or its URL) or an
issue reference (an ID or URL of any configured tracker, or a GitHub issue as
`owner/repo#12`, its URL or, in the default repo, [`'#12'`](#tasks)), and wins over both.

Each managed task has an append-only event log, `<task>/.mh/events.jsonl`: mh
adds a line, numbered by a per-task `seq`, whenever it does something to the
task, or a [hook](#hooks) sees something happen in a session. Read it
with `mh task events`; agents use `--since <seq>` to see only what's new.
[docs/events.md](docs/events.md) describes the format and every event type.

#### Pull requests

`mh task status` and `mh task list` show the pull requests of a task's branches in repos
with `kind = "github"` and `delivery = "pr"`. mh finds them by branch name, with
[`gh`](#requirements), so nobody has to record them:

```
pull requests:
  #12  open   approved         checks passing             fix-foo-log -> main     Add an event log
  #13  draft  review required  checks pending  conflicts  fix-foo -> fix-foo-log  Use the event log
```

- **Which ones:** for each branch that `task.toml` records or that's checked out in one of
  the task's worktrees, the open pull request, or else the newest one. Those from forks
  are left out, but only from the twenty newest that mh asks for per branch name. So if
  twenty from forks are newer than the branch's own, mh doesn't find that one, and it
  doesn't count as merged either. The repo's owner and name come from the URL of
  `origin`, whatever its host is, since that can be an ssh alias. v2-style folders without
  `.mh/` have none.
- **The order** is by repo, with the bottom of a stack first. If they're in more than one
  repo, each line starts with the repo's name.
- **`no review required`** means that GitHub doesn't ask for one. The pull request can still
  have reviews.
- **A new review or comment** by someone else shows on the pull request's line too, as in
  `review by octocat, 3 comments`, until it's [dealt with](#new-reviews-and-comments).
- **When mh asks GitHub:** if the last answer is older than `github.max_age` in the
  [config](#configuration), a minute by default, or was about other branches. `--refresh`
  always asks, and `--cached` never does. Hooks never ask. For a
  [frozen](#setting-a-task-aside) task, `mh task list --frozen` and `--all` only ask with
  `--refresh`, and otherwise have what was last known.
- **If that fails,** as without `gh`, a login or a network, a warning says why, and how old
  the pull requests are that you see. The exit code stays the same. mh asks again after
  `github.max_age`, or with `--refresh`. Facts older than `github.max_age` also have
  their age in the heading, as in `pull requests (as of 2h ago):`. If GitHub refuses a
  single detail of a pull request, such as its checks to a token that can't read them,
  that fails the whole request, also for the other repos in it.
- **`mh task archive`, `delete` and `rm-worktree`** also ask, in every repo with
  `kind = "github"`, whatever its `delivery`. They do so only if nothing else shows that
  a branch's work is safe, for the merged pull requests of all the task's branches in the
  repo, and fetch the heads that you don't have. If that fails, there's a warning, and
  the pull requests don't count. If a merged pull request doesn't have all of a branch's
  commits, the refusal says so. In a repo that `mh task sync` covers, it also names that
  command, for a branch that's from before a rebase of its pull request.
- **`mh task sync`** asks once, for all branches of the task, and [moves those with a pull
  request](#tasks) to where they are on GitHub.
- **[`mh cleanup`](#cleanup)** asks about leftover branches in every repo with
  `kind = "github"`, and shows their pull requests. In the same request, it asks whether
  those of your [review tasks](#review-tasks) are merged or closed.
  [`/mh:cleanup-branches`](#cleanup) has an agent read the branches that are `unique` even so.
- **A repo that `gh` can't see,** such as a private one of another account, has a warning
  of its own. Its pull requests stay as they were last known.
- **Changes** in the state, draft, review, checks, base or head go to the event log as
  [`pr.changed`](docs/events.md), once each, and so do new reviews and comments. If another
  command is changing the task, such as a landing, the next lookup logs them.

In `--json`, each of `prs` has `repo`, `branch`, `number`, `url`, `title`, `state` (`open`,
`merged` or `closed`), `draft`, `conflicts`, `base`, `head` (a commit), `review` (`none`,
`required`, `approved` or `changes-requested`), `checks` (`none`, `pending`, `passing` or
`failing`), `open_threads` (unresolved ones, among the first 100), `stack` (`number`,
`position` from 1 at the bottom, and `size`, or `null`), `merge_commit` and `merged_at` (`""`
and `null` until it's merged), `new_reviews`, and `as_of`, when GitHub was asked. `review` is
`none` if GitHub doesn't require one.

`new_reviews` has the [reviews and comments](#new-reviews-and-comments) by others that came
after the head commit was made and after the last thing that you wrote on the pull request,
oldest first. A review of the head commit itself is in it whatever that commit's date,
unless it's an approval. Approvals without inline comments and dismissed reviews are never
in it, and it's empty once the pull request is merged or closed. Each has `kind` (`review` or `comment`), `url`,
`author`, `own` (whether the account that `gh` uses wrote it, so always `false` here),
`state` (`commented`, `approved` or `changes-requested`), `commit` (the one that GitHub has
for the review, which can be older than the head at that time), `comments` (how many inline
ones) and `at`. A reply in a review thread is a review with one comment. A comment on the
pull request itself has `""` for `state` and `commit`, and 0 `comments`. mh reads the newest
20 reviews and the newest 20 comments.

##### What an open pull request needs

In the phases `delivering` and `rollout`, the open pull requests decide what the task needs,
unless the coordinator is working, waits for you or waits for agents. That holds without a
running coordinator too, and also if a harness is out of usage. The first of these that
applies to one of them wins:

| When | Attention |
|---|---|
| its checks fail, changes are requested, it has conflicts, or it has a [new review or comment](#new-reviews-and-comments) by someone else | `needs you: PR #12: checks failing`, `needs you: PR #12: review by octocat, 3 comments` |
| it's approved or needs no review, its checks passed or it has none, it isn't a draft, and no open one is below it in a stack | `needs you: PR #12 can be merged` |
| it's a draft whose checks passed or that has none | `needs you: PR #12 is a draft; mark it ready?` |
| anything else | `in review: PR #12: waiting for review, 3 open threads` |

- **A stack** is GitHub's. A pull request that isn't in one counts as stacked on another
  one of the task if its base is that one's branch.
- **Open threads** only show in the text. They often stay unresolved after an answer, so
  they never make a task need you.
- **The time,** as in `in review, 1h`, is since mh last logged a
  [change](docs/events.md) or a new review of that pull request.
- If the task's pull requests are in more than one repo, the text names the repo, as in
  `app PR #12 can be merged`.

##### New reviews and comments

A review or comment by someone else makes the task need you until it's dealt with, also if
it asks for no changes. The text names who wrote what's new, and counts the comments: those
in the code, and those on the pull request itself. If there's a review among them, everyone
is named under it, also someone who only commented, as in
`reviews by hubot and octocat, 4 comments`. With more than two people, it's
`reviews by octocat, copilot and 2 others, 9 comments`.

- **What counts:** reviews, replies in their threads, and comments on the pull request
  itself. An approval only counts if it has comments in the code. A dismissed review doesn't
  count, and neither does anything on a pull request that's merged or closed.
- **What deals with it:** a push, or anything that you write on the pull request after it, in
  any thread or as a comment. One answer deals with everything before it. Nothing is marked
  as read in mh.
- **What's yours** is what the account that `gh` is logged in to wrote. That includes what
  the coordinator posts for you, and what a bot posts with your token. A bot with an account
  of its own is someone else.

mh goes by what GitHub says about the head commit and about each review, so some cases come
out differently than you may expect:

- **A commit that you made before a review or comment and pushed after it doesn't deal with
  it.** GitHub only says when the head commit was made, not when it was pushed. The next
  commit that you push does, or an answer.
- **A rebase or a restack counts as a push,** also when GitHub rebases the pull requests
  above one that was merged. The reviews that waited on them no longer show, though nobody
  may have read them.
- **Only the newest 20 reviews and the newest 20 comments** of a pull request are looked at,
  and each reply in a thread is a review. With more than that since the last push, the count
  is too low. If 20 newer reviews follow your last reply, an older comment can show again.
- **A bot that comments on checks or coverage** counts like anyone else. There's no list of
  accounts to ignore.
- **Resolving a thread without an answer** or a push changes nothing.
- **A comment that's edited** isn't new again.

#### Delivering by pull request

For repos with `delivery = "pr"`, the coordinator plans the pull requests in `design.md`,
so approving the design also approves how the work is split. Then:

- **Before it opens any,** it shows you each one's branch, base, title and description, and
  waits for your yes. They're opened as drafts. For a task with GitHub issues, it also shows
  [which one closes each issue](#closing-github-issues).
- **When a review has arrived,** as `mh task status` [tells you](#new-reviews-and-comments),
  ask the coordinator to address it. It has what's clear fixed, asks you only about
  decisions, pushes, and reports what it did about each comment. It asks before it replies,
  marks a pull request ready or asks for another review.
- **Merging is yours.** It merges a pull request only if you ask for that one. After a merge,
  tell it, so that it updates those above.

#### Layers in a preview

For a repo with `delivery = "pr"`, `mh task preview` shows the layers: the task's branches
that are or become pull requests, each after the one that it builds on. They're the
branches that `task.toml` records or that a worktree of the task has checked out.

```
myapp: delivered by pull request
  final review:  notes/final-review.md, finished, 2h ago
                 covers every layer
  fix-foo -> main:
    pull request:  #12, open, draft, https://github.com/acme/myapp/pull/12
    head:          3c4f0f3b7d3f0d3c54c0f8d8a4c9e5b1a2d6e7f8, 2 behind origin/main
    commits:
      3c4f0f3b7d3f Add an event log
    files:
      +40 -2  log.go
    problems: none
  fix-foo-api -> fix-foo:
    ...
```

- **The base** is the one that the open pull request has, else the recorded one, else the
  default branch. If the base's own pull request was merged, or the base has nothing to
  deliver, the layer counts as based on what's below that. A base that's another branch of
  the task is compared as it is locally, and any other one as it is on `origin`.
- **Left out** are branches without an open pull request that have nothing to deliver: their
  base already has their changes, or their merged pull request has all of their commits.
- **Problems** are listed under the layer that they're about, and those of the whole repo
  before the layers. Being behind the default branch isn't one.

  | Check | Problem |
  |---|---|
  | `repo` | the repo isn't in the task or isn't configured, or its branches can't be read |
  | `fetch` | `origin` couldn't be fetched, or doesn't have the default branch; the rest is then from local refs |
  | `worktree` | the worktree has uncommitted changes, an unfinished operation such as a rebase or a merge, or no branch checked out, or the folder isn't a worktree of the configured checkout |
  | `base` | the layer below has commits that this one lacks, so it needs a rebase |
  | `remote` | `origin/<branch>` has commits that the layer lacks. `mh task sync` moves the branch if its pull request was changed on GitHub. After a rebase of your own, it's expected until you push. Or the layer's own pull request was closed without a merge. Or it was merged, and the layer has commits that aren't in its head, which need a new pull request, or that head isn't in the clone until `mh task sync` fetches it. One that only has the same name, from earlier work, doesn't count |
  | `merge-commit` | with `merge_style = "rebase"`, there's a merge commit among the commits |
  | `final-review` | with `final_review` on, the last final review is missing, hasn't finished, started with uncommitted changes, or doesn't cover the layer |

- **What a final review covers:** mh knows the commit that each worktree had when the review
  started, and that covers every layer in its history. So for layers that share a worktree,
  check out the top one first. The same change after a clean rebase of all of them still
  counts. After a rebase onto a merged lower one, those above it need a new review.
- **It changes nothing** but what it fetches: the default branch, the task's branches and
  their bases, as far as they're on `origin`. It asks GitHub once per run, for all branches
  together, whatever `github.max_age` is, and neither saves the answer nor logs changes. So
  it makes no difference to when `mh task status` asks. If GitHub can't be asked, there's a
  warning, and it uses what `mh task status` last found.
- **In `--json`,** the repo has `layers`, each with `branch`, `worktree` (`""` if it isn't
  checked out), `base`, `head`, `commits`, `files`, `pr` (`number`, `url`, `state` and
  `draft`, or `null`) and `problems`. The repo's own fields about a single worktree are
  empty, and `covers_head` in its `review` says whether that covers all layers.

#### Closing GitHub issues

If a task has a GitHub issue on record, from `--from`, `--issue` or `mh task add-issue`,
the coordinator closes it with your consent once the work has landed, whichever tracker
you use. mh itself closes nothing and never talks to GitHub about issues; the
coordinator uses `gh`.

- **Completed or not:** before a landing, the coordinator settles whether the task
  completes each issue or only contributes to it, and which of the task's repos the
  issue needs. The landing summary shows that, and what happens to the issue. An issue
  that the task only contributes to stays open.
- **After the landing** of the last repo that an issue needs, the coordinator looks at
  the issue. If it's still open, it offers to close it with a comment such as
  `Landed in <owner>/<repo>@<commit>.`, which GitHub turns into a link. You see the text
  first, and the harness [asks too](#gate-rules). For a repo that isn't on GitHub, the
  comment has no link. If you say no, the issue stays open.
- **Rollout work doesn't hold it up:** an issue closes once its work is on the default
  branch. The landing summary points out where rollout work is left, so you can keep the
  issue open.
- **Closing keywords** such as `Fixes <owner>/<repo>#12` go into a commit message only if
  the repo's commits already use them or you ask for one. GitHub then closes the issue at
  the push, without another question.
- **An issue in a repo that you can't write to** can't be closed this way. The
  coordinator tells you, and leaves it to you.

In a repo with `delivery = "pr"`, some of that is different:

- **The plan of the pull requests** that you approve has the same for each issue: whether
  the task completes it, which pull requests it needs, and what happens to it. For an
  issue that needs several repos, it says what has to be merged or landed first, since a
  merge on GitHub gets no warning from the coordinator.
- **One pull request closes a completed issue:** the last to be merged of all that the
  issue needs, which in a stack is the highest one that it needs. Its description has
  `Fixes <owner>/<repo>#12` from the start, without you asking for it. GitHub acts on that
  when this one is merged into the default branch, alone or with the whole stack, not when
  those below it are. The others say
  `Part of <owner>/<repo>#12`, which closes nothing. If a landing by `merge` comes last, no
  pull request gets the keyword.
- **Titles and commits get no closing keywords,** unless you ask for one in a commit. A
  squash merge puts both on the default branch, where a keyword would close the issue before
  the rest of the stack is merged.
- **A private issue isn't named in a public repo's pull request,** or in its commits, unless
  you want it in. The coordinator tells you with the plan.
- **Before a merge that would close an issue too early,** because it still needs another
  repo, the coordinator tells you and offers to take the keyword out first.
- **After the last merge,** it looks at the issue, and offers to close one that's still open
  with a comment such as `Landed in <owner>/<repo>#34.`, which names every pull request and
  every landed commit that the issue needed.

#### Splitting and combining tasks

To split work off a task, start a new one from the original's branch, then narrow
the original's `task.md` to what it keeps:

```sh
mh task new <name> --repos <r> --base <original's branch>
```

To combine two tasks, pick the one that survives and give it a worktree on top of
the absorbed task's branch, for each repo the absorbed task has work in. The
survivor's coordinator merges it like any other step. Then stop and archive the
absorbed task:

```sh
mh task add-worktree <survivor> <repo> --name <x> --base <absorbed branch>
mh task stop <absorbed>
mh task archive --absorbed-by <survivor> <absorbed>
```

Archive it before the survivor squashes its branches, or after the survivor has
landed with `mh task land`. In between, archive may need `--force`, since the
squash drops the absorbed commits from the survivor's branch.

### Prompts

```sh
mh role coordinator|reviewer|builder|explorer|task-summary|find-task-repos|cleanup-branches [--task <name|issue>] [--step N] [--phase <phase>|all]
mh role <role> --sections [--task <name|issue>]   # list the prompt's sections and where each comes from
```

Prints the prompt for a role: its sections, the playbook (coordinator only),
notes for the role's harness, a facts block built from your config and the task,
and [your own additions](#customizing-prompts). The task is `--task` (a name or
issue reference) if given, else `$MH_TASK`, else the task folder containing the current
directory. A `--task` that matches no task, several tasks, or a folder mh
doesn't manage is an error. So is a `$MH_TASK` that matches no task, which can
mean that a sandbox hides mh's config, and a role that [the task's type doesn't
have](#tasks). Other problems with `$MH_TASK` or the
current directory print a warning, and the prompt prints without a task.
`--step` is for the builder and explorer.

For the builder, explorer and reviewer, `mh role` prints the version for
[how the role runs](#how-roles-run) in the task, or in your config without a
task. For a separate process, that's what `mh agent run` sends before the brief.
For a subagent, it's what the [generated definition](#subagent-definitions)
holds, plus the list of worktrees. `--set roles.<role>.run_as=process` or
`=subagent` prints the other version if the role can run that way, and is a
config error if it can't, such as `=subagent` for a reviewer in another harness
than the coordinator's.

mh checks `--set` against your config before it applies the task's roles. If
your config has the role or the coordinator in another harness than the task, set
that harness too, and the models it needs.

The coordinator gets its instructions phase by phase, which keeps its context
small. By default it gets a core that's the same in every phase, plus the
instructions for the current phase, which is the `phase` in the front matter of
`progress.md`:

- without a task, that's `outline`;
- in a task without a `progress.md`, it's the first phase of the task's type, which is
  `outline` for a development task;
- if the front matter is missing or invalid, the prompt has every phase's
  instructions, and starts with a warning that gives the reason.

`--phase <phase>` prints one phase's instructions without the core, the notes
and the facts, for a coordinator that moves on to that phase. `--phase all`
prints everything. Neither updates the [files that mh
generates](#subagent-definitions) in the task folder. If those are out of date,
for example after you upgraded mh, a note at the end tells the coordinator to
run `mh role coordinator`, which does. The phases are those of the task's type. For
a development task, and without a task, they're `outline`, `design`,
`awaiting-approval`, `implementing`, `delivering`, `rollout` and `done`. For a [review
task](#review-tasks), they're `summary`, `reviewing`, `choosing`, `posted` and `done`.

In a session with [mh's hooks](#hooks),
`mh role coordinator` also makes the session the task's coordinator. If another
one is live, it prints only a notice that says so. In a [frozen](#setting-a-task-aside)
task it's refused, but for `--sections`.

`task-summary` is for any session, in a task or not. It has the agent say what a
task is, where it stands and what's next, without changing anything, and never
makes the session a coordinator. In Claude Code, `/mh:task-summary [task]` runs
it, and in a pi coordinator `/mh-task-summary [task]`.

`find-task-repos` is also for any session, before you create a task. It does not
resolve a task (`--task`, `--step` and `--phase` do not apply to it), never
makes the session a coordinator, and asks the agent to inspect the local main
checkouts of registered repos where `scoping = true`, list any skipped repos
(`scoping = false`), and end with a ready-to-run `mh task new` command without
changing anything. In Claude Code, `/mh:find-task-repos [issue]` runs it, and in a
pi coordinator `/mh-find-task-repos [issue]`.

`cleanup-branches` is for any session too, and like `find-task-repos` it resolves no
task and never makes the session a coordinator. It has the agent run
[`mh cleanup`](#cleanup), explain in a line each branch and worktree that's `unique`,
recommend what to do with everything that's listed, and delete only what you then name.
In Claude Code, `/mh:cleanup-branches [repo...]` runs it, and in a pi coordinator
`/mh-cleanup-branches [repo...]`. Without a repo, it's about all registered ones, also
those with `scoping = false`.

agy and fx have no command for any of these three.

#### Customizing prompts

Markdown files in `paths.roles_dir`, by default `roles/` next to `config.toml`,
adapt the prompts to how you work. `<type>` is a [type of task](#types-of-tasks),
`development` or `review`:

| File | Effect |
|---|---|
| `roles/_all.d/*.md` | added at the end of every role's prompt, in tasks of every type |
| `roles/<role>.d/*.md` | added at the end of that role's prompt in tasks of every type, after those from `_all.d` |
| `roles/<type>/<role>.d/*.md` | added at the end of that role's prompt in tasks of that type, after those from `<role>.d` |
| `roles/<type>/<role>/sections/<name>.md` | replaces one section of that role in tasks of that type |
| `roles/<type>/<role>.md` | replaces all of the role's sections in tasks of that type, except the protected ones |
| `roles/_all/sections/principles.md` | replaces the principles, a text shared by the coordinator's `locate`, or `role` in a review task, and the builder's `role` |
| `roles/_all/sections/commit-message.md` | replaces the commit-message rules, a text shared by the coordinator's `deliver` and the builder's `role` |
| `roles/<role>/sections/<name>.md`, `roles/<role>.md` | the same as with `<type>/`, for tasks of every type, and only for `explorer`, `task-summary`, `find-task-repos` and `cleanup-branches` |

The coordinator, the builder and the reviewer have prompts of their own in each type, so
a replacement for one of them has to be in a type's folder. The explorer's prompt is the
same in every type, so you can replace it for all of them or for one: a section in the
type's folder is used instead of the same section outside it, and `roles/<type>/explorer.md`
instead of every replacement outside it. While there's a `roles/explorer.md`, a section in
a type's folder is ignored, so use `roles/<type>/explorer.md` for a type that should differ
from it. `task-summary`, `find-task-repos` and `cleanup-branches` aren't roles of a type, so
files for them in a type's folder are ignored. Without a task, a prompt is the one for a
development task.

If you have files from before there were types, see [how to move
them](#moving-replacements-into-a-types-folder).

**Prefer additions.** A replacement doesn't get later improvements to the text it
replaces. An addition can also change a rule: say which one, and what you want
instead.

These are the sections, in prompt order. Those marked \* are protected: they hold
the approval points, or say what mh parses and how a review is recorded, so they
can't be replaced, but additions still apply.

| Role | Sections |
|---|---|
| coordinator | `locate`, `state`\*, `resume`, `gates`\*, `agents`, `sources`, `task-doc`, `design`, `approval`, `coordinate`, `steps`, `reviews`, `parallelism`, `deliver`, `pull-requests`, `delivered` |
| builder | `role`, `brief-rules`, `handoff` |
| explorer | `role`, `report` |
| reviewer | `role`, `scope`, `read-only`\*, `format`\* |
| task-summary | `role` |
| find-task-repos | `role` |
| cleanup-branches | `role` |

That's for development tasks, and for the roles that are in no type. A [review
task](#review-tasks) has its own. Their names are provisional until review tasks are
finished, except for those of the protected sections:

| Role in a review task | Sections |
|---|---|
| coordinator | `role`, `state`\*, `untrusted`\*, `gates`\*, `agents`, `summary`, `full-review`, `choices`, `posted`, `finish` |
| explorer | `role`, `report`, `untrusted`\* |
| reviewer | `role`, `scope`, `untrusted`\*, `read-only`\*, `format`\* |
| task-summary | `role`, `untrusted`\* |

`untrusted` says how to treat what other people wrote. The prompts of the explorer and of
task-summary are otherwise the same as in a development task.

`mh role <role> --sections` lists them with their source, and for the coordinator
with their phases, where `core` means every phase:

```
SECTION           PHASES                             SOURCE
locate            core                               built in
  principles      core                               built in
state             core                               built in, protected
…
design            design, awaiting-approval          replaced by ~/.config/mh/roles/development/coordinator/sections/design.md
…
facts             core                               built in
house.md          core                               added from ~/.config/mh/roles/_all.d/house.md
```

It lists every phase, whatever the task's is, and can't be combined with `--phase`
or `--step`. It doesn't make the session the task's coordinator. `pull-requests` is
always listed, but the prompt only has it, or your replacement, if the task has a repo
with `delivery = "pr"`.

- **Order:** additions come last, after the facts: those from `_all.d`, then `<role>.d`,
  then `<type>/<role>.d`, and in file-name order within each folder. They belong
  to the coordinator's core, so `--phase <phase>` leaves them out. A replaced
  section keeps its place and its phases.
- **Your files are plain text, not templates.** Braces have no special meaning, and
  mh fills nothing in. The facts give the task, its worktrees and the repos. In the
  prompt, each file's text follows a comment with its name, such as
  `<!-- from roles/_all.d/house.md -->`.
- **A replaced section also loses the shared texts inside it.** Replacing `locate`
  drops the principles and the rules for the task's files, replacing `deliver`
  drops the commit-message rules, and replacing the builder's `role` drops the
  principles and the commit-message rules. For a builder or explorer, replacing
  `role` also drops the rule to stop and report a broken tool, container or
  machine; for a reviewer, that rule lives in the protected `read-only` section.
  Replacing the coordinator's `sources`, or find-task-repos' `role`, also drops
  the rules for reading GitHub issues with `gh` and issues of [other
  trackers](#the-tracker-of-a-task), and replacing `deliver` those for
  [closing GitHub issues](#closing-github-issues). Replacing cleanup-branches' `role`
  drops the rules to delete only what you named, and to ask before each use of `--force`.
  For a process, replacing `role` for a builder or explorer also drops the rules
  against starting agents and writing through MCP servers; for a reviewer, those
  live in the protected `read-only` section. For a reviewer that's a subagent, so
  do the instructions to run `mh agent begin`, and those for `mh agent finish` are
  in the protected `format`.
- **A full replacement** (`<role>.md`) keeps only the protected sections, the
  harness notes, the facts and your additions. A full `coordinator.md` loses the
  whole workflow, playbook included, and has no phases: `--phase <phase>` only says
  that there's nothing more to load, the prompt doesn't warn about invalid front
  matter, and the [hooks](#hooks) don't remind the coordinator to load a phase's
  instructions.
- **Ignored files get a warning:** a replacement for an unknown or protected
  section, an empty replacement, section files next to a `<role>.md`, explorer
  sections in a type's folder while there's a `roles/explorer.md`, a top-level `_all.md`
  (use `_all.d/`), files or folders for a role that doesn't exist or that the type doesn't
  have, and a folder for a type that doesn't exist.
- **Builder, explorer and reviewer customizations** go into the
  [generated definitions](#subagent-definitions) (updated at each launch and
  each `/mh:new-task`) for subagents, and are read on each `mh agent run` for
  separate processes.
- **Upgrading replaced coordinator sections:** if you replaced `coordinate` or
  `reviews` from an earlier version, compare with the built-in text.
  `coordinate` is now mode-neutral and points to `agents`, while `reviews` moved
  the rule against substituting another role or harness to `agents` and added
  handling for `Checks not run` and `--resume` after a harness change, and an
  exception to the retry for a `limit:` line, which `agents` explains.
- **Upgrading to reviewers as subagents:** `agents`, `reviews`, `resume` and `deliver`,
  and the reviewer's `role` and `scope`, now also have a version for a [reviewer that's
  a subagent](#how-roles-run). If you replaced one, compare it with the built-in text,
  or set `run_as = "process"` for the reviewer in your profiles. An older `reviews` or
  `deliver` tells the coordinator to run `mh agent run reviewer`, which mh refuses then,
  and an older `role` tells the reviewer that its reply is saved as the findings, which
  it isn't.
- **Upgrading to closing GitHub issues:** `deliver`, `pull-requests` and `delivered` now
  have the rules for [closing a task's GitHub issues](#closing-github-issues), in a task
  that has any. If you replaced one, compare it with the built-in text.
- **Upgrading to stacked pull requests:** `deliver` no longer has the part about repos
  with `delivery = "pr"`. The new section `pull-requests` has it, with the [layers and
  their stacking](#layers-in-a-preview). If you replaced `deliver`, take that part out of
  your file, or the coordinator gets both. `design`, `resume`, `coordinate` and
  `delivered` have new text for a task with such a repo too, and task-summary's `role` now
  takes the state of pull requests from `mh task status`, since `progress.md` no longer has
  it. Compare those that you replaced with the built-in text.
- **Upgrading to GitHub as the tracker:** `locate`, `sources` and find-task-repos' `role`
  now also have a version for a [tracker of kind `github`](#the-tracker-of-a-task). If you
  use one and replaced such a section, compare it with the built-in text. What changes in
  the config is [there](#configuration).
- **A file that can't be read is an error:** `mh role` prints no prompt, and
  `mh agent run` doesn't start, since skipping the file could drop a rule you rely
  on. A coordinator doesn't start either if the file is for its subagents. That
  includes a broken symlink, and a file where a folder belongs. Working symlinks
  are followed. A replacement that has to be in a type's folder and isn't is the same
  kind of error, in a task of any type and without a task, and says where the file belongs.
  A file for a section that no type lets you replace is only ignored, with a warning, since
  it would have no effect in a type's folder either.
- Only `*.md` files count. Hidden files and other subfolders are skipped.

##### Moving replacements into a type's folder

Before there were types of tasks, every customization was directly in `roles/`. After you
upgrade mh, move what you have there once. All of it was written for what is now a
development task, so it goes to `roles/development/`. A `reviewer.md` or `coordinator.md`
that should apply to review tasks too has to be copied to `roles/review/`:

| What you have | What to do |
|---|---|
| `coordinator.md`, `builder.md` or `reviewer.md`, or a folder `coordinator/`, `builder/` or `reviewer/` with `sections/` | move it to `roles/development/`. Until then, that role has no prompt |
| `coordinator.d/`, `builder.d/` or `reviewer.d/` | it keeps working, but applies to tasks of every type. Move what's only about development work, such as rules for landing, commits or issues, to the folder of the same name in `roles/development/` |
| `explorer.md`, `explorer/` or `explorer.d/` | it keeps working, for tasks of every type. Move it if it's only for development tasks |
| anything for `_all`, `task-summary`, `find-task-repos` or `cleanup-branches` | leave it |

With replacements for the coordinator and the reviewer, for example:

```sh
cd ~/.config/mh/roles
mkdir -p development
mv coordinator reviewer.md development/
mh doctor
```

`mh doctor` fails for each replacement that's still in the wrong place, and says where it
belongs. Additions are valid in both places, so it only says how many each role has, and
`mh role <role> --sections` lists them. Until a replacement is moved, `mh role` and `mh agent run` fail for its role, and a coordinator
doesn't start if the role is one of its subagents.

### Headless agents

```sh
mh agent run builder  --brief <file> --out <file> --worktree <dir> [--step <n>] [--resume]
mh agent run explorer --brief <file> --out <file> [--resume]
mh agent run reviewer --brief <file> --out <file> [--resume]
```

Runs a role through its headless harness and saves its report or findings. The
role is a builder, explorer or reviewer that runs
[as a separate process](#how-roles-run), each with its own harness, model,
effort, timeout, permissions and services. `coordinator`, `task-summary`,
`find-task-repos` and `cleanup-branches` are usage errors (exit 2), since the
coordinator runs interactively and the others run in the session that asks for them. A role
that runs as a subagent is refused (exit 1), naming
`roles.<role>.run_as = "process"`, so the command never runs a role differently
from what the prompts say. For a reviewer, the error also says to load the
coordinator's instructions again, which may be from before it became a subagent.

`--out` must be in the `notes/` folder of a task made with `mh task new`, and
the harness runs from that task folder, with `MH_ROLE` set to the role and
[mh's blocks](#what-mh-blocks) in place. A fresh run sends the role's prompt and
then the brief. `--resume` continues the session saved by the last run for the
same `--out`, sending the brief as a follow-up round.

- **`--worktree` and `--step`** are for a builder only. `--worktree <dir>` is
  required and must point to one of the task's worktrees (recorded or unrecorded;
  symlinks work, subfolders don't). `--step <n>` is an optional positive number
  passed to the prompt as in `mh role builder --step`. Missing `--worktree`,
  either flag for another role, or `--step` below 1 is a usage error (exit 2); a
  path that isn't one of the task's worktrees exits 1.
- **One builder per worktree:** mh holds a lock on
  `.mh/runs/worktree-<dir>.lock` from before waiting for services until the run
  is recorded, and refuses a second builder process in the same worktree
  (exit 1). The kernel releases the lock if mh dies (if killed with SIGKILL, the
  harness process may keep running).
- **One role per `--out`, and `--resume`:** if the last run for `--out` had
  another role, mh refuses (fresh or resumed) and says to pick another file
  name. `--resume` also refuses if the last run was in another harness or, for a
  builder, in another worktree (telling you to run without `--resume` and name
  the earlier report or findings in the brief), if there's no saved session, or
  if the adapter never passes `{session}`. A fresh run in another harness or
  worktree drops the saved session before starting, so a failure before the
  harness starts can't leave an old session paired with a record for the new one.
- **While the task is [winding down](#winding-tasks-down),** mh refuses to start a run
  (exit 1), and only you can end that, with `mh task run` or `mh up`. A run that waits for
  a service then fails, before its harness starts. Runs that have started go on, until
  `mh down` reaches its time limit; one that it stops shows as `interrupted`. In a
  [frozen](#setting-a-task-aside) task, mh refuses to start a run too.
- If the role's model or harness [needs services](#services), mh first takes a
  place in each and starts those that aren't up. The run waits while all
  `max_parallel` places of a service are taken, and keeps its own until it has
  ended. What mh waits for goes to stderr, and `mh task status` shows it. The
  wait doesn't count towards `roles.<role>.timeout` (`2h` for builders, `30m`
  for explorers and reviewers).
- With a coordinator in fx, and unless stderr is a terminal, mh prints a line a
  minute there for as long as the run takes, waits for a service included:
  `mh: still running after 3m`. fx takes a subagent's command that prints nothing
  for a while for one that may hang, and wakes the coordinator to say so.
- mh records every worktree's HEAD and status before and after the run, and
  warns `HEAD or status changed during the run in: <dirs>` if any changed — for
  a builder, only *other* worktrees trigger that warning. For a builder's own
  worktree, mh warns if uncommitted changes remain after the run (even if they
  were there before), if history was rewritten (the old HEAD isn't an ancestor
  of the new one), or if the worktree can't be read or its commits listed. It
  also warns if `--out` itself changed during the run.
- A **reviewer** run whose `--out` matches `notes/final-review*.md` is a
  **final review**, and landing relies on that name. A builder's report with a
  matching name, such as `notes/final-review-fixes-report.md`, does not count as
  a final review. A repo with `final_review` on (see
  [Configuration](#configuration)) needs the task's last final review to have
  finished, and to cover the commit to land, unless `mh task land` gets
  `--unreviewed`. It covers the HEAD that the worktree had when the review
  started, after any wait for a service, if there were no uncommitted changes,
  and the same change after a squash or a clean rebase. `mh task preview` shows
  whether it does. A review's `## Summary` also includes a `Checks not run:`
  line listing any checks, such as tests, that the reviewer couldn't run and why.
- After `roles.<role>.timeout`, or on Ctrl-C, the harness's process group gets
  SIGTERM, then SIGKILL 10 seconds later. Ctrl-C also ends a wait for a
  service, and the service keeps running if mh has started it. `mh task status`
  shows a run that Ctrl-C or a shutdown ended as `interrupted`.
- **Success:**
  - *Reviewer:* the response from its last `## Summary` line on replaces `--out`
    (the whole response, with a warning, if there's no such line). mh prints
    `findings: <path>`, `session: <id>`, any warnings, and the `## Summary`
    section.
  - *Builder and explorer:* the whole final response replaces `--out`. mh prints
    `report: <path>`, `session: <id>`, any warnings, and (for a builder, when
    readable) `commits: <n> in <worktree>` with up to the last 20 added commits
    (`… <n> earlier` if more; commits in HEAD afterwards that weren't in it
    before, so rebases and amends count), followed by up to 60 lines of the
    report (`… <n> more lines in <path>` if longer).
- **Failure** (the harness didn't start, a non-zero exit, a status outside the
  adapter's `success` values, an empty or unparseable response, a timeout or an
  interrupt): `--out` is left alone, and mh prints `REVIEW FAILED: <reason>` for
  a reviewer or `RUN FAILED (<role>): <reason>` for a builder or explorer, any
  warnings, the session (if any), the log path and the log's last 15 lines to
  stderr, and exits 1. For a non-zero exit, the reason is `exit status N`. With
  JSON output, the harness's own message follows: the first line of the
  adapter's `error` field or, without one, of the response, cut to 200
  characters. agy says what went wrong in the first, and Claude Code in the
  second.

  If the harness is out of usage, and its adapter has a `limit` table that says
  how to tell (agy's does), the next line says until when:
  `limit: out of agy usage until 23:09 (in 37m)`. The time is local, rounded up to
  the minute, and has the date if it isn't today: `until Jan 16 01:09`. If the
  harness didn't say, it's `limit: out of agy usage, reset time unknown`. The run's
  record and its `run.failed` [event](docs/events.md) have the limit too.
- **If a service can't be used,** the run fails in the same way before its
  harness starts. Instead of the log, mh prints the last 15 lines of the
  service's output, and the reason says where the rest is.
- State lives in `<task>/.mh/runs/<out-name>.*`: `.session`, the harness's
  stdout (`.json`) and stderr (`.log`), the prompt sent (`.prompt.md`), and a
  record of the run (`.toml`), plus `worktree-<dir>.lock` while a builder runs.
  A fresh run that started but reported no session discards the saved one, so it
  leaves nothing to `--resume`. If [mh picks the session ID](#headless-harnesses),
  `.session` has it from the harness's start, and a fresh run whose harness
  command can't be started leaves none. A run that fails on a service leaves the
  earlier session as it was, whoever picks the ID.

A reviewer that runs as the coordinator's subagent records its review itself,
with two commands:

```sh
mh agent begin reviewer --brief <file> --out <file>
mh agent finish --out <file> --review <id> <<'MHEND'
<findings>
MHEND
```

- **`begin`** records every worktree's HEAD and status in
  `.mh/runs/<out-name>.begin`, and prints the brief, the path of earlier
  findings in `--out`, if any, and the exact `finish` command to run from the task
  folder, with the review's random ID. No line of the findings may start with
  `MHEND`, which would end them early. `--out` follows the same rules as for
  `mh agent run`. It's refused (exit 1) for a reviewer that isn't a subagent, in
  a process that `mh agent run` started, and where mh can't see the harness that
  runs it, as in agy's sandbox, and while the task is [winding
  down](#winding-tasks-down) or [frozen](#setting-a-task-aside). `finish` still works then. Beginning again for the same `--out` replaces the
  review that was begun before, and so does `mh agent run`: the older review can't
  be finished any more.
- **`finish`** saves the findings on stdin to `--out`, from their last
  `## Summary` line on, records the run, and prints the path, any warnings and the
  summary. The warnings are the same as for a process: worktrees or `--out`
  changed since `begin`. It needs the ID from `begin` in `--review`. If another
  review has begun for `--out` since, it saves nothing and exits 1, so that a
  reviewer that was replaced can't have its findings recorded for commits it
  never saw. Without an open review, or without a `## Summary` line, it does the
  same; in the second case, the findings can be sent again. It doesn't read them
  from a terminal.
- The review covers the commits that the worktrees had at `begin`, and only counts
  once `finish` has succeeded. mh doesn't run the reviewer, so there's no timeout,
  no `--resume`, no `limit:` line, and no service that's started for it.
- **Nothing of mh's own keeps such a reviewer from landing or pushing.** It runs in
  the coordinator's environment, `MH_ROLE` included, so none of
  [mh's blocks](#what-mh-blocks) apply to it. Only the harness's
  [gate rules](#gate-rules), which ask you, and the reviewer's prompt do.
- **Permission prompts:** unless your own rules or hooks ask for one, Claude Code runs
  both commands without a prompt, with one exception. In its manual mode, it always
  asks about a command of more than 10,000 characters, so also about a `finish` with
  findings that long, and no rule prevents that. In auto mode, it doesn't. agy needs
  the rules of the [recommended settings](#coordinators-in-agy) in your config.
  Without the one for `finish`, agy may ask, and a subagent's prompt expires after 60
  seconds. If a
  prompt is denied or expires, the reviewer has instructions to keep its findings, so
  that the coordinator can ask you and then have it run the command again. fx has no
  such prompts in `auto`: in our tests it reviewed both commands itself, and let all of
  them run, with findings of up to about 20,000 characters.
- From `begin` to `finish`, `mh task status` shows the review as `running`. If it
  never finishes, it becomes `interrupted` once the harness has exited, or once
  the coordinator is idle and the harness says that no subagent runs. Until mh
  knows that, a review whose reviewer is gone still shows as `running`: during
  the coordinator's turn, after an interrupted one, while any other subagent
  runs (which `attention:` may then leave out), after `/clear` until the harness
  exits, and in agy also while a command runs in the background. An fx without
  [hooks](#hooks-in-fx) tells mh nothing about its subagents or turns, so there it stays
  `running` until fx exits; ask the
  coordinator to look whether the reviewer still works. The other way
  round, a review that's still being worked on can show as `interrupted` if you
  resumed another conversation in the same process.
- `mh task land` refuses a final review without a `finish`. While that review
  shows as `running`, it says that the reviewer hasn't handed in its findings:
  wait for it, or if it's gone, run the review again.

### Running the coordinator

The coordinator runs in the harness that the task's
[profile](#profiles-and-per-task-roles) or roles name for it, which must be an
interactive one: `claude-code`, `agy`, `pi` or, as an experiment, `fx`. `task new`
records it in `task.toml` when it creates the task, so a later config change doesn't
move the task to another harness. Claude Code is launched as

```sh
claude --model <model> --effort <effort> [launch_args...] --allowedTools <rule>... \
       --plugin-dir ~/.local/share/mh/claude-code/plugin '/mh:new-task [source]'
```

with the coordinator's model and effort, if it has any, and extra arguments from
`harnesses.claude-code.launch_args`. The rules let [some of mh's commands](#gate-rules)
run without a prompt, and add to those of an `--allowedTools` in your `launch_args`.
`--plugin-dir` is last because `--allowedTools` takes any number of values, so it would
take the initial prompt for one more rule. The plugin is generated by mh, and
regenerated whenever it's out of date. Its `/mh:new-task` command runs
`mh role coordinator` and passes the source along; `/mh:task-summary` does the same with
`mh role task-summary` and the task's name or issue reference, `/mh:find-task-repos` with
`mh role find-task-repos` and an issue, URL or free-text request, and `/mh:cleanup-branches`
with `mh role cleanup-branches` and the names of repos.
`mh task run --continue` puts `--resume <session>` in place of `/mh:new-task`.

agy is launched as

```sh
env -u SSH_CONNECTION -u SSH_CLIENT -u SSH_TTY \
    agy --no-server [--model <model> [--effort <effort>]] [launch_args...] -i '/mh-new-task [source]'
```

with `harnesses.agy.launch_args`, and with files generated in the task folder
instead of a plugin. The `env -u` part comes from `harnesses.agy.unset_env`, and
is there so that agy finds [its login](#agys-login-and-ssh). In tmux, it's part
of the typed command, so the pane's shell keeps the variables, and a shell alias
or function named `agy` isn't used. The terminal runner removes the variables
itself. `--no-server` gives each window its own agy process, even if your agy
settings share one between them: `mh task stop` ends that process.
`mh task run --continue` puts `--conversation <id>` in place of `-i` and its
prompt. [Coordinators in agy](#coordinators-in-agy) covers its setup.

pi is launched as

```sh
pi [--model <model>] [--thinking <effort>] --no-approve [launch_args...] \
   -e ~/.local/share/mh/pi/mh.ts '/mh-new-task [source]'
```

with `harnesses.pi.launch_args`. `-e` loads mh's extension for pi, which mh writes
at each launch if it's missing or not what this mh generates. It has the commands
`/mh-new-task`, `/mh-task-summary`, `/mh-find-task-repos` and `/mh-cleanup-branches`,
mh's [hooks](#hooks), and a tool that runs processes in the background. `--no-approve`
keeps pi from asking whether you trust the task folder. `mh task run --continue` puts
`--session <file>` in place of the prompt.
[Coordinators in pi](#coordinators-in-pi) has the rest.

fx is launched as

```sh
fx [--model <model>] [--effort <effort>] [launch_args...] '$mh-new-task [source]'
```

with `harnesses.fx.launch_args`, and also with generated files in the task folder.
`mh task run --continue` puts `--resume <id>` in place of the prompt.
[Coordinators in fx](#coordinators-in-fx) covers its setup, and what doesn't work
there, with and without hooks.

Whatever the harness, the coordinator loads its prompt by running `mh`, so `mh`
must be on your `PATH`; mh warns when it isn't, or when it's a different binary.

The runner (`runner.kind`) decides where the session runs:

- **tmux** (the default) opens a window named after the task, with the task
  folder as working directory and two panes: a shell and the coordinator. With
  `runner.tmux.split = "side-by-side"` (the default) the shell is on the left and
  the coordinator on the right; with `"stacked"`, the coordinator is on top and the
  shell below. A change applies to windows and coordinator panes opened from then
  on. Pinned windows are always side by side. Both panes get `MH_TASK` and
  `MH_TASK_DIR`, and the coordinator pane also `MH_ROLE=coordinator`. With
  `runner.tmux.layout = "per-project"` (the default) the window goes into the
  session `runner.tmux.home_session`; with `"single"`, into `runner.tmux.session`.
  mh creates the session if needed and appends the window. If you're attached to
  the tmux session that mh runs in, it then switches to the window. Otherwise,
  such as outside tmux or in a detached session, it prints the `tmux attach`
  command. The window and the coordinator's pane are recorded in
  `.mh/runner.toml`. With `runner.tmux.zoom = true` (default `false`), the
  coordinator's pane is active and its window is zoomed around it when a task
  window opens or the coordinator pane is created or reused, so pressing Enter in
  it resumes the task right away. The shell pane stays in the window; `prefix z`
  toggles the zoom to get back to it. Pinned windows, service windows and
  unmanaged-folder windows are not zoomed, and neither are windows mh only finds
  open, or when the coordinator pane is mh's own, busy or still starting.
- **terminal** runs the coordinator in the
  [current terminal](#the-current-terminal), in place of `mh`. It doesn't need
  tmux. Its old name, `foreground`, still works, but `mh doctor` warns about it.

If the coordinator needs [services](#services), mh starts them first.

```sh
mh up [--resume] [--dry-run]
```

Opens the tmux windows that are missing, for example after a reboot. It leaves
existing ones alone, except to restart the coordinators that `mh down` stopped, so it's
safe to run again:

1. the windows in `[[runner.tmux.pinned]]` (see [Configuration](#configuration)),
   in config order, each running its `panes` commands. One counts as open if its
   session has a window with its name, and is skipped if its `dir` isn't an
   existing folder;
2. one window per active task that isn't [frozen](#setting-a-task-aside), oldest first,
   unless a session already has a window with the task's name. The coordinator's `/mh:new-task` command
   (`/mh-new-task` in agy and pi, `$mh-new-task` in fx) is typed but not run, so pressing
   Enter in its pane resumes the task; `--resume` runs it. In a phase that needs no session,
   a task gets no command, even with `--resume`, and is listed with the phase, such as
   `phase done`. The task's type says which phases these are: in a development task, only
   `done`, where `mh task status` says whether it's ready to archive, and in a review task
   `posted` and `done`. A task whose coordinator is running is skipped. So is a task with the
   same name as a pinned window: rename the pinned window. mh can't see a coordinator in an [fx without
   hooks](#what-mh-cant-see-in-fx) that runs without a window, so for each window that it
   opens for one, a note says that another may be running;
3. one with two plain shells per `unmanaged` task folder, split like the others
   (`runner.tmux.split`), and not zoomed.

It prints what it created, restarted, found open, skipped or couldn't open, then, outside
tmux, the `tmux attach` command. It exits 1 if anything failed. `--dry-run` only
prints what it would do.

It needs the tmux runner. With the terminal runner it exits 1, and lists the
`mh task run` command of each task that you can resume.

**After [`mh down`](#winding-tasks-down),** the tasks that it stopped are marked as winding down, and mh starts
no agents in a marked task. `mh up` lifts the marks, also with the terminal runner and
while a coordinator still runs, and names those tasks on stderr. `--dry-run` lifts none,
and names the tasks where a real run would.

- **If the coordinator was stopped and the task's window is still open,** `mh up` types
  the coordinator's command into its pane there, or into a new pane if that one was
  closed, and lists the task as `restarted`. As for a new window, `--resume` also runs it.
- **If the pane isn't free,** for example since another program runs in it, the task is
  listed as `already open` with the reason, nothing is typed, and the task stays marked.
  Once the pane is free, the next `mh up` starts the coordinator there. In
  [fx](#what-mh-cant-see-in-fx), what runs in the pane may be the coordinator itself, so
  there the mark is lifted anyway, and `mh task run` starts a coordinator later.
- **A task in a phase that needs no session,** such as `done`, gets no command here either.
- **If the coordinator can't be started,** the task is listed as `FAILED` and stays marked,
  so the next `mh up` tries again. So does a task that's skipped since a pinned window has
  its name.
- **An agent can't lift the mark of its own task.** If one runs `mh up`, the task is listed
  with `still winding down`, and no coordinator is started in it. Run `mh up` in another
  terminal instead. If mh can't tell whether an agent runs it, the mark stays too, and
  the task is `FAILED` unless its coordinator is running.

```sh
mh install claude-code [--global]
```

Generates the plugin and checks it with `claude plugin validate`. Sessions mh
launches load the plugin with `--plugin-dir`, so they need nothing else. With
`--global`, it also installs the plugin for your user, through a local
marketplace named `mh`, so `/mh:new-task`, `/mh:task-summary`,
`/mh:find-task-repos`, `/mh:cleanup-branches` and the hooks below work in Claude Code
sessions you start yourself. Run it again after upgrading mh to update that copy.

#### Winding tasks down

```sh
mh down [--wait <duration> | --now] [<task>...]
```

Stops your tasks so that you can go on with them later, for example before you shut the
computer down. Without arguments, that's every task in which something runs, except for
[frozen](#setting-a-task-aside) ones. For each:

1. **It marks the task as winding down.** From then on, mh starts no agents and adds no
   worktrees or branches in it, and the [hooks](#hooks) tell the coordinator to start nothing new,
   bring `progress.md` up to date and end its turn.
2. **It waits** while the coordinator is in a turn or at a permission prompt, and while
   agents run. A line on stderr says what each task waits for.
3. **It stops the task's sessions** once they're idle and no agent runs, as `mh task stop`
   does. They get a few seconds first, and 10 after the end of a run, in which the
   coordinator can still take a result. A coordinator that waits for your answer or
   approval is idle too: the question is in `progress.md`. Background commands that aren't
   agent runs, such as a test suite or a dev server, aren't waited for, since some never
   end.

**At the time limit,** mh stops what's left: first the `mh agent run` processes, then the
sessions. The limit is `down.wait` in the [config](#configuration), 10 minutes by default,
or `--wait`, such as `--wait 30m`. `--now` waits for nothing, like `--wait 0`.

**If mh stopped the coordinator in its own turn,** it saves the task's documents to
[their history](#hooks), as the end of the turn would have. Otherwise it leaves the history
alone, so the next coordinator is still told what you've changed in `task.md` or
`design.md` since the last turn. If `task.toml` names a type that this version of mh
doesn't know, it warns that it can't save them.

**Ctrl-C** ends the command and stops nothing more. The tasks keep winding down: run
`mh down` again to finish, or `mh up` to call it off.

```
TASK            STATUS       DETAIL
abc-12-parser   stopped      implementing; next: start step 3
abc-15-login    interrupted  stopped in a turn at the time limit; step 2 implementing, notes/step-2-review.md (reviewer)
abc-20-docs     not running
abc-31-search   NOT STOPPED  fx doesn't report its sessions: quit the coordinator in pane %12
stopped 1, interrupted 1, not running 1, not stopped 1
continue them with: mh up --resume
```

- **`stopped`:** nothing was cut off that mh knows of. The detail is the phase, and what
  comes next. A coordinator in pi, agy or fx may still have had a background command: only
  Claude Code reports those to mh.
- **`interrupted`:** mh stopped a turn, a subagent or a run, or a session that had
  background commands, and the detail names it. Of background commands, it has only the
  number, as in `1 background command`. During a turn, mh can't tell which subagents and
  background commands still run, so for a coordinator in a turn it only names the steps in
  progress, and the others may have been cut off too. The next coordinator finds out from
  the task's files. A review that was cut off usually has to start over.
- **`not running`:** nothing ran, so the task isn't marked either.
- **`NOT STOPPED`:** something still runs, or may, and the detail says what you can do.
  - In an [fx without hooks](#what-mh-cant-see-in-fx), mh can't stop a coordinator, or tell
    whether one works or has been told. It waits for the runs, then names the pane to quit
    fx in. Without a pane to look at, it can't tell whether a coordinator runs, also if
    none does.
  - In other harnesses, that's a session whose process mh can't identify, a program in the
    coordinator's pane that mh has no session of, such as an agy or fx that hasn't had its
    first prompt, or a process that didn't end.
- **`started again`:** `mh up`, `mh task run` or a new coordinator called the wind-down off
  meanwhile, so mh left the task alone.
- **`frozen`:** `mh task freeze` wound the task down and froze it meanwhile.

If you name a task that's frozen already, a note on stderr says so, and mh leaves it alone.

It exits 1 unless every task is `stopped`, `interrupted`, `not running` or `frozen`. The windows stay
open, and `mh up` starts the coordinators in them again. With the terminal runner, the last
lines are the `mh task run` commands instead.

**It can wait longer than it has to:** if mh can't tell how many subagents run, such as
after you interrupted a turn, and `progress.md` has a step in progress, it waits until the
limit. So it does for an agy coordinator whose turn you interrupted with Esc. The line on
stderr shows what it waits for; use Ctrl-C, then `--now`.

It's refused from inside a session that it would stop, and for builders, explorers and
reviewers.

#### Setting a task aside

```sh
mh task freeze [--note <text>] [--wait <duration> | --now] <task>
mh task unfreeze <task>
```

A **frozen** task is one that you've set aside for a long time. It keeps all it has: its
folder, worktrees, branches and uncommitted changes. Its mark is `.mh/frozen.toml`, with
the time and an optional note. Unlike a [wind-down](#winding-tasks-down), which is for one
night, neither `mh task run` nor a new coordinator ends it.

**`mh task freeze`** first winds the task down as [`mh down`](#winding-tasks-down) does, so
the coordinator can bring `progress.md` up to date before it's stopped. `--wait` and `--now`
are the same as there. Once the task is down, mh marks it as frozen and closes its tmux
window, with whatever else runs there. As with `mh task archive`, a window that only shares
the task's name stays open.

```
$ mh task freeze abc-12-parser --note "waits for the new API"
abc-12-parser is frozen: /home/<you>/tasks/abc-12-parser
  note: waits for the new API
bring it back with: mh task unfreeze abc-12-parser
```

- **`--note`** says why you set the task aside, in one line. On a task that's already
  frozen, it replaces the note, and `--note ""` removes it. Nothing else changes then.
- **If the task isn't down,** it isn't frozen either: a session couldn't be stopped, the
  task was started again meanwhile, or you ended the wait with Ctrl-C. The command says
  why and exits 1, and `mh down` would have left the task the same way. Run it again to
  finish.
- **In an [fx without hooks](#what-mh-cant-see-in-fx),** only the coordinator's pane shows
  mh whether a coordinator runs. If fx, or anything else but a shell, runs there, the task
  isn't frozen until you quit it. Without such a pane, as with the terminal runner, mh
  can't tell, and freezes the task with a warning: if a coordinator does run, quit it
  yourself, since mh can neither stop it nor tell it that the task is frozen.
- It's refused from inside a session that it would stop, so a coordinator can't freeze its
  own task: run it in another terminal.

**`mh task unfreeze`** removes the mark and starts nothing. It fetches the default branch of
each of the task's repos, and shows how far each worktree is behind. A fetch that fails is a
warning, and the numbers then come from what was fetched before. For a [review
task](#review-tasks), it fetches nothing: it shows the pull request and the commit of each
worktree, and names [`mh review refresh`](#refreshing), which looks for new ones.

```
$ mh task unfreeze abc-12-parser
abc-12-parser is no longer frozen (since 2026-09-14 17:20, 106d)
  note: waits for the new API
WORKTREE  BRANCH         BEHIND            STATE
myapp     abc-12-parser  12 (origin/main)  3 ahead, uncommitted changes
continue with: mh task run abc-12-parser
```

If the task isn't frozen, it says so and exits 0. An agent of the task can't run it. Both
commands are refused for builders, explorers and reviewers.

After a long time, your harness may have deleted the coordinator's conversations. `mh task run`
and `mh up --resume` don't need them: they start a new one from the task's files.
`mh task run --continue` reopens the last one that's left, and exits 1 if there's none.

mh starts nothing in a frozen task:

- `mh task run`, `land`, `add-repo`, `add-worktree` and `add-branch`, `mh task new` with its name,
  `mh agent run` and `mh agent begin` are refused (exit 1), and the error says since when
  the task is frozen.
- So is `mh role coordinator`, so in a session that you start by hand in the task's folder,
  `/mh:new-task` loads no instructions. If a coordinator does run there, for example in a
  conversation that you reopened, the [hooks](#hooks) tell it with every prompt that the
  task is frozen and that it should start nothing.
- If mh can't read the mark, the task counts as frozen, and the error or a warning names
  the file. The `frozen` field in the JSON is `null` then.

These leave frozen tasks out:

- `mh task list` only has their number, in its last line. `--frozen` and `--all` list them,
  and only ask GitHub about their [pull requests](#pull-requests) with `--refresh`.
- `mh up`, also with `--resume`, opens no window for them, and doesn't mention them.
- `mh down` leaves them alone, also if you name one. If you reopened a conversation in one
  by hand, `mh task stop` ends it.
- The shell doesn't complete their names for `mh down` and `mh task run`, `freeze`, `land`,
  `add-repo`, `add-worktree` and `add-branch`. For `unfreeze`, it completes only theirs.

Everything else works as before, `mh task archive` and `mh task delete` included. For
`mh cleanup`, `mh doctor` and `mh profile`, a frozen task is an active one: its branches and
worktrees are in use, its roles and repos are checked, and its profile counts. Only its
generated files aren't checked, since mh writes them again when the task next runs.
`mh task status` shows since when the task is frozen, and the note, and looks up its pull
requests as for any other task.

#### The current terminal

`mh task new --here` and `mh task run --here` start the coordinator in the
current terminal once, whatever `runner.kind` is. They work without tmux too. The
terminal runner does the same every time.

- **If a coordinator is running,** mh doesn't start another. It says where that one
  is, and exits 1. (`mh task new` never exits 1 for this, since the task itself is
  ready.)
- **Without a terminal,** as when an agent or a script runs mh, nothing is started or
  written, and mh prints the command for you to run:

  ```
  not started: there's no terminal here. In a terminal, run:
    mh task run fix-login
  ```

  The command repeats `--continue`, `--here`, `--profile`, `--role` and the flags per
  role if you gave them. The task's roles weren't changed either.

  `mh task new` still creates the task and exits 0; `mh task run` exits 1. mh needs a
  terminal for both input and output. One that a coordinator's harness, `claude`,
  `agy`, `pi` or `fx`, gives to a command that it runs doesn't count. mh recognizes the
  harness by its process name, so not one that runs as `node`, for example.
- **With the tmux runner,** `--here` also refuses if something other than a shell
  runs in the coordinator's pane of the task's window, since that may be a
  coordinator that mh doesn't know of, or if mh has just started one there that
  isn't up yet. An idle window stays as it is.
- **If the coordinator needs [services](#services),** mh starts them once none of the
  above applies, and waits here until they're up. If one can't start, or you press
  Ctrl-C, the coordinator doesn't start, and mh prints the command to try again.
  Nor does it if another one has started in the meantime. mh knows of that one only
  once its session has started, so two that wait for the same service can both start.
  `runner.kind` decides where a service runs, also with `--here`.

In every harness but an fx without hooks, the other commands treat such a coordinator
like any other: `mh task status` shows it, `mh task stop` ends it, and if it runs inside
tmux, a later `mh task run` with the tmux runner goes to its pane. `mh task archive`
leaves your window open.

agy and fx report no session to mh before its first prompt. Until then, mh doesn't know
of a coordinator that you started this way, and another `mh task run` can start a
second one. In an fx without hooks, that's so [for as long as it
runs](#what-mh-cant-see-in-fx):
`mh task status` says `unknown`, and `mh task stop` doesn't end it.

#### Subagent definitions

For each role that runs as a [subagent](#how-roles-run) of the coordinator
(`mh-builder`, `mh-explorer` and `mh-reviewer`, for those that run in the
coordinator's harness), mh generates a definition in the task
folder: in `.claude/agents/` for Claude Code, in `.agents/agents/` for agy, in
`.fx/agents/` for fx. pi has no subagents, so a task with a pi coordinator gets none. A
role that runs as a separate process gets no definition, since it may use a model that
a definition can't name; if a role later becomes a process, an older definition stays in
place, unused, and `mh doctor` ignores it. In an fx without [hooks](#hooks-in-fx), mh
removes it instead, if it's still as mh wrote it, since it can't tell a running
coordinator about the change. A role that the task's type doesn't have gets no definition
either. Each definition
holds the role's full prompt for the task, [your
customizations](#customizing-prompts) included, and the role's
model, and in Claude Code and fx its `effort`, if set. For a role without
a model, that's `inherit`: the coordinator's model. In fx, the definition leaves the
model out then, which means the same. The prompt is what `mh role <role>` prints while
the role runs as a subagent, without the worktrees, which can change during a session;
the coordinator's brief names the one to use. In
Claude Code and fx, none of them can start subagents, and the explorer and the reviewer
also have no file-editing tools. They keep your MCP servers and skills. In agy,
too, only the builder has file-editing tools.

mh writes the definitions if they're missing or out of date: at each launch, and
when the coordinator runs `mh role coordinator`, as `/mh:new-task` does. In fx, if
mh has no record of the coordinator, that's whenever the command runs with the
environment that mh gave the coordinator's pane. Your changes to them are overwritten;
other files in `.claude/`, `.agents/` and `.fx/` are left alone, apart from those that
mh generates itself, such as the [gate rules](#gate-rules). When you [change the coordinator's
harness](#profiles-and-per-task-roles), mh removes the files it generated for the
old one, unused definitions included. Claude Code doesn't notice a changed definition during a session. If
`/mh:new-task` changes one, for example after you upgraded mh or edited the config,
the coordinator asks you to run `/reload-plugins`.

#### Gate rules

The prompts tell the agents to ask you before they land, delete or post anything. In
Claude Code and agy, mh also has the harness ask, and in pi, mh's extension asks. So these
commands bring up a prompt, whether the coordinator or a subagent runs them ([fx](#hooks-in-fx)
differs, as described below):

- `mh task land`, `mh task archive`, `mh task delete` and `mh cleanup delete`;
- `gh issue create` and its alias `gh issue new`, `gh issue edit`, `gh issue comment`,
  `gh issue close`, `gh issue reopen`, `gh issue delete`, `gh issue transfer` and
  `gh issue artifact delete`, also in a task without a GitHub issue;
- `gh pr merge`, `gh pr ready`, `gh pr review`, `gh pr comment`, `gh pr close`,
  `gh pr reopen` and `gh stack merge`, also in a task without a `pr` repo;
- `git push` and `git -C <dir> push`, unless one of the task's repos has `pr`
  delivery, where every follow-up push would ask. In a [review task](#review-tasks), they
  always ask.

**They prompt in auto mode as well.** So a landing asks you twice: in the
conversation, where you can still change the commit message, and then in a prompt
with the exact `mh task land` command.

**No rule covers** `gh pr create` and `gh pr edit`, `gh stack submit`, `gh stack sync`
and `gh stack push`, or `git push` in a development task with a `pr` repo. Before it opens pull
requests, the coordinator asks you in the conversation to approve a PR plan. That also
covers `git push --force-with-lease` to the task's own PR branches, and the force-pushes
that `gh stack` makes to them. Any other force-push needs a yes of its own.

**In Claude Code,** the gate rules are permission rules in `<task>/.claude/settings.json`.
In a task with a Claude Code coordinator, a [headless](#headless-harnesses)
Claude Code process also reads them; without a terminal, `ask` rules mean
"refused" even with `permissions = "full"`, so commands the agent types itself
are refused there (a push inside a test suite still works).

These commands run without a prompt: `mh role`, `mh task status`,
`mh task preview`, `mh task diff` and `mh task transcript`, which only report, and
`mh agent begin` and `mh agent finish`, with which a reviewer that's a subagent
[records its review](#headless-agents). Of those that report, `preview` also fetches the
default branches and, in `pr` repos, the task's own. `preview` and `status` ask GitHub about
[pull requests](#pull-requests), and `status` records the answer in the task's `.mh/`. mh
allows them on the [command line](#running-the-coordinator) of each launch, not in the
file, because Claude Code would then ask whether you trust every new task folder, even below one
you already trust. So a session that you start by hand in a task folder has the
gate rules, but may ask about these commands.

**In agy,** which reads no permission rules from the task folder, it's one of mh's
[hooks](#hooks) in `<task>/.agents/hooks.json`, which only tasks with an agy
coordinator have. The hook sees each shell command before it runs, and has agy ask
you if the command is one of these. The prompt gives mh's reason. An agy process
in a task with a Claude Code coordinator has no gate rules, and in a task with an
agy coordinator the hook's `ask` decision doesn't hold back an agy process
running with `permissions = "full"` (`--dangerously-skip-permissions`; its
effect under `auto` is untested). Every process still gets
[mh's own blocks](#what-mh-blocks). **Answer a subagent's
prompt within 60 seconds:** after that it times out, and the command fails. If mh
can't load its config, the hook doesn't ask about `git push`, except in a review task, only
about the other commands.

**In pi,** which has no permission prompts at all, mh's extension checks each
command of the `bash` tool before it runs, also those that a `codemode` script
runs. If it's one of these, a dialog shows mh's reason and the whole command, with
`No` selected first. A command that's too long for your terminal is shown in parts:
the dialog says which part it shows, and only has a `Yes` with the last one. Esc also
means no. The agent is then told that you declined, and its turn goes on. The dialog
also comes up for a command that isn't one of these if mh
can't tell:

- for a `git push`, if mh can't load the task's `task.toml`, or its config, which it doesn't
  need in a review task;
- for any command, if it can't be read, or if `mh` is missing, fails or takes longer
  than 10 seconds.

Only the pi coordinator has the extension. In its task, processes have no gate rules,
whatever their harness, only [mh's own blocks](#what-mh-blocks).

**In fx, there are only gate rules if its [hooks](#hooks-in-fx) are on.** fx then asks
you before the coordinator's own command, also in `auto`, but its prompt doesn't show
mh's reason. A subagent's command is refused, since fx would let the coordinator's
model answer for you, and so is one in an `mh agent run` process on fx, where nobody
can be asked. The agent is told why. If the hook fails, the command runs. Without
hooks, only the prompt keeps the coordinator from landing without your yes. [You can
add a rule yourself](#what-isnt-guarded-in-fx).

**The rules aren't a security boundary.** They catch the command an agent normally
writes, and compare its text. They don't catch:

- a command inside `bash -c`, a script or a git alias, or in agy, pi and fx behind
  another program, such as `env git push`;
- options in other places, such as `mh --set … task land`, `git --no-pager push` or
  `gh -R <owner>/<repo> pr merge`;
- `mh`, `git` or `gh` run by its path;
- other ways to do the same thing, such as deleting a branch with `git branch -D`, or
  closing an issue or merging a pull request with `gh api`;
- in pi, what runs without the `bash` tool: commands of MCP servers and of other
  extensions' tools, and agents that another extension runs inside pi. Another
  extension can also change a command after mh has checked it.

They can also ask about something harmless, such as `mh task land --help`, or in
Claude Code `git -C myapp stash push`.

**The rules and mh's blocks don't stop machine-repair actions** such as
`podman system migrate`, package installs or a broad search of the filesystem
such as `find /`; the role prompts tell builders, explorers and reviewers to
stop and report a broken tool, container or machine instead.

**Your own rules for a Claude Code task** belong in
`<task>/.claude/settings.local.json`, which mh never touches. mh keeps `settings.json` up to date at the same times as the
subagent definitions, so after `mh task add-repo` the rules for `git push` can be out
of date until the next launch or `/mh:new-task`. It only overwrites a `settings.json`
that is still as mh last wrote it. If you changed the file, or it was yours to begin
with, mh leaves it alone and warns each time that its rules may be missing or out of
date. To get mh's version back, delete the file. If you want none of its rules, keep
a `settings.json` of your own.

### Services

```sh
mh service list [--json]     # each service: whether it's up, and whether mh started it
mh service start <name>...   # start the ones that aren't up, and wait until they're ready
mh service stop <name>       # end one that mh started
```

A service is something that has to run before a model or a harness can work, such
as a local model server. The [config](#configuration) says how to check it, how to
start it, and what needs it. This is llama.cpp's server, with a model that needs it:

```toml
[services.llama]
check         = "curl -sSf http://127.0.0.1:8080/health"
start         = "llama-server --model ~/models/<file>.gguf --port 8080 --parallel 1"
ready_timeout = "3m"
max_parallel  = 1                    # as many as --parallel

[models]
local = { id = "<provider>/<model>", needs = ["llama"] }
```

And vLLM's, which takes several requests at once:

```toml
[services.vllm]
check         = "curl -sSf http://127.0.0.1:8000/health"
start         = "vllm serve <org>/<model> --host 127.0.0.1 --port 8000"
ready_timeout = "15m"
max_parallel  = 4

[models]
coder = { id = "<provider>/<model>", needs = ["vllm"] }
```

**Before a harness starts,** mh runs the `check` of each service that it needs, and
starts those that aren't up:

- **`check`** exits 0 once the service is ready, and has 5 seconds for that. It should
  pass only when the model is loaded, or the first request fails. Both examples do
  that: `llama-server` answers `/health` with an error while it loads the model, and
  `vllm serve` doesn't answer at all. The exception is a server that loads a model at
  its first request, which then [takes that much longer](#pi).
- **`start`** has to stay in the foreground, since mh takes the end of its process for
  the end of the service. So leave out options such as `docker run -d`, and use
  `llama-server`, not `llama serve`, which hands the model to a server in the
  background.
- **A service runs in a tmux window of its own,** named after it, in the session for
  standalone tasks. With the terminal runner, it runs in the background, with its
  output in a [log file](#where-things-live). Both commands run in your home folder.
  With the tmux runner, a service can't start if tmux doesn't work, not even with
  `--here`; `mh service start <name> --set runner.kind=terminal` starts it in the
  background.
- **If it isn't ready** after `ready_timeout`, or ends before that, the harness doesn't
  start, and mh shows the service's last lines of output. After a timeout the service
  keeps running, and the next start waits for it again instead of starting another.
- **A service without `start`** is yours to start. mh only says that it's down.

For a coordinator, that covers its own needs and those of the roles that run as its
[subagents](#how-roles-run). A role that runs as a separate process isn't part of
that: `mh agent run` starts the services that it needs. The command in the
coordinator's tmux window begins with `mh service start <name>... &&`, so you see the
wait there, and `mh task new` doesn't wait. Ctrl-C ends the wait, and the coordinator
then doesn't start; `mh task run` tries again. That command reads your config files,
not the `--set` or `MH_SET` of the `mh` that opened the window. In the
[current terminal](#the-current-terminal), mh itself waits before it starts the
coordinator.

**`max_parallel`** is how many `mh agent run` processes may use a service at once. Each
takes a place for its whole run, and the next one waits until a place is free.
Coordinators and their subagents don't count, since mh doesn't see their requests.
They can use the service at the same time as those runs.

**mh never stops a service by itself,** since it can't know who else uses it.
`mh service stop` ends one that mh started, also while it's still starting; whatever
waits for it then fails. It refuses to end one that you started.

**One model at a time:** if two roles use different models on a server that holds only
one, it swaps them at each handoff, for example from the coordinator to the reviewer
and back. Each swap costs the time to load a model.

### Hooks

In Claude Code, the plugin's hooks run `mh` when a session or a turn starts or
ends, at permission prompts, and after tool calls. In agy, those in the task's
`.agents/hooks.json` run it when a conversation starts, before each model call and
each shell command, and when a turn ends. In pi, mh's extension runs it when a
session or a turn starts or ends, after a compaction, and before each shell
command. In fx, those in the task's `.fx/hooks.json` run it when a session or a turn
starts or ends, at permission prompts, around tool calls and after a compaction, but
only [if you turn them on](#hooks-in-fx). A stable fx has none, so nothing here happens
with a [coordinator there](#what-mh-cant-see-in-fx). In a task's folder, they:

- record each session in `.mh/sessions/`: its process, its transcript, and
  whether it's working, idle or waiting for permission. For a permission prompt,
  that includes the tool and the subagent that asks, but not the command; at the
  end of a turn, how many subagents still run. `mh task status` shows them;
- add session starts and ends, turn ends, permission prompts, and front matter
  changes to the [event log](docs/events.md);
- keep a task to one coordinator. A session becomes the coordinator when mh
  launched it or when it runs `/mh:new-task` (`/mh-new-task` in agy and pi,
  `$mh-new-task` in fx), unless another coordinator is live, and stays it after `/clear`
  (`/new` in pi) and `/compact`. While there's a live coordinator, any other session is told not to
  coordinate the task or edit its files;
- check the front matter of `progress.md` when the coordinator ends its turn. If
  it's invalid, the turn continues once, with the errors, so that the coordinator
  can fix them. A file without front matter is fine. The phases, keys and kinds of
  `waiting` are those of the task's type, and mh checks nothing if `task.toml` names a
  type that this version of mh doesn't know;
- remind the coordinator to load its instructions. If it changed the phase
  without loading the new phase's, its turn continues once, with those
  instructions or the command that loads them. Like `mh role coordinator --phase`,
  the instructions end with a note if the files that mh generates in the task folder
  are out of date. This needs a session that has run
  `mh role coordinator` before, as `/mh:new-task` does. After a compaction, the
  coordinator is told to run it again: at once in Claude Code; in pi with the next
  request, or one response later if a prompt of yours was already queued; in agy
  at the start of the turn after `/compact`; and in fx with your next prompt, or after
  the first tool call that succeeds, if a subagent's report starts a turn before that;
- tell the coordinator to load its instructions again after `mh task roles` [changed
  another role](#profiles-and-per-task-roles): with the next prompt, or by continuing
  its turn once when that ends. A conversation that was closed at the time is told
  when you reopen it, with the first prompt;
- tell the coordinator that its task is [winding down](#winding-tasks-down), once `mh down` has marked it: to
  start nothing new, bring `progress.md` up to date and end its turn. As with changed
  roles, that comes with the next prompt, or by continuing its turn once when that ends.
  It comes again after a compaction, together with the reminder to load the
  instructions. Once the wind-down is called off, the next prompt says so. A turn that
  a hook has already continued can end without the notice, which then waits for the
  next prompt. A task gets the notice even if `task.toml` names a type that this version
  of mh doesn't know;
- tell the coordinator with every prompt that its task is [frozen](#setting-a-task-aside),
  if it is: to start nothing and end its turn. Meanwhile, the reminders to load
  instructions wait, and so does the news that a wind-down was called off. Only right after
  a compaction in Claude Code and pi is the coordinator still told to load them, which mh
  then refuses;
- snapshot `task.md`, `design.md`, `progress.md` and `notes/` into
  `<task>/.mh/history/` when the coordinator ends its turn (creating the private
  history repository on the first snapshot, without adding `.git` to the task
  folder or tracking worktrees), and tag `approval-<n>` / `approval` whenever
  `progress.md` records a design approval. These are the documents of a `development`
  task: the task's type decides which ones it has, and whether there's an approval to tag;
- check `task.md` and `design.md` for user edits when a prompt is submitted to
  the coordinator, surface the unified diff as added context (capped at 150
  lines with a pointer to `mh task diff`), log `docs.edited`, and snapshot those
  edits. Mid-turn background-task notifications and messages from agents are
  skipped so the coordinator's own in-progress edits aren't treated as user edits.
  The task's type decides which documents these are. If `task.toml` names a type that
  this version of mh doesn't know, mh neither takes snapshots nor shows edits;
- in agy, pi and fx, have it ask you before a command that the [gate rules](#gate-rules)
  cover. In fx, it asks you only about the coordinator's own command, and refuses the
  others. For any other command, mh's answer holds no decision. In pi, it also asks
  if it can't tell: about a `git push` if it can't load the config or `task.toml`,
  and about a command that it can't read. Claude Code has permission rules for this
  instead.

None of them answers a permission prompt or tells the harness to allow a command, and
only fx's refuse one. They write only to the task's `.mh/`, and do nothing outside active tasks
made with `mh task new`. In the processes that `mh agent run` starts, they do
nothing either, except that the gate rules' hook also runs in an agy process in a task
with an agy coordinator, and in an fx process in a task with an fx coordinator (see
[Gate rules](#gate-rules)).

**agy reports less than Claude Code,** so for its sessions:

- Nothing is recorded before the first prompt. Until then, `mh task status` shows
  no running coordinator, also in a reopened conversation.
- Esc runs no hook. `mh task status` says `working` until the next turn ends, and
  doesn't show that `progress.md` waits for you. The next prompt surfaces the
  coordinator's own edits from the interrupted turn as yours.
- The end of a session shows only when mh next looks and finds the process gone,
  or the window in another conversation.
- Permission prompts aren't reported, so they never show as `needs you`.
- An automatic compaction isn't reported, only `/compact`.
- After `/clear`, background work of the old conversation can still wake it. It's
  then told that the new one coordinates the task, and to end its turn. To go back
  to it, use `/resume` and type a prompt other than the last one you typed there.

A hook that fails doesn't stop the session. It writes the error to
`<task>/.mh/hooks.log` (`hooks.log.1` has older ones), so look there if the
hooks seem to do nothing.

To give a running coordinator the hooks, or new ones after upgrading mh, exit it
and run `mh task run`, which starts it again in its window. Claude Code loads
hooks only when it starts, so `/clear` isn't enough, and `mh task run` also writes
agy's and fx's `hooks.json` and pi's extension. Until then, `mh task status` shows no running
coordinator for an agy or fx session from before the hooks. The hooks were built for Claude
Code 2.1.357, agy 1.6.4, pi 1.12.0 and fx's dev build 0.0.21-3653e26.

#### Hooks in fx

fx has hooks only on its dev channel, as an experiment that's off by default. To turn
them on:

```sh
fx upgrade --channel dev
fx config set experimental.hooks true
```

To go back, turn them off before you leave the dev channel:

```sh
fx config unset experimental.hooks
fx upgrade --channel stable
```

**The order matters.** A stable fx doesn't start while that setting is there, and then
can't unset it or go back to the dev channel either. If that happens, take the
`experimental` key out of `~/.fx/settings.json` by hand. mh only sees an fx without hooks
there, so `mh doctor` doesn't warn about it.

mh never changes fx's settings itself. The dev channel gets new builds all the time, and
any of them can change how hooks work.

- **mh writes `.fx/hooks.json`** into the task folder at each launch, and when the
  coordinator runs `mh role coordinator`. With an fx that has no hooks, it writes none,
  and removes the one that it wrote before, with a note. If fx has hooks but they're off,
  each launch says so.
- **fx runs a folder's hooks only once you trust it,** and refuses prompts there after the
  file has changed. So mh runs `fx hook trust` in the task folder when that's needed, and
  prints a note. It leaves that to you if you would trust more than mh's hooks: if the file
  has others, if the folder has an `.mcp.json`, whose servers count too, or if hooks of
  your own, such as in `~/.fx/hooks.json`, are new or changed. It also does if fx says that
  trust was refused. It then says what it found: look at those, and run `fx hook trust` in
  the task folder yourself.
- **A new hook file can wait for the next launch.** If a running session's hooks are
  trusted, and you would have to trust the new file yourself, `mh role coordinator` keeps
  the old one and warns, so that fx doesn't refuse your next prompt. To get the new one,
  exit the coordinator and run `mh task run`.
- **Your own hooks** for all folders go into `~/.fx/hooks.json`. If you put them into the
  task's file, mh leaves that file alone from then on, and warns if it lacks one of mh's.
  If it has none of them, that task is like one in an [fx without
  hooks](#what-mh-cant-see-in-fx), and `mh task list` shows `unknown (no hooks)`.
- **`mh doctor`** says whether the installed fx has hooks and whether they're on, and
  which tasks' folders aren't trusted.

### Cleanup

```sh
mh cleanup [--repo <r>]... [--json]
mh cleanup delete <repo>:<branch>... [--worktree <path>]... [--force]
```

`mh task archive` and `mh task delete` remove what belongs to one task. `mh cleanup`
lists what's left over from anything else, in all registered repos or in those
given with `--repo`: the worktrees and local branches that no active task owns. It also
lists the [review tasks](#review-tasks) that are ready to archive, since these own no branch.
It fetches every branch of each repo into `refs/remotes/origin/`, without pruning,
asks GitHub about the [pull requests](#pull-requests) of repos there, and changes
nothing else. It exits 0 whatever it finds.

```
app (main): 1 active worktree
  WORKTREE           CLASS      BRANCH     STATE
  ~/scratch/app-try  elsewhere  try-cache  2 ignored paths
  BRANCH     OWNER               VERDICT             PR          IN USE
  new-thing  new-thing (active)  landed              -           run mh task archive new-thing
  old-fix    fix-old (archived)  merged              #12 merged  -
  try-cache  -                   unique (3 commits)  -           ~/scratch/app-try
  ignored files that go with ~/scratch/app-try:
    .env
    build/
  3 branches: 1 landed, 1 merged, 1 unique; 1 worktree: 1 elsewhere
nothing to clean up: lib, tools
missing checkouts: old-repo (~/code/old-repo)
reviews that are ready to archive:
  mh task archive review-app-31
```

**Worktrees** are listed by class. Those in an active task's folder are only
counted, and the main checkout is left out.

| Class | Meaning |
|---|---|
| `archived` | in an archived task's folder, where none should be |
| `elsewhere` | anywhere else, such as one made by hand |
| `prunable` | only git's record is left, and the folder is gone |

The state shows uncommitted changes, a lock, and how many paths git ignores there,
such as build output or `.env`. Those would go with the worktree, so up to five are
listed below the tables, and all of them in `--json`. Changes that an
unfinished `git rebase --autostash` set aside count as uncommitted. If the folder is
gone, the state names them on their own, since only git's record leads to them then;
`--json` has their commit in `autostash`. If no branch is checked out, it also has the
verdict on the commit that is. If mh can't inspect a worktree, the state is an error,
and there may be work in the folder: for example, if the folder can't be read, its
`.git` file is gone, or another repo is there now. mh runs no git hooks and no
`core.fsmonitor` program in these worktrees, here and when it deletes one, since a
[review task](#review-tasks) could have left it, with somebody else's scripts.

**Branches** are listed with their owner, except for the default branch:

- The owner is the active task that recorded the branch in its `task.toml` or has
  it checked out in its folder, or else the last archived task that recorded it.
  mh doesn't guess from names. A review task owns no branch, and `mh task archive` keeps one
  that you checked out in its folder. So that one is listed like any other, with the folder
  under `IN USE`.
- An active task's branches are listed only if the task is ready to archive. For a merged
  pull request, mh goes by the rules of `task archive`, so `mh task status`, which
  fetches nothing, can say something else.
- `IN USE` is where a branch is checked out, or is being rebased or bisected. That
  includes a worktree whose folder or `.git` file is gone, since git still refuses to
  delete the branch then.
- `PR` is the branch's open pull request, or else the newest one. mh looks it up in
  repos with `kind = "github"`, for the branches that are `pushed`, or `unique` without
  it, and for those of a task that isn't ready to archive without it. For the others, it
  doesn't matter to the verdict. A branch named `pr-<n>` that has none of its own shows
  pull request `<n>`, also one from a fork.

The verdict says whether deleting the branch would lose work, by the rules of
`task archive`:

| Verdict | Meaning |
|---|---|
| `landed` | in `origin/<default>`, or in the history of what a recorded landing of any task was made from, including tips that a squash replaced |
| `pushed` | in `origin/<branch>`, and the remote still has that branch; or for a branch named `pr-<n>`, in the head of pull request `<n>`, whoever wrote it |
| `contained` | merging it into `origin/<default>` would change nothing |
| `merged` | in the head of a pull request that was merged into `origin/<default>`: that of any branch in the repo that mh looks one up for |
| `unique` | none of these, with the number of commits that are in neither `origin/<default>` nor `origin/<branch>` |

**Reviews** are listed if their phase is `done`, or if every one of their pull requests is
merged or closed, and only if [nothing would be lost](#review-tasks) with their worktrees.
With `--repo`, it's the reviews with a pull request in one of these repos, and mh then also
looks up those that they have in other repos. Pull requests are looked up in repos with
`kind = "github"`. If GitHub can't be asked, only the phase counts. If one in a repo can't be
read, a warning says so, and only the phase counts for the reviews with a pull request there.
The same goes for a review with a pull request that GitHub doesn't have, such as after a
change of the repo's `origin`.

If a remote can't be reached, mh warns and uses the refs it has, so `pushed` may
then be out of date. It also warns about a task whose `task.toml` can't be read,
since that task's branches may show up without an owner. If GitHub can't be asked, or
`gh` can't see a repo there, a warning says so, no pull requests are shown, and nothing
is `merged`. Branches named `pr-<n>` take a request of their own per repo. If only that
one fails, the warning names them, and the other branches aren't affected.

`--json` has the same and more: `warnings`, and for each of `repos` its
`worktrees`, `branches` and `warnings`. Each branch's `pr` has `number`, `url`, `state`
(`open`, `merged` or `closed`) and `draft`, or is `null`. `ready_reviews` has the `task` of
each review that's ready to archive, and the `command` that archives it. If a path in a
branch's `worktrees` isn't among those of its repo, it's the main checkout or in an active
task's folder.

**`mh cleanup delete`** deletes the branches and worktrees that you name, or only
worktrees if you name no branch. It deletes only on your machine, and never changes
a remote:

```
$ mh cleanup delete app:try-cache --worktree ~/scratch/app-try --force
to delete in app:
  WORKTREE           CLASS      BRANCH     STATE
  ~/scratch/app-try  elsewhere  try-cache  2 ignored paths
  BRANCH     OWNER  VERDICT             PR  IN USE
  try-cache  -      unique (3 commits)  -   ~/scratch/app-try
  ignored files that go with ~/scratch/app-try:
    .env
    build/

removed worktree ~/scratch/app-try
deleted branches:
  app  try-cache  4f1c0c9d7be24ef0a3c1f7d92c5b0a6e8d3f1b72
to restore:
  git -C /home/<you>/code/app branch try-cache 4f1c0c9d7be24ef0a3c1f7d92c5b0a6e8d3f1b72
```

It fetches and asks GitHub like `mh cleanup`, and checks everything you named. If
there's any problem, it lists them all, deletes nothing and exits 1. Otherwise it shows
what will go, with up to five of the ignored paths in each worktree. On a terminal it
then asks, and anywhere else it goes ahead. It refuses, also with `--force`:

- a default branch, or a main checkout;
- a branch or worktree that an active task owns. If the task is ready, archive it.
  For the branch of an extra worktree in a task that isn't, it names
  `mh task rm-worktree`, unless work was landed from that worktree;
- any branch, as long as an active task's `task.toml` can't be read, since that
  task may own it;
- any branch of a repo where git's record of a worktree can't be read or doesn't say
  where the worktree is, since the branch may be in use there;
- a branch in use in a worktree, unless you name every such worktree too, which doesn't
  help for one in a review task's folder;
- a worktree that is locked, has uncommitted changes or untracked files, or can't
  be inspected;
- a folder that several of git's worktree records name, while it still exists;
- a worktree with another worktree, a registered repo or a task's folder inside;
- any worktree whose folder exists, as long as there's such a record in any registered
  repo, since that worktree may be inside it.

If a record doesn't say where its worktree is, `git worktree repair` fixes it, run in
that worktree. If the worktree is gone, delete the record's folder, which mh names.
Don't run `git worktree prune` while the worktree may still exist: it drops the record,
and git then no longer works in that worktree.

`--force` only allows what would lose commits: a `unique` branch, a worktree whose
detached HEAD is `unique`, and one whose folder is gone while its record still has
changes that a rebase set aside. The last two don't need it if a branch that you
didn't name has that commit.

A `prunable` worktree has just its own record removed, or all of them if several name
that path. If git fails at something halfway, mh stops there, and prints what is
already gone. Each deleted branch gets a command that restores it, and so does a
worktree's detached HEAD if only `--force` let it go, as branch `restored-<commit>`.
Changes that a rebase set aside get one too, and `git stash apply restored-<commit>`
then brings them back. That doesn't work forever: git drops commits that nothing
refers to after a while, by default two weeks at the earliest. Ignored files can't be
restored.

**`/mh:cleanup-branches [repo...]`** has an agent judge what's `unique`, where mh can only
count the commits, and clean up with you. It's a command in Claude Code, and
`/mh-cleanup-branches` in a pi coordinator. Both run
[`mh role cleanup-branches`](#prompts), for the repos you name or for all of them:

1. **It lists** what `mh cleanup` finds, and passes on its warnings. That includes the
   reviews that are ready to archive, with their commands, which it leaves to you.
2. **It reads what's `unique`:** the commits of each such branch or detached HEAD, its
   pull request, and the `task.md` and `progress.md` of the archived task that owned it.
   It also looks for the same work elsewhere: in the default branch under other commits,
   in another branch, or in a pull request that replaced this one. Changes that a rebase
   set aside in a worktree whose folder is gone are read too.
3. **It shows mh's tables** with two more columns: a line on what it read, which keeps
   facts and guesses apart, and a recommendation for each row. For a `unique` branch, that's
   to delete it only if the work lives on elsewhere or was clearly thrown away. Otherwise
   it's to keep it, with what would settle the question. A branch that's `pushed` is one to
   keep too while mh can't reach the remote, and so is one that's in use in the main checkout
   or in an active task's folder, whatever its verdict. For a task that's ready to archive,
   it's the `mh task archive` command, which it leaves to you.
4. **It asks what to delete,** and deletes only what you name, or what it recommended if you
   say so. Each branch or worktree that needs `--force` takes a yes of its own, and goes in a
   command apart from the rest, since the flag holds for a whole command.
5. **It deletes with `mh cleanup delete`,** so everything above that this refuses stays, and
   it passes on the commands that restore what's gone. In a task's Claude Code or pi
   coordinator, the [gate rules](#gate-rules) also bring up a prompt before the command
   runs. A Claude Code session outside a task has no such rules, so only the agent's
   question and Claude Code's own permissions come before a deletion there.

Until you've named something, it changes nothing in your checkouts beyond the fetch of
`mh cleanup`, and it never changes a remote or posts anything.

### Checking the setup

```sh
mh doctor [--json]
```

Checks mh's setup and says how to fix what's wrong. It changes nothing, and exits 1
if a check fails, or 0 if there are only warnings. It uses no network itself, but it
asks each harness in use [for its models](#lists-of-models), which can use it, and runs
the `check` of each [service](#services), which is your own command.

```
config
  ok    files            ~/.config/mh/config.toml and config.d/ are valid
  ok    aliases          none names another alias
  ok    task repos       every active task's repos are registered
tools
  ok    git              2.56.1 (needs 2.38)
  ok    tmux             3.4 (needs 3.0)
  ok    claude           2.1.400 (needs 2.1.357)
  ok    fx               0.0.23 (the adapter was tested with 0.0.21)
  fail  agy              not found on PATH; needed by the reviewer
                         fix: install agy 1.6.2 or later, or change profiles.default.roles.reviewer.harness
…
1 failure, 0 warnings, 24 ok
```

`mh init` ends with the same report, but exits 0 whatever it says. Like the rest of
`mh init`, that report leaves out `MH_SET` and `--set`.

| Status | Meaning |
|---|---|
| `fail` | something mh is configured to do doesn't work |
| `warn` | it works, but something is out of date, ignored or unusual |
| `ok` | nothing to do |

| Group | Checks |
|---|---|
| `config` | the config files, `MH_SET` and `--set` are valid; no unknown or renamed keys; no model alias that names another alias, since mh resolves only one and leaves out the needs of the other; every repo that an active task uses is registered. It warns about keys that a [tracker's kind ignores](#configuration), if they're set, and about trackers of kind `github` with different default repos, since mh then refuses `'#12'` |
| `tools` | git, tmux (with the tmux runner), Claude Code and `agy` are on `PATH` and meet the [requirements](#requirements); other agent CLIs are on `PATH`. If a repo has `kind = "github"`, so is `gh`, which must be 2.103 or later and logged in. If a repo has [`stacking = "gh-stack"`](#configuration), `gh stack` is GitHub's own extension and not another one of that name, which is only checked once `gh` is logged in. If only a [tracker](#configuration) is of kind `github`, `gh` just has to be on `PATH`, since then only the agents run it. fx's version is shown next to the one its adapter was tested with, and for a dev build the one its [hooks](#hooks-in-fx) were tested with, and any version is ok. [pi's](#pi) must be 1.1.0 or later, or 1.8.0 or later if it runs a [coordinator](#coordinators-in-pi), and its version is shown next to the one its adapter was tested with |
| `roles` | for each role and [profile](#profiles-and-per-task-roles), the harness, model and effort, [how it runs](#how-roles-run) and why, a process's `permissions` (including when the harness lacks the role's usual default, or only `argv` decides), and what mh can't see in the coordinator's harness, such as [agy's permission prompts](#hooks) or, in an [fx without hooks](#what-mh-cant-see-in-fx), its sessions. It also warns about `permissions` or a `timeout` set for a subagent, about an `effort` that a [subagent can't have](#how-roles-run), and if Claude Code would run on a model that mh doesn't know as Claude's. The [default profile](#the-default-profile) has a short line, `profile <name> (default)`, since the roles are its own |
| `services` | each [service](#services) is up, or mh can start it. It warns about one that's down and has no `start`. Left out if none are configured |
| `hooks` | the `mh` on `PATH`, which agents and hooks run, is this one; the generated plugin, and the one from `mh install claude-code --global`, are up to date; so is mh's extension for pi, if the [default profile](#the-default-profile), one that a [type of task names](#a-profile-per-type-of-task) or an active task has a pi coordinator; whether fx has [hooks](#hooks-in-fx) and they're on, if a role, a profile or an active task has an fx coordinator, and whether fx trusts those tasks' folders; no Claude Code setting turns mh's hooks off; mh knows the session of each coordinator that runs in a task's window |
| `prompts` | for each role of each type of task, such as `development builder`, and for `task-summary`, `find-task-repos` and `cleanup-branches`, which [customizations](#customizing-prompts) apply. It fails for a file that can't be read, and for a replacement that [has to be in a type's folder](#moving-replacements-into-a-types-folder). It warns about files that mh ignores and about a full replacement, which doesn't get later improvements |
| `repos` | each checkout exists, is a main checkout and has an `origin`; its default branch is known, and exists as `origin/<default>` |
| `tasks` | each active task's `task.toml` can be read, and its roles fit the config; its generated [definitions](#subagent-definitions), [gate rules](#gate-rules), agy files and fx files are up to date (not checked for a [frozen](#setting-a-task-aside) task). It warns about a definition that an fx without hooks could still use though its role is a process now, if mh left it alone because it isn't as mh wrote it. A task with a pi coordinator has no generated files. It also warns about a [tracker chosen for the task](#the-tracker-of-a-task) that isn't in the config |
| `models` | for each harness with a command that [lists its models](#lists-of-models), which are `agy`, `fx` and `pi`: the models that the roles, the profiles and the active tasks run on are in the list. It warns about one that isn't, with up to three similar names, who uses it and the key to correct: the alias's if the model comes from one in `[models]`. A profile or a task that has the model from the same key as the configured role isn't named. Left out if no such harness has a model to check |

- **Only the agent CLIs in use are checked:** those of the configured coordinator
  and of roles that run as processes, also in active tasks and in profiles. If only
  profiles use one that new tasks don't get without `--profile`, a problem with it is a
  warning. New tasks get the [default profile](#the-default-profile) and the one that
  [their type names](#a-profile-per-type-of-task), so there it's a failure, but in a
  type's profile only for the roles that the type has. If only a profile that they don't
  get has a coordinator in pi, a pi that's too old just for that is a warning, even if
  other roles run in pi too.
- **A profile that a [type of task names](#a-profile-per-type-of-task)** counts like the
  default one in the other checks too, since new tasks get it. If its coordinator runs in
  Claude Code, the generated plugin and the settings that turn hooks off are checked; if
  it runs in pi, mh's extension is. It's a failure if new tasks can't run on the profile
  with `MH_SET` or `--set`, unless that's only about roles that the type lacks. What's
  checked is what a new task would [record](#what-a-task-records), so without the
  profile's models for a harness that `MH_SET` or `--set` replaces. A profile that new
  tasks don't get without `--profile` is checked as it is and only has a warning then,
  and its coordinator alone doesn't have the plugin, the settings or the extension
  checked.
- **Problems with `gh`** are only warnings. The login check looks for `GH_TOKEN`,
  `GITHUB_TOKEN` or a login that `gh` has stored, and never shows the token. It doesn't
  ask GitHub, so it can't tell whether the login still works, or which repos it can see.
  It's left out if `gh` is missing, too old or doesn't say its version, and if no repo has
  `kind = "github"`.
- **A model that isn't listed** is only a warning, since a harness can take one that it
  doesn't list, such as a private one in fx. For agy, whose IDs can end in the effort,
  both `gemini-4-neon-high` and `gemini-4-neon` with the effort `high` are listed, and
  there's a warning if agy lists the model only with other efforts.
- **If a harness can't list its models,** because you aren't signed in, there's no
  network or it takes more than 10 seconds, that's one warning with the harness's own
  message, and none of its models are checked. So is a list command that isn't on your
  `PATH`, unless it's the agent CLI itself, which `tools` reports. All harnesses are
  asked at the same time, each only once.
- **What the check of the models can't tell:** whether a listed model answers, and
  whether it takes the role's effort, except in agy. If agy lists a role's model only
  with an effort and the role has none, mh can't tell what agy does. That's no warning,
  but the line says so. The check leaves out a model that needs a [service](#services),
  and says so, since a local server's model can have another name in the list. It also
  leaves out a role without a model, and an agy subagent's, which isn't in agy's list:
  the config only takes the names that agy's subagents know. Claude Code has no command
  that lists its models, so they're checked by name, under `roles`.
- **After you upgrade mh,** the plugin and the files of active tasks are out of date,
  since they carry its version. That's only a warning. `mh install claude-code`,
  with `--global` if you use that, updates the plugin, and `/mh:new-task`
  (`/mh-new-task` in agy, `$mh-new-task` in fx) a task's files. mh's extension for pi
  can be out of date too; starting a coordinator in pi updates it. There's no warning
  about the files of a [frozen](#setting-a-task-aside) task: `mh task run` updates them
  once you've unfrozen it.
- **Settings that turn hooks off** are a failure: `disableAllHooks`,
  `allowManagedHooksOnly`, and `mh@inline` set to `false` in `enabledPlugins`. mh
  looks at your settings, those in the folders of tasks with a Claude Code
  coordinator, and the managed settings files on this machine. It can't see
  policies that Claude Code gets from a server or from device management (MDM), so
  those can still turn the hooks off.
- **If the config doesn't parse,** only that, git and the `mh` on `PATH` are checked.
  If it parses but isn't valid, each error is listed, and the rest is checked without
  the invalid parts. The tasks' generated files and models aren't compared then, nor if
  only a repo's path is invalid, which is listed under `repos`. If there's no [default
  profile](#the-default-profile), or `roles.profile` names one that doesn't exist, the
  roles and the profiles aren't checked either, nor their agent CLIs.
- **Without a working git,** mh only checks that the repos' folders exist, and leaves
  out the profiles and the tasks' generated files and models.
- `--json` prints a list of `{group, name, status, message, fix}`. `fix` is empty
  if there's nothing to do.

## Configuration

`mh` reads its config in layers, each overriding the one before:

1. built-in defaults, including the built-in harnesses (`agy`, `claude-code`,
   `fx`, `pi`, and `fake` for tests);
2. `~/.config/mh/config.toml` (or `$XDG_CONFIG_HOME/mh/config.toml`), or the
   file named by `$MH_CONFIG`;
3. `config.d/*.toml` next to that file, in file-name order. `repos.toml` there
   holds the registered repos;
4. the [default profile](#the-default-profile), which `roles.profile` names. For a
   task that has recorded a copy of a default profile, it's that copy;
5. for a command that uses a task's roles (`task new`, `task run` and `up` when
   they start the coordinator, `agent run`, `agent begin`, `agent finish`, `role`
   and `config show --task`), the roles recorded in its `task.toml`;
6. `MH_SET="key=value;key=value"`, then `--set key=value` flags.

`mh config set <key> <value>` changes a key in the files from layers 2 and 3,
`mh config edit` opens the one from layer 2, and `mh config get --source <key>`
says which layer a value comes from.

Tables merge key by key; strings, numbers and arrays replace. Unknown keys
print a warning. So do keys that mh has renamed: the old name has no effect, and
the warning gives the new one. For `MH_SET` and `--set`, string keys take the
text as is and other keys take a TOML value, e.g.
`--set 'repos.mh.init=["make"]'`.

```toml
[paths]
code_dir  = "~/Code"                 # default
tasks_dir = "{code_dir}/tasks"       # default
hooks_dir = "~/.config/mh/hooks"     # default: hooks/ next to config.toml
roles_dir = "~/.config/mh/roles"     # default: roles/ next to config.toml

[identity]
display_name  = "<you>"
github_owner  = "<owner>"
review_marker = "[agent driven review on behalf of <you> - human review to follow]"

[models]                             # aliases, none by default; roles take an alias or a model ID
big       = "opus"
local     = { id = "<provider>/<model>", needs = ["llama"] }   # a table, for a model that needs services

[branch]
standalone_template = "{task}"       # default; may use {task} and {name}

[repos.mh]
path           = "{code_dir}/mh"     # default
label          = "mh"                # default: the repo name
kind           = "git"               # git | github
delivery       = "merge"             # merge | pr; default pr for github, else merge
final_review   = true                # landing and mh task preview want a final review; default true for merge, false for pr
merge_style    = "squash"            # squash | rebase: how the coordinator proposes to land the work
stacking       = "manual"            # manual | gh-stack: how stacked pull requests are kept together; see below
default_branch = ""                  # empty: detect from origin/HEAD, else main
init           = []                  # shell commands run in each new worktree
slow_init      = false
scoping        = true                # include this repo in find-task-repos
branch_template = ""                 # overrides branch.standalone_template
tracker        = ""                  # a name from [trackers]; empty (default) or "default": [tracker]

[roles]
profile = "main"                     # required: the default profile, which mh init writes

[roles.builder]                      # only the timeouts go here, for processes only; the rest is in profiles
timeout = "2h"                       # default

[roles.explorer]
timeout = "30m"                      # default

[roles.reviewer]
timeout = "30m"                      # default

[profiles.main.roles.coordinator]    # a profile; see "Profiles and per-task roles"
harness = "claude-code"              # an interactive harness: claude-code | agy | pi | fx (experimental)
model   = "big"                      # empty (default): the harness's own default
effort  = "high"                     # empty (default): the harness's own default

[profiles.main.roles.builder]        # the explorer and the reviewer have the same keys
harness     = ""                     # default: the coordinator's
model       = ""                     # default: for a subagent, the coordinator's model; else the harness's default
effort      = ""                     # default; see "How roles run"
run_as      = ""                     # subagent | process; empty (default): see "How roles run"
permissions = ""                     # auto | full; processes only; empty (default): see "How roles run"

[profiles.main.roles.reviewer]
harness = "agy"                      # in the coordinator's harness, it's a subagent, except in pi

[types.development]                  # for one type of task, development or review
profile = ""                         # for its new tasks without --profile; empty (default): the default profile

[tracker]
kind         = "none"                # none | linear | github
default_team = ""                    # not for github, like the next two
id_pattern   = "[A-Z][A-Z0-9]+-[0-9]+"
url_template = ""                    # e.g. "https://linear.app/<ws>/issue/{id}"
default_repo = ""                    # only for github: the repo of '#12', as owner/repo

[trackers.github]                    # a named tracker with the keys of [tracker]; none by default
kind         = "github"
default_repo = "acme/app"

[github]
max_age = "1m"                       # default; how old pull requests may be before mh asks GitHub again; "0": always ask

[down]
wait = "10m"                         # default; how long mh down waits for running agents; "0": not at all

[runner]
kind = "tmux"                        # tmux | terminal

[runner.tmux]                        # only for the tmux runner
layout       = "per-project"         # per-project | single
home_session = "home"                # per-project: standalone tasks and pinned windows
session      = "mh"                  # single: tasks and pinned windows
split        = "side-by-side"        # side-by-side | stacked (coordinator above the shell)
zoom         = false                 # coordinator pane active and zoomed (prefix z toggles)

[[runner.tmux.pinned]]               # a window that isn't a task's; none by default
name    = "dotfiles"
dir     = "~/src/dotfiles"           # may use {code_dir}
session = "home"                     # default: the layout's session for standalone tasks
panes   = ["", ""]                   # default; side by side, each a command to run or empty

[harnesses.claude-code]
launch_args = []                     # extra claude arguments; interactive harnesses only

[harnesses.agy]
launch_args = []                     # extra agy arguments
unset_env   = ["SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"]   # default; see below
needs       = []                     # services that this harness always needs; any harness can have it

[harnesses.pi]
launch_args = []                     # extra pi arguments, for a coordinator only

[harnesses.fx]
launch_args = []                     # extra fx arguments, for the coordinator only

[harnesses.claude-code.models]       # what mh init offers; each harness has one, see "Lists of models"
list    = ["opus", "sonnet", "haiku", "fable"]       # default
efforts = ["low", "medium", "high", "xhigh", "max"]  # default

[services.llama]                     # something that models or harnesses need running; none by default
check         = "curl -sSf http://127.0.0.1:8080/health"    # required; exits 0 if the service is ready
start         = "~/bin/start-llama.sh"   # runs it in the foreground; empty (default): you start it yourself
ready_timeout = "2m"                 # default; how long it may take to get ready
max_parallel  = 1                    # default; how many processes may use it at once; 0: no limit
```

`stacking` says how pull requests that build on each other are kept together, in a repo
with `delivery = "pr"`. The facts in the coordinator's prompt have it for
each worktree of such a repo, and its `pull-requests` section has the commands that go
with it.

- **`manual`,** the default, needs nothing but `gh`: each pull request's base branch is
  set by hand.
- **`gh-stack`** uses GitHub's own extension, [`gh stack`](https://github.com/github/gh-stack),
  and GitHub then shows the pull requests as a stack. It's an error in a repo that isn't
  `kind = "github"`. Install the extension with `gh extension install github/gh-stack`;
  [`mh doctor`](#checking-the-setup) checks that it's there. Its `gh stack sync`, which the
  coordinator runs to update a stack, also fast-forwards the default branch in the main
  checkout.

`unset_env` names variables that mh removes from a harness's environment when it
starts a coordinator or a process (`mh agent run`) in it. Any harness can have
it, but only agy has a default, for [its login](#agys-login-and-ssh). Your list
replaces the built-in one, and `[]` removes nothing. Names that start with `MH_`
aren't allowed.

**GitHub Issues** as the tracker is `kind = "github"`, in `[tracker]` or in a named
tracker. mh takes GitHub issues as `owner/repo#12` or their URLs with any tracker; this
kind adds the short form `'#12'`, and the [prompts](#the-tracker-of-a-task) then say that
issues live on GitHub. [`mh init`](#usage) sets up `[tracker]` for a new config. In one
that exists, run `mh config set tracker.kind github` and
`mh config set tracker.default_repo <owner>/<repo>`.

- **`default_repo`** is optional. With it, [`'#12'`](#tasks) is that repo's issue in every
  task, whatever the task's tracker is. So it has no meaning if several trackers of this
  kind have different default repos: mh doesn't guess, and refuses it.
- **`default_team`, `id_pattern` and `url_template` are ignored,** so with `[tracker]` of
  this kind, `ABC-12` isn't an issue unless a named tracker has such IDs. A tracker of
  another kind ignores `default_repo`.
- **[`mh doctor`](#checking-the-setup) warns** about an ignored key that's set, about
  different default repos, and if `gh`, with which the agents read the issues, is missing.

**Upgrading:** earlier versions had no kind for GitHub Issues.

- If your repos refer to a tracker of kind `none` for their GitHub issues, change its
  `kind` to `github`, and add a `default_repo` if you want the short form. Nothing else
  that counts as an issue changes. You can change `[tracker]` in the same way, but its
  `id_pattern` then no longer counts.
- `mh task resolve '#12'`, and `'#12'` as a `<task>`, now fails with a message that asks
  for a default repo or the full form, where mh found no task before. That's so with any
  tracker.
- [Prompt sections that you replaced](#customizing-prompts) don't get the new text.

**Named trackers** are for repos whose issues aren't in `[tracker]`: each
`[trackers.<name>]` is one more tracker, and `repos.<name>.tracker` refers to it by
name. [A task's tracker](#the-tracker-of-a-task) follows from its repos.

- A key that a named tracker leaves out has the built-in default shown above for
  `[tracker]`, not the value that your `[tracker]` sets.
- mh takes the issue IDs and URLs of `[tracker]` and of every named tracker, in every
  task. A named tracker of kind `none`, the default, adds none, whatever its `id_pattern`
  and `url_template` are. Any tracker of kind `github`, `[tracker]` too, adds only `'#12'`.
- Names can have letters, digits, `.`, `_` and `-`. `default` stands for `[tracker]`, so
  `[trackers.default]` is an error.
- A repo that names an unknown tracker is an error. To set one up with
  `mh config set`, set the tracker's `kind` before the repo's `tracker`.

A **service** is something that has to run before a model or a harness can work,
such as a local model server. mh knows nothing about any particular server: the
config has shell commands to check and to start it. [Services](#services) has examples
and says when mh runs them.

- **`needs`** lists services by name. A role needs those of its harness and those of
  its model.
- **A model alias is a string, or a table** with `id` and `needs`. `mh config set
  models.<alias>.id` changes the model of a table, also of an inline one such as
  `local` above. An empty `id` is the harness's own model, as with an empty string.
- **Only an alias can have needs.** A role that names the model ID itself gets none,
  and an alias that names another one doesn't get that one's needs.
- **When layers mix the two forms,** a string replaces the whole table, needs included,
  and a table replaces the string, so it must have an `id`. Two tables merge.
- A `needs` that names an unknown service is an error, also for an alias or a harness
  that nothing uses. Service names can have letters, digits, `_` and `-`.

**A model doesn't carry over to another harness.** If a profile or a task changes the
harness that a role runs in, the models from the layers below it are reset, those named
by an alias too. The role then has none, which means the harness's own default, or for a
[subagent](#how-roles-run) the coordinator's model. So a profile can
have `coordinator.harness = "agy"` alone. To use a model in the new harness, set it next
to the harness. `MH_SET` and `--set` don't reset anything.
`mh config show` gives a reset model the source `default for <harness>`. The `needs` of
an alias that a role no longer uses don't count for the role.

### The tracker of a task

A task has the first of these, unless its [type](#types-of-tasks) has no tracker, as a
review task's:

1. the tracker chosen for it, with `mh task new --tracker <name>` or
   `mh task tracker --use <name>`. Only this is recorded in its `task.toml`;
2. the one that all of its repos name. A repo without the `tracker` key counts as naming
   `[tracker]`, and one that's no longer in the config doesn't count;
3. `[tracker]`. A task whose repos' trackers differ gets it too, and `mh task new` and
   `mh task status` say so, with the command that picks another.

So a change of `repos.<name>.tracker` also reaches the tasks that exist, unless a tracker
was chosen for them. A chosen one that's no longer in the config is ignored, and
[`mh doctor`](#checking-the-setup) warns about it.

The tracker decides what the task's [prompts](#prompts) say:

- **Where issues live:** with the kind `linear`, the coordinator is told to use its Linear
  tools, with the tracker's team and `id_pattern`. With `github`, it reads issues with
  `gh`, takes a bare `#12` for an issue of the `default_repo`, and always gives mh the
  full `'owner/repo#12'`. In the issues, pull requests and commits of another repo, `#12`
  is that repo's. Without a `default_repo`, it asks you if nothing says which repo is
  meant. With `none`, it asks you to paste an issue that it can't read.
- **The offer to create an issue** for a task that has none. With `linear`, the
  coordinator suggests the tracker's `default_team`. With `github`, it suggests the
  `default_repo`, or asks which repo if there's none, and looks for duplicates there. You
  approve the draft together with the repo and whether that's public, before the
  coordinator runs `gh issue create`. The issue is assigned to you if your permission in
  the repo allows it. If you decline the offer, that's noted in `progress.md`, and it
  isn't made again. With `none`, there's no offer.

It only sets these defaults. A task can have issues of other trackers too: the prompts list
the config's other trackers, except those of kind `none`, and have the agent read an issue
of one with that tracker's tools. GitHub issues are read with `gh`, whatever the tracker is.
For a repo whose issues are on GitHub, set `repos.<name>.tracker` to a tracker of kind
`github`, such as `[trackers.github]` in the [example](#configuration).

A session without a task, and `mh role find-task-repos`, get `[tracker]`. A running
coordinator sees a change of the tracker the next time it loads its instructions.

### How roles run

A builder, explorer or reviewer runs either as a **subagent** of the coordinator
or as a **separate process** in a [headless harness](#headless-harnesses):

1. The role's `run_as` decides, if it's set.
2. Otherwise, a role in the coordinator's harness is a subagent, if that harness
   has them. `claude-code`, `agy` and `fx` do. pi has none, so in a task with a pi
   coordinator every role is a process.
3. Otherwise it's a process.

`run_as = "subagent"` is an error in another harness than the coordinator's or in one
without subagents, such as pi, and so is a process in a harness that isn't headless.
`mh doctor` shows how each role runs, why, and for a process what permissions it runs
with. The coordinator's prompt follows each role's run mode, and
[subagent definitions](#subagent-definitions) are generated only for subagents.

So with a Claude Code coordinator, builders and explorers without a harness of their own
are subagents, and a reviewer in agy is a process. A reviewer in the coordinator's
harness is a subagent too, except in pi. It then [records its review
itself](#headless-agents), and landing needs that record just as it needs a process's.
Such a review is less separate: the coordinator starts the reviewer in its own session,
and [mh's blocks](#what-mh-blocks) don't cover it. `run_as = "process"` avoids both.

**Upgrading:** earlier versions ran every reviewer as a process. Now a reviewer in
the coordinator's harness becomes a subagent as soon as you install this version,
in existing tasks too, unless its `run_as` is set.

- `mh task roles <task> --role reviewer.run_as=process` keeps the reviewer of one task
  a process. `run_as = "process"` for the reviewer in the [default
  profile](#the-default-profile) does it for new tasks and those without a copy of the
  profile, such as all from before the upgrade.
- A reviewer's model that subagents can't take, such as `opus[1m]` in Claude Code or
  a `gemini-…` ID in agy, is a config error then, also if only a profile puts the
  reviewer in the coordinator's harness. The error names `run_as = "process"` as a way
  out.
- A reviewer without a model runs on the coordinator's model, not on the harness's
  own default.
- A coordinator that's running during the upgrade still has the old instructions. It's
  told to load them again with `mh role coordinator` when it runs
  `mh agent run reviewer`, which mh refuses then, or when it moves on to another phase.
  Until you start it again, Claude Code may ask about `mh agent begin` and
  `mh agent finish`, since each launch sets which commands run without a prompt.
- [Services](#services) that only the reviewer's model needs now start with the
  coordinator. One that was running before the upgrade hasn't started them, so run
  `mh service start <name>`, or start the coordinator again.
- If you use agy, replace all `allow` rules for `mh` in your config with those of the
  [recommended settings](#coordinators-in-agy). The ones for `mh agent begin` and
  `mh agent finish` are new, and the older ones also let a second command through, on a
  line of its own.
- If you replaced sections of the prompts, [compare them](#customizing-prompts).

**Permissions (`permissions`).** Nobody can answer a permission
prompt inside a process, so `permissions` says what happens instead (`auto` or
`full`; for processes only; `mh doctor` warns if it's set for a subagent):

- **`auto`:** the harness's own automatic mode allows or refuses each call.
- **`full`:** nothing is checked. The agent can do whatever you can, in any
  folder on your machine, and can read, post or change things through your MCP
  servers. [mh's blocks](#what-mh-blocks) below catch likely mistakes and
  **aren't a security boundary**. The stricter choices are
  `permissions = "auto"` and `run_as = "subagent"`.

When `permissions` is unset (empty), mh computes the default from what the
harness offers: `full` for builders, and `auto` for reviewers and explorers,
falling back to the other if the harness offers only one (`mh doctor` says so).
Setting a value that the harness doesn't offer is a config error. pi never asks
before it acts, so it offers only `full`: a pi reviewer or explorer, too, can run
any command. For adapters
without `@access`, and how `read_only` applies to reviewers and explorers under
either value, see [Headless harnesses](#headless-harnesses). Process prompts
also tell all three roles not to start agents of their own and to use MCP
servers for reading only, leaving anything that posts or changes state to the
coordinator.

**For a broken tool, container or machine, a role stops and reports it.** Every
builder, explorer and reviewer prompt, for a subagent and for a separate process
and in every harness, tells the role to stop and report to the coordinator
instead of repairing or installing anything or searching outside the task folder
and the repos' main checkouts. The coordinator treats such a report as a blocked
step and tells you. This is a prompt rule, not a block. It matters most where
permissions check nothing (`full`, and pi) or hold back little (fx's `auto`).

**Models.** A process takes any model name. A subagent needs one that the
coordinator's harness takes for subagents, and any other is a config error. With
`claude-code` that's a Claude model: `opus`, `sonnet`, `haiku`, `fable`, or an
ID like `claude-<family>-…`. The [definitions](#subagent-definitions) use the ID as
written, and the coordinator's prompt its family. With `agy` it's `inherit`,
`flash_lite`, `flash` or `pro`. agy can't start a subagent whose definition names any
other model, so mh refuses those. With `fx` it's an ID from `fx models`, with its
provider. mh doesn't know fx's models, so it refuses only the names of Claude Code's and
agy's, which a role can have left over from another coordinator. An fx process takes the
same models, so `run_as = "process"` is no way around that.

A role can also have no model, in any harness. As a subagent it then runs on the
coordinator's model, and as a process, like a coordinator without one, on the harness's
own default.

**Effort.** A subagent without an `effort` runs with the coordinator's. With
`claude-code` and `fx`, mh writes it into the subagent's definition. agy's subagents can't
have their own, so there it has no effect, and `mh doctor` warns about it.

**Timeouts.** `roles.builder.timeout` (`2h`), `roles.explorer.timeout` (`30m`)
and `roles.reviewer.timeout` (`30m`) apply to processes only, excluding any wait
for [services](#services). `mh doctor` warns about one that you set for a subagent.
mh doesn't end a subagent that hangs, so if one seems stuck, ask the coordinator to look.

#### What mh blocks

Every process started by `mh agent run` — builder, explorer and reviewer alike,
in any harness — has two blocks set by mh itself. The session of a [review
task](#review-tasks) has the second one, as it was when the session started: a repo that the
task gets later is only blocked from the next start on.

- **Commands:** `mh task land`, `mh task archive`, `mh task delete`,
  `mh task rm-worktree`, `mh task roles`, `mh task freeze`, `mh task unfreeze`,
  `mh review add`, `mh review refresh` and `mh cleanup delete` refuse with exit 1 when
  `MH_ROLE` is `builder`, `explorer` or `reviewer`, printing
  `<command> is refused for the <role> (MH_ROLE=<role>); only the coordinator does this`.
  `mh task roles` does so even if it would only show the roles. `mh task run` is
  refused in the same way with `--profile`, `--role` or a flag per role, but not without
  them.
- **Pushes:** mh adds `GIT_CONFIG_*` entries to the process's environment
  (preserving any that are already there) for every remote of each of the task's
  repos, `pr` repos included. A `git push` to any of them — by remote name or
  URL — fails with
  `fatal: '/mh blocks pushes to this repo in this session or process: …' does not appear to be a git repository`.
  Fetches and pushes to other repos (such as a test suite's scratch repos) still
  work.
  - For a remote with its own `pushurl`, git ignores `pushInsteadOf`, so mh uses
    `insteadOf` on the `pushurl`; if that URL is also a fetch URL, fetching from
    it fails in a process too. mh's own commands can still fetch from it: only
    the `git push` of an mh command is blocked.
  - A run, or the session of a review task, doesn't start if mh can't read a repo's
    remotes (for instance, a broken worktree or an unregistered repo whose worktree is
    missing), and `mh task run` and `mh up` say so; repair or remove the broken worktree. A
    non-numeric `GIT_CONFIG_COUNT` in the environment is also an error.

In a review task, the same variables also [turn off git's hooks](#review-tasks), and mh removes
`GIT_CONFIG_PARAMETERS`, with which `git -c` passes its settings on, since those would win.

**Subagents have neither block,** except for the one on pushes in a review task, since they
run in the coordinator's environment, with its `MH_ROLE`. Only the harness's [gate
rules](#gate-rules), which fx only has with its hooks, and their prompts keep a builder, explorer or reviewer that's a subagent from
landing, deleting or pushing. The rules don't cover `mh task roles`, `mh task run` with
flags that change the roles, nor `git push` in a development task with a `pr` repo, so
there it's only the prompt.

**Known gaps — this isn't a security boundary:**

- git matches URL prefixes, so another repo whose URL begins with a blocked one
  is blocked too;
- another form of the same URL (such as SSH instead of HTTPS, or an expanded URL
  when the remote uses a git `insteadOf` shorthand) isn't blocked;
- if your own git config has a `pushInsteadOf` rule matching the remote's exact
  full URL, yours wins over mh's;
- a container or wrapper that drops `GIT_CONFIG_*` from the environment, such as
  `toolbox run`, isn't covered;
- a process that sets out to can unset `MH_ROLE` or `GIT_CONFIG_*` and bypass
  these blocks;
- `podman system migrate`, package installations and broad searches such as
  `find /` aren't blocked: only the prompt asks a builder, explorer or reviewer
  to stop and report a broken tool, container or machine instead.

### Profiles and per-task roles

A profile is a named set of harnesses, models and other role settings. One profile
can be the default, which new tasks run on. Any other changes parts of it, for the
tasks that you choose it for:

```toml
[roles]
profile = "main"                     # the default profile

[profiles.main.roles]
coordinator = { harness = "claude-code", model = "opus", effort = "high" }
reviewer    = { harness = "agy", effort = "high" }

[profiles.quick.roles]               # on top of main
coordinator = { model = "sonnet", effort = "medium" }
reviewer    = { harness = "myagent" }    # a headless harness, as below
```

```sh
mh task new fix-login --repos myapp                    # runs on main
mh task new fix-typo --repos myapp --profile quick     # runs on main with quick on top
```

A profile may set `harness`, `model` and `effort` for every role, and `run_as`
and `permissions` for all but the coordinator. When it changes the harness a role
runs in and sets no model for it, the role [has none](#how-roles-run), whatever the
default profile says. That includes a builder, explorer or reviewer that follows the
coordinator's harness, but not one with its own. Whenever mh loads its config, it checks
every profile, and an invalid one is an error.

#### Managing profiles

`mh profile list` prints what each role of a new task runs on with each profile, the
[default one](#the-default-profile) included:

```
main (default), 3 tasks
  coordinator  claude-code opus
  builder      claude-code
  explorer     claude-code
  reviewer     agy

quick, 1 task
  coordinator  claude-code sonnet
  builder      claude-code
  explorer     claude-code
  reviewer     myagent

2 tasks have no copy of a default profile, and follow main
```

- A role has its harness and its model, as the config names it: an alias stays an alias,
  and `mh profile show <name> --verbose` and `--json` have the model it stands for.
  Without a model, or with an alias for none, only the harness is shown: the role runs on
  its default model, or as a [subagent](#how-roles-run) on the coordinator's. `MH_SET` and
  `--set` count.
- The number of tasks is that of the active tasks that [record the
  profile](#what-a-task-records), as their own or as their copy of the default one. The
  last line has the number of tasks without a copy, if there are any, which follow the
  config's default profile. A task whose `task.toml` can't be read isn't counted,
  and a warning names it.
- When the width is known, as in `mh task list`, a line that's longer is cut with `…`.
- `--json` prints `default` (empty without a default profile),
  `tasks_following_default` (the tasks in that last line) and `profiles`. Each of these
  has its `name`, `default` (true for the default one), the config `files` that define
  it, the number of `tasks`, its `own` values by role, and `roles`, with the same
  objects as in `mh task roles --json`.

`mh profile show <name>` prints one profile, with what each role of a new task runs on:

```
profile quick, on top of the default profile main
defined in /home/<you>/.config/mh/config.toml, 1 active task records it

ROLE         HARNESS       MODEL   EFFORT  RUNS AS
coordinator  claude-code*  sonnet  medium  -
builder      claude-code*  -       -       subagent
explorer     claude-code*  -       -       subagent
reviewer     myagent       -       high*   process, auto

* from the default profile main
```

- **`*` marks a value that the profile doesn't set itself,** and the last line says where
  it's from: the default profile, `MH_SET` or `--set`. If there are several such sources,
  it names them all. What nothing sets has no mark: the run mode that follows from the
  harnesses, and mh's own default for a process's permissions.
- **`-`** means that there's no value. Without a model, a role runs on its harness's
  default one, or as a subagent on the coordinator's. An alias stays an alias here too.
- **RUNS AS** is [how the role runs](#how-roles-run): as a `subagent`, or as a `process`
  with `auto` or `full` permissions. A plain `process` has the permissions that its
  harness's arguments set.
- **`--verbose`** prints each value with its source instead of the table, with the time
  limits, the model that an alias stands for, and why a role runs as it does:

  ```
  coordinator: claude-code, model sonnet, effort medium
    harness = "claude-code"  # profile main
    model = "sonnet"  # profile quick
    effort = "medium"  # profile quick
  …
  ```

- When the width is known, as in `mh task list`, the last column is shortened with `…` to
  fit.

Its `--json` prints the profile's object from `list`, with `default_profile`, the
default profile's name, added.

`mh profile default` prints the default profile's name.

If the config is invalid, or has no default profile, these three commands print what
they can, then the errors, and exit 1. An invalid profile is marked `invalid` in `list`
and has no roles there, and with `--json` it has an `error` instead of `roles`. The same
goes for a profile that's only invalid with `MH_SET` or `--set`. Without a default
profile, one that doesn't name the coordinator's harness is invalid too, and `show` has
`-` as the harness of a role without one. Any other shows what it would be as the
default. What an older config sets in `[roles.<role>]` doesn't count for either.

Four commands change profiles in the config files: `new`, `set`, `rm` and `default`. With
only a name, `mh profile new` asks what each role runs on:

```
$ mh profile new thorough
reading agy's models…

  ROLE         HARNESS      MODEL          EFFORT
  coordinator  claude-code  sonnet         medium         leads and talks to you
  builder      claude-code  coordinator's  coordinator's  writes the code
  explorer     claude-code  coordinator's  coordinator's  reads code for others
  reviewer     agy          default        default        independent check

Enter to create profile thorough, or a role to change: coordinator

Coordinator's harness:
  1) agy
  2) claude-code
Number or name, or Enter for claude-code:
…
Enter to create profile thorough, or a role to change:
created profile thorough in ~/.config/mh/config.toml
To use it: mh task new <name> --profile thorough
```

- **The questions** are those of [`mh init`](#usage) about the roles, with the same
  harnesses, models and efforts to choose from. The table starts with what the default
  profile sets, or without one with what `mh init` proposes. Each change is checked against
  your config files. Enter creates the profile, also if you changed nothing. Until then
  nothing is written, so Ctrl+C leaves without a profile.
- **All four roles are written,** each with its harness, so the profile stays what the
  table showed when the default profile changes. What the default profile sets and the
  table didn't have is written as an empty value, such as `model = ""`. A model or effort
  that neither had isn't written, so the profile gets it if you add it to the default one
  later. `run_as` and `permissions` aren't asked for, and are copied from the default
  profile.
- **They need a terminal of your own.** Elsewhere, as in a script or when an agent runs the
  command, `mh profile new` with only a name is a usage error, and exits 2. With any of the
  flags below, it asks nothing.

With flags, and for the other commands:

```sh
mh profile new quick --coordinator claude-code,sonnet --reviewer agy
mh profile new careful --from main --role coordinator.effort=max
mh profile set quick --coordinator ,,medium --unset reviewer
mh profile default careful
mh profile rm quick
```

- **`--coordinator`, `--builder`, `--explorer` and `--reviewer`,** in `new` and `set`,
  each take `<harness>[,<model>[,<effort>]]` for their role. They're short for `--role`:
  `--reviewer agy,,high` is `--role reviewer.harness=agy --role reviewer.effort=high`. An
  empty part sets nothing.
- **`--role <role>.<key>=<value>`** sets one value, with the keys of `mh task new --role`.
  It's for what the flags per role can't set: `run_as`, `permissions`, an empty value such
  as `--role reviewer.model=`, and a model with a comma in its name. For the same key, it
  wins over the role's own flag, whatever their order.
- **`new`** adds the profile at the end of `config.toml`. The name has letters, digits, `-`
  and `_`, and no config file has it yet. With flags, only what they set is written, and
  the rest follows the default profile. `--from` copies what the other profile sets itself,
  and the other flags go on top. If they change the harness a role runs in, the copied
  model is dropped.
- **`set`** changes single values. The flags above set them, `--unset <role>.<key>` removes
  one, and `--unset <role>` removes all that the profile sets for the role. Every `--unset`
  comes first, so `--unset reviewer --reviewer agy` replaces what the reviewer had. A new
  harness doesn't drop the profile's model here; add `--unset <role>.model` for that.
  `--unset` also removes a misspelled key or role, and only prints a note about what the
  profile doesn't set.
- **`rm`** removes the profile from every config file that defines it. It refuses the
  default profile; make another one the default first. It also refuses a profile that
  [a type of task](#a-profile-per-type-of-task) names, and says which key to change. If
  active tasks record the profile, it names them.
- **`default <name>`** sets `roles.profile`, in the file that sets it now or else in
  `config.toml`. The profile has to [stand alone](#the-default-profile), and the other
  profiles have to be valid on top of it.

**Which file:** `set` changes a value in the last file that sets it. A new value goes into
the last file that has the role in this profile, or else into the last that defines the
profile. What `--unset` names is removed from every file. The rest of each file stays as it
is, comments included. A value that spans several lines can't be changed, nor can a file
that mh can't read, such as one with a number where a role needs text. Edit those by hand.

**Without a default profile,** all four commands still work, so `new` and `default` can
create one without `mh init`. mh only checks what it can of the profiles then: the full
check comes with `default <name>`.

**Nothing is written if the config files would be invalid.** The command then prints what's
wrong and exits 1. So several values that are only valid together go in one command, and a
profile that's invalid now can be repaired if one command fixes all of it. `MH_SET` and
`--set` don't count for that and aren't written. If `MH_SET` also sets keys of the profile,
or `roles.profile` for `default`, a warning names them.

**Existing tasks keep** [what they recorded](#what-a-task-records), also when their profile
is removed. `mh task roles <task> --profile <name>` moves one to the profile as it is now.
A change of the default profile, or of which one that is, only reaches tasks without a copy
of one. After `set` and `default <name>`, mh says how many tasks record the profile, and
names those that the change reaches.

#### The default profile

`roles.profile` names it, and [`mh init`](#usage) writes one. mh has no roles of its own,
so without it there's nothing to run a task on:

```
roles.profile: the config has no default profile; run mh init to create one
```

- **Every command fails with that error,** also for tasks that exist, except those that
  set up or repair mh, or don't need the config: `mh init`, `mh doctor`, `mh config`,
  `mh profile`, `mh install`, `mh version` and the [hooks](#hooks). `mh doctor` reports
  it as a failure. `mh config show`, `get`, `list` and `edit`, and `mh profile list`,
  `show` and `default` without a name do their work, then exit 1 with it. `mh repo rm`
  and `mh task roles` without changes also do theirs, as with any invalid config.
- **It stands alone,** so it has to name the coordinator's harness. A role without a
  harness follows the coordinator's. A role without a model runs on its harness's own
  default, or as a subagent on the coordinator's model. Without an effort, it's the
  harness's or the coordinator's too.
- **`harness`, `model`, `effort`, `run_as` and `permissions` only go in profiles.**
  A config file that sets one in `[roles.<role>]` is an error, which names the key to
  move it to. `timeout` stays in `[roles.<role>]`, since a profile can't set it.
- **For a single command,** `MH_SET` and `--set` still take all of these keys, as in
  `--set roles.builder.model=sonnet`. They can't repair a default profile that's
  invalid by itself, though; for that, `--set` the profile's own key, which the error
  names.
- **To upgrade a config without one,** run `mh init`. It also moves such keys from
  `[roles.<role>]` into the new profile. Earlier versions ran roles that you hadn't set
  on `opus` in Claude Code, and the reviewer in agy, with the effort `high` for the
  coordinator and the reviewer. None of that is built in any more, nor are the aliases
  `strongest` and `reviewer`: a role, profile or task that names one needs it in your
  `[models]`. To choose another, or one that you wrote yourself, run
  `mh profile default <name>`. That's refused while a config file has such keys in
  `[roles.<role>]`, and the errors name where to move each one. Move them with
  `mh config edit` first.
- **A change of it reaches new tasks only,** since each task [records a
  copy](#what-a-task-records). Only tasks without a copy follow the config.

`mh config show` gives the default profile's values the source `profile <name>`.

#### A profile per type of task

New tasks of one [type](#types-of-tasks), `development` or `review`, can run on a profile of
their own:

```toml
[types.development]
profile = "careful"
```

- **`mh task new` without `--profile` then works as with `--profile careful`,** and so does
  [`mh review`](#starting-a-review) with `types.review.profile`. The task
  [records](#what-a-task-records) that profile, on top of a copy of the default one, and
  the role flags go on top of it.
- **`--profile` wins,** also with the default profile's name, which gives a task on that
  one alone. Without the key, or with an empty one, new tasks run on the default profile.
- **It only counts when a task is created.** Tasks that exist keep what they recorded,
  also when `mh task new` adds a repo or an issue to one.
- **The type and the profile have to exist.** Anything else is an error whenever mh loads
  its config. `mh profile rm` refuses to remove the profile while the key names it.
  `mh config set types.development.profile <name>` changes the key, and `""` as the name
  goes back to the default profile.

#### What a task records

Choose a task's roles when you create it, with a profile, single values, or both:

```sh
mh task new fix-login --repos myapp --profile quick --role reviewer.model=<model>
mh task new fix-search --repos myapp --coordinator claude-code,sonnet --reviewer agy,,high
```

- `--coordinator`, `--builder`, `--explorer` and `--reviewer` each take
  `<harness>[,<model>[,<effort>]]` for their role. They're short for `--role`, as in
  [`mh profile new`](#managing-profiles): an empty part sets nothing, and for the same
  key, `--role` wins.
- `--role` takes the same keys as a profile and applies on top of it. If a key is
  given twice, the last one wins. An empty value, as in
  `--role coordinator.model=`, means the harness's own default; not every key
  can be empty.
- mh checks the resulting roles before it creates anything.
- If the coordinator and the reviewer run in the same harness, `task new` prints
  a note that the task's reviews aren't independent.

The task's `task.toml` then has:

- **a copy of the default profile.** So the task keeps running on it when you edit that
  profile, or name another one in `roles.profile`;
- **the name and the values of the profile from `--profile`,** or else from
  [the task's type](#a-profile-per-type-of-task), and those from `--role` on top. Editing
  the profile later doesn't change the task. Without either, or with the default profile's
  name, there's no profile name besides the copy's;
- **the coordinator's harness,** always, and another role's whenever it records that
  role's model, since a model only suits its own harness. An empty one means the
  coordinator's.

**The rest follows the config,** such as each role's `timeout`, and what a
[model alias](#configuration) stands for, since aliases are recorded as written.

**A task without a copy** was created by an older mh. What it doesn't record itself
follows the config's current default profile.

**`roles.profile` from `MH_SET` or `--set` doesn't reach a task that has a copy,** just
like the key in a config file. It counts for a new task, for a task without a copy, and
together with `--profile` in `mh task roles` or `mh task run`, which takes a new copy.
To run a task on something else for a single command, `--set` the role's own key, such
as `roles.coordinator.model`.

Running `task new` again for the task accepts the recorded values, or no flags at
all, and refuses any others without changing anything. `mh task status` prints what's
recorded, `mh task roles` what each role runs on as a result, and `mh config show --task`
the whole config.

`mh task roles` prints the same table as [`mh profile show`](#managing-profiles), and
takes `--verbose` too. It shows the roles of the task's type: a profile can have others,
which the task records but never uses, so mh doesn't check whether they fit the config. Here, `*` marks what's set elsewhere than in the task. The task's
copy of the default profile counts as recorded, so it's mostly a task without a copy that
has marks:

```
task old-task, no profile, no default profile recorded

ROLE         HARNESS      MODEL  EFFORT  RUNS AS
coordinator  claude-code  opus*  high*   -
builder      claude-code  -      -       subagent
explorer     claude-code  -      -       subagent
reviewer     agy*         -      high*   process, auto

* from the config's default profile main
```

#### Changing a task's roles

`mh task roles` changes what the task records:

```sh
mh task roles fix-login --role builder.model=sonnet
mh task roles fix-login --reviewer agy,,high       # short for two --role flags
mh task roles fix-login --reset builder            # drop what's recorded for it
mh task roles fix-login --profile quick            # instead of everything recorded
mh task roles fix-login --profile main             # move it to the default profile as it is now
```

- **`--profile` replaces everything,** values from `--role` included. The task gets a new
  copy of the config's current default profile, with the named profile on top. So with
  the default profile's own name, the task moves to that one alone. That's also how a
  task without a copy gets one.
- **`--role` and `--reset` leave the copy as it is.** A role that you reset runs on the
  task's copy again, or in a task without one on the config's default profile. `--reset`
  drops everything else that's recorded for the role, `run_as` included, so to undo one
  value, set that one with `--role`.
- The flags apply in a fixed order, whatever their order on the command line: first
  `--profile`, then `--reset`, then the flags per role, then `--role`. The last two work
  as in `task new`.
- The coordinator's harness is always recorded. After `--reset coordinator`, or with a
  profile that doesn't name one, that's the one in the task's copy of the default
  profile, or without a copy in the config's.
- If a role ends up in another harness, its recorded model is dropped, unless you
  give one in the same command. That includes a role that follows the coordinator's
  harness.
- Only the roles of the task's type can be changed. A flag for another one is a usage
  error (exit 2).
- mh checks the result like `task new` does. If it refuses a change, nothing was
  changed. This also works if the recorded roles no longer fit the config.
- It prints a line per role that now runs on something else, and when that takes
  effect. The coordinator's changes apply the next time it starts, the others' from
  the role's next run. Agents that are running aren't touched, whether they're
  subagents or [separate processes](#how-roles-run).
- A change can also turn a builder, explorer or reviewer from a subagent into a
  separate process, or back. The coordinator then gives any more work to a new
  agent instead of continuing the earlier one.
- If another role than the coordinator changed, mh tells a running coordinator to load
  its instructions again with `mh role coordinator`. The [hooks](#hooks) do that at its
  next prompt or when its turn ends, whichever comes first. If the coordinator ran `mh
  task roles` itself, the command tells it, with `--json` on stderr. In an [fx without
  hooks](#what-mh-cant-see-in-fx), only that works. If you run the command yourself,
  tell the coordinator to run `mh role coordinator`, as the output says.
- The task's earlier coordinator sessions that mh has a record of are told too, if you
  reopen them, with `--continue` or in the harness: once, at the first prompt. A new
  coordinator loads the current instructions anyway.
- The coordinator's instructions let it change roles only when you ask for it. It may
  suggest a change.
- **The coordinator's harness can't change while a coordinator is running,** or, with
  the tmux runner, while a program other than a shell runs in its pane, since that
  may be one that mh has no record of, or while one that mh has just started there
  isn't up yet. Its model and effort can. To switch:

  ```sh
  mh task stop fix-login
  mh task roles fix-login --role coordinator.harness=agy
  mh task run fix-login
  ```

  `mh task stop` can't end a coordinator in an fx without hooks, so end that one yourself.

  The new coordinator picks up from the task's files. mh removes the files it
  generated in `.claude/`, `.agents/` or `.fx/` for the old harness, if they're still as mh
  wrote them, and the folders that are empty after that. It warns about any that it
  leaves. The next launch writes those for the new harness.

  After switching back, `mh task run --continue` reopens the last conversation in
  that harness, which doesn't know what happened since. A plain `mh task run` is
  better then.
- A builder, explorer or reviewer that runs as a separate process
  [can't use](#what-mh-blocks) `mh task roles`, or `mh task run` with `--profile`,
  `--role` or a flag per role.

**Changing them and starting the task in one command.** `mh task run` takes
`--profile`, `--role` and the flags per role too. With this profile, a stopped task goes
on with an agy coordinator and a Claude Code builder in a process of its own:

```toml
[profiles.local]
roles.coordinator.harness = "agy"
roles.builder.harness = "claude-code"
roles.builder.run_as = "process"
```

```sh
mh task run fix-login --profile local --role reviewer.model=pro
```

If the reviewer is in agy, as in `main` above, it becomes the coordinator's subagent
here, and its model has to be one that [agy's subagents take](#how-roles-run).

- The change is saved to the task, not used for this launch only, and the rules are
  those of `mh task roles`. There's no `--reset`.
- **It's saved only if the coordinator can then be started or reached,** as far as mh
  can tell beforehand. For example, nothing changes if there's no terminal to start
  it in, if `--here` is refused, or if `--continue` finds no conversation in the
  harness that the change leads to. Nothing changes either if the coordinator would
  start in the current terminal, but its harness's program isn't on your `PATH`. In
  another tmux pane, mh types the command without checking that.
- **If the launch fails after that,** the error says that the roles were changed. The
  exception is a failure in the coordinator's tmux pane, such as a
  [service](#services) that doesn't start or a missing program: that shows only in
  the pane, after `mh task run` has ended. The task has the new roles by then, so
  the command to try again that mh prints there for a service uses them.
- **If the coordinator is running,** mh changes the roles and goes to its window. With
  the terminal runner, which has no window to go to, the command is refused; use
  `mh task roles` there.
- If something else runs in the coordinator's pane, a coordinator is still starting
  there, or mh doesn't know the pane, the roles are changed, but nothing is started. A
  change of the coordinator's own then applies the next time it starts.
- If the task has these roles already, mh says `roles: nothing to change` and starts
  the coordinator.

### Coordinators in agy

Choose agy for a task with a profile, here with Claude Code as its reviewer:

```toml
[profiles.agy.roles.coordinator]
harness = "agy"
model   = "gemini-4-neon"            # optional; empty: agy's own default
effort  = "high"                     # only used together with a model

[profiles.agy.roles.reviewer]
harness = "claude-code"
model   = "opus"

[harnesses.agy]
launch_args = [
  "--mode", "auto",
  "--settings", '{"permissions":{"allow":["command(regex:mh\\x20+agent\\x20+run\\x20+(reviewer|explorer)\\x20+--brief\\x20+notes/[A-Za-z0-9._-]+\\x20+--out\\x20+notes/[A-Za-z0-9._-]+(\\x20+--resume)?)","command(regex:mh\\x20+agent\\x20+run\\x20+builder\\x20+--brief\\x20+notes/[A-Za-z0-9._-]+\\x20+--out\\x20+notes/[A-Za-z0-9._-]+\\x20+--worktree\\x20+[A-Za-z0-9._-]+(\\x20+--step\\x20+[0-9]+)?(\\x20+--resume)?)","command(regex:mh\\x20+agent\\x20+begin\\x20+reviewer\\x20+--brief\\x20+notes/[A-Za-z0-9._-]+\\x20+--out\\x20+notes/[A-Za-z0-9._-]+)","command(regex:mh\\x20+agent\\x20+finish\\x20+--out\\x20+notes/[A-Za-z0-9._-]+\\x20+--review\\x20+[0-9a-f]{8}\\x20+<<\u0027MHEND\u0027\\n(([^M\\n][^\\n]*|M([^H\\n][^\\n]*|H([^E\\n][^\\n]*|E([^N\\n][^\\n]*|N([^D\\n][^\\n]*)?)?)?)?)?\\n)*MHEND\\n?)","command(regex:mh\\x20+task\\x20+status(\\x20+[A-Za-z0-9][A-Za-z0-9._-]*)?(\\x20+--json)?)","command(regex:mh\\x20+task\\x20+preview(\\x20+[A-Za-z0-9][A-Za-z0-9._-]*)?(\\x20+--repo\\x20+[A-Za-z0-9][A-Za-z0-9._-]*)*(\\x20+--json)?)","command(regex:mh\\x20+role\\x20+(coordinator|builder|explorer)(\\x20+--task\\x20+[A-Za-z0-9._-]+)?(\\x20+--step\\x20+[0-9]+)?(\\x20+--phase\\x20+[a-z-]+)?)"]}}',
]
```

```sh
mh task new fix-login --repos myapp --profile agy --from ABC-12
```

- **Use a profile or `--role coordinator.harness=agy`.** To use agy for every new
  task, make the profile the [default one](#the-default-profile). None of these keep the
  models that were chosen for Claude Code. `--set` does: if the builder or explorer has
  one, such as `opus`, mh then refuses the config.
- **The coordinator's model** must be one agy knows; mh doesn't check it. agy
  ignores `--effort` without `--model`, so mh leaves it out when the model is
  empty. The profile above gives `--model gemini-4-neon --effort high`.
- **Every new task folder starts with agy's trust prompt.** agy asks whether you
  trust the folder, even if you already trust one above it. The coordinator
  starts once you say yes, and agy then keeps the folder in its list of trusted
  workspaces.
- **agy doesn't see that it runs over SSH,** since mh removes the SSH variables so
  that agy uses [its keyring login](#agys-login-and-ssh). What agy starts, such as
  its shell commands and `mh agent run` processes, doesn't get them either. If
  you really work over SSH, a login in agy may try to open a browser on the
  remote machine, and copying may go to that machine's clipboard. That's inferred
  from agy's changelog, not tested. `unset_env = []` keeps the variables.
- **Generated files.** mh keeps `.agents/skills/mh-new-task/SKILL.md`,
  `.agents/hooks.json` (mh's [hooks](#hooks), the one for the [gate
  rules](#gate-rules) included), and a [subagent
  definition](#subagent-definitions) for each role that runs as a subagent
  (`mh-builder.md`, `mh-explorer.md` and, if the reviewer runs in agy too,
  `mh-reviewer.md`, in `.agents/agents/`) up to date in the task folder. Your
  changes to them are overwritten; other files in `.agents/` are left alone.
- **After `/clear`,** run `/mh-new-task` to load the coordinator's prompt again.
  `/compact` keeps only a summary of it, so mh tells the coordinator to load it
  at your next prompt.

**What the settings allow.** The coordinator runs `mh` and git outside agy's
sandbox, which hides mh's config and the main checkouts. In Auto mode, agy's own
safety review checks each command that leaves the sandbox, and either approves it
or asks you. The seven `allow` rules let these run without that review, for the
coordinator and its subagents:

- `mh agent run reviewer|explorer --brief notes/<file> --out notes/<file>`, with
  or without `--resume`;
- `mh agent run builder --brief notes/<file> --out notes/<file> --worktree <dir>`,
  with or without `--step <n>` and `--resume`, in that order (with no trailing
  slash on `<dir>`). Because builder processes run with `full` permissions by
  default, this lets the coordinator start a builder with full permissions
  without asking you first — omit this rule if you want agy to ask;
- `mh agent begin reviewer --brief notes/<file> --out notes/<file>`, for a
  [reviewer that's a subagent](#how-roles-run);
- `mh agent finish --out notes/<file> --review <id> <<'MHEND'`, with the findings and
  a last line `MHEND`, as `begin` prints it. Nothing may follow that line, and no line
  of the findings may start with `MHEND`, so the rule doesn't let another command
  through. In the config, the quotes around `MHEND` are `\u0027`, since `'` would end
  the TOML string;
- `mh task status [<task>] [--json]` and
  `mh task preview [<task>] [--repo <repo>]... [--json]`, with the arguments in that
  order. These two rules are optional. Both commands only report, except that `preview`
  also fetches the default branches and, in `pr` repos, the task's own, that both ask
  GitHub about [pull requests](#pull-requests), and that `status` records the answer in the
  task's `.mh/`. The
  coordinator checks the status after each review by a subagent, and without the rules
  agy's safety review took 13 to 17 seconds each time;
- `mh role` for the coordinator, builder and explorer, with or without `--task`,
  `--step` and `--phase`, in that order.

`--settings` lasts for the session and adds nothing to agy's saved settings.
Keep the `\\x20+` in the patterns, which stands for one or more spaces:

- **With plain spaces,** agy matches word by word and accepts anything after the last
  word, including a `--set` that changes what `mh agent run` starts.
- **With `\\s+`,** which earlier versions of these rules had, a line break matches too.
  The shell runs what follows it as a command of its own, for example a script in
  `notes/` that should have been the value of `--brief`.

In a session with agy 1.6.4, each rule let its command run without the safety review,
and none did so for the same command with a line break before one of its values. agy's
safety review checked those instead. It approved all seven, and the second command
ran each time. In one case, the review took it for the value of `--worktree`. So don't
rely on the safety review to stop a second command.

**Use `--mode auto`,** the only mode that mh's agy setup has been checked in.
Shift+Tab also switches agy to a mode that its status line shows no name for.
There, agy didn't accept `BypassSandbox`, the argument with which mh's notes tell
the coordinator to run `mh` and git outside the sandbox. The command ran only
without it, after agy asked for permission. That was one harmless command, not
`mh` or git. Plan and accept-edits modes are untried.

**What the settings don't do:**

- **They block nothing.** mh's [gate rules](#gate-rules) have agy ask you before a
  landing, a deletion, a push, or one of the `gh` commands listed there. Any other
  command, such as a review with `--set`, a redirect or a second command added, goes to
  agy's safety review, and that may approve it without asking you. It did approve
  harmless uses of `--set`. One that replaces the reviewer's command hasn't been tried.
- **They don't limit what a process runs.** A process started with
  `mh agent run` uses its own [permissions](#how-roles-run) and
  [mh's blocks](#what-mh-blocks), and follows the brief that the coordinator
  writes. For a broken tool, container or machine, the role prompt tells it to
  stop and report rather than repair it or search outside the task folder and
  the repos' main checkouts.

### Coordinators in pi

Choose pi for a task with a profile:

```toml
[profiles.pi.roles.coordinator]
harness = "pi"
model   = "<provider>/<model>"       # optional; empty: pi's own default
effort  = "high"                     # pi's --thinking
```

```sh
mh task new fix-login --repos myapp --profile pi --from ABC-12
```

- **Version:** pi 1.8.0 or later, tested with 1.12.0. Older ones lack events that mh's
  extension needs, or have bugs in dialogs, at exit and in waking pi. Processes only
  need [1.1.0](#pi).
- **pi never asks before it acts.** It has no permission prompts, so a pi coordinator
  can run any command and change any file that you can. The only questions are mh's,
  before the commands of the [gate rules](#gate-rules). Processes in pi don't ask even
  those: there, mh only [blocks](#what-mh-blocks) a few commands. In a real run, podman
  was broken, so a builder's tests failed. The builder searched the whole disk for a Go
  toolchain, and then ran `podman system migrate`, which stopped two of the user's
  containers with everything that ran in them. The role prompts tell builders,
  explorers and reviewers to stop and report a broken tool, container or machine
  instead of repairing or searching for it, and the coordinator treats such a
  report as blocked and tells you.
- **Every role is a process,** since pi has no subagents. A builder and an explorer
  without a harness of their own run in pi too, always with [`full`
  permissions](#how-roles-run). So does the reviewer, if neither the profile that chose
  pi nor the [default one](#the-default-profile) names a harness for it. In pi, it's a
  process too, with [mh's blocks](#what-mh-blocks), and `run_as = "subagent"` is a
  config error for every role. The coordinator is told not to use agents of other pi
  extensions in their place.
- **Processes run in the background.** The coordinator starts each `mh agent run` with
  the extension's tool `mh_agent_run`, and a message with the output and exit status
  wakes it when the run ends, once pi is idle.
  - If a run has ended during a turn, its result starts a new turn right after that one,
    also if you pressed Esc. Press Esc again to stop the coordinator then.
  - Esc doesn't end a run, and neither do `/new`, `/resume`, `/fork` and `/reload`. But
    only the session that started a run hears of its end. For any other, `mh task
    status` shows the run, and its report is in the task's `notes/`.
  - Neither pi nor `mh task status` shows how far a run has got, only that it's still
    going. For a builder, look at its worktree, for example with `git status` and
    `git log`. For any role that runs in pi, this prints what it has written so far, where
    `<out-name>` is the name of its report or findings file, such as `step-1-report.md`:

    ```sh
    mh task transcript <task> --session "$(cat <task>/.mh/runs/<out-name>.session)"
    ```

    Its tool calls are only in pi's session file, whose path `--json` gives as
    `transcript`. The run's own output in `.mh/runs/` doesn't help: the `.json` file is
    empty until pi ends, and the `.log` file only has pi's warnings and errors.
  - When you exit pi, or its window closes, mh ends the runs that are still going. If
    pi is killed or crashes, they go on.
- **After `/new`,** run `/mh-new-task` to load the coordinator's prompt again.
  `/compact` keeps only a summary of it, so mh tells the coordinator to load it again.
- **Your pi setup applies:** your settings, extensions, MCP servers and `AGENTS.md`
  files load next to mh's extension. If another extension has a command or a tool
  with the same name as mh's, mh's may not work. If one is slow to handle a
  prompt that you typed, and a run's result comes in that time, pi can refuse the
  prompt, and the model never gets it. Slow means more than 2 seconds, or any time at
  all if you load the extension with `-e` in `launch_args`. `--no-approve` makes pi
  ignore `.pi/` and `.agents/skills` in the task folder and its parents. `--approve`
  in `harnesses.pi.launch_args` makes it load them. If your `launch_args` have
  `--tools` with a plain list, add `mh_agent_run` to it.
- **Use a profile or `--role coordinator.harness=pi`.** To use pi for every new task,
  make the profile the [default one](#the-default-profile). None of these keep the models
  that were chosen for Claude Code. In a task that already has a Claude Code coordinator,
  `--set roles.coordinator.harness=pi` does, also for a builder and an explorer that
  follow it. So set their models with it, or pi looks for a model like `opus`.
- **The model:** mh doesn't check it, and pi also takes a part of a name. A role
  without one, whether the coordinator or a process, depends on pi's own default. If
  that names a model that its server doesn't have, the role's requests fail.
- **A model behind a local server:** mh can't tell what pi's own default needs, so it
  doesn't start a [service](#services) for it. Give the role a model alias with `needs`,
  and mh starts the service before pi. If the alias has `id = ""`, pi still uses its own
  default.
- **The effort can get lost** with a model on a local server. When pi starts, it lowers
  the effort to what it has stored about the model, without asking the server. With some
  providers, such as pi's own for llama.cpp, it only learns a model's thinking levels
  when an interactive pi looks at the server while the model is loaded. Until then, pi
  sends no level for that model, whatever the role's effort, not even `off`, and records
  `off`. Whether the model thinks is then up to the server, and mh doesn't notice.
  - Open `/model` in pi once the model has answered, wait for "Model catalogs
    refreshed", and then start the role again. pi keeps the levels, also for when the
    model is unloaded. But if an interactive pi looks while the model is still loading, pi
    forgets the model and its levels, and you have to open `/model` again later.
    `pi update --models` isn't enough. Or use a provider in pi that knows the levels
    beforehand.
  - A coordinator's pi shows the level next to the model, at the bottom of its screen, or
    no level if it knows none for the model. For a process, look for `thinkingLevel` in
    its session file. Neither counts if pi warned "Using custom model id" at its start: it
    has forgotten the model, and may send no level although it shows one. For a process,
    that warning is in the run's `.log` file in `.mh/runs/`.
- **Nothing is generated in the task folder,** and there's nothing to install: the
  launch writes the extension.
- **What mh can't see:** dialogs of other extensions don't show as `needs you` in
  `mh task status`. mh's extension doesn't pass on a prompt that you type while pi
  works, so mh doesn't tell the coordinator about changes that you made to `task.md`
  or `design.md` during that turn.

### Coordinators in fx

**This is experimental.** It has only been tried with fx 0.0.21 on its default model,
with small tasks in scratch repos and two small real tasks. Each real one had a single
step, built by a subagent, and agy as the reviewer. fx kept to the phases and waited for
the approvals. The first ran without hooks. The second had them, on the dev channel: fx
also asked before the landing, and the coordinator loaded its instructions again when mh
reminded it after `/compact`. In a scratch task with hooks, we also tried the states in
`mh task list`, `mh task stop`, `mh task run --continue`, a second fx in the same task,
your edits to `task.md` and the check of the front matter. `mh down` hasn't been tried with
a real fx yet.

What mh sees and guards depends on fx's channel:

| | Stable | Dev, with its [hooks turned on](#hooks-in-fx) |
|---|---|---|
| `mh task status` | `unknown`, or what `progress.md` or a [pull request](#what-an-open-pull-request-needs) needs | working, idle, waiting on agents, permission prompts |
| Document history, your edits, the front matter check | no | yes |
| [Gate rules](#gate-rules) | only its prompt, or a rule of your own | the coordinator's command asks you, a subagent's is refused |
| `mh task stop`, `--continue`, `mh task transcript` | no; a transcript with `--session` | yes |

A dev build with its hooks off is like a stable one.

Choose fx for a task with a profile, here with Claude Code as its reviewer:

```toml
[profiles.fx.roles.coordinator]
harness = "fx"
model   = "<provider>/<model>"       # optional, an ID from `fx models`; empty: fx's own default
effort  = "high"                     # one that the model has

[profiles.fx.roles.reviewer]
harness = "claude-code"
model   = "opus"

[harnesses.fx]
launch_args = ["--auto"]             # optional; otherwise fx uses the mode from its own settings
```

```sh
mh task new fix-login --repos myapp --profile fx --from ABC-12
```

`--role coordinator.harness=fx` also works. To use fx for every new task, make the
profile the [default one](#the-default-profile). None of these keep the models that were
chosen for Claude Code, as [for agy](#coordinators-in-agy).

- **Roles in fx are subagents by default,** also the reviewer. Builders, explorers and
  reviewers have each run as one in our tests. `effort` works for them, unlike in agy.
- **Roles in other harnesses are processes.** A command that ends in the background
  doesn't wake fx, but a subagent's report does. So the coordinator starts each
  `mh agent run` through a small subagent, `mh-runner`, which only runs that command,
  waits for it and passes on its output. It runs on the coordinator's model.
- **An effort that the model doesn't have** isn't noticed when you set it. A process
  fails at its first run, with `UnavailableReasoningEffort`. A subagent runs anyway: by
  fx's source, with the closest level that the model has. What fx does with the
  coordinator's own wasn't tried. `fx models --json` lists the levels.
- **A subagent has no time limit,** unlike a process. fx tells the coordinator once
  if a subagent's command is quiet for long, but not if the subagent just doesn't get
  anywhere. If one seems stuck, ask the coordinator to look.
- **Generated files.** mh keeps `.agents/skills/mh-new-task/SKILL.md` and
  `.fx/agents/` up to date in the task folder: `mh-runner`, and a [subagent
  definition](#subagent-definitions) for each role that runs as a subagent, as
  `profile.json` and `prompt.md`. If fx has [hooks](#hooks-in-fx), it also writes
  `.fx/hooks.json`. Other files in both folders are left alone.

**Starting afresh.** To clear the context, type `/clear` and then `$mh-new-task`, which
picks up from the task's files.

- **Do it only when nothing runs.** `/clear` ends running subagents without a report,
  and with an `mh-runner` also its `mh agent run`, which mh then shows as `interrupted`.
- **Without [hooks](#hooks-in-fx), use it rather than `/compact`.** That keeps only a
  summary of the coordinator's instructions, and only the hooks tell it to load them
  again. In our tests without them, 1 of 3 sessions did so by itself. If you do use
  `/compact` there, type `$mh-new-task` after it. By its docs, fx also compacts by
  itself when the context is 80% full. That wasn't tried.

#### What mh can't see in fx

**With [hooks](#hooks-in-fx),** mh sees about as much as in the other harnesses, but not:

- **anything before the first prompt.** Until then, `mh task status` shows no running
  coordinator, also in a reopened conversation, and after `/clear` or `/resume`. One that
  started before the hooks were on may not show at all: exit it and run `mh task run`;
- **what a turn does right after fx has restarted itself in the middle of it.** fx restarts
  itself for updates, which the dev channel has often. mh still counts it as running, since
  the process stays the same. Between turns, where we've seen it, nothing else changes. By
  fx's own messages, it can also restart in the middle of a turn. We haven't seen that, and
  `mh task status` could be out of date until the turn goes on. Ctrl+G cancels a restart
  that's waiting, and you can [turn fx's updates off](#roles-in-fx);
- **anything in a task folder that you haven't trusted.** mh leaves that to you [in some
  cases](#hooks-in-fx), and says so at each launch. Until then, fx works there without
  mh's hooks, so what's below about an fx without hooks goes for that task. `mh task
  list` shows `unknown (hooks not trusted)`;
- **a subagent's permission request.** fx has the coordinator's model answer it, so it
  doesn't show as `needs you`;
- **your edits to `task.md` and `design.md` while subagents work.** The coordinator is
  told with your next prompt. If a subagent's report starts a turn before that, the edits
  count as that turn's, and it isn't told;
- **what fx does with a cut-off turn.** It goes on with that by itself, so `mh task run
  --continue` starts a [new conversation](#tasks) instead.

**Without hooks,** as in a stable fx, nothing under [Hooks](#hooks) happens, and mh has no
record of fx's sessions:

- `mh task status` and `mh task list` show the task as `unknown` instead of `working`,
  `waiting on agents`, `idle` or `stopped`, and also instead of `out of usage`.
  `needs you` only comes from `progress.md` and from
  [pull requests](#what-an-open-pull-request-needs), and `in review` shows as usual. So do
  the runs and reviews.
- mh takes no snapshots of the documents, so `mh task diff` has nothing to compare
  with. In a task that moved to fx from another harness, `mh task diff` compares with
  the snapshots from before the move, also with `--since approval`, and doesn't say so.
- The coordinator isn't told about your edits to `task.md` and `design.md`, and the
  front matter of `progress.md` is only checked when an `mh` command reads it.
- `mh task run --continue` finds nothing to reopen, and `mh task transcript` needs
  `--session <id>`. `fx sessions` in the task folder lists the conversations.
- `mh task stop` ends nothing, and says so. End fx yourself. [`mh down`](#winding-tasks-down)
  can't stop it either, and the coordinator isn't told that its task is winding down.
  `mh task freeze` [freezes the task anyway](#setting-a-task-aside) if there's no pane to
  look at.
- After you run `mh task roles`, tell the coordinator to load its instructions again.

**Without a running session on record,** mh can only tell from the tmux pane that it
opened whether a coordinator runs. It looks there with hooks too, since the coordinator
can have started before they were on. While fx, or anything else but a shell, runs
there, or while the pane's shell is still starting after mh submitted the coordinator's
command there, `mh task run` only goes to the window, and `mh task archive`, `mh task
delete` and a change of the coordinator's harness are refused. They're also refused if
fx, as the task's coordinator, runs them itself, wherever it runs. Otherwise, without
such a pane, as with the terminal runner, or if it's idle, these three go on. Without
hooks, a note says that mh can't tell. `mh task run`, `mh task new` for an existing task
and `mh up` print such a note too, without hooks, when they start a coordinator and
there was no pane to look at.

**A suspended fx** (Ctrl-Z) without a session on record looks like an idle pane: `mh
task run` starts a second one there, and only the usual checks, such as for uncommitted
changes, still hold back an archive or a delete. Bring it back with `fg` first.

**Without a running session on record, nothing keeps a task to one coordinator.** If you
started one with `--here` in another terminal, a plain `mh task run` that finds the task's
pane idle starts a second one there, without a note. If the task has no window, it opens
one, with a note only if fx has no hooks. With hooks, that's the case before a
conversation's first prompt, also after `/clear` or `/resume`.

#### What isn't guarded in fx

**With [hooks](#hooks-in-fx),** the [gate rules](#gate-rules) have fx ask you before the
coordinator lands or deletes anything, or runs one of the `gh` commands listed
there, and refuse it to a subagent. They have gaps of their own in fx:

- fx's prompt shows the command, but not mh's reason for asking.
- If the hook fails or takes longer than 10 seconds, the command runs.
- Only the command that starts is checked, not text sent to one that already runs.

**Without hooks,** there are no gate rules: only its prompt has the coordinator ask you
before it lands or deletes anything. In our tests, it asked before every landing. fx's
own `auto` mode is no safeguard: it let nearly every command run, also `rm -rf` outside
the task folder and a forced push.

**Have fx ask before a landing, without hooks.** Add this to `~/.fx/settings.json`; fx
takes no permission rules from the task folder:

```json
{"permission": {"bash": {"*mh *task land*": "ask"}}}
```

You then say yes twice, in the conversation and in fx's prompt, which shows the exact
command. In our test, with a rule for one folder and the pattern `*mh task land*`, fx
asked in `auto` about each command that matched, 11 of 11, a subagent's too, until we
chose "don't ask again" for one.

**The form above is from fx's docs and wasn't run.** It's global, since each task has a
folder of its own, and its pattern also covers flags before `task`: `mh --set … task land`
got past the tested one.

- **It's a reminder, not a barrier.** It compares the command's text, so it asks about a
  command that only mentions the words, and misses a landing from a script.
- **Yes is preselected,** so Enter lets the command run. "Don't ask again" covers only
  the exact same command, so not the landing of another commit.
- **If you have more rules,** these are from fx's docs too, and weren't tried: the last
  rule that matches counts, so put this one last among those for `bash`. A folder with a
  `permission` entry of its own in that file ignores the global rules.
- **In fx's `full-access` mode,** no rule applies, by its docs.

### Headless harnesses

A role that [runs as a separate process](#how-roles-run), such as a reviewer in another
harness than the coordinator's, runs through a declarative adapter: the harness's
`headless` table. `agy`, `claude-code`, `fx`, `pi` and `fake` have built-in ones; you
can override their keys or add your own harness:

```toml
[harnesses.myagent.headless]
argv          = ["myagent", "--json", "@model", "@access", "@read_only", "@resume", "-p", "{prompt}"]
prompt_via    = "arg"                # arg | stdin | file
max_arg_bytes = 100000               # arg mode refuses larger prompts
# session     = "given"              # optional; mh picks the session ID, see below
read_only     = ["--read-only"]      # optional; passed for @read_only on reviewers and explorers

[harnesses.myagent.headless.access]  # "@access" expands to one of these, by the role's permissions
auto = ["--mode", "auto"]            # an empty list ([]) offers a value without extra arguments
full = ["--full-access"]

[harnesses.myagent.headless.groups]  # "@name" expands only when all its placeholders are set
model  = ["--model", "{model}"]
resume = ["--resume", "{session}"]

[harnesses.myagent.headless.output]
format   = "json"                    # json | text
response = ["response"]              # dotted paths; the first non-empty wins
session  = "conversation_id"
error    = ["error.message"]         # optional, like response; the reason if the exit code isn't 0
status   = "status"                  # optional
success  = ["SUCCESS"]               # optional; any other status is a failure
usage    = "usage"                   # optional; recorded as is

[harnesses.myagent.headless.output.limit]  # optional; how a failed run says it's out of usage
match    = 'Quota reached'
reset_in = 'Resets in ([0-9dhms]+)'
```

Placeholders are `{prompt}` (arg mode), `{prompt_file}` (file mode), `{model}`,
`{effort}`, `{session}` (empty on a fresh run, unless `session = "given"`) and
`{mh}` (the running mh).
Other braces are passed through as written, so arguments may hold inline JSON.
Point a role at it with `harness = "myagent"` in a
[profile](#profiles-and-per-task-roles). Having the table is what makes a harness
headless; `kind = "headless"` is optional, and the only value `kind` takes.

- **`@access` and `@read_only`** expand from `access.auto` / `access.full` and
  `read_only`. Both names are reserved: defining a group with either name is a
  config error, as is `@access` without any `access` list or `@read_only`
  without `read_only`. An empty list (`[]`) offers that permission value without
  adding arguments. Unlike groups (which drop when a placeholder is empty), a
  placeholder without a value inside `access` or `read_only` fails the run so
  permissions can't silently change.
- **`session = "given"`** is for a harness that takes a session ID instead of
  reporting one. mh passes a new random UUID as `{session}` on every fresh run,
  and the same one again with `--resume`. It's saved before the harness starts, so
  a run that was killed can be resumed too. `{session}` has to be in `argv` or in a
  group that `argv` names, and `output.session` can't be set as well. Don't put it
  in a group with `{model}` or `{effort}`: if the role has no model or effort, the
  whole group is dropped, so the harness never gets the ID and `--resume` starts a
  new conversation. mh doesn't check for that. Without this key, the session is the
  one that the output reports in `output.session`.
- **To run a builder as a process,** an adapter needs `@access` in `argv` and at
  least one `access` list (otherwise a builder process is a config error that
  says what to add). An `argv` override without `@access` keeps working for
  reviewers and explorers while `permissions` is unset (running with whatever
  `argv` sets), but `permissions` can't be set there, and without `@read_only`
  the `read_only` list isn't passed either.
- **`output.error`** words the reason of a run that failed by its exit code:
  `exit status 1: <first line of the error>`. Without it, or if it's empty, the
  first line of the response is used. It's never what makes a run fail, and a run
  that failed by its `status` has just that status as the reason. `limit` reads
  it too, in both kinds of failure.
- **`limit` tells a used-up usage allowance from other failures.** Both keys are
  regular expressions (RE2). A run that failed by itself, so not by a timeout or
  an interrupt, has hit the limit if `match` matches the text from `error`, or
  all of stdout with text output. With JSON output, `match` needs `error`, so a
  response that only mentions a limit never counts. `reset_in` is optional, and
  needs `match`: its first group is the time until the reset, in days, hours,
  minutes and seconds, such as `1d2h` or `36m46s`. If it doesn't match, or mh
  can't read the time, the reset time is unknown. Match text that's only used for
  the allowance: a 429, for example, can also be a short overload. Without
  `limit`, every failure is an ordinary one. To turn off a built-in adapter's
  limit, set both `match` and `reset_in` to `""`.
- **`read_only` applies with either `auto` or `full`** for reviewers and
  explorers (where `@read_only` is in `argv`), so `full` lifts approval checks
  without giving back file-editing tools. Shell commands can still write files,
  so mh's worktree check stays the backstop.

**Built-in adapters and what changed for reviews:**

- **Claude Code** (tested with 2.1.358): passes `--permission-mode auto` for
  `auto` and `--permission-mode bypassPermissions` for `full`, and keeps
  auto-memory off (`{"autoMemoryEnabled":false,"verbose":false}`). For reviewers
  and explorers, `read_only` passes
  `--disallowedTools Edit,Write,NotebookEdit,Agent`, removing file-editing tools
  and subagent spawning while keeping read, shell and other non-edit tools and
  your MCP servers (unlike earlier versions that restricted reviews to four
  tools and passed `--strict-mcp-config`). A model set for agy isn't used in
  Claude Code, so choose it next to the harness:

  ```toml
  [profiles.main.roles.reviewer]
  harness = "claude-code"
  model   = "opus"
  run_as  = "process"                # with a Claude Code coordinator, it's a subagent otherwise
  ```

  Your `CLAUDE.md` files still apply. `launch_args` is for the coordinator and
  doesn't reach processes.
- **agy** (tested with 1.6.4): passes `--mode auto` for `auto` and
  `--dangerously-skip-permissions` for `full`. For reviewers and explorers,
  `read_only` passes `--settings '{"permissions":{"deny":["write_file(*)"]}}'`
  (which denies both `write_file` and `edit_file`), so an `argv` override for a
  read-only agy reviewer is no longer needed; if you copied one from an earlier
  README, remove it so the built-in `argv` applies. agy's is the only built-in
  adapter with a `limit`.
- **fx** (tested with 0.0.21): passes `--auto` for `auto` and `--full-access` for
  `full`. See [Roles in fx](#roles-in-fx).
- **pi** (1.1.0 or later, tested with 1.12.0): see [pi](#pi).
- **Reviews by processes default to `auto` in every harness that offers it,** which is
  all but pi, instead of skipping permission checks (agy) or using a fixed four-tool
  list (Claude Code). If `auto` refuses something a reviewer needs, its summary lists it
  under `Checks not run:`, and `permissions = "full"` for the reviewer lifts approval
  checks while keeping `read_only`, in harnesses that have one.

#### Lists of models

A harness's `models` table says which models and efforts it has. `mh init` offers them,
and leaves the harness out if the list can't be read. [`mh doctor`](#checking-the-setup)
warns about a role's model that isn't in the list, if that comes from a command. Nothing
else in mh uses it, so a role can name a model that isn't listed. The built-in harnesses
have one each, and your own can too:

```toml
[harnesses.myagent.models]
argv         = ["myagent", "models", "--json"]   # a command that lists the models
format       = "json"                # lines | json | table
items        = "data.models"         # json: the array of models, each a string or an object
id           = "id"                  # json: an object's model ID
name         = "name"                # json, optional: its name to show
item_efforts = "efforts"             # json, optional: its array of efforts
# columns    = ["provider", "model"] # table: the columns that make up the ID
efforts      = ["low", "high"]       # optional; for each model that has none of its own
# list       = ["small", "large"]    # the models, instead of a command
# effort_suffixes = ["low", "high"]  # optional: the efforts that an ID can end in
```

- **`lines`** is one model per line: its ID, then optionally a tab and a name. A line
  that has spaces but no tab is skipped.
- **`json`** is a single JSON value. `items` is required, and `items`, `id`, `name` and
  `item_efforts` are dotted paths, the last three inside each object.
- **`table`** has a header row, the first one with every name in `columns`, which is
  required. The cells are separated by spaces, so none can have a space in it. Those
  below `columns` are joined with `/`, as in `<provider>/<model>`.
- **The command** gets no input and runs in an empty folder, with the harness's
  `unset_env` applied. It has 30 seconds, or 10 in `mh doctor`. An exit code other than
  0 is an error, and so is a list without models. `argv` takes no placeholders.
- **`argv` or `list` has to be set,** and `argv` comes first if both are.
- **Without any efforts,** there's none to choose.
- **`effort_suffixes`** is for a harness whose IDs can end in `-` and an effort, like
  agy's. With it, a listed `small-high` is also the model `small` with the effort
  `high`. `mh doctor` goes by that. `mh init` offers `small` once, without the effort, and
  then asks for one of the efforts that it's listed with. It also takes a full ID.

| Harness | Models | Efforts |
|---|---|---|
| `agy` | `agy models` | part of most IDs, such as `gemini-4-neon-high`; `effort_suffixes` has `minimal` to `max` |
| `claude-code` | a fixed list: `opus`, `sonnet`, `haiku`, `fable` | `low` to `max` |
| `fx` | `fx models --json` | each model's own |
| `pi` | `pi --list-models --no-approve` | `off` to `max` |

If a new version of a harness prints something that mh can't read, replace the
command with a list:

```toml
[harnesses.agy.models]
argv = []
list = ["gemini-4-neon-high", "gemini-4-neon-low"]
```

`mh doctor` then no longer checks that harness's models.

If you replaced a built-in harness's command in `headless.argv`, for example with a
wrapper, set `models.argv` too.

#### Roles in fx

[fx](https://fx.sh/docs) can be the builder, explorer or reviewer in a
[profile](#profiles-and-per-task-roles). Each is then a separate process,
unless the [coordinator runs in fx](#coordinators-in-fx) too. This section is about
those processes:

```toml
[profiles.main.roles.builder]
harness = "fx"
model   = "deepseek/deepseek-v4.1-flash-1214"   # an ID from `fx models`; empty means fx's default
```

- **`auto` holds back little.** fx runs ordinary commands directly, and lets a
  model check the others. In our test with fx 0.0.21, without a terminal, a repo's
  tests and linter ran, and so did file edits, commits, pushes (a forced one too),
  and writing and deleting files outside the repo. fx only held back commands that
  a file in the repo had told it to run. The agent is then told why, and the run
  goes on. [mh's push block](#what-mh-blocks) also holds in fx. For a broken
  tool, container or machine, the role prompt tells it to stop and report rather
  than repair it or search outside the task folder and the repos' main checkouts.
- **Read-only isn't enforced.** fx has no flag that denies file edits for one run,
  so for reviewers and explorers it rests on their prompt, and on mh's check of the
  worktrees after the run, which only warns. An fx setting denies the
  file-editing tools, but for all your fx sessions, except with `--full-access`.
  It also stops an fx builder with `permissions = "auto"`, and shell commands can
  still write. In `~/.fx/settings.json`:

  ```json
  {"permission": {"edit": {"*": "deny"}}}
  ```

- **`effort`** has to be one that the model supports, or fx fails with
  `UnavailableReasoningEffort`. `fx models --json` lists them. Many models have
  none, so leave it out for those.
- **Why a run failed:** the adapter's [`output.error`](#headless-harnesses) reads
  fx's `error`, then `recovery.message` and `recovery.cause`, which say why a
  request failed after the agent had already said something. The two `recovery`
  fields come from fx's docs. We haven't seen them in a real run.
- **Reports can lose inline formatting.** mh saves fx's `final_output`, which
  leaves out what the agent said along the way. fx 0.0.21 removes backticks and
  asterisks from it, unless it has a code block: `2*3*4` becomes `234`. The
  original is `output` in the run's `.json` file, in the task's `.mh/runs/`.
- **Updates:** any fx release may change its flags or its output, and fx updates
  itself. To turn that off, run `fx config set auto_upgrade false`, or set
  `FX_AUTO_UPGRADE=0` in the environment.

#### pi

pi can run builders, explorers and reviewers, also on a local model, and the
[coordinator](#coordinators-in-pi). For the other roles, mh runs it as
`pi -p --no-approve`, with the prompt on stdin and the role's model and effort as
`--model` and `--thinking`. An empty one is left out, so pi uses its own default.

- **Version:** pi 1.1.0 or later, tested with 1.12.0. The `+name` and `-name` form of
  `--tools`, which mh uses for reviewers and explorers, came with 1.1.0. Nothing older
  than 1.12.0 was tried.
- **In `mh init`,** pi is a choice for every role. It's the coordinator's default only if
  neither `claude-code` nor `agy` can be used. If pi runs the coordinator, builders and
  explorers follow it by default, and so does the reviewer if no other harness offers
  `auto`. Any other harness that doesn't offer `auto`, your own included, isn't the
  reviewer's default either.
- **Tools:** reviewers and explorers lose pi's `edit` and `write`, and get `grep`,
  `find` and `ls`. They keep the shell, your MCP servers and the tools of your pi
  extensions, including any that edit files. Builders have everything that you have
  in pi. `permissions` is always [`full`](#how-roles-run).
- **Your pi setup applies:** your settings, extensions, MCP servers and `AGENTS.md`
  files load. With `--no-approve`, pi ignores the settings and extensions of the
  folder that it runs in, instead of trusting them. `launch_args` is only for
  [coordinators](#coordinators-in-pi) and doesn't reach these processes.
- **Sessions:** mh picks the session ID (`session = "given"`). pi keeps the session
  in its own store, under the task folder's path.
- **Model:** use `<provider>/<model>`, as in `pi --list-models`. pi sends a model name
  that it doesn't know to the provider anyway, so a typo only fails if the provider
  refuses it.
- **Effort:** `off`, `minimal`, `low`, `medium`, `high`, `xhigh` or `max`. pi adjusts it
  to what the model supports, and can [lose it](#coordinators-in-pi) for a model on a
  local server. For any other word it only prints a warning, which ends up in the run's
  log, and runs at its default level.
- **`empty response`** as the reason of a failed run can mean that the model's context
  was full, or that the response was cut off. pi then exits 0 and doesn't say why.
- **Token usage** isn't recorded, since pi's text output has none.
- **If your config already has a `harnesses.pi`,** its keys are now merged with the
  built-in ones. Remove it, or set `session = ""` in its `headless` table to keep
  your own `argv` and output settings.

This runs pi on a model behind a local server, which mh starts when a role needs it
(see [Services](#services)):

```toml
[services.llama]
check         = "curl -sSf http://127.0.0.1:8080/health"
start         = "llama-server --model ~/models/<file>.gguf --port 8080 --parallel 1"
ready_timeout = "5m"
max_parallel  = 1                    # a second run waits for the first to end

[models]
local = { id = "<provider>/<model>", needs = ["llama"] }    # the provider's name in pi

[profiles.local.roles.builder]
harness = "pi"
model   = "local"
effort  = "high"

[profiles.local.roles.reviewer]
harness = "pi"
model   = "local"
effort  = "high"

[roles.builder]                      # a profile can't set timeouts
timeout = "6h"                       # a slow model may need more than the default 2h

[roles.reviewer]
timeout = "2h"                       # instead of 30m
```

`mh task new <name> --profile local` then uses it for one task. pi has to know the
server as a provider, for example from its `models.json`.

In this example, the server loads its model when it starts, so `ready_timeout` has to
cover that. A server that loads a model at its first request passes `check` before any
model is loaded, so `ready_timeout` only covers the server's own start. The load is
then part of pi's first request, under pi's own timeout: `httpIdleTimeoutMs` in pi's
settings, 5 minutes by default.

#### agy's login and SSH

When `SSH_CONNECTION`, `SSH_CLIENT` or `SSH_TTY` is set, agy skips the system
keyring and looks for its login in a file,
`~/.gemini/antigravity-cli/antigravity-oauth-token`. If your login is only in the
keyring, agy then asks you to log in, and a process fails after about a minute,
since nobody can answer. The variables are often stale: tmux copies
`SSH_CONNECTION` into a session when you attach to it over SSH, and panes opened
later keep it.

So mh removes the three variables from agy's environment, for processes
(`mh agent run`) and for coordinators, whatever the runner. Only agy and what it
starts lose them: your shells and other harnesses keep them. agy keeps
`SSH_AUTH_SOCK`, so git over SSH still works.

If your login is in the file:

- Without a reachable keyring, agy falls back to the file by itself.
- `AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1` in the environment makes agy skip the
  keyring. mh passes it on.
- `unset_env = []` under `[harnesses.agy]` keeps the SSH variables.

This is how agy 1.6.4 chose where to look. Two things are untested: loading a real
login from the file, and what agy does when the keyring works but has no login
while the file has one. If agy asks you to log in then, try one of the last two.

### Where things live

| What | Where |
|---|---|
| Config | `~/.config/mh/` (`config.toml`, `config.d/`, `hooks/`, `roles/`), or next to `$MH_CONFIG` |
| Generated Claude Code plugin | `~/.local/share/mh/claude-code/plugin/` |
| Generated subagent definitions for Claude Code | `<task>/.claude/agents/`, for tasks with a Claude Code coordinator |
| Generated [gate rules](#gate-rules) for Claude Code | `<task>/.claude/settings.json`, for tasks with a Claude Code coordinator |
| Generated agy files, subagent definitions and gate rules included | `<task>/.agents/`, for tasks with an agy coordinator |
| Generated extension for pi coordinators | `~/.local/share/mh/pi/mh.ts` |
| Generated fx files, subagent definitions included | `<task>/.fx/agents/` and `<task>/.agents/skills/`, for tasks with an fx coordinator, and `<task>/.fx/hooks.json` if fx has [hooks](#hooks-in-fx) |
| State of [services](#services) | `~/.local/state/mh/services/<name>/`: the process that mh started, locks, and the `log` of a service without a tmux window |
| Tasks | `{tasks_dir}/<name>/`, archived under `{tasks_dir}/.archived-tasks/` |
| mh's state for a task | `<task>/.mh/`: `task.toml`, `lock`, `events.jsonl`, `runner.toml`, `runs/`, `sessions/`, `cache/`, `history/`, `hooks.log`, init logs, `landings.toml`, `archive.toml`, `winddown.toml`, `frozen.toml` |

`$XDG_CONFIG_HOME` moves mh's config, `$XDG_DATA_HOME` the plugin and the extension,
and `$XDG_STATE_HOME` the state of services, on macOS as well.

## License

Apache-2.0. See [LICENSE](LICENSE).
