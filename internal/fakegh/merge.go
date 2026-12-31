package fakegh

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// SquashMerge merges an open PR into its base as one commit, which it returns. As on
// GitHub, that commit becomes the head of the open PRs from the base branch, and the open
// PRs above it in a stack are rebased, the next one onto that commit and each other one
// onto the one below. Only the next one's base changes. A PR above it whose base was only
// set by hand stays as it is, unless DeleteBranches is on: then its base changes.
func (h *Hub) SquashMerge(number int) (commit string) {
	h.tb.Helper()
	h.update(func(s *state) {
		pr := h.find(s, number)
		from := pr.Head
		commit = h.squash(s, pr, pr.Base)
		var above []*PR
		for _, other := range s.PRs {
			if pr.Stack != 0 && other.Stack == pr.Stack && other.Position > pr.Position && other.State == "OPEN" {
				above = append(above, other)
			}
		}
		slices.SortFunc(above, func(a, b *PR) int { return cmp.Compare(a.Position, b.Position) })
		onto := commit
		for i, next := range above {
			if i == 0 {
				next.Base = pr.Base
			}
			old := next.Head
			h.setHead(next, h.rebase(next, from, onto))
			h.git(next.Origin, "update-ref", "refs/heads/"+next.Branch, next.Head)
			from, onto = old, next.Head
		}
		h.deleteBranch(s, pr)
	})
	return commit
}

// MergeStack merges the open PRs of a stack at once, the bottom one first, and returns
// their commits. All of them go to the base of the first, but keep their own base and head.
func (h *Hub) MergeStack(numbers ...int) (commits []string) {
	h.tb.Helper()
	h.update(func(s *state) {
		into := h.find(s, numbers[0]).Base
		for _, n := range numbers {
			commits = append(commits, h.squash(s, h.find(s, n), into))
		}
		for _, n := range numbers {
			h.deleteBranch(s, h.find(s, n))
		}
	})
	return commits
}

// squash commits what pr changes to a branch, and marks pr as merged.
func (h *Hub) squash(s *state, pr *PR, into string) string {
	h.tb.Helper()
	if pr.State != "OPEN" {
		h.tb.Fatalf("fakegh: PR #%d is %s", pr.Number, pr.State)
	}
	ref := "refs/heads/" + into
	tree := h.git(pr.Origin, "merge-tree", "--write-tree", "--no-messages", ref, pr.Head) // fails for a conflict
	commit := h.git(pr.Origin, "commit-tree", tree, "-p", ref, "-m", fmt.Sprintf("%s (#%d)", pr.Title, pr.Number))
	h.git(pr.Origin, "update-ref", ref, commit)
	at := time.Now().UTC().Truncate(time.Second)
	pr.State, pr.Mergeable, pr.MergeCommit, pr.MergedAt = "MERGED", "UNKNOWN", commit, &at
	for _, other := range s.PRs {
		if other.Repo == pr.Repo && other.Branch == into && other.State == "OPEN" && !other.Fork {
			h.setHead(other, commit)
		}
	}
	return commit
}

// deleteBranch deletes the head branch of a merged PR if DeleteBranches is on. PRs that
// had it as their base get the one that pr was merged into.
func (h *Hub) deleteBranch(s *state, pr *PR) {
	h.tb.Helper()
	if !s.Delete || pr.Fork {
		return
	}
	h.git(pr.Origin, "update-ref", "-d", "refs/heads/"+pr.Branch)
	for _, other := range s.PRs {
		if other.Repo == pr.Repo && other.Branch == pr.Branch && !other.Fork {
			other.HeadAt = nil
		}
		if other.Repo == pr.Repo && other.Base == pr.Branch && other.State == "OPEN" {
			other.Base = pr.Base
		}
	}
}

// rebase returns pr's head with the commits that from doesn't have moved onto another one.
func (h *Hub) rebase(pr *PR, from, onto string) string {
	h.tb.Helper()
	tmp, err := os.MkdirTemp("", "fakegh-")
	if err != nil {
		h.tb.Fatalf("fakegh: %v", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	dir := filepath.Join(tmp, "rebase")
	h.git(pr.Origin, "worktree", "add", "--quiet", "--detach", dir, pr.Head)
	h.git(dir, "rebase", "--quiet", "--onto", onto, from) // fails for a conflict
	head := h.git(dir, "rev-parse", "HEAD")
	h.git(pr.Origin, "worktree", "remove", "--force", dir)
	return head
}
