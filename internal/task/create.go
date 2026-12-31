package task

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// NewOptions are the inputs of `mh task new` (design §9.4). The caller
// validates Name with ValidateName and Issues with NormalizeIssues.
type NewOptions struct {
	Name string
	// Type is a new task's, development if it's nil. For an existing one it must match
	// what it records, or without it, that type has to take mh task new.
	Type   *tasktype.Type
	Repos  []string
	Issues []string
	Base   string
	From   string
	// Profile and Roles (the --role values) apply to a new task, whose profile is its
	// type's in the config if this one is empty. For an existing one they must match
	// what it records.
	Profile string
	Roles   config.RoleOverrides
	// Tracker is the task's own choice, if any: a name that the config has. For an
	// existing task it must match what it records.
	Tracker string
	Stdio   Stdio
}

// NewResult is the outcome of task new.
type NewResult struct {
	Dir      string
	Created  bool     // task.toml didn't exist before
	Added    []string // issue references added to task.toml
	Repos    []*RepoResult
	Warnings []string
	// SharedHarness is set for a new task whose coordinator and reviewer run
	// in the same harness.
	SharedHarness string
	// Roles are set for a new task, for its type's roles that differ from the config's.
	Roles []RoleLine
	// Tracker is the task's once its worktrees are set up.
	Tracker TrackerChoice
}

// Failed reports whether any repo failed.
func (r *NewResult) Failed() bool {
	return slices.ContainsFunc(r.Repos, (*RepoResult).Failed)
}

// New creates the task, or adds to it when re-run, then sets up a worktree
// per repo. Errors are returned only when nothing per-repo could start.
func New(ctx context.Context, l *config.Loaded, o NewOptions) (*NewResult, error) {
	c := l.Config
	for _, r := range o.Repos {
		if c.Repos[r] == nil {
			return nil, fmt.Errorf("no repo named %q (nothing was changed)", r)
		}
	}
	dir := filepath.Join(c.Paths.TasksDir, o.Name)
	newType := cmp.Or(o.Type, tasktype.Development)
	var roles *File
	var merged *config.Loaded
	if !IsManaged(dir) {
		if err := checkRepos(newType, o); err != nil {
			return nil, err
		}
		var err error
		if roles, merged, err = newRoles(ctx, l, newType, o); err != nil {
			return nil, err
		}
	} else if err := CheckWindDown(dir, o.Name); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	dir, err := realPath(dir)
	if err != nil {
		return nil, err
	}
	res := &NewResult{Dir: dir}
	issues := slices.Clone(o.Issues)
	if id, ok := IssueFromSource(c, o.From); ok {
		issues = append(issues, id)
	}
	var saved File
	err = loadOrCreate(dir, o.Name, newType, func(f *File, created bool) error {
		res.Created = created
		if created {
			if roles == nil { // task.toml was there a moment ago
				return fmt.Errorf("%s was removed during the run; try again", FilePath(dir))
			}
			f.Profile, f.DefaultProfile, f.Roles = roles.Profile, roles.DefaultProfile, roles.Roles
			f.Tracker = o.Tracker
			res.SharedHarness = sharedHarness(merged, newType)
			res.Roles = changedRoles(l, merged, newType)
		} else if err := cmp.Or(checkType(dir, f, o), checkRepos(f.TaskType(), o), checkRoles(dir, f, o), checkTracker(dir, f, o)); err != nil {
			return err
		}
		res.Added = addIssues(f, issues)
		if f.Source == "" {
			f.Source = o.From
		}
		saved = *f
		return nil
	})
	if err != nil {
		return nil, err
	}
	switch {
	case res.Created:
		logWarning(&res.Warnings, dir, saved.FullName, events.TaskCreated,
			events.TaskCreatedData{Type: saved.Type, Source: saved.Source, Issues: saved.Issues, Playbook: saved.Playbook, Tracker: saved.Tracker})
	case len(res.Added) > 0:
		logWarning(&res.Warnings, dir, saved.FullName, events.IssuesAdded, events.IssuesAddedData{IDs: res.Added})
	}
	seen := map[string]bool{}
	for _, r := range o.Repos {
		if seen[r] {
			continue
		}
		seen[r] = true
		res.Repos = append(res.Repos, setupWorktree(ctx, c, dir, worktreeSpec{repo: r, dir: r, base: o.Base}, o.Stdio))
	}
	f, err := Load(dir)
	if err != nil {
		f = &saved
	}
	res.Tracker = TrackerOf(c, f)
	return res, nil
}

// checkType refuses a type other than that of an existing task, whose file is f, and mh
// task new, which names no type, for a task that it doesn't fit.
func checkType(taskDir string, f *File, o NewOptions) error {
	switch o.Type {
	case nil:
		return CheckCommand(&Entry{Name: filepath.Base(taskDir), Dir: taskDir, File: f}, "mh task new")
	case f.TaskType():
		return nil
	}
	return fmt.Errorf("%s is a %s task, not a %s task (nothing was changed)", f.nameIn(taskDir), f.TaskType().Name, o.Type.Name)
}

// checkRepos refuses repos for a task whose type has no worktrees.
func checkRepos(t *tasktype.Type, o NewOptions) error {
	if len(o.Repos) == 0 {
		return nil
	}
	return requireWorktrees(t, o.Name)
}

// AddRepo is task new's per-repo step for one more repo of a managed task.
func AddRepo(ctx context.Context, c *config.Config, e *Entry, repoName string, stdio Stdio) (*RepoResult, error) {
	if err := requireStartable(e); err != nil {
		return nil, err
	}
	if err := requireWorktrees(e.File.TaskType(), e.FullName()); err != nil {
		return nil, err
	}
	if c.Repos[repoName] == nil {
		return nil, fmt.Errorf("no repo named %q (nothing was changed)", repoName)
	}
	return setupWorktree(ctx, c, e.Dir, worktreeSpec{repo: repoName, dir: repoName}, stdio).withTracker(c, e), nil
}

// WorktreeOptions are the inputs of `mh task add-worktree`. The caller
// validates Name with ValidateName.
type WorktreeOptions struct {
	Repo, Name, Base, Branch string
}

// AddWorktree adds the parallel worktree <repo>-<name> to a managed task. The
// branch defaults to <task branch>-<name>, the base to the task's branch for
// the repo, else origin/<default>.
func AddWorktree(ctx context.Context, c *config.Config, e *Entry, o WorktreeOptions, stdio Stdio) (*RepoResult, error) {
	if err := requireStartable(e); err != nil {
		return nil, err
	}
	if err := requireWorktrees(e.File.TaskType(), e.FullName()); err != nil {
		return nil, err
	}
	r := c.Repos[o.Repo]
	if r == nil {
		return nil, fmt.Errorf("no repo named %q (nothing was changed)", o.Repo)
	}
	if r.SlowInit {
		return nil, fmt.Errorf("%s has slow_init set, so it gets no parallel worktrees; run the steps in %s one after another", o.Repo, o.Repo)
	}
	taskBranch, base := BranchName(c, o.Repo, e.File), o.Base
	if i := slices.IndexFunc(e.File.Worktrees, func(w Worktree) bool { return w.Dir == o.Repo }); i >= 0 {
		taskBranch = e.File.Worktrees[i].Branch
		if base == "" {
			base = taskBranch
		}
	}
	branch := o.Branch
	if branch == "" {
		branch = taskBranch + "-" + o.Name
	}
	return setupWorktree(ctx, c, e.Dir, worktreeSpec{repo: o.Repo, dir: o.Repo + "-" + o.Name, branch: branch, base: base, strict: true}, stdio).withTracker(c, e), nil
}

// AddIssues records issue references, already normalized, in a managed task and
// returns the ones that weren't there yet, plus warnings about logging them.
func AddIssues(e *Entry, ids []string) (added, warnings []string, err error) {
	if err := requireManaged(e); err != nil {
		return nil, nil, err
	}
	var name string
	err = Update(e.Dir, func(f *File) error {
		added = addIssues(f, ids)
		name = f.FullName
		return nil
	})
	if err == nil && len(added) > 0 {
		logWarning(&warnings, e.Dir, name, events.IssuesAdded, events.IssuesAddedData{IDs: added})
	}
	return added, warnings, err
}

func requireManaged(e *Entry) error {
	switch {
	case e.Err != nil:
		return e.Err
	case e.File == nil:
		return fmt.Errorf("%s isn't managed by mh (no %s/); re-run mh task new %s to adopt it", e.Dir, MetaDir, e.Name)
	}
	return nil
}

// requireStartable is requireManaged for commands that a task refuses while it winds down or is frozen.
func requireStartable(e *Entry) error {
	if err := requireManaged(e); err != nil {
		return err
	}
	return CheckWindDown(e.Dir, e.FullName())
}

// Find returns the task a command argument names (a name, full name or issue
// reference), or with an empty hint, the task containing cwd. Unlike `mh task
// resolve`, a hint wins over cwd without a conflict.
func Find(ctx context.Context, c *config.Config, hint, cwd string) (*Entry, error) {
	if hint != "" {
		cwd = ""
	}
	res, err := Resolve(ctx, c, hint, cwd)
	if err != nil {
		return nil, err
	}
	switch res.Status {
	case Found:
		return res.Matches[0].Entry, nil
	case Ambiguous:
		var names []string
		for _, m := range res.Matches {
			names = append(names, m.Name)
		}
		return nil, fmt.Errorf("%q matches several tasks: %s", hint, strings.Join(names, ", "))
	}
	if hint == "" {
		return nil, fmt.Errorf("%s is not inside a task folder under %s; name the task", cwd, c.Paths.TasksDir)
	}
	return nil, fmt.Errorf("no task matches %q", hint)
}
