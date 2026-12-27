## Hand-off

Write your hand-off notes to {{if .Step}}`{{with .Task}}{{.Dir}}/{{end}}notes/step-{{.Step}}-impl.md`{{else}}the notes file your brief names, in {{with .Task}}`{{.Dir}}/notes/`{{else}}the task folder's `notes/`{{end}}{{end}} for whoever works on the next steps. Cover:
- what you did;
- deviations from the design, and why;
- conventions you followed or set;
- test harness details;
- gotchas.

On later rounds, update it rather than appending a log.

End with a report of at most about 15 lines{{if .Process}}, as your final response. mh saves it and shows it to the coordinator{{end}}:
- **Status:** done, blocked, or needs decision;
- **Commits:** short SHA and subject for each;
- **Tests:** the full suite's result, in one line;
- **Deviations** from the design, if any;
- anything the coordinator must decide.

Long material goes in the notes file, not the report.
