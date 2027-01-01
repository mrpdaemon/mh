package gitx

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// Worktree is one entry of `git worktree list --porcelain`.
type Worktree struct {
	Path     string
	Head     string
	Branch   string // short name; "" when detached or bare
	Bare     bool
	Detached bool
	Locked   bool
	Prunable bool
}

// WorktreeAdd adds a worktree at dir. With create it makes branch from base
// without tracking; otherwise it checks out an existing local branch. To reuse
// a branch that exists only on origin, create it from origin/<branch>.
func WorktreeAdd(ctx context.Context, repo, dir, branch, base string, create bool) error {
	args := []string{"worktree", "add", "--quiet"}
	if create {
		args = append(args, "--no-track", "-b", branch, dir, base)
	} else {
		// Without this check git would create a tracking branch from origin/<branch>.
		ok, err := refExists(ctx, repo, "refs/heads/"+branch)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("no local branch %q in %s", branch, repo)
		}
		args = append(args, dir, branch)
	}
	_, err := run(ctx, repo, args...)
	return err
}

// WorktreeAddDetached adds a worktree at dir with commit checked out and no branch.
func WorktreeAddDetached(ctx context.Context, repo, dir, commit string) error {
	_, err := run(ctx, repo, "worktree", "add", "--quiet", "--detach", "--", dir, commit)
	return err
}

// WorktreeRemove removes the worktree at dir. force removes it even when it is
// dirty or locked. If git can't delete all of the folder, that's an error, but
// it drops the worktree's record all the same.
func WorktreeRemove(ctx context.Context, repo, dir string, force bool) error {
	// git's check honours the user's setting, and would delete untracked files that it hides.
	args := []string{"-c", "status.showUntrackedFiles=normal", "worktree", "remove"}
	if force {
		args = append(args, "--force", "--force")
	}
	_, err := run(ctx, repo, append(args, dir)...)
	return err
}

// WorktreePrune drops records of worktrees whose folders are gone.
func WorktreePrune(ctx context.Context, repo string) error {
	_, err := run(ctx, repo, "worktree", "prune")
	return err
}

// WorktreeList lists the repo's worktrees, main checkout first.
func WorktreeList(ctx context.Context, repo string) ([]Worktree, error) {
	out, err := run(ctx, repo, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	return parseWorktreeList(out), nil
}

// parseWorktreeList parses -z porcelain output: NUL-terminated lines, with an
// empty line after each worktree.
func parseWorktreeList(out string) []Worktree {
	var list []Worktree
	var cur *Worktree
	for _, line := range strings.Split(out, "\x00") {
		if line == "" {
			cur = nil
			continue
		}
		key, val, _ := strings.Cut(line, " ")
		if key == "worktree" {
			list = append(list, Worktree{Path: val})
			cur = &list[len(list)-1]
			continue
		}
		if cur == nil {
			continue
		}
		switch key {
		case "HEAD":
			cur.Head = val
		case "branch":
			cur.Branch = strings.TrimPrefix(val, "refs/heads/")
		case "bare":
			cur.Bare = true
		case "detached":
			cur.Detached = true
		case "locked":
			cur.Locked = true
		case "prunable":
			cur.Prunable = true
		}
	}
	return list
}

// AdminDirs returns the folder that has git's state of each worktree in list, a
// WorktreeList of the repo: the common dir for the main checkout, and
// <common dir>/worktrees/<id> for the others, or "" if there's none. The
// worktrees themselves may be gone. Each error is about a record that can't be
// read or has no path, which git silently leaves out of the list; the other
// folders are still there.
func AdminDirs(ctx context.Context, repo string, list []Worktree) ([]string, []error) {
	dirs := make([]string, len(list))
	if len(list) == 0 {
		return dirs, nil
	}
	common, err := CommonDir(ctx, repo)
	if err == nil {
		common, err = filepath.EvalSymlinks(common)
	}
	if err != nil {
		return dirs, []error{err}
	}
	dirs[0] = common
	entries, err := os.ReadDir(filepath.Join(common, "worktrees"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return dirs, []error{fmt.Errorf("can't read git's worktree records: %w", err)}
	}
	var errs []error
	byPath := map[string][]string{}
	for _, e := range entries {
		dir := filepath.Join(common, "worktrees", e.Name())
		text, err := readIfExists(filepath.Join(dir, "gitdir"))
		if errors.Is(err, syscall.ENOTDIR) { // a stray file
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("can't read git's worktree record in %s: %w", dir, errors.Unwrap(err)))
		} else if path := recordedPath(dir, text); path != "" {
			byPath[path] = append(byPath[path], dir)
		} else {
			// Not git worktree prune: a worktree that still exists would stop working for good.
			errs = append(errs, fmt.Errorf("git's worktree record in %s doesn't say where the worktree is; "+
				"git worktree repair, run in that worktree, fixes this, or delete the record's folder if the worktree is gone", dir))
		}
	}
	for i, g := range list[1:] {
		found := byPath[g.Path]
		k := 0
		if len(found) > 1 {
			// Records with the same path and HEAD can't be told apart in the list, so any order will do.
			k = slices.IndexFunc(found, func(dir string) bool { return hasHead(ctx, repo, dir, g) })
		}
		if k >= 0 && k < len(found) {
			dirs[i+1] = found[k]
			byPath[g.Path] = slices.Delete(found, k, k+1)
		}
	}
	return dirs, errs
}

// recordedPath is the worktree's path as `git worktree list` has it, from the
// gitdir file in its admin folder. It's "" if the file is missing or empty.
func recordedPath(adminDir, gitdir string) string {
	path := strings.TrimSuffix(strings.TrimRight(gitdir, " \t\n\v\f\r"), "/.git")
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	return RealPath(filepath.Join(adminDir, path)) // with worktree.useRelativePaths
}

// hasHead reports whether the worktree with this admin folder has the HEAD of g.
func hasHead(ctx context.Context, repo, adminDir string, g Worktree) bool {
	ref, err := runLine(ctx, repo, "--git-dir="+adminDir, "symbolic-ref", "--quiet", "HEAD")
	if err != nil && exitCode(err) != 1 {
		return false
	}
	if ref != "" || g.Branch != "" {
		return strings.TrimPrefix(ref, "refs/heads/") == g.Branch
	}
	sha, err := runLine(ctx, repo, "--git-dir="+adminDir, "rev-parse", "--verify", "--quiet", "HEAD")
	return err == nil && sha == g.Head
}

// RealPath resolves the symlinks in path, whose last parts may be gone.
func RealPath(path string) string {
	path = filepath.Clean(path)
	rest := ""
	for p := path; ; {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return path
		}
		p, rest = parent, filepath.Join(filepath.Base(p), rest)
	}
}

// CheckWorktree returns an error unless the folder at dir is the worktree whose
// state is in adminDir. Anything else there, such as a new clone, would answer
// git commands for something else.
func CheckWorktree(ctx context.Context, adminDir, dir string) error {
	if _, err := os.Lstat(filepath.Join(dir, ".git")); errors.Is(err, fs.ErrNotExist) {
		return errors.New("not a git worktree any more: its .git file is gone")
	} else if err != nil {
		return err
	}
	want, err := filepath.EvalSymlinks(adminDir)
	if err != nil {
		return err
	}
	got, err := GitDir(ctx, dir)
	if err == nil {
		got, err = filepath.EvalSymlinks(got)
	}
	switch common := filepath.Dir(filepath.Dir(want)); {
	case err != nil:
		return err
	case got == want:
		return nil
	case got != common && !strings.HasPrefix(got, common+"/"):
		return fmt.Errorf("belongs to another repo: %s", got)
	}
	return fmt.Errorf("its .git file is that of another worktree record: %s", got)
}

// BranchesInUse returns the branches that git refuses to delete because of the
// worktree with this admin folder: checkedOut, if it isn't "", and any that a
// rebase or a bisect will go back to, during which `git worktree list` shows a
// detached HEAD. With an error, there may be more.
func BranchesInUse(adminDir, checkedOut string) ([]string, error) {
	var used []string
	add := func(b string) {
		if b != "" && !slices.Contains(used, b) {
			used = append(used, b)
		}
	}
	add(checkedOut)
	var errs []error
	read := func(name string) string {
		text, err := readIfExists(filepath.Join(adminDir, name))
		if err != nil {
			errs = append(errs, err)
		}
		return text
	}
	// update-refs also has commit IDs, and head-name is "detached HEAD" without a branch.
	for _, name := range []string{"rebase-merge/head-name", "rebase-merge/update-refs", "rebase-apply/head-name"} {
		for line := range strings.Lines(read(name)) {
			if b, ok := strings.CutPrefix(strings.TrimSpace(line), "refs/heads/"); ok {
				add(b)
			}
		}
	}
	// A bisect that started from a detached HEAD has its commit ID.
	if start := strings.TrimSpace(read("BISECT_START")); !fullID.MatchString(start) {
		add(strings.TrimPrefix(start, "refs/heads/"))
	}
	return used, errors.Join(errs...)
}

// operations are the files that show that one is unfinished, as git status looks for
// them. A rebase comes first, since it can leave the others' files too.
var operations = []struct{ file, name string }{
	{"rebase-merge", "rebase"},
	{"rebase-apply/applying", "am"},
	{"rebase-apply", "rebase"},
	{"MERGE_HEAD", "merge"},
	{"CHERRY_PICK_HEAD", "cherry-pick"},
	{"REVERT_HEAD", "revert"},
	{"sequencer/todo", "cherry-pick or revert"}, // between two of its commits
	{"BISECT_START", "bisect"},
}

// Operation names the unfinished operation, such as a rebase or a merge, of the worktree
// whose GitDir is gitDir, or returns "" if there's none.
func Operation(gitDir string) (string, error) {
	for _, o := range operations {
		if _, err := os.Lstat(filepath.Join(gitDir, o.file)); err == nil {
			return o.name, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	return "", nil
}

// Autostash returns the commit with the uncommitted changes that a rebase in the
// worktree with this admin folder has set aside, or "". It's in no ref, so only
// the rebase can bring the changes back.
func Autostash(adminDir string) (string, error) {
	for _, name := range []string{"rebase-merge/autostash", "rebase-apply/autostash"} {
		path := filepath.Join(adminDir, name)
		text, err := readIfExists(path)
		if err != nil {
			return "", err
		}
		if sha := strings.TrimSpace(text); fullID.MatchString(sha) {
			return sha, nil
		} else if sha != "" {
			return "", fmt.Errorf("no commit ID in %s", path)
		}
	}
	return "", nil
}

func readIfExists(path string) (string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}
