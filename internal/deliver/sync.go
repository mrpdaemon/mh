package deliver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/status"
	"github.com/mrpdaemon/mh/internal/task"
)

// Values of SyncedBranch.Result.
const (
	SyncCurrent = "current" // at the target: origin/<branch>, or its merged PR's head if that's gone
	SyncAhead   = "ahead"   // has the target and more
	SyncMoved   = "moved"   // to the target
	SyncNone    = "none"    // no PR to follow
	SyncRefused = "refused"
)

const nothingMoved = "(no branch was moved)"

// SyncReport is the outcome of Sync.
type SyncReport struct {
	Task     string          `json:"task"`
	Branches []*SyncedBranch `json:"branches"`
	Warnings []string        `json:"warnings"`
}

// SyncedBranch is what Sync did with one branch.
type SyncedBranch struct {
	Repo     string    `json:"repo"`
	Branch   string    `json:"branch"`
	Worktree string    `json:"worktree"` // the task's folder that has it checked out, or ""
	Result   string    `json:"result"`
	From     string    `json:"from"` // the commits of a move
	To       string    `json:"to"`
	PR       *SyncedPR `json:"pr"`
	Reason   string    `json:"reason"` // for refused and none
	// Commits are those that no known state of the remote had, oldest first, if that's why it's
	// refused. Command puts them on the target; it's "" if they aren't a simple run on top of
	// a commit that was, or if they're from a rewrite of the target.
	Commits []gitx.Commit `json:"commits"`
	Command string        `json:"command"`
	Note    string        `json:"note"` // what else to know about its PR

	rewritten bool // refused since it was rewritten here and not pushed
}

// SyncedPR is the PR that stands for a branch.
type SyncedPR struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	State  string `json:"state"`
	Head   string `json:"head"`
}

// Refused counts the branches that were.
func (r *SyncReport) Refused() (n int) {
	for _, b := range r.Branches {
		if b.Result == SyncRefused {
			n++
		}
	}
	return n
}

// Sync moves each branch of the task that has a pull request to origin/<branch>, or to the
// head of its merged pull request if that branch is gone, in the named repos or in all that
// are delivered by pull request on GitHub. It refuses if that would leave a commit behind
// that isn't known to have been replaced there. It asks GitHub once for all of them. An error
// with a report came after some branches were dealt with.
func Sync(ctx context.Context, c *config.Config, e *task.Entry, repos []string) (*SyncReport, error) {
	if e.Err != nil {
		return nil, e.Err
	}
	if e.File == nil {
		return nil, fmt.Errorf("%s isn't managed by mh (no %s/%s); adopt it with mh task new", e.Dir, task.MetaDir, task.FileName)
	}
	rep := &SyncReport{Task: e.FullName(), Branches: []*SyncedBranch{}, Warnings: []string{}}
	started := false
	err := fsx.WithLock(filepath.Join(e.Dir, task.MetaDir, task.LockName), func() error {
		f, err := task.Load(e.Dir)
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s was archived or deleted meanwhile", e.FullName())
		} else if err != nil {
			return err
		}
		all, err := prepareSync(ctx, c, &task.Entry{Name: e.Name, Dir: e.Dir, File: f}, repos, rep)
		if err != nil {
			return err
		}
		started = true
		for _, r := range all {
			for _, b := range r.branches {
				if !b.Exists {
					continue
				}
				s := r.sync(ctx, b)
				rep.Branches = append(rep.Branches, s)
				if s.Result == SyncMoved {
					if err := task.LogEvent(e.Dir, rep.Task, events.BranchMoved, events.BranchMovedData{
						Repo: s.Repo, Branch: s.Branch, From: s.From, To: s.To, Number: s.PR.Number}); err != nil {
						rep.Warnings = append(rep.Warnings, err.Error())
					}
				}
				if err := ctx.Err(); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil && !started {
		return nil, fmt.Errorf("%w %s", err, nothingMoved)
	}
	return rep, err
}

// syncRepo is one repo of the task whose branches follow their PRs.
type syncRepo struct {
	name, main, def string
	taskDir         string
	branches        []task.TaskBranch
	tracked         map[string][]string // commits that git knows origin/<branch> was at before the fetch
	onOrigin        map[string]bool     // the branches on origin, as of the fetch; nil if that failed
	prs             *status.LockedLookup
}

// prepareSync does everything that comes before the first move: it collects the known heads,
// asks GitHub, and fetches, in this order.
func prepareSync(ctx context.Context, c *config.Config, e *task.Entry, only []string, rep *SyncReport) ([]*syncRepo, error) {
	in := task.Describe(ctx, c, e)
	names, err := syncedRepos(c, in, only)
	if err != nil {
		return nil, err
	}
	warn := func(repo string, err error) {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: %v", repo, err))
	}
	var all []*syncRepo
	for _, name := range names {
		rc := c.Repos[name]
		r := &syncRepo{name: name, main: rc.Path, taskDir: e.Dir, tracked: map[string][]string{}}
		r.def = gitx.DefaultBranch(ctx, r.main, rc.DefaultBranch)
		if r.branches, err = task.BranchesIn(ctx, c, e.Dir, e.File, name, r.main); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		for _, b := range r.branches {
			heads, err := remoteHeads(ctx, r.main, b.Name)
			if err != nil {
				warn(name, fmt.Errorf("can't read where origin/%s was: %w", b.Name, err))
			}
			r.tracked[b.Name] = heads
		}
		all = append(all, r)
	}
	if len(all) == 0 {
		return nil, ctx.Err()
	}
	prs, err := status.LookUpLocked(ctx, c, in)
	if err != nil {
		return nil, err
	}
	rep.Warnings = append(rep.Warnings, prs.Warnings...)
	for _, r := range all {
		r.prs = prs
		if err := r.fetch(ctx); err != nil {
			warn(r.name, err)
		}
	}
	return all, ctx.Err()
}

// syncedRepos returns the task's repos that Sync covers, or those of them in only.
func syncedRepos(c *config.Config, in *task.Info, only []string) (names []string, err error) {
	var all []string
	for _, w := range in.Worktrees {
		all = append(all, w.Repo)
	}
	for _, b := range in.Branches {
		all = append(all, in.RepoOf(b))
	}
	for _, name := range only {
		if !slices.Contains(all, name) {
			return nil, fmt.Errorf("%s has no worktree of repo %s; check the name with mh task status", in.Name, name)
		}
		if !task.FollowsPRs(c.Repos[name]) {
			return nil, fmt.Errorf("repo %s isn't delivered by pull request on GitHub, so its branches have none to follow", name)
		}
	}
	if len(only) > 0 {
		all = only
	}
	for _, name := range all {
		if task.FollowsPRs(c.Repos[name]) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names, nil
}

// remoteHeads returns the commits that origin/<branch> is and was at, as far as git knows.
func remoteHeads(ctx context.Context, main, branch string) (heads []string, err error) {
	_, remote, err := gitx.BranchExists(ctx, main, branch)
	if err != nil || !remote {
		return nil, err
	}
	head, err := gitx.RevParse(ctx, main, "refs/remotes/origin/"+branch)
	if err != nil {
		return nil, err
	}
	log, err := gitx.RemoteReflog(ctx, main, branch)
	heads = []string{head}
	for _, e := range log {
		heads = append(heads, e.SHA)
	}
	return heads, err
}

var fullCommitID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// existing returns the commits among ids that the repo has, each once.
func existing(ctx context.Context, main string, ids []string) (found []string, err error) {
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] || !fullCommitID.MatchString(id) {
			continue
		}
		seen[id] = true
		has, err := gitx.CommitExists(ctx, main, id)
		if err != nil {
			return nil, err
		}
		if has {
			found = append(found, id)
		}
	}
	return found, nil
}

// fetch updates origin/<default> and the origin/<branch> of those that exist on origin.
func (r *syncRepo) fetch(ctx context.Context) error {
	on, err := gitx.RemoteHeads(ctx, r.main)
	if err != nil {
		return err
	}
	var names []string
	add := func(name string) {
		if on[name] && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	add(r.def)
	for _, b := range r.branches {
		add(b.Name)
	}
	if len(names) > 0 {
		if err := gitx.FetchBranches(ctx, r.main, names...); err != nil {
			return err
		}
	}
	r.onOrigin = on
	return nil
}

func (r *syncRepo) sync(ctx context.Context, b task.TaskBranch) *SyncedBranch {
	s := &SyncedBranch{Repo: r.name, Branch: b.Name, Worktree: b.Worktree, Commits: []gitx.Commit{}}
	if err := r.follow(ctx, b, s); err != nil {
		s.Result, s.Reason = SyncRefused, err.Error()
	}
	return s
}

// follow decides about one branch and moves it if it should. With an error, the branch is
// where it was.
func (r *syncRepo) follow(ctx context.Context, b task.TaskBranch, s *SyncedBranch) error {
	pr, ok, err := r.prs.PR(r.name, b.Name)
	if err != nil {
		return err
	}
	if !ok {
		s.Result, s.Reason = SyncNone, "no pull request"
		return nil
	}
	s.PR = &SyncedPR{Number: pr.Number, URL: pr.URL, State: pr.State, Head: pr.Head}
	if pr.State == github.Closed {
		s.Result, s.Reason = SyncNone, "its pull request is closed"
		return nil
	}

	// GitHub can lag behind a push, and the PR can be an older one of the same name, so the
	// branch on origin counts more than the PR's head.
	target := pr.Head
	switch {
	case r.onOrigin == nil: // decide goes no further than a fast-forward then
	case r.onOrigin[b.Name]:
		if target, err = gitx.RevParse(ctx, r.main, "refs/remotes/origin/"+b.Name); err != nil {
			return err
		}
	case pr.State == github.Open:
		return fmt.Errorf("pull request #%d is open, but origin has no branch %s", pr.Number, b.Name)
	}
	if err := github.FetchHead(ctx, r.main, pr.Number, pr.Head); err != nil && target == pr.Head {
		return fmt.Errorf("can't get the head of pull request #%d: %w", pr.Number, err)
	}
	waits, err := r.waitsForRebase(ctx, b, pr, target)
	if err != nil {
		return err
	}
	onTop := false // of a merged PR, as after a push that came too late for it
	if pr.State == github.Merged {
		if onTop, err = r.has(ctx, target, pr.Head); err != nil {
			return err
		}
	}
	otherHead := ""
	if target != pr.Head && !onTop {
		otherHead = fmt.Sprintf("the head of pull request #%d isn't what's on origin/%s: GitHub hasn't caught up with a push or with its own rebase, or it's an older pull request of the same name", pr.Number, b.Name)
	}
	s.Note = joinNotes(waits, otherHead)

	tip, err := gitx.RevParse(ctx, r.main, "refs/heads/"+b.Name)
	if err != nil {
		return err
	}
	s.Result, err = r.decide(ctx, b, tip, target, pr, s)
	if s.rewritten {
		s.Note = otherHead // the restack that the other note asks for may be what isn't pushed
	}
	if err != nil {
		return err
	}
	at := tip
	if s.Result == SyncMoved {
		at = target
	}
	late, err := r.sinceMerge(ctx, pr, at)
	if err != nil {
		return err
	}
	if s.Result == SyncMoved {
		if err := r.move(ctx, b.Name, tip, target); err != nil {
			return err
		}
		s.From, s.To = tip, target
	}
	s.Note = joinNotes(s.Note, late)
	return nil
}

func joinNotes(notes ...string) string {
	return strings.Join(slices.DeleteFunc(notes, func(n string) bool { return n == "" }), "; ")
}

// sinceMerge says that commit at, where the branch is, has commits on top of the head of its
// merged PR that aren't on the default branch either, or returns "".
func (r *syncRepo) sinceMerge(ctx context.Context, pr github.PR, at string) (string, error) {
	if pr.State != github.Merged {
		return "", nil
	}
	if on, err := r.has(ctx, at, pr.Head); err != nil || !on {
		return "", err
	}
	in := []string{pr.Head}
	if _, has, err := gitx.BranchExists(ctx, r.main, r.def); err != nil {
		return "", err
	} else if has {
		in = append(in, "refs/remotes/origin/"+r.def)
	}
	if n, err := gitx.CountMissing(ctx, r.main, at, in...); err != nil || n == 0 {
		return "", err
	}
	return fmt.Sprintf("pull request #%d is merged and takes no more commits, so what the branch has on top of its head %s needs a new pull request, not a push", pr.Number, short(pr.Head)), nil
}

// decide compares the branch's tip with the target, only by commit IDs.
func (r *syncRepo) decide(ctx context.Context, b task.TaskBranch, tip, target string, pr github.PR, s *SyncedBranch) (string, error) {
	if tip == target {
		return SyncCurrent, nil
	}
	if in, err := gitx.IsAncestor(ctx, r.main, target, tip); err != nil {
		return "", err
	} else if in {
		return SyncAhead, nil
	}
	var def []string
	if _, has, err := gitx.BranchExists(ctx, r.main, r.def); err != nil {
		return "", err
	} else if has {
		def = []string{"refs/remotes/origin/" + r.def}
	}
	own, err := gitx.Missing(ctx, r.main, tip, def...)
	if err != nil {
		return "", err
	}
	const landed = "it has no commits that aren't in origin/"
	if pr.State == github.Merged && target == pr.Head && r.onOrigin != nil {
		if len(own) == 0 {
			s.Reason = landed + r.def
			return SyncNone, nil
		}
		if after, err := r.has(ctx, tip, pr.MergeCommit); err != nil {
			return "", err
		} else if after {
			s.Reason = fmt.Sprintf("it was begun after pull request #%d was merged", pr.Number)
			return SyncNone, nil
		}
	}
	if in, err := gitx.IsAncestor(ctx, r.main, tip, target); err != nil {
		return "", err
	} else if in {
		return SyncMoved, nil
	}
	if r.onOrigin == nil {
		return "", errors.New("origin couldn't be fetched, so mh can't tell what's on the branch there")
	}
	if len(own) == 0 {
		s.Reason = landed + r.def
		return SyncNone, nil
	}

	// What's on origin has replaced whatever was there before. If the branch is gone, it may
	// have had commits after the merge, so only what's known to be the PR's own counts.
	known, where := r.prs.Heads(r.name, pr.Number), fmt.Sprintf("in pull request #%d", pr.Number)
	if r.onOrigin[b.Name] {
		known, where = slices.Concat(r.tracked[b.Name], known), "on origin/"+b.Name
	}
	if known, err = existing(ctx, r.main, known); err != nil {
		return "", err
	}
	remote := append([]string{target}, known...)
	missing, err := gitx.Missing(ctx, r.main, tip, remote...)
	if err != nil {
		return "", err
	}
	if len(missing) == 0 {
		return SyncMoved, nil
	}
	if s.Commits, err = gitx.Missing(ctx, r.main, tip, append(remote, def...)...); err != nil {
		return "", err
	}
	n := len(s.Commits)
	if def == nil { // own has the whole history then, so a commit in both says nothing
		return "", fmt.Errorf("mh can't tell which commits are the branch's own, since there's no origin/%s; check default_branch of repo %s", r.def, r.name)
	}
	rewritten, err := r.wasAt(ctx, b.Name, target)
	if err != nil {
		return "", err
	}
	// A push does nothing for a pull request that was merged as the target.
	if rewritten && r.onOrigin[b.Name] && (pr.State != github.Merged || target != pr.Head) {
		s.rewritten = true
		return "", fmt.Errorf("it was rewritten here since it was at origin's commit %s, and that isn't pushed; if the local version is the right one, run %s",
			short(target), runner.Quote([]string{"git", "push", "--force-with-lease", "--force-if-includes", "origin", b.Name}))
	}
	if n == len(own) {
		if n == 1 {
			return "", fmt.Errorf("mh can't tell whether its commit was in pull request #%d", pr.Number)
		}
		return "", fmt.Errorf("mh can't tell whether its %d commits were in pull request #%d", n, pr.Number)
	}
	// With commits of the default branch among them, a rebase would replay those too. After a
	// rewrite, it would put them on top of the ones that they replace.
	if base := runBase(tip, missing); base != "" && len(missing) == n && !rewritten {
		s.Command = runner.Quote([]string{"git", "rebase", "--onto", target, base, b.Name})
	}
	count := "1 commit was"
	if n > 1 {
		count = fmt.Sprintf("%d commits were", n)
	}
	return "", fmt.Errorf("%s never %s, as far as mh knows", count, where)
}

// wasAt reports whether the local branch pointed at commit id before, as far as git knows.
func (r *syncRepo) wasAt(ctx context.Context, branch, id string) (bool, error) {
	log, err := gitx.Reflog(ctx, r.main, branch)
	return slices.ContainsFunc(log, func(e gitx.ReflogEntry) bool { return e.SHA == id }), err
}

// has reports whether commit id, which the repo may lack, is in the history of rev, which it has.
func (r *syncRepo) has(ctx context.Context, rev, id string) (bool, error) {
	if !fullCommitID.MatchString(id) {
		return false, nil
	}
	if exists, err := gitx.CommitExists(ctx, r.main, id); err != nil || !exists {
		return false, err
	}
	return gitx.IsAncestor(ctx, r.main, id, rev)
}

// runBase returns the commit under commits if they're a simple run that ends at tip, without
// merges, or else "".
func runBase(tip string, commits []gitx.Commit) string {
	parents := map[string][]string{}
	for _, c := range commits {
		parents[c.SHA] = c.Parents
	}
	at := tip
	for len(parents) > 0 {
		p := parents[at]
		if len(p) != 1 {
			return ""
		}
		delete(parents, at)
		at = p[0]
	}
	return at
}

// move points the branch at commit to, together with the worktree that has it checked out.
func (r *syncRepo) move(ctx context.Context, branch, from, to string) error {
	users, err := r.users(ctx, branch)
	if err != nil {
		return fmt.Errorf("can't tell whether a worktree uses the branch: %w", err)
	}
	unmoved := func(at string, err error) error {
		if err == nil && at != from {
			err = fmt.Errorf("the branch moved from %s to %s meanwhile; run this again", short(from), short(at))
		}
		return err
	}
	if len(users) == 0 {
		if err := unmoved(gitx.RevParse(ctx, r.main, "refs/heads/"+branch)); err != nil {
			return err
		}
		return gitx.MoveBranch(ctx, r.main, branch, from, to, "mh task sync: following its pull request")
	}
	dir, path, err := r.ownWorktree(users)
	if err != nil {
		return err
	}
	unlock, err := task.LockOutBuilders(r.taskDir, dir)
	if err != nil {
		return err
	}
	defer unlock()
	gitDir, err := gitx.GitDir(ctx, path)
	if err != nil {
		return err
	}
	if op, err := gitx.Operation(gitDir); err != nil {
		return err
	} else if op != "" {
		return fmt.Errorf("%s has an unfinished %s; finish or abort it first", dir, op)
	}
	if changed, _, err := gitx.WorktreeFiles(ctx, path); err != nil {
		return err
	} else if len(changed) > 0 {
		return fmt.Errorf("%s has uncommitted changes or untracked files; commit or remove them first", dir)
	}
	if current, err := gitx.CurrentBranch(ctx, path); err != nil {
		return err
	} else if current != branch {
		return fmt.Errorf("something else was checked out in %s meanwhile; run this again", dir)
	}
	if err := unmoved(gitx.Head(ctx, path)); err != nil {
		return err
	}
	return gitx.ResetKeep(ctx, path, to)
}

// users returns the worktrees that have the branch checked out, or that will go back to it
// once a rebase or bisect there is done.
func (r *syncRepo) users(ctx context.Context, branch string) (paths []string, err error) {
	list, err := gitx.WorktreeList(ctx, r.main)
	if err != nil {
		return nil, err
	}
	dirs, errs := gitx.AdminDirs(ctx, r.main, list)
	for i, g := range list {
		used := []string{g.Branch}
		if dirs[i] == "" {
			errs = append(errs, fmt.Errorf("mh can't find git's record of %s", g.Path))
		} else if used, err = gitx.BranchesInUse(dirs[i], g.Branch); err != nil {
			errs = append(errs, err)
		}
		if slices.Contains(used, branch) {
			paths = append(paths, g.Path)
		}
	}
	return paths, errors.Join(errs...)
}

// ownWorktree returns the task's folder that is the only one of users.
func (r *syncRepo) ownWorktree(users []string) (dir, path string, err error) {
	if len(users) > 1 {
		return "", "", fmt.Errorf("several worktrees use the branch: %s", strings.Join(users, ", "))
	}
	dirs, err := task.WorktreeDirs(r.taskDir)
	if err != nil {
		return "", "", err
	}
	for _, d := range dirs {
		path := filepath.Join(r.taskDir, d)
		if gitx.RealPath(path) == gitx.RealPath(users[0]) {
			return d, path, nil
		}
	}
	if _, err := os.Lstat(users[0]); errors.Is(err, fs.ErrNotExist) {
		return "", "", fmt.Errorf("git still has it checked out in %s, which is gone; git worktree prune makes git forget that", users[0])
	}
	return "", "", fmt.Errorf("it's checked out in %s, outside the task", users[0])
}

// waitsForRebase says that the PR below pr is merged, and commit at, where pr's branch is on
// the remote, doesn't have the merge yet, or returns "".
func (r *syncRepo) waitsForRebase(ctx context.Context, b task.TaskBranch, pr github.PR, at string) (string, error) {
	if pr.State != github.Open {
		return "", nil
	}
	below, ok := r.below(b, pr)
	if !ok || below.State != github.Merged || below.MergeCommit == "" {
		return "", nil
	}
	if has, err := r.has(ctx, at, below.MergeCommit); err != nil || has {
		return "", err
	}
	then := "restack this branch"
	if pr.Stack != nil {
		then = "GitHub usually rebases it within seconds, so run this again, and restack this branch if it still says so after a minute"
	}
	return fmt.Sprintf("pull request #%d, the one below, is merged, but #%d doesn't have that merge yet; %s", below.Number, pr.Number, then), nil
}

// below finds the PR under pr among those of the task's branches: the one below in GitHub's
// stack, else that of the base branch, else that of the branch b was started from. GitHub
// changes the base when the PR below is merged, before it rebases the head.
func (r *syncRepo) below(b task.TaskBranch, pr github.PR) (github.PR, bool) {
	var others []github.PR
	for _, o := range r.branches {
		if other, ok, err := r.prs.PR(r.name, o.Name); err == nil && ok && o.Name != b.Name {
			others = append(others, other)
		}
	}
	started := strings.TrimPrefix(strings.TrimPrefix(b.Base, "refs/heads/"), "origin/")
	for _, is := range []func(github.PR) bool{
		func(o github.PR) bool {
			return pr.Stack != nil && o.Stack != nil && o.Stack.Number == pr.Stack.Number && o.Stack.Position == pr.Stack.Position-1
		},
		func(o github.PR) bool { return o.Branch == pr.Base },
		func(o github.PR) bool { return o.Branch == started },
	} {
		if i := slices.IndexFunc(others, is); i >= 0 {
			return others[i], true
		}
	}
	return github.PR{}, false
}
