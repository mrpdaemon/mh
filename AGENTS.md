# Agent instructions for mh

`mh` is a Go CLI plus agent prompts for running software work as tasks. The
design for the current milestone is `docs/design/m3.md`. It builds on
`docs/design/m2.5.md`, `docs/design/m2.md`, `docs/design/m1.md`,
`docs/design/harnesses.md` for the agent harnesses, and `docs/design/m0.md`,
which the section numbers in this file refer to. Task types and review tasks are
designed in `docs/design/task-types.md`. Read the sections your change touches
before starting.

## Building and testing: use `make`, never `go`

All building, testing, linting and dependency changes go through the Makefile.
Never call `go`, `gofmt` or `golangci-lint` directly: on some machines Go is only
available inside a toolbox container, and the Makefile is what reaches it
(design §4.1).

| Command | Use |
|---|---|
| `make build` | build `bin/mh` |
| `make test` | all unit tests |
| `make test PKG=./internal/gitx RUN=TestContainedIn` | focused tests while iterating |
| `make test TESTFLAGS=-v` | extra `go test` flags |
| `make test-race` | tests with the race detector |
| `make e2e` | end-to-end tests (build the binary, drive the CLI) |
| `make lint` | golangci-lint, a gofmt check and the hygiene check |
| `make fmt` | gofmt the module |
| `make golden` | regenerate prompt golden files |
| `make tidy` | `go mod tidy`, after adding or removing imports |
| `make check` | lint, test and e2e at the same time, all to their end, with failures printed last: run once at the end of a round |

`GO*`, `CGO_*` and `MH_*` variables reach the tests whether they're set in the
environment or on the make command line, e.g. `MH_DEBUG=1 make test` or
`make test MH_TEST_TMUX=0`.

To count the git processes that tests start, per package, name an empty folder by its
absolute path in `MH_TEST_GIT_TRACE`. It works for `make e2e` and with `PKG` too:

```sh
dir=$(mktemp -d)
make test TESTFLAGS=-count=1 MH_TEST_GIT_TRACE="$dir"
for d in "$dir"/*/; do echo "$(ls "$d" | wc -l) $(basename "$d" .test)"; done | sort -rn
```

Each process writes a file, also one that git itself starts. Unlike the time, the count
doesn't vary from run to run. It misses the git that `internal/history` runs, which drops
`GIT_*`, and everything that isn't git. Tracing slows the tests, so time them in another
run.

Don't run `make install`: it writes outside the repo.

## Dependencies

Only `github.com/spf13/cobra`, `github.com/BurntSushi/toml` and
`go.yaml.in/yaml/v3`, plus the standard library. Adding anything else needs the
maintainer's approval.

## Test conventions

- **Hermetic.** Every test that touches the environment, git, config or the
  binary calls `testutil.Env(t)` first. It points `HOME`, the XDG dirs,
  `MH_CONFIG` and git's global config at temp dirs, fixes the git identity, and
  unsets inherited `MH_*` (except `MH_TEST_*` and `MH_E2E`), `GIT_*`, `TMUX*`,
  `CLAUDE*`, `PI_*`, `FX_*`, `GH_*`, `GITHUB_TOKEN`, `COLUMNS`,
  `DBUS_SESSION_BUS_ADDRESS` and `XDG_RUNTIME_DIR` variables; the last two keep
  tests off the user's session bus. Since it uses `t.Setenv`, those tests can't
  call `t.Parallel`.
- **The default profile:** mh doesn't run a task without one, so `testutil.Env` gives
  every test one, named `test`, in `config.d/00-test-profile.toml`. Change its roles
  and aliases with `testutil.SetProfile`, not with keys in the test's `config.toml`,
  and remove it with `testutil.NoProfile` for a test that has its own or needs none.
- **Never touch the user's machine:** no writes outside `t.TempDir()`, no reads
  of the real `~/.config/mh` or `~/.claude`, and no network access.
- **tmux** tests use a private server (`-L mh-test-<random>`), kill it on
  cleanup, and skip when tmux is missing or `MH_TEST_TMUX=0`. Never talk to the
  default tmux server.
- **The parent process:** no test depends on what started the test binary. In
  `internal/cli`, mh finds no harness above it unless a test sets one with
  `setHarness` or `startHarness`. Other packages stub the lookup with
  `procx.StubHarness`, or start a process tree of their own, as `internal/hook`
  does.
- **Git fixtures** come from `testutil` (bare origin plus clones). Tests drive the
  real git CLI, always with the command's directory inside a temp dir, never the
  mh checkout itself. A fixture that many tests of a package build goes through a
  `testutil.Template`; see "What tests cost".
- **Agents** are exercised with the fake headless adapter (`mh internal
  fake-agent`), never a real, paid harness. `scripts/pi-check` runs the installed
  pi with a fake model, to check mh's extension for pi by hand. No test calls it.
- **GitHub** is a `fakegh.Hub`. `testutil.FakeGH(t)` puts its `gh` on `PATH`, over PRs
  that the test opens for bare repos from `testutil.OriginFor`. Without it, running
  `gh` fails. The fake answers only the queries of `internal/github`, and checks each
  against the part of GitHub's schema in `internal/fakegh/schema.go`: change them together.
  - **A PR from a fork** is pushed from a clone of `testutil.Fork` and opened with
    `Hub.OpenFork`. As on GitHub, the base repo has its commits only at
    `refs/pull/<n>/head`.
  - **Clone the main checkout before the PR is pushed.** A clone of a local repo copies all
    of its objects, so one made later has the PR's commits already, and a test that mh
    fetches them passes for nothing.
- **Code in somebody else's tree:** `testutil.NewTreeCode` makes a repo whose git config runs
  hooks and an fsmonitor from the tree, and whose commits have an init script. Its `Ran`
  says what has run. Test with it whatever runs git in the worktree of a review task, or
  makes, moves or removes one, next to a control that shows that the scripts do run without
  mh's care.
- **Task types:** `tasktypetest.Register(t)` adds the type `survey` until the test ends. It
  differs from `development` in everything that a description has, so a test of what
  depends on the type covers both. In `internal/cli`, an mh that the test starts from its own
  binary has it too; the one that `e2e/` builds never does. A test in `internal/tasktype`
  fails if other code names a type or its phases, or uses `tasktype.Development` outside the
  few places where that's the default: ask the task's type instead.
- **Prompt output** is covered by golden files. Regenerate with `make golden`
  and review the diff.
- **e2e** tests live in `e2e/`, build the binary once, and only run under
  `make e2e`. In a full run, each test has a process of its own, up to eight at
  a time. `make e2e TESTFLAGS=-parallel=1` runs them one after the other in a
  single process, which tells a real failure from one caused by load. So does
  `RUN`, and flags that need one process, such as `-failfast` or `-cover`.
- Iterate with focused tests and run `make check` once at the end.

## What tests cost

Most of the slow packages' time goes to starting processes, and nearly all of those are
git. Starting one took about 9 ms on GitHub's hosted Mac and 0.6 ms on its Ubuntu runner,
so a test that's fast on Linux can be slow in CI.

- Before and after a change that adds many tests or git calls, count the processes with
  `MH_TEST_GIT_TRACE`, as described above. Don't go by the time in CI, which varies a lot
  between two runs of the same code.
- If many tests of a package need the same repos, build them once with a
  `testutil.Template` and give each test a copy, which starts no processes. That took
  `internal/deliver` from 33,979 git processes to 20,950, and from 62 to 37 s on
  Linux. `newSyncFixture` there is an example.
- A `Template` rewrites the absolute paths in text files, and fails the test for most
  that it can't. It doesn't see a path in a compressed file, such as a file with its own
  path that the fixture commits, or a relative path from one temp folder to another: a
  fixture can't have those. Return the fixture's own paths through `Copy.Path`, and clone
  its maps and slices.

## Prompt authoring rules (design §11.4)

Prompt files live in `prompts/` and are embedded in the binary. What belongs to one
type of task is in `prompts/types/<type>/`: its roles, playbooks, facts and harness
notes. mh looks there first, and then in the common folders, which have the roles
that are the same in every type.

- **Written fresh.** Don't copy text from other prompt
  collections, and keep anything specific to one workplace or person out.
- **Base and playbook sections describe outcomes and constraints.** They never
  name a harness tool (Agent, SendMessage, Bash, …). Tool-specific guidance lives
  only in `prompts/harness/` and `prompts/types/<type>/harness/`.
- **Procedural steps `mh` can do are `mh` commands.** The prompt names the
  command, not how to do it by hand.
- **Keep each section short.** The whole coordinator prompt should stay under
  about 600 lines rendered.
- **Coordinator and playbook sections belong to phases.** The type's description in
  `internal/tasktype` (`Prompts`) maps each one to the core or to its phases, and says
  which sections are protected. Refer to another section by its name, never by a
  number, and only if it's in the core or in the same phases; otherwise name the phase
  that has it.
- **Section names are a stable interface.** A section's name is its file name
  without the number and the extension, and users' customizations refer to it
  (design M2 §7.2). Renaming a prompt file breaks them; changing its number
  doesn't. When you add a section, add it to the README's table.
- Every file is a `text/template`. Facts come from the template data contract in
  design §11.3; shared sections are pulled in with
  `{{template "shared/<file>.md" .}}`.

## Keep the README in sync

Any change to user-visible commands, flags, config keys or behavior updates
`README.md` in the same change.

## Public repo hygiene

This repository is public. Don't commit personal or machine-specific details:
home paths, private hostnames or mounts, employer references, or usernames
other than the GitHub owner. Issue IDs of a private tracker count too. Use
placeholders such as `<you>` and `ABC-12`. `make lint` catches the maintainer's
issue IDs and home paths of anyone but a placeholder user, but not the rest.

## Code style

- Commands in `internal/cli` stay thin and call into the other packages.
- Exit codes: 0 success, 1 failure, 2 usage errors. Argument validators and
  unknown subcommands map to 2 automatically, as long as every command is added
  inside `newRoot` before `enforceUsageErrors` runs and group commands have no
  `RunE`. The exceptions are `mh cleanup` and `mh review`, which need their `Args`
  for a mistyped subcommand to be an error. Don't use `MarkFlagRequired` or
  cobra flag groups, whose errors would exit 1. Check flags in `RunE` and return
  `cli.Usagef(…)`.
- Errors go to stderr. Agent-facing commands accept `--json`.
- In the worktree of a review task, mh runs git only with a context from
  `gitx.WithoutHooks`, or from `task.GitContext` where the task can be of any type. It makes
  patches, merges trees and fetches in the main checkout. Otherwise git could run scripts of
  the pull request's author (`docs/design/task-types.md` §9.3, §19.2).
- Comments only where the code isn't self-explanatory, usually one line.
