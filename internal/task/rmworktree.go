package task

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/repo"
)

// RemoveWorktreeOptions are the settings of RemoveWorktree.
type RemoveWorktreeOptions struct {
	Force bool    // go ahead even if commits would be lost, but not despite any other problem
	Cwd   string  // the command's working directory, which mustn't be in the worktree
	PRs   FindPRs // nil: pull requests don't count
}

// RemovedWorktree is what RemoveWorktree did.
type RemovedWorktree struct {
	Dir  string `json:"dir"`
	Repo string `json:"repo"`
	// Branches are the deleted ones, with the commits they were at.
	Branches []events.DeletedBranch `json:"branches"`
	// DetachedHead is the commit the worktree was at, if it had no branch checked out.
	DetachedHead string `json:"detached_head,omitempty"`
	// Autostash is the commit with the changes that an unfinished rebase had set
	// aside, if the folder was already gone. git stash apply brings them back.
	Autostash string `json:"autostash,omitempty"`
	// Ignored are the files that git ignored, relative to the worktree. A folder
	// that is ignored as a whole is one path.
	Ignored []string `json:"ignored"`
	// Forced means that something would be lost, and Force was set.
	Forced bool `json:"forced"`
	// Tracker is the task's without the worktree.
	Tracker TrackerChoice `json:"tracker"`

	TrackerChanged bool `json:"-"`

	FolderGone bool     `json:"-"` // before the command ran
	Partial    bool     `json:"-"` // git dropped its record, but part of the folder is left
	Notes      []string `json:"-"` // branches kept on purpose
	Warnings   []string `json:"-"`
}

const nothingChanged = "(nothing was changed)"

// BuilderLockPath is the lock file that mh agent run holds while a builder works
// in the task's worktree dir.
func BuilderLockPath(taskDir, dir string) string {
	return filepath.Join(taskDir, MetaDir, "runs", "worktree-"+dir+".lock")
}

// RemoveWorktree takes the extra worktree dir out of a managed task: its folder,
// its branches and its record. It refuses if that would lose work. With an error,
// the result is nil unless something was removed before it.
func RemoveWorktree(ctx context.Context, c *config.Config, e *Entry, dir string, o RemoveWorktreeOptions) (*RemovedWorktree, error) {
	if err := requireManaged(e); err != nil {
		return nil, err
	}
	var res *RemovedWorktree
	err := withLock(e.Dir, func() error {
		f, err := Load(e.Dir)
		if err != nil {
			return err
		}
		res, err = removeWorktree(ctx, c, e.Dir, f, dir, o)
		return err
	})
	return res, err
}

func removeWorktree(ctx context.Context, c *config.Config, taskDir string, f *File, dir string, o RemoveWorktreeOptions) (*RemovedWorktree, error) {
	i := slices.IndexFunc(f.Worktrees, func(w Worktree) bool { return w.Dir == dir })
	if i < 0 || !isFolderName(dir) {
		return nil, fmt.Errorf("%q isn't a worktree the task records %s", dir, nothingChanged)
	}
	rec := f.Worktrees[i]
	if !f.Extra(rec) {
		return nil, fmt.Errorf("%s is the task's worktree for %s; mh task archive removes it %s", dir, rec.Repo, nothingChanged)
	}
	landings, err := landing.Load(taskDir)
	if err != nil {
		return nil, fmt.Errorf("can't tell whether something landed from %s: %w %s", dir, err, nothingChanged)
	}
	if slices.ContainsFunc(landings, func(l landing.Record) bool { return l.Worktree == dir }) {
		return nil, fmt.Errorf("work landed from %s, and mh needs its branch's history to tell what landed; mh task archive removes it %s", dir, nothingChanged)
	}
	unlock, err := lockUnused(taskDir, dir, o.Cwd)
	if err != nil {
		return nil, fmt.Errorf("%w %s", err, nothingChanged)
	}
	defer unlock()

	r := &removal{w: &tearWorktree{dir: dir, path: filepath.Join(taskDir, dir), repo: rec.Repo, recorded: rec.Branch},
		res: &RemovedWorktree{Dir: dir, Repo: rec.Repo, Branches: []events.DeletedBranch{}, Ignored: []string{}}}
	if err := r.locate(ctx, c, rec); err != nil {
		return nil, fmt.Errorf("%s: %w %s", dir, err, nothingChanged)
	}
	if err := r.checkClean(ctx); err != nil {
		return nil, fmt.Errorf("%s: %w %s", dir, err, nothingChanged)
	}
	if err := r.checkRecord(ctx); err != nil {
		return nil, fmt.Errorf("%s: %w %s", dir, err, nothingChanged)
	}
	if err := r.findTips(ctx, c, f); err != nil {
		return nil, fmt.Errorf("%s: %w %s", dir, err, nothingChanged)
	}
	if o.PRs != nil {
		r.prs = o.PRs(PRQuery{Main: r.w.main, Branches: r.branches,
			Warn: func(msg string) { r.res.Warnings = append(r.res.Warnings, r.w.repo+": "+msg) }})
	}
	if err := r.checkKept(ctx, landings, o.Force); err != nil {
		return nil, err
	}
	if err := r.checkUnmoved(ctx); err != nil {
		return nil, fmt.Errorf("%s: %w %s", dir, err, nothingChanged)
	}

	changed, err := r.remove(ctx)
	if err == nil {
		before := TrackerOf(c, f)
		f.Worktrees = slices.DeleteFunc(f.Worktrees, func(w Worktree) bool { return w.Dir == dir })
		r.res.Tracker = TrackerOf(c, f)
		r.res.TrackerChanged = before.differs(r.res.Tracker)
		err = Save(taskDir, f)
	}
	if err != nil {
		fix := "fix this"
		if r.res.Partial {
			fix = "delete the rest of the folder"
		}
		err = fmt.Errorf("%s: %w\nthe task still records the worktree; %s and run the command again", dir, err, fix)
		if !changed {
			return nil, err
		}
		return r.res, err
	}
	logWarning(&r.res.Warnings, taskDir, f.FullName, events.WorktreeRemoved, events.WorktreeRemovedData{
		Dir: dir, Repo: rec.Repo, Branch: rec.Branch, Branches: r.res.Branches, DetachedHead: r.res.DetachedHead,
		Autostash: r.res.Autostash, Forced: r.res.Forced})
	return r.res, nil
}

// lockUnused checks that no builder process and not the command itself is in the
// worktree, and keeps builders out until unlock.
func lockUnused(taskDir, dir, cwd string) (unlock func(), err error) {
	if cwd != "" && Within(filepath.Join(taskDir, dir), cwd) {
		return nil, fmt.Errorf("the current directory is inside %s; run this from the task folder", dir)
	}
	return LockOutBuilders(taskDir, dir)
}

// LockOutBuilders checks that no builder process is in the worktree, and keeps builders
// out until unlock.
func LockOutBuilders(taskDir, dir string) (unlock func(), err error) {
	path := BuilderLockPath(taskDir, dir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	lock, ok, err := fsx.TryLock(path)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("a builder is running in %s; wait for it to end", dir)
	}
	return func() { _ = lock.Close() }, nil
}

// removal is one worktree on its way out.
type removal struct {
	w        *tearWorktree
	inGit    bool         // git has a record of it
	def      string       // the repo's default branch
	branches []string     // the task's branches in the repo, also those that are gone
	others   []string     // those that exist and stay, since the task records them for another worktree
	tips     []leavingTip // go with the worktree
	fetched  bool
	prs      landing.PRs // may be nil
	res      *RemovedWorktree
}

// leavingTip is a commit that only the worktree or a branch leaving with it may have.
type leavingTip struct {
	branch string // "" for a detached HEAD
	sha    string
}

func (t leavingTip) String() string {
	if t.branch == "" {
		return "detached HEAD"
	}
	return "branch " + t.branch
}

// locate finds the worktree's main checkout, and whether its folder still exists.
func (r *removal) locate(ctx context.Context, c *config.Config, rec Worktree) error {
	w := r.w
	_, err := os.Lstat(w.path)
	if errors.Is(err, fs.ErrNotExist) {
		cfg := c.Repos[rec.Repo]
		if cfg == nil {
			return fmt.Errorf("its folder is gone and repo %s isn't configured, so branch %s can't be checked; add the repo with mh repo add first", rec.Repo, rec.Branch)
		}
		w.main, r.res.FolderGone = cfg.Path, true
		return nil
	}
	if err != nil {
		return err
	}
	if fi, err := os.Lstat(filepath.Join(w.path, ".git")); err != nil || !fi.Mode().IsRegular() {
		return errors.New("isn't a git worktree; if it's what is left of one, delete the folder and run the command again")
	}
	common, err := gitx.CommonDir(ctx, w.path)
	if err != nil {
		return fmt.Errorf("can't find its repo; if it's what is left of a worktree, delete the folder and run the command again: %w", err)
	}
	w.main, w.isTree = filepath.Dir(common), true
	if name, ok := repo.ByPath(c, w.main); ok {
		w.repo = name
	}
	return nil
}

// checkClean refuses uncommitted changes, and notes the ignored files.
func (r *removal) checkClean(ctx context.Context) error {
	if !r.w.isTree {
		return nil
	}
	changed, ignored, err := gitx.WorktreeFiles(ctx, r.w.path)
	if err != nil {
		return err
	}
	if len(changed) > 0 {
		const most = 5
		var names []string
		for _, name := range changed[:min(most, len(changed))] {
			if strings.ContainsFunc(name, unicode.IsControl) {
				name = strconv.Quote(name)
			}
			names = append(names, name)
		}
		list := strings.Join(names, ", ")
		if more := len(changed) - most; more > 0 {
			list += fmt.Sprintf(" and %d more", more)
		}
		return fmt.Errorf("uncommitted changes or untracked files: %s; commit or remove them first", list)
	}
	r.res.Ignored = append(r.res.Ignored, ignored...)
	return nil
}

// gitRecord finds git's record of the worktree and the folder that has it, which
// is "" if there's none. The error may then be about any record of the repo.
func (r *removal) gitRecord(ctx context.Context) (rec gitx.Worktree, adminDir string, err error) {
	list, err := gitx.WorktreeList(ctx, r.w.main)
	if err != nil {
		return rec, "", err
	}
	dirs, errs := gitx.AdminDirs(ctx, r.w.main, list)
	i := slices.IndexFunc(list, func(o gitx.Worktree) bool { return samePath(o.Path, r.w.path) })
	if i < 0 || dirs[i] == "" {
		return rec, "", errors.Join(errs...)
	}
	return list[i], dirs[i], nil
}

// checkRecord looks for what only git's record of the worktree leads to: changes
// that a rebase set aside and, for a missing folder, a detached HEAD.
func (r *removal) checkRecord(ctx context.Context) error {
	rec, adminDir, err := r.gitRecord(ctx)
	if err != nil {
		return err
	}
	if adminDir == "" {
		if r.w.isTree {
			return fmt.Errorf("%s has no record of this worktree", r.w.main)
		}
		return nil
	}
	r.inGit = true
	stash, err := gitx.Autostash(adminDir)
	if err != nil {
		return err
	}
	if r.w.isTree {
		if stash != "" {
			return errors.New("an unfinished rebase has set uncommitted changes aside; finish or abort it first")
		}
		return nil
	}
	r.res.Autostash = stash
	if rec.Detached {
		r.res.DetachedHead = rec.Head
	}
	return nil
}

// findTips lists what would go with the worktree, and the task's other branches in
// its repo, which stay.
func (r *removal) findTips(ctx context.Context, c *config.Config, f *File) error {
	w := r.w
	w.syncs = FollowsPRs(c.Repos[w.repo])
	configured := ""
	if cfg := c.Repos[w.repo]; cfg != nil && samePath(cfg.Path, w.main) {
		configured = cfg.DefaultBranch
	}
	r.def = gitx.DefaultBranch(ctx, w.main, configured)
	notes := &TeardownResult{}
	listLeaving(ctx, w, []*tearWorktree{w}, r.def, notes)
	if len(w.problems) > 0 {
		return errors.New(strings.TrimPrefix(w.problems[0], w.dir+": "))
	}
	r.res.Notes = notes.Notes
	r.branches = branchesIn([]*tearWorktree{w}, w.main)

	// Without w's own record, since another one for the same branch keeps it. One that's
	// only checked out doesn't, but it can be the one with the PR.
	rest := *f
	rest.Worktrees = slices.DeleteFunc(slices.Clone(f.Worktrees), func(o Worktree) bool { return o.Dir == w.dir })
	others, err := BranchesIn(ctx, c, filepath.Dir(w.path), &rest, w.repo, w.main)
	if err != nil {
		return err
	}
	for _, o := range others {
		r.branches = distinct(append(r.branches, o.Name))
		if o.RecordedFor == "" || !o.Exists {
			continue
		}
		r.others = append(r.others, o.Name)
		if i := slices.Index(w.leaving, o.Name); i >= 0 {
			w.leaving = slices.Delete(w.leaving, i, i+1)
			r.res.Notes = append(r.res.Notes, fmt.Sprintf("%s: keeping branch %s, which the task records for %s", w.dir, o.Name, o.RecordedFor))
		}
	}

	if w.isTree && w.current == "" {
		head, err := gitx.Head(ctx, w.path)
		if err != nil {
			return err
		}
		r.res.DetachedHead = head
	}
	if r.res.DetachedHead != "" {
		r.tips = append(r.tips, leavingTip{sha: r.res.DetachedHead})
	}
	for _, b := range w.leaving {
		local, _, err := gitx.BranchExists(ctx, w.main, b)
		if err != nil {
			return err
		}
		if !local { // checked out, but without a commit
			continue
		}
		sha, err := gitx.RevParse(ctx, w.main, "refs/heads/"+b)
		if err != nil {
			return err
		}
		r.tips = append(r.tips, leavingTip{branch: b, sha: sha})
	}
	return nil
}

// checkKept refuses if a tip isn't kept by another branch of the task, landed or
// pushed, or if there are changes that a rebase set aside, unless force is set.
func (r *removal) checkKept(ctx context.Context, landings []landing.Record, force bool) error {
	var lost []string
	for _, t := range r.tips {
		why, err := r.lost(ctx, t, landing.ForRepo(landings, r.w.repo))
		if err != nil {
			why = fmt.Sprintf("can't tell whether the commits of %s are kept elsewhere: %v", t, err)
		}
		if why != "" {
			lost = append(lost, why)
		}
	}
	if r.res.Autostash != "" {
		lost = append(lost, fmt.Sprintf("only git's record of the worktree has commit %s, the changes that an unfinished rebase set aside", r.res.Autostash))
	}
	if len(lost) == 0 {
		return nil
	}
	if force {
		r.res.Forced = true
		return nil
	}
	what := "removes the worktree"
	switch branches := slices.DeleteFunc(slices.Clone(r.tips), func(t leavingTip) bool { return t.branch == "" }); len(branches) {
	case 0:
	case 1:
		what += " and deletes the branch"
	default:
		what += " and deletes the branches"
	}
	return fmt.Errorf("%s: %s\nnothing was changed; --force %s anyway",
		r.w.dir, strings.Join(append(lost, r.res.Warnings...), "\n"), what)
}

// lost says which commits would be lost with t, or "" if none would.
func (r *removal) lost(ctx context.Context, t leavingTip, landed []landing.Record) (string, error) {
	main := r.w.main
	var refs []string
	for _, b := range r.others {
		ref := "refs/heads/" + b
		if ok, err := gitx.IsAncestor(ctx, main, t.sha, ref); err != nil || ok {
			return "", err
		}
		refs = append(refs, ref)
	}
	if !r.fetched {
		r.fetched = true
		if err := gitx.Fetch(ctx, main, r.def); err != nil {
			r.res.Warnings = append(r.res.Warnings, fmt.Sprintf("%s: %v; checked against local refs", r.w.repo, err))
		}
	}
	target := "refs/remotes/origin/" + r.def
	refs = append(refs, target)
	pushed := ""
	if t.branch != "" {
		if _, remote, err := gitx.BranchExists(ctx, main, t.branch); err != nil {
			return "", err
		} else if remote {
			pushed = "refs/remotes/origin/" + t.branch
			refs = append(refs, pushed)
		}
	}
	prs := r.prs
	if t.branch == "" {
		prs = nil
	}
	if v, err := landing.Safe(ctx, main, t.sha, pushed, target, landed, prs); err != nil || v != landing.Unique {
		return "", err
	}
	n, err := gitx.CountMissing(ctx, main, t.sha, refs...)
	if err != nil {
		return "", err
	}
	commits, they := fmt.Sprintf("%d commits that aren't", n), "they were"
	if n == 1 {
		commits, they = "1 commit that isn't", "it was"
	}
	why := fmt.Sprintf("%s has %s in another branch of the task, landed or pushed", t, commits)
	if t.branch != "" {
		why += r.w.mergedWithout(ctx, t.branch, t.sha, "origin/"+r.def, prs)
	}
	if b := r.onceIn(ctx, t.sha); b != "" {
		why += fmt.Sprintf("\n%s in %s before it was rewritten", they, b)
	}
	return why, nil
}

// onceIn returns another branch of the task that had the commit at an earlier tip,
// or "" if git's reflogs don't show one. It only informs, so errors don't matter.
func (r *removal) onceIn(ctx context.Context, sha string) string {
	for _, b := range r.others {
		log, err := gitx.Reflog(ctx, r.w.main, b)
		if err != nil || len(log) == 0 {
			continue
		}
		var tips []string
		for _, e := range log {
			tips = append(tips, e.SHA)
		}
		slices.Sort(tips)
		// No commit is missing exactly if one of the tips has them all.
		if n, err := gitx.CountMissing(ctx, r.w.main, sha, slices.Compact(tips)...); err == nil && n == 0 {
			return b
		}
	}
	return ""
}

// checkUnmoved checks that nothing was committed or checked out since findTips.
func (r *removal) checkUnmoved(ctx context.Context) error {
	w := r.w
	if w.isTree {
		current, err := gitx.CurrentBranch(ctx, w.path)
		if err != nil {
			return err
		}
		head := ""
		if current == "" {
			if head, err = gitx.Head(ctx, w.path); err != nil {
				return err
			}
		}
		if current != w.current || head != r.res.DetachedHead {
			return errors.New("something else was checked out during the check; run the command again")
		}
	}
	for _, t := range r.tips {
		if err := t.checkUnmoved(ctx, w.main); err != nil {
			return err
		}
	}
	return nil
}

func (t leavingTip) checkUnmoved(ctx context.Context, main string) error {
	if t.branch == "" {
		return nil
	}
	sha, err := gitx.RevParse(ctx, main, "refs/heads/"+t.branch)
	if err == nil && sha != t.sha {
		err = fmt.Errorf("branch %s moved from %s to %s during the check", t.branch, t.sha, sha)
	}
	return err
}

// remove removes the folder, then the branches, and reports whether anything is gone.
func (r *removal) remove(ctx context.Context) (changed bool, err error) {
	w := r.w
	if r.inGit {
		// If the folder is missing, this drops git's record of it. Not git worktree
		// prune, which drops those of other missing worktrees too.
		err := gitx.WorktreeRemove(ctx, w.main, w.path, false)
		if err == nil {
			err = os.RemoveAll(w.path)
		}
		if err != nil {
			// git can fail halfway, and then drops its record all the same.
			_, adminDir, _ := r.gitRecord(ctx)
			r.res.Partial = adminDir == ""
			return r.res.Partial, err
		}
		changed = true
	}
	for _, t := range r.tips {
		if t.branch == "" {
			continue
		}
		if err := t.checkUnmoved(ctx, w.main); err != nil {
			return changed, err
		}
		if err := gitx.DeleteBranch(ctx, w.main, t.branch); err != nil {
			return changed, err
		}
		changed = true
		r.res.Branches = append(r.res.Branches, events.DeletedBranch{Name: t.branch, SHA: t.sha})
	}
	return changed, nil
}
