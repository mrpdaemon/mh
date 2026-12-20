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
```

## License

Apache-2.0. See [LICENSE](LICENSE).
