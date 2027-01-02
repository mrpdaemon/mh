package task

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// ArchiveFileName is written to .mh/ of an archived task.
const ArchiveFileName = "archive.toml"

// ArchiveFile is the content of .mh/archive.toml (design §9.6).
type ArchiveFile struct {
	OriginalPath string    `toml:"original_path"`
	Archived     time.Time `toml:"archived"`
	// Claude Code's transcript folders for the task folder and each worktree;
	// they may not exist.
	ClaudeTranscripts []string `toml:"claude_transcripts"`
	// Full name of the task this one continues in, if any (design M2 §9.3).
	AbsorbedBy string `toml:"absorbed_by,omitempty"`
}

// PRQuery says which PRs a check of branches needs.
type PRQuery struct {
	Main     string       // the repo's main checkout
	Branches []string     // all of the task's in the repo, also those that are gone
	Warn     func(string) // called with what couldn't be looked up
}

// FindPRs returns the merged PRs that landing.Safe may count, or nil if the repo has
// none. A check may call the result several times, so it has to remember its answer.
// The task package can't look any up itself: hooks use it, and they stay offline.
type FindPRs func(PRQuery) landing.PRs

// TeardownOptions are the settings of Archive and Delete.
type TeardownOptions struct {
	Force bool // go ahead despite problems; live sessions still stop the teardown
	Stop  bool // end the live sessions first
	// PaneProgram, if set, returns what to end before the teardown can go on, since it
	// may be a coordinator without a session record: a program, "the coordinator" while
	// that's still starting, or "" for nothing. Like a live session, it stops the
	// teardown even with force, but Stop can't end it. It's called only if no recorded
	// coordinator is live.
	PaneProgram func() string
	// AbsorbedBy is the active task this one continues in: work that it has is
	// safe to lose here. Archive only.
	AbsorbedBy *Entry
	PRs        FindPRs // nil: pull requests don't count
}

// TeardownResult is the outcome of Archive or Delete.
type TeardownResult struct {
	Name string
	Dir  string
	// Problems found by the preflight. Without force they stop the teardown.
	Problems []string
	Warnings []string
	// Notes are branches kept on purpose.
	Notes []string
	// Sessions are live, and stop the teardown even with force. With the Stop
	// option they started after the others were stopped, if StopResult is set.
	Sessions []*session.Record
	// PaneProgram is what the option of that name returned.
	PaneProgram string
	// StopResult is what stopping the sessions did, or nil if that wasn't tried.
	// StopErr can be set even when it succeeded.
	StopResult *session.StopResult
	StopErr    error
	// Refused means that nothing was changed, except for any stopped sessions.
	Refused   bool
	Worktrees []TornWorktree
	// Errors during the teardown; the task folder is then kept.
	Errors     []string
	ArchivedTo string
	// AbsorbedBy is the full name of the task this one was archived into, and
	// MissingIssues are the issues which that task doesn't have.
	AbsorbedBy    string
	MissingIssues []string
}

// TornWorktree is what the teardown did to one worktree.
type TornWorktree struct {
	Dir      string
	Repo     string
	Removed  bool
	Branches []string // deleted
}

// Archive tears the task's worktrees down and moves its folder to
// .archived-tasks (design §9.6). It deletes the branches that the task owns; one at the heads
// of pull requests owns none.
func Archive(ctx context.Context, c *config.Config, e *Entry, o TeardownOptions) (*TeardownResult, error) {
	return teardown(ctx, c, e, o, true)
}

// Delete tears the task's worktrees down and removes its folder (design §9.6).
func Delete(ctx context.Context, c *config.Config, e *Entry, o TeardownOptions) (*TeardownResult, error) {
	o.AbsorbedBy = nil
	return teardown(ctx, c, e, o, false)
}

// tearWorktree is one worktree found by discover.
type tearWorktree struct {
	dir, path string
	repo      string // configured name, or the main checkout's folder name
	main      string // main checkout; "" when it couldn't be resolved
	isTree    bool   // the folder exists and is a linked worktree
	current   string // checked-out branch
	recorded  string
	pr        int // the recorded pull request and its commit, for a worktree that has one
	head      string
	shared    []string // the repo's [[branches]] records, for its main worktree
	syncs     bool     // mh task sync covers its repo
	leaving   []string // branches that would be deleted, before checking them
	branches  []string // to delete
	problems  []string
}

func teardown(ctx context.Context, c *config.Config, e *Entry, o TeardownOptions, archive bool) (*TeardownResult, error) {
	res := &TeardownResult{Name: e.FullName(), Dir: e.Dir}
	prs := &foundPRs{find: o.PRs, repos: map[string]*repoPRs{}}
	t, _ := e.Type() // nil if this mh doesn't know it
	ctx = GitContext(ctx, e.Dir, e.File)
	run := func() error {
		stamp := now()
		var dest string
		if archive {
			var err error
			if dest, err = archiveDest(e.Dir, stamp); err != nil {
				return err
			}
		}
		wts, err := check(ctx, c, e, t, o, prs, res)
		if err != nil {
			return err
		}
		if o.Stop && !res.Refused && len(res.Sessions) > 0 {
			res.StopResult, res.StopErr = session.Stop(ctx, e.Dir, e.FullName(), session.StopOptions{})
			if res.StopResult == nil {
				return res.StopErr
			}
			if !res.StopResult.Done() {
				res.Sessions, res.Refused = nil, true
				return nil
			}
			// The agents may have edited or committed since the first check.
			if wts, err = check(ctx, c, e, t, o, prs, res); err != nil {
				return err
			}
		}
		if len(res.Sessions) > 0 {
			res.Refused = true
		}
		if res.Refused {
			return nil
		}
		tearDown(ctx, wts, o.Force, res)
		if atPRHeads(t) && len(res.Errors) == 0 {
			// Not before, since a second try after an error still needs them to tell what's safe.
			deletePRRefs(ctx, c, e.FullName(), wts, o.Force, res)
		}
		if len(res.Errors) > 0 {
			return nil
		}
		if archive {
			finishArchive(e, o.AbsorbedBy, wts, dest, stamp, res)
			return nil
		}
		if err := os.RemoveAll(e.Dir); err != nil {
			res.Errors = append(res.Errors, err.Error())
		}
		return nil
	}
	if !e.Managed() {
		return res, run()
	}
	// The lock file moves or disappears with the folder; the flock lasts
	// until the descriptor closes either way.
	return res, fsx.WithLock(filepath.Join(e.Dir, MetaDir, LockName), run)
}

// check finds the task's worktrees, problems and live sessions, replacing those
// of an earlier check in res. It changes nothing except fetching.
func check(ctx context.Context, c *config.Config, e *Entry, t *tasktype.Type, o TeardownOptions, prs *foundPRs, res *TeardownResult) ([]*tearWorktree, error) {
	res.Problems, res.Warnings, res.Notes = nil, nil, nil
	var s *survivor
	if o.AbsorbedBy != nil {
		var err error
		if s, err = loadSurvivor(c, e, o.AbsorbedBy, res); err != nil {
			state := "nothing was changed"
			if res.StopResult != nil {
				state = "nothing was removed"
			}
			return nil, fmt.Errorf("%s can't absorb %s: %w (%s)", o.AbsorbedBy.FullName(), e.FullName(), err, state)
		}
	}
	f, loadErr := e.File, e.Err
	if e.Managed() {
		// Re-read under the lock, in case a worktree was added meanwhile.
		f, loadErr = Load(e.Dir)
		if errors.Is(loadErr, fs.ErrNotExist) {
			loadErr = fmt.Errorf("%s has %s/ but no %s", e.Dir, MetaDir, FileName)
		}
	}
	if loadErr != nil {
		res.Problems = append(res.Problems, fmt.Sprintf("%s: %v (recorded branches are unknown)", FileName, loadErr))
		f = nil
	}
	wts := discover(ctx, c, e.Dir, t, f, res)
	if atPRHeads(t) {
		preflightPRs(ctx, e.FullName(), wts, res)
	} else {
		preflight(ctx, c, e.Dir, wts, s, prs, res)
	}
	res.Refused = len(res.Problems) > 0 && !o.Force
	var err error
	if res.Sessions, err = session.Live(e.Dir); err != nil {
		return nil, fmt.Errorf("reading the task's sessions: %w", err)
	}
	res.PaneProgram = ""
	if o.PaneProgram != nil && session.Coordinator(res.Sessions) == nil {
		res.PaneProgram = o.PaneProgram()
		res.Refused = res.Refused || res.PaneProgram != ""
	}
	return wts, nil
}

// discover lists the recorded worktrees plus unrecorded linked worktrees in
// the folder, with the repo each belongs to. A repo with recorded branches also has its
// main worktree listed if both the folder and its record are gone. t is the task's type, or nil.
func discover(ctx context.Context, c *config.Config, taskDir string, t *tasktype.Type, f *File, res *TeardownResult) []*tearWorktree {
	var wts []*tearWorktree
	if f != nil {
		for _, w := range f.Worktrees {
			if !isFolderName(w.Dir) {
				res.Problems = append(res.Problems, notAFolder(w.Dir)+"; ignoring it")
				continue
			}
			if !slices.ContainsFunc(wts, func(t *tearWorktree) bool { return t.dir == w.Dir }) {
				wts = append(wts, &tearWorktree{dir: w.Dir, repo: w.Repo, recorded: w.Branch, pr: w.PR, head: w.Head})
			}
		}
		for _, b := range f.Branches {
			if !isFolderName(b.Repo) {
				if p := notAFolder(b.Repo) + "; ignoring it"; !slices.Contains(res.Problems, p) {
					res.Problems = append(res.Problems, p)
				}
				continue
			}
			i := slices.IndexFunc(wts, func(t *tearWorktree) bool { return t.dir == b.Repo })
			if i < 0 {
				i = len(wts)
				wts = append(wts, &tearWorktree{dir: b.Repo, repo: b.Repo})
			}
			wts[i].shared = append(wts[i].shared, b.Branch)
		}
	}
	dirs, err := WorktreeDirs(taskDir)
	if err != nil {
		res.Problems = append(res.Problems, fmt.Sprintf("listing %s: %v", taskDir, err))
	}
	for _, d := range dirs {
		if !slices.ContainsFunc(wts, func(t *tearWorktree) bool { return t.dir == d }) {
			wts = append(wts, &tearWorktree{dir: d})
		}
	}
	for _, w := range wts {
		w.path = filepath.Join(taskDir, w.dir)
		problem := func(format string, a ...any) {
			res.Problems = append(res.Problems, w.dir+": "+fmt.Sprintf(format, a...))
		}
		fi, err := os.Lstat(filepath.Join(w.path, ".git"))
		switch {
		case err == nil && fi.Mode().IsRegular():
			common, err := gitx.CommonDir(ctx, w.path)
			if err != nil {
				problem("can't find its repo: %v", err)
				continue
			}
			w.main, w.isTree = filepath.Dir(common), true
			if name, ok := repo.ByPath(c, w.main); ok {
				w.repo = name
			} else if w.repo == "" {
				w.repo = filepath.Base(w.main)
			}
		case w.repo == "":
			problem("can't find its repo")
		default:
			if _, err := os.Lstat(w.path); err == nil {
				problem("isn't a git worktree")
			}
			r := c.Repos[w.repo]
			if r == nil {
				if atPRHeads(t) {
					continue // it has no branch to check
				}
				problem("%s", uncheckable(w.repo, w.allRecorded()))
				continue
			}
			w.main = r.Path
		}
	}
	for _, w := range wts {
		w.syncs = FollowsPRs(c.Repos[w.repo])
	}
	return wts
}

// allRecorded lists the branches that task.toml records for w, each once.
func (w *tearWorktree) allRecorded() []string {
	return distinct(append([]string{w.recorded}, w.shared...))
}

// distinct returns all without empty names and repetitions.
func distinct(all []string) (names []string) {
	for _, b := range all {
		if b != "" && !slices.Contains(names, b) {
			names = append(names, b)
		}
	}
	return names
}

// uncheckable is the problem with branches whose repo mh can't find.
func uncheckable(repo string, branches []string) string {
	what := "branch"
	if len(branches) > 1 {
		what = "branches"
	}
	return fmt.Sprintf("folder is gone and repo %s isn't configured, so %s %s can't be checked", repo, what, strings.Join(branches, ", "))
}

// isFolderName reports whether dir names a folder directly in the task.
func isFolderName(dir string) bool {
	return filepath.IsLocal(dir) && filepath.Base(dir) == dir && dir != "." && dir != MetaDir
}

// notAFolder is the problem with a recorded dir that isFolderName rejects.
func notAFolder(dir string) string {
	return fmt.Sprintf("%s records worktree %q, which isn't a folder in the task", FileName, dir)
}

// preflight checks each worktree for uncommitted changes and lists the
// branches to delete, checking each is safe to lose. With a survivor, work that
// it has is safe too. It changes nothing except fetching.
func preflight(ctx context.Context, c *config.Config, taskDir string, wts []*tearWorktree, s *survivor, prs *foundPRs, res *TeardownResult) {
	landings, err := landing.Load(taskDir)
	if err != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%v; checking without the recorded landings", err))
	}
	defaults := map[string]string{}
	for _, w := range wts {
		if w.main == "" {
			continue
		}
		def, fetched := defaults[w.main]
		if !fetched {
			configured := ""
			if r := c.Repos[w.repo]; r != nil && samePath(r.Path, w.main) {
				configured = r.DefaultBranch
			}
			def = gitx.DefaultBranch(ctx, w.main, configured)
			defaults[w.main] = def
			if err := gitx.Fetch(ctx, w.main, def); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s: %v; checking against local refs", w.repo, err))
			}
		}
		listLeaving(ctx, w, wts, def, res)
	}
	// Only now, since the survivor can't vouch with a branch that any worktree lists.
	for _, w := range wts {
		if w.main != "" {
			checkSafe(ctx, w, wts, "origin/"+defaults[w.main], landing.ForRepo(landings, w.repo), s, prs.in(w, branchesIn(wts, w.main)))
		}
		res.Problems = append(res.Problems, w.problems...)
	}
	res.Warnings = append(res.Warnings, prs.warnings()...)
}

// preflightPRs is preflight for the worktrees of pull requests. It changes nothing, and has
// nothing to fetch. A folder that's gone had nothing to lose.
func preflightPRs(ctx context.Context, taskName string, wts []*tearWorktree, res *TeardownResult) {
	for _, w := range wts {
		if w.isTree {
			tree := readPRTree(ctx, w.path)
			why, _ := tree.wouldLose(ctx, w.main, taskName, w.pr, w.head)
			for _, r := range why {
				w.problem("%s", r)
			}
			if tree.branch != "" {
				res.Notes = append(res.Notes, fmt.Sprintf("%s: keeping branch %s, which isn't the task's", w.dir, tree.branch))
			}
		}
		res.Problems = append(res.Problems, w.problems...)
	}
}

// deletePRRefs deletes the refs that kept the task's reviewed commits in each of its repos.
func deletePRRefs(ctx context.Context, c *config.Config, taskName string, wts []*tearWorktree, force bool, res *TeardownResult) {
	prefix := PRRefs(taskName)
	var done []string
	for _, w := range wts {
		main := w.main
		if r := c.Repos[w.repo]; main == "" && r != nil {
			main = r.Path
		}
		switch {
		case main == "":
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s: mh can't find its repo, so refs under %s may be left there", w.dir, prefix))
			continue
		case slices.Contains(done, main):
			continue
		}
		done = append(done, main)
		if err := gitx.DeleteRefs(ctx, main, prefix); err != nil && force {
			res.Warnings = append(res.Warnings, w.dir+": "+err.Error())
		} else if err != nil {
			res.Errors = append(res.Errors, w.dir+": "+err.Error())
		}
	}
}

// foundPRs keeps what was looked up for the second check of a teardown that stops
// sessions, which could otherwise fail to ask GitHub, and refuse after stopping them.
type foundPRs struct {
	find  FindPRs // may be nil
	repos map[string]*repoPRs
}

type repoPRs struct {
	branches []string
	prs      landing.PRs
	warnings []string
}

// in returns the PRs for branches of w's repo.
func (f *foundPRs) in(w *tearWorktree, branches []string) landing.PRs {
	if f.find == nil {
		return nil
	}
	r := f.repos[w.main]
	if r == nil || !slices.Equal(r.branches, branches) {
		r = &repoPRs{branches: branches}
		r.prs = f.find(PRQuery{Main: w.main, Branches: branches,
			Warn: func(msg string) { r.warnings = append(r.warnings, w.repo+": "+msg) }})
		f.repos[w.main] = r
	}
	return r.prs
}

func (f *foundPRs) warnings() (all []string) {
	for _, main := range slices.Sorted(maps.Keys(f.repos)) {
		all = append(all, f.repos[main].warnings...)
	}
	return all
}

// mergedWithout names the merged PR of branch b for a problem with rev, its tip, which
// that PR doesn't cover. It only informs, so errors don't matter.
func (w *tearWorktree) mergedWithout(ctx context.Context, b, rev, target string, prs landing.PRs) string {
	if prs == nil {
		return ""
	}
	list, _ := prs(ctx) // looked up already
	i := slices.IndexFunc(list, func(pr landing.MergedPR) bool { return pr.Branch == b })
	if i < 0 {
		return ""
	}
	in, err := gitx.IsAncestor(ctx, w.main, rev, list[i].Head)
	switch {
	case err != nil:
		return ""
	case in: // it went elsewhere, or target is out of date
		return fmt.Sprintf("; pull request #%d was merged, but its merge commit isn't in %s", list[i].Number, target)
	}
	why := fmt.Sprintf("; pull request #%d was merged without some of them", list[i].Number)
	if w.syncs {
		why += "; mh task sync moves a branch that's from before a rebase of its pull request"
	}
	return why
}

// FollowsPRs reports whether mh task sync covers a repo, which is nil if it isn't configured.
func FollowsPRs(r *config.Repo) bool {
	return r != nil && r.Kind == repo.KindGitHub && r.Delivery == repo.DeliveryPR
}

// branchesIn lists the recorded and checked-out branches of the repo at main.
func branchesIn(wts []*tearWorktree, main string) (names []string) {
	for _, w := range wts {
		if w.main == "" || !samePath(w.main, main) {
			continue
		}
		names = append(names, append(w.allRecorded(), w.current)...)
	}
	return distinct(names)
}

func (w *tearWorktree) problem(format string, a ...any) {
	w.problems = append(w.problems, w.dir+": "+fmt.Sprintf(format, a...))
}

// listLeaving checks w for uncommitted changes, and sets its checked-out branch
// and the branches that would be deleted with it.
func listLeaving(ctx context.Context, w *tearWorktree, wts []*tearWorktree, def string, res *TeardownResult) {
	var candidates []string
	if w.isTree {
		status, err := gitx.StatusPorcelain(ctx, w.path)
		switch {
		case err != nil:
			w.problem("%v", err)
		case status != "":
			w.problem("uncommitted changes")
		}
		if w.current, err = gitx.CurrentBranch(ctx, w.path); err != nil {
			w.problem("%v", err)
		}
		if w.current != "" {
			candidates = append(candidates, w.current)
		}
	}
	for _, b := range w.allRecorded() {
		if b == w.current {
			continue
		}
		local, _, err := gitx.BranchExists(ctx, w.main, b)
		if err != nil {
			w.problem("%v", err)
		} else if local {
			candidates = append(candidates, b)
		}
	}
	if len(candidates) == 0 {
		return
	}
	others, err := gitx.WorktreeList(ctx, w.main)
	if err != nil {
		w.problem("%v", err)
		return
	}
	// The task's own worktrees are all being removed.
	others = slices.DeleteFunc(others, func(o gitx.Worktree) bool {
		return slices.ContainsFunc(wts, func(t *tearWorktree) bool { return samePath(o.Path, t.path) })
	})
	for _, b := range candidates {
		if b == def {
			res.Notes = append(res.Notes, fmt.Sprintf("%s: keeping branch %s, the default branch", w.dir, b))
			continue
		}
		if i := slices.IndexFunc(others, func(o gitx.Worktree) bool { return o.Branch == b }); i >= 0 {
			res.Notes = append(res.Notes, fmt.Sprintf("%s: keeping branch %s, checked out in %s", w.dir, b, others[i].Path))
			continue
		}
		if !tornAlready(wts, w, b) {
			w.leaving = append(w.leaving, b)
		}
	}
}

// checkSafe checks that a detached HEAD and the branches that would be deleted
// are safe to lose, and sets w.branches.
func checkSafe(ctx context.Context, w *tearWorktree, wts []*tearWorktree, target string, landed []landing.Record, s *survivor, prs landing.PRs) {
	targetRef := "refs/remotes/" + target
	var leaving []string
	for _, o := range wts {
		if o.main != "" && samePath(o.main, w.main) {
			leaving = append(leaving, o.leaving...)
		}
	}
	safe := func(rev, pushed string, prs landing.PRs) (bool, error) {
		with := func(prs landing.PRs) (bool, error) {
			v, err := landing.Safe(ctx, w.main, rev, pushed, targetRef, landed, prs)
			return err == nil && v != landing.Unique, err
		}
		if s == nil {
			return with(prs)
		}
		// GitHub is asked last, so not if the survivor has everything.
		if ok, err := with(nil); err != nil || ok {
			return ok, err
		}
		if ok, err := s.has(ctx, w.main, w.repo, rev, targetRef, leaving); err != nil || ok || prs == nil {
			return ok, err
		}
		return with(prs)
	}
	if w.isTree && w.current == "" {
		// A detached HEAD's commits are lost with the worktree too.
		if head, err := gitx.Head(ctx, w.path); err == nil {
			if ok, err := safe(head, "", nil); err != nil {
				w.problem("checking detached HEAD: %v", err)
			} else if !ok && s != nil {
				w.problem("detached HEAD has commits that aren't in %s or in task %s", target, s.name)
			} else if !ok {
				w.problem("detached HEAD has commits that aren't in %s", target)
			}
		}
	}
	for _, b := range w.leaving {
		_, remote, err := gitx.BranchExists(ctx, w.main, b)
		if err != nil {
			w.problem("%v", err)
			continue
		}
		pushed := ""
		if remote {
			pushed = "refs/remotes/origin/" + b
		}
		if ok, err := safe("refs/heads/"+b, pushed, prs); err != nil {
			w.problem("checking branch %s: %v", b, err)
		} else if !ok && s != nil {
			w.problem("branch %s has commits that aren't in %s, pushed to origin/%s, or in task %s%s", b, target, b, s.name, w.mergedWithout(ctx, b, "refs/heads/"+b, target, prs))
		} else if !ok {
			w.problem("branch %s has commits that aren't in %s or pushed to origin/%s%s", b, target, b, w.mergedWithout(ctx, b, "refs/heads/"+b, target, prs))
		}
		w.branches = append(w.branches, b)
	}
}

// tornAlready reports whether an earlier worktree of the task already lists
// branch b of the same repo.
func tornAlready(wts []*tearWorktree, w *tearWorktree, b string) bool {
	for _, o := range wts {
		if o == w {
			return false
		}
		if o.main != "" && samePath(o.main, w.main) && slices.Contains(o.leaving, b) {
			return true
		}
	}
	return false
}

// tearDown removes the worktrees, prunes each repo's worktree records, then
// deletes the branches, so no branch is still checked out in a worktree of
// the task. Errors are collected in res.
func tearDown(ctx context.Context, wts []*tearWorktree, force bool, res *TeardownResult) {
	fail := func(w *tearWorktree, err error) {
		res.Errors = append(res.Errors, w.dir+": "+err.Error())
	}
	torn := make([]TornWorktree, len(wts))
	kept := make([]bool, len(wts))
	for i, w := range wts {
		torn[i] = TornWorktree{Dir: w.dir, Repo: w.repo}
		if w.main == "" || !w.isTree {
			continue
		}
		if err := gitx.WorktreeRemove(ctx, w.main, w.path, force); err != nil {
			if !force {
				// Don't turn a refused removal into a forced one.
				fail(w, err)
				kept[i] = true
				continue
			}
			res.Warnings = append(res.Warnings, w.dir+": "+err.Error())
		}
		if err := os.RemoveAll(w.path); err != nil {
			fail(w, err)
			kept[i] = true
			continue
		}
		torn[i].Removed = true
	}
	// git refuses to delete a branch a stale worktree record still has checked out.
	pruned := map[string]bool{}
	for _, w := range wts {
		if w.main != "" && !pruned[w.main] {
			pruned[w.main] = true
			if err := gitx.WorktreePrune(ctx, w.main); err != nil {
				fail(w, err)
			}
		}
	}
	for i, w := range wts {
		if kept[i] {
			continue
		}
		for _, b := range w.branches {
			if err := gitx.DeleteBranch(ctx, w.main, b); err != nil {
				fail(w, err)
				continue
			}
			torn[i].Branches = append(torn[i].Branches, b)
		}
	}
	res.Worktrees = torn
}

// archiveDest picks the folder in .archived-tasks to move taskDir to,
// adding a timestamp when its name is taken.
func archiveDest(taskDir string, stamp time.Time) (string, error) {
	dest := filepath.Join(filepath.Dir(taskDir), ArchivedDir, filepath.Base(taskDir))
	if _, err := os.Lstat(dest); err == nil {
		dest += "." + stamp.Local().Format("20060102-150405")
		if _, err := os.Lstat(dest); err == nil {
			return "", fmt.Errorf("%s already exists; try again in a second (nothing was changed)", dest)
		}
	}
	return dest, nil
}

// finishArchive moves the folder to dest, then writes archive.toml in it. by is
// the task that absorbed this one, or nil.
func finishArchive(e, by *Entry, wts []*tearWorktree, dest string, stamp time.Time, res *TeardownResult) {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		res.Errors = append(res.Errors, err.Error())
		return
	}
	// Rename would replace an empty folder that appeared meanwhile.
	if _, err := os.Lstat(dest); err == nil {
		res.Errors = append(res.Errors, dest+" already exists")
		return
	}
	if err := os.Rename(e.Dir, dest); err != nil {
		res.Errors = append(res.Errors, err.Error())
		return
	}
	res.ArchivedTo = dest
	if by != nil {
		res.AbsorbedBy = by.FullName()
	}
	// An unmanaged folder has no log; archive.toml below creates its .mh/.
	if fi, err := os.Stat(filepath.Join(dest, MetaDir)); err == nil && fi.IsDir() {
		logWarning(&res.Warnings, dest, e.FullName(), events.Archived, events.ArchivedData{
			OriginalPath: e.Dir, Dest: dest, AbsorbedBy: res.AbsorbedBy})
	}

	af := ArchiveFile{OriginalPath: e.Dir, Archived: stamp, AbsorbedBy: res.AbsorbedBy}
	if root, err := ClaudeProjectsDir(); err != nil {
		res.Warnings = append(res.Warnings, "can't locate Claude Code's transcripts: "+err.Error())
	} else {
		af.ClaudeTranscripts = append(af.ClaudeTranscripts, filepath.Join(root, ClaudeSlug(e.Dir)))
		for _, w := range wts {
			af.ClaudeTranscripts = append(af.ClaudeTranscripts, filepath.Join(root, ClaudeSlug(w.path)))
		}
	}
	var buf bytes.Buffer
	err := toml.NewEncoder(&buf).Encode(af)
	if err == nil {
		err = os.MkdirAll(filepath.Join(dest, MetaDir), 0o755)
	}
	if err == nil {
		err = fsx.WriteFileAtomic(filepath.Join(dest, MetaDir, ArchiveFileName), buf.Bytes(), 0o644)
	}
	if err != nil {
		res.Warnings = append(res.Warnings, "archived, but writing "+ArchiveFileName+" failed: "+err.Error())
	}
	if by != nil {
		if res.MissingIssues, err = missingIssues(e, dest, by); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("can't tell which issues task %s lacks: %v", res.AbsorbedBy, err))
		}
	}
}

// ClaudeProjectsDir is where Claude Code keeps transcripts:
// $CLAUDE_CONFIG_DIR/projects, else ~/.claude/projects. Nothing is read.
func ClaudeProjectsDir() (string, error) {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "projects"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude", "projects"), nil
}

// ClaudeSlug is Claude Code's folder name for a working directory: the
// absolute path with every character other than ASCII letters and digits
// replaced by "-".
func ClaudeSlug(path string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, path)
}

// Within reports whether path is dir or inside it, after resolving symlinks.
func Within(dir, path string) bool {
	d, errD := realPath(dir)
	p, errP := realPath(path)
	if errD != nil || errP != nil {
		return false
	}
	rel, err := filepath.Rel(d, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
