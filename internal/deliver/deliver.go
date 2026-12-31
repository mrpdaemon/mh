// Package deliver lands a task's work on a repo's default branch, or shows what
// that would push and everything that stands in its way (design M2 §5.3 to §5.5).
// For a repo that's delivered by pull request, it shows the layers (design M3 §6).
package deliver

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/status"
	"github.com/mrpdaemon/mh/internal/task"
)

// Values of Problem.Check, in the order the checks run.
const (
	CheckRepo        = "repo"
	CheckWorktree    = "worktree"
	CheckFetch       = "fetch"
	CheckLandings    = "landings"
	CheckNothing     = "nothing-to-land"
	CheckFastForward = "fast-forward"
	CheckMergeCommit = "merge-commit"
	CheckApproval    = "approval" // Land only
	CheckFinalReview = "final-review"
	CheckBase        = "base"   // of a layer, like the next one
	CheckRemote      = "remote" // not only for branches that have a pull request
)

const reviewAdvice = "run a final review of HEAD, with notes/final-review.md as its --out"

// Problem is one reason for a landing to be refused, with what to do about it.
type Problem struct {
	Check   string `json:"check"`
	Message string `json:"message"`
}

// Repo is what a landing in one repo of the task would do. After a problem with
// the repo, or with finding the worktree, the fields after it are empty. A repo that's
// delivered by pull request has Layers instead of what's about a single worktree.
type Repo struct {
	Repo          string           `json:"repo"`
	Delivery      string           `json:"delivery"`
	Worktree      string           `json:"worktree"`
	Branch        string           `json:"branch"` // "" when HEAD is detached
	Head          string           `json:"head"`
	DefaultBranch string           `json:"default_branch"`
	Ahead         int              `json:"ahead"`
	Behind        int              `json:"behind"`
	MergeStyle    string           `json:"merge_style"`
	Commits       []gitx.Commit    `json:"commits"` // to land, oldest first
	Files         []gitx.FileStat  `json:"files"`
	Required      bool             `json:"review_required"`
	Review        *Review          `json:"review"`
	Landings      []landing.Record `json:"landings"` // earlier ones, oldest first
	AlreadyLanded bool             `json:"already_landed"`
	Layers        []*Layer         `json:"layers"` // the bottom of a stack first
	Problems      []Problem        `json:"problems"`
	Warnings      []string         `json:"-"` // for stderr
	ByPR          bool             `json:"-"` // in the task, but delivered by pull request
	Target        string           `json:"-"` // the commit origin/<default> is at, or "" if unknown

	path     string // the worktree's, or the main checkout with Layers
	inTarget bool   // HEAD is in origin/<default>
}

// Review is the task's last final review, as it applies to one worktree or to all Layers.
type Review struct {
	agentrun.RunStatus
	Head       string   `json:"head"`        // the worktree's when the review started; "" if unknown, or with Layers
	CoversHead bool     `json:"covers_head"` // with Layers, all of them
	Warnings   []string `json:"warnings"`
}

// Report is the outcome of Preview.
type Report struct {
	Task  string  `json:"task"`
	Repos []*Repo `json:"repos"`

	Warnings []string `json:"-"` // for stderr
}

// Preview describes a landing in each of the named repos, or in all of the
// task's, and the layers of those that are delivered by pull request. It fetches, and
// changes nothing else.
func Preview(ctx context.Context, c *config.Config, e *task.Entry, repos []string) (*Report, error) {
	in := task.Describe(ctx, c, e)
	if len(repos) == 0 {
		for _, w := range in.Worktrees {
			if w.Repo != "" {
				repos = append(repos, w.Repo)
			}
		}
		for _, b := range in.Branches {
			if name := in.RepoOf(b); byPR(c, name) {
				repos = append(repos, name)
			}
		}
		if len(repos) == 0 && in.Error != "" {
			return nil, errors.New(in.Error)
		}
	}
	rep := &Report{Task: in.Name, Repos: []*Repo{}}
	var prs []github.PR
	if in.Error == "" {
		withPRs := slices.DeleteFunc(slices.Clone(repos), func(name string) bool { return !byPR(c, name) })
		prs, rep.Warnings = status.LookUpPRs(ctx, c, in, withPRs)
	}
	for i, name := range repos {
		if slices.Contains(repos[:i], name) {
			continue
		}
		var r *Repo
		var err error
		if byPR(c, name) {
			r, err = inspectLayers(ctx, c, e.File, in, name, prs)
		} else if r, err = inspect(ctx, c, in, name, ""); err == nil {
			r.checkReview(ctx, in.Dir, r.Required)
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		rep.Repos = append(rep.Repos, r)
	}
	return rep, nil
}

func byPR(c *config.Config, name string) bool {
	r := c.Repos[name]
	return r != nil && r.Delivery == repo.DeliveryPR
}

func (r *Repo) problem(check, format string, args ...any) {
	r.Problems = append(r.Problems, Problem{Check: check, Message: fmt.Sprintf(format, args...)})
}

// newRepo starts the description of a repo of the task. If there's nothing to describe, it
// has a problem that says why, and rc is nil.
func newRepo(c *config.Config, in *task.Info, name string) (r *Repo, rc *config.Repo) {
	r = &Repo{Repo: name, Commits: []gitx.Commit{}, Files: []gitx.FileStat{}, Landings: []landing.Record{}, Layers: []*Layer{}, Problems: []Problem{}}
	rc = c.Repos[name]
	if rc != nil {
		r.Delivery = rc.Delivery
	}
	// Recorded branches outlive the worktree that they shared.
	known := slices.ContainsFunc(in.Worktrees, func(w task.WorktreeInfo) bool { return w.Repo == name }) ||
		byPR(c, name) && slices.ContainsFunc(in.Branches, func(b task.BranchInfo) bool { return in.RepoOf(b) == name })
	switch {
	case !in.Managed:
		r.problem(CheckRepo, "%s isn't managed by mh (no .mh/task.toml); adopt it with mh task new", in.Dir)
	case in.Error != "":
		r.problem(CheckRepo, "%s", in.Error)
	case !known:
		r.problem(CheckRepo, "%s has no worktree of repo %s; check the name with mh task status", in.Name, name)
	case rc == nil:
		r.problem(CheckRepo, "repo %s isn't configured; register it with mh repo add", name)
	default:
		return r, rc
	}
	return r, nil
}

// inspect gathers what a landing from a worktree of the repo would push, and
// runs every check except those of the approval and the final review. dir is
// the worktree's folder name, or "" for the repo's main one. HEAD is read once,
// so everything is about the same commit.
func inspect(ctx context.Context, c *config.Config, in *task.Info, name, dir string) (*Repo, error) {
	r, rc := newRepo(c, in, name)
	switch {
	case rc == nil:
		return r, nil
	case rc.Delivery != repo.DeliveryMerge:
		r.ByPR = true
		r.problem(CheckRepo, "%s is delivered by pull request; open one instead of landing", name)
		return r, nil
	}
	r.MergeStyle, r.Required = rc.MergeStyle, rc.FinalReview

	w := r.findWorktree(ctx, in, rc.Path, dir)
	if w == nil {
		return r, nil
	}
	var err error
	if r.Head, err = gitx.Head(ctx, r.path); err != nil {
		r.problem(CheckWorktree, "can't read HEAD in %s: %v", r.Worktree, err)
		return r, nil
	}
	if r.Branch, err = gitx.CurrentBranch(ctx, r.path); err != nil {
		return nil, err
	}
	if status, err := gitx.StatusPorcelain(ctx, r.path); err != nil {
		return nil, err
	} else if status != "" {
		r.problem(CheckWorktree, "%s has uncommitted changes; commit or remove them", r.Worktree)
	}

	r.DefaultBranch = gitx.DefaultBranch(ctx, r.path, rc.DefaultBranch)
	fetchErr := gitx.Fetch(ctx, r.path, "refs/heads/"+r.DefaultBranch)
	if fetchErr != nil {
		r.problem(CheckFetch, "%s couldn't be fetched, so the rest is from local refs, which may be old; fix this and try again: %v",
			r.DefaultBranch, errors.Unwrap(fetchErr))
	}
	landings, landingsErr := landing.Load(in.Dir)
	if landingsErr != nil {
		r.problem(CheckLandings, "the earlier landings can't be read, so a new one couldn't be recorded; repair the file: %v", landingsErr)
	}
	r.Landings = append(r.Landings, landing.ForRepo(landings, name)...)

	ref := "refs/remotes/origin/" + r.DefaultBranch
	if r.Target, err = gitx.RevParse(ctx, r.path, ref); err != nil {
		r.Target = ""
		if fetchErr == nil {
			r.problem(CheckFetch, "origin/%s is missing after a fetch; check remote.origin.fetch in the repo's git config", r.DefaultBranch)
		}
		return r, nil
	}
	return r, r.compare(ctx, w.BaseSHA, landingsErr == nil)
}

// findWorktree sets the worktree to land from. If there's none, it adds a
// problem and returns nil.
func (r *Repo) findWorktree(ctx context.Context, in *task.Info, main, dir string) *task.WorktreeInfo {
	var others []string
	var w *task.WorktreeInfo
	for i := range in.Worktrees {
		switch t := &in.Worktrees[i]; {
		case t.Repo != r.Repo:
		case t.Dir == dir || dir == "" && t.Dir == r.Repo:
			w = t
		default:
			others = append(others, t.Dir)
		}
	}
	switch {
	case w == nil && dir != "":
		r.problem(CheckWorktree, "%s isn't a worktree of %s in this task; it has %s", dir, r.Repo, strings.Join(others, ", "))
		return nil
	case w == nil:
		r.problem(CheckWorktree, "the task has no main worktree of %s, in a folder of that name; choose one of the others with mh task land --worktree: %s",
			r.Repo, strings.Join(others, ", "))
		return nil
	}
	r.Worktree, r.path = w.Dir, w.Path

	if why := notWorktreeOf(ctx, in.Dir, w, r.Repo, main); why != "" {
		r.problem(CheckWorktree, "%s", why)
		return nil
	}
	return w
}

// notWorktreeOf says why the folder of w isn't a worktree of the named repo, whose main
// checkout is main, or returns "" if it is one.
func notWorktreeOf(ctx context.Context, taskDir string, w *task.WorktreeInfo, repoName, main string) string {
	// git would use a repo further up for a folder that isn't a worktree.
	if linked, err := task.WorktreeDirs(taskDir); err != nil || !slices.Contains(linked, w.Dir) {
		return w.Path + " is missing or isn't a git worktree; see mh task status"
	}
	// A push goes to this worktree's origin, so it has to be the configured repo's.
	common, err := gitx.CommonDir(ctx, w.Path)
	if err != nil {
		return fmt.Sprintf("can't find the main checkout of %s: %v", w.Dir, err)
	}
	if want, err := gitx.CommonDir(ctx, main); err != nil {
		return fmt.Sprintf("can't read the main checkout of %s: %v", repoName, err)
	} else if common != want {
		return fmt.Sprintf("%s belongs to the checkout at %s, not to repo %s at %s", w.Dir, filepath.Dir(common), repoName, main)
	}
	return ""
}

// compare fills in what HEAD has that the target doesn't, and checks that it
// can be pushed. base is the commit the worktree was created from, or "".
func (r *Repo) compare(ctx context.Context, base string, landingsKnown bool) error {
	mergeBase, err := gitx.MergeBase(ctx, r.path, r.Head, r.Target)
	if err != nil {
		return err
	}
	if r.Ahead, r.Behind, err = gitx.AheadBehind(ctx, r.path, r.Head, r.Target); err != nil {
		return err
	}
	if mergeBase == r.Head {
		r.inTarget = true
		return r.checkLanded(ctx, base, landingsKnown)
	}

	commits, err := gitx.Log(ctx, r.path, r.Target, r.Head)
	if err != nil {
		return err
	}
	r.Commits = append(r.Commits, commits...)
	from := mergeBase
	if from == "" {
		from = r.Target
	}
	files, err := gitx.NumStat(ctx, r.path, from, r.Head)
	if err != nil {
		return err
	}
	r.Files = append(r.Files, files...)

	switch mergeBase {
	case r.Target:
	case "":
		r.problem(CheckFastForward, "HEAD has no history in common with origin/%s; move the work onto it", r.DefaultBranch)
	default:
		r.problem(CheckFastForward, "%s moved from %s to %s since; rebase, run the checks, then land again with the same --approved",
			r.DefaultBranch, short(mergeBase), short(r.Target))
	}
	if merges := mergesIn(r.Commits); merges != "" {
		r.problem(CheckMergeCommit, "there are merge commits to land (%s); squash or rebase the branch", merges)
	}
	return nil
}

// mergesIn lists the merge commits among commits.
func mergesIn(commits []gitx.Commit) string {
	var merges []string
	for _, c := range commits {
		if len(c.Parents) > 1 {
			merges = append(merges, short(c.SHA))
		}
	}
	return strings.Join(merges, ", ")
}

// checkLanded tells a landing, recorded or not, from a worktree without work.
func (r *Repo) checkLanded(ctx context.Context, base string, landingsKnown bool) error {
	if !landingsKnown {
		return nil
	}
	if slices.ContainsFunc(r.Landings, func(l landing.Record) bool { return l.SHA == r.Head }) {
		r.AlreadyLanded = true
		return nil
	}
	// Without its base, mh can't tell whether the worktree ever had work.
	known := false
	if base != "" {
		var err error
		if known, err = gitx.CommitExists(ctx, r.path, base); err != nil {
			return err
		}
	}
	if known {
		atBase, err := gitx.IsAncestor(ctx, r.path, r.Head, base)
		if err != nil {
			return err
		}
		r.AlreadyLanded = !atBase
	}
	if !r.AlreadyLanded {
		r.problem(CheckNothing, "HEAD is already in origin/%s, and no landing is recorded for it; commit the work first", r.DefaultBranch)
	}
	return nil
}

// checkReview looks up the last final review and whether it covers HEAD. If
// it's required and there's something to land, not covering it is a problem.
func (r *Repo) checkReview(ctx context.Context, taskDir string, required bool) {
	if r.Head == "" {
		return
	}
	matters := required && !r.inTarget
	problem := func(format string, args ...any) {
		if matters {
			r.problem(CheckFinalReview, format, args...)
		}
	}
	rv, why, err := lastReview(taskDir, reviewAdvice)
	if err != nil && !matters {
		r.Warnings = append(r.Warnings, "reading the final review: "+err.Error())
	}
	if rv == nil {
		problem("%s", why)
		return
	}
	head, known := rv.Heads[r.Worktree]
	r.Review = &Review{RunStatus: rv.RunStatus, Head: head.Head, Warnings: append([]string{}, rv.Warnings...)}
	switch {
	case why != "":
		problem("%s", why)
	case !known:
		problem("mh doesn't know which commit of %s the final review %s covered; %s", r.Worktree, rv.Out, reviewAdvice)
	case head.Dirty:
		problem("%s had uncommitted changes when the final review %s started; %s", r.Worktree, rv.Out, reviewAdvice)
	case r.Target == "":
		// The fetch problem is enough: a new review couldn't be compared either.
		r.Review.CoversHead = head.Head == r.Head
	default:
		same, err := landing.SameChange(ctx, r.path, head.Head, r.Head, r.Target)
		switch {
		case err != nil:
			problem("can't compare HEAD with %s, which the final review %s covered; %s: %v", short(head.Head), rv.Out, reviewAdvice, err)
		case !same:
			problem("the final review %s covered %s, and HEAD isn't the same change; %s", rv.Out, short(head.Head), reviewAdvice)
		}
		r.Review.CoversHead = same
	}
}

// lastReview returns the task's last final review, or nil if there's none or it can't be
// read. why says why it covers nothing, whatever it was about, or is "".
func lastReview(taskDir, advice string) (rv *agentrun.Review, why string, err error) {
	log, err := events.Read(taskDir, 0)
	if err == nil {
		rv, err = agentrun.FinalReview(taskDir, log.Events)
	}
	switch {
	case err != nil:
		return nil, fmt.Sprintf("the final review can't be read; %s: %v", advice, err), err
	case rv == nil:
		why = "there's no final review; " + advice
	case rv.Active() && rv.RunAs == config.RunSubagent:
		why = fmt.Sprintf("the final review %s has begun, but the reviewer hasn't handed in its findings; wait for it, or run the review again if it's gone", rv.Out)
	case rv.Active():
		why = fmt.Sprintf("the final review %s is still %s; wait for it", rv.Out, rv.Activity())
	case rv.State != agentrun.StateFinished:
		why = fmt.Sprintf("the last final review, %s, didn't finish (%s); %s", rv.Out, rv.State, advice)
	}
	return rv, why, nil
}

func short(sha string) string { return sha[:min(12, len(sha))] }
