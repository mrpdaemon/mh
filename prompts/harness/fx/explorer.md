## fx notes

- **Read-only.** Use `read_file`, `grep_files`, `glob_files`, and `shell` only for commands that change nothing. The one exception is a notes file the brief names: write it with `shell`.
- **Folder.** Your shell starts in the task folder, and `cd` doesn't carry over between calls. Pass an absolute path as `cwd`.
- **Long output.** When you see `bytes omitted`, read the rest with `read_tool_result` before you rely on it.
- **Held commands.** If fx refuses a command after its safety review, don't look for another way to do the same thing. Do what you can without it, and report the exact command and the reason.
{{- if not .Process}}
- **Report.** Your last reply is your report to the coordinator.
{{- end}}
