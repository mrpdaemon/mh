package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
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

// RemoteTip returns the commit that origin/<name> is at, or "" if that ref doesn't exist.
// It fails where BranchExists does, so also if the local branch name is broken.
func RemoteTip(ctx context.Context, repo, name string) (string, error) {
	ref := "refs/remotes/origin/" + name
	// %(tree) makes git read the objects, and is empty for what isn't a commit.
	out, warnings, err := runWarn(ctx, repo, "for-each-ref", "--format=%(objectname) %(tree) %(refname)", "refs/heads/"+name, ref)
	if err == nil && warnings == "" {
		for line := range strings.Lines(out) {
			f := strings.SplitN(strings.TrimSuffix(line, "\n"), " ", 3)
			if len(f) == 3 && f[1] != "" && f[2] == ref { // not one below it
				return f[0], nil
			}
		}
	}
	// It's missing or something is broken, which for-each-ref doesn't tell reliably.
	if _, ok, err := BranchExists(ctx, repo, name); err != nil || !ok {
		return "", err
	}
	return RevParse(ctx, repo, ref)
}

// Branch is a local branch.
type Branch struct {
	Name string
	SHA  string
}

// Branches lists the local branches by name.
func Branches(ctx context.Context, repo string) ([]Branch, error) {
	// Not %(refname:short); see RefConflicts.
	out, err := run(ctx, repo, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	var list []Branch
	for line := range strings.Lines(out) {
		sha, ref, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		if b, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			list = append(list, Branch{Name: b, SHA: sha})
		}
	}
	return list, nil
}

// BranchesWith lists the local branches that have rev in their history.
func BranchesWith(ctx context.Context, repo, rev string) ([]string, error) {
	out, err := run(ctx, repo, "for-each-ref", "--contains", rev, "--format=%(refname)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	var names []string
	for line := range strings.Lines(out) {
		names = append(names, strings.TrimPrefix(strings.TrimSuffix(line, "\n"), "refs/heads/"))
	}
	return names, nil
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

// Switch checks out an existing local branch in the worktree at dir.
func Switch(ctx context.Context, dir, branch string) error {
	_, err := run(ctx, dir, "switch", "--quiet", "--no-guess", branch)
	return err
}

// SwitchCreate creates branch from start, without tracking, and checks it out in the
// worktree at dir. If it can't be checked out, it isn't created either.
func SwitchCreate(ctx context.Context, dir, branch, start string) error {
	_, err := run(ctx, dir, "switch", "--quiet", "--no-track", "--create", branch, start)
	return err
}

// MoveBranch points a local branch that's checked out nowhere at commit to, unless it's no
// longer at commit from. message goes into its reflog.
func MoveBranch(ctx context.Context, repo, branch, from, to, message string) error {
	_, err := run(ctx, repo, "update-ref", "-m", message, "refs/heads/"+branch, to, from)
	return err
}

// RefreshIndex records the files' current times in the index of the worktree at dir, so that
// git doesn't take one with a new time and the same content for changed. It fails if a file
// has changed.
func RefreshIndex(ctx context.Context, dir string) error {
	// Not -q, with which git ignores a changed file, and doesn't say that the index is locked.
	out, err := run(ctx, dir, "update-index", "--refresh")
	if e := (*Error)(nil); errors.As(err, &e) {
		e.Stderr = out + e.Stderr // git names the changed files on stdout, and may warn on stderr
	}
	return err
}

// ResetKeep moves the branch checked out in the worktree at dir to commit to, with its
// files. It refreshes the index first, since git would refuse a file that was only touched.
// Unlike git's own --keep, it fails for any unstaged change to a tracked file.
func ResetKeep(ctx context.Context, dir, to string) error {
	if err := RefreshIndex(ctx, dir); err != nil {
		return err
	}
	_, err := run(ctx, dir, "reset", "--quiet", "--keep", to)
	return err
}

// DeleteBranch force-deletes a local branch (`branch -D`).
func DeleteBranch(ctx context.Context, repo, name string) error {
	_, err := run(ctx, repo, "branch", "--quiet", "-D", name)
	return err
}

// ownRefs is where mh's own refs are, which keep commits that are in no branch.
const ownRefs = "refs/mh/"

// Ref is a ref by its full name.
type Ref struct {
	Name string
	SHA  string
}

// CreateRef makes name, a full ref name under refs/mh/, point at commit. It's an error if
// it's there already with another commit.
func CreateRef(ctx context.Context, repo, name, commit string) error {
	if err := checkOwnRef(name, commit); err != nil {
		return err
	}
	_, err := run(ctx, repo, "update-ref", name, commit, strings.Repeat("0", len(commit)))
	if err != nil {
		if at, atErr := RevParse(ctx, repo, name); atErr == nil && at == commit {
			return nil
		}
	}
	return err
}

func checkOwnRef(name, commit string) error {
	if !strings.HasPrefix(name, ownRefs) {
		return fmt.Errorf("%q isn't under %s", name, ownRefs)
	}
	if !fullID.MatchString(commit) {
		return fmt.Errorf("%q isn't a full commit ID", commit)
	}
	return nil
}

// SetRefs makes refs, which are under refs/mh/, point at their commits, wherever they were.
// It changes all of them at once, or none after an error, so that they can swap commits
// that nothing else keeps.
func SetRefs(ctx context.Context, repo string, refs []Ref) error {
	if len(refs) == 0 {
		return nil
	}
	var updates strings.Builder
	for _, r := range refs {
		if err := checkOwnRef(r.Name, r.SHA); err != nil {
			return err
		}
		fmt.Fprintf(&updates, "update %s\x00%s\x00\x00", r.Name, r.SHA)
	}
	_, _, err := runInput(ctx, repo, updates.String(), "update-ref", "-z", "--stdin")
	return err
}

// Refs lists the refs under prefix, which ends with a slash, by name.
func Refs(ctx context.Context, repo, prefix string) ([]Ref, error) {
	if !strings.HasPrefix(prefix, "refs/") || !strings.HasSuffix(prefix, "/") {
		return nil, fmt.Errorf("%q isn't a folder of refs", prefix)
	}
	out, err := run(ctx, repo, "for-each-ref", "--format=%(objectname) %(refname)", prefix)
	if err != nil {
		return nil, err
	}
	var refs []Ref
	for line := range strings.Lines(out) {
		sha, name, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		if strings.HasPrefix(name, prefix) { // git takes prefix for a pattern
			refs = append(refs, Ref{Name: name, SHA: sha})
		}
	}
	return refs, nil
}

// DeleteRefs deletes the refs under prefix, which is under refs/mh/ and ends with a slash.
// After an error, some may be left.
func DeleteRefs(ctx context.Context, repo, prefix string) error {
	if !strings.HasPrefix(prefix, ownRefs) {
		return fmt.Errorf("%q isn't under %s", prefix, ownRefs)
	}
	refs, err := Refs(ctx, repo, prefix)
	if err != nil {
		return err
	}
	for _, r := range refs {
		if _, err := run(ctx, repo, "update-ref", "-d", r.Name, r.SHA); err != nil {
			return err
		}
	}
	return nil
}

// RevParse resolves ref to a commit ID.
func RevParse(ctx context.Context, repo, ref string) (string, error) {
	return runLine(ctx, repo, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
}

// TreeID returns the ID of commit id's tree.
func TreeID(ctx context.Context, repo, id string) (string, error) {
	return runLine(ctx, repo, "rev-parse", "--verify", "--end-of-options", id+"^{tree}")
}

// ReflogEntry is a commit that a branch has pointed at, and the message that
// says how it got there, such as "commit: <subject>".
type ReflogEntry struct {
	SHA     string
	Message string
}

// Reflog returns the entries of a local branch's reflog, newest first, or nil
// if the branch doesn't exist. git drops old entries.
func Reflog(ctx context.Context, repo, branch string) ([]ReflogEntry, error) {
	ref := "refs/heads/" + branch
	if ok, err := refExists(ctx, repo, ref); err != nil || !ok {
		return nil, err
	}
	return reflog(ctx, repo, ref)
}

// RemoteReflog is Reflog for origin/<branch>: what the repo has pushed there or fetched
// from there. git drops it with the ref, as a fetch with --prune does.
func RemoteReflog(ctx context.Context, repo, branch string) ([]ReflogEntry, error) {
	ref := "refs/remotes/origin/" + branch
	log, err := reflog(ctx, repo, ref)
	if err != nil {
		// Only now, since the caller mostly knows that it exists.
		if ok, existsErr := refExists(ctx, repo, ref); existsErr != nil || !ok {
			return nil, existsErr
		}
	}
	return log, err
}

// reflog is Reflog for a full ref name, and fails if there's no such ref.
func reflog(ctx context.Context, repo, ref string) ([]ReflogEntry, error) {
	// Not rev-list, which leaves %gs empty.
	out, err := run(ctx, repo, "log", "-z", "--walk-reflogs", "--no-show-signature", "--no-color", "--encoding=UTF-8",
		"--format=%H %gs", ref, "--")
	if err != nil {
		return nil, err
	}
	var entries []ReflogEntry
	for rec := range strings.SplitSeq(out, "\x00") {
		if rec == "" {
			continue
		}
		sha, msg, ok := strings.Cut(rec, " ")
		if !ok {
			return nil, fmt.Errorf("parsing reflog output %q", rec)
		}
		entries = append(entries, ReflogEntry{SHA: sha, Message: msg})
	}
	return entries, nil
}

// CommitExists reports whether the repo still has commit id, which may have been pruned.
func CommitExists(ctx context.Context, repo, id string) (bool, error) {
	_, err := RevParse(ctx, repo, id)
	if exitCode(err) > 0 {
		return false, nil
	}
	return err == nil, err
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

// CountMissing counts the commits of rev that none of refs has.
func CountMissing(ctx context.Context, repo, rev string, refs ...string) (int, error) {
	out, err := runLine(ctx, repo, append([]string{"rev-list", "--count", rev, "--not"}, refs...)...)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(out)
	if err != nil {
		return 0, fmt.Errorf("parsing rev-list output %q: %w", out, err)
	}
	return n, nil
}

// MergeBase returns the best common ancestor of a and b, or "" without one.
func MergeBase(ctx context.Context, repo, a, b string) (string, error) {
	out, err := runLine(ctx, repo, "merge-base", a, b)
	if exitCode(err) == 1 {
		return "", nil
	}
	return out, err
}

// BeforeMerge returns the commit at which branch was before it got commit id, by first
// parents. That's id itself if the branch was only moved forward to it, and "" if the branch
// has nothing on top of id, or doesn't have it.
func BeforeMerge(ctx context.Context, repo, id, branch string) (string, error) {
	// Not both options at once: git then misses an id that came in through an earlier merge.
	line, err := run(ctx, repo, "rev-list", "--first-parent", id+".."+branch)
	if err != nil {
		return "", err
	}
	with, err := run(ctx, repo, "rev-list", "--ancestry-path", id+".."+branch)
	if err != nil {
		return "", err
	}
	later := map[string]bool{}
	for _, c := range strings.Fields(with) {
		later[c] = true
	}
	merge := ""
	for _, c := range strings.Fields(line) { // the newest first
		if later[c] {
			merge = c
		}
	}
	if merge == "" {
		return "", nil
	}
	return RevParse(ctx, repo, merge+"^1")
}

// Diff returns the changes between two commits without context lines.
func Diff(ctx context.Context, repo, from, to string) (string, error) {
	return diff(ctx, repo, from, to, "--unified=0", "--inter-hunk-context=0", "--binary")
}

// diff has the flags that keep the user's git config from changing the output.
func diff(ctx context.Context, repo, from, to string, format ...string) (string, error) {
	args := append([]string{"diff"}, format...)
	return run(ctx, repo, append(args, "--no-renames", "--no-ext-diff", "--no-textconv", "--no-color", "--no-relative",
		"--submodule=short", "--ignore-submodules=none", from, to, "--")...)
}

// Patch returns the changes between two commits or trees for people and agents to read,
// with renames and context, and with a binary file only named. The user's git config and
// global attributes don't change it. The attributes of the checkout at repo and of its
// .git/info/attributes do, so in a worktree with somebody else's files, these could hide
// changes from the patch.
func Patch(ctx context.Context, repo, from, to string) (string, error) {
	return run(ctx, repo, "-c", "core.attributesFile="+os.DevNull, "-c", "core.quotePath=false", "-c", "diff.suppressBlankEmpty=false",
		"diff", "--patch", "--unified=3", "--inter-hunk-context=0", "--full-index", "--find-renames", "-l1000",
		"--diff-algorithm=myers", "--indent-heuristic", "-O"+os.DevNull, "--src-prefix=a/", "--dst-prefix=b/",
		"--no-ext-diff", "--no-textconv", "--no-color", "--no-relative", "--submodule=short", "--ignore-submodules=none",
		from, to, "--")
}

// FileStat is a changed file's line counts, which are nil for a binary file.
type FileStat struct {
	Path    string `json:"path"`
	Added   *int   `json:"added"`
	Deleted *int   `json:"deleted"`
}

// NumStat returns the files that differ between two commits. A rename is two files.
func NumStat(ctx context.Context, repo, from, to string) ([]FileStat, error) {
	out, err := diff(ctx, repo, from, to, "--numstat", "-z")
	if err != nil {
		return nil, err
	}
	var files []FileStat
	for rec := range strings.SplitSeq(strings.TrimSuffix(out, "\x00"), "\x00") {
		if rec == "" {
			continue
		}
		parts := strings.SplitN(rec, "\t", 3)
		if len(parts) != 3 {
			return nil, fmt.Errorf("parsing numstat output %q", rec)
		}
		f := FileStat{Path: parts[2]}
		if parts[0] != "-" {
			added, errA := strconv.Atoi(parts[0])
			deleted, errD := strconv.Atoi(parts[1])
			if errA != nil || errD != nil {
				return nil, fmt.Errorf("parsing numstat output %q", rec)
			}
			f.Added, f.Deleted = &added, &deleted
		}
		files = append(files, f)
	}
	return files, nil
}

// Commit is one commit of Log. Message has no trailing newlines.
type Commit struct {
	SHA     string   `json:"sha"`
	Parents []string `json:"-"`
	Message string   `json:"message"`
}

// Log returns the commits in to but not in from, oldest first.
func Log(ctx context.Context, repo, from, to string) ([]Commit, error) {
	return Missing(ctx, repo, to, from)
}

// Missing returns the commits of rev that none of refs has, oldest first.
func Missing(ctx context.Context, repo, rev string, refs ...string) ([]Commit, error) {
	args := append([]string{"log", "-z", "--reverse", "--topo-order", "--no-show-signature", "--no-color", "--encoding=UTF-8",
		"--format=%H%n%P%n%B", rev, "--not"}, refs...)
	out, err := run(ctx, repo, append(args, "--")...)
	if err != nil {
		return nil, err
	}
	var commits []Commit
	for rec := range strings.SplitSeq(out, "\x00") {
		if rec == "" {
			continue
		}
		parts := strings.SplitN(rec, "\n", 3)
		if len(parts) != 3 {
			return nil, fmt.Errorf("parsing log output %q", rec)
		}
		commits = append(commits, Commit{SHA: parts[0], Parents: strings.Fields(parts[1]), Message: strings.TrimRight(parts[2], "\n")})
	}
	return commits, nil
}

// ContainedIn reports whether merging branch into target would change nothing,
// which also catches squash and rebase landings. A conflict or any difference
// counts as not contained, as does a branch with unrelated history that adds anything.
func ContainedIn(ctx context.Context, repo, branch, target string) (bool, error) {
	merged, conflicted, err := MergeTree(ctx, repo, target, branch)
	if err != nil || conflicted {
		return false, err
	}
	targetTree, err := runLine(ctx, repo, "rev-parse", "--verify", target+"^{tree}")
	if err != nil {
		return false, err
	}
	return merged == targetTree, nil
}

// MergeTree merges theirs into ours without touching a worktree or a ref, and returns the
// resulting tree. After a conflict, the tree has files with conflict markers.
func MergeTree(ctx context.Context, repo, ours, theirs string) (tree string, conflicted bool, err error) {
	out, err := run(ctx, repo, "merge-tree", "--write-tree", "--no-messages", "--allow-unrelated-histories", ours, theirs)
	tree, _, _ = strings.Cut(out, "\n")
	tree = strings.TrimSpace(tree)
	// Exit 1 also covers unknown refs; only a conflict prints a tree ID.
	if exitCode(err) == 1 && tree != "" {
		return tree, true, nil
	}
	if err != nil {
		return "", false, err
	}
	return tree, false, nil
}
