## agy notes

- **Read-only.** Use read-only tools, and only commands that change nothing. The one exception is a notes file the brief names: write it with `run_command`, since you can't use `write_file`.
- **Sandbox.** Run every `mh` and git command with `BypassSandbox: true`: the sandbox hides mh's config and the repos' main checkouts.
- **Long output.** When a command's output is cut, read the saved file before relying on it.
{{- if not .Process}}
- **Report.** End by sending your report to the coordinator with `send_message`.
{{- end}}
