package task

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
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

	main string // main checkout; "" when unknown, as for a missing worktree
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
				Branch: w.Branch, Base: w.Base, BaseSHA: w.BaseSHA}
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

func liveState(ctx context.Context, c *config.Config, w *WorktreeInfo) {
	_, err := os.Stat(w.Path)
	if errors.Is(err, fs.ErrNotExist) {
		w.Error = "missing"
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

// Unlanded lists what keeps the task's work from having landed, in worktree
// order. It's empty if every worktree is there and clean, and its branches are in
// origin/<default>. A task.toml that can't be read is a reason too, since the
// recorded worktrees are then unknown. It uses local refs; nothing is fetched.
// err is the first check that failed, which is also among the reasons.
func Unlanded(ctx context.Context, in *Info) (reasons []string, err error) {
	if in.Error != "" {
		reasons = append(reasons, in.Error)
	} else if len(in.Worktrees) == 0 {
		reasons = append(reasons, "the task has no worktrees")
	}
	for i := range in.Worktrees {
		w := &in.Worktrees[i]
		why, failed := w.unlanded(ctx, landing.ForRepo(in.landings, w.Repo))
		for _, r := range why {
			reasons = append(reasons, w.Dir+": "+r)
		}
		if failed != nil && err == nil {
			err = fmt.Errorf("%s: %w", w.Dir, failed)
		}
	}
	return reasons, err
}

func (w *WorktreeInfo) unlanded(ctx context.Context, landings []landing.Record) (reasons []string, err error) {
	if !w.Exists {
		return []string{"the worktree is missing"}, nil
	}
	if w.Dirty {
		reasons = append(reasons, "uncommitted changes")
	}
	if w.Error != "" {
		return append(reasons, w.Error), nil
	}
	if w.main == "" {
		return append(reasons, "mh can't find its repo"), nil
	}
	fail := func(failed error) {
		reasons = append(reasons, failed.Error())
		if err == nil {
			err = failed
		}
	}
	check := func(what, rev string) {
		// Pushed isn't landed, so Safe gets no pushed ref.
		v, err := landing.Safe(ctx, w.main, rev, "", "refs/remotes/"+w.Upstream, landings)
		if err != nil {
			fail(err)
		} else if v == landing.Unique {
			reasons = append(reasons, what+" has commits that haven't landed on "+w.Upstream)
		}
	}
	if w.CurrentBranch != "" {
		check("branch "+w.CurrentBranch, "refs/heads/"+w.CurrentBranch)
	} else if head, err := gitx.Head(ctx, w.Path); err != nil {
		fail(err)
	} else {
		check("detached HEAD", head)
	}
	if w.Branch != "" && w.Branch != w.CurrentBranch {
		if local, _, err := gitx.BranchExists(ctx, w.main, w.Branch); err != nil {
			fail(err)
		} else if local {
			check("branch "+w.Branch, "refs/heads/"+w.Branch)
		}
	}
	return reasons, err
}

// PastBase reports whether some recorded branch has commits past the base it
// was created from. Branches that are gone, and worktrees that are missing or
// were recorded without a base, don't count.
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
