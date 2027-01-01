package status

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/landing"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// Lookup says when to ask GitHub about pull requests.
type Lookup int

const (
	LookupStale  Lookup = iota // if what's known is older than github.max_age
	LookupAlways               // whatever is known
	LookupNever                // only show what's known
)

// prBranch is a branch of a task that can have PRs.
type prBranch struct {
	repo string // mh's name for it
	github.Ref
}

func (b prBranch) has(pr github.PR) bool { return pr.Repo == b.repo && pr.Branch == b.Branch }

// prFacts is what's known about the PRs of one task.
type prFacts struct {
	s        *Status
	branches []prBranch   // sorted, without duplicates
	refs     []github.Ref // theirs
	cache    github.Cache
	frozen   bool // only looked up with LookupAlways
	locked   bool // the caller holds the task's lock
}

func (f *prFacts) path() string { return filepath.Join(f.s.Dir, task.MetaDir, "cache", "prs.json") }

// origins finds the GitHub repos behind mh's, each once.
type origins map[string]origin

type origin struct {
	slug github.Slug
	err  error
}

func (o origins) of(ctx context.Context, c *config.Config, name string) (github.Slug, error) {
	found, ok := o[name]
	if !ok {
		found.slug, found.err = github.Origin(ctx, c.Repos[name].Path)
		o[name] = found
	}
	return found.slug, found.err
}

// newPRFacts finds the branches of s to look up. An unmanaged task has none, since it
// has no .mh/ for the answer, and creating one would make it managed. Nor has one whose
// type doesn't find them by branch.
func newPRFacts(ctx context.Context, c *config.Config, s *Status, repos origins) *prFacts {
	f := &prFacts{s: s}
	if t := s.TaskType(); !s.Managed || t != nil && t.PRs != tasktype.PRsByBranch {
		return f
	}
	var failed []string
	add := func(name string, branches ...string) {
		r := c.Repos[name]
		if r == nil || r.Kind != repo.KindGitHub || r.Delivery != repo.DeliveryPR || slices.Contains(failed, name) {
			return
		}
		slug, err := repos.of(ctx, c, name)
		if err != nil {
			s.warn("pull requests of repo %s: %v", name, err)
			failed = append(failed, name)
			return
		}
		for _, branch := range branches {
			if branch != "" {
				f.branches = append(f.branches, prBranch{name, github.Ref{Slug: slug, Branch: branch}})
			}
		}
	}
	for _, w := range s.Worktrees {
		add(w.Repo, w.Branch, w.CurrentBranch)
	}
	for _, b := range s.Branches {
		add(s.RepoOf(b), b.Branch)
	}
	slices.SortFunc(f.branches, func(a, b prBranch) int {
		return cmp.Or(cmp.Compare(a.repo, b.repo), cmp.Compare(a.Branch, b.Branch))
	})
	f.branches = slices.Compact(f.branches)
	for _, b := range f.branches {
		f.refs = append(f.refs, b.Ref)
	}
	return f
}

// lookUpPRs fills in the PRs of all the tasks, with one lookup for those that need one.
// It returns a warning if that failed, now or less than maxAge ago.
func lookUpPRs(ctx context.Context, tasks []*prFacts, how Lookup, maxAge time.Duration, now time.Time) (warning string) {
	// Another command can have asked after now, so the age can be negative.
	recent := func(t time.Time) bool { return now.Sub(t).Abs() < maxAge }
	var ask, failed []*prFacts
	for _, f := range tasks {
		if len(f.refs) == 0 {
			continue
		}
		f.cache = github.LoadCache(f.path())
		switch {
		case how == LookupNever, how == LookupStale && f.frozen:
		case how == LookupAlways:
			ask = append(ask, f)
		case recent(f.cache.AsOf) && slices.Equal(f.cache.Asked, f.refs):
		case f.cache.Failed != nil && recent(f.cache.Failed.At):
			failed = append(failed, f)
		default:
			ask = append(ask, f)
		}
	}
	reason := ""
	if len(ask) > 0 {
		ask, failed = append(ask, failed...), nil // the others may as well try again
		if reason = askGitHub(ctx, ask); reason != "" {
			failed = ask
		}
	} else if len(failed) > 0 {
		reason = failed[0].cache.Failed.Reason
	}
	for _, f := range tasks {
		f.show(maxAge, now)
	}
	if len(failed) == 0 {
		return ""
	}
	return "pull requests: " + reason + "; " + knownSince(failed, now)
}

// LookUpPRs asks GitHub, in one request, for the pull requests of in's branches in the
// named repos, and returns the one that stands for each branch. It's for mh task preview:
// it saves and logs nothing, and asks however recent the last answer is. If GitHub can't be
// asked, they're the ones that were last known, with a warning.
func LookUpPRs(ctx context.Context, c *config.Config, in *task.Info, repos []string) (prs []github.PR, warnings []string) {
	only := *in
	only.Worktrees, only.Branches = nil, nil
	for _, w := range in.Worktrees {
		if slices.Contains(repos, w.Repo) {
			only.Worktrees = append(only.Worktrees, w)
		}
	}
	for _, b := range in.Branches {
		if slices.Contains(repos, in.RepoOf(b)) {
			only.Branches = append(only.Branches, b)
		}
	}
	s := &Status{Info: &only}
	f := newPRFacts(ctx, c, s, origins{})
	if len(f.refs) == 0 {
		return nil, s.Warnings
	}
	f.cache = github.LoadCache(f.path())
	answer, err := github.Lookup(ctx, github.Run, f.refs)
	now := time.Now()
	if err != nil {
		s.warn("pull requests: %s; %s", github.Reason(err), knownSince([]*prFacts{f}, now))
	} else {
		f.cache = f.updated(f.cache, outcome{ended: now.UTC(), answer: answer})
	}
	f.show(c.GitHub.Limit(), now)
	return s.PRs, s.Warnings
}

// outcome is how one lookup went.
type outcome struct {
	asked, ended time.Time
	answer       github.Answer
	failure      *github.Failure // instead of an answer
}

// askGitHub looks up the branches of all the tasks and records the answer in each. It
// returns why it failed, or "".
func askGitHub(ctx context.Context, tasks []*prFacts) (reason string) {
	var refs []github.Ref
	for _, f := range tasks {
		refs = append(refs, f.refs...)
	}
	o := outcome{asked: time.Now().UTC()}
	var err error
	o.answer, err = github.Lookup(ctx, github.Run, refs)
	if ctx.Err() != nil {
		return ctx.Err().Error() // the user interrupted it, which says nothing about gh
	}
	o.ended = time.Now().UTC()
	if err != nil {
		reason = github.Reason(err)
		o.failure = &github.Failure{At: o.ended, Reason: reason}
	}
	for _, f := range tasks {
		f.record(o)
	}
	return reason
}

// record saves an answer, or that there was none, and logs what changed. If another
// command holds the task's lock, it does neither, and the next call asks again.
func (f *prFacts) record(o outcome) {
	f.cache = f.updated(f.cache, o)
	err := f.withLock(func() error {
		known := github.LoadCache(f.path())
		// If another command got an answer after this one had asked, there's no telling
		// which of the two is newer, and an older one would look like a change back.
		if known.AsOf.After(o.asked) && !known.AsOf.After(time.Now()) {
			return nil
		}
		f.cache = f.updated(known, o)
		if err := f.logChanges(known.PRs); err != nil {
			return err
		}
		return github.SaveCache(f.path(), f.cache)
	})
	if err != nil {
		f.s.warn("recording the pull requests: %v", err)
	}
}

// updated is the cache after a lookup. It keeps every PR of a branch, not only the one
// that's shown.
func (f *prFacts) updated(known github.Cache, o outcome) github.Cache {
	if o.failure != nil {
		known.Failed = o.failure
		return known
	}
	c := github.Cache{AsOf: o.ended, Asked: f.refs}
	for _, b := range f.branches {
		if slices.Contains(o.answer.Unseen, b.Slug) {
			if !slices.Contains(c.Unseen, b.Slug) {
				c.Unseen = append(c.Unseen, b.Slug)
			}
			// Still what was last known, and not news if gh sees the repo again.
			for _, pr := range known.PRs {
				if b.has(pr) {
					c.PRs = append(c.PRs, pr)
				}
			}
			continue
		}
		for _, pr := range o.answer.PRs[b.Ref] {
			pr.Repo = b.repo
			c.PRs = append(c.PRs, pr)
		}
	}
	return c
}

// logChanges logs a pr.changed for each PR in the cache that differs from known, or has new
// reviews that known doesn't have.
func (f *prFacts) logChanges(known []github.PR) error {
	var evs []events.Event
	for _, pr := range f.cache.PRs {
		i := slices.IndexFunc(known, func(k github.PR) bool { return k.Repo == pr.Repo && k.Number == pr.Number })
		var before *github.PR
		if i >= 0 {
			before = &known[i]
		}
		changes, reviews := prChanges(before, pr), newReviews(before, pr)
		if len(changes)+len(reviews) == 0 {
			continue
		}
		changed, err := changeEvents(f.s.Name, events.PRChangedData{
			Repo: pr.Repo, Branch: pr.Branch, Number: pr.Number, URL: pr.URL, Changes: changes, Reviews: reviews})
		if err != nil {
			return err
		}
		evs = append(evs, changed...)
	}
	if len(evs) == 0 {
		return nil
	}
	return events.Append(f.s.Dir, evs...)
}

// changeEvents returns a pr.changed with d, followed by more of them for the reviews that
// it has no room for. The log drops all the data of an event that's too long.
func changeEvents(taskName string, d events.PRChangedData) ([]events.Event, error) {
	reviews := d.Reviews
	d.Reviews = nil
	last, err := events.New(taskName, events.PRChanged, d)
	if err != nil {
		return nil, err
	}
	var evs []events.Event
	for _, r := range reviews {
		d.Reviews = append(d.Reviews, r)
		longer, err := events.New(taskName, events.PRChanged, d)
		if err != nil {
			return nil, err
		}
		if !events.Fits(longer) && len(d.Changes)+len(d.Reviews) > 1 {
			evs = append(evs, last)
			d.Changes, d.Reviews = nil, []events.PRReview{r}
			if longer, err = events.New(taskName, events.PRChanged, d); err != nil {
				return nil, err
			}
		}
		last = longer
	}
	return append(evs, last), nil
}

// prChanges compares two states of a PR. With no state before, every field has changed.
func prChanges(before *github.PR, after github.PR) []events.PRChange {
	values := func(pr github.PR) []string {
		return []string{pr.State, strconv.FormatBool(pr.Draft), pr.Review, pr.Checks, pr.Base, pr.Head}
	}
	from, to := make([]string, 6), values(after)
	if before != nil {
		from = values(*before)
	}
	var changes []events.PRChange
	for i, field := range []string{"state", "draft", "review", "checks", "base", "head"} {
		if before == nil || from[i] != to[i] {
			changes = append(changes, events.PRChange{Field: field, From: from[i], To: to[i]})
		}
	}
	return changes
}

// newReviews returns the reviews and comments that wait for the user and that mh hadn't
// seen in the state before.
func newReviews(before *github.PR, after github.PR) (reviews []events.PRReview) {
	for _, r := range after.NewReviews {
		if before == nil || !slices.ContainsFunc(before.Remarks, func(k github.Remark) bool { return k.URL == r.URL }) {
			reviews = append(reviews, events.PRReview(r))
		}
	}
	return reviews
}

type prID struct {
	repo   string
	number int
}

// lastPRChanges returns when the last pr.changed of each PR was logged. Without PRs, it
// reads no events.
func lastPRChanges(prs []github.PR, evs []events.Event) map[prID]time.Time {
	if len(prs) == 0 {
		return nil
	}
	last := map[prID]time.Time{}
	for _, ev := range evs {
		var d events.PRChangedData
		if ev.Type == events.PRChanged && json.Unmarshal(ev.Data, &d) == nil {
			last[prID{d.Repo, d.Number}] = ev.TS.Time
		}
	}
	return last
}

// show puts what's known into the Status.
func (f *prFacts) show(maxAge time.Duration, now time.Time) {
	warned := map[github.Slug]bool{}
	for _, b := range f.branches {
		unseen := slices.Contains(f.cache.Unseen, b.Slug)
		if unseen && !warned[b.Slug] {
			warned[b.Slug] = true
			f.s.warn("repo %s: gh can't see %s", b.repo, b.Slug)
		}
		var prs []github.PR
		for _, pr := range f.cache.PRs {
			if b.has(pr) {
				prs = append(prs, pr)
			}
		}
		pr, ok := github.Shown(prs)
		if !ok {
			continue
		}
		f.s.PRs = append(f.s.PRs, pr)
		// The time that decides whether to ask again, or a PR could be old in an answer that isn't.
		asOf := f.cache.AsOf
		if unseen {
			asOf = pr.AsOf // from an earlier answer
		}
		if now.Sub(asOf) > maxAge && (f.s.PRsAsOf.IsZero() || asOf.Before(f.s.PRsAsOf)) {
			f.s.PRsAsOf = asOf
		}
	}
	position := func(pr github.PR) int {
		if pr.Stack == nil {
			return 0
		}
		return pr.Stack.Position
	}
	slices.SortFunc(f.s.PRs, func(a, b github.PR) int {
		return cmp.Or(cmp.Compare(a.Repo, b.Repo), cmp.Compare(position(a), position(b)), cmp.Compare(a.Number, b.Number))
	})
}

// merged is a task.KnownPRs from what's known. It takes GitHub's word only for the PR that's
// shown for the branch. Others, also those of the task's other branches, are on offer if the
// repo has their head: landing.Safe can't tell whose a PR is, and without its head, any
// commit may be in it.
func (f *prFacts) merged(repoName, main, branch string) landing.PRs {
	var own, others []github.PR
	for _, pr := range f.cache.PRs {
		switch {
		case !slices.ContainsFunc(f.branches, func(b prBranch) bool { return b.repo == repoName && b.has(pr) }):
		case pr.Branch == branch:
			own = append(own, pr)
		default:
			others = append(others, pr)
		}
	}
	shown, _ := github.Shown(own)
	return func(ctx context.Context) ([]landing.MergedPR, error) {
		var prs []landing.MergedPR
		for _, pr := range github.MergedPRs(slices.Concat(own, others)) {
			has := pr.Number == shown.Number
			if !has {
				var err error
				if has, err = gitx.CommitExists(ctx, main, pr.Head); err != nil {
					return nil, err
				}
			}
			if has {
				prs = append(prs, pr)
			}
		}
		return landing.Reported(prs)(ctx)
	}
}

// knownSince says how old the facts are that are shown for lack of newer ones.
func knownSince(tasks []*prFacts, now time.Time) string {
	var asOf []time.Time
	for _, f := range tasks {
		if !f.cache.AsOf.IsZero() {
			asOf = append(asOf, f.cache.AsOf)
		}
	}
	if len(asOf) == 0 {
		return "nothing is known yet"
	}
	newest, oldest := Age(slices.MaxFunc(asOf, time.Time.Compare), now), Age(slices.MinFunc(asOf, time.Time.Compare), now)
	if newest != oldest {
		oldest = newest + " to " + oldest
	}
	return "showing what was known " + oldest + " ago"
}

// Age is how long ago t was, in its largest whole unit.
func Age(t, now time.Time) string {
	switch d := now.Sub(t); {
	case d < time.Minute:
		return "<1m"
	case d < time.Hour:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", d/time.Hour)
	default:
		return fmt.Sprintf("%dd", d/(24*time.Hour))
	}
}
