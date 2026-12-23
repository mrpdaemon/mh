package task

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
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
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/session"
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
}

// TeardownOptions are the settings of Archive and Delete.
type TeardownOptions struct {
	Force bool // go ahead despite problems; live sessions still stop the teardown
	Stop  bool // end the live sessions first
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
}

// TornWorktree is what the teardown did to one worktree.
type TornWorktree struct {
	Dir      string
	Repo     string
	Removed  bool
	Branches []string // deleted
}

// Archive tears the task's worktrees down and moves its folder to
// .archived-tasks (design §9.6).
func Archive(ctx context.Context, c *config.Config, e *Entry, o TeardownOptions) (*TeardownResult, error) {
	return teardown(ctx, c, e, o, true)
}

// Delete tears the task's worktrees down and removes its folder (design §9.6).
func Delete(ctx context.Context, c *config.Config, e *Entry, o TeardownOptions) (*TeardownResult, error) {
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
	branches  []string // to delete
}

func teardown(ctx context.Context, c *config.Config, e *Entry, o TeardownOptions, archive bool) (*TeardownResult, error) {
	res := &TeardownResult{Name: e.FullName(), Dir: e.Dir}
	run := func() error {
		stamp := now()
		var dest string
		if archive {
			var err error
			if dest, err = archiveDest(e.Dir, stamp); err != nil {
				return err
			}
		}
		wts, err := check(ctx, c, e, o, res)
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
			if wts, err = check(ctx, c, e, o, res); err != nil {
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
		if len(res.Errors) > 0 {
			return nil
		}
		if archive {
			finishArchive(e, wts, dest, stamp, res)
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
func check(ctx context.Context, c *config.Config, e *Entry, o TeardownOptions, res *TeardownResult) ([]*tearWorktree, error) {
	res.Problems, res.Warnings, res.Notes = nil, nil, nil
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
	wts := discover(ctx, c, e.Dir, f, res)
	preflight(ctx, c, wts, res)
	res.Refused = len(res.Problems) > 0 && !o.Force
	var err error
	if res.Sessions, err = session.Live(e.Dir); err != nil {
		return nil, fmt.Errorf("reading the task's sessions: %w", err)
	}
	return wts, nil
}

// discover lists the recorded worktrees plus unrecorded linked worktrees in
// the folder, with the repo each belongs to.
func discover(ctx context.Context, c *config.Config, taskDir string, f *File, res *TeardownResult) []*tearWorktree {
	var wts []*tearWorktree
	if f != nil {
		for _, w := range f.Worktrees {
			if !filepath.IsLocal(w.Dir) || filepath.Base(w.Dir) != w.Dir || w.Dir == "." || w.Dir == MetaDir {
				res.Problems = append(res.Problems, fmt.Sprintf("%s records worktree %q, which isn't a folder in the task; ignoring it", FileName, w.Dir))
				continue
			}
			if !slices.ContainsFunc(wts, func(t *tearWorktree) bool { return t.dir == w.Dir }) {
				wts = append(wts, &tearWorktree{dir: w.Dir, repo: w.Repo, recorded: w.Branch})
			}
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
				problem("folder is gone and repo %s isn't configured, so branch %s can't be checked", w.repo, w.recorded)
				continue
			}
			w.main = r.Path
		}
	}
	return wts
}

// preflight checks each worktree for uncommitted changes and lists the
// branches to delete, checking each is safe to lose. It changes nothing
// except fetching.
func preflight(ctx context.Context, c *config.Config, wts []*tearWorktree, res *TeardownResult) {
	defaults := map[string]string{}
	for _, w := range wts {
		if w.main == "" {
			continue
		}
		problem := func(format string, a ...any) {
			res.Problems = append(res.Problems, w.dir+": "+fmt.Sprintf(format, a...))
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
		target := "origin/" + def
		targetRef := "refs/remotes/" + target

		var candidates []string
		if w.isTree {
			status, err := gitx.StatusPorcelain(ctx, w.path)
			switch {
			case err != nil:
				problem("%v", err)
			case status != "":
				problem("uncommitted changes")
			}
			cur, err := gitx.CurrentBranch(ctx, w.path)
			if err != nil {
				problem("%v", err)
			}
			w.current = cur
			if cur != "" {
				candidates = append(candidates, cur)
			} else if head, err := gitx.Head(ctx, w.path); err == nil {
				// A detached HEAD's commits are lost with the worktree too.
				if ok, err := safe(ctx, w.main, head, "", targetRef); err != nil {
					problem("checking detached HEAD: %v", err)
				} else if !ok {
					problem("detached HEAD has commits that aren't in %s", target)
				}
			}
		}
		if w.recorded != "" && w.recorded != w.current {
			local, _, err := gitx.BranchExists(ctx, w.main, w.recorded)
			if err != nil {
				problem("%v", err)
			} else if local {
				candidates = append(candidates, w.recorded)
			}
		}

		var others []gitx.Worktree
		if len(candidates) > 0 {
			list, err := gitx.WorktreeList(ctx, w.main)
			if err != nil {
				problem("%v", err)
				continue
			}
			// The task's own worktrees are all being removed.
			others = slices.DeleteFunc(list, func(o gitx.Worktree) bool {
				return slices.ContainsFunc(wts, func(t *tearWorktree) bool { return samePath(o.Path, t.path) })
			})
		}
		for _, b := range candidates {
			if b == def {
				res.Notes = append(res.Notes, fmt.Sprintf("%s: keeping branch %s, the default branch", w.dir, b))
				continue
			}
			if i := slices.IndexFunc(others, func(o gitx.Worktree) bool { return o.Branch == b }); i >= 0 {
				res.Notes = append(res.Notes, fmt.Sprintf("%s: keeping branch %s, checked out in %s", w.dir, b, others[i].Path))
				continue
			}
			if tornAlready(wts, w, b) {
				continue
			}
			_, remote, err := gitx.BranchExists(ctx, w.main, b)
			if err != nil {
				problem("%v", err)
				continue
			}
			pushed := ""
			if remote {
				pushed = "refs/remotes/origin/" + b
			}
			ok, err := safe(ctx, w.main, "refs/heads/"+b, pushed, targetRef)
			switch {
			case err != nil:
				problem("checking branch %s: %v", b, err)
			case !ok:
				problem("branch %s has commits that aren't in %s or pushed to origin/%s", b, target, b)
			}
			w.branches = append(w.branches, b)
		}
	}
}

// tornAlready reports whether an earlier worktree of the task already lists
// branch b of the same repo.
func tornAlready(wts []*tearWorktree, w *tearWorktree, b string) bool {
	for _, o := range wts {
		if o == w {
			return false
		}
		if o.main == w.main && slices.Contains(o.branches, b) {
			return true
		}
	}
	return false
}

// safe reports whether losing rev loses no work: it's in target, in pushed
// (when non-empty), or merging it into target would change nothing. Callers
// pass full ref names, since a tag or a local branch named origin/<b> would
// shadow a short one.
func safe(ctx context.Context, main, rev, pushed, target string) (bool, error) {
	if ok, err := gitx.IsAncestor(ctx, main, rev, target); err != nil || ok {
		return ok, err
	}
	if pushed != "" {
		if ok, err := gitx.IsAncestor(ctx, main, rev, pushed); err != nil || ok {
			return ok, err
		}
	}
	return gitx.ContainedIn(ctx, main, rev, target)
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

// finishArchive moves the folder to dest, then writes archive.toml in it.
func finishArchive(e *Entry, wts []*tearWorktree, dest string, stamp time.Time, res *TeardownResult) {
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
	// An unmanaged folder has no log; archive.toml below creates its .mh/.
	if fi, err := os.Stat(filepath.Join(dest, MetaDir)); err == nil && fi.IsDir() {
		logWarning(&res.Warnings, dest, e.FullName(), events.Archived, events.ArchivedData{OriginalPath: e.Dir, Dest: dest})
	}

	af := ArchiveFile{OriginalPath: e.Dir, Archived: stamp}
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
