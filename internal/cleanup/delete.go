package cleanup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/task"
)

// Request is what to delete.
type Request struct {
	Branches  []Target
	Worktrees []string // absolute paths
	Force     bool     // also delete commits that are nowhere else; it lifts no other check
}

// Target is a branch of a registered repo.
type Target struct{ Repo, Branch string }

func (t Target) String() string { return t.Repo + ":" + t.Branch }

// Problem is a reason to delete nothing.
type Problem struct {
	Item    string // <repo>:<branch>, a path, or a task
	Message string
}

// Plan is what a Request comes to. With Problems, the rest is incomplete.
type Plan struct {
	Report    *Report // the repos involved, for their warnings
	Worktrees []PlannedWorktree
	Branches  []PlannedBranch
	Problems  []Problem

	c   *config.Config
	req Request
}

type PlannedWorktree struct {
	Repo *Repo
	Worktree
	// Lost has the commits that nothing keeps once the request is carried out: its
	// detached HEAD, and its Autostash if the folder is gone.
	Lost []string
}

type PlannedBranch struct {
	Repo *Repo
	Branch
}

// Result is what Delete did: either Problems, or what it deleted.
type Result struct {
	Problems  []Problem
	Worktrees []PlannedWorktree
	Branches  []PlannedBranch
	// Partial says that a worktree that isn't in Worktrees may have lost files,
	// since git was killed while removing it.
	Partial bool
}

// Restore returns a shell command for each commit that had only the deleted
// things to keep it, or a branch of its own.
func (r *Result) Restore() []string {
	var lines []string
	add := func(repo *Repo, branch, sha string) {
		line := gitx.CommandLine(repo.Path, []string{"branch", branch, sha})
		if !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	for _, w := range r.Worktrees {
		for _, sha := range w.Lost {
			add(w.Repo, "restored-"+sha[:min(12, len(sha))], sha)
		}
	}
	for _, b := range r.Branches {
		add(b.Repo, b.Branch.Branch, b.SHA)
	}
	return lines
}

// Check finds what req names, and everything that speaks against deleting it.
// It fetches the repos involved and asks GitHub about them, and changes nothing else.
func Check(ctx context.Context, c *config.Config, req Request) (*Plan, error) {
	return check(ctx, c, req, nil)
}

// Delete checks the plan again, without fetching or asking GitHub, and then deletes
// everything in it, or nothing if there's a problem now. An error stops it halfway;
// the Result then has what was deleted before.
func Delete(ctx context.Context, plan *Plan) (*Result, error) {
	if len(plan.Problems) > 0 {
		return &Result{Problems: plan.Problems}, nil
	}
	now, err := check(ctx, plan.c, plan.req, plan.Report)
	if err != nil {
		return &Result{}, err
	}
	if len(now.Problems) == 0 {
		now.Problems = moved(plan, now)
	}
	if len(now.Problems) > 0 {
		return &Result{Problems: now.Problems}, nil
	}

	// A signal lets the running git finish and stops after it, so that what was
	// deleted still gets reported.
	signalled, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	ctx = context.WithoutCancel(ctx)
	res := &Result{}
	left := slices.Clone(now.Worktrees)
	for _, w := range now.Worktrees {
		if signalled.Err() != nil {
			return res, errInterrupted
		}
		err := gitx.WorktreeRemove(gitx.WithoutHooks(ctx), w.Repo.Path, w.Path, false)
		// git may drop the record in spite of an error. With several for one path, it takes any of them.
		dropped := slices.IndexFunc(left, func(o PlannedWorktree) bool { return gone(filepath.Join(o.adminDir, "gitdir")) })
		if dropped >= 0 {
			res.Worktrees = append(res.Worktrees, left[dropped])
			left = slices.Delete(left, dropped, dropped+1)
		}
		if err != nil {
			var ge *gitx.Error
			res.Partial = dropped < 0 && (!errors.As(err, &ge) || ge.ExitCode < 0)
			return res, err
		}
	}
	for _, b := range now.Branches {
		if signalled.Err() != nil {
			return res, errInterrupted
		}
		sha, err := gitx.RevParse(ctx, b.Repo.Path, "refs/heads/"+b.Branch.Branch)
		if err != nil {
			return res, err
		}
		if sha != b.SHA {
			return res, fmt.Errorf("%s:%s moved from %s to %s meanwhile", b.Repo.Repo, b.Branch.Branch, b.SHA, sha)
		}
		if err := gitx.DeleteBranch(ctx, b.Repo.Path, b.Branch.Branch); err != nil {
			if local, _, e := gitx.BranchExists(ctx, b.Repo.Path, b.Branch.Branch); e == nil && !local {
				res.Branches = append(res.Branches, b)
			}
			return res, err
		}
		res.Branches = append(res.Branches, b)
	}
	return res, nil
}

var errInterrupted = errors.New("interrupted")

// moved compares two plans for the same request, neither with problems.
func moved(was, now *Plan) []Problem {
	var problems []Problem
	for _, w := range now.Worktrees {
		if !slices.ContainsFunc(was.Worktrees, func(o PlannedWorktree) bool {
			return o.Path == w.Path && o.Repo.Repo == w.Repo.Repo && o.Head == w.Head && o.Branch == w.Branch && o.Autostash == w.Autostash
		}) {
			problems = append(problems, Problem{w.Path, "changed since it was checked; it's now at " + w.Head})
		}
	}
	for _, b := range now.Branches {
		if !slices.ContainsFunc(was.Branches, func(o PlannedBranch) bool {
			return o.Branch.Branch == b.Branch.Branch && o.Repo.Repo == b.Repo.Repo && o.SHA == b.SHA
		}) {
			problems = append(problems, Problem{b.Repo.Repo + ":" + b.Branch.Branch, "changed since it was checked; it's now at " + b.SHA})
		}
	}
	return problems
}

func (p *Plan) problem(item, format string, args ...any) {
	pr := Problem{item, fmt.Sprintf(format, args...)}
	if !slices.Contains(p.Problems, pr) { // two records can have the same path
		p.Problems = append(p.Problems, pr)
	}
}

// checker has what the checks of one item need to know about the others.
type checker struct {
	*Plan
	inv *inventory
	// named has the worktrees and branches in the request, by key.
	worktrees, branches map[string]bool
	inside              []place
	unreadable          []error // about records of any repo, whose worktrees could be inside too
}

// place is a folder that mustn't go along with a worktree that has it inside.
type place struct{ path, what string }

// key tells items of repos apart, also if two names lead to one checkout.
func key(repoPath, item string) string { return gitx.RealPath(repoPath) + "\x00" + item }

func check(ctx context.Context, c *config.Config, req Request, before *Report) (*Plan, error) {
	k := &checker{Plan: &Plan{Report: &Report{}, c: c, req: req}, worktrees: map[string]bool{}, branches: map[string]bool{}}
	var repos []string
	var branches []Target
	for _, t := range req.Branches {
		rc := c.Repos[t.Repo]
		if rc == nil {
			k.problem(t.String(), "no repo named %q", t.Repo)
			continue
		}
		if id := key(rc.Path, t.Branch); !k.branches[id] {
			k.branches[id] = true
			branches = append(branches, t)
			repos = append(repos, t.Repo)
		}
	}
	located := k.locate(ctx)
	for _, w := range located {
		repos = append(repos, w.repo)
	}
	if len(repos) == 0 { // to scan, that would mean all of them
		return k.Plan, ctx.Err()
	}
	var err error
	if k.Report, k.inv, err = scan(ctx, c, repos, before); err != nil {
		return nil, err
	}
	for _, e := range slices.Concat(k.inv.active, k.inv.archived) {
		k.inside = append(k.inside, place{e.Dir, "the folder of task " + e.FullName()})
	}
	byName := map[string]*Repo{}
	for _, r := range k.Report.Repos {
		byName[r.Repo] = r
	}

	for _, w := range located {
		if err := k.checkWorktree(ctx, byName[w.repo], w.path); err != nil {
			return nil, err
		}
	}
	for _, t := range branches {
		k.checkBranch(ctx, byName[t.Repo], t)
	}
	for _, r := range k.Report.Repos {
		if slices.ContainsFunc(branches, func(t Target) bool { return t.Repo == r.Repo }) {
			for _, p := range r.unknownUse {
				k.problem(p.Item, "%s", p.Message)
			}
		}
	}
	if len(branches) > 0 {
		if err := k.checkTasks(); err != nil {
			return nil, err
		}
	}
	return k.Plan, ctx.Err()
}

type location struct{ repo, path string }

// locate looks the named worktrees up in every registered repo, and returns
// their repos and a path that git has for each.
func (k *checker) locate(ctx context.Context) []location {
	if len(k.req.Worktrees) == 0 {
		return nil
	}
	found := map[string]location{} // by resolved path
	mains := map[string]string{}
	var unlisted []string
	for _, name := range slices.Sorted(maps.Keys(k.c.Repos)) {
		main := k.c.Repos[name].Path
		// openRepo doesn't take anything but a main checkout, so nothing is found
		// through such a repo. Its worktrees still mustn't go along with another.
		_, err := repo.MainCheckout(ctx, main)
		usable := err == nil
		list, err := gitx.WorktreeList(ctx, main)
		if err != nil || !usable {
			unlisted = append(unlisted, name)
		}
		adminDirs, unreadable := gitx.AdminDirs(ctx, main, list)
		k.unreadable = append(k.unreadable, unreadable...)
		for i, g := range list {
			path := gitx.RealPath(g.Path)
			if i == 0 {
				if usable {
					mains[path] = name
				}
				k.inside = append(k.inside, place{path, "the main checkout of repo " + name})
				continue
			}
			k.inside = append(k.inside, place{path, "the worktree " + g.Path})
			if !usable {
				continue
			}
			// Another repo may have a stale record for the same path.
			if w, dup := found[path]; !dup || w.repo != name && adminDirs[i] != "" && gitx.CheckWorktree(gitx.WithoutHooks(ctx), adminDirs[i], g.Path) == nil {
				found[path] = location{name, g.Path}
			}
		}
	}
	var located []location
	seen := map[string]bool{}
	for _, named := range k.req.Worktrees {
		path := gitx.RealPath(named)
		if seen[path] {
			continue
		}
		seen[path] = true
		w, ok := found[path]
		switch {
		case mains[path] != "":
			k.problem(named, "it's the main checkout of repo %s", mains[path])
		case !ok && len(unlisted) > 0:
			k.problem(named, "not a worktree of a registered repo, but mh couldn't list those of %s", strings.Join(unlisted, ", "))
		case !ok:
			k.problem(named, "not a worktree of a registered repo")
		default:
			k.worktrees[key(k.c.Repos[w.repo].Path, path)] = true
			located = append(located, w)
		}
	}
	return located
}

// checkWorktree checks every record that the repo has for the path. git means
// any of them by it, so they only go together.
func (k *checker) checkWorktree(ctx context.Context, r *Repo, path string) error {
	real, known := gitx.RealPath(path), false
	for _, w := range r.Worktrees {
		if gitx.RealPath(w.Path) != real {
			continue
		}
		known = true
		if err := k.checkRecord(ctx, PlannedWorktree{Repo: r, Worktree: w}, real); err != nil {
			return err
		}
	}
	if !known {
		k.problem(path, "repo %s no longer has this worktree", r.Repo)
	}
	return nil
}

func (k *checker) checkRecord(ctx context.Context, w PlannedWorktree, real string) error {
	i := len(k.Worktrees)
	k.Worktrees = append(k.Worktrees, w)
	if e := containing(k.inv.active, real); e != nil {
		k.problem(w.Path, "in the folder of active task %s%s", e.FullName(), k.archiveHint(ctx, e))
		return nil
	}
	if w.Locked {
		k.problem(w.Path, "locked; git worktree unlock lifts that")
	}
	if w.Error != "" && w.Error != errMissing {
		k.problem(w.Path, "mh can't inspect it: %s", w.Error)
	}
	if w.Dirty {
		k.problem(w.Path, "has modified or untracked files, or changes that a rebase set aside")
	}
	// git only looks at files that it doesn't ignore, so it would delete these too.
	for _, in := range k.inside {
		if in.path != real && under(real, in.path) && !gone(in.path) {
			k.problem(w.Path, "%s is inside it", in.what)
		}
	}
	if !gone(real) {
		for _, err := range k.unreadable {
			k.problem(w.Path, "another worktree may be inside it: %v", err)
		}
	}
	lost := func(sha, format string, args ...any) error {
		keepers, err := gitx.BranchesWith(ctx, w.Repo.Path, sha)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(keepers, func(b string) bool { return !k.branches[key(w.Repo.Path, b)] }) {
			return nil
		}
		k.Worktrees[i].Lost = append(k.Worktrees[i].Lost, sha)
		if !k.req.Force {
			k.problem(w.Path, format, args...)
		}
		return nil
	}
	if w.Verdict == string(landing.Unique) {
		if err := lost(w.Head, "its detached HEAD %s has commits that aren't in origin/%s or in a branch that stays; --force removes it anyway", w.Head, w.Repo.DefaultBranch); err != nil {
			return err
		}
	}
	if w.Autostash != "" && !w.Dirty { // the folder is gone, so the rebase can't be finished
		return lost(w.Autostash, "only its record has commit %s, the changes that an unfinished rebase set aside; --force removes it anyway", w.Autostash)
	}
	return nil
}

func (k *checker) checkBranch(ctx context.Context, r *Repo, t Target) {
	item := t.String()
	if r.Missing {
		k.problem(item, "repo %s has no main checkout at %s", r.Repo, r.Path)
		return
	}
	if t.Branch == r.DefaultBranch {
		k.problem(item, "it's the default branch")
		return
	}
	i := slices.IndexFunc(r.Branches, func(b Branch) bool { return b.Branch == t.Branch })
	if i < 0 {
		k.problem(item, "no such branch")
		return
	}
	b := r.Branches[i]
	k.Branches = append(k.Branches, PlannedBranch{r, b})
	if b.OwnerState == OwnerActive {
		hint := ""
		if b.ReadyToArchive {
			hint = archiveHint(b.Owner)
		} else if b.removable != "" {
			hint = "; " + task.RmWorktreeHint(b.Owner, b.removable)
		}
		k.problem(item, "belongs to active task %s%s", b.Owner, hint)
		return
	}
	for _, path := range b.Worktrees {
		i := slices.IndexFunc(r.Worktrees, func(w Worktree) bool { return w.Path == path })
		switch {
		case i < 0:
			k.problem(item, "in use in the main checkout, %s", path)
		case r.Worktrees[i].Class == ClassActive: // a review's, which doesn't own the branch
			k.problem(item, "in use in %s, in the folder of active task %s", path, containing(k.inv.active, gitx.RealPath(path)).FullName())
		case !k.worktrees[key(r.Path, gitx.RealPath(path))]:
			k.problem(item, "in use in %s; to delete both, name that with --worktree", path)
		}
	}
	if b.Verdict == string(landing.Unique) && !k.req.Force {
		if b.Commits == 0 { // the warnings say why
			k.problem(item, "mh can't tell whether its commits are anywhere else; --force deletes it anyway")
		} else {
			k.problem(item, "has commits that aren't in origin/%s or pushed to origin/%s: %d; --force deletes it anyway", r.DefaultBranch, b.Branch, b.Commits)
		}
	}
}

// checkTasks refuses branches while it's unknown what some active task owns.
func (k *checker) checkTasks() error {
	const unknown = "can't be read, so mh doesn't know which branches it owns"
	for _, e := range k.inv.active {
		if e.Err != nil {
			k.problem("active task "+e.FullName(), "its task.toml %s: %v", unknown, e.Err)
		}
	}
	// task.List skips a folder that it can't look into.
	dirs, err := os.ReadDir(k.c.Paths.TasksDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, d := range dirs {
		if !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		dir := filepath.Join(k.c.Paths.TasksDir, d.Name())
		if _, err := os.Stat(filepath.Join(dir, task.MetaDir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			k.problem(dir, "it %s: %v", unknown, err)
		}
	}
	return nil
}

func (k *checker) archiveHint(ctx context.Context, e *task.Entry) string {
	if !k.inv.readyToArchive(ctx, e) {
		return ""
	}
	return archiveHint(e.FullName())
}

func archiveHint(name string) string {
	return ", which is ready to archive: " + archiveCommand(name)
}

func archiveCommand(name string) string { return "mh task archive " + name }

func gone(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}
