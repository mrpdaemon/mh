// Package gitx is a thin wrapper over the git CLI (design §7). Every call runs
// `git -C <dir>`, captures stdout and stderr, and returns *Error on failure.
package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// DebugOut receives the command line of every git call when MH_DEBUG=1.
var DebugOut io.Writer = os.Stderr

// Error is a failed git command.
type Error struct {
	Dir      string
	Args     []string
	Stderr   string
	ExitCode int // -1 if git didn't run or was killed
	Err      error
}

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		msg = e.Err.Error()
	}
	return fmt.Sprintf("%s: %s", CommandLine(e.Dir, e.Args), msg)
}

func (e *Error) Unwrap() error { return e.Err }

// FetchError is a failed fetch. Callers treat it as a warning and carry on
// with local refs.
type FetchError struct{ Err error }

func (e *FetchError) Error() string { return "fetch failed: " + e.Err.Error() }
func (e *FetchError) Unwrap() error { return e.Err }

// IsWarning reports whether err is warning-class, such as a failed fetch.
func IsWarning(err error) bool {
	var fe *FetchError
	return errors.As(err, &fe)
}

// CommandLine renders a git call as a shell-quoted command line.
func CommandLine(dir string, args []string) string {
	parts := []string{"git", "-C", shellQuote(dir)}
	for _, a := range args {
		parts = append(parts, shellQuote(a))
	}
	return strings.Join(parts, " ")
}

// shellQuote also quotes what bash or zsh would expand: {a,b}, ~name and =name.
func shellQuote(s string) string {
	safe := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			strings.ContainsRune("-_./=:@+,^", r)
	}
	if s != "" && s[0] != '=' && strings.IndexFunc(s, func(r rune) bool { return !safe(r) }) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// run executes git in dir and returns its stdout.
func run(ctx context.Context, dir string, args ...string) (string, error) {
	out, _, err := runWarn(ctx, dir, args...)
	return out, err
}

// runWarn is run that also returns stderr, where git warns even if it succeeds.
func runWarn(ctx context.Context, dir string, args ...string) (string, string, error) {
	return runInput(ctx, dir, "", args...)
}

// runInput is runWarn with something for git to read from stdin.
func runInput(ctx context.Context, dir, stdin string, args ...string) (string, string, error) {
	if os.Getenv("MH_DEBUG") == "1" {
		fmt.Fprintln(DebugOut, "+ "+CommandLine(dir, args))
	}
	// The context's options are in no message, since they're long and the same each time.
	cmd := exec.CommandContext(ctx, "git", slices.Concat([]string{"-C", dir}, contextOptions(ctx), args)...)
	cmd.Env = environ(ctx)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	// Don't wait on children such as ssh that keep the pipes open after git is killed.
	cmd.WaitDelay = 5 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		code := -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		return stdout.String(), stderr.String(), &Error{Dir: dir, Args: args, Stderr: stderr.String(), ExitCode: code, Err: err}
	}
	return stdout.String(), stderr.String(), nil
}

// runLine is run with surrounding whitespace trimmed from stdout.
func runLine(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := run(ctx, dir, args...)
	return strings.TrimSpace(out), err
}

// exitCode returns the exit code of a git *Error, or -1.
func exitCode(err error) int {
	var ge *Error
	if errors.As(err, &ge) {
		return ge.ExitCode
	}
	return -1
}

// CommonDir returns the absolute path of the repository's common git dir,
// which for a linked worktree is the main checkout's .git.
func CommonDir(ctx context.Context, dir string) (string, error) {
	return runLine(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
}

// GitDir returns the absolute path of the folder with git's state of the working tree
// at dir, which for a linked worktree is its admin folder.
func GitDir(ctx context.Context, dir string) (string, error) {
	return runLine(ctx, dir, "rev-parse", "--absolute-git-dir")
}

// TopLevel returns the root of the working tree containing dir.
func TopLevel(ctx context.Context, dir string) (string, error) {
	return runLine(ctx, dir, "rev-parse", "--show-toplevel")
}

// TopLevelAndCommonDir is TopLevel, and the CommonDir of dir if git could tell both at
// once. Otherwise common is "", and CommonDir says why.
func TopLevelAndCommonDir(ctx context.Context, dir string) (top, common string, err error) {
	out, err := run(ctx, dir, "rev-parse", "--show-toplevel", "--path-format=absolute", "--git-common-dir")
	// A path with a newline in it gives more lines.
	if lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n"); err == nil && len(lines) == 2 {
		return strings.TrimSpace(lines[0]), strings.TrimSpace(lines[1]), nil
	}
	top, err = TopLevel(ctx, dir)
	return top, "", err
}

// IsRepo reports whether dir is inside a git working tree.
func IsRepo(ctx context.Context, dir string) bool {
	out, err := runLine(ctx, dir, "rev-parse", "--is-inside-work-tree")
	return err == nil && out == "true"
}

// DefaultBranch returns configured if non-empty, else the branch origin/HEAD
// points at, else "main".
func DefaultBranch(ctx context.Context, repo, configured string) string {
	if configured != "" {
		return configured
	}
	if b, ok := OriginHead(ctx, repo); ok {
		return b
	}
	return "main"
}

// OriginHead returns the branch origin/HEAD points at, or false if it isn't set.
func OriginHead(ctx context.Context, repo string) (string, bool) {
	// Not --short, which is ambiguous when a local branch is named origin/<b>.
	out, err := runLine(ctx, repo, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD")
	b, ok := strings.CutPrefix(out, "refs/remotes/origin/")
	return b, err == nil && ok && b != ""
}

// Clone clones url into dir, which must not exist yet. Missing parents are created.
func Clone(ctx context.Context, url, dir string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	_, err = run(ctx, filepath.Dir(dir), "clone", "--quiet", "--", url, dir)
	return err
}

// RemoteURL returns the configured URL of remote name.
func RemoteURL(ctx context.Context, repo, name string) (string, error) {
	return runLine(ctx, repo, "remote", "get-url", "--", name)
}

// ExpandURL returns the URL that git uses for url, with the user's insteadOf rules applied.
func ExpandURL(ctx context.Context, dir, url string) (string, error) {
	return runLine(ctx, dir, "ls-remote", "--get-url", "--", url)
}

// RemoteURLs returns the URLs and push URLs of all remotes of the checkout at
// dir as they are in git's config, without the user's insteadOf rules applied.
func RemoteURLs(ctx context.Context, dir string) (urls, pushURLs []string, err error) {
	// Without this check, git config outside a repo succeeds and finds no remotes.
	prefix, err := runLine(ctx, dir, "rev-parse", "--show-prefix")
	if err != nil {
		return nil, nil, err
	}
	if prefix != "" {
		return nil, nil, fmt.Errorf("%s isn't the root of a git checkout", dir)
	}
	out, err := run(ctx, dir, "config", "--null", "--get-regexp", `^remote\..*\.(push)?url$`)
	if err != nil && exitCode(err) != 1 { // 1: nothing matches
		return nil, nil, err
	}
	for rec := range strings.SplitSeq(out, "\x00") {
		key, url, _ := strings.Cut(rec, "\n")
		switch {
		case url == "":
		case strings.HasSuffix(key, ".pushurl"):
			pushURLs = append(pushURLs, url)
		default:
			urls = append(urls, url)
		}
	}
	return urls, pushURLs, nil
}

// Fetch fetches ref from origin, updating origin/<ref>. Failures are returned
// as *FetchError.
func Fetch(ctx context.Context, repo, ref string) error {
	if _, err := run(ctx, repo, "fetch", "--quiet", "origin", ref); err != nil {
		return &FetchError{Err: err}
	}
	return nil
}

// FetchAll fetches every branch of origin into refs/remotes/origin and changes
// nothing else, whatever refspecs the repo's config has. It doesn't prune, since
// a stale origin/<b> may be all that keeps some commits. Failures are returned
// as *FetchError.
func FetchAll(ctx context.Context, repo string) error {
	return fetchOnly(ctx, repo, "origin", "+refs/heads/*:refs/remotes/origin/*")
}

// FetchBranches is FetchAll for the given branches, which origin must have.
func FetchBranches(ctx context.Context, repo string, branches ...string) error {
	var refspecs []string
	for _, b := range branches {
		refspecs = append(refspecs, "+refs/heads/"+b+":refs/remotes/origin/"+b)
	}
	return fetchOnly(ctx, repo, "origin", refspecs...)
}

// FetchCommit fetches ref, a full ref name or a commit ID, from remote without
// writing any ref, so git may prune what it fetched later. Failures are returned
// as *FetchError.
func FetchCommit(ctx context.Context, repo, remote, ref string) error {
	return fetchOnly(ctx, repo, remote, ref)
}

// fetchOnly changes nothing that the refspecs don't name.
func fetchOnly(ctx context.Context, repo, remote string, refspecs ...string) error {
	// Automatic maintenance would prune worktree records and loose objects.
	args := append([]string{"fetch", "--quiet", "--no-prune", "--no-tags", "--no-recurse-submodules", "--no-auto-maintenance",
		"--no-write-fetch-head", "--refmap=", "--", remote}, refspecs...)
	if _, err := run(ctx, repo, args...); err != nil {
		return &FetchError{Err: err}
	}
	return nil
}

// RemoteHeads asks origin for the names of its branches. Failures are returned
// as *FetchError.
func RemoteHeads(ctx context.Context, repo string) (map[string]bool, error) {
	out, err := run(ctx, repo, "ls-remote", "--quiet", "--heads", "origin")
	if err != nil {
		return nil, &FetchError{Err: err}
	}
	heads := map[string]bool{}
	for line := range strings.Lines(out) {
		_, ref, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		if b, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			heads[b] = true
		}
	}
	return heads, nil
}

// PullFFOnly fast-forwards the checked-out branch from origin/<branch>.
func PullFFOnly(ctx context.Context, repo, branch string) error {
	_, err := run(ctx, repo, "pull", "--quiet", "--ff-only", "origin", branch)
	return err
}

// FetchIntoBranch fast-forwards a branch that isn't checked out (`fetch origin b:b`).
func FetchIntoBranch(ctx context.Context, repo, branch string) error {
	_, err := run(ctx, repo, "fetch", "--quiet", "origin", branch+":"+branch)
	return err
}

// CurrentBranch returns the checked-out branch, or "" when HEAD is detached.
func CurrentBranch(ctx context.Context, dir string) (string, error) {
	// Not --short, which gives heads/<b> when a tag shares the branch's name.
	out, err := runLine(ctx, dir, "symbolic-ref", "--quiet", "HEAD")
	if err != nil && exitCode(err) == 1 {
		return "", nil
	}
	return strings.TrimPrefix(out, "refs/heads/"), err
}

// Head returns the commit ID of HEAD.
func Head(ctx context.Context, dir string) (string, error) {
	return runLine(ctx, dir, "rev-parse", "--verify", "HEAD")
}

// StatusPorcelain returns `git status --porcelain=v1 -z` output; empty means
// clean. It doesn't write the refreshed index back.
func StatusPorcelain(ctx context.Context, dir string) (string, error) {
	return run(ctx, dir, "--no-optional-locks", "status", "--porcelain=v1", "-z")
}

// WorktreeFiles returns the paths that differ from HEAD, untracked ones
// included, and those that git ignores. A folder that is untracked or ignored
// as a whole is one path. The user's git config can't hide any, and it's an
// error if git had to leave some out, as it does for an unreadable subfolder.
func WorktreeFiles(ctx context.Context, dir string) (changed, ignored []string, err error) {
	changed, ignored, warning, err := worktreeFiles(ctx, dir)
	if err == nil {
		err = warning
	}
	if err != nil {
		return nil, nil, err
	}
	return changed, ignored, nil
}

// ChangedFiles returns the first list of WorktreeFiles. A warning of git's is only an error if
// some folder can't be listed or entered, which makes git leave files out. git also warns about
// what hides nothing, such as a pattern in somebody else's .gitattributes.
func ChangedFiles(ctx context.Context, dir string) ([]string, error) {
	changed, _, warning, err := worktreeFiles(ctx, dir)
	if err != nil {
		return nil, err
	}
	if warning == nil {
		return changed, nil
	}
	// Not by git's words, which are in the user's language.
	if filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil {
			_, err = d.Info() // fails in a folder that can only be listed
		}
		return err
	}) != nil {
		return nil, warning
	}
	return changed, nil
}

// worktreeFiles is WorktreeFiles with what git warned about apart from err.
func worktreeFiles(ctx context.Context, dir string) (changed, ignored []string, warning, err error) {
	out, warnings, err := runWarn(ctx, dir, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--no-renames",
		"--untracked-files=normal", "--ignored", "--ignore-submodules=none")
	if err != nil {
		return nil, nil, nil, err
	}
	if w := strings.TrimSpace(warnings); w != "" {
		warning = fmt.Errorf("git status: %s", w)
	}
	for rec := range strings.SplitSeq(out, "\x00") {
		if len(rec) < 4 {
			continue
		}
		if rec[:3] == "!! " {
			ignored = append(ignored, rec[3:])
		} else {
			changed = append(changed, rec[3:])
		}
	}
	return changed, ignored, warning, nil
}

// AheadBehind counts commits on rev but not upstream (ahead), and on upstream
// but not rev (behind).
func AheadBehind(ctx context.Context, dir, rev, upstream string) (ahead, behind int, err error) {
	out, err := runLine(ctx, dir, "rev-list", "--left-right", "--count", rev+"..."+upstream)
	if err != nil {
		return 0, 0, err
	}
	if _, err := fmt.Sscanf(out, "%d %d", &ahead, &behind); err != nil {
		return 0, 0, fmt.Errorf("parsing rev-list output %q: %w", out, err)
	}
	return ahead, behind, nil
}
