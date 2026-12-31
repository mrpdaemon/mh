package session

import (
	"fmt"
	"strings"

	"github.com/mrpdaemon/mh/internal/tasktype"
)

// RolesNotice tells the coordinator that `mh task roles` changed other roles
// than its own.
const RolesNotice = "The task's roles have changed. Run `mh role coordinator` to load your instructions again before you go on."

// WindDownNotice tells the coordinator that `mh down` marked its task. It names only the
// front matter keys that a task of type t has, and none if t is nil, for an unknown type.
func WindDownNotice(t *tasktype.Type) string {
	if t == nil {
		t = &tasktype.Type{}
	}
	var noStep, stepStatus, inNext, notWaiting string
	if t.HasKey(tasktype.KeySteps) {
		noStep, stepStatus = ", no next step", " each step's status,"
	}
	if t.HasKey(tasktype.KeyNext) {
		inNext = " in `next`"
	}
	if t.HasKey(tasktype.KeyWaiting) {
		notWaiting = " Don't set `waiting` for this."
	}
	return "mh is winding this task down (`mh down`): the user is stopping work. " +
		"Start nothing new: no agent, no review, no worktree" + noStep + ". mh refuses new runs. " +
		"Bring `progress.md` up to date: what's still running under \"In flight\"," + stepStatus +
		" and" + inNext + " the first action after the restart." + notWaiting + " Then end your turn. " +
		"Agents that still run get time to finish: when one reports, record its result the same way and end your turn again. " +
		"mh stops this session once nothing runs, or at its time limit."
}

// WindDownLiftedNotice is for a session that got WindDownNotice, once the mark is gone.
const WindDownLiftedNotice = "The wind-down was called off. Carry on from `progress.md`."

// FrozenNotice tells the coordinator at each prompt that its task is frozen. It names steps
// only if the task's type t has them; t is nil for an unknown type.
func FrozenNotice(task string, t *tasktype.Type) string {
	noStep := ""
	if t != nil && t.HasKey(tasktype.KeySteps) {
		noStep = ", no next step"
	}
	return fmt.Sprintf("This task is frozen (`mh task freeze`): the user has set it aside. "+
		"Start nothing: no agent, no review, no worktree%s. "+
		"Tell the user that `mh task unfreeze %s` in another terminal brings it back, and end your turn.", noStep, task)
}

// Notice tells the agent of an extra session not to coordinate the task with
// full name task. holder is the live coordinator, or nil if it has ended since.
func Notice(task string, holder *Record) string {
	const dont = "Don't coordinate this task or edit its files."
	if holder == nil {
		return fmt.Sprintf("This session isn't the coordinator of the mh task `%s`: another session was, and has ended since. %s "+
			"Tell the user that `mh task run %s` starts a new coordinator.", task, dont, task)
	}
	var where []string
	if holder.PID != 0 {
		where = append(where, fmt.Sprintf("process %d", holder.PID))
	}
	if holder.TmuxPane != "" {
		where = append(where, "tmux pane "+holder.TmuxPane)
	}
	at := ""
	if len(where) > 0 {
		at = " (" + strings.Join(where, ", ") + ")"
	}
	return fmt.Sprintf("Another coordinator is live for the mh task `%s`%s. %s "+
		"Tell the user that `mh task run %s` goes to it, and `mh task stop %s` ends it.", task, at, dont, task, task)
}

// RoleNotice is Notice for a session that asked for the role and lost. command
// is what its user types to ask again.
func RoleNotice(task string, holder *Record, command string) string {
	return Notice(task, holder) + " Once it has ended, `" + command + "` claims the role for this session."
}

// ReplacedNotice is for a conversation that background work woke after the
// user had moved on to another one in the same process.
func ReplacedNotice(task string) string {
	return fmt.Sprintf("This conversation was replaced by a newer one in the same window, which now coordinates the mh task `%s`. "+
		"Only background work has woken it. Start nothing, change nothing, and end your turn.", task)
}
