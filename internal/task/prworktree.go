package task

import (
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
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// atPRHeads reports whether the worktrees of a task of type t, which may be nil, are at the
// heads of pull requests: the task owns no branch, and what's in them isn't trusted.
func atPRHeads(t *tasktype.Type) bool {
	return t != nil && t.Worktrees == tasktype.WorktreesPRHead
}

// GitContext returns ctx for git commands about the worktrees of the task in taskDir. f is its
// task.toml, or nil if that couldn't be read. Hooks are off where the tree's own would be
// somebody else's. A task.toml that's there but can't be read could be a review's.
func GitContext(ctx context.Context, taskDir string, f *File) context.Context {
	if f == nil {
		if _, err := os.Lstat(FilePath(taskDir)); errors.Is(err, fs.ErrNotExist) {
			return ctx
		}
	} else if !atPRHeads(f.TaskType()) {
		return ctx
	}
	return gitx.WithoutHooks(ctx)
}

// PRRefs returns the prefix of the refs that keep the reviewed commits of the task with that
// full name, in the repo of each: refs/mh/review/<task>/. Archive and Delete delete what's
// under it. What git doesn't take in a ref is escaped in the name.
func PRRefs(taskName string) string {
	var b strings.Builder
	for i := range len(taskName) {
		c := taskName[i]
		plain := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
		if c == '.' { // not at either end, next to another one, or in .lock at the end
			plain = i > 0 && i < len(taskName)-1 && taskName[i+1] != '.' && taskName[i:] != ".lock"
		}
		if plain {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return "refs/mh/review/" + b.String() + "/"
}

// AddedPRWorktree is what AddPRWorktree did.
type AddedPRWorktree struct {
	Worktree           // as task.toml records it now
	Before   *Worktree // the task's record of it until now, or nil if it's new
	Path     string    // of its folder
	Outcome  string    // Ready, Adopted, or Skipped if the task had it already
	Warnings []string
}

// AddPRWorktree adds the worktree <repo>-pr-<number> to the task in taskDir, detached at head,
// a full commit ID that the caller has fetched, and records it. No init runs, since it would
// run the author's code. A folder that's there is adopted if it's a clean, detached worktree
// of the repo at head. One that's recorded already stays as it is.
//
// The caller holds the task's lock, and f is its task.toml, as in Update. This saves f itself,
// so that what was done stays on record whatever fails later. So do the next two functions.
func AddPRWorktree(ctx context.Context, c *config.Config, taskDir string, f *File, repoName string, number int, head string) (*AddedPRWorktree, error) {
	name := f.nameIn(taskDir)
	if t := f.TaskType(); !atPRHeads(t) {
		return nil, fmt.Errorf("%s is a %s task, which has no worktrees of pull requests", name, t.Name)
	}
	if err := CheckWindDown(taskDir, name); err != nil {
		return nil, err
	}
	r := c.Repos[repoName]
	if r == nil {
		return nil, fmt.Errorf("no repo named %q", repoName)
	}
	ctx = gitx.WithoutHooks(ctx)
	if at, err := gitx.RevParse(ctx, r.Path, head); err != nil {
		return nil, fmt.Errorf("%s doesn't have the commit of pull request #%d: %w", r.Path, number, err)
	} else if at != head {
		return nil, fmt.Errorf("%q isn't a full commit ID", head)
	}

	w := Worktree{Dir: fmt.Sprintf("%s-pr-%d", repoName, number), Repo: repoName, PR: number, Head: head, Created: now()}
	res := &AddedPRWorktree{Path: filepath.Join(taskDir, w.Dir), Outcome: Ready}
	i := slices.IndexFunc(f.Worktrees, func(o Worktree) bool { return o.Dir == w.Dir })
	switch _, err := os.Lstat(res.Path); {
	case err == nil:
		if err := checkWorktreeOf(ctx, res.Path, repoName, r.Path); err != nil {
			return nil, err
		}
		if i >= 0 && f.Worktrees[i].PR == number {
			res.Worktree, res.Outcome = f.Worktrees[i], Skipped
			return res, nil
		}
		if why := readPRTree(ctx, res.Path).notAt(head, number); len(why) > 0 {
			return nil, fmt.Errorf("%s is there already and isn't taken over: %s", res.Path, strings.Join(why, ", "))
		}
		res.Outcome = Adopted
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	default:
		if err := pruneStale(ctx, r.Path, res.Path); err != nil {
			return nil, err
		}
		if err := gitx.WorktreeAddDetached(ctx, r.Path, res.Path, head); err != nil {
			return nil, err
		}
	}

	if i >= 0 {
		before := f.Worktrees[i]
		res.Before = &before
		w.Seen, w.Requested = f.Worktrees[i].Seen, f.Worktrees[i].Requested // they're about the pull request
		f.Worktrees[i] = w
	} else {
		f.Worktrees = append(f.Worktrees, w)
	}
	if err := Save(taskDir, f); err != nil {
		return nil, fmt.Errorf("%s is there but couldn't be recorded: %w", res.Path, err)
	}
	res.Worktree = w
	outcome := events.OutcomeReady
	if res.Outcome == Adopted {
		outcome = events.OutcomeAdopted
	}
	logWarning(&res.Warnings, taskDir, f.FullName, events.WorktreeAdded, events.WorktreeAddedData{
		Dir: w.Dir, Repo: w.Repo, PR: w.PR, Head: w.Head, Outcome: outcome})
	return res, nil
}

// HasPRWorktree reports whether the folder of w, a pull request's worktree that the task in
// taskDir has on record, is there. The error says why it's not the worktree that it should be.
// For a repo that isn't registered any more, any worktree will do.
func HasPRWorktree(ctx context.Context, c *config.Config, taskDir string, w Worktree) (bool, error) {
	ctx = gitx.WithoutHooks(ctx)
	path := filepath.Join(taskDir, w.Dir)
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if r := c.Repos[w.Repo]; r != nil {
		return true, checkWorktreeOf(ctx, path, w.Repo, r.Path)
	}
	return true, checkWorktree(ctx, path)
}

// MovePRWorktree moves the recorded worktree dir of a pull request to the commit head, which
// the caller has fetched, and records that. It leaves a worktree alone in which somebody has
// done something, and why then says what. The caller holds the task's lock; see AddPRWorktree.
func MovePRWorktree(ctx context.Context, taskDir string, f *File, dir, head string) (why []string, err error) {
	w, err := f.prWorktree(dir)
	if err != nil {
		return nil, err
	}
	ctx = gitx.WithoutHooks(ctx)
	path := filepath.Join(taskDir, dir)
	// Without a .git of its own, git would answer for a repo around the task.
	if fi, err := os.Lstat(filepath.Join(path, ".git")); errors.Is(err, fs.ErrNotExist) {
		return []string{"the folder is gone, or isn't a worktree any more"}, nil
	} else if err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return []string{"it isn't a worktree"}, nil
	}
	tree := readPRTree(ctx, path)
	// At head, an earlier move got as far as the reset, and only the record is missing.
	if why := tree.notAt(w.Head, w.PR); len(why) > 0 && len(tree.notAt(head, w.PR)) > 0 {
		return why, nil
	}
	if at, err := gitx.RevParse(ctx, path, head); err != nil {
		return nil, err
	} else if at != head {
		return nil, fmt.Errorf("%q isn't a full commit ID", head)
	}
	if tree.head != head {
		if err := gitx.RefreshIndex(ctx, path); err != nil {
			return nil, err
		}
		if err := gitx.ResetKeep(ctx, path, head); err != nil {
			return nil, err
		}
	}
	if w.Head == head {
		return nil, nil
	}
	w.Head = head
	if err := Save(taskDir, f); err != nil {
		return nil, fmt.Errorf("%s is at %s now, but that couldn't be recorded: %w", dir, shortSHA(head), err)
	}
	return nil, nil
}

// SetPRFacts records what a lookup found about the pull request of the worktree dir: the time
// of its newest comment, zero without any, and whether the user's review is requested. The
// caller holds the task's lock; see AddPRWorktree.
func SetPRFacts(taskDir string, f *File, dir string, seen time.Time, requested bool) error {
	w, err := f.prWorktree(dir)
	if err != nil {
		return err
	}
	w.Seen, w.Requested = seen.UTC(), requested
	return Save(taskDir, f)
}

// prWorktree returns f's record of a pull request's worktree, to change it.
func (f *File) prWorktree(dir string) (*Worktree, error) {
	i := slices.IndexFunc(f.Worktrees, func(w Worktree) bool { return w.Dir == dir && w.PR != 0 })
	if i < 0 || !isFolderName(dir) {
		return nil, fmt.Errorf("%q isn't the worktree of a pull request that the task records", dir)
	}
	return &f.Worktrees[i], nil
}

// prTree is what's in a pull request's worktree.
type prTree struct {
	dirty     bool // also with untracked files, whatever the user's config says
	operation string
	branch    string // one that the user has checked out
	head      string
	err       error // the first thing that couldn't be read; the rest is then missing
}

// readPRTree reads the worktree at path, without running a hook.
func readPRTree(ctx context.Context, path string) (t prTree) {
	ctx = gitx.WithoutHooks(ctx)
	changed, err := gitx.ChangedFiles(ctx, path)
	if err != nil {
		return prTree{err: err}
	}
	t.dirty = len(changed) > 0
	gitDir, err := gitx.GitDir(ctx, path)
	if err == nil {
		t.operation, err = gitx.Operation(gitDir)
	}
	if err == nil {
		t.branch, err = gitx.CurrentBranch(ctx, path)
	}
	if err == nil {
		t.head, err = gitx.Head(ctx, path)
	}
	t.err = err
	return t
}

// inTheWay lists what neither moving nor removing the worktree may lose, besides commits.
func (t prTree) inTheWay() (why []string) {
	if t.dirty {
		why = append(why, "uncommitted changes")
	}
	if t.operation != "" {
		why = append(why, "an unfinished "+t.operation)
	}
	if t.err != nil {
		why = append(why, t.err.Error())
	}
	return why
}

// elsewhere says that the worktree isn't at head, the commit of the pull request.
func (t prTree) elsewhere(head string, number int) string {
	what := "HEAD"
	if t.branch != "" {
		what = "branch " + t.branch
	}
	return fmt.Sprintf("%s is at %s, not at %s, the commit of pull request #%d", what, shortSHA(t.head), shortSHA(head), number)
}

// notAt says why the worktree isn't as mh left it at head.
func (t prTree) notAt(head string, number int) []string {
	why := t.inTheWay()
	switch {
	case t.err != nil:
	case t.head != head:
		why = append(why, t.elsewhere(head, number))
	case t.branch != "":
		why = append(why, "branch "+t.branch+" is checked out")
	}
	return why
}

// wouldLose says what would be lost with the worktree: changes, and commits that mh didn't fetch
// (docs/design/task-types.md §9.5). Those of the pull request stay on GitHub, and a branch
// stays in the repo at main, so neither counts. number and head are what the task records, 0
// and "" if it doesn't. err is a check that failed, which is also among the reasons.
func (t prTree) wouldLose(ctx context.Context, main, taskName string, number int, head string) (why []string, err error) {
	why = t.inTheWay()
	switch {
	case t.err != nil, t.head == head:
		return why, nil
	case head == "":
		return append(why, FileName+" has no commit for it, so mh can't tell whether it's safe to lose"), nil
	}
	refs, err := gitx.Refs(gitx.WithoutHooks(ctx), main, PRRefs(taskName))
	if err != nil {
		return append(why, err.Error()), err
	}
	if !slices.ContainsFunc(refs, func(r gitx.Ref) bool { return r.SHA == t.head }) {
		why = append(why, t.elsewhere(head, number))
	}
	return why, nil
}

func shortSHA(s string) string { return s[:min(len(s), 12)] }
