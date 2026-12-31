package task

import (
	"fmt"
	"strings"

	"github.com/mrpdaemon/mh/internal/tasktype"
)

// CheckCommand refuses a command, given by its path such as "mh task land", that doesn't
// fit the task's type (docs/design/task-types.md §6). It leaves a task whose type this mh
// doesn't know to the command, which can't read its task.toml.
func CheckCommand(e *Entry, command string) error {
	return checkFit(e, command, func(t *tasktype.Type) bool { return t.Allows(command) })
}

// CheckRole refuses a command for a role that the task's type doesn't have. Roles that are
// in no type, such as task-summary, fit every task.
func CheckRole(e *Entry, command, role string) error {
	return checkFit(e, command, func(t *tasktype.Type) bool { return t.HasRole(role) })
}

func checkFit(e *Entry, command string, fits func(*tasktype.Type) bool) error {
	t, err := e.Type()
	if err != nil || fits(t) {
		return nil //nolint:nilerr // see CheckCommand
	}
	var names []string
	for _, t := range tasktype.All() {
		if fits(t) {
			names = append(names, t.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	return fmt.Errorf("%s is for %s tasks; %s is a %s task", command, strings.Join(names, " and "), e.FullName(), t.Name)
}

// requireWorktrees refuses repos for a task called name whose type has no worktrees.
func requireWorktrees(t *tasktype.Type, name string) error {
	if t.Worktrees == tasktype.WorktreesNone {
		return fmt.Errorf("%s is a %s task, which has no worktrees, so it takes no repos (nothing was changed)", name, t.Name)
	}
	return nil
}
