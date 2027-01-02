package cleanup

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"

	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/status"
	"github.com/mrpdaemon/mh/internal/task"
)

// PullRequest is a branch's PR on GitHub: an open one, or else the newest.
type PullRequest struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	State  string `json:"state"`
	Draft  bool   `json:"draft"`
}

// pullRequests is what GitHub said about the branches of one repo. The zero value says
// nothing.
type pullRequests struct {
	slug   github.Slug
	answer github.Answer
	merged landing.PRs // of all the branches that GitHub was asked about; may be nil

	numbered map[string]github.PR // PR n by branch pr-<n>, forks' included
	heads    map[string]string    // the heads of those that the repo has, for the unique branches
}

func (p *pullRequests) of(branch string) *PullRequest {
	pr, ok := p.answer.Shown(github.Ref{Slug: p.slug, Branch: branch})
	if !ok {
		if pr, ok = p.numbered[branch]; !ok {
			return nil
		}
	}
	return &PullRequest{Number: pr.Number, URL: pr.URL, State: pr.State, Draft: pr.Draft}
}

// askGitHub sets the prs of every repo and the report's closed PRs, with one lookup for all
// of them. What the scan before got stays, even if that was nothing: a second answer could be
// missing, and turn a branch unique that the user was told is safe to delete.
func (inv *inventory) askGitHub(ctx context.Context, before *Report) {
	asked := map[*Repo][]string{}
	var refs []github.Ref
	for _, r := range inv.report.Repos {
		if f := before.repo(r.Repo); f != nil && f.prs != nil {
			r.prs = f.prs
			continue
		}
		r.prs = &pullRequests{}
		if r.Missing || inv.c.Repos[r.Repo].Kind != repo.KindGitHub {
			continue
		}
		var branches []string
		for _, b := range r.Branches {
			if b.Verdict == string(landing.Unique) || b.Verdict == string(landing.Pushed) {
				branches = append(branches, b.Branch)
			}
		}
		for _, e := range inv.active {
			if inv.wantsPRs[e] {
				branches = append(branches, inv.branchesOf(e, r)...)
			}
		}
		if len(branches) == 0 {
			continue
		}
		slug, err := github.Origin(ctx, r.Path)
		if err != nil {
			r.warnPRs(err)
			continue
		}
		r.prs.slug, asked[r] = slug, branches
		for _, b := range branches {
			refs = append(refs, github.Ref{Slug: slug, Branch: b})
		}
	}
	if inv.report.closed == nil {
		inv.report.closed = map[reviewedPR]bool{}
	}
	onGitHub := inv.reviewedRefs(ctx)
	var numbers []github.PRRef
	for _, pr := range inv.reviewed {
		if ref, ok := onGitHub[pr]; ok {
			numbers = append(numbers, ref)
		}
	}
	if len(refs)+len(numbers) == 0 {
		return
	}
	answer, err := github.LookupAll(ctx, github.Run, refs, numbers)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		inv.warn("%s", withoutPRs(err))
		return
	}
	inv.noteClosed(onGitHub, answer)
	for _, r := range inv.report.Repos {
		if asked[r] == nil {
			continue
		}
		if slices.Contains(answer.Unseen, r.prs.slug) {
			r.warnPRs(fmt.Errorf("gh can't see %s", r.prs.slug))
			continue
		}
		r.prs.answer = answer
		// It can fail for this repo alone, so the others are still asked about.
		if err := r.askNumbers(ctx, asked[r]); ctx.Err() != nil {
			return
		} else if err != nil {
			r.warn("pull requests of branches pr-<n>: %s; checking without them", github.Reason(err))
		}
		r.prs.merged = github.EvidenceFrom(github.Offer{Main: r.Path, Branches: asked[r], Warn: func(msg string) { r.warn("%s", msg) }}, answer)
	}
}

// reviewedRefs returns what the reviewed PRs are on GitHub, without those of a repo whose
// origin doesn't say.
func (inv *inventory) reviewedRefs(ctx context.Context) map[reviewedPR]github.PRRef {
	refs := map[reviewedPR]github.PRRef{}
	slugs := map[string]*github.Slug{} // nil if it's unknown
	for _, pr := range inv.reviewed {
		slug, asked := slugs[pr.repo]
		if r := inv.report.repo(pr.repo); !asked && (r == nil || !r.Missing) {
			if s, err := github.Origin(ctx, inv.c.Repos[pr.repo].Path); err != nil {
				inv.warnFor(pr.repo, withoutPRs(err))
			} else {
				slug = &s
			}
		}
		if slugs[pr.repo] = slug; slug != nil {
			refs[pr] = github.PRRef{Slug: *slug, Number: pr.number}
		}
	}
	return refs
}

// noteClosed notes which of the reviewed PRs are merged or closed. One that GitHub didn't
// answer for isn't.
func (inv *inventory) noteClosed(refs map[reviewedPR]github.PRRef, answer github.Answer) {
	for _, pr := range inv.reviewed {
		ref, ok := refs[pr]
		if !ok {
			continue
		}
		if slices.Contains(answer.Unseen, ref.Slug) {
			inv.warnFor(pr.repo, withoutPRs(fmt.Errorf("gh can't see %s", ref.Slug)))
		} else if err := answer.Failed[ref.Slug]; err != nil {
			inv.warnFor(pr.repo, fmt.Sprintf("pull requests in review: %s; checking without them", github.Reason(err)))
		} else if found, ok := answer.Numbered[ref]; ok {
			inv.report.closed[pr] = found.State != github.Open
		} else {
			inv.warnFor(pr.repo, fmt.Sprintf("pull requests in review: GitHub has no pull request #%d in %s; checking without it", pr.number, ref.Slug))
		}
	}
}

// warnFor adds a warning about a repo, also if the report isn't about it: a review can have
// PRs in several.
func (inv *inventory) warnFor(name, warning string) {
	if r := inv.report.repo(name); r != nil {
		r.warn("%s", warning)
	} else {
		inv.warn("%s: %s", name, warning)
	}
}

// askNumbers looks up PR n for each branch named pr-<n>, as one is called that was made to
// review it.
func (r *Repo) askNumbers(ctx context.Context, branches []string) error {
	var numbers []int
	for _, b := range branches {
		if n, ok := numberIn(b); ok {
			numbers = append(numbers, n)
		}
	}
	if len(numbers) == 0 {
		return nil
	}
	prs, visible, err := github.LookupNumbers(ctx, github.Run, r.prs.slug, numbers)
	if err != nil {
		return err
	} else if !visible {
		return fmt.Errorf("gh can't see %s", r.prs.slug)
	}
	r.prs.numbered, r.prs.heads = map[string]github.PR{}, map[string]string{}
	for _, b := range r.Branches {
		n, _ := numberIn(b.Branch)
		pr, ok := prs[n]
		if !ok {
			continue
		}
		r.prs.numbered[b.Branch] = pr
		if b.Verdict != string(landing.Unique) {
			continue
		}
		if err := github.FetchHead(ctx, r.Path, n, pr.Head); err != nil {
			r.warn("pull request #%d: %v; checking without it", n, err)
			continue
		}
		r.prs.heads[b.Branch] = pr.Head
	}
	return nil
}

var prBranch = regexp.MustCompile(`^pr-([1-9][0-9]*)$`)

// numberIn returns the n of a branch named pr-<n>. GitHub refuses a whole request for a
// number that doesn't fit in 32 bits, such as a date and time.
func numberIn(branch string) (int, bool) {
	m := prBranch.FindStringSubmatch(branch)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseInt(m[1], 10, 32)
	return int(n), err == nil
}

func (r *Repo) warnPRs(err error) { r.warn("%s", withoutPRs(err)) }

func withoutPRs(err error) string {
	return "pull requests: " + github.Reason(err) + "; checking without them"
}

// mergedPRs returns the merged PRs of e's branches in a repo, those that mh task archive
// would look up. Until GitHub was asked, there are none, and it notes that e needs them.
func (inv *inventory) mergedPRs(e *task.Entry) task.KnownPRs {
	return func(name, _, _ string) landing.PRs {
		r := inv.report.repo(name)
		if r == nil || inv.c.Repos[name].Kind != repo.KindGitHub {
			return nil
		}
		return func(ctx context.Context) ([]landing.MergedPR, error) {
			if r.prs == nil {
				inv.wantsPRs[e] = true
			}
			if r.prs == nil || r.prs.merged == nil {
				return nil, nil
			}
			all, err := r.prs.merged(ctx)
			own := inv.branchesOf(e, r)
			return slices.DeleteFunc(slices.Clone(all), func(pr landing.MergedPR) bool { return !slices.Contains(own, pr.Branch) }), err
		}
	}
}

// closedPRs says which PRs GitHub has as merged or closed, as far as it's known. Until GitHub
// was asked, it notes what e needs, like mergedPRs.
func (inv *inventory) closedPRs(e *task.Entry) status.ClosedPRs {
	return func(name string, number int) bool {
		pr := reviewedPR{name, number}
		if rc := inv.c.Repos[name]; inv.report.closed == nil && rc != nil && rc.Kind == repo.KindGitHub {
			inv.wantsPRs[e] = true
			inv.reviewed = append(inv.reviewed, pr)
		}
		return inv.report.closed[pr]
	}
}

// hasPRHere reports whether e reviews a PR in one of the report's repos.
func (inv *inventory) hasPRHere(e *task.Entry) bool {
	return e.File != nil && slices.ContainsFunc(e.File.Worktrees, func(w task.Worktree) bool {
		return w.PR != 0 && slices.ContainsFunc(inv.report.Repos, func(r *Repo) bool {
			return recordedFor(e, w.Dir, w.Repo, r.Repo, r.folders)
		})
	})
}

// branchesOf lists the branches of active task e in r, also those that are gone.
func (inv *inventory) branchesOf(e *task.Entry, r *Repo) (branches []string) {
	if e.File != nil {
		for _, w := range e.File.Worktrees {
			if w.Branch != "" && recordedFor(e, w.Dir, w.Repo, r.Repo, r.folders) {
				branches = append(branches, w.Branch)
			}
		}
		for _, b := range e.File.Branches {
			if b.Branch != "" && recordedFor(e, b.Repo, b.Repo, r.Repo, r.folders) {
				branches = append(branches, b.Branch)
			}
		}
	}
	for _, b := range r.Branches {
		if b.ownedBy(e) {
			branches = append(branches, b.Branch)
		}
	}
	return branches
}

func (b *Branch) ownedBy(e *task.Entry) bool {
	return b.OwnerState == OwnerActive && b.Owner == e.FullName()
}

// readyWithPRs looks again at the tasks that weren't ready to archive without PRs, and
// checks the branches of those that are now.
func (inv *inventory) readyWithPRs(ctx context.Context) error {
	for _, e := range inv.active {
		if !inv.wantsPRs[e] {
			continue
		}
		delete(inv.ready, e)
		if !inv.readyToArchive(ctx, e) {
			continue
		}
		for _, r := range inv.report.Repos {
			for i := range r.Branches {
				b := &r.Branches[i]
				if !b.ownedBy(e) {
					continue
				}
				b.ReadyToArchive = true
				if err := inv.check(ctx, r, b); err != nil {
					return fmt.Errorf("%s: %w", r.Repo, err)
				}
			}
		}
	}
	return nil
}

// applyPRs checks the unique branches again, now with what GitHub said, and fills in the
// PR of each branch.
func (inv *inventory) applyPRs(ctx context.Context, r *Repo) {
	for i := range r.Branches {
		b := &r.Branches[i]
		b.PR = r.prs.of(b.Branch)
		if b.Verdict != string(landing.Unique) || b.unchecked || r.prs.merged == nil {
			continue
		}
		// A PR's head stays on GitHub, so the PR that pr-<n> is for is as good as a pushed branch.
		v, err := inv.safe(ctx, r, b.SHA, r.prs.heads[b.Branch], r.prs.merged)
		if err != nil {
			r.warn("checking branch %s: %v", b.Branch, err)
		} else if v != landing.Unique {
			b.Verdict, b.Commits = string(v), 0
		}
	}
}
