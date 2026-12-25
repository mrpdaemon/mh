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

// Landed reports whether all of the task's work is in origin/<default>: every
// worktree is there and clean, and its branches have landed. It uses local
// refs; nothing is fetched. A task whose task.toml can't be read never has,
// since its recorded worktrees are unknown.
func Landed(ctx context.Context, in *Info) (bool, error) {
	if in.Error != "" || len(in.Worktrees) == 0 {
		return false, nil
	}
	for _, w := range in.Worktrees {
		if !w.Exists || w.Dirty || w.Error != "" || w.main == "" {
			return false, nil
		}
	}
	for _, w := range in.Worktrees {
		if ok, err := w.landed(ctx, landing.ForRepo(in.landings, w.Repo)); err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

func (w *WorktreeInfo) landed(ctx context.Context, landings []landing.Record) (bool, error) {
	var revs []string
	if w.CurrentBranch != "" {
		revs = append(revs, "refs/heads/"+w.CurrentBranch)
	} else {
		head, err := gitx.Head(ctx, w.Path)
		if err != nil {
			return false, fmt.Errorf("%s: %w", w.Dir, err)
		}
		revs = append(revs, head)
	}
	if w.Branch != "" && w.Branch != w.CurrentBranch {
		local, _, err := gitx.BranchExists(ctx, w.main, w.Branch)
		if err != nil {
			return false, fmt.Errorf("%s: %w", w.Dir, err)
		}
		if local {
			revs = append(revs, "refs/heads/"+w.Branch)
		}
	}
	for _, rev := range revs {
		// Pushed isn't landed, so Safe gets no pushed ref.
		v, err := landing.Safe(ctx, w.main, rev, "", "refs/remotes/"+w.Upstream, landings)
		if err != nil {
			return false, fmt.Errorf("%s: %w", w.Dir, err)
		}
		if v == landing.Unique {
			return false, nil
		}
	}
	return true, nil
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
