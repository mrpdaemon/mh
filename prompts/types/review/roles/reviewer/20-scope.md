## What to review

Review the diff that the brief names, and read as much of the code around it as you need to judge it. Look for:
- wrong logic, unhandled errors and edge cases, races and leaks;
- security problems, and data that could be lost or exposed;
- a change that doesn't do what its description says, or does more than it says;
- callers, stored data and older versions that the change breaks;
- changed behavior that no test would catch;
- a breach of the repo's own rules, as they are at `rules_sha`;
- code that will mislead the next reader.

Judge the change, not its author or the code that was there before. Check each finding against the code, and say how it goes wrong: with which input, in which order, for whom. If you suspect something but can't confirm it, say how sure you are. Leave out what a linter would say, and what `threads.json` shows as settled. If a point is still open there, say so and name the thread.

**In a later round,** look at what's new and at whether the earlier points are settled, and hand in the complete findings as they are now.

Give each place as a path from the task folder, such as `<repo>-pr-<n>/path/to/file:123`, so that it's clear which PR it's in.
