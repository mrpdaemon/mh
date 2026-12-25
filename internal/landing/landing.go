// Package landing records what `mh task land` pushed, and says whether a commit
// can be lost without losing work (design M2 §5).
package landing

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/gitx"
)

// FileName is the file in .mh/ that holds the task's landings.
const FileName = "landings.toml"

// Record is one landing (design M2 §5.2).
type Record struct {
	Repo          string    `toml:"repo" json:"repo"`
	Worktree      string    `toml:"worktree" json:"worktree"` // relative to the task folder
	Branch        string    `toml:"branch" json:"branch"`
	DefaultBranch string    `toml:"default_branch" json:"default_branch"`
	Before        string    `toml:"before" json:"before"` // origin/<default> before the push; "" when recovered afterwards
	SHA           string    `toml:"sha" json:"sha"`
	Commits       int       `toml:"commits" json:"commits"`
	Approved      string    `toml:"approved" json:"approved"`
	Reviewed      string    `toml:"reviewed" json:"reviewed"` // "" without a final review
	Landed        time.Time `toml:"landed" json:"landed"`
}

type file struct {
	Landings []Record `toml:"landings"`
}

// A branch name here would make whatever it points at look landed.
var commitID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

func (r *Record) check() error {
	if r.Repo == "" || r.SHA == "" {
		return errors.New("repo or sha is missing")
	}
	for _, id := range []string{r.Before, r.SHA, r.Approved, r.Reviewed} {
		if id != "" && !commitID.MatchString(id) {
			return fmt.Errorf("%q isn't a full commit ID", id)
		}
	}
	return nil
}

func filePath(taskDir string) string { return filepath.Join(taskDir, ".mh", FileName) }

// Load returns the task's landings, oldest first, or nil without a file.
func Load(taskDir string) ([]Record, error) {
	path := filePath(taskDir)
	var f file
	if _, err := toml.DecodeFile(path, &f); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	for i := range f.Landings {
		if err := f.Landings[i].check(); err != nil {
			return nil, fmt.Errorf("reading %s: landing %d: %w", path, i+1, err)
		}
	}
	return f.Landings, nil
}

// Append adds r to the task's landings. The caller holds the task's lock.
func Append(taskDir string, r Record) error {
	if err := r.check(); err != nil {
		return err
	}
	landings, err := Load(taskDir)
	if err != nil {
		return err
	}
	r.Landed = r.Landed.UTC().Truncate(time.Second)
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	enc.Indent = ""
	if err := enc.Encode(file{append(landings, r)}); err != nil {
		return err
	}
	return fsx.WriteFileAtomic(filePath(taskDir), buf.Bytes(), 0o644)
}

// ForRepo returns the landings in the named repo.
func ForRepo(landings []Record, repo string) []Record {
	var out []Record
	for _, r := range landings {
		if r.Repo == repo {
			out = append(out, r)
		}
	}
	return out
}

// Verdict says why a commit is safe to lose, or that it isn't.
type Verdict string

const (
	Landed    Verdict = "landed"    // in the default branch, or in the history of a recorded landing
	Pushed    Verdict = "pushed"    // in its own pushed branch
	Contained Verdict = "contained" // merging it into the default branch would change nothing
	Unique    Verdict = "unique"    // not safe
)

// Safe checks whether losing rev loses no work (design M2 §5.6). pushed is the
// ref of its pushed branch, or "" to leave that out, and landings are those of
// this repo. Callers pass full ref names, since a tag or a local branch named
// origin/<b> would shadow a short one.
func Safe(ctx context.Context, main, rev, pushed, target string, landings []Record) (Verdict, error) {
	if ok, err := gitx.IsAncestor(ctx, main, rev, target); err != nil {
		return Unique, err
	} else if ok {
		return Landed, nil
	}
	if pushed != "" {
		if ok, err := gitx.IsAncestor(ctx, main, rev, pushed); err != nil {
			return Unique, err
		} else if ok {
			return Pushed, nil
		}
	}
	for _, l := range landings {
		if ok, err := inLanding(ctx, main, rev, target, l); err != nil {
			return Unique, err
		} else if ok {
			return Landed, nil
		}
	}
	if ok, err := gitx.ContainedIn(ctx, main, rev, target); err != nil {
		return Unique, err
	} else if ok {
		return Contained, nil
	}
	return Unique, nil
}

// inLanding reports whether rev went into landing l, which must still be in
// target: the default branch may have been reset since.
func inLanding(ctx context.Context, main, rev, target string, l Record) (bool, error) {
	if ok, err := knownAncestor(ctx, main, l.SHA, target, l.SHA); err != nil || !ok {
		return false, err
	}
	// Not l.SHA: whatever is in its history is in target's too.
	for _, id := range []string{l.Approved, l.Reviewed} {
		if id == "" {
			continue
		}
		if ok, err := knownAncestor(ctx, main, rev, id, id); err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

// knownAncestor is gitx.IsAncestor, but false if git no longer has commit id,
// which is a or b.
func knownAncestor(ctx context.Context, repo, a, b, id string) (bool, error) {
	if ok, err := gitx.CommitExists(ctx, repo, id); err != nil || !ok {
		return false, err
	}
	return gitx.IsAncestor(ctx, repo, a, b)
}

// SameChange reports whether commits a and b carry the same change: their diffs
// against their merge bases with target add and remove the same lines in the
// same files (design M2 §5.1). An empty change is only the same as itself.
func SameChange(ctx context.Context, repo, a, b, target string) (bool, error) {
	var ids, bases, diffs [2]string
	for i, rev := range []string{a, b} {
		var err error
		if ids[i], err = gitx.RevParse(ctx, repo, rev); err != nil {
			return false, err
		}
	}
	if ids[0] == ids[1] {
		return true, nil
	}
	for i, id := range ids {
		var err error
		if bases[i], err = gitx.MergeBase(ctx, repo, id, target); err != nil || bases[i] == "" {
			return false, err
		}
		if diffs[i], err = gitx.Diff(ctx, repo, bases[i], id); err != nil || diffs[i] == "" {
			return false, err
		}
	}
	if bases[0] == bases[1] {
		// Stricter than comparing the changes, which can't see a line that moved.
		d, err := gitx.Diff(ctx, repo, ids[0], ids[1])
		return err == nil && d == "", err
	}
	return changeOnly(diffs[0]) == changeOnly(diffs[1]), nil
}

// changeOnly drops a diff's index and @@ lines, which a rebase changes. Without
// context lines, no content line can look like one.
func changeOnly(diff string) string {
	var sb strings.Builder
	for line := range strings.Lines(diff) {
		if !strings.HasPrefix(line, "index ") && !strings.HasPrefix(line, "@@ ") {
			sb.WriteString(line)
		}
	}
	return sb.String()
}
