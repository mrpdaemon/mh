## Output format

Reply with exactly the structure below. It's shown in a code fence here; don't fence your reply, and add nothing before or after it.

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
- **high:** breaks correctness, data or security, or contradicts the design;
- **medium:** a real bug in a narrower case, or a meaningful test gap;
- **low:** minor.

If nothing is wrong, keep the structure: zero counts, "None." under Findings, and "None." under Design-level questions.
