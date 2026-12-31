package deliver

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/agentrun"
	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/task"
)

const layerReviewAdvice = "run a final review of all layers, with notes/final-review.md as its --out"

// Layer is a branch of the task that becomes one pull request (design M3 §6.1).
type Layer struct {
	Branch   string          `json:"branch"`
	Worktree string          `json:"worktree"` // the task's folder that has it checked out, or ""
	Base     string          `json:"base"`     // a branch, without origin/
	Head     string          `json:"head"`     // the branch's commit
	Commits  []gitx.Commit   `json:"commits"`  // those that the base doesn't have, oldest first
	Files    []gitx.FileStat `json:"files"`
	PR       *PR             `json:"pr"`
	Problems []Problem       `json:"problems"`
	Stacked  bool            `json:"-"` // on another layer, so Base is a local branch
	Behind   int             `json:"-"` // how many commits of origin/<Base> it lacks, unless it's Stacked
}

// PR is a layer's pull request. mh task status has the rest about it.
type PR struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	State  string `json:"state"`
	Draft  bool   `json:"draft"`
}

func (l *Layer) problem(check, format string, args ...any) {
	l.Problems = append(l.Problems, Problem{Check: check, Message: fmt.Sprintf(format, args...)})
}

// branch is a branch of the task that may be a layer.
type branch struct {
	task.TaskBranch
	head string // "" if it's gone locally
	pr   *github.PR
	base string

	settled bool    // whether base is final, and the rest known
	below   *branch // the layer that it's on, or nil if it's on a branch of origin
	baseSHA string  // "" if unknown
	out     bool    // there's nothing to deliver
}

func (b *branch) prIs(state string) bool { return b.pr != nil && b.pr.State == state }

// inspectLayers describes the task's branches in a repo that's delivered by pull request,
// and runs their checks. prs has the pull requests that stand for the task's branches.
func inspectLayers(ctx context.Context, c *config.Config, f *task.File, in *task.Info, name string, prs []github.PR) (*Repo, error) {
	r, rc := newRepo(c, in, name)
	if rc == nil {
		return r, nil
	}
	r.ByPR, r.MergeStyle, r.Required, r.path = true, rc.MergeStyle, rc.FinalReview, rc.Path
	found, err := task.BranchesIn(ctx, c, in.Dir, f, name, r.path)
	if err != nil {
		r.problem(CheckRepo, "can't read the branches of %s at %s: %v", name, r.path, err)
		return r, nil
	}
	r.DefaultBranch = gitx.DefaultBranch(ctx, r.path, rc.DefaultBranch)

	s := &stack{repo: r}
	fetch := []string{r.DefaultBranch}
	for _, t := range found {
		b := &branch{TaskBranch: t}
		fetch = append(fetch, t.Name, baseName(t.Base))
		if i := slices.IndexFunc(prs, func(pr github.PR) bool { return pr.Repo == name && pr.Branch == t.Name }); i >= 0 {
			b.pr = &prs[i]
			fetch = append(fetch, b.pr.Base)
		}
		s.branches = append(s.branches, b)
	}
	s.fetch(ctx, fetch)
	if r.Target, err = gitx.RevParse(ctx, r.path, originRef(r.DefaultBranch)); err != nil {
		r.Target = "" // which is a problem with the fetch
	}
	if err := s.findBases(ctx); err != nil {
		return nil, err
	}
	layers := s.layers()
	for _, b := range layers {
		l, err := s.describe(ctx, b)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", b.Name, err)
		}
		r.Layers = append(r.Layers, l)
	}
	if err := r.checkWorktrees(ctx, in); err != nil {
		return nil, err
	}
	return r, r.checkLayerReview(ctx, in.Dir, layers)
}

func originRef(branch string) string { return "refs/remotes/origin/" + branch }

// baseName is the branch that a recorded base names. The base can also be a tag or a
// commit ID, which then is no branch of origin.
func baseName(recorded string) string {
	for _, prefix := range []string{"refs/heads/", "refs/remotes/origin/", "origin/"} {
		if name, ok := strings.CutPrefix(recorded, prefix); ok {
			recorded = name
			break
		}
	}
	if recorded == "HEAD" { // there can be an origin/HEAD
		return ""
	}
	return recorded
}

// stack finds out which of the task's branches in a repo are based on which.
type stack struct {
	repo     *Repo
	branches []*branch
	remote   map[string]bool // origin's branches, or nil if it can't be asked
}

// find returns the task's branch of that name, or nil. A base that's the default branch is
// always origin's.
func (s *stack) find(name string) *branch {
	i := slices.IndexFunc(s.branches, func(b *branch) bool { return b.Name == name })
	if i < 0 || name == s.repo.DefaultBranch {
		return nil
	}
	return s.branches[i]
}

// fetch fetches those of the named branches that origin has.
func (s *stack) fetch(ctx context.Context, names []string) {
	r := s.repo
	var err error
	if s.remote, err = gitx.RemoteHeads(ctx, r.path); err == nil {
		if !s.remote[r.DefaultBranch] {
			r.problem(CheckFetch, "origin has no branch %s; check default_branch in the repo's config", r.DefaultBranch)
		}
		slices.Sort(names)
		names = slices.DeleteFunc(slices.Compact(names), func(n string) bool { return !s.remote[n] })
		if len(names) > 0 {
			err = gitx.FetchBranches(ctx, r.path, names...)
		}
	}
	if err != nil {
		r.problem(CheckFetch, "origin couldn't be fetched, so the rest is from local refs, which may be old; fix this and try again: %v", errors.Unwrap(err))
	}
}

func (s *stack) onOrigin(ctx context.Context, name string) (bool, error) {
	if s.remote != nil {
		return s.remote[name], nil
	}
	_, remote, err := gitx.BranchExists(ctx, s.repo.path, name)
	return remote, err
}

// has reports whether commit rev has commit id in its history. It's false if the repo lacks id.
func (s *stack) has(ctx context.Context, rev, id string) (bool, error) {
	if ok, err := gitx.CommitExists(ctx, s.repo.path, id); err != nil || !ok {
		return false, err
	}
	return gitx.IsAncestor(ctx, s.repo.path, id, rev)
}

// findBases finds the base of each branch, and which branches have nothing to deliver.
func (s *stack) findBases(ctx context.Context) error {
	for _, b := range s.branches {
		if b.Exists {
			var err error
			if b.head, err = gitx.RevParse(ctx, s.repo.path, "refs/heads/"+b.Name); err != nil {
				return err
			}
		}
		if b.Exists && b.prIs(github.Merged) {
			// A branch that was started after the merge only has the name of the PR's.
			if later, err := s.has(ctx, b.head, b.pr.MergeCommit); err != nil {
				return err
			} else if later {
				b.pr = nil
			}
		}
		if b.Exists && b.prIs(github.Closed) {
			if own, err := s.closedAsOwn(ctx, b); err != nil {
				return err
			} else if !own {
				b.pr = nil
			}
		}
		if b.prIs(github.Open) || b.prIs(github.Merged) {
			b.base = b.pr.Base
		} else {
			b.base = baseName(b.Base)
		}
	}
	// If the order was changed, a record can contradict a PR, which then wins.
	for _, all := range []bool{false, true} {
		for _, b := range s.branches {
			if (all || !b.prIs(github.Open)) && s.loops(b) {
				b.base = s.repo.DefaultBranch
			}
		}
	}
	for _, b := range s.branches {
		if err := s.settle(ctx, b); err != nil {
			return fmt.Errorf("%s: %w", b.Name, err)
		}
	}
	return nil
}

// closedAsOwn reports whether b's closed PR is about its work, and not only of the same name:
// b was at the PR's head, or b or origin's branch still has it.
func (s *stack) closedAsOwn(ctx context.Context, b *branch) (bool, error) {
	path := s.repo.path
	if s.repo.Target != "" { // a commit of the default branch is nobody's own
		if landed, err := s.has(ctx, s.repo.Target, b.pr.Head); err != nil || landed {
			return false, err
		}
	}
	log, err := gitx.Reflog(ctx, path, b.Name)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(log, func(e gitx.ReflogEntry) bool { return e.SHA == b.pr.Head }) {
		return true, nil
	}
	if own, err := s.has(ctx, b.head, b.pr.Head); err != nil || own {
		return own, err
	}
	if on, err := s.onOrigin(ctx, b.Name); err != nil || !on {
		return false, err
	}
	ref := originRef(b.Name)
	if ok, err := gitx.CommitExists(ctx, path, ref); err != nil || !ok {
		return false, err // the fetch failed
	}
	return s.has(ctx, ref, b.pr.Head)
}

// loops reports whether the chain of bases below b leads back to it.
func (s *stack) loops(b *branch) bool {
	next := s.find(b.base)
	for range s.branches {
		if next == nil || next == b {
			break
		}
		next = s.find(next.base)
	}
	return next == b
}

// settle finds the final base of b, after those below it, and whether b has anything to
// deliver. A base that was merged, or has nothing to deliver, stands for its own base.
func (s *stack) settle(ctx context.Context, b *branch) error {
	if b.settled {
		return nil
	}
	b.settled = true
	if below := s.find(b.base); below != nil {
		if err := s.settle(ctx, below); err != nil {
			return err
		}
		switch {
		case below.out || below.prIs(github.Merged):
			b.base, b.below = below.base, below.below
		case below.Exists:
			b.below = below
		}
	}
	if b.below != nil {
		b.baseSHA = b.below.head
	} else {
		if ok, err := s.onOrigin(ctx, b.base); err != nil {
			return err
		} else if !ok {
			b.base = s.repo.DefaultBranch
		}
		if id, err := gitx.RevParse(ctx, s.repo.path, originRef(b.base)); err == nil {
			b.baseSHA = id
		}
	}

	var err error
	if !b.Exists { // not a layer, but it can still be the base of one
		ok, err := s.onOrigin(ctx, b.Name)
		b.out = !ok
		return err
	}
	if b.prIs(github.Merged) {
		if ok, err := gitx.CommitExists(ctx, s.repo.path, b.pr.Head); err != nil {
			return err
		} else if ok {
			if b.out, err = gitx.IsAncestor(ctx, s.repo.path, b.head, b.pr.Head); err != nil {
				return err
			}
		}
	}
	if !b.out && !b.prIs(github.Open) && b.baseSHA != "" {
		b.out, err = gitx.ContainedIn(ctx, s.repo.path, b.head, b.baseSHA)
	}
	return err
}

// layers returns the branches that are layers, each before those that are on it.
func (s *stack) layers() (out []*branch) {
	var add func(below *branch)
	add = func(below *branch) {
		for _, b := range s.branches {
			if b.below == below && b.Exists && !b.out {
				out = append(out, b)
				add(b)
			}
		}
	}
	add(nil)
	return out
}

// describe fills in a layer, and runs the checks that only need its commits.
func (s *stack) describe(ctx context.Context, b *branch) (*Layer, error) {
	path := s.repo.path
	l := &Layer{Branch: b.Name, Worktree: b.Worktree, Base: b.base, Head: b.head, Stacked: b.below != nil,
		Commits: []gitx.Commit{}, Files: []gitx.FileStat{}, Problems: []Problem{}}
	if b.pr != nil {
		l.PR = &PR{Number: b.pr.Number, URL: b.pr.URL, State: b.pr.State, Draft: b.pr.Draft}
	}
	if b.baseSHA != "" {
		commits, err := gitx.Log(ctx, path, b.baseSHA, b.head)
		if err != nil {
			return nil, err
		}
		l.Commits = append(l.Commits, commits...)
		from, err := gitx.MergeBase(ctx, path, b.baseSHA, b.head)
		if err != nil {
			return nil, err
		}
		switch {
		case l.Stacked && from != b.baseSHA:
			l.problem(CheckBase, "%s needs a rebase: %s has commits that aren't in its history", l.Branch, l.Base)
		case from == "":
			l.problem(CheckBase, "%s has no history in common with origin/%s; move the work onto it", l.Branch, l.Base)
		}
		if from == "" {
			from = b.baseSHA
		}
		files, err := gitx.NumStat(ctx, path, from, b.head)
		if err != nil {
			return nil, err
		}
		l.Files = append(l.Files, files...)
		if !l.Stacked {
			if _, l.Behind, err = gitx.AheadBehind(ctx, path, b.head, b.baseSHA); err != nil {
				return nil, err
			}
		}
	}
	if b.prIs(github.Closed) {
		l.problem(CheckRemote, "pull request #%d of %s was closed without a merge; it has to be reopened, or the layer needs a new one", b.pr.Number, l.Branch)
	}
	if err := s.checkMerged(ctx, b, l); err != nil {
		return nil, err
	}
	if err := s.checkRemote(ctx, l); err != nil {
		return nil, err
	}
	if merges := mergesIn(l.Commits); merges != "" && s.repo.MergeStyle == "rebase" {
		l.problem(CheckMergeCommit, "there are merge commits (%s), and the repo has merge_style rebase; squash or rebase the branch", merges)
	}
	return l, nil
}

// checkMerged looks for commits of a layer that its merged PR doesn't have.
func (s *stack) checkMerged(ctx context.Context, b *branch, l *Layer) error {
	if !b.prIs(github.Merged) {
		return nil
	}
	if ok, err := gitx.CommitExists(ctx, s.repo.path, b.pr.Head); err != nil {
		return err
	} else if !ok {
		l.problem(CheckRemote, "pull request #%d of %s was merged at a commit that isn't in this clone, so mh can't tell whether it had all of the layer's commits; run mh task sync, which fetches it", b.pr.Number, l.Branch)
		return nil
	}
	n, err := gitx.CountMissing(ctx, s.repo.path, b.head, b.pr.Head)
	if err != nil || n == 0 {
		return err
	}
	l.problem(CheckRemote, "pull request #%d of %s was merged without all of the layer's commits, and takes no more; run mh task sync, which moves a branch from before a rebase on GitHub, "+
		"and open a new pull request for commits from after the merge", b.pr.Number, l.Branch)
	return nil
}

func (s *stack) checkRemote(ctx context.Context, l *Layer) error {
	if ok, err := s.onOrigin(ctx, l.Branch); err != nil || !ok {
		return err
	}
	ref := originRef(l.Branch)
	if ok, err := gitx.CommitExists(ctx, s.repo.path, ref); err != nil || !ok {
		return err // the fetch failed
	}
	n, err := gitx.CountMissing(ctx, s.repo.path, ref, l.Head)
	if err != nil || n == 0 {
		return err
	}
	commits := "a commit"
	if n > 1 {
		commits = fmt.Sprintf("%d commits", n)
	}
	l.problem(CheckRemote, "origin/%s has %s that %s doesn't; if its pull request was changed on GitHub, mh task sync moves the branch to it, "+
		"and if you rebased the branch yourself, push it with --force-with-lease --force-if-includes", l.Branch, commits, l.Branch)
	return nil
}

// checkWorktrees looks for what keeps a worktree's work out of the layers: a folder of
// something else, an unfinished operation, a detached HEAD, and uncommitted changes.
func (r *Repo) checkWorktrees(ctx context.Context, in *task.Info) error {
	for i := range in.Worktrees {
		w := &in.Worktrees[i]
		if w.Repo != r.Repo || !w.Exists {
			continue
		}
		if why := notWorktreeOf(ctx, in.Dir, w, r.Repo, r.path); why != "" {
			r.problem(CheckWorktree, "%s", why)
			continue
		}
		problem := r.problem
		if i := slices.IndexFunc(r.Layers, func(l *Layer) bool { return l.Worktree == w.Dir }); i >= 0 {
			problem = r.Layers[i].problem
		}
		if w.Error != "" && w.Upstream == "" { // with it, only the count against it failed
			problem(CheckWorktree, "%s: %s", w.Dir, w.Error)
			continue
		}
		gitDir, err := gitx.GitDir(ctx, w.Path)
		if err != nil {
			return err
		}
		op, err := gitx.Operation(gitDir)
		if err != nil {
			return err
		}
		if op != "" {
			problem(CheckWorktree, "%s has an unfinished %s; finish or abort it", w.Dir, op)
		} else if w.CurrentBranch == "" {
			problem(CheckWorktree, "%s has a detached HEAD, which is in no layer; check out a branch", w.Dir)
		}
		if w.Dirty {
			problem(CheckWorktree, "%s has uncommitted changes; commit or remove them", w.Dir)
		}
	}
	return nil
}

// checkLayerReview checks whether the last final review covers r.Layers, whose branches
// are layers. A review only knows which commit each folder had checked out, so it covers
// what's in the history of that one. As for a landing, the same change counts too, as after
// a clean rebase.
func (r *Repo) checkLayerReview(ctx context.Context, taskDir string, layers []*branch) error {
	matters := r.Required && len(layers) > 0
	rv, why, err := lastReview(taskDir, layerReviewAdvice)
	if err != nil && !matters {
		r.Warnings = append(r.Warnings, "reading the final review: "+err.Error())
	}
	if rv != nil {
		r.Review = &Review{RunStatus: rv.RunStatus, Warnings: append([]string{}, rv.Warnings...)}
	}
	if why != "" {
		if matters {
			r.problem(CheckFinalReview, "%s", why)
		}
		return nil
	}
	covered := map[string][]string{} // by folder
	all := len(layers) > 0
	for i, b := range layers {
		for _, dir := range b.folders() {
			if _, ok := covered[dir]; !ok {
				if covered[dir], err = r.covered(ctx, rv.Heads[dir], dir, layers); err != nil {
					return err
				}
			}
		}
		why, err := r.uncovered(ctx, rv, b, covered)
		if err != nil {
			return err
		}
		if why == "" {
			continue
		}
		all = false
		if r.Required && r.Target != "" { // without it, the fetch problem is enough
			r.Layers[i].problem(CheckFinalReview, "%s; %s", why, layerReviewAdvice)
		}
	}
	r.Review.CoversHead = all
	return nil
}

// folders are those that may have had b checked out for the review.
func (b *branch) folders() []string {
	var dirs []string
	for _, dir := range []string{b.Worktree, b.RecordedFor} {
		if dir != "" && !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

// covered returns the commits whose history is covered by a review of head, which was
// checked out in dir: head itself, and each of dir's layers that is the same change.
func (r *Repo) covered(ctx context.Context, head agentrun.WorktreeHead, dir string, layers []*branch) ([]string, error) {
	if head.Head == "" || head.Dirty {
		return nil, nil
	}
	if ok, err := gitx.CommitExists(ctx, r.path, head.Head); err != nil || !ok {
		return nil, err
	}
	commits := []string{head.Head}
	for _, b := range layers {
		if r.Target == "" || !slices.Contains(b.folders(), dir) {
			continue
		}
		if same, err := landing.SameChange(ctx, r.path, head.Head, b.head, r.Target); err != nil {
			return nil, err
		} else if same {
			commits = append(commits, b.head)
		}
	}
	return commits, nil
}

// uncovered says why the review doesn't cover b, or returns "" if it does.
func (r *Repo) uncovered(ctx context.Context, rv *agentrun.Review, b *branch, covered map[string][]string) (why string, err error) {
	for _, dir := range b.folders() {
		for _, id := range covered[dir] {
			if ok, err := gitx.IsAncestor(ctx, r.path, b.head, id); err != nil || ok {
				return "", err
			}
		}
		if why != "" {
			continue
		}
		head, known := rv.Heads[dir]
		switch {
		case !known:
			why = fmt.Sprintf("mh doesn't know which commit of %s the final review %s covered", dir, rv.Out)
		case head.Dirty:
			why = fmt.Sprintf("%s had uncommitted changes when the final review %s started", dir, rv.Out)
		case covered[dir] == nil:
			why = fmt.Sprintf("the final review %s covered %s in %s, which is gone", rv.Out, short(head.Head), dir)
		default:
			why = fmt.Sprintf("the final review %s covered %s in %s, which doesn't have all of %s", rv.Out, short(head.Head), dir, b.Name)
			if b.Shared || b.Worktree == "" {
				why += "; for layers that share a worktree, the top one has to be checked out"
			}
		}
	}
	return why, nil
}
