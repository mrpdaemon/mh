package session

import (
	"testing"

	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
)

func TestFrozenNotice(t *testing.T) {
	const (
		start = "This task is frozen (`mh task freeze`): the user has set it aside. Start nothing: no agent, no review, no worktree"
		end   = ". Tell the user that `mh task unfreeze t1` in another terminal brings it back, and end your turn."
	)
	for name, tc := range map[string]struct {
		typ  *tasktype.Type
		want string
	}{
		"development":     {tasktype.Development, start + ", no next step" + end},
		"no steps":        {tasktypetest.New(), start + end},
		"an unknown type": {nil, start + end},
	} {
		if got := FrozenNotice("t1", tc.typ); got != tc.want {
			t.Errorf("%s:\n%s\nwant:\n%s", name, got, tc.want)
		}
	}
}

func TestWindDownNotice(t *testing.T) {
	const (
		start = "mh is winding this task down (`mh down`): the user is stopping work. Start nothing new: no agent, no review, no worktree"
		end   = " Then end your turn. Agents that still run get time to finish: when one reports, record its result the same way and end your turn again. " +
			"mh stops this session once nothing runs, or at its time limit."
	)
	withNext := tasktypetest.New()
	withNext.Keys = []string{tasktype.KeyNext}
	for name, tc := range map[string]struct {
		typ  *tasktype.Type
		want string
	}{
		"development": {tasktype.Development, start + ", no next step. mh refuses new runs. " +
			"Bring `progress.md` up to date: what's still running under \"In flight\", each step's status, " +
			"and in `next` the first action after the restart. Don't set `waiting` for this." + end},
		"no steps, no next": {tasktypetest.New(), start + ". mh refuses new runs. " +
			"Bring `progress.md` up to date: what's still running under \"In flight\", " +
			"and the first action after the restart. Don't set `waiting` for this." + end},
		"only next": {withNext, start + ". mh refuses new runs. " +
			"Bring `progress.md` up to date: what's still running under \"In flight\", " +
			"and in `next` the first action after the restart." + end},
		"an unknown type": {nil, start + ". mh refuses new runs. " +
			"Bring `progress.md` up to date: what's still running under \"In flight\", " +
			"and the first action after the restart." + end},
	} {
		if got := WindDownNotice(tc.typ); got != tc.want {
			t.Errorf("%s:\n%s\nwant:\n%s", name, got, tc.want)
		}
	}
}
