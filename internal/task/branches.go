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
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/gitx"
)

// TaskBranch is a branch that a task has in a repo: one that task.toml records, or one
// that's only checked out in the task's folder.
type TaskBranch struct {
	Name string
	// RecordedFor is the folder of the worktree that the record is about, which for a
	// [[branches]] record is the repo's main one. It's "" without a record.
	RecordedFor string
	// Shared is set for a [[branches]] record.
	Shared  bool
	Base    string // as recorded, like the next two
	BaseSHA string
	Created time.Time
	// Worktree is the task's folder that has it checked out, or "". A branch that's
	// being rebased or bisected isn't checked out anywhere; see gitx.BranchesInUse.
	Worktree string
	Exists   bool // as a local branch
}

// BranchesIn lists the branches of the task in taskDir in the repo named repoName, whose
// main checkout is main: the recorded ones of its worktrees, those of its [[branches]]
// records, then those that are only checked out, each once. Branches that are gone are
// among them. f may be nil.
func BranchesIn(ctx context.Context, c *config.Config, taskDir string, f *File, repoName, main string) ([]TaskBranch, error) {
	return (&Info{Dir: taskDir}).BranchesIn(ctx, c, f, repoName, main)
}

// BranchesIn is the function BranchesIn for in's task. It goes by what Describe found
// checked out, so call it before anything changes that.
func (in *Info) BranchesIn(ctx context.Context, c *config.Config, f *File, repoName, main string) ([]TaskBranch, error) {
	dirs, err := WorktreeDirs(in.Dir)
	if err != nil {
		return nil, err
	}
	if f != nil {
		ctx = gitContext(ctx, f.TaskType())
	}
	inRepo := map[string]bool{} // by folder, for those that git can tell about
	var out, checkedOut []TaskBranch
	for _, d := range dirs {
		path := filepath.Join(in.Dir, d)
		w := in.home(d)
		known := w != nil && w.common != ""
		var common, b string
		if known {
			common, b = w.common, w.CurrentBranch
		} else if common, err = gitx.CommonDir(ctx, path); err != nil {
			continue // broken, and perhaps of another repo
		}
		if inRepo[d] = samePath(filepath.Dir(common), main); !inRepo[d] {
			continue
		}
		if !known {
			if b, err = gitx.CurrentBranch(ctx, path); err != nil {
				return nil, err
			}
		}
		if b != "" {
			checkedOut = append(checkedOut, TaskBranch{Name: b, Worktree: d})
		}
	}
	// The folder counts more than the name, which can have changed in the config.
	recorded := func(dir, repo string) bool {
		if in, ok := inRepo[dir]; ok {
			return in
		}
		if r := c.Repos[repo]; r != nil {
			return samePath(r.Path, main)
		}
		return repo == repoName
	}
	add := func(b TaskBranch) {
		if b.Name != "" && !slices.ContainsFunc(out, func(o TaskBranch) bool { return o.Name == b.Name }) {
			out = append(out, b)
		}
	}
	if f != nil {
		for _, w := range f.Worktrees {
			if recorded(w.Dir, w.Repo) {
				add(TaskBranch{Name: w.Branch, RecordedFor: w.Dir, Base: w.Base, BaseSHA: w.BaseSHA, Created: w.Created})
			}
		}
		for _, b := range f.Branches {
			if recorded(b.Repo, b.Repo) {
				add(TaskBranch{Name: b.Branch, RecordedFor: b.Repo, Shared: true, Base: b.Base, BaseSHA: b.BaseSHA, Created: b.Created})
			}
		}
	}
	for _, b := range checkedOut {
		add(b)
	}
	local, err := gitx.Branches(ctx, main)
	if err != nil {
		return nil, err
	}
	for i := range out {
		b := &out[i]
		if j := slices.IndexFunc(checkedOut, func(o TaskBranch) bool { return o.Name == b.Name }); j >= 0 {
			b.Worktree = checkedOut[j].Worktree
		}
		b.Exists = slices.ContainsFunc(local, func(l gitx.Branch) bool { return l.Name == b.Name })
	}
	return out, nil
}

// BranchOptions are the inputs of `mh task add-branch`. The caller validates Name with
// ValidateName.
type BranchOptions struct {
	Repo, Name, Base string
}

// AddedBranch is what AddBranch recorded.
type AddedBranch struct {
	Repo     string    `json:"repo"`
	Dir      string    `json:"dir"`
	Path     string    `json:"path"`
	Branch   string    `json:"branch"`
	Base     string    `json:"base"`
	BaseSHA  string    `json:"base_sha"`
	Created  time.Time `json:"created"`
	Reused   bool      `json:"reused,omitempty"` // the branch existed and no task recorded it
	Warnings []string  `json:"warnings,omitempty"`
}

// AddBranch adds the branch <task branch>-<name> to the task's main worktree of a repo,
// and checks it out there. The base defaults to the branch that's checked out. Nothing is
// fetched. With an error, nothing was changed unless it says so.
func AddBranch(ctx context.Context, c *config.Config, e *Entry, o BranchOptions) (*AddedBranch, error) {
	if err := requireStartable(e); err != nil {
		return nil, err
	}
	var res *AddedBranch
	err := Update(e.Dir, func(f *File) error {
		var err error
		if res, err = addBranch(ctx, c, e, f, o); err != nil {
			return err
		}
		f.Branches = append(f.Branches, Branch{Repo: res.Repo, Branch: res.Branch, Base: res.Base, BaseSHA: res.BaseSHA, Created: res.Created})
		return nil
	})
	switch {
	case err != nil && res != nil:
		return nil, fmt.Errorf("%s is on branch %s now, but the task doesn't record it: %w; run this again with --base %s", res.Dir, res.Branch, err, res.Base)
	case err != nil:
		return nil, fmt.Errorf("%w %s", err, nothingChanged)
	}
	logWarning(&res.Warnings, e.Dir, e.FullName(), events.BranchAdded, events.BranchAddedData{
		Repo: res.Repo, Dir: res.Dir, Branch: res.Branch, Base: res.Base, BaseSHA: res.BaseSHA})
	return res, nil
}

// addBranch is AddBranch without the record. With an error, it has changed nothing.
func addBranch(ctx context.Context, c *config.Config, e *Entry, f *File, o BranchOptions) (*AddedBranch, error) {
	r := c.Repos[o.Repo]
	if r == nil {
		return nil, fmt.Errorf("no repo named %q", o.Repo)
	}
	i := slices.IndexFunc(f.Worktrees, func(w Worktree) bool { return w.Dir == o.Repo && w.Repo == o.Repo })
	if i < 0 {
		return nil, fmt.Errorf("the task has no worktree %s; mh task add-repo %s %s adds it", o.Repo, e.FullName(), o.Repo)
	}
	res := &AddedBranch{Repo: o.Repo, Dir: o.Repo, Path: filepath.Join(e.Dir, o.Repo), Base: o.Base, Created: now()}
	if _, err := os.Lstat(res.Path); errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("the folder of worktree %s is gone; mh task add-repo %s %s creates it again", o.Repo, e.FullName(), o.Repo)
	}
	if err := checkWorktreeOf(ctx, res.Path, o.Repo, r.Path); err != nil {
		return nil, err
	}
	unlock, err := LockOutBuilders(e.Dir, res.Dir)
	if err != nil {
		return nil, err
	}
	defer unlock()

	gitDir, err := gitx.GitDir(ctx, res.Path)
	if err != nil {
		return nil, err
	}
	if op, err := gitx.Operation(gitDir); err != nil {
		return nil, err
	} else if op != "" {
		return nil, fmt.Errorf("%s has an unfinished %s; finish or abort it first", res.Dir, op)
	}
	if status, err := gitx.StatusPorcelain(ctx, res.Path); err != nil {
		return nil, err
	} else if status != "" {
		return nil, fmt.Errorf("%s has uncommitted changes; commit them first", res.Dir)
	}
	current, err := gitx.CurrentBranch(ctx, res.Path)
	if err != nil {
		return nil, err
	}

	res.Branch = cmp.Or(f.Worktrees[i].Branch, BranchName(c, o.Repo, f)) + "-" + o.Name
	if err := gitx.CheckRefFormatBranch(ctx, r.Path, res.Branch); err != nil {
		return nil, err
	}
	baseRef := res.Base
	switch {
	case res.Base == res.Branch:
		return nil, fmt.Errorf("branch %s can't be its own base", res.Branch)
	case res.Base != "":
	case current == "":
		return nil, fmt.Errorf("%s has no branch checked out; say with --base what %s starts from", res.Dir, res.Branch)
	case current == res.Branch:
		return nil, fmt.Errorf("%s has branch %s checked out already; say with --base what it started from", res.Dir, res.Branch)
	default:
		res.Base, baseRef = current, "refs/heads/"+current
	}
	if res.BaseSHA, err = gitx.RevParse(ctx, res.Path, baseRef); err != nil {
		return nil, fmt.Errorf("base %s not found in %s", res.Base, res.Path)
	}
	if res.Warnings, err = guard(ctx, c, e.Dir, o.Repo, "", res.Branch, true); err != nil {
		return nil, err
	}
	local, remote, err := gitx.BranchExists(ctx, r.Path, res.Branch)
	if err != nil {
		return nil, err
	}
	if current == res.Branch && !local {
		return nil, fmt.Errorf("%s has branch %s checked out, which has no commits yet; commit to it first", res.Dir, res.Branch)
	}
	res.Reused = local
	switch {
	case current == res.Branch:
	case local:
		err = gitx.Switch(ctx, res.Path, res.Branch)
	default:
		if remote {
			res.Warnings = append(res.Warnings, fmt.Sprintf("origin/%s exists too; the new branch starts from %s, not from there", res.Branch, res.Base))
		}
		err = gitx.SwitchCreate(ctx, res.Path, res.Branch, res.BaseSHA)
	}
	if err != nil {
		// A post-checkout hook that fails makes git fail too, after the switch.
		if on, _ := gitx.CurrentBranch(ctx, res.Path); on != res.Branch {
			return nil, err
		}
		res.Warnings = append(res.Warnings, err.Error())
	}
	return res, nil
}
