package task

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/landing"
)

// survivor is the task that an archived one continues in (design M2 §9.3).
type survivor struct {
	c        *config.Config
	name     string
	entry    *Entry
	landings []landing.Record
}

// loadSurvivor reads the task folder of by again, since the task may have
// changed or disappeared, and checks that it can absorb e. The survivor isn't
// locked, as two locks could deadlock.
func loadSurvivor(c *config.Config, e, by *Entry, res *TeardownResult) (*survivor, error) {
	if by.Dir == e.Dir {
		return nil, errors.New("a task can't be absorbed by itself")
	}
	cur, ok := entryAt(by.Dir)
	if !ok {
		return nil, fmt.Errorf("there's no task in %s", by.Dir)
	}
	if err := requireManaged(cur); err != nil {
		return nil, err
	}
	s := &survivor{c: c, name: cur.FullName(), entry: cur}
	var err error
	if s.landings, err = landing.Load(cur.Dir); err != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("task %s: %v; checking without its recorded landings", s.name, err))
	}
	return s, nil
}

// has reports whether the survivor has rev: in one of its branches of the repo
// at main, or in the history of one of its landings. The branches in leaving
// don't count: they're about to be deleted, and each is its own ancestor.
func (s *survivor) has(ctx context.Context, main, repo, rev, target string, leaving []string) (bool, error) {
	branches, err := s.branches(ctx, main, repo)
	if err != nil {
		return false, err
	}
	for _, b := range branches {
		if slices.Contains(leaving, b) {
			continue
		}
		if ok, err := gitx.IsAncestor(ctx, main, rev, "refs/heads/"+b); err != nil || ok {
			return ok, err
		}
	}
	landed := landing.ForRepo(s.landings, repo)
	if len(landed) == 0 {
		return false, nil
	}
	v, err := landing.Safe(ctx, main, rev, "", target, landed, nil)
	return err == nil && v != landing.Unique, err
}

// branches lists the survivor's branches in the repo at main that exist. A checked-out
// branch without commits doesn't yet.
func (s *survivor) branches(ctx context.Context, main, repo string) ([]string, error) {
	all, err := BranchesIn(ctx, s.c, s.entry.Dir, s.entry.File, repo, main)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, b := range all {
		if b.Exists {
			names = append(names, b.Name)
		}
	}
	return names, nil
}

// missingIssues returns the issues of the task e, now in dest, that by lacks.
func missingIssues(e *Entry, dest string, by *Entry) ([]string, error) {
	if !e.Managed() {
		return nil, nil
	}
	f, err := Load(dest)
	if err != nil {
		return nil, err
	}
	sf, err := Load(by.Dir)
	if err != nil {
		return nil, err
	}
	return addIssues(sf, f.Issues), nil
}
