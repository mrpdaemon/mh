If nothing is wrong, keep the structure: zero counts, "None." under Findings, and "None." under Design-level questions.
{{- if not .Reviewer.IsProcess}}

**Hand in the findings** with the command that your latest `mh agent begin` printed. The review counts only once that has succeeded.
- **Run it exactly as printed,** as a command of its own, with your complete findings in place of `<findings>`. Don't write them to a file first. No line of them may start with `MHEND`.
- **If it refuses or can't save the findings,** do what its message says and run it again.
- **If it says that your review no longer counts,** reply with that message and stop. Don't run `mh agent begin` again, not even if you're asked to finish: mh would take your findings for a review of commits you haven't seen.
- **If the harness refuses the command or its prompt expires,** reply with that message. Don't try another way, but keep your findings: the coordinator may ask you to run the command again.

**Your reply** is what the command printed, and nothing else: the path of the findings file, any warnings, and the summary.
{{- end}}
