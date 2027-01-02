package task

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// Info is a task with live git state, the base of `mh task status`.
type Info struct {
	Name     string     `json:"name"`
	Dir      string     `json:"dir"`
	Managed  bool       `json:"managed"`
	Error    string     `json:"error,omitempty"` // a broken task.toml
	Created  *time.Time `json:"created,omitempty"`
	Type     string     `json:"type,omitempty"` // "" for one that this mh doesn't know
	Playbook string     `json:"playbook,omitempty"`
	Profile  string     `json:"profile,omitempty"`
	// DefaultProfile is the name of the recorded copy's profile.
	DefaultProfile string `json:"default_profile,omitempty"`
	// Roles are the recorded overrides, left out for unmanaged and broken tasks.
	Roles     config.RoleOverrides `json:"roles,omitempty"`
	Issues    []string             `json:"issues"`
	Source    string               `json:"source,omitempty"`
	Tracker   *TrackerChoice       `json:"tracker"` // nil if task.toml can't be read, or the task's type has none
	Worktrees []WorktreeInfo       `json:"worktrees"`
	Branches  []BranchInfo         `json:"branches"` // the [[branches]] records

	// LandingsErr says why the landing records couldn't be read.
	LandingsErr error `json:"-"`
	landings    []landing.Record
	// homeless are the main worktrees of repos that have Branches but no main worktree,
	// neither recorded nor on disk.
	homeless []WorktreeInfo
	// defaults has the default branches that git detected, by main checkout.
	defaults map[string]string
}

// TaskType is the task's type, or nil if this mh doesn't know it.
func (in *Info) TaskType() *tasktype.Type {
	t, _ := tasktype.Get(in.Type)
	return t
}

// WorktreeInfo is one worktree of a task: recorded in task.toml, found on
// disk, or both.
type WorktreeInfo struct {
	Dir           string     `json:"dir"`
	Repo          string     `json:"repo"`
	Path          string     `json:"path"`
	Recorded      bool       `json:"recorded"`
	Branch        string     `json:"branch"` // recorded, else checked out
	Base          string     `json:"base,omitempty"`
	BaseSHA       string     `json:"base_sha,omitempty"`
	Created       *time.Time `json:"created,omitempty"`
	PR            int        `json:"pr,omitempty"`   // the pull request that it's for, which has no Branch recorded
	Head          string     `json:"head,omitempty"` // the recorded commit of that
	Exists        bool       `json:"exists"`
	CurrentBranch string     `json:"current_branch"`
	CurrentHead   string     `json:"current_head,omitempty"` // where HEAD is, in a task whose worktrees are for pull requests
	Dirty         bool       `json:"dirty"`
	Upstream      string     `json:"upstream,omitempty"` // origin/<default>, which ahead and behind count against; "" for a pull request
	Ahead         int        `json:"ahead"`
	Behind        int        `json:"behind"`
	Error         string     `json:"error,omitempty"`
	// Landing is the last recorded landing from this folder, or nil.
	Landing *LandingInfo `json:"landing"`

	main   string // main checkout; "" when unknown
	common string // git's common dir of Path; if it's set, CurrentBranch is known too
	extra  bool   // recorded as an extra worktree
	tree   prTree // for a pull request's
}

// BranchInfo is a recorded branch that shares its repo's main worktree with others.
type BranchInfo struct {
	Repo     string     `json:"repo"`
	Branch   string     `json:"branch"`
	Base     string     `json:"base"`
	BaseSHA  string     `json:"base_sha"`
	Created  *time.Time `json:"created"`
	Exists   bool       `json:"exists"`
	Worktree string     `json:"worktree"` // the task's folder that has it checked out, or ""
	Error    string     `json:"error,omitempty"`
}

// LandingInfo is what a landing pushed, and when.
type LandingInfo struct {
	SHA    string    `json:"sha"`
	Landed time.Time `json:"landed"`
}

// Describe reads a task's record and the live state of its worktrees. Live
// state uses local refs; nothing is fetched.
func Describe(ctx context.Context, c *config.Config, e *Entry) *Info {
	in := &Info{Name: e.FullName(), Dir: e.Dir, Managed: e.Managed(), Issues: []string{}, Worktrees: []WorktreeInfo{}, Branches: []BranchInfo{}}
	if e.Err != nil {
		in.Error = e.Err.Error()
	} else {
		if t := TrackerOf(c, e.File); t.Name != "" {
			in.Tracker = &t
		}
	}
	t, err := e.Type()
	if err == nil {
		in.Type = t.Name
	}
	ctx = GitContext(ctx, e.Dir, e.File)
	if f := e.File; f != nil {
		in.Playbook, in.Profile, in.Roles, in.Source = f.Playbook, f.Profile, f.Roles, f.Source
		if d := f.DefaultProfile; d != nil {
			in.DefaultProfile = d.Name
		}
		in.Issues = append(in.Issues, f.Issues...)
		if !f.Created.IsZero() {
			in.Created = &f.Created
		}
		for _, w := range f.Worktrees {
			wi := WorktreeInfo{Dir: w.Dir, Repo: w.Repo, Path: filepath.Join(e.Dir, w.Dir), Recorded: true,
				Branch: w.Branch, Base: w.Base, BaseSHA: w.BaseSHA, PR: w.PR, Head: w.Head, extra: f.Extra(w)}
			if !w.Created.IsZero() {
				wi.Created = &w.Created
			}
			in.Worktrees = append(in.Worktrees, wi)
		}
	}
	// Worktrees on disk that task.toml doesn't record, which is all of them
	// for an unmanaged task.
	dirs, _ := WorktreeDirs(e.Dir)
	for _, d := range dirs {
		if !slices.ContainsFunc(in.Worktrees, func(w WorktreeInfo) bool { return w.Dir == d }) {
			in.Worktrees = append(in.Worktrees, WorktreeInfo{Dir: d, Path: filepath.Join(e.Dir, d)})
		}
	}
	in.landings, in.LandingsErr = landing.Load(e.Dir)
	for i := range in.Worktrees {
		w := &in.Worktrees[i]
		for _, l := range in.landings {
			if l.Worktree == w.Dir {
				w.Landing = &LandingInfo{SHA: l.SHA, Landed: l.Landed}
			}
		}
		in.liveState(ctx, c, w)
	}
	in.describeBranches(ctx, c, e.File)
	return in
}

// describeBranches fills in Branches. It needs the live state of the worktrees.
func (in *Info) describeBranches(ctx context.Context, c *config.Config, f *File) {
	if f == nil {
		return
	}
	type result struct {
		branches []TaskBranch
		err      error
	}
	repos := map[string]result{}
	for _, b := range f.Branches {
		if in.home(b.Repo) == nil {
			w := WorktreeInfo{Dir: b.Repo, Repo: b.Repo, Path: filepath.Join(in.Dir, b.Repo), Recorded: true}
			if isFolderName(w.Dir) { // or it could be a folder outside the task
				in.liveState(ctx, c, &w)
			}
			in.homeless = append(in.homeless, w)
		}
		found, ok := repos[b.Repo]
		if !ok {
			if main := in.mainOf(c, b.Repo); main == "" {
				found.err = errors.New("mh can't find its repo")
			} else {
				found.branches, found.err = in.BranchesIn(ctx, c, f, b.Repo, main)
			}
			repos[b.Repo] = found
		}
		bi := BranchInfo{Repo: b.Repo, Branch: b.Branch, Base: b.Base, BaseSHA: b.BaseSHA}
		if !b.Created.IsZero() {
			bi.Created = &b.Created
		}
		if found.err != nil {
			bi.Error = found.err.Error()
		} else if i := slices.IndexFunc(found.branches, func(t TaskBranch) bool { return t.Name == b.Branch }); i >= 0 {
			bi.Exists, bi.Worktree = found.branches[i].Exists, found.branches[i].Worktree
		}
		in.Branches = append(in.Branches, bi)
	}
}

// mainOf returns the main checkout of the repo that the task records as repoName, or "":
// that of its main worktree, or else the config's.
func (in *Info) mainOf(c *config.Config, repoName string) string {
	if w := in.home(repoName); w != nil && w.main != "" {
		return w.main
	}
	if r := c.Repos[repoName]; r != nil {
		return r.Path
	}
	return ""
}

// home returns the main worktree of the repo that the task records as repoName, or nil.
func (in *Info) home(repoName string) *WorktreeInfo {
	for _, list := range [][]WorktreeInfo{in.Worktrees, in.homeless} {
		if i := slices.IndexFunc(list, func(w WorktreeInfo) bool { return w.Dir == repoName }); i >= 0 {
			return &list[i]
		}
	}
	return nil
}

// RepoOf returns the config's name for the repo of one of in's Branches, which can have
// changed since it was recorded.
func (in *Info) RepoOf(b BranchInfo) string {
	if w := in.home(b.Repo); w != nil {
		return w.Repo
	}
	return b.Repo
}

// sharedIn lists the names of the Branches that share the worktree dir.
func (in *Info) sharedIn(dir string) (names []string) {
	for _, b := range in.Branches {
		if b.Repo == dir {
			names = append(names, b.Branch)
		}
	}
	return names
}

// FetchDefaults fetches the default branch of each repo that has a worktree in in
// that's still there, for a Describe after it to count against. It returns a warning per failed fetch.
func FetchDefaults(ctx context.Context, in *Info) (warnings []string) {
	seen := map[string]bool{}
	for _, w := range in.Worktrees {
		def, ok := strings.CutPrefix(w.Upstream, "origin/")
		if !ok || !w.Exists || seen[w.main] {
			continue
		}
		seen[w.main] = true
		if err := gitx.Fetch(ctx, w.main, "refs/heads/"+def); err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: %v; counting against local refs", cmp.Or(w.Repo, w.Dir), err))
		}
	}
	return warnings
}

// DefaultBranch is gitx.DefaultBranch for a main checkout, but asks git only once. A fetch
// can change the answer, so after one, use a new Info.
func (in *Info) DefaultBranch(ctx context.Context, main, configured string) string {
	if configured != "" {
		return configured
	}
	if in.defaults == nil {
		in.defaults = map[string]string{}
	}
	if in.defaults[main] == "" {
		in.defaults[main] = gitx.DefaultBranch(ctx, main, "")
	}
	return in.defaults[main]
}

// liveState fills in what git says about w, one of in's task.
func (in *Info) liveState(ctx context.Context, c *config.Config, w *WorktreeInfo) {
	t := in.TaskType()
	_, err := os.Lstat(w.Path)
	if errors.Is(err, fs.ErrNotExist) {
		w.Error = "missing"
		// Its recorded branch can still be there.
		if r := c.Repos[w.Repo]; r != nil && !atPRHeads(t) {
			w.main, w.Upstream = r.Path, "origin/"+in.DefaultBranch(ctx, r.Path, r.DefaultBranch)
		}
		return
	}
	w.Exists = true
	if err != nil {
		w.Error, w.tree.err = err.Error(), err
		return
	}
	if atPRHeads(t) {
		w.tree = readPRTree(ctx, w.Path)
		w.CurrentBranch, w.CurrentHead, w.Dirty, err = w.tree.branch, w.tree.head, w.tree.dirty, w.tree.err
	} else {
		w.CurrentBranch, w.Dirty, err = branchState(ctx, w.Path)
	}
	if w.Branch == "" && w.PR == 0 {
		w.Branch = w.CurrentBranch
	}
	if err != nil {
		w.Error = err.Error()
		return
	}

	if common, err := gitx.CommonDir(ctx, w.Path); err == nil {
		w.common, w.main = common, filepath.Dir(common)
	}
	configured := ""
	if r := c.Repos[w.Repo]; r != nil {
		w.main, configured = r.Path, r.DefaultBranch
	} else if name, ok := repo.ByPath(c, w.main); ok {
		w.Repo, configured = name, c.Repos[name].DefaultBranch
	}
	if w.main == "" || atPRHeads(t) {
		return
	}
	w.Upstream = "origin/" + in.DefaultBranch(ctx, w.main, configured)
	if w.Ahead, w.Behind, err = gitx.AheadBehind(ctx, w.Path, "HEAD", w.Upstream); err != nil {
		w.Error = err.Error()
	}
}

// branchState returns the branch that's checked out at path, and whether there are changes.
func branchState(ctx context.Context, path string) (branch string, dirty bool, err error) {
	if branch, err = gitx.CurrentBranch(ctx, path); err != nil {
		return "", false, err
	}
	status, err := gitx.StatusPorcelain(ctx, path)
	return branch, status != "", err
}

// Blocker is a reason why a task's work hasn't all landed, or why archiving the task would
// lose something.
type Blocker struct {
	Text     string // starts with the worktree's folder, if it's about one
	Worktree string // that folder, or ""
	// Removable is set for an extra worktree that no work was landed from, the only
	// kind that mh task rm-worktree takes.
	Removable bool
}

// RmWorktreeHint says how an extra worktree leaves a task.
func RmWorktreeHint(taskName, dir string) string {
	return fmt.Sprintf("mh task rm-worktree %s %s takes a step worktree out of the task", taskName, dir)
}

// KnownPRs returns what's already known about the merged PRs that may have the commits of
// a branch in the repo at main. It returns nil if there are none.
type KnownPRs func(repo, main, branch string) landing.PRs

// Unlanded lists what keeps the task's work from having landed, in worktree
// order. It's empty if every worktree that's there is clean, and the branches of
// all of them, Branches included, are in origin/<default> or gone. A missing
// worktree's branch that an archive would keep doesn't count. A task.toml that can't
// be read is a reason too, since the recorded worktrees are then unknown. So is having no
// worktrees, if the task's type has them on branches. Of worktrees for pull requests, it lists
// what would be lost with them, since nothing in them is to land. It uses local refs; nothing is fetched.
// known may be nil. err is the first check that failed, which is also among the reasons.
func Unlanded(ctx context.Context, in *Info, known KnownPRs) (blockers []Blocker, err error) {
	t := in.TaskType()
	if in.Error != "" {
		blockers = append(blockers, Blocker{Text: in.Error})
	} else if len(in.Worktrees)+len(in.homeless) == 0 && (t == nil || t.Worktrees == tasktype.WorktreesBranch) {
		blockers = append(blockers, Blocker{Text: "the task has no worktrees"})
	}
	for _, w := range slices.Concat(in.Worktrees, in.homeless) {
		if w.Recorded && !isFolderName(w.Dir) {
			blockers = append(blockers, Blocker{Text: notAFolder(w.Dir)})
			continue
		}
		why, failed := w.unlanded(ctx, in, known)
		for _, r := range why {
			blockers = append(blockers, Blocker{Text: w.Dir + ": " + r, Worktree: w.Dir, Removable: w.extra && w.Landing == nil})
		}
		if failed != nil && err == nil {
			err = fmt.Errorf("%s: %w", w.Dir, failed)
		}
	}
	return blockers, err
}

func (w *WorktreeInfo) unlanded(ctx context.Context, in *Info, known KnownPRs) (reasons []string, err error) {
	if atPRHeads(in.TaskType()) {
		switch {
		case !w.Exists:
			return nil, nil
		case w.Error == "" && w.main == "":
			return []string{"mh can't find its repo"}, nil
		}
		return w.tree.wouldLose(ctx, w.main, in.Name, w.PR, w.Head)
	}
	if w.Dirty {
		reasons = append(reasons, "uncommitted changes")
	}
	if w.Exists && w.Error != "" {
		return append(reasons, w.Error), nil
	}
	recorded := distinct(append([]string{w.Branch}, in.sharedIn(w.Dir)...))
	if w.main == "" {
		if !w.Exists && w.Repo != "" {
			return []string{uncheckable(w.Repo, recorded)}, nil
		}
		return append(reasons, "mh can't find its repo"), nil
	}
	landings := landing.ForRepo(in.landings, w.Repo)
	fail := func(failed error) {
		reasons = append(reasons, failed.Error())
		if err == nil {
			err = failed
		}
	}
	check := func(what, rev string, prs landing.PRs) {
		// Pushed isn't landed, so Safe gets no pushed ref.
		v, err := landing.Safe(ctx, w.main, rev, "", "refs/remotes/"+w.Upstream, landings, prs)
		if err != nil {
			fail(err)
		} else if v == landing.Unique {
			reasons = append(reasons, what+" has commits that haven't landed on "+w.Upstream)
		}
	}
	checkBranch := func(b string) {
		var prs landing.PRs
		if known != nil {
			prs = known(w.Repo, w.main, b)
		}
		check("branch "+b, "refs/heads/"+b, prs)
	}
	if w.CurrentBranch != "" {
		checkBranch(w.CurrentBranch)
	} else if w.Exists {
		if head, err := gitx.Head(ctx, w.Path); err != nil {
			fail(err)
		} else {
			check("detached HEAD", head, nil)
		}
	}
	for _, b := range recorded {
		if b == w.CurrentBranch {
			continue
		}
		if local, _, err := gitx.BranchExists(ctx, w.main, b); err != nil {
			fail(err)
		} else if local {
			if kept, err := w.keptBranch(ctx, in, b); err != nil {
				fail(err)
			} else if !kept {
				checkBranch(b)
			}
		}
	}
	return reasons, err
}

// keptBranch reports whether w's folder is gone and archiving the task would keep
// b, a branch recorded for it, as listLeaving does: it's the default one, or checked out in
// a worktree that isn't the task's.
func (w *WorktreeInfo) keptBranch(ctx context.Context, in *Info, b string) (bool, error) {
	if w.Exists {
		return false, nil
	}
	if "origin/"+b == w.Upstream {
		return true, nil
	}
	list, err := gitx.WorktreeList(ctx, w.main)
	own := slices.Concat(in.Worktrees, in.homeless)
	return slices.ContainsFunc(list, func(g gitx.Worktree) bool {
		return g.Branch == b && !slices.ContainsFunc(own, func(t WorktreeInfo) bool { return samePath(g.Path, t.Path) })
	}), err
}

// PastBase reports whether some recorded branch has commits past the base it
// was created from. Branches that are gone, and worktrees that were recorded
// without a base, don't count.
func PastBase(ctx context.Context, in *Info) (bool, error) {
	past := func(dir, main, branch, baseSHA string) (bool, error) {
		if branch == "" || baseSHA == "" || main == "" {
			return false, nil
		}
		local, _, err := gitx.BranchExists(ctx, main, branch)
		if err == nil && local {
			var atBase bool
			if atBase, err = gitx.IsAncestor(ctx, main, "refs/heads/"+branch, baseSHA); err == nil {
				return !atBase, nil
			}
		}
		if err != nil {
			err = fmt.Errorf("%s: %w", dir, err)
		}
		return false, err
	}
	for _, w := range in.Worktrees {
		if !w.Recorded {
			continue
		}
		if ok, err := past(w.Dir, w.main, w.Branch, w.BaseSHA); err != nil || ok {
			return ok, err
		}
	}
	for _, b := range in.Branches {
		w := in.home(b.Repo)
		if w == nil {
			continue
		}
		if ok, err := past(b.Repo, w.main, b.Branch, b.BaseSHA); err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}
