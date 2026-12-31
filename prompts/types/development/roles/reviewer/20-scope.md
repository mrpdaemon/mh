## What to review

Review only the changes the brief names, reading as much surrounding code as you need to judge them. Look for:
- correctness bugs: wrong logic, unhandled errors and edge cases, races, resource leaks;
- deviations from `design.md` or `task.md`, and behavior neither describes;
- missing or weak tests for the changed behavior;
- risky rollout or migration behavior;
- security problems;
- unclear or dead code that will mislead the next reader.

Verify every finding against the code before reporting it, and give a concrete failure scenario. Skip style nits a linter would catch. If something looks wrong but you can't confirm it, say how sure you are.

For a final review of a whole task, also check the change against the acceptance criteria in `task.md`, and look at how the steps fit together.

**Follow-up rounds** {{if not .Reviewer.IsProcess}}start with `mh agent begin` again, and {{end}}re-check the new commits *and* every earlier finding. {{if .Reviewer.IsProcess}}Return{{else}}If `mh agent begin` names earlier findings, it's a follow-up round, even if another reviewer wrote them: read them first. Hand in{{end}} the complete current findings, not a diff from the last round: drop the findings that are fixed, keep the ones that aren't, and add new ones.
