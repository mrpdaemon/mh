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
)

// Info is a task with live git state, the base of `mh task status`.
type Info struct {
	Name     string     `json:"name"`
	Dir      string     `json:"dir"`
	Managed  bool       `json:"managed"`
	Error    string     `json:"error,omitempty"` // a broken task.toml
	Created  *time.Time `json:"created,omitempty"`
	Playbook string     `json:"playbook,omitempty"`
	Profile  string     `json:"profile,omitempty"`
	// DefaultProfile is the name of the recorded copy's profile.
	DefaultProfile string `json:"default_profile,omitempty"`
	// Roles are the recorded overrides, left out for unmanaged and broken tasks.
	Roles     config.RoleOverrides `json:"roles,omitempty"`
	Issues    []string             `json:"issues"`
	Source    string               `json:"source,omitempty"`
	Tracker   *TrackerChoice       `json:"tracker"` // nil if task.toml can't be read
	Worktrees []WorktreeInfo       `json:"worktrees"`

	// LandingsErr says why the landing records couldn't be read.
	LandingsErr error `json:"-"`
	landings    []landing.Record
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
	Exists        bool       `json:"exists"`
	CurrentBranch string     `json:"current_branch"`
	Dirty         bool       `json:"dirty"`
	Upstream      string     `json:"upstream,omitempty"` // origin/<default>, which ahead and behind count against
	Ahead         int        `json:"ahead"`
	Behind        int        `json:"behind"`
	Error         string     `json:"error,omitempty"`
	// Landing is the last recorded landing from this folder, or nil.
	Landing *LandingInfo `json:"landing"`

	main  string // main checkout; "" when unknown
	extra bool   // recorded as an extra worktree
}

// LandingInfo is what a landing pushed, and when.
type LandingInfo struct {
	SHA    string    `json:"sha"`
	Landed time.Time `json:"landed"`
}

// Describe reads a task's record and the live state of its worktrees. Live
// state uses local refs; nothing is fetched.
func Describe(ctx context.Context, c *config.Config, e *Entry) *Info {
	in := &Info{Name: e.FullName(), Dir: e.Dir, Managed: e.Managed(), Issues: []string{}, Worktrees: []WorktreeInfo{}}
	if e.Err != nil {
		in.Error = e.Err.Error()
	} else {
		in.Tracker = new(TrackerOf(c, e.File))
	}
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
				Branch: w.Branch, Base: w.Base, BaseSHA: w.BaseSHA, extra: w.Extra()}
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
		liveState(ctx, c, w)
	}
	return in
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

func liveState(ctx context.Context, c *config.Config, w *WorktreeInfo) {
	_, err := os.Lstat(w.Path)
	if errors.Is(err, fs.ErrNotExist) {
		w.Error = "missing"
		// Its recorded branch can still be there.
		if r := c.Repos[w.Repo]; r != nil {
			w.main, w.Upstream = r.Path, "origin/"+gitx.DefaultBranch(ctx, r.Path, r.DefaultBranch)
		}
		return
	}
	w.Exists = true
	if err != nil {
		w.Error = err.Error()
		return
	}
	if w.CurrentBranch, err = gitx.CurrentBranch(ctx, w.Path); err != nil {
		w.Error = err.Error()
		return
	}
	if w.Branch == "" {
		w.Branch = w.CurrentBranch
	}
	status, err := gitx.StatusPorcelain(ctx, w.Path)
	if err != nil {
		w.Error = err.Error()
		return
	}
	w.Dirty = status != ""

	if common, err := gitx.CommonDir(ctx, w.Path); err == nil {
		w.main = filepath.Dir(common)
	}
	configured := ""
	if r := c.Repos[w.Repo]; r != nil {
		w.main, configured = r.Path, r.DefaultBranch
	} else if name, ok := repo.ByPath(c, w.main); ok {
		w.Repo, configured = name, c.Repos[name].DefaultBranch
	}
	if w.main == "" {
		return
	}
	w.Upstream = "origin/" + gitx.DefaultBranch(ctx, w.main, configured)
	if w.Ahead, w.Behind, err = gitx.AheadBehind(ctx, w.Path, "HEAD", w.Upstream); err != nil {
		w.Error = err.Error()
	}
}

// Blocker is a reason why a task's work hasn't all landed.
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
// all of them are in origin/<default> or gone. A missing worktree's branch that an
// archive would keep doesn't count. A task.toml that can't be read is a reason too,
// since the recorded worktrees are then unknown. It uses local refs; nothing is
// fetched. known may be nil. err is the first check that failed, which is also among
// the reasons.
func Unlanded(ctx context.Context, in *Info, known KnownPRs) (blockers []Blocker, err error) {
	if in.Error != "" {
		blockers = append(blockers, Blocker{Text: in.Error})
	} else if len(in.Worktrees) == 0 {
		blockers = append(blockers, Blocker{Text: "the task has no worktrees"})
	}
	for i := range in.Worktrees {
		w := &in.Worktrees[i]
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
	if w.Dirty {
		reasons = append(reasons, "uncommitted changes")
	}
	if w.Exists && w.Error != "" {
		return append(reasons, w.Error), nil
	}
	if w.main == "" {
		if !w.Exists && w.Repo != "" {
			return []string{fmt.Sprintf("folder is gone and repo %s isn't configured, so branch %s can't be checked", w.Repo, w.Branch)}, nil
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
	if w.Branch != "" && w.Branch != w.CurrentBranch {
		if local, _, err := gitx.BranchExists(ctx, w.main, w.Branch); err != nil {
			fail(err)
		} else if local {
			if kept, err := w.keptBranch(ctx, in); err != nil {
				fail(err)
			} else if !kept {
				checkBranch(w.Branch)
			}
		}
	}
	return reasons, err
}

// keptBranch reports whether w's folder is gone and archiving the task would keep
// its recorded branch, as listLeaving does: it's the default one, or checked out in
// a worktree that isn't the task's.
func (w *WorktreeInfo) keptBranch(ctx context.Context, in *Info) (bool, error) {
	if w.Exists {
		return false, nil
	}
	if "origin/"+w.Branch == w.Upstream {
		return true, nil
	}
	list, err := gitx.WorktreeList(ctx, w.main)
	return slices.ContainsFunc(list, func(g gitx.Worktree) bool {
		return g.Branch == w.Branch && !slices.ContainsFunc(in.Worktrees, func(t WorktreeInfo) bool { return samePath(g.Path, t.Path) })
	}), err
}

// PastBase reports whether some recorded branch has commits past the base it
// was created from. Branches that are gone, and worktrees that were recorded
// without a base, don't count.
func PastBase(ctx context.Context, in *Info) (bool, error) {
	for _, w := range in.Worktrees {
		if !w.Recorded || w.Branch == "" || w.BaseSHA == "" || w.main == "" {
			continue
		}
		local, _, err := gitx.BranchExists(ctx, w.main, w.Branch)
		if err != nil {
			return false, fmt.Errorf("%s: %w", w.Dir, err)
		}
		if !local {
			continue
		}
		atBase, err := gitx.IsAncestor(ctx, w.main, "refs/heads/"+w.Branch, w.BaseSHA)
		if err != nil {
			return false, fmt.Errorf("%s: %w", w.Dir, err)
		}
		if !atBase {
			return true, nil
		}
	}
	return false, nil
}
