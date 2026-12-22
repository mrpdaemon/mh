package frontmatter

import (
	"slices"

	"github.com/mrpdaemon/mh/internal/events"
)

// Diff returns the events that lead from prev to cur, either of which may be
// nil for empty front matter. The caller sets their Task and Session.
func Diff(prev, cur *FrontMatter) ([]events.Event, error) {
	if prev == nil {
		prev = &FrontMatter{}
	}
	if cur == nil {
		cur = &FrontMatter{}
	}
	var evs []events.Event
	var firstErr error
	add := func(typ string, data any) {
		ev, err := events.New("", typ, data)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		evs = append(evs, ev)
	}

	if cur.Phase != prev.Phase {
		add(events.PhaseChanged, events.PhaseChangedData{From: prev.Phase, To: cur.Phase})
	}
	if cur.Approved != "" && cur.Approved != prev.Approved {
		add(events.ApprovalRecorded, events.ApprovalRecordedData{Date: cur.Approved})
	}
	for _, s := range cur.Steps {
		if from := prev.step(s.ID).Status; s.Status != from {
			add(events.StepChanged, events.StepChangedData{ID: s.ID, Worktree: s.Worktree, From: from, To: s.Status})
		}
	}
	for _, s := range prev.Steps {
		if cur.step(s.ID).ID == 0 {
			add(events.StepChanged, events.StepChangedData{ID: s.ID, Worktree: s.Worktree, From: s.Status})
		}
	}
	switch {
	case cur.Waiting == nil && prev.Waiting != nil:
		add(events.WaitingCleared, nil)
	case cur.Waiting != nil && (prev.Waiting == nil || *cur.Waiting != *prev.Waiting):
		add(events.WaitingSet, events.WaitingSetData{Kind: cur.Waiting.Kind, Summary: cur.Waiting.Summary})
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return evs, nil
}

// step returns the step with the given ID, or a zero Step.
func (fm *FrontMatter) step(id int) Step {
	if i := slices.IndexFunc(fm.Steps, func(s Step) bool { return s.ID == id }); i >= 0 {
		return fm.Steps[i]
	}
	return Step{}
}
