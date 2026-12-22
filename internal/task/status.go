package task

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/repo"
)

// Info is a task with live git state, for `mh task list` and `show`.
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
}

// ListInfo describes every active task under tasks_dir.
func ListInfo(ctx context.Context, c *config.Config) ([]*Info, error) {
	entries, err := List(c.Paths.TasksDir)
	if err != nil {
		return nil, err
	}
	out := []*Info{}
	for _, e := range entries {
		out = append(out, Describe(ctx, c, e))
	}
	return out, nil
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
	for i := range in.Worktrees {
		liveState(ctx, c, &in.Worktrees[i])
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

	main := ""
	if common, err := gitx.CommonDir(ctx, w.Path); err == nil {
		main = filepath.Dir(common)
	}
	configured := ""
	if r := c.Repos[w.Repo]; r != nil {
		main, configured = r.Path, r.DefaultBranch
	} else if name, ok := repo.ByPath(c, main); ok {
		w.Repo, configured = name, c.Repos[name].DefaultBranch
	}
	if main == "" {
		return
	}
	w.Upstream = "origin/" + gitx.DefaultBranch(ctx, main, configured)
	if w.Ahead, w.Behind, err = gitx.AheadBehind(ctx, w.Path, w.Upstream); err != nil {
		w.Error = err.Error()
	}
}
