package task

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// Entry is a task folder under tasks_dir. Managed tasks have File; unmanaged
// (v2-style) ones are folders holding worktrees but no .mh/task.toml.
type Entry struct {
	Name string
	Dir  string
	File *File
	Err  error // task.toml exists but couldn't be read
}

// Managed reports whether the task has a task.toml.
func (e *Entry) Managed() bool { return e.File != nil || e.Err != nil }

// FullName is the task's full name, or its folder name when unmanaged.
func (e *Entry) FullName() string {
	if e.File != nil && e.File.FullName != "" {
		return e.File.FullName
	}
	return e.Name
}

// Type is TypeOf for the task's folder.
func (e *Entry) Type() (*tasktype.Type, error) {
	if e.File != nil {
		return e.File.TaskType(), nil
	}
	return TypeOf(e.Dir)
}

// List returns the active task folders under tasksDir, sorted by name. A
// missing tasksDir has no tasks. An unreadable task.toml is recorded in the
// entry's Err, so one broken task doesn't hide the others.
func List(tasksDir string) ([]*Entry, error) {
	return entriesIn(tasksDir)
}

func entriesIn(dir string) ([]*Entry, error) {
	root, err := realPath(dir)
	if err != nil {
		return nil, err
	}
	des, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Entry
	for _, de := range des {
		if !de.IsDir() || strings.HasPrefix(de.Name(), ".") {
			continue
		}
		if e, ok := entryAt(filepath.Join(root, de.Name())); ok {
			out = append(out, e)
		}
	}
	return out, nil
}

// entryAt reads the task folder dir, reporting false if it isn't a task. A
// folder with .mh/ is managed even if task.toml is missing or broken; that
// goes in Err. Unreadable folders without .mh/ are skipped.
func entryAt(dir string) (*Entry, bool) {
	e := &Entry{Name: filepath.Base(dir), Dir: dir}
	if fi, err := os.Stat(filepath.Join(dir, MetaDir)); err == nil && fi.IsDir() {
		if IsManaged(dir) {
			e.File, e.Err = Load(dir)
		} else {
			e.Err = fmt.Errorf("%s has %s/ but no %s; re-run mh task new %s to recreate it", dir, MetaDir, FileName, e.Name)
		}
		return e, true
	}
	wts, err := WorktreeDirs(dir)
	return e, err == nil && len(wts) > 0
}

// WorktreeDirs lists the child folders of taskDir that are linked worktrees,
// that is, that hold a .git file.
func WorktreeDirs(taskDir string) ([]string, error) {
	des, err := os.ReadDir(taskDir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, de := range des {
		if !de.IsDir() {
			continue
		}
		if fi, err := os.Lstat(filepath.Join(taskDir, de.Name(), ".git")); err == nil && fi.Mode().IsRegular() {
			out = append(out, de.Name())
		}
	}
	return out, nil
}

// Resolution statuses (design §9.5).
const (
	Found     = "found"
	None      = "none"
	Ambiguous = "ambiguous"
	Conflict  = "conflict"
)

// Resolution is the result of Resolve, in the `mh task resolve --json` shape.
type Resolution struct {
	Status  string   `json:"status"`
	CwdTask string   `json:"cwd_task"`
	Matches []*Match `json:"matches"`
}

// Match is one task a hint resolved to.
type Match struct {
	Name      string          `json:"name"`
	Dir       string          `json:"dir"`
	Issues    []string        `json:"issues"`
	Worktrees []MatchWorktree `json:"worktrees"`
	Branches  []MatchBranch   `json:"branches"` // the [[branches]] records

	Entry *Entry `json:"-"`
}

type MatchWorktree struct {
	Dir    string `json:"dir"`
	Repo   string `json:"repo"`
	Branch string `json:"branch"` // "" for a pull request's worktree
	Path   string `json:"path"`
	PR     int    `json:"pr,omitempty"`
	Head   string `json:"head,omitempty"` // the recorded commit of the pull request
}

// MatchBranch is a recorded branch that shares its repo's main worktree with others.
type MatchBranch struct {
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
}

// ResolveDir resolves a known task folder, such as the one `mh agent run`
// derives from its --out path, whether or not it's under tasks_dir.
func ResolveDir(ctx context.Context, c *config.Config, dir string) (*Resolution, error) {
	d, err := realPath(dir)
	if err != nil {
		return nil, err
	}
	e, ok := entryAt(d)
	if !ok {
		return nil, fmt.Errorf("%s is not a task folder", d)
	}
	return &Resolution{Status: Found, Matches: []*Match{newMatch(ctx, c, e)}}, nil
}

// IDPattern compiles a tracker's issue ID pattern, anchored and case-insensitive.
func IDPattern(pattern string) (*regexp.Regexp, error) {
	return regexp.Compile(`(?i)^(?:` + pattern + `)$`)
}

// Resolve finds the task a hint and a working directory point to (design
// §9.5): by exact name or full name, then by issue reference or pull request, then by the
// task folder containing cwd. Either input may be empty. When the hint matches one task
// and cwd is inside another, the status is Conflict.
func Resolve(ctx context.Context, c *config.Config, hint, cwd string) (*Resolution, error) {
	entries, err := List(c.Paths.TasksDir)
	if err != nil {
		return nil, err
	}
	var cwdEntry *Entry
	if cwd != "" {
		dir, ok, err := Containing(c.Paths.TasksDir, cwd)
		if err != nil {
			return nil, err
		}
		if ok {
			if i := slices.IndexFunc(entries, func(e *Entry) bool { return e.Dir == dir }); i >= 0 {
				cwdEntry = entries[i]
			}
		}
	}

	var hits []*Entry
	if hint != "" {
		for _, e := range entries {
			if e.Name == hint || (e.File != nil && (e.File.Name == hint || e.File.FullName == hint)) {
				hits = append(hits, e)
			}
		}
		if len(hits) == 0 {
			if hits, err = byIssue(c, entries, hint); err != nil {
				return nil, err
			}
			for _, e := range byPR(ctx, c, entries, hint) {
				if !slices.Contains(hits, e) {
					hits = append(hits, e)
				}
			}
		}
	}

	r := &Resolution{}
	if cwdEntry != nil {
		r.CwdTask = cwdEntry.FullName()
	}
	switch {
	case len(hits) > 1:
		r.Status = Ambiguous
	case len(hits) == 1 && cwdEntry != nil && hits[0] != cwdEntry:
		r.Status = Conflict
	case len(hits) == 1:
		r.Status = Found
	case cwdEntry != nil:
		r.Status = Found
		hits = []*Entry{cwdEntry}
	default:
		r.Status = None
	}
	r.Matches = []*Match{}
	for _, e := range hits {
		r.Matches = append(r.Matches, newMatch(ctx, c, e))
	}
	return r, nil
}

// byIssue matches tasks whose issues include the hint's recorded form, or
// whose folder name starts with "<hint>-" for a tracker issue, not a GitHub
// issue. A short form such as #12 that has no repo is an error.
func byIssue(c *config.Config, entries []*Entry, hint string) ([]*Entry, error) {
	if err := checkIDPatterns(c); err != nil {
		return nil, err
	}
	ref, github, ok := parseIssue(c, hint)
	if !ok && IsShortIssue(hint) {
		_, err := issueRepo(c, hint)
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	var hits []*Entry
	for _, e := range entries {
		recorded := e.File != nil && slices.ContainsFunc(e.File.Issues, func(id string) bool { return strings.EqualFold(id, ref) })
		if recorded || !github && strings.HasPrefix(strings.ToLower(e.Name), strings.ToLower(ref)+"-") {
			hits = append(hits, e)
		}
	}
	return hits, nil
}

// PR is a pull request that a task has a worktree for.
type PR struct {
	Entry    *Entry
	Worktree Worktree
	Slug     repo.Slug // its repo on GitHub, which task.toml doesn't record
}

// Is reports whether p has that number in that repo.
func (p PR) Is(slug repo.Slug, number int) bool { return p.Worktree.PR == number && p.Slug.Same(slug) }

// PRs returns the pull requests of the tasks, without those whose repo on GitHub can't be told.
func PRs(ctx context.Context, c *config.Config, entries []*Entry) []PR {
	ctx = gitx.WithoutHooks(ctx)
	origins := map[string]repo.Slug{}
	origin := func(e *Entry, w Worktree) repo.Slug {
		if r := c.Repos[w.Repo]; r != nil {
			slug, seen := origins[w.Repo]
			if !seen {
				slug, _ = repo.Origin(ctx, r.Path)
				origins[w.Repo] = slug
			}
			if slug != (repo.Slug{}) {
				return slug
			}
		}
		path := filepath.Join(e.Dir, w.Dir)
		if _, err := os.Lstat(filepath.Join(path, ".git")); err != nil {
			return repo.Slug{} // git would answer for a repo around the task
		}
		slug, _ := repo.Origin(ctx, path)
		return slug
	}
	var prs []PR
	for _, e := range entries {
		if e.File == nil {
			continue
		}
		for _, w := range e.File.Worktrees {
			if w.PR == 0 {
				continue
			}
			if slug := origin(e, w); slug != (repo.Slug{}) {
				prs = append(prs, PR{Entry: e, Worktree: w, Slug: slug})
			}
		}
	}
	return prs
}

// byPR matches tasks that have a worktree for the hint's pull request. A GitHub issue counts
// as one too, since both share their numbers.
func byPR(ctx context.Context, c *config.Config, entries []*Entry, hint string) []*Entry {
	if ref, github, _ := parseIssue(c, hint); github {
		hint = ref
	}
	slug, number, ok := ParsePR(hint)
	if !ok {
		return nil
	}
	var hits []*Entry
	for _, pr := range PRs(ctx, c, entries) {
		if pr.Is(slug, number) {
			hits = append(hits, pr.Entry)
		}
	}
	return hits
}

func newMatch(ctx context.Context, c *config.Config, e *Entry) *Match {
	m := &Match{Name: e.FullName(), Dir: e.Dir, Issues: []string{}, Worktrees: []MatchWorktree{}, Branches: []MatchBranch{}, Entry: e}
	if e.File != nil {
		m.Issues = append(m.Issues, e.File.Issues...)
		for _, w := range e.File.Worktrees {
			m.Worktrees = append(m.Worktrees, MatchWorktree{Dir: w.Dir, Repo: w.Repo, Branch: w.Branch, Path: filepath.Join(e.Dir, w.Dir), PR: w.PR, Head: w.Head})
		}
		for _, b := range e.File.Branches {
			m.Branches = append(m.Branches, MatchBranch{Repo: b.Repo, Branch: b.Branch})
		}
		return m
	}
	// Unmanaged tasks record nothing, so ask git.
	t, _ := e.Type()
	ctx = gitContext(ctx, t) // task.toml may only be broken
	dirs, _ := WorktreeDirs(e.Dir)
	for _, d := range dirs {
		w := MatchWorktree{Dir: d, Path: filepath.Join(e.Dir, d)}
		w.Branch, _ = gitx.CurrentBranch(ctx, w.Path)
		if common, err := gitx.CommonDir(ctx, w.Path); err == nil {
			w.Repo, _ = repo.ByPath(c, filepath.Dir(common))
		}
		m.Worktrees = append(m.Worktrees, w)
	}
	return m
}
