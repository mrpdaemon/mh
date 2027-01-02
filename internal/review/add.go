package review

import (
	"context"
	"fmt"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
)

// AddReport is the outcome of Add.
type AddReport struct {
	PRs      []*Added
	Warnings []string
}

// Added is what Add did for one pull request.
type Added struct {
	Target
	Worktree string // its folder in the task
	Head     string // the commit that it's at
	Outcome  string // task.Ready, Adopted or Skipped, or Failed
	Err      error  // why there's no worktree
	DataErr  error  // why prs/<worktree>/ isn't complete, although there's a worktree
	Notes    []string
}

// Failed returns the pull requests without a worktree.
func (r *AddReport) Failed() (failed []Target) {
	for _, a := range r.PRs {
		if a.Err != nil {
			failed = append(failed, a.Target)
		}
	}
	return failed
}

// Add gives the task e a worktree and the data of each of prs. One that fails leaves the
// others done.
func Add(ctx context.Context, c *config.Config, e *task.Entry, prs []Checked) *AddReport {
	rep := &AddReport{}
	for _, pr := range prs {
		rep.PRs = append(rep.PRs, &Added{Target: pr.Target})
	}
	started, err := locked(ctx, c, e, func(ctx context.Context, r *refresher) error {
		if len(prs) > 0 && r.marker() == "" {
			rep.Warnings = append(rep.Warnings, noMarker)
		}
		for i, pr := range prs {
			r.add(ctx, rep.PRs[i], pr)
		}
		return nil
	})
	for _, a := range rep.PRs {
		if !started {
			a.Err = err
		}
		if a.Err != nil {
			a.Outcome = task.Failed
		}
	}
	if started && err != nil {
		rep.Warnings = append(rep.Warnings, err.Error())
	}
	return rep
}

func (r *refresher) add(ctx context.Context, a *Added, pr Checked) {
	main, d := r.c.Repos[pr.Repo], pr.found.PRDetails
	if err := fetchHead(ctx, main.Path, d); err != nil {
		a.Err = fmt.Errorf("not fetched: %w", err)
		return
	}
	res, err := task.AddPRWorktree(ctx, r.c, r.dir, r.file, pr.Repo, pr.Number, d.Head)
	if err != nil {
		a.Err = err
		return
	}
	a.Worktree, a.Head, a.Outcome, a.Notes = res.Dir, res.Head, res.Outcome, res.Warnings
	if res.Outcome == task.Skipped { // somebody else added it meanwhile
		return
	}
	it := &item{worktree: res.Worktree, repo: main, ref: pr.PRRef,
		PR: &PR{Repo: pr.Repo, Number: pr.Number, Worktree: res.Dir, From: res.Head}}
	// The next refresh counts from what is recorded now, so these notes are the only word of
	// what's new since the last one.
	if res.Before != nil && res.Before.Head != res.Head {
		a.Notes = append(a.Notes, "the worktree was at "+short(res.Before.Head)+" before")
	}
	a.DataErr = r.refresh(ctx, it, d, pr.found.asOf)
	a.Notes = append(a.Notes, it.Notes...)
	if res.Before != nil && it.NewAnswers > 0 {
		a.Notes = append(a.Notes, fmt.Sprintf("answers that are new since the last refresh: %d", it.NewAnswers))
	}
}
