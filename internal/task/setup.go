package task

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/initrun"
)

// Outcomes of setting up one worktree.
const (
	Ready   = "ready"
	Adopted = "adopted"
	Skipped = "skipped"
	Failed  = "failed"
)

// RepoResult is what happened to one worktree of task new, add-repo or
// add-worktree.
type RepoResult struct {
	Repo      string   `json:"repo"`
	Dir       string   `json:"dir"`
	Path      string   `json:"path"`
	Branch    string   `json:"branch,omitempty"`
	Base      string   `json:"base,omitempty"`
	Outcome   string   `json:"outcome"`
	Reused    bool     `json:"reused,omitempty"` // the branch existed and no task recorded it
	Reason    string   `json:"reason,omitempty"` // why it was skipped or failed
	InitError string   `json:"init_error,omitempty"`
	InitHint  string   `json:"init_hint,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
	// Tracker is the task's afterwards. For task new, it's in NewResult instead.
	Tracker        *TrackerChoice `json:"tracker"`
	TrackerChanged bool           `json:"-"`
}

// Failed reports whether setting up the worktree or running its init failed.
func (r *RepoResult) Failed() bool { return r.Outcome == Failed || r.InitError != "" }

// Stdio is where init steps read and write.
type Stdio struct {
	In  io.Reader
	Out io.Writer
}

type worktreeSpec struct {
	repo   string
	dir    string // folder in the task
	branch string // "" renders the branch template
	base   string // "" means origin/<default>
	// strict turns skips into failures, except for a folder already set up as
	// asked, for add-worktree, which promises a new worktree.
	strict bool
}

const alreadySetUp = "already set up"

// setupWorktree is design §9.4 step 4 for one worktree: adopt or skip an
// existing folder, else fetch, apply the collision guard, add the worktree,
// record it under the lock and run init. taskDir must be symlink-resolved.
func setupWorktree(ctx context.Context, c *config.Config, taskDir string, s worktreeSpec, stdio Stdio) *RepoResult {
	res := setup(ctx, c, taskDir, s, stdio)
	if s.strict && res.Outcome == Skipped && res.Reason != alreadySetUp {
		res.Outcome = Failed
	}
	return res
}

func setup(ctx context.Context, c *config.Config, taskDir string, s worktreeSpec, stdio Stdio) *RepoResult {
	res := &RepoResult{Repo: s.repo, Dir: s.dir, Path: filepath.Join(taskDir, s.dir)}
	fail := func(format string, a ...any) *RepoResult {
		res.Outcome, res.Reason = Failed, fmt.Sprintf(format, a...)
		return res
	}
	f, err := Load(taskDir)
	if err != nil {
		return fail("%v", err)
	}
	r := c.Repos[s.repo]
	if r == nil {
		return fail("no repo named %q", s.repo)
	}
	if _, err := os.Lstat(res.Path); err == nil {
		return adopt(ctx, c, taskDir, f, res, s.branch)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fail("%v", err)
	}
	if !gitx.IsRepo(ctx, r.Path) {
		return fail("main checkout %s is not a git repository", r.Path)
	}
	// A recorded worktree whose folder was deleted is still registered with git,
	// which would refuse to add it again.
	if err := pruneStale(ctx, r.Path, res.Path); err != nil {
		return fail("%v", err)
	}

	def := gitx.DefaultBranch(ctx, r.Path, r.DefaultBranch)
	if err := gitx.Fetch(ctx, r.Path, def); err != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%v; using local refs", err))
	}
	res.Branch = s.branch
	if res.Branch == "" {
		res.Branch = BranchName(c, s.repo, f)
	}
	if err := gitx.CheckRefFormatBranch(ctx, r.Path, res.Branch); err != nil {
		return fail("%v", err)
	}
	res.Base = s.base
	if res.Base == "" {
		res.Base = "origin/" + def
	}
	baseSHA, err := gitx.RevParse(ctx, r.Path, res.Base)
	if err != nil {
		return fail("base %s not found in %s", res.Base, r.Path)
	}
	warnings, err := guard(ctx, c, taskDir, s.repo, res.Dir, res.Branch, true)
	res.Warnings = append(res.Warnings, warnings...)
	if err != nil {
		return fail("%v", err)
	}

	local, remote, err := gitx.BranchExists(ctx, r.Path, res.Branch)
	if err != nil {
		return fail("%v", err)
	}
	switch {
	case local:
		err = gitx.WorktreeAdd(ctx, r.Path, res.Path, res.Branch, "", false)
	case remote:
		err = gitx.WorktreeAdd(ctx, r.Path, res.Path, res.Branch, "origin/"+res.Branch, true)
	default:
		err = gitx.WorktreeAdd(ctx, r.Path, res.Path, res.Branch, res.Base, true)
	}
	if err != nil {
		return fail("%v", err)
	}
	res.Reused = local || remote

	w := Worktree{Dir: res.Dir, Repo: s.repo, Branch: res.Branch, Base: res.Base, BaseSHA: baseSHA, Created: now()}
	if err := record(taskDir, w); err != nil {
		return fail("created %s but couldn't record it: %v", res.Path, err)
	}
	res.Outcome = Ready
	outcome := events.OutcomeReady
	if res.Reused {
		outcome = events.OutcomeReused
	}
	logWarning(&res.Warnings, taskDir, f.FullName, events.WorktreeAdded, events.WorktreeAddedData{
		Dir: res.Dir, Repo: s.repo, Branch: res.Branch, Base: res.Base, BaseSHA: baseSHA, Outcome: outcome})
	runInit(ctx, c, taskDir, f.FullName, res, stdio)
	return res
}

// adopt records an existing folder that is a worktree of the repo's main
// checkout and isn't recorded yet. Anything else is skipped. wantBranch, if
// set, is the branch the caller asked for.
func adopt(ctx context.Context, c *config.Config, taskDir string, f *File, res *RepoResult, wantBranch string) *RepoResult {
	skip := func(format string, a ...any) *RepoResult {
		res.Outcome, res.Reason = Skipped, fmt.Sprintf(format, a...)
		return res
	}
	if i := slices.IndexFunc(f.Worktrees, func(w Worktree) bool { return w.Dir == res.Dir }); i >= 0 {
		w := f.Worktrees[i]
		switch {
		case w.Repo != res.Repo:
			return skip("%s already holds a worktree of %s", res.Path, w.Repo)
		case wantBranch != "" && w.Branch != wantBranch:
			return skip("%s is already set up on branch %s, not %s", res.Path, w.Branch, wantBranch)
		}
		res.Branch = w.Branch
		return skip(alreadySetUp)
	}
	if err := checkWorktreeOf(ctx, res.Path, res.Repo, c.Repos[res.Repo].Path); err != nil {
		return skip("%v", err)
	}
	branch, err := gitx.CurrentBranch(ctx, res.Path)
	if err != nil {
		return skip("%s: %v", res.Path, err)
	}
	if branch == "" {
		return skip("%s has a detached HEAD; check out a branch and re-run to record it", res.Path)
	}
	if wantBranch != "" && branch != wantBranch {
		return skip("%s is a worktree on branch %s, not %s", res.Path, branch, wantBranch)
	}
	res.Branch = branch
	warnings, err := guard(ctx, c, taskDir, res.Repo, res.Dir, branch, false)
	res.Warnings = append(res.Warnings, warnings...)
	if err != nil {
		res.Outcome, res.Reason = Failed, fmt.Sprintf("not adopted: %v", err)
		return res
	}
	if err := record(taskDir, Worktree{Dir: res.Dir, Repo: res.Repo, Branch: branch, Created: now()}); err != nil {
		res.Outcome, res.Reason = Failed, fmt.Sprintf("couldn't record %s: %v", res.Path, err)
		return res
	}
	res.Outcome = Adopted
	logWarning(&res.Warnings, taskDir, f.FullName, events.WorktreeAdded, events.WorktreeAddedData{
		Dir: res.Dir, Repo: res.Repo, Branch: branch, Outcome: events.OutcomeAdopted})
	return res
}

// checkWorktreeOf returns an error unless the existing folder at path is a worktree of
// the named repo's main checkout, main.
func checkWorktreeOf(ctx context.Context, path, repoName, main string) error {
	if err := checkWorktree(ctx, path); err != nil {
		return err
	}
	common, err := gitx.CommonDir(ctx, path)
	if err != nil {
		return fmt.Errorf("%s exists and isn't a worktree: %w", path, err)
	}
	if owner := filepath.Dir(common); !samePath(owner, main) {
		return fmt.Errorf("%s is a worktree of %s, not of %s's main checkout %s", path, owner, repoName, main)
	}
	return nil
}

// checkWorktree returns an error unless git takes the existing folder at path for a worktree.
func checkWorktree(ctx context.Context, path string) error {
	if fi, err := os.Lstat(filepath.Join(path, ".git")); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("%s exists and isn't a worktree", path)
	}
	top, err := gitx.TopLevel(ctx, path)
	if err != nil {
		return fmt.Errorf("%s exists and isn't a worktree: %w", path, err)
	}
	if !samePath(top, path) {
		return fmt.Errorf("%s exists and isn't a worktree", path)
	}
	return nil
}

// guard is the collision guard (design §9.3): no task, this one included,
// records branch in repo, except for the folder dir, and, when creating, no local
// branch clashes with it as a ref directory. Unreadable tasks are warnings.
func guard(ctx context.Context, c *config.Config, taskDir, repoName, dir, branch string, creating bool) ([]string, error) {
	entries, err := List(c.Paths.TasksDir)
	if err != nil {
		return nil, err
	}
	var warnings []string
	for _, e := range entries {
		if e.Err != nil {
			warnings = append(warnings, fmt.Sprintf("couldn't check task %s for branch collisions: %v", e.Name, e.Err))
			continue
		}
		if e.File == nil {
			continue
		}
		self := e.Dir == taskDir
		for _, w := range e.File.Worktrees {
			if w.Repo != repoName || w.Branch != branch || (self && w.Dir == dir) {
				continue
			}
			if self {
				return warnings, fmt.Errorf("branch %s of %s is already used by this task's worktree %s", branch, repoName, w.Dir)
			}
			return warnings, fmt.Errorf("branch %s of %s belongs to task %s (%s)", branch, repoName, e.FullName(), e.Dir)
		}
		for _, b := range e.File.Branches {
			if b.Repo != repoName || b.Branch != branch {
				continue
			}
			if self {
				return warnings, fmt.Errorf("branch %s of %s is already recorded in this task, for worktree %s", branch, repoName, b.Repo)
			}
			return warnings, fmt.Errorf("branch %s of %s belongs to task %s (%s)", branch, repoName, e.FullName(), e.Dir)
		}
	}
	if creating {
		clash, err := gitx.RefConflicts(ctx, c.Repos[repoName].Path, branch)
		if err != nil {
			return warnings, err
		}
		if clash != "" {
			return warnings, fmt.Errorf("branch %s can't be created in %s: it clashes with existing branch %s", branch, repoName, clash)
		}
	}
	return warnings, nil
}

// pruneStale prunes the repo's worktree records if git still registers path
// although its folder is gone.
func pruneStale(ctx context.Context, repoPath, path string) error {
	list, err := gitx.WorktreeList(ctx, repoPath)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(list, func(w gitx.Worktree) bool { return w.Prunable && samePath(w.Path, path) }) {
		return gitx.WorktreePrune(ctx, repoPath)
	}
	return nil
}

// record adds w to task.toml under the lock, replacing a record for the same folder.
func record(taskDir string, w Worktree) error {
	return Update(taskDir, func(f *File) error {
		f.Worktrees = slices.DeleteFunc(f.Worktrees, func(o Worktree) bool { return o.Dir == w.Dir })
		f.Worktrees = append(f.Worktrees, w)
		return nil
	})
}

func runInit(ctx context.Context, c *config.Config, taskDir, fullName string, res *RepoResult, stdio Stdio) {
	s, err := initrun.NewSpec(c, res.Repo, res.Path)
	if err == nil {
		s.Task, s.TaskDir, s.Log = fullName, taskDir, InitLogPath(taskDir, res.Dir)
		s.Stdin, s.Out = stdio.In, stdio.Out
		err = initrun.Run(ctx, s)
	}
	if err == nil {
		return
	}
	res.InitError = err.Error()
	res.InitHint = "cd " + res.Path + " && mh repo init"
}

// samePath compares two paths after resolving symlinks.
func samePath(a, b string) bool {
	ra, errA := realPath(a)
	rb, errB := realPath(b)
	return errA == nil && errB == nil && ra == rb
}
