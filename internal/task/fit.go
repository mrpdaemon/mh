package task

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

const newCommand = "mh task new"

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
	list := names[0]
	if last := len(names) - 1; last > 0 {
		list = strings.Join(names[:last], ", ") + " and " + names[last]
	}
	return fmt.Errorf("%s is for %s tasks; %s is a %s task", command, list, e.FullName(), t.Name)
}

// CheckNew refuses mh task new for an existing task called name whose type it doesn't fit,
// as New does, but before the command has asked for anything.
func CheckNew(c *config.Config, name string) error {
	e, ok := entryAt(filepath.Join(c.Paths.TasksDir, name))
	if !ok {
		return nil
	}
	return CheckCommand(e, newCommand)
}

// requireWorktrees refuses repos for a task called name whose type has no worktrees on
// branches of its own.
func requireWorktrees(t *tasktype.Type, name string) error {
	has := "no worktrees"
	switch t.Worktrees {
	case tasktype.WorktreesBranch:
		return nil
	case tasktype.WorktreesPRHead:
		has = "only worktrees of pull requests"
	}
	return fmt.Errorf("%s is a %s task, which has %s, so it takes no repos (nothing was changed)", name, t.Name, has)
}
