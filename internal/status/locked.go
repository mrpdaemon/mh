package status

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/github"
	"github.com/mrpdaemon/mh/internal/task"
)

// LockedLookup is a lookup of a task's pull requests by a command that holds the task's lock.
type LockedLookup struct {
	Warnings []string

	facts *prFacts
	heads map[prID][]string // from before the lookup
}

// LookUpLocked asks GitHub for the PRs of all branches of the task in, with one lookup, and
// saves and logs the answer as Describe does. Without an answer, that's an error.
func LookUpLocked(ctx context.Context, c *config.Config, in *task.Info) (*LockedLookup, error) {
	s := &Status{Info: in}
	l := &LockedLookup{facts: newPRFacts(ctx, c, s, origins{}), heads: map[prID][]string{}}
	if f := l.facts; len(f.refs) > 0 {
		f.locked = true
		f.cache = github.LoadCache(f.path())
		l.collectHeads()
		if reason := askGitHub(ctx, []*prFacts{f}); reason != "" {
			return nil, errors.New("pull requests: " + reason)
		}
	}
	l.Warnings = s.Warnings
	return l, nil
}

func (l *LockedLookup) collectHeads() {
	add := func(repo string, number int, head string) {
		id := prID{repo, number}
		if head != "" && !slices.Contains(l.heads[id], head) {
			l.heads[id] = append(l.heads[id], head)
		}
	}
	for _, pr := range l.facts.cache.PRs {
		if !pr.Fork {
			add(pr.Repo, pr.Number, pr.Head)
		}
	}
	log, err := events.Read(l.facts.s.Dir, 0)
	if err != nil {
		l.facts.s.warn("reading the event log: %v; going on without the heads of pull requests in it", err)
		return
	}
	for _, ev := range log.Events {
		var d events.PRChangedData
		if ev.Type != events.PRChanged || json.Unmarshal(ev.Data, &d) != nil {
			continue
		}
		for _, c := range d.Changes {
			if c.Field == "head" {
				add(d.Repo, d.Number, c.From)
				add(d.Repo, d.Number, c.To)
			}
		}
	}
}

// Heads returns the heads that a PR had, as far as the cache and the pr.changed events knew
// before the lookup.
func (l *LockedLookup) Heads(repo string, number int) []string { return l.heads[prID{repo, number}] }

// PR returns the one that Describe shows for the branch, and whether there is one. It's an
// error if GitHub's answer doesn't cover the branch.
func (l *LockedLookup) PR(repo, branch string) (pr github.PR, ok bool, err error) {
	i := slices.IndexFunc(l.facts.branches, func(b prBranch) bool { return b.repo == repo && b.Branch == branch })
	if i < 0 {
		return pr, false, errors.New("mh couldn't ask GitHub about its pull requests")
	}
	b := l.facts.branches[i]
	if slices.Contains(l.facts.cache.Unseen, b.Slug) {
		return pr, false, fmt.Errorf("gh can't see %s", b.Slug)
	}
	var prs []github.PR
	for _, pr := range l.facts.cache.PRs {
		if b.has(pr) {
			prs = append(prs, pr)
		}
	}
	pr, ok = github.Shown(prs)
	return pr, ok, nil
}

// withLock runs fn while the task is locked, unless another command holds the lock.
func (f *prFacts) withLock(fn func() error) error {
	if f.locked {
		return fn()
	}
	_, err := task.TryLocked(f.s.Dir, fn)
	return err
}
