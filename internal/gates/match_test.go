package gates

import (
	"slices"
	"strings"
	"testing"
)

func TestMatch(t *testing.T) {
	all := slices.Concat(Always, Issues, PRs, Pushes)
	for _, tt := range []struct{ line, want string }{
		{"mh task land", "mh task land"},
		{"mh task land --repo app --approved 1234567", "mh task land"},
		{"mh task archive t1", "mh task archive"},
		{"  mh\ttask  delete t1", "mh task delete"},
		{"mh cleanup delete app:old", "mh cleanup delete"},
		{"git push", "git push"},
		{"git push origin main 2>&1 | tail -3", "git push"},
		{"git push>log", "git push"},
		{"git -C app push", "git -C * push"},
		{`git -C "my app" push -u origin x`, "git -C * push"},
		{"git -C $(pwd)/app push", "git -C * push"},
		{`git -C "" push`, "git -C * push"},
		{"gh issue close 12 -R owner/repo --comment 'Landed in owner/repo@1234567.'", "gh issue close"},
		{"gh issue comment 12 --body-file notes/comment.md", "gh issue comment"},
		{"gh issue create -R owner/repo --title 'Fix it' --body-file notes/issue-draft.md", "gh issue create"},
		{"gh issue new -R owner/repo --title 'Fix it' --body-file notes/issue-draft.md", "gh issue new"},
		{"gh issue edit 12 --add-assignee @me", "gh issue edit"},
		{"gh issue reopen 12", "gh issue reopen"},
		{"gh issue delete 12 --yes", "gh issue delete"},
		{"gh issue transfer 12 owner/other", "gh issue transfer"},
		{"gh issue artifact delete 12 2 --yes", "gh issue artifact delete"},
		{"gh pr merge 12 --squash --match-head-commit 1234567", "gh pr merge"},
		{"gh pr ready 12 -R owner/repo", "gh pr ready"},
		{"gh pr ready 12 --undo", "gh pr ready"},
		{"gh pr review 12 --approve", "gh pr review"},
		{"gh pr comment 12 --body-file notes/comment.md", "gh pr comment"},
		{"gh pr close 12", "gh pr close"},
		{"gh pr reopen 12", "gh pr reopen"},
		{"gh stack merge", "gh stack merge"},

		{"", ""},
		{"mh task preview", ""},
		{"mh task", ""},
		{"mh task landing", ""},
		{"mh cleanup", ""},
		{"git -C app log", ""},
		{"git -C app stash push", ""},
		{"git -C push", ""},
		{"git stash push", ""},
		{"echo mh task land", ""},
		{"grep -r 'git push' .", ""},
		{"mhtask land", ""},
		{"gh issue view 12 -R owner/repo --comments", ""},
		{"gh issue list --search 'gh issue close'", ""},
		{"gh issue list --search 'gh issue create'", ""},
		{"gh issue status", ""},
		{"gh issue lock 12", ""},
		{"gh issue unlock 12", ""},
		{"gh issue pin 12", ""},
		{"gh issue unpin 12", ""},
		{"gh issue develop 12 --checkout", ""},
		{"gh issue artifact", ""},
		{"gh issue artifact create 12 notes/report.md", ""},
		{"gh issue artifact edit 12 2", ""},
		{"gh issue artifact download 12 2", ""},
		{"gh issue artifact list 12", ""},
		{"gh issue artifact view 12 2", ""},
		{"gh issue", ""},
		{"gh pr create --draft --base main --title 'Fix it' --body-file notes/pr.md", ""},
		{"gh pr edit 12 --base main", ""},
		{"gh pr revert 12", ""},
		{"gh pr view 12 --comments", ""},
		{"gh pr checks 12 --watch", ""},
		{"gh pr list --search 'gh pr merge'", ""},
		{"gh pr", ""},
		{"gh stack submit --auto --remote origin", ""},
		{"gh stack unstack", ""},
		{"gh stack sync --remote origin", ""},
		{"gh stack push", ""},
		{"gh stack view --json", ""},

		// Separators.
		{"cd app && git push", "git push"},
		{"cd app&&git push", "git push"},
		{"true; mh task land", "mh task land"},
		{"true || mh task land", "mh task land"},
		{"sleep 1 & git push", "git push"},
		{"yes | mh task delete t1", "mh task delete"},
		{"git status\ngit push\n", "git push"},
		{"git status\r\ngit push\r\n", "git push"},
		{"(cd app; git push)", "git push"},
		{"((git push))", "git push"},
		{"f() { git push; }", "git push"},
		{"git \\\n  push", "git push"},
		{"git push;", "git push"},
		{"git push && mh task land", "git push"},
		{"gh issue view 12 && gh issue close 12", "gh issue close"},

		// Before a command.
		{"GIT_TRACE=1 A='x y' git push", "git push"},
		{"if git diff --quiet; then git push; fi", "git push"},
		{"for r in a b; do git -C $r push; done", "git -C * push"},
		{"! git push", "git push"},

		// Quotes and substitutions.
		{`"git" 'push'`, "git push"},
		{`g\it push`, "git push"},
		{`git commit -m "one; git push"`, ""},
		{`git commit -m 'one && git push'`, ""},
		{`git commit -m "a \"b\"; git push"`, ""},
		{`git commit -m 'a "b' && git push`, "git push"},
		{`git commit -m "don't" && git push`, "git push"},
		{`git commit -m don\'t && git push`, "git push"},
		{`echo a\;git push`, ""},
		{`echo "$(git push)"`, "git push"},
		{"echo `git push`", "git push"},
		{`url=$(gh issue comment 12 --body "Landed.")`, "gh issue comment"},
		{"echo \"`git push`\"", "git push"},
		{`echo "\$(git push)"`, ""},
		{`echo '$(git push)'`, ""},
		{`git push "unclosed`, "git push"},
		{`echo 'unclosed; git push`, ""},
		{`echo \`, ""},
		{`echo "\`, ""},

		{`git commit -m $'fix: don\'t break it' && git push`, "git push"},
		{"git commit -m $'don\\'t\ngit push'", ""},
		{`git commit -m $'ends in \\' && git push`, "git push"},
		{`$'git' $'push'`, "git push"},
		{`echo $'unclosed\`, ""},
		{`git commit -m "costs $'5" && git push`, "git push"},
		{`git commit -m "$'a\'; git push"`, ""},
		{`echo \$'a\' && git push`, "git push"},

		// Comments.
		{"# git push", ""},
		{"ls # don't\ngit push", "git push"},
		{"echo a#b; git push", "git push"},

		// Here-documents.
		{"cat > msg <<EOF\ngit push\nEOF\n", ""},
		{"cat > msg <<'EOF'\nDon't\nEOF\ngit push", "git push"},
		{"mh agent finish --out notes/r.md --review 1a2b3c4d <<'MHEND'\n## Summary\nmh task land x --repo y\nEOF\ngit push\nMHEND\n", ""},
		{"cat <<\"EOF\" && git push\nDon't\nEOF", "git push"},
		{"cat <<\\EOF\nDon't\nEOF\ngit push", "git push"},
		{"cat <<-EOF\n\tDon't\n\tEOF\ngit push", "git push"},
		{"cat <<A; cat <<B\nDon't\nA\ngit push\nB\nmh task land", "mh task land"},
		{"git commit -m \"$(cat <<'EOF'\nSay \"don't\"; it's fine\ngit push\nEOF\n)\"", ""},
		{"git commit -m \"$(cat <<'EOF'\nSay \"don't\"\nEOF\n)\" && git push", "git push"},
		{"cat <<< \"don't\"\ngit push", "git push"},
		{"echo $((1<<2))\ngit push", "git push"},
		{"cat <<", ""},
		{"sort < in; git push", "git push"},

		// Too deep to follow, but no harm done.
		{strings.Repeat("(", 1<<20), ""},
		{strings.Repeat("$(", 1<<19), ""},
		{strings.Repeat(`"$(`, 1<<18), ""},
		{strings.Repeat("(", 1000) + "git push", "git push"},

		// Known to get past.
		{"sh -c 'git push'", ""},
		{"env git push", ""},
		{"./bin/mh task land", ""},
		{"mh --set a=b task land", ""},
		{"git --no-pager push", ""},
		{"gh -R owner/repo issue close 12", ""},
		{"gh -R owner/repo issue create --title 'Fix it'", ""},
		{"gh api -X PATCH repos/owner/repo/issues/12 -f state=closed", ""},
		{"gh -R owner/repo pr merge 12", ""},
		{"gh api -X PUT repos/owner/repo/pulls/12/merge", ""},
	} {
		if got := strings.Join(Match(tt.line, all), " "); got != tt.want {
			t.Errorf("%.200q matches %q, want %q", tt.line, got, tt.want)
		}
	}
	if got := Match("git push", Always); got != nil {
		t.Errorf("matches %q, which isn't in the list", got)
	}
}
