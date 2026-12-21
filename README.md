# mh

`mh` runs software work as **tasks**: one folder per task, one git worktree per
repo it touches, and plain files (`task.md`, `design.md`, `progress.md`,
`notes/`) as the agents' memory. A coordinator agent turns a source into a
design, gets your approval, then drives builder subagents and an independent
reviewer until the work is delivered.

**Status:** early development (milestone M0). Nothing here is usable yet. The
design is in [`docs/design/m0.md`](docs/design/m0.md).

## Building

Requires GNU make, git, and Go 1.27 or later.

```sh
make build        # produces bin/mh
make install      # copies bin/mh to ~/.local/bin (override with PREFIX=...)
make check        # lint, unit tests and end-to-end tests
```

If `go` isn't on your `PATH`, the Makefile runs Go inside a
[Toolbx](https://containertoolbx.org/) container, named by `GO_TOOLBOX`
(default `go-dev`).

## Usage

```sh
mh version
mh config show [--json]     # effective config, with where each value came from
```

Every command accepts `--set key=value` (repeatable) to override a config key
for that run.

### Repos

```sh
mh repo add <path|url> [--name N] [--kind git|github] [--delivery merge|pr]
                       [--label L] [--default-branch B]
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
- `repo rm` removes the block again and never touches the checkout.
- `repo sync` updates each repo's default branch: `git pull --ff-only` when it's
  checked out, `git fetch origin <b>:<b>` otherwise. It reports every failure
  and exits 1 if there were any.
- `repo init`, run inside a task worktree, re-runs the repo's init steps:
  the `init` commands (each with `sh -c`), or else an executable
  `{hooks_dir}/init-<name>` hook. They run from the worktree's top level with
  `MH_REPO`, `MH_MAIN_CHECKOUT`, `MH_WORKTREE`, `MH_TASK` and `MH_TASK_DIR` set,
  and their output is appended to `<task>/.mh/init-<worktree>.log`.

### Prompts

```sh
mh role coordinator|reviewer|builder|explorer [--task <name|ID>] [--step N]
```

Prints the prompt for a role: its sections, the playbook (coordinator only),
notes for the role's harness, and a facts block built from your config and the
task. The task is `--task` (a name or issue ID) if given, else `$MH_TASK`,
else the task folder containing the current directory. A `--task` that matches
no task, several tasks, or a folder mh doesn't manage is an error. The same
problems with `$MH_TASK` or the current directory print a warning, and the
prompt prints without a task; an unmatched `$MH_TASK` doesn't fall back to the
current directory. `--step` is for builder and explorer briefs.

## Configuration

`mh` reads its config in layers, each overriding the one before:

1. built-in defaults, including the built-in harnesses (`agy`, and `fake` for tests);
2. `~/.config/mh/config.toml` (or `$XDG_CONFIG_HOME/mh/config.toml`), or the
   file named by `$MH_CONFIG`;
3. `config.d/*.toml` next to that file, in file-name order. `repos.toml` there
   holds the registered repos;
4. `MH_SET="key=value;key=value"`, then `--set key=value` flags.

Tables merge key by key; strings, numbers and arrays replace. Unknown keys
print a warning. For `MH_SET` and `--set`, string keys take the text as is and
other keys take a TOML value, e.g. `--set 'repos.mh.init=["make"]'`.

```toml
[paths]
code_dir  = "~/Code"                 # default
tasks_dir = "{code_dir}/tasks"       # default
hooks_dir = "~/.config/mh/hooks"     # default: hooks/ next to config.toml

[identity]
display_name  = "<you>"
github_owner  = "<owner>"
review_marker = "[agent driven review on behalf of <you> - human review to follow]"

[models]                             # aliases; roles take an alias or a model ID
strongest = "opus"                   # default
reviewer  = ""                       # default: the reviewer harness's own model

[branch]
standalone_template = "{task}"       # default; may use {task} and {name}

[repos.mh]
path           = "{code_dir}/mh"     # default
label          = "mh"                # default: the repo name
kind           = "git"               # git | github
delivery       = "merge"             # merge | pr; default pr for github, else merge
default_branch = ""                  # empty: detect from origin/HEAD, else main
init           = []                  # shell commands run in each new worktree
slow_init      = false
scoping        = true
branch_template = ""                 # overrides branch.standalone_template

[roles.coordinator]                  # defaults shown
harness = "claude-code"
model   = "strongest"
effort  = "high"

[roles.builder]                      # must be a Claude model: opus, sonnet,
model = "strongest"                  # haiku, fable or claude-<family>-…
[roles.explorer]
model = "strongest"

[roles.reviewer]
harness = "agy"
model   = "reviewer"
effort  = "high"
timeout = "30m"

[tracker]
kind         = "none"                # none | linear
default_team = ""
id_pattern   = "[A-Z][A-Z0-9]+-[0-9]+"
url_template = ""                    # e.g. "https://linear.app/<ws>/issue/{id}"

[runner]
kind    = "tmux"                     # tmux | foreground
session = "mh"

[harnesses.claude-code]
launch_args = []                     # extra claude arguments
```

## License

Apache-2.0. See [LICENSE](LICENSE).
