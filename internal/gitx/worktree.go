package gitx

import (
	"context"
	"fmt"
	"strings"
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

// WorktreeRemove removes the worktree at dir. force removes it even when it is
// dirty or locked.
func WorktreeRemove(ctx context.Context, repo, dir string, force bool) error {
	args := []string{"worktree", "remove"}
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
