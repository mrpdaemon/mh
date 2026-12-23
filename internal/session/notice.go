package session

import (
	"fmt"
	"strings"
)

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

// RoleNotice is Notice for a session that asked for the role and lost.
func RoleNotice(task string, holder *Record) string {
	return Notice(task, holder) + " Once it has ended, `/mh:new-task` claims the role for this session."
}
