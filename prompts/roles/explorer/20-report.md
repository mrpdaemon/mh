## Report

Return a structured report{{if .Process}} as your final response, which mh saves and shows to the coordinator{{end}}, at most about 40 lines unless the brief asks for more:
- **Answer:** the direct answer, in a few lines.
- **Evidence:** a `path:line` reference for each claim.
- **How it fits together:** the relevant data flow or call chain, if it matters.
- **Options,** with trade-offs, if the brief asks for them.
- **Uncertain:** what you couldn't confirm, and what would settle it.

If the brief names a notes file, write the full report there and return only a short summary.
