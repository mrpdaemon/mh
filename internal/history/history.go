package history

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// Names inside <taskDir>/.mh/ and symbolic --since selectors.
const (
	RepoDir  = "history"
	LockName = "history.lock"

	SinceTurn     = "turn"
	SinceApproval = "approval"
)

var (
	// ErrNoApproval is returned by Diff when --since approval is requested and
	// no approval snapshot has been tagged yet.
	ErrNoApproval = errors.New("no approval snapshot recorded yet")
	// ErrNoHistory is returned by Diff when an explicit revision is requested
	// and the task has no history repository yet.
	ErrNoHistory = errors.New("no document history yet")
)

// WarningError is a non-fatal error returned alongside a usable result, such as
// when an unaddable entry in a folder such as notes/ was skipped while the remaining
// documents were still snapshotted or diffed.
type WarningError struct{ Err error }

func (e *WarningError) Error() string { return e.Err.Error() }
func (e *WarningError) Unwrap() error { return e.Err }

// IsWarning reports whether err is a non-fatal WarningError.
func IsWarning(err error) bool {
	var we *WarningError
	return errors.As(err, &we)
}

const staleLockAge = 5 * time.Minute

var staleRefLocks = []string{
	"HEAD.lock",
	filepath.Join("refs", "heads", "main.lock"),
	filepath.Join("refs", "tags", "approval.lock"),
}

// SnapshotOptions configures Snapshot.
type SnapshotOptions struct {
	Now         time.Time // commit timestamp (if non-zero)
	TagApproval bool      // tag HEAD as approval-<n> and move approval to it
}

// SnapshotResult describes the outcome of Snapshot.
type SnapshotResult struct {
	Committed   bool   // true if a new commit was created
	Commit      string // HEAD SHA after snapshot (empty if no commit exists yet)
	ApprovalTag string // e.g. "approval-1" when TagApproval tagged HEAD
}

// UserEdits describes changes since the previous snapshot that the user made to the
// documents whose edits are shown.
type UserEdits struct {
	Files      []string // the changed documents, in the order of the type
	Diff       string   // unified diff from pre-edit snapshot to working tree
	BaseCommit string   // short SHA of the pre-edit snapshot (for truncation pointer)
}

// DiffOptions configures Diff.
type DiffOptions struct {
	Since string   // "", "turn", "approval", or a git revision
	Docs  []string // canonical paths; empty defaults to all of the type's documents
	Stat  bool
}

// Snapshot stages and commits any changes to the documents of the task's type,
// initializing .mh/history lazily. If opts.TagApproval is set and HEAD exists,
// it tags HEAD as approval-<n> and moves the approval tag to HEAD.
//
// If an unaddable entry in a folder causes git add --ignore-errors to fail,
// Snapshot still commits the remaining tracked documents and tags approval,
// returning that warning error alongside the SnapshotResult.
func Snapshot(ctx context.Context, taskDir string, t *tasktype.Type, message string, opts SnapshotOptions) (SnapshotResult, error) {
	absDir, err := filepath.Abs(taskDir)
	if err != nil {
		return SnapshotResult{}, err
	}
	if err := checkMeta(absDir); err != nil {
		return SnapshotResult{}, err
	}
	var res SnapshotResult
	err = fsx.WithLock(lockPath(absDir), func() error {
		var err error
		res, err = snapshotLocked(ctx, absDir, t, message, opts)
		return err
	})
	return res, err
}

// CheckUserEdits checks whether a document of the type whose edits by the user are
// shown changed since the last snapshot. If one did, it returns the canonical file
// list, unified diff, and pre-edit short SHA, and commits the exact staged changes as
// "user-edit" from the same temporary index. If that commit fails, both the
// computed UserEdits and the commit error are returned so the caller can still
// surface the edits while logging the error.
func CheckUserEdits(ctx context.Context, taskDir string, t *tasktype.Type, now time.Time) (*UserEdits, error) {
	absDir, err := filepath.Abs(taskDir)
	if err != nil {
		return nil, err
	}
	if !repoHEADExists(absDir) {
		return nil, nil
	}
	docs := userEditPaths(t)
	if len(docs) == 0 {
		return nil, nil
	}
	var edits *UserEdits
	err = fsx.WithLock(lockPath(absDir), func() error {
		if !repoHEADExists(absDir) {
			return nil
		}
		headSHA, hasHead, err := resolveHead(ctx, absDir)
		if err != nil || !hasHead {
			return err
		}
		shortOut, err := runGit(ctx, absDir, nil, "rev-parse", "--short", headSHA)
		if err != nil {
			return err
		}
		shortSHA := strings.TrimSpace(shortOut)

		tmpEnv, cleanup, err := makeTempIndex()
		if err != nil {
			return err
		}
		defer cleanup()

		if _, err := runGit(ctx, absDir, tmpEnv, "read-tree", headSHA); err != nil {
			return err
		}
		if _, err := stageDocs(ctx, absDir, t, tmpEnv, docs); err != nil {
			return err
		}
		nameArgs := append([]string{"diff", "--cached", "--no-renames", "--name-only", "-z", headSHA, "--"}, docs...)
		namesOut, err := runGit(ctx, absDir, tmpEnv, nameArgs...)
		if err != nil {
			return err
		}
		changed := make(map[string]bool)
		for _, p := range parseNulList(namesOut) {
			changed[p] = true
		}
		var files []string
		for _, p := range docs {
			if changed[p] {
				files = append(files, p)
			}
		}
		if len(files) == 0 {
			return nil
		}
		diffArgs := append([]string{"diff", "--cached", "--no-renames", "--no-ext-diff", "--no-color", "--no-textconv", headSHA, "--"}, files...)
		diffOut, err := runGit(ctx, absDir, tmpEnv, diffArgs...)
		if err != nil {
			return err
		}
		// Record edits before committing so a commit failure still returns them.
		edits = &UserEdits{
			Files:      files,
			Diff:       diffOut,
			BaseCommit: shortSHA,
		}
		cleanStaleRefLocks(absDir)
		commitEnv := append([]string(nil), tmpEnv...)
		if !now.IsZero() {
			ts := now.UTC().Format(time.RFC3339)
			commitEnv = append(commitEnv,
				"GIT_AUTHOR_DATE="+ts,
				"GIT_COMMITTER_DATE="+ts,
			)
		}
		_, err = runGit(ctx, absDir, commitEnv, "commit", "--quiet", "--no-verify", "-m", "user-edit")
		return err
	})
	return edits, err
}

// Diff returns a unified diff (or diffstat when opts.Stat is true) from the
// snapshot named by opts.Since to the current tracked files on disk without
// modifying .mh/history's index. It refuses SinceApproval for a type without
// approval snapshots.
func Diff(ctx context.Context, taskDir string, t *tasktype.Type, opts DiffOptions) (string, error) {
	absDir, err := filepath.Abs(taskDir)
	if err != nil {
		return "", err
	}
	since := opts.Since
	if since == "" {
		since = SinceTurn
	}
	if strings.HasPrefix(since, "-") || strings.HasPrefix(since, "^") {
		return "", fmt.Errorf("invalid revision %q", since)
	}
	if since == SinceApproval && !t.ApprovalSnapshot {
		return "", fmt.Errorf("tasks of type %s have no approval to compare with", t.Name)
	}
	docs := opts.Docs
	if len(docs) == 0 {
		docs = trackedPaths(t)
	}
	if !repoHEADExists(absDir) {
		return "", missingHistoryErr(since)
	}
	var diffOut string
	var folderWarn error
	err = fsx.WithLock(lockPath(absDir), func() error {
		if !repoHEADExists(absDir) {
			return missingHistoryErr(since)
		}
		revSHA, err := resolveSince(ctx, absDir, since)
		if err != nil {
			return err
		}
		if revSHA == "" {
			return nil
		}
		tmpEnv, cleanup, err := makeTempIndex()
		if err != nil {
			return err
		}
		defer cleanup()

		if _, err := runGit(ctx, absDir, tmpEnv, "read-tree", revSHA); err != nil {
			return err
		}
		folderWarn, err = stageDocs(ctx, absDir, t, tmpEnv, docs)
		if err != nil {
			return err
		}
		diffArgs := []string{"diff", "--cached", "--no-ext-diff", "--no-color", "--no-textconv"}
		if opts.Stat {
			diffArgs = append(diffArgs, "--stat")
		}
		diffArgs = append(diffArgs, revSHA, "--")
		diffArgs = append(diffArgs, docs...)
		diffOut, err = runGit(ctx, absDir, tmpEnv, diffArgs...)
		return err
	})
	if err != nil {
		return "", err
	}
	return diffOut, folderWarn
}

func snapshotLocked(ctx context.Context, taskDir string, t *tasktype.Type, message string, opts SnapshotOptions) (SnapshotResult, error) {
	if err := checkMeta(taskDir); err != nil {
		return SnapshotResult{}, err
	}
	if !repoHEADExists(taskDir) {
		hasFiles, err := hasAnyDocument(taskDir, t)
		if err != nil {
			return SnapshotResult{}, err
		}
		if !hasFiles {
			return SnapshotResult{}, nil
		}
	}
	if err := ensureInit(ctx, taskDir); err != nil {
		return SnapshotResult{}, err
	}

	headSHA, hasHead, err := resolveHead(ctx, taskDir)
	if err != nil {
		return SnapshotResult{}, err
	}

	tmpEnv, cleanup, err := makeTempIndex()
	if err != nil {
		return SnapshotResult{}, err
	}
	defer cleanup()

	if hasHead {
		if _, err := runGit(ctx, taskDir, tmpEnv, "read-tree", headSHA); err != nil {
			return SnapshotResult{}, err
		}
	}
	folderWarn, err := stageDocs(ctx, taskDir, t, tmpEnv, trackedPaths(t))
	if err != nil {
		return SnapshotResult{}, err
	}

	var res SnapshotResult
	_, diffErr := runGit(ctx, taskDir, tmpEnv, "diff", "--cached", "--quiet")
	switch {
	case diffErr == nil:
	case exitCode(diffErr) == 1:
		cleanStaleRefLocks(taskDir)
		commitEnv := append([]string(nil), tmpEnv...)
		if !opts.Now.IsZero() {
			ts := opts.Now.UTC().Format(time.RFC3339)
			commitEnv = append(commitEnv,
				"GIT_AUTHOR_DATE="+ts,
				"GIT_COMMITTER_DATE="+ts,
			)
		}
		if _, err := runGit(ctx, taskDir, commitEnv, "commit", "--quiet", "--no-verify", "-m", message); err != nil {
			return SnapshotResult{}, err
		}
		res.Committed = true
	default:
		return SnapshotResult{}, diffErr
	}

	headSHA, hasHead, err = resolveHead(ctx, taskDir)
	if err != nil {
		return SnapshotResult{}, err
	}
	if !hasHead {
		return SnapshotResult{}, folderWarn
	}
	res.Commit = headSHA

	if opts.TagApproval {
		cleanStaleRefLocks(taskDir)
		tag, err := tagApproval(ctx, taskDir, headSHA)
		if err != nil {
			return res, err
		}
		res.ApprovalTag = tag
	}
	return res, folderWarn
}

func tagApproval(ctx context.Context, taskDir, headSHA string) (string, error) {
	out, err := runGit(ctx, taskDir, nil, "tag", "-l", "approval-*")
	if err != nil {
		return "", err
	}
	maxN := 0
	for _, line := range strings.Split(out, "\n") {
		suffix, ok := strings.CutPrefix(strings.TrimSpace(line), "approval-")
		if !ok {
			continue
		}
		if n, err := strconv.Atoi(suffix); err == nil && n > maxN {
			maxN = n
		}
	}
	next := fmt.Sprintf("approval-%d", maxN+1)
	// Update both tags in a single atomic transaction so a lock on approval
	// cannot leave an orphaned approval-<n> behind.
	stdin := fmt.Sprintf("create refs/tags/%s %s\nupdate refs/tags/approval %s\n", next, headSHA, headSHA)
	if _, err := runGitInput(ctx, taskDir, nil, stdin, "update-ref", "--stdin"); err != nil {
		return "", err
	}
	return next, nil
}

func ensureInit(ctx context.Context, taskDir string) error {
	if err := checkMeta(taskDir); err != nil {
		return err
	}
	if repoHEADExists(taskDir) {
		return nil
	}
	meta := metaPath(taskDir)
	tmpDir, err := os.MkdirTemp(meta, "history-init-*")
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()
	initArgs := []string{"init", "--bare", "--quiet", "--template=", "-b", "main", tmpDir}
	if _, err := execGit(ctx, meta, nil, "", initArgs, initArgs); err != nil {
		return err
	}
	dest := repoPath(taskDir)
	if err := os.Rename(tmpDir, dest); err != nil {
		// On filesystems where rename rejects an existing empty target dir,
		// rmdir (never RemoveAll) succeeds only if dest is completely empty.
		if fi, statErr := os.Lstat(dest); statErr == nil && fi.IsDir() && os.Remove(dest) == nil {
			err = os.Rename(tmpDir, dest)
		}
		if err != nil {
			return err
		}
	}
	cleanup = false
	return nil
}

// cleanStaleRefLocks removes known ref locks older than staleLockAge while
// holding history.lock, recovering from a killed git without disturbing a
// freshly acquired lock from an orphaned subprocess.
func cleanStaleRefLocks(taskDir string) {
	repo := repoPath(taskDir)
	cutoff := time.Now().Add(-staleLockAge)
	removeIfStale := func(p string) {
		fi, err := os.Lstat(p)
		if err != nil || fi.IsDir() {
			return
		}
		if fi.ModTime().Before(cutoff) {
			_ = os.Remove(p)
		}
	}
	for _, rel := range staleRefLocks {
		removeIfStale(filepath.Join(repo, rel))
	}
	tagsDir := filepath.Join(repo, "refs", "tags")
	if entries, err := os.ReadDir(tagsDir); err == nil {
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, "approval-") && strings.HasSuffix(name, ".lock") {
				removeIfStale(filepath.Join(tagsDir, name))
			}
		}
	}
}

// stageDocs stages single files separately from paths in the type's folders. Those are
// staged with --ignore-errors so a single unaddable entry in a folder returns
// a non-fatal warning rather than blocking commits, approvals, or diffs.
func stageDocs(ctx context.Context, taskDir string, t *tasktype.Type, extraEnv []string, docs []string) (warn error, err error) {
	if len(docs) == 0 {
		return nil, nil
	}
	lsArgs := append([]string{"ls-files", "-z", "--"}, docs...)
	out, err := runGit(ctx, taskDir, extraEnv, lsArgs...)
	if err != nil {
		return nil, err
	}
	tracked := parseNulList(out)

	var topPaths, folderPaths []string
	for _, p := range docs {
		if inFolder(t, p) {
			folderPaths = append(folderPaths, p)
		} else {
			topPaths = append(topPaths, p)
		}
	}

	topStage, err := filterStageable(taskDir, topPaths, tracked)
	if err != nil {
		return nil, err
	}
	if len(topStage) > 0 {
		addArgs := append([]string{"add", "-A", "-f", "--"}, topStage...)
		if _, err := runGit(ctx, taskDir, extraEnv, addArgs...); err != nil {
			return nil, err
		}
	}

	folderStage, folderWalkErr := filterStageable(taskDir, folderPaths, tracked)
	if folderWalkErr != nil {
		warn = &WarningError{Err: folderWalkErr}
	}
	if len(folderStage) > 0 {
		addArgs := append([]string{"add", "-A", "-f", "--ignore-errors", "--"}, folderStage...)
		if _, addErr := runGit(ctx, taskDir, extraEnv, addArgs...); addErr != nil {
			if ctx.Err() != nil {
				return nil, addErr
			}
			warn = &WarningError{Err: addErr}
		}
	}
	return warn, nil
}

func filterStageable(taskDir string, paths, tracked []string) ([]string, error) {
	var out []string
	var firstErr error
	for _, p := range paths {
		if matchesTracked(p, tracked) {
			out = append(out, p)
			continue
		}
		ok, err := hasDiskFile(taskDir, p)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if ok {
			out = append(out, p)
		}
	}
	return out, firstErr
}

func makeTempIndex() (env []string, cleanup func(), err error) {
	tmpDir, err := os.MkdirTemp("", "mh-hist-*")
	if err != nil {
		return nil, nil, err
	}
	return []string{"GIT_INDEX_FILE=" + filepath.Join(tmpDir, "index")}, func() {
		_ = os.RemoveAll(tmpDir)
	}, nil
}

func resolveHead(ctx context.Context, taskDir string) (sha string, ok bool, err error) {
	out, err := runGit(ctx, taskDir, nil, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		if exitCode(err) == 1 && ctx.Err() == nil {
			return "", false, nil
		}
		return "", false, err
	}
	return strings.TrimSpace(out), true, nil
}

func missingHistoryErr(since string) error {
	switch since {
	case SinceApproval:
		return ErrNoApproval
	case SinceTurn:
		return nil
	default:
		return ErrNoHistory
	}
}

func resolveSince(ctx context.Context, taskDir, since string) (string, error) {
	switch since {
	case SinceTurn:
		sha, ok, err := resolveHead(ctx, taskDir)
		if err != nil || !ok {
			return "", err
		}
		return sha, nil
	case SinceApproval:
		out, err := runGit(ctx, taskDir, nil, "rev-parse", "--verify", "--quiet", "refs/tags/approval^{commit}")
		if err != nil {
			if exitCode(err) == 1 && ctx.Err() == nil {
				return "", ErrNoApproval
			}
			return "", err
		}
		return strings.TrimSpace(out), nil
	default:
		out, err := runGit(ctx, taskDir, nil, "rev-parse", "--verify", "--quiet", "--end-of-options", since+"^{commit}")
		if err != nil {
			if ctx.Err() == nil && exitCode(err) > 0 {
				return "", fmt.Errorf("unknown revision %q", since)
			}
			return "", err
		}
		sha := strings.TrimSpace(out)
		if sha == "" || strings.HasPrefix(sha, "^") {
			return "", fmt.Errorf("unknown revision %q", since)
		}
		return sha, nil
	}
}

func runGit(ctx context.Context, taskDir string, extraEnv []string, args ...string) (string, error) {
	return runGitInput(ctx, taskDir, extraEnv, "", args...)
}

func runGitInput(ctx context.Context, taskDir string, extraEnv []string, input string, args ...string) (string, error) {
	full := make([]string, 0, 27+len(args))
	full = append(full,
		"-c", "core.bare=false",
		"-c", "user.name=mh",
		"-c", "user.email=mh@localhost",
		"-c", "commit.gpgsign=false",
		"-c", "tag.gpgsign=false",
		"-c", "core.hooksPath="+os.DevNull,
		"-c", "core.excludesFile=",
		"-c", "core.attributesFile="+os.DevNull,
		"-c", "diff.external=",
		"-c", "diff.noprefix=false",
		"-c", "diff.mnemonicPrefix=false",
		"-c", "color.ui=never",
		"--literal-pathspecs",
		"--git-dir="+repoPath(taskDir),
		"--work-tree="+taskDir,
	)
	full = append(full, args...)
	return execGit(ctx, taskDir, extraEnv, input, args, full)
}

func execGit(ctx context.Context, dir string, extraEnv []string, input string, displayArgs, fullArgs []string) (string, error) {
	if os.Getenv("MH_DEBUG") == "1" {
		fmt.Fprintln(gitx.DebugOut, "+ "+gitx.CommandLine(dir, fullArgs))
	}
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Dir = dir
	cmd.Env = isolatedEnv(extraEnv)
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	// Don't wait on children that keep pipes open after git is killed.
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
		return stdout.String(), &gitError{args: displayArgs, stderr: stderr.String(), exitCode: code, err: err}
	}
	return stdout.String(), nil
}

func isolatedEnv(extra []string) []string {
	base := os.Environ()
	env := make([]string, 0, len(base)+4+len(extra))
	for _, kv := range base {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "GIT_") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
	)
	return append(env, extra...)
}

type gitError struct {
	args     []string
	stderr   string
	exitCode int
	err      error
}

func (e *gitError) Error() string {
	msg := strings.TrimSpace(e.stderr)
	if msg == "" {
		msg = e.err.Error()
	}
	return fmt.Sprintf("git %s: %s", strings.Join(e.args, " "), msg)
}

func (e *gitError) Unwrap() error { return e.err }

func exitCode(err error) int {
	var ge *gitError
	if errors.As(err, &ge) {
		return ge.exitCode
	}
	return -1
}

func metaPath(taskDir string) string { return filepath.Join(taskDir, task.MetaDir) }
func repoPath(taskDir string) string { return filepath.Join(taskDir, task.MetaDir, RepoDir) }
func lockPath(taskDir string) string { return filepath.Join(taskDir, task.MetaDir, LockName) }

func checkMeta(taskDir string) error {
	meta := metaPath(taskDir)
	if fi, err := os.Stat(meta); errors.Is(err, fs.ErrNotExist) || err == nil && !fi.IsDir() {
		return fmt.Errorf("no %s folder in %s", task.MetaDir, taskDir)
	} else if err != nil {
		return err
	}
	return nil
}

func repoHEADExists(taskDir string) bool {
	fi, err := os.Stat(filepath.Join(repoPath(taskDir), "HEAD"))
	return err == nil && !fi.IsDir()
}

var errFileFound = errors.New("file found")

func hasDiskFile(taskDir, rel string) (bool, error) {
	full := filepath.Join(taskDir, rel)
	fi, err := os.Lstat(full)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !fi.IsDir() {
		return true, nil
	}
	var firstErr error
	err = filepath.WalkDir(full, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}
			if firstErr == nil {
				firstErr = walkErr
			}
			if path == full {
				return walkErr
			}
			return nil
		}
		if !d.IsDir() {
			return errFileFound
		}
		return nil
	})
	if errors.Is(err, errFileFound) {
		return true, firstErr
	}
	if err != nil {
		return false, err
	}
	return false, firstErr
}

func hasAnyDocument(taskDir string, t *tasktype.Type) (bool, error) {
	for _, d := range t.Documents {
		ok, err := hasDiskFile(taskDir, d.Path)
		if ok {
			return true, nil
		}
		if err != nil && !d.Dir {
			return false, err
		}
	}
	return false, nil
}

func matchesTracked(path string, tracked []string) bool {
	prefix := path + "/"
	for _, entry := range tracked {
		if entry == path || strings.HasPrefix(entry, prefix) {
			return true
		}
	}
	return false
}

func parseNulList(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(strings.TrimSuffix(s, "\x00"), "\x00")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
