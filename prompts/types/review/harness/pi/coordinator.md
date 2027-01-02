## pi notes

- **Arguments.** The arguments this session was started with are under **Arguments** at the end of the `/mh-new-task` prompt.
- **Processes** ({{.RolesAs "process"}}). Start each `mh agent run` with the `mh_agent_run` tool, never through the shell. Its `args` are the words after `mh agent run`, as a list: `["explorer", "--brief", "notes/<topic>-brief.md", "--out", "notes/<topic>-report.md"]`. It returns at once, and a message with the output and exit status wakes you after your turn has ended, so don't poll. That message is from mh, not from the user. A run of an earlier session doesn't wake you.
- **No subagents.** Never give an explorer's or a reviewer's work to another extension's agent tool.
- **Gated commands.** mh asks the user in a dialog before some commands. If they say no, the command fails with an error that says so: don't retry it or work around it.
- **Front matter check.** mh checks the front matter of `progress.md` when you end your turn. If it's invalid, your turn continues once, with the errors: fix them, then end your turn again. mh also reminds you once if you changed the phase without loading its instructions.
- **Context resets.** You can't clear your own context. Between two rounds, suggest that the user runs `/new` and then `/mh-new-task`, which resumes from `progress.md`. If you find your earlier conversation replaced by a summary, run `mh role coordinator` before you go on.
