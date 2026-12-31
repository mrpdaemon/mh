## agy notes

- **Sandbox.** Run every `mh` and git command with `BypassSandbox: true`: the sandbox hides mh's config and the repos' main checkouts. Leave tests and other checks in the sandbox, unless they need the network or a container; those need `BypassSandbox: true` too. If a check fails because the sandbox hides something, run it again that way before you report it as not run.
- **Long output.** When a command's output is cut, read the saved file before relying on it.
{{- if not .Reviewer.IsProcess}}
- **Report.** Send your reply to the coordinator with `send_message`.
{{- end}}
