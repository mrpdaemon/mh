package prompt

import (
	"context"
	"fmt"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
)

// Request says which prompt to build and how to find its task (design §11.2
// and §18). At most one of TaskDir, Task and EnvTask is used, in that order;
// with none of them, the task folder containing Cwd counts.
type Request struct {
	Role, Version string
	Step          int
	TaskDir       string // a known task folder, e.g. from mh agent run's --out
	Task          string // --task: a name or issue ID that must match one managed task
	EnvTask       string // $MH_TASK: like Task, but a mismatch only warns
	Cwd           string
}

// Build finds the task and returns the template data, with the task's roles
// applied, plus warnings for the user. Problems with TaskDir or Task, and a
// task.toml that's broken or doesn't fit the config, are errors; other problems
// with EnvTask or the working directory are warnings, and the prompt renders
// without a task.
func Build(ctx context.Context, l *config.Loaded, r Request) (*Data, []string, error) {
	c := l.Config
	in := Input{Role: r.Role, Version: r.Version, Step: r.Step}
	var res *task.Resolution
	var err error
	strict, what := true, ""
	switch {
	case r.TaskDir != "":
		res, err = task.ResolveDir(ctx, c, r.TaskDir)
		what = r.TaskDir
	case r.Task != "":
		res, err = task.Resolve(ctx, c, r.Task, "")
		what = fmt.Sprintf("--task %q", r.Task)
	case r.EnvTask != "":
		res, err = task.Resolve(ctx, c, r.EnvTask, "")
		strict, what = false, fmt.Sprintf("MH_TASK %q", r.EnvTask)
	default:
		res, err = task.Resolve(ctx, c, "", r.Cwd)
		strict, in.Cwd = false, r.Cwd
	}
	if err != nil {
		return nil, nil, err
	}

	var problem string
	switch {
	case res.Status == task.Ambiguous:
		var names []string
		for _, m := range res.Matches {
			names = append(names, m.Name)
		}
		problem = fmt.Sprintf("%s matches several tasks: %s", what, strings.Join(names, ", "))
	case res.Status != task.Found:
		if what != "" {
			problem = fmt.Sprintf("%s matches no task", what)
		}
	case res.Matches[0].Entry.Err != nil:
		// A broken task.toml is never worth a prompt without the task.
		return nil, nil, res.Matches[0].Entry.Err
	case !res.Matches[0].Entry.Managed():
		problem = fmt.Sprintf("%s isn't managed by mh (no %s/); mh only coordinates tasks made with mh task new",
			res.Matches[0].Dir, task.MetaDir)
	}
	var warnings []string
	if problem != "" {
		if strict {
			return nil, nil, fmt.Errorf("%s", problem)
		}
		warnings = append(warnings, problem)
		if res.Status == task.Found {
			res = &task.Resolution{Status: task.None, Matches: []*task.Match{}}
		}
	}
	if res.Status == task.Found {
		e := res.Matches[0].Entry
		if l, err = task.Config(ctx, l, e.Dir, e.File); err != nil {
			return nil, nil, err
		}
	}
	in.Resolution = res
	return NewData(ctx, l, in), warnings, nil
}
