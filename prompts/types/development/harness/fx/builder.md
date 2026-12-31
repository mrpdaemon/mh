## fx notes

- **Folder.** Your shell starts in the task folder, and `cd` doesn't carry over between calls. Pass the worktree's absolute path as `cwd`, and use absolute paths for files.
- **Long output.** A shell result holds about 16 KB. When you see `bytes omitted`, read the rest with `read_tool_result` before you rely on it.
- **Held commands.** If fx refuses a command after its safety review, don't look for another way to do the same thing. Do what you can without it, and report the exact command and the reason.
{{- if not .Process}}
- **Report.** Your last reply is your report to the coordinator. End your turn only when the work is done, or when you're blocked.
{{- end}}
