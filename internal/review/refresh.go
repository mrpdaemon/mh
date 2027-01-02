// Package review keeps the pull requests of a task that reviews them up to date: their
// worktrees, and what GitHub says about them (docs/design/task-types.md §9.4).
package review

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/task"
)

// Values of PR.Result.
const (
	Moved     = "moved"     // its worktree, from From to To
	Unchanged = "unchanged" // there are no new commits
	NotMoved  = "not-moved" // there are, but the worktree stays at From, see Reasons
	Failed    = "failed"    // see Reasons; what Refresh didn't get to is as it was
)

// Report is the outcome of Refresh.
type Report struct {
	Task     string   `json:"task"`
	PRs      []*PR    `json:"prs"`
	Warnings []string `json:"warnings"`
}

// PR is what Refresh did for one pull request.
type PR struct {
	Repo       string     `json:"repo"` // mh's name for it
	Number     int        `json:"number"`
	URL        string     `json:"url"`
	Worktree   string     `json:"worktree"` // its folder in the task
	Result     string     `json:"result"`
	From       string     `json:"from"`        // the commit that was recorded for the worktree
	To         string     `json:"to"`          // the head on GitHub, or "" if that isn't known
	Reasons    []string   `json:"reasons"`     // what keeps the worktree from moving, or the error
	State      string     `json:"state"`       // github.Open, Merged or Closed, or "" if that isn't known
	Requested  bool       `json:"requested"`   // whether the user's review is
	Seen       *time.Time `json:"seen"`        // the newest comment, answer or review text; nil without one
	NewAnswers int        `json:"new_answers"` // those by others since the previous Seen
	Notes      []string   `json:"notes"`       // why there's no since.diff, for example
}

// Failures counts the pull requests that failed.
func (r *Report) Failures() (n int) {
	for _, pr := range r.PRs {
		if pr.Result == Failed {
			n++
		}
	}
	return n
}

// Refresh looks up each pull request of the task, moves its worktree to the newest commit if
// nobody has done anything there, and writes its data. One that fails leaves the others done.
// An error with a report came after some of them were dealt with.
func Refresh(ctx context.Context, c *config.Config, e *task.Entry) (*Report, error) {
	if e.Err != nil {
		return nil, e.Err
	}
	if e.File == nil {
		return nil, fmt.Errorf("%s isn't managed by mh (no %s/%s)", e.Dir, task.MetaDir, task.FileName)
	}
	rep := &Report{Task: e.FullName(), PRs: []*PR{}, Warnings: []string{}}
	started, err := locked(ctx, c, e, func(ctx context.Context, r *refresher) error { return r.all(ctx, rep) })
	if !started {
		rep = nil
	}
	return rep, err
}

// locked runs fn with the task's lock held and hooks off, and says whether it got that far.
func locked(ctx context.Context, c *config.Config, e *task.Entry, fn func(context.Context, *refresher) error) (started bool, err error) {
	err = fsx.WithLock(filepath.Join(e.Dir, task.MetaDir, task.LockName), func() error {
		f, err := task.Load(e.Dir)
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s was archived or deleted meanwhile", e.FullName())
		} else if err != nil {
			return err
		}
		started = true
		return fn(gitx.WithoutHooks(ctx), &refresher{c: c, name: e.FullName(), dir: e.Dir, file: f,
			fetched: map[[2]string]error{}, origins: map[string]origin{}, defaults: map[string]string{}})
	})
	return started, err
}

// refresher works on a task whose lock is held. Its git commands run in the main checkouts:
// in a worktree, the author's .gitattributes could hide changes from a patch, and git would
// take a relative merge driver or core.sshCommand from the author's tree.
type refresher struct {
	c        *config.Config
	name     string // the task's full name
	dir      string
	file     *task.File
	fetched  map[[2]string]error // by main checkout and branch
	origins  map[string]origin   // by main checkout
	defaults map[string]string   // the default branches that git detected, by main checkout
}

// origin is what github.Origin returned.
type origin struct {
	slug github.Slug
	err  error
}

// item is a pull request on its way through a refresh.
type item struct {
	*PR
	worktree task.Worktree // as it was recorded before
	repo     *config.Repo
	ref      github.PRRef
}

func (r *refresher) all(ctx context.Context, rep *Report) error {
	var items []*item
	var refs []github.PRRef
	for _, w := range r.file.Worktrees {
		if w.PR == 0 {
			continue
		}
		it := &item{worktree: w, repo: r.c.Repos[w.Repo],
			PR: &PR{Repo: w.Repo, Number: w.PR, Worktree: w.Dir, From: w.Head, Reasons: []string{}, Notes: []string{}}}
		rep.PRs = append(rep.PRs, it.PR)
		if it.repo == nil {
			it.fail(fmt.Errorf("not looked up: repo %s isn't registered", w.Repo))
			continue
		}
		slug, err := r.origin(ctx, it.repo.Path)
		if err != nil {
			it.fail(fmt.Errorf("not looked up: %w", err))
			continue
		}
		it.ref = github.PRRef{Slug: slug, Number: w.PR}
		items, refs = append(items, it), append(refs, it.ref)
	}
	if len(rep.PRs) > 0 && r.marker() == "" {
		rep.Warnings = append(rep.Warnings, noMarker)
	}
	if len(items) == 0 {
		return ctx.Err()
	}
	found := lookUp(ctx, refs)
	for _, it := range items {
		a := found[it.ref]
		err := a.err
		if err != nil {
			err = fmt.Errorf("not looked up: %s", github.Reason(err))
		} else {
			err = r.refresh(ctx, it, a.PRDetails, a.asOf)
		}
		if err != nil {
			it.fail(err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}

func (it *item) fail(err error) { it.Result, it.Reasons = Failed, []string{err.Error()} }

const noMarker = "identity.review_marker isn't set, so mh can't tell which reviews on GitHub are rounds of yours, and adds none to " + roundsFile

// marker is what the user's reviews start with that are rounds, or "".
func (r *refresher) marker() string { return strings.TrimSpace(r.c.Identity.ReviewMarker) }

// details is what a lookup found about one pull request.
type details struct {
	github.PRDetails
	asOf time.Time
	err  error
}

// lookUp asks GitHub about all pull requests at once, or, if one of them may have spoiled
// that, about each.
func lookUp(ctx context.Context, refs []github.PRRef) map[github.PRRef]details {
	found := map[github.PRRef]details{}
	ask := func(refs ...github.PRRef) error {
		a, err := github.Details(ctx, github.Run, refs)
		if err != nil {
			return err
		}
		for _, ref := range refs {
			d, ok := a.PRs[ref]
			switch {
			case ok:
				found[ref] = details{PRDetails: d, asOf: a.AsOf}
			case slices.Contains(a.Unseen, ref.Slug):
				found[ref] = details{err: fmt.Errorf("gh can't see %s", ref.Slug)}
			default:
				found[ref] = details{err: fmt.Errorf("GitHub has no pull request %s", ref)}
			}
		}
		return nil
	}
	err := ask(refs...)
	if err == nil {
		return found
	}
	each := len(refs) > 1 && ctx.Err() == nil && !errors.Is(err, github.ErrNoGh) && !errors.Is(err, github.ErrTimeout)
	for _, ref := range refs {
		if each {
			err = ask(ref)
		}
		if err != nil {
			found[ref] = details{err: err}
		}
	}
	return found
}

// refresh does one pull request. Until the worktree moves, an error leaves everything as it
// was, and the counts of new answers and commits with it.
func (r *refresher) refresh(ctx context.Context, it *item, d github.PRDetails, asOf time.Time) error {
	it.URL, it.State, it.To = d.URL, d.State, d.Head
	talk, err := github.Threads(ctx, github.Run, it.ref)
	if err != nil {
		return fmt.Errorf("not looked up: %s", github.Reason(err))
	}
	data := &data{dir: filepath.Join(r.dir, dataDir, it.Worktree), main: it.repo.Path}
	if err := data.read(); err != nil {
		return err
	}
	def := r.defaultBranch(ctx, data.main, it.repo.DefaultBranch)
	if err := r.fetch(ctx, data, def, d); err != nil {
		return fmt.Errorf("not fetched: %w", err)
	}
	data.addRounds(talk, r.marker())
	// Before the move, after which nothing else may keep a commit that was replaced.
	it.Notes = append(it.Notes, data.keep(ctx, fmt.Sprintf("%s%d/", task.PRRefs(r.name), it.Number))...)

	// Whatever can fail does so before the move, apart from writing the files.
	diffs, failed := data.measure(ctx, d, def, d.Head)
	to := d.Head
	if failed != nil {
		to = it.From // which moves nothing, and says if something keeps it there anyway
	}
	why, err := task.MovePRWorktree(ctx, r.dir, r.file, it.Worktree, to)
	if err != nil && failed == nil {
		return fmt.Errorf("moving from %s to %s: %w", short(it.From), short(d.Head), err)
	}
	moved := len(why) == 0 && failed == nil && it.From != d.Head
	if len(why) > 0 && it.From != d.Head {
		diffs, failed = data.measure(ctx, d, def, it.From)
	}
	if failed != nil {
		return failed
	}
	err = data.write(d, asOf, talk, diffs)
	if err == nil {
		seen, answers := count(talk, it.worktree.Seen)
		if err = task.SetPRFacts(r.dir, r.file, it.Worktree, seen, d.Requested); err == nil {
			it.Requested, it.NewAnswers = d.Requested, answers
			if !seen.IsZero() {
				it.Seen = &seen
			}
		}
	}
	it.Notes = append(it.Notes, diffs.notes...)
	switch {
	case err != nil && moved:
		return fmt.Errorf("moved from %s to %s, but its data isn't up to date: %w", short(it.From), short(d.Head), err)
	case err != nil:
		return fmt.Errorf("its data isn't up to date: %w", err)
	case moved:
		it.Result = Moved
	case it.From == d.Head:
		it.Result = Unchanged
	default:
		it.Result = NotMoved
	}
	it.Reasons = append(it.Reasons, why...)
	return nil
}

// fetch gets the head of d, and the branches that its data is measured against.
func (r *refresher) fetch(ctx context.Context, data *data, def string, d github.PRDetails) error {
	if err := fetchHead(ctx, data.main, d); err != nil {
		return err
	}
	if err := r.fetchBranch(ctx, data.main, def); err != nil {
		return err
	}
	err := r.fetchBranch(ctx, data.main, d.Base)
	if err == nil || d.State == github.Open {
		return err
	}
	// The base of one that's merged or closed can be gone. What mh knows of it will do.
	if _, has, hasErr := gitx.BranchExists(ctx, data.main, d.Base); hasErr != nil {
		return hasErr
	} else if !has {
		data.noBase = err
	}
	return nil
}

func fetchHead(ctx context.Context, main string, d github.PRDetails) error {
	err := github.FetchHead(ctx, main, d.Number, d.Head)
	if errors.Is(err, github.ErrOtherHead) {
		return fmt.Errorf("%w, as it can for some seconds after a push; try again", err)
	}
	return err
}

// fetchBranch updates origin/<branch>, once for all pull requests.
func (r *refresher) fetchBranch(ctx context.Context, main, branch string) error {
	key := [2]string{main, branch}
	err, done := r.fetched[key]
	if !done {
		err = gitx.FetchBranches(ctx, main, branch)
		r.fetched[key] = err
		delete(r.defaults, main) // some versions of git set origin/HEAD in such a fetch
	}
	return err
}

// origin is github.Origin, but asks git once for each main checkout.
func (r *refresher) origin(ctx context.Context, main string) (github.Slug, error) {
	o, ok := r.origins[main]
	if !ok {
		o.slug, o.err = github.Origin(ctx, main)
		r.origins[main] = o
	}
	return o.slug, o.err
}

// defaultBranch is gitx.DefaultBranch, but asks git again only after fetchBranch has fetched.
func (r *refresher) defaultBranch(ctx context.Context, main, configured string) string {
	if configured != "" {
		return configured
	}
	if r.defaults[main] == "" {
		r.defaults[main] = gitx.DefaultBranch(ctx, main, "")
	}
	return r.defaults[main]
}

// count returns the time of the newest text that anyone wrote on a pull request, and how many
// others wrote since before.
func count(talk github.Discussion, before time.Time) (newest time.Time, answers int) {
	add := func(c github.Comment) {
		if c.At.After(newest) {
			newest = c.At
		}
		if !c.Own && c.At.After(before) {
			answers++
		}
	}
	for _, t := range talk.Threads {
		for _, c := range t.Comments {
			add(c.Comment)
		}
	}
	for _, c := range talk.Comments {
		add(c)
	}
	for _, review := range talk.Reviews {
		if review.Body != "" { // that of a reply in a thread has none
			add(review.Comment)
		}
	}
	return newest, answers
}

func short(sha string) string { return sha[:min(len(sha), 12)] }
