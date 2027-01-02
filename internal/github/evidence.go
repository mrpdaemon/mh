package github

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/landing"
)

var commitID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// Offer says which PRs of a repo landing.Safe gets to see.
type Offer struct {
	Main string // the main checkout
	// Branches are those whose merged PRs are on offer: the ones being checked, and any
	// others that may have their commits.
	Branches []string
	Warn     func(string) // called with what couldn't be looked up or fetched
}

// Evidence looks up the PRs on offer and fetches the heads that the repo lacks. It does
// so when it's first called, and gives the same answer from then on. If GitHub can't be
// asked, there's a warning and no PRs.
func Evidence(run Runner, o Offer) landing.PRs {
	return o.once(func(ctx context.Context, refs []Ref) (Answer, error) { return Lookup(ctx, run, refs) })
}

// EvidenceFrom is Evidence with an answer that the caller has already. A branch that it
// says nothing about has no PRs.
func EvidenceFrom(o Offer, a Answer) landing.PRs {
	return o.once(func(context.Context, []Ref) (Answer, error) { return a, nil })
}

func (o Offer) once(lookup func(context.Context, []Ref) (Answer, error)) landing.PRs {
	var prs []landing.MergedPR
	done := false
	return func(ctx context.Context) ([]landing.MergedPR, error) {
		if done {
			return prs, nil
		}
		found, err := o.find(ctx, lookup)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			o.Warn("pull requests: " + Reason(err) + "; checking without them")
		}
		for _, pr := range found {
			if err := FetchHead(ctx, o.Main, pr.Number, pr.Head); ctx.Err() != nil {
				return nil, ctx.Err()
			} else if err != nil {
				o.Warn(fmt.Sprintf("pull request #%d: %v; checking without it", pr.Number, err))
			}
		}
		prs, done = found, true
		return prs, nil
	}
}

func (o Offer) find(ctx context.Context, lookup func(context.Context, []Ref) (Answer, error)) ([]landing.MergedPR, error) {
	slug, err := Origin(ctx, o.Main)
	if err != nil {
		return nil, err
	}
	var refs []Ref
	for _, b := range o.Branches {
		if ref := (Ref{slug, b}); !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
	}
	a, err := lookup(ctx, refs)
	if err != nil {
		return nil, err
	}
	if slices.Contains(a.Unseen, slug) {
		return nil, fmt.Errorf("gh can't see %s", slug)
	}
	var prs []PR
	for _, ref := range refs {
		prs = append(prs, a.PRs[ref]...)
	}
	return MergedPRs(prs), nil
}

// ErrOtherHead says that what GitHub names as a PR's head isn't what it has at
// refs/pull/<n>/head. For some seconds after a push, either can still be the old one.
var ErrOtherHead = errors.New("GitHub gave another head than the one it named")

// FetchHead makes sure that the repo at main has head, the head of a PR, and fetches it
// if it doesn't, without writing a ref.
func FetchHead(ctx context.Context, main string, number int, head string) error {
	if !commitID.MatchString(head) { // a branch name would pass for whatever it points at
		return fmt.Errorf("GitHub named %q as its head", head)
	}
	if has, err := gitx.CommitExists(ctx, main, head); err != nil || has {
		return err
	}
	if err := gitx.FetchCommit(ctx, main, "origin", fmt.Sprintf("refs/pull/%d/head", number)); err != nil {
		return err
	}
	if has, err := gitx.CommitExists(ctx, main, head); err != nil || has {
		return err
	}
	return ErrOtherHead
}

// MergedPRs returns the merged ones of prs for landing.Safe.
func MergedPRs(prs []PR) (merged []landing.MergedPR) {
	for _, pr := range prs {
		if pr.State == Merged && !pr.Fork {
			merged = append(merged, landing.MergedPR{Number: pr.Number, Branch: pr.Branch, Head: pr.Head, MergeCommit: pr.MergeCommit})
		}
	}
	return merged
}
