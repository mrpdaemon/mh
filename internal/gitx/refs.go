package gitx

import (
	"context"
	"fmt"
	"strings"
)

// BranchExists reports whether refs/heads/<name> and refs/remotes/origin/<name> exist.
func BranchExists(ctx context.Context, repo, name string) (local, remote bool, err error) {
	if local, err = refExists(ctx, repo, "refs/heads/"+name); err != nil {
		return false, false, err
	}
	remote, err = refExists(ctx, repo, "refs/remotes/origin/"+name)
	return local, remote, err
}

func refExists(ctx context.Context, repo, ref string) (bool, error) {
	_, err := run(ctx, repo, "show-ref", "--verify", "--quiet", ref)
	switch {
	case err == nil:
		return true, nil
	case exitCode(err) == 1:
		return false, nil
	}
	return false, err
}

// RefConflicts returns a local branch that would stop branch name from being
// created: one nested under it (name/…) or one that is a prefix of it. It
// returns "" when there's no conflict.
func RefConflicts(ctx context.Context, repo, name string) (string, error) {
	// Not %(refname:short), which turns into heads/<b> when a tag shares the name.
	out, err := run(ctx, repo, "for-each-ref", "--format=%(refname)", "refs/heads/")
	if err != nil {
		return "", err
	}
	for _, ref := range strings.Split(out, "\n") {
		b, ok := strings.CutPrefix(ref, "refs/heads/")
		if !ok {
			continue
		}
		if strings.HasPrefix(b, name+"/") || strings.HasPrefix(name, b+"/") {
			return b, nil
		}
	}
	return "", nil
}

// CheckRefFormatBranch returns an error if name isn't a valid branch name.
func CheckRefFormatBranch(ctx context.Context, repo, name string) error {
	// --branch expands @{-N} shorthands; reject them rather than resolve them.
	if strings.Contains(name, "@{") {
		return fmt.Errorf("invalid branch name %q", name)
	}
	out, err := runLine(ctx, repo, "check-ref-format", "--branch", name)
	if err != nil {
		return fmt.Errorf("invalid branch name %q: %w", name, err)
	}
	if out != name {
		return fmt.Errorf("invalid branch name %q", name)
	}
	return nil
}

// DeleteBranch force-deletes a local branch (`branch -D`).
func DeleteBranch(ctx context.Context, repo, name string) error {
	_, err := run(ctx, repo, "branch", "--quiet", "-D", name)
	return err
}

// RevParse resolves ref to a commit ID.
func RevParse(ctx context.Context, repo, ref string) (string, error) {
	return runLine(ctx, repo, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
}

// IsAncestor reports whether commit a is an ancestor of (or equal to) b.
func IsAncestor(ctx context.Context, repo, a, b string) (bool, error) {
	_, err := run(ctx, repo, "merge-base", "--is-ancestor", a, b)
	switch {
	case err == nil:
		return true, nil
	case exitCode(err) == 1:
		return false, nil
	}
	return false, err
}

// ContainedIn reports whether merging branch into target would change nothing,
// which also catches squash and rebase landings. A conflict or any difference
// counts as not contained, as does a branch with unrelated history that adds anything.
func ContainedIn(ctx context.Context, repo, branch, target string) (bool, error) {
	out, err := run(ctx, repo, "merge-tree", "--write-tree", "--no-messages", "--allow-unrelated-histories", target, branch)
	if err != nil {
		// Exit 1 also covers unknown refs; only a conflict prints a tree ID.
		if exitCode(err) == 1 && strings.TrimSpace(out) != "" {
			return false, nil
		}
		return false, err
	}
	merged, _, _ := strings.Cut(out, "\n")
	targetTree, err := runLine(ctx, repo, "rev-parse", "--verify", target+"^{tree}")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(merged) == targetTree, nil
}
