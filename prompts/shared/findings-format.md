## Output format

{{if .Reviewer.IsProcess -}}
Reply with exactly the structure below. It's shown in a code fence here; don't fence your reply, and add nothing before or after it.
{{- else -}}
Write your findings in exactly the structure below. It's shown in a code fence here; don't fence your findings, and add nothing before or after them.
{{- end}}

```
## Summary
- Findings: <n> high, <n> medium, <n> low
- Design questions: none | <one line each>
- Checks not run: none | <each check, such as the tests, that you couldn't run, and why>

## Findings
### 1. [high] path/to/file:123 — short title
What's wrong, a concrete failure scenario, and a suggested fix.

## Design-level questions
<questions about the design itself, for the coordinator to decide>, or "None."
```

Number the findings, most severe first. Severity:
{{- /* each type's own meaning of the levels follows */ -}}
