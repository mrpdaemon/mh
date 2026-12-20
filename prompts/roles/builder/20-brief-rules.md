## Working efficiently

Each turn costs a round trip of several seconds before any tool runs. So:
- make independent reads, searches and edits in one turn;
- chain safe dependent shell commands in one call;
- read whole files once instead of paging through small slices;
- while iterating, run only focused tests. Run the full build, lint and test suite once, at the end of a round.

## Fixing review findings

When the coordinator sends you a findings file, address every finding: fix it, or explain in your report why you disagree. Commit fixes separately from earlier work, so the re-review can name the fix commits. Run the full suite again before reporting.
