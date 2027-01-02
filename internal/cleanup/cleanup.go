// Package cleanup finds the worktrees and local branches that no active task
// owns (design M2 §9), and the review tasks that are ready to archive
// (docs/design/task-types.md §9.5).
package cleanup

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/status"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// Values of Worktree.Class.
const (
	ClassActive    = "active"    // in an active task's folder; Inspect only counts these
	ClassArchived  = "archived"  // under .archived-tasks
	ClassElsewhere = "elsewhere" // anywhere else, such as one made by hand
	ClassPrunable  = "prunable"  // the folder is gone, and only git's record is left
)

// Values of Branch.OwnerState, which is "" without an owner.
const (
	OwnerActive   = "active"
	OwnerArchived = "archived"
)

// Report is what `mh cleanup` found. Its JSON is a public interface: lists are
// never null.
type Report struct {
	Repos []*Repo `json:"repos"`
	// ReadyReviews own no branch that could show in Repos.
	ReadyReviews []ReadyReview `json:"ready_reviews"`
	Warnings     []string      `json:"warnings"` // not about one of Repos, such as unreadable tasks

	// closed has the PRs of reviews that are known to be merged or closed. It's nil
	// until askGitHub has run.
	closed map[reviewedPR]bool
}

// ReadyReview is a task for reviewing pull requests that's ready to archive.
type ReadyReview struct {
	Task    string `json:"task"`
	Command string `json:"command"` // what archives it
}

// reviewedPR is a PR that a task's worktree is for. repo is mh's name.
type reviewedPR struct {
	repo   string
	number int
}

// repo returns the report on a repo, or nil. rep may be nil.
func (rep *Report) repo(name string) *Repo {
	if rep != nil {
		for _, r := range rep.Repos {
			if r.Repo == name {
				return r
			}
		}
	}
	return nil
}

// Repo is what's left over in one repo.
type Repo struct {
	Repo            string     `json:"repo"`
	Path            string     `json:"path"`
	DefaultBranch   string     `json:"default_branch"`
	Missing         bool       `json:"missing"` // no main checkout at Path; the rest is then empty
	ActiveWorktrees int        `json:"active_worktrees"`
	Worktrees       []Worktree `json:"worktrees"`
	Branches        []Branch   `json:"branches"`
	Warnings        []string   `json:"warnings"`

	remoteHeads map[string]bool // nil when the remote couldn't be reached
	target      string          // the ref of origin/<default>, or "" if there's none
	prs         *pullRequests   // set once every repo has been classified
	unknownUse  []Problem       // worktrees that may have more branches in use than mh could find

	folders map[string]*task.Entry // active tasks by the resolved path of their worktrees of the repo
}

// Worktree is one of the repo's linked worktrees. With an Error, a false Dirty
// and a zero Ignored don't mean that there's nothing to lose.
type Worktree struct {
	Path    string `json:"path"`
	Class   string `json:"class"`
	Task    string `json:"task"`   // the archived task whose folder it's in, or ""
	Branch  string `json:"branch"` // "" when detached
	Head    string `json:"head"`
	Dirty   bool   `json:"dirty"` // also with an Autostash, if the folder still exists
	Locked  bool   `json:"locked"`
	Ignored int    `json:"ignored"` // how many IgnoredPaths there are
	Verdict string `json:"verdict"` // of a detached HEAD, or ""
	Error   string `json:"error"`   // why it couldn't be inspected; "missing" if the folder is gone and it isn't prunable

	// IgnoredPaths go with the worktree. A folder ignored as a whole is one path.
	IgnoredPaths []string `json:"ignored_paths"`

	// Autostash is the commit with the changes that an unfinished rebase set aside, or "".
	Autostash string `json:"autostash"`

	adminDir string // git's state of it, in the main checkout's .git/worktrees
}

const errMissing = "missing"

// Branch is a local branch other than the default one.
type Branch struct {
	Branch         string   `json:"branch"`
	SHA            string   `json:"sha"`
	Owner          string   `json:"owner"` // task name, or ""
	OwnerState     string   `json:"owner_state"`
	Verdict        string   `json:"verdict"`   // landing.Unique also when the check failed, which is a warning
	Commits        int      `json:"commits"`   // for unique: those in neither origin/<default> nor the pushed branch
	Worktrees      []string `json:"worktrees"` // where it's in use; Inspect's Repo.Worktrees lacks the main checkout and active tasks' worktrees
	ReadyToArchive bool     `json:"ready_to_archive"`

	// PR is nil if there's none, and for a branch that's landed or contained, mostly
	// because nobody asked.
	PR *PullRequest `json:"pr"`

	unchecked bool // the check failed

	// removable is the worktree that the active owner recorded it for, if
	// mh task rm-worktree takes that, or "".
	removable string
}

// Inspect reports on the named repos and the reviews of their PRs, or on all of them. It
// fetches every branch of each repo, asks GitHub about the PRs, and changes nothing else.
func Inspect(ctx context.Context, c *config.Config, repos []string) (*Report, error) {
	rep, _, err := scan(ctx, c, repos, nil)
	if err != nil {
		return nil, err
	}
	for _, r := range rep.Repos {
		r.Worktrees = slices.DeleteFunc(r.Worktrees, func(w Worktree) bool { return w.Class == ClassActive })
		r.Branches = slices.DeleteFunc(r.Branches, func(b Branch) bool { return b.OwnerState == OwnerActive && !b.ReadyToArchive })
	}
	return rep, nil
}

// scan is Inspect with everything that active tasks own. Those worktrees have no
// state, and those branches no verdict unless their task is ready to archive.
// With before, an earlier scan of the same repos, nothing is fetched again, nor is GitHub
// asked.
func scan(ctx context.Context, c *config.Config, names []string, before *Report) (*Report, *inventory, error) {
	all := len(names) == 0
	if all {
		names = slices.Sorted(maps.Keys(c.Repos))
	}
	for _, n := range names {
		if c.Repos[n] == nil {
			return nil, nil, fmt.Errorf("no repo named %q", n)
		}
	}
	rep := &Report{Repos: []*Repo{}, ReadyReviews: []ReadyReview{}, Warnings: []string{}}
	if before != nil {
		rep.closed = before.closed
	}
	for i, n := range names {
		if !slices.Contains(names[:i], n) {
			rep.Repos = append(rep.Repos, openRepo(ctx, n, c.Repos[n], before.repo(n)))
		}
	}
	// After all the fetches: a task is only ready to archive if it has landed in every repo.
	inv, err := takeInventory(c, rep)
	if err != nil {
		return nil, nil, err
	}
	for _, r := range rep.Repos {
		if r.Missing {
			continue
		}
		if err := inv.classify(ctx, r); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", r.Repo, err)
		}
	}
	reviews := slices.DeleteFunc(slices.Clone(inv.active), func(e *task.Entry) bool {
		return !inv.reviews[e] || !all && !inv.hasPRHere(e)
	})
	for _, e := range reviews {
		inv.readyToArchive(ctx, e) // notes the PRs that it depends on
	}
	inv.askGitHub(ctx, before)
	if err := inv.readyWithPRs(ctx); err != nil {
		return nil, nil, err
	}
	for _, r := range rep.Repos {
		inv.applyPRs(ctx, r)
	}
	for _, e := range reviews {
		if inv.readyToArchive(ctx, e) {
			rep.ReadyReviews = append(rep.ReadyReviews, ReadyReview{e.FullName(), archiveCommand(e.FullName())})
		}
	}
	return rep, inv, ctx.Err()
}

// warn adds a warning, once: a PR's head can be needed for more than one reason.
func (r *Repo) warn(format string, args ...any) {
	if w := fmt.Sprintf(format, args...); !slices.Contains(r.Warnings, w) {
		r.Warnings = append(r.Warnings, w)
	}
}

// openRepo finds the repo's main checkout, and fetches unless an earlier scan did.
func openRepo(ctx context.Context, name string, rc *config.Repo, fetched *Repo) *Repo {
	r := &Repo{Repo: name, Path: rc.Path, DefaultBranch: rc.DefaultBranch, Worktrees: []Worktree{}, Branches: []Branch{}, Warnings: []string{}}
	if _, err := os.Stat(rc.Path); errors.Is(err, fs.ErrNotExist) {
		r.Missing = true
		return r
	}
	if _, err := repo.MainCheckout(ctx, rc.Path); err != nil {
		r.Missing = true
		r.warn("%v", err)
		return r
	}
	if fetched != nil {
		r.remoteHeads = fetched.remoteHeads
	} else if heads, err := gitx.RemoteHeads(ctx, rc.Path); err != nil {
		r.warn("%v; checking against local refs", err)
	} else {
		r.remoteHeads = heads
		if err := gitx.FetchAll(ctx, rc.Path); err != nil {
			r.warn("%v; checking against local refs", err)
		}
	}
	r.DefaultBranch = gitx.DefaultBranch(ctx, rc.Path, rc.DefaultBranch)
	return r
}

// inventory is what mh knows about tasks, active and archived.
type inventory struct {
	c        *config.Config
	report   *Report
	active   []*task.Entry
	archived []*task.Entry // the last archived first
	// landings are those of every task. A record only counts while its commit is
	// in origin/<default>, so it's evidence whoever wrote it.
	landings   []landing.Record
	landedFrom map[string]bool // the paths of the worktrees that they name
	ready      map[*task.Entry]bool
	wantsPRs   map[*task.Entry]bool // tasks that a merged PR, or a closed one, could make ready

	// reviews are the active tasks whose worktrees are at the heads of PRs. They own no branch,
	// not even one that's checked out there, and the trees are other people's.
	reviews  map[*task.Entry]bool
	owners   []*task.Entry // the other active tasks
	reviewed []reviewedPR  // those to ask GitHub about
}

func takeInventory(c *config.Config, rep *Report) (*inventory, error) {
	inv := &inventory{c: c, report: rep, landedFrom: map[string]bool{}, ready: map[*task.Entry]bool{}, wantsPRs: map[*task.Entry]bool{}, reviews: map[*task.Entry]bool{}}
	var err error
	if inv.active, err = task.List(c.Paths.TasksDir); err != nil {
		return nil, err
	}
	if inv.archived, err = task.ListArchived(c.Paths.TasksDir); err != nil {
		return nil, err
	}
	for _, e := range inv.active {
		if t, err := e.Type(); err == nil && t != nil && t.Worktrees == tasktype.WorktreesPRHead {
			inv.reviews[e] = true
		} else {
			inv.owners = append(inv.owners, e)
		}
	}
	warn := func(format string, args ...any) {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf(format, args...))
	}
	unreadable := func(state string, entries []*task.Entry) {
		for _, e := range entries {
			if e.Err != nil {
				warn("%s task %s: %v; its branches may be listed as unowned", state, e.FullName(), e.Err)
			}
		}
	}
	unreadable(OwnerActive, inv.active)
	unreadable(OwnerArchived, inv.archived)
	for _, e := range slices.Concat(inv.active, inv.archived) {
		landings, err := landing.Load(e.Dir)
		if err != nil {
			warn("task %s: %v; checking without its landings", e.FullName(), err)
		}
		inv.landings = append(inv.landings, landings...)
		for _, l := range landings {
			inv.landedFrom[filepath.Join(e.Dir, l.Worktree)] = true
		}
	}
	return inv, nil
}

// readyToArchive reports whether an active task is.
func (inv *inventory) readyToArchive(ctx context.Context, e *task.Entry) bool {
	ready, known := inv.ready[e]
	if !known {
		var err error
		if ready, err = status.Ready(ctx, inv.c, e, inv.mergedPRs(e), inv.closedPRs(e)); err != nil {
			inv.warn("task %s: checking whether it's ready to archive: %v", e.FullName(), err)
		}
		inv.ready[e] = ready
	}
	return ready
}

// warn adds a warning that isn't about one of the report's repos, once.
func (inv *inventory) warn(format string, args ...any) {
	if w := fmt.Sprintf(format, args...); !slices.Contains(inv.report.Warnings, w) {
		inv.report.Warnings = append(inv.report.Warnings, w)
	}
}

// classify fills in the repo's worktrees and branches.
func (inv *inventory) classify(ctx context.Context, r *Repo) error {
	list, err := gitx.WorktreeList(ctx, r.Path)
	if err != nil {
		return err
	}
	unknownUse := func(path string, err error) {
		r.unknownUse = append(r.unknownUse, Problem{path, fmt.Sprintf("mh can't tell which branches are in use there: %v", err)})
	}
	adminDirs, unreadable := gitx.AdminDirs(ctx, r.Path, list)
	for _, err := range unreadable {
		r.warn("%v", err)
		unknownUse(r.Path, err)
	}
	if _, known, err := gitx.BranchExists(ctx, r.Path, r.DefaultBranch); err != nil {
		return err
	} else if !known {
		r.warn("there's no origin/%s, so nothing counts as landed or pushed", r.DefaultBranch)
	} else {
		r.target = "refs/remotes/origin/" + r.DefaultBranch
	}

	inUse := map[string][]string{}     // paths by branch
	holder := map[string]*task.Entry{} // the active task that has the branch in use in its folder
	r.folders = map[string]*task.Entry{}
	for i, g := range list {
		path := gitx.RealPath(g.Path)
		e := containing(inv.active, path)
		ctx := ctx
		if e == nil { // it can be what's left of a review
			ctx = gitx.WithoutHooks(ctx)
		} else {
			ctx = task.GitContext(ctx, e.Dir, e.File)
		}
		_, statErr := os.Lstat(g.Path)
		gone := errors.Is(statErr, fs.ErrNotExist)
		var problem error
		if adminDirs[i] == "" {
			problem = errors.New("mh can't find git's record of it")
		} else if !gone && i > 0 {
			problem = gitx.CheckWorktree(ctx, adminDirs[i], g.Path)
		}
		var used []string
		if adminDirs[i] == "" {
			unknownUse(g.Path, problem)
			if g.Branch != "" {
				used = []string{g.Branch}
			}
		} else if used, err = gitx.BranchesInUse(adminDirs[i], g.Branch); err != nil {
			unknownUse(g.Path, err)
			problem = cmp.Or(problem, err)
		}
		for _, b := range used {
			inUse[b] = append(inUse[b], g.Path)
		}
		if i == 0 { // the main checkout
			if problem != nil {
				r.warn("main checkout: %v", problem)
			}
			continue
		}

		w := Worktree{Path: g.Path, Branch: g.Branch, Head: g.Head, Locked: g.Locked, IgnoredPaths: []string{}, adminDir: adminDirs[i]}
		if e != nil {
			w.Class = ClassActive
			if problem != nil {
				w.Error = problem.Error()
				r.warn("%s: %v", g.Path, problem)
			}
			r.folders[path] = e
			if !inv.reviews[e] {
				for _, b := range used {
					holder[b] = e
				}
			}
			r.ActiveWorktrees++
			r.Worktrees = append(r.Worktrees, w)
			continue
		}
		switch {
		case under(gitx.RealPath(filepath.Join(inv.c.Paths.TasksDir, task.ArchivedDir)), path):
			w.Class = ClassArchived
			if e := containing(inv.archived, path); e != nil {
				w.Task = e.FullName()
			}
		case gone && (g.Prunable || g.Locked):
			w.Class = ClassPrunable
		default:
			// Also if git calls it prunable, which it does as soon as .git is gone.
			w.Class = ClassElsewhere
		}
		if w.adminDir != "" {
			w.Autostash, err = gitx.Autostash(w.adminDir)
			problem = cmp.Or(problem, err)
			w.Dirty = w.Autostash != "" && !gone
		}
		if !gone && problem == nil {
			var changed, ignored []string
			changed, ignored, problem = gitx.WorktreeFiles(ctx, g.Path)
			w.IgnoredPaths = append(w.IgnoredPaths, ignored...)
			w.Dirty, w.Ignored = w.Dirty || len(changed) > 0, len(w.IgnoredPaths)
		}
		switch {
		case problem != nil:
			w.Error = problem.Error()
		case gone && w.Class != ClassPrunable:
			w.Error = errMissing
		}
		if g.Detached {
			v, err := inv.safe(ctx, r, g.Head, "", nil)
			if err != nil && w.Error == "" {
				w.Error = err.Error()
			}
			w.Verdict = string(v)
		}
		r.Worktrees = append(r.Worktrees, w)
	}

	branches, err := gitx.Branches(ctx, r.Path)
	if err != nil {
		return err
	}
	for _, g := range branches {
		if g.Name == r.DefaultBranch {
			continue
		}
		b := Branch{Branch: g.Name, SHA: g.SHA, Worktrees: append([]string{}, inUse[g.Name]...)}
		e, recorded := recorder(inv.owners, r.Repo, g.Name, r.folders)
		if e == nil {
			e = holder[g.Name]
		}
		if e != nil {
			b.Owner, b.OwnerState = e.FullName(), OwnerActive
			if e.File != nil && e.File.Extra(recorded) && !inv.landedFrom[filepath.Join(e.Dir, recorded.Dir)] {
				b.removable = recorded.Dir
			}
			if b.ReadyToArchive = inv.readyToArchive(ctx, e); !b.ReadyToArchive {
				r.Branches = append(r.Branches, b)
				continue
			}
		} else if e, _ := recorder(inv.archived, r.Repo, g.Name, nil); e != nil {
			b.Owner, b.OwnerState = e.FullName(), OwnerArchived
		}

		if err := inv.check(ctx, r, &b); err != nil {
			return err
		}
		r.Branches = append(r.Branches, b)
	}
	return nil
}

// safe is landing.Safe for a commit of the repo.
func (inv *inventory) safe(ctx context.Context, r *Repo, rev, pushed string, prs landing.PRs) (landing.Verdict, error) {
	if r.target == "" {
		return landing.Unique, nil
	}
	return landing.Safe(ctx, r.Path, rev, pushed, r.target, landing.ForRepo(inv.landings, r.Repo), prs)
}

// check fills in b's verdict.
func (inv *inventory) check(ctx context.Context, r *Repo, b *Branch) error {
	pushed := ""
	if r.remoteHeads == nil || r.remoteHeads[b.Branch] {
		_, tracked, err := gitx.BranchExists(ctx, r.Path, b.Branch)
		if err != nil {
			return err
		}
		if tracked {
			pushed = "refs/remotes/origin/" + b.Branch
		}
	}
	// By SHA, so that the verdict is about the commit in the report.
	v, err := inv.safe(ctx, r, b.SHA, pushed, nil)
	if err != nil {
		b.unchecked = true
		r.warn("checking branch %s: %v", b.Branch, err)
	} else if v == landing.Unique && r.target != "" {
		refs := []string{r.target}
		if pushed != "" {
			refs = append(refs, pushed)
		}
		if b.Commits, err = gitx.CountMissing(ctx, r.Path, b.SHA, refs...); err != nil {
			return err
		}
	}
	b.Verdict = string(v)
	return nil
}

// recorder returns the first of entries whose task.toml records branch for the
// repo, and the worktree it's recorded for, which is the main one for a [[branches]] record.
// folders are the tasks' worktrees that git says are the repo's, which also finds a task that
// recorded the repo under an earlier name.
func recorder(entries []*task.Entry, repoName, branch string, folders map[string]*task.Entry) (*task.Entry, task.Worktree) {
	for _, e := range entries {
		if e.File == nil {
			continue
		}
		for _, w := range e.File.Worktrees {
			if w.Branch == branch && recordedFor(e, w.Dir, w.Repo, repoName, folders) {
				return e, w
			}
		}
		for _, b := range e.File.Branches {
			if b.Branch == branch && recordedFor(e, b.Repo, b.Repo, repoName, folders) {
				return e, task.Worktree{Dir: b.Repo, Repo: b.Repo, Branch: b.Branch}
			}
		}
	}
	return nil, task.Worktree{}
}

// recordedFor reports whether what e records for its folder dir and a repo is about the
// repo repoName, by that name or by the folder.
func recordedFor(e *task.Entry, dir, recorded, repoName string, folders map[string]*task.Entry) bool {
	return recorded == repoName || folders[filepath.Join(e.Dir, dir)] == e
}

// containing returns the entry whose folder has path, which is resolved.
func containing(entries []*task.Entry, path string) *task.Entry {
	for _, e := range entries {
		if under(e.Dir, path) {
			return e
		}
	}
	return nil
}

// under reports whether path is dir or in it. Both are resolved.
func under(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}
