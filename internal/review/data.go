package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/gitx"
)

// dataDir has a folder per pull request, named like its worktree, with these files.
const (
	dataDir     = "prs"
	prFile      = "pr.json"
	threadsFile = "threads.json"
	roundsFile  = "rounds.json"
	fullFile    = "full.diff"
	sinceFile   = "since.diff"
)

// prData is pr.json. BaseSHA and RulesSHA belong to DiffHead, and the rest is from GitHub,
// Head included.
type prData struct {
	Number      int       `json:"number"`
	URL         string    `json:"url"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Author      string    `json:"author"`
	State       string    `json:"state"`
	Draft       bool      `json:"draft"`
	Head        string    `json:"head"`
	Base        string    `json:"base"`
	DiffHead    string    `json:"diff_head"` // the commit that the worktree was at, to which the diffs go
	BaseSHA     string    `json:"base_sha"`  // where the change begins
	RulesSHA    string    `json:"rules_sha"` // the newest commit of the default branch that it's based on
	Public      bool      `json:"public"`
	Asked       time.Time `json:"asked"`
}

// Values of Round.Event.
const (
	EventComment = "comment"
	EventApprove = "approve"
)

// Round is a review that the user has posted.
type Round struct {
	Round    int       `json:"round"`
	Commit   string    `json:"commit"`
	At       time.Time `json:"at"`
	Event    string    `json:"event"`
	Review   string    `json:"review"`   // the ID of the review
	Comments []string  `json:"comments"` // the IDs of its comments in the code
	Threads  []string  `json:"threads"`  // the IDs of the threads that they're in
}

type roundsData struct {
	Rounds []Round `json:"rounds"`
}

// data is the folder of one pull request.
type data struct {
	dir    string
	main   string // the repo's main checkout
	before prData // as it was; zero if there was none
	rounds []Round
	noBase error // why origin/<base> couldn't be fetched, and isn't there from before either
}

// diffs is what a worktree's commit is measured to have changed.
type diffs struct {
	head, base, rules string
	full              string
	since             *string // nil for no file
	notes             []string
}

// read reads what the next refresh builds on. Only rounds.json can have something that GitHub
// can't give again: a round without the marker.
func (d *data) read() error {
	if b, err := os.ReadFile(filepath.Join(d.dir, prFile)); err == nil && json.Unmarshal(b, &d.before) != nil {
		d.before = prData{}
	}
	path := filepath.Join(d.dir, roundsFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	var file roundsData
	if err := json.Unmarshal(b, &file); err != nil {
		return fmt.Errorf("reading %s: %w; remove it, and mh builds it again from the reviews on GitHub", path, err)
	}
	d.rounds = file.Rounds
	return nil
}

// addRounds adds the user's reviews that start with marker and aren't there yet.
func (d *data) addRounds(talk github.Discussion, marker string) {
	if marker == "" {
		return
	}
	for _, review := range talk.Reviews {
		if !review.Own || !strings.HasPrefix(review.Body, marker) ||
			slices.ContainsFunc(d.rounds, func(r Round) bool { return r.Review == review.ID }) {
			continue
		}
		round := Round{Round: 1, Commit: review.Commit, At: review.At, Event: EventComment, Review: review.ID, Comments: []string{}, Threads: []string{}}
		for _, r := range d.rounds {
			round.Round = max(round.Round, r.Round+1)
		}
		if review.State == github.Approved {
			round.Event = EventApprove
		}
		for _, t := range talk.Threads {
			for _, c := range t.Comments {
				if c.ReviewID != review.ID {
					continue
				}
				round.Comments = append(round.Comments, c.ID)
				if !slices.Contains(round.Threads, t.ID) {
					round.Threads = append(round.Threads, t.ID)
				}
			}
		}
		d.rounds = append(d.rounds, round)
	}
}

// keep makes the refs under prefix follow the rounds, one for each. A round whose commit is
// gone on GitHub too has none.
func (d *data) keep(ctx context.Context, prefix string) (notes []string) {
	if len(d.rounds) == 0 {
		return nil
	}
	refs, err := gitx.Refs(ctx, d.main, prefix)
	if err != nil {
		return []string{fmt.Sprintf("git may drop the commits of the rounds: %v", err)}
	}
	// Rounds from a rounds.json that was built again can have other numbers. Before these change,
	// all others are there, so that no commit of a round is without a ref in between.
	var wrong []gitx.Ref
	for _, r := range d.rounds {
		ref := gitx.Ref{Name: fmt.Sprintf("%s%d", prefix, r.Round), SHA: r.Commit}
		if slices.Contains(refs, ref) || !d.has(ctx, r.Commit) {
			continue
		}
		if slices.ContainsFunc(refs, func(old gitx.Ref) bool { return old.Name == ref.Name }) {
			wrong = append(wrong, ref)
		} else if err := gitx.CreateRef(ctx, d.main, ref.Name, ref.SHA); err != nil {
			notes = append(notes, fmt.Sprintf("git may drop the commit of round %d: %v", r.Round, err))
		}
	}
	if len(notes) > 0 {
		return notes
	}
	if err := gitx.SetRefs(ctx, d.main, wrong); err != nil {
		notes = append(notes, fmt.Sprintf("git may drop the commits of the rounds: %v", err))
	}
	return notes
}

// has reports whether the repo has the commit, and tries to fetch it if not.
func (d *data) has(ctx context.Context, commit string) bool {
	if commit == "" {
		return false
	}
	if has, err := gitx.CommitExists(ctx, d.main, commit); err != nil || has {
		return has
	}
	if err := gitx.FetchCommit(ctx, d.main, "origin", commit); err != nil {
		return false
	}
	has, err := gitx.CommitExists(ctx, d.main, commit)
	return has && err == nil
}

// measure finds out what the files say about a worktree at the commit head, and changes nothing.
func (d *data) measure(ctx context.Context, pr github.PRDetails, def, head string) (*diffs, error) {
	if !d.has(ctx, head) { // as after the worktree was removed by hand
		return nil, fmt.Errorf("%s doesn't have commit %s any more", d.main, short(head))
	}
	var before prData
	if d.before.DiffHead == head {
		before = d.before
		if before.Base != pr.Base {
			before.BaseSHA = "" // it's where head branches off another branch
		}
	}
	m := &diffs{head: head}
	var err error
	switch {
	case d.noBase == nil:
		if m.base, err = d.branchedOff(ctx, head, pr.Base, before.BaseSHA); err == nil && m.base == "" {
			err = fmt.Errorf("commit %s has no history in common with origin/%s", short(head), pr.Base)
		}
	case before.BaseSHA != "":
		m.base = before.BaseSHA
	default:
		err = fmt.Errorf("not fetched: %w", d.noBase)
	}
	if err != nil {
		return nil, err
	}
	if m.rules, err = d.branchedOff(ctx, head, def, before.RulesSHA); err != nil {
		return nil, err
	}
	if m.rules == "" {
		// As for a branch of web pages. Without a commit, git show would read the author's version.
		if m.rules, err = gitx.RevParse(ctx, d.main, "refs/remotes/origin/"+def); err != nil {
			return nil, err
		}
		m.notes = append(m.notes, fmt.Sprintf("the pull request has no history in common with origin/%s, so rules_sha is the newest commit there", def))
	}
	if m.full, err = gitx.Patch(ctx, d.main, m.base, head); err != nil {
		return nil, err
	}
	if m.base == head {
		m.notes = append(m.notes, fmt.Sprintf("origin/%s has all commits of the pull request, so mh can't tell where they began: %s is empty", pr.Base, fullFile))
	}
	why := ""
	if m.since, why, err = d.since(ctx, pr, m.base, head); err != nil {
		return nil, err
	}
	if why != "" {
		m.notes = append(m.notes, "no "+sinceFile+": "+why)
	}
	return m, nil
}

// write writes all files.
func (d *data) write(pr github.PRDetails, asOf time.Time, talk github.Discussion, m *diffs) error {
	file := prData{
		Number: pr.Number, URL: pr.URL, Title: pr.Title, Description: pr.Description, Author: pr.Author,
		State: pr.State, Draft: pr.Draft, Head: pr.Head, Base: pr.Base, Public: pr.Public, Asked: asOf,
		DiffHead: m.head, BaseSHA: m.base, RulesSHA: m.rules,
	}
	if err := os.MkdirAll(d.dir, 0o755); err != nil {
		return err
	}
	if err := d.put(fullFile, []byte(m.full)); err != nil {
		return err
	}
	var err error
	if m.since != nil {
		err = d.put(sinceFile, []byte(*m.since))
	} else if err = os.Remove(filepath.Join(d.dir, sinceFile)); errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return err
	}
	rounds := roundsData{Rounds: d.rounds}
	if rounds.Rounds == nil {
		rounds.Rounds = []Round{}
	}
	for _, f := range []struct {
		name  string
		value any
	}{{threadsFile, talk}, {roundsFile, rounds}, {prFile, file}} {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(f.value); err != nil {
			return err
		}
		if err := d.put(f.name, b.Bytes()); err != nil {
			return err
		}
	}
	return nil
}

func (d *data) put(name string, content []byte) error {
	return fsx.WriteFileAtomic(filepath.Join(d.dir, name), content, 0o644)
}

// branchedOff returns where head branches off origin/<branch>: their merge base, or "" if
// they have nothing in common. Once the
// branch has head itself, that's what an earlier refresh found for the same head, if before
// has it, or else the merge base with the branch as it was before the merge. It's head if the
// branch was moved forward to it, so that nothing tells where the change began.
func (d *data) branchedOff(ctx context.Context, head, branch, before string) (string, error) {
	ref := "refs/remotes/origin/" + branch
	base, err := gitx.MergeBase(ctx, d.main, head, ref)
	if err != nil || base != head {
		return base, err
	}
	if before != "" {
		return before, nil
	}
	if at, err := gitx.BeforeMerge(ctx, d.main, head, ref); err != nil || at == "" {
		return head, err
	} else if base, err = gitx.MergeBase(ctx, d.main, head, at); err != nil || base != "" {
		return base, err
	}
	return head, nil
}

// since returns the patch of what the author changed between the last round and head, which
// branches off at base. It's nil without a round, or if mh can't tell, for the reason why.
func (d *data) since(ctx context.Context, pr github.PRDetails, base, head string) (patch *string, why string, err error) {
	if len(d.rounds) == 0 {
		return nil, "", nil
	}
	// By time, since one whose posting timed out can be added after a later one.
	last := d.rounds[0]
	for _, r := range d.rounds[1:] {
		if !r.At.Before(last.At) {
			last = r
		}
	}
	if !d.has(ctx, last.Commit) {
		return nil, fmt.Sprintf("the commit of round %d is gone, as after a force-push", last.Round), nil
	}
	if in, err := gitx.IsAncestor(ctx, d.main, last.Commit, head); err != nil {
		return nil, "", err
	} else if !in {
		why, err := d.otherLine(ctx, pr, last, head)
		return nil, why, err
	}
	from := last.Commit
	if in, err := gitx.IsAncestor(ctx, d.main, base, last.Commit); err != nil {
		return nil, "", err
	} else if !in { // the base was merged in since, and isn't the author's change
		if base == head {
			return nil, fmt.Sprintf("mh can't tell what's new since round %d from what came with origin/%s", last.Round, pr.Base), nil
		}
		tree, conflicted, err := gitx.MergeTree(ctx, d.main, last.Commit, base)
		if err != nil {
			return nil, "", err
		}
		if conflicted {
			return nil, fmt.Sprintf("origin/%s was merged into the pull request since round %d, with a conflict, so mh can't tell the author's changes from the rest", pr.Base, last.Round), nil
		}
		from = tree
	}
	text, err := gitx.Patch(ctx, d.main, from, head)
	return &text, "", err
}

// otherLine says why the last round's commit isn't in the history of head: a worktree that
// didn't move can be older than the round, and else the author has replaced the commit.
func (d *data) otherLine(ctx context.Context, pr github.PRDetails, last Round, head string) (string, error) {
	if head != pr.Head {
		current, err := gitx.IsAncestor(ctx, d.main, last.Commit, pr.Head)
		if err == nil && !current {
			current, err = gitx.IsAncestor(ctx, d.main, head, last.Commit)
		}
		if err != nil {
			return "", err
		}
		if current {
			return fmt.Sprintf("the worktree is at an older commit than that of round %d", last.Round), nil
		}
	}
	return fmt.Sprintf("the commit of round %d was replaced by a force-push", last.Round), nil
}
