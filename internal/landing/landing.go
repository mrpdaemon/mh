// Package landing records what `mh task land` pushed, and says whether a commit
// can be lost without losing work (design M2 §5).
package landing

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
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
	Pushed    Verdict = "pushed"    // in its own pushed branch, or the PR that it was made for
	Contained Verdict = "contained" // merging it into the default branch would change nothing
	Merged    Verdict = "merged"    // in a PR that was merged into the default branch
	Unique    Verdict = "unique"    // not safe
)

// Safe checks whether losing rev loses no work (design M2 §5.6, M3 §5.5). pushed
// is the ref of its pushed branch, or the head of a PR that stands for one, or "" to
// leave that out, landings are those of this repo, and prs may be nil. Callers pass
// commit IDs or full ref names, since a tag or a local branch named origin/<b> would
// shadow a short one.
func Safe(ctx context.Context, main, rev, pushed, target string, landings []Record, prs PRs) (Verdict, error) {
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
	for _, l := range landings {
		if ok, err := inReplacedTip(ctx, main, rev, target, l); err != nil {
			return Unique, err
		} else if ok {
			return Landed, nil
		}
	}
	if prs == nil {
		return Unique, nil
	}
	list, err := prs(ctx)
	if err != nil {
		return Unique, err
	}
	if ok, err := inMergedPRs(ctx, main, rev, target, list); err != nil {
		return Unique, err
	} else if ok {
		return Merged, nil
	}
	return Unique, nil
}

// inReplacedTip reports whether rev is in the history of an earlier tip of
// landing l's branch that a later tip with the same change replaced on the way
// to the landing, as when the branch was squashed, changed and reviewed again.
func inReplacedTip(ctx context.Context, main, rev, target string, l Record) (bool, error) {
	if l.Branch == "" || l.Before == "" {
		return false, nil
	}
	if ok, err := knownAncestor(ctx, main, l.SHA, target, l.SHA); err != nil || !ok {
		return false, err
	}
	if ok, err := gitx.CommitExists(ctx, main, l.Before); err != nil || !ok {
		return false, err
	}
	tips, err := tipsBefore(ctx, main, l)
	if err != nil {
		return false, err
	}
	found := false
	has := make([]bool, len(tips)) // whether the tip has rev in its history
	for i, h := range tips {
		if has[i], err = gitx.IsAncestor(ctx, main, rev, h.id); err != nil {
			return false, err
		}
		found = found || has[i]
	}
	if !found {
		return false, nil
	}

	// Not against target: it has the landing, whose change would be empty.
	hist := &history{repo: main, before: l.Before, changes: map[string]change{}}
	landed := map[string]bool{}
	add := func(tip string) error {
		commits, err := gitx.Log(ctx, main, l.Before, tip)
		for _, c := range commits {
			landed[c.SHA] = true
		}
		return err
	}
	for _, id := range []string{l.SHA, l.Approved, l.Reviewed} {
		if id == "" {
			continue
		}
		if ok, err := gitx.CommitExists(ctx, main, id); err != nil {
			return false, err
		} else if !ok {
			continue
		}
		if err := add(id); err != nil {
			return false, err
		}
	}
	done := make([]bool, len(tips))
	for more := true; more; {
		more = false
		for i, h := range tips {
			if done[i] {
				continue
			}
			if ok, err := hist.replaced(ctx, h, tips, landed); err != nil {
				return false, err
			} else if !ok {
				continue
			}
			done[i] = true
			if back, err := hist.cameBack(ctx, h.id); err != nil {
				return false, err
			} else if back {
				continue
			}
			if has[i] {
				return true, nil
			}
			if err := add(h.id); err != nil {
				return false, err
			}
			more = true
		}
	}
	return false, nil
}

// history has the changes of commits since before, each computed once.
type history struct {
	repo, before string
	changes      map[string]change
}

func (h *history) change(ctx context.Context, id string) (change, error) {
	c, ok := h.changes[id]
	if !ok {
		var err error
		if c, err = changeOf(ctx, h.repo, id, h.before); err != nil {
			return change{}, err
		}
		h.changes[id] = c
	}
	return c, nil
}

// replaced reports whether a newer tip that landed has old's change. Only a
// newer one: a tip that undoes a later commit has the change of an older one.
func (h *history) replaced(ctx context.Context, old tip, tips []tip, landed map[string]bool) (bool, error) {
	want, err := h.change(ctx, old.id)
	if err != nil {
		return false, err
	}
	for _, n := range tips {
		if !landed[n.id] || !n.replaces(old) {
			continue
		}
		if c, err := h.change(ctx, n.id); err != nil {
			return false, err
		} else if !c.same(want) {
			continue
		}
		if ok, err := h.madeFrom(ctx, n, old, tips); err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

// madeFrom checks n, which replaces old by its own entry, if it only rebased or
// reworded the tip before it. Then that one must be old or replace it too: after
// going back to an older state, a rebase doesn't make it a replacement.
func (h *history) madeFrom(ctx context.Context, n, old tip, tips []tip) (bool, error) {
	for n.replaces(old) {
		if n.from == old.id {
			return true, nil
		}
		c, err := h.change(ctx, n.id)
		if err != nil {
			return false, err
		}
		if prev, err := h.change(ctx, n.from); err != nil || !prev.same(c) {
			return err == nil, err
		}
		n = tips[slices.IndexFunc(tips, func(t tip) bool { return t.id == n.from })]
	}
	return false, nil
}

// cameBack reports whether tip's history already had its change, and then
// another one, or a change that differs only by moved lines. If tip was then
// dropped and that commit made again, the new one looks like tip's replacement.
func (h *history) cameBack(ctx context.Context, tip string) (bool, error) {
	want, err := h.change(ctx, tip)
	if err != nil {
		return false, err
	}
	commits, err := gitx.Log(ctx, h.repo, h.before, tip)
	if err != nil {
		return false, err
	}
	trees := map[string]string{want.base: want.tree}  // by merge base, of the commits with tip's hash
	had, left := map[string]bool{}, map[string]bool{} // in the commit's history, or itself
	for _, c := range commits {                       // parents first
		ch, err := h.change(ctx, c.SHA)
		if err != nil {
			return false, err
		}
		for _, p := range c.Parents {
			had[c.SHA] = had[c.SHA] || had[p]
			left[c.SHA] = left[c.SHA] || left[p]
		}
		if ch.hash == want.hash {
			if tree, ok := trees[ch.base]; ok && tree != ch.tree {
				return true, nil // a comparison after a rebase can't see that a line moved
			}
			trees[ch.base] = ch.tree
		}
		if ch.same(want) {
			had[c.SHA] = true
		} else if had[c.SHA] {
			left[c.SHA] = true
		}
	}
	return left[tip], nil
}

// tip is a commit that a branch has pointed at.
type tip struct {
	id             string
	newest, oldest int    // its entries in the reflog, where 0 is the newest
	made           bool   // whether a commit or a rebase made it, by its oldest entry
	from           string // the tip before its oldest entry, or ""
}

// replaces reports whether t is newer than old and made in a way that counts.
func (t tip) replaces(old tip) bool { return t.made && t.oldest < old.newest }

// madeTip matches the reflog messages that a squash or a rebase leaves. A reset
// or a cherry-pick can bring back an older state after something was dropped.
var madeTip = regexp.MustCompile(`^(commit( \(amend\))?|rebase \(finish\)|pull( .*)? \(finish\)): `)

// tipsBefore returns the distinct tips of landing l's branch up to the landing,
// by their newest entries, or nil if the reflog doesn't have the landing.
func tipsBefore(ctx context.Context, main string, l Record) ([]tip, error) {
	log, err := gitx.Reflog(ctx, main, l.Branch)
	if err != nil {
		return nil, err
	}
	first := -1
	for i, e := range log {
		if e.SHA == l.SHA {
			first = i
		}
	}
	if first < 0 {
		return nil, nil
	}
	var tips []tip
	index := map[string]int{}
	log = log[first:]
	for i, e := range log {
		t, ok := index[e.SHA]
		if !ok {
			t = len(tips)
			index[e.SHA] = t
			tips = append(tips, tip{id: e.SHA, newest: i})
		}
		tips[t].oldest, tips[t].made, tips[t].from = i, madeTip.MatchString(e.Message), ""
		if i+1 < len(log) {
			tips[t].from = log[i+1].SHA
		}
	}
	return tips, nil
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

// change is what a commit changes since its merge base with a target.
type change struct {
	base, tree string
	hash       string // of the diff's changeOnly, or "" if it's empty or there's no merge base
}

func changeOf(ctx context.Context, repo, id, target string) (change, error) {
	base, err := gitx.MergeBase(ctx, repo, id, target)
	if err != nil || base == "" {
		return change{}, err
	}
	diff, err := gitx.Diff(ctx, repo, base, id)
	if err != nil || diff == "" {
		return change{}, err
	}
	tree, err := gitx.TreeID(ctx, repo, id)
	if err != nil {
		return change{}, err
	}
	return change{base: base, tree: tree, hash: fmt.Sprintf("%x", sha256.Sum256([]byte(changeOnly(diff))))}, nil
}

func (c change) same(o change) bool {
	if c.hash == "" || o.hash == "" {
		return false
	}
	if c.base == o.base {
		// Stricter than comparing the hashes, which can't see a line that moved.
		return c.tree == o.tree
	}
	return c.hash == o.hash
}

// SameChange reports whether commits a and b carry the same change: their diffs
// against their merge bases with target add and remove the same lines in the
// same files (design M2 §5.1). An empty change is only the same as itself.
func SameChange(ctx context.Context, repo, a, b, target string) (bool, error) {
	var ids [2]string
	for i, rev := range []string{a, b} {
		var err error
		if ids[i], err = gitx.RevParse(ctx, repo, rev); err != nil {
			return false, err
		}
	}
	if ids[0] == ids[1] {
		return true, nil
	}
	var changes [2]change
	for i, id := range ids {
		var err error
		if changes[i], err = changeOf(ctx, repo, id, target); err != nil || changes[i].hash == "" {
			return false, err
		}
	}
	return changes[0].same(changes[1]), nil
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
