package landing

import (
	"context"
	"slices"

	"github.com/mrpdaemon/mh/internal/gitx"
)

// MergedPR is a PR that GitHub reports as merged. The IDs are full commit IDs.
// The repo may lack either commit.
type MergedPR struct {
	Number      int
	Branch      string // the one it's from, for messages: the rule doesn't look at it
	Head        string // the final one
	MergeCommit string

	reported bool // see Reported
}

// PRs returns the merged PRs on offer: those of the branch being checked, and of
// others that may have its commits. It's called at most once, and only when no
// other rule holds. An error means that the check failed; if GitHub can't be
// asked, it returns no PRs instead.
type PRs func(ctx context.Context) ([]MergedPR, error)

// Reported makes a PRs of what GitHub said earlier, for a check that fetches
// nothing: where the repo lacks a merge commit or a head, GitHub's word is taken
// for it, so one PR with a missing head is enough for any commit that wasn't made
// on top of its merge. Work may only be deleted after a check without it.
func Reported(prs []MergedPR) PRs {
	return func(context.Context) ([]MergedPR, error) {
		out := slices.Clone(prs)
		for i := range out {
			out[i].reported = true
		}
		return out, nil
	}
}

// inMergedPRs reports whether rev is in the head of one of the PRs, and that one's
// merge commit in target (design M3 §5.5 and §19). Commits are never compared by
// their patches: the same change can have been undone and made again since.
func inMergedPRs(ctx context.Context, main, rev, target string, prs []MergedPR) (bool, error) {
	for _, p := range prs {
		if !commitID.MatchString(p.Head) || !commitID.MatchString(p.MergeCommit) {
			continue
		}
		hasMerge, err := gitx.CommitExists(ctx, main, p.MergeCommit)
		if err != nil {
			return false, err
		}
		hasHead, err := gitx.CommitExists(ctx, main, p.Head)
		if err != nil {
			return false, err
		}
		if !p.reported && (!hasMerge || !hasHead) {
			continue
		}
		if hasMerge {
			if ok, err := gitx.IsAncestor(ctx, main, p.MergeCommit, target); err != nil {
				return false, err
			} else if !ok {
				continue
			}
		}
		if hasHead {
			if ok, err := gitx.IsAncestor(ctx, main, rev, p.Head); err != nil || ok {
				return ok, err
			}
			continue
		}
		// GitHub's word doesn't go for a branch that was started after the merge, and only
		// has the name of the PR's.
		if hasMerge {
			if ok, err := gitx.IsAncestor(ctx, main, p.MergeCommit, rev); err != nil {
				return false, err
			} else if ok {
				continue
			}
		}
		return true, nil
	}
	return false, nil
}
