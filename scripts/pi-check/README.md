# Checking the pi extension by hand

`internal/harness/pi/mh.ts` has no automatic test. This starts a coordinator in the
installed pi, with a fake model, so that you can try the extension after a change to
it or an update of pi. It needs pi, Node, tmux and git, and no login or API key.

```sh
scripts/pi-check/start.sh
```

It builds mh and puts everything in a new folder, `/tmp/mh-pi-check-…`: a home
folder, mh's config, pi's settings, a repo `app` and a task `demo`. pi runs in a
tmux server of its own. The script prints the commands to watch it, to run `mh` in
the same environment, and to stop and delete everything. `PI_CHECK_ARGS` adds
`launch_args`, for example `PI_CHECK_ARGS='"--tools", "+codemode"'`.

**The model** answers each request with the next line of a file in `replies/`, or
with `OK.` if there's none:

| File | Answers |
|---|---|
| `replies/coordinator.jsonl` | the coordinator |
| `replies/builder.jsonl` | builders, which run in pi too |
| `replies/compaction.jsonl` | the requests for a summary |

A line is a JSON object. Every field is optional:

| Field | Meaning |
|---|---|
| `text` | the reply, or the error's message |
| `tools` | tool calls, such as `[{"name": "bash", "args": {"command": "mh task land"}}]` |
| `delay` | milliseconds to wait first, for example to press Esc meanwhile |
| `status` | an HTTP status to fail with; pi retries after a 500, not after a 400 |
| `tokens` | the size of the context to report; pi compacts it above about 83,000 |

The explorer and the reviewer are mh's fake agent, which reads `fake-agent.json`:
`{"delay": "5s"}` makes their runs take that long.

**What you can look at afterwards:**

- `requests/`: each request, with everything that the model was told;
- `payloads/`: what the extension sent to `mh hook`, in order;
- `mh.log`: every call of `mh`, with its time;
- `server.log`: the model's side, with the requests that pi gave up.

The payloads in `internal/hook/testdata/pi/` and
`internal/harness/pi/testdata/session-recorded.jsonl` were recorded this way. Before
you commit new ones:

- **Paths:** remove the check folder, so that they start with `/home/user/`. The name
  of pi's session folder has it with dashes: `--tmp-mh-pi-check-…-home-user-tasks-demo--`
  becomes `--home-user-tasks-demo--`.
- **IDs and times:** replace the session's ID by `piMain` in `internal/hook/pi_test.go`,
  or by `piNext` for the session after `/new`, `/resume` or `/fork`. In the payloads, the
  time in the session's file name must be the one in `piTranscript`, or the tests fail.
- **pi's system prompt:** it names pi's own folder, which is often in your home folder.
  In a session file it's in the message with the role `system`, and again in the
  compaction's `systemMessage`. In both, replace each text in `sections` by
  `(left out)`, and remove `toolsAdded`, the declarations of the tools.

Then search them for what's left. This must print nothing:

```sh
grep -rlF -e "$HOME" -e mh-pi-check internal/hook/testdata/pi internal/harness/pi/testdata
```
