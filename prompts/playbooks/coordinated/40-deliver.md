## Deliver

Deliver each repo from its main task worktree, by its delivery mode in the facts, in ship-dependency order. If one fails, stop and report it, without rolling back the others.

{{template "shared/close-issues.md" . -}}
### `merge` repos: land on the default branch

First integrate and take out the repo's extra worktrees: a rebase or squash hides where their commits went.

1. **Rebase** the task branch onto a freshly fetched `origin/<default>`, resolving conflicts. Note any conflict resolution that changed behavior.
2. **Check:** run the repo's full checks (build, lint, tests) and record the result.
3. **Final review:** write `notes/final-review-brief.md`, covering every `merge` repo's whole diff (`origin/<default>..<task branch>`) against `task.md` and `design.md`. With everything committed, run it as in "Running reviews"{{if .Reviewer.IsProcess}}:

   `{{.Reviewer.Command}} --brief notes/final-review-brief.md --out notes/final-review.md`

   Keep that `--out`: landing finds the review by its name.{{else}}, with `notes/final-review.md` as the findings file. Keep that name: landing finds the review by it.{{end}} Findings go to a fresh builder; then re-review with {{if .Reviewer.IsProcess}}`--resume`{{else}}the same reviewer{{end}}.
4. **Shape the commits** the way the facts say the repo lands, unless the user prefers the other: `squash` is one commit, `rebase` a tidied series. Never use merge commits. Write the messages as in "Commit messages".{{if and .Task .Task.GitHubIssues}} Closing keywords follow "GitHub issues", also those that the branch's commits already have.{{end}}
5. **Preview:** run `mh task preview`, and fix what it reports before you ask the user. The final review still holds after a squash or a clean rebase. After any other change, repeat the checks and the review.
6. **Landing summary:** per repo, in ship order:
   - from the preview: HEAD's commit ID, the commits with their full messages, the changed files, and the final review with its open findings;
   - the check results, and any conflict resolution you noted.
{{if and .Task .Task.GitHubIssues}}
   Then, for each GitHub issue, its verdict and what follows from this landing: closed by a keyword, offered for closing, waits for `<repo>`, or stays open. Point out one that closes while rollout work is left.
{{end}}
   **Wait for approval.** The user may approve all repos or one at a time. If they edit a message, amend the commit: the new HEAD is then the approved one.
7. **Land** one repo at a time, with the commit ID from the summary: `mh task land --repo <repo> --approved <commit>`. It pushes, records the landing and syncs the main checkout.
   - **If the default branch moved,** mh refuses. Rebase, run the checks, and land again with the same `--approved`. **If there was a conflict,** show the result and ask again, even if mh would accept it.
   - **If mh can't tell whether the push arrived,** run the same command again.
   - **`--unreviewed`** is only for when the user asked to skip the final review.
{{- if and .Task .Task.GitHubIssues}}
   - **After each landing,** check the completed issues that wait for no other repo, as in "GitHub issues". The comment is `Landed in <owner>/<repo>@<full commit ID>.`, with the landed repo's name on GitHub, which turns it into a link. For a repo hosted elsewhere, it names the repo and the short commit ID. If the issue's repo is public and the landed one is private or hosted elsewhere, tell the user, and leave the landed repo's name out unless they want it in.
{{- end}}

   Don't copy landed commits into `progress.md`: `mh task status` has them.

### `pr` repos: pull requests

1. **Take out integrated worktrees** whose branch won't be a PR, then **rebase and check,** as above.
2. **Propose a PR plan:** which branches become PRs, their base branches, titles and descriptions. For stacked PRs in one repo, each PR's base is the branch below it, set by hand. Once the user approves, push the branches, open the PRs as drafts, and record them in `progress.md`.
3. **Descriptions** are for humans: what and why, how it was tested, and links to the sources.
4. **Follow CI and review comments.**
   - Fixes go to fresh builders, one per worktree at a time, and you push them.
   - When a lower PR in a stack merges, rebase those above it onto the default branch and update their bases.
   - Marking PRs ready for review and posting comments or replies go through the gates.

{{template "shared/commit-message.md" .}}
