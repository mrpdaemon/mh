package prompt

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/task"
)

// Request says which prompt to build and how to find its task (design §11.2
// and §18). At most one of TaskDir, Task and EnvTask is used, in that order;
// with none of them, the task folder containing Cwd counts.
type Request struct {
	Role, Version string
	Step          int
	Phase         string // --phase, for the coordinator: print only this phase, or PhaseAll
	Definition    bool   // for a generated subagent definition
	HasRoles      bool   // the config already has the task's roles, so don't take them from task.toml
	Process       bool   // for a separate process, whatever the role's run mode
	TaskDir       string // a known task folder, e.g. from mh agent run's --out
	Task          string // --task: a name or issue reference that must match one managed task
	EnvTask       string // $MH_TASK: like Task, but only matching no task is an error
	Cwd           string
	Repos         []repo.Info // the config's repo.List, if the caller has it; it runs git for each repo
}

// Build finds the task and returns the template data, with the task's roles
// and customizations applied, plus warnings for the user. Unless the request
// says otherwise, the prompt is for how the role runs. A role that's
// TaskIndependent skips task resolution, while still loading customizations.
// Problems with TaskDir or Task, an EnvTask that matches no task, a task.toml
// that's broken or doesn't fit the config, a role that the task's type doesn't
// have, and customizations that can't be read or are misplaced are errors. Other
// problems with EnvTask or the working directory are warnings, and the prompt
// renders without a task.
func Build(ctx context.Context, l *config.Loaded, r Request) (*Data, []string, error) {
	in := Input{Role: r.Role, Version: r.Version, Repos: r.Repos}
	var warnings []string
	var err error
	if !TaskIndependent(r.Role) {
		in.Step = r.Step
		c := l.Config
		var res *task.Resolution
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
				if !strict {
					// mh sets MH_TASK itself, so a miss suggests that mh can't see its config.
					strict = true
					problem += "; if a sandbox hides mh's config, run mh outside the sandbox"
				}
			}
		case res.Matches[0].Entry.Err != nil:
			// A broken task.toml is never worth a prompt without the task.
			return nil, nil, res.Matches[0].Entry.Err
		case !res.Matches[0].Entry.Managed():
			problem = fmt.Sprintf("%s isn't managed by mh (no %s/); mh only coordinates tasks made with mh task new",
				res.Matches[0].Dir, task.MetaDir)
		}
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
			if err := task.CheckRole(e, "mh role "+r.Role, r.Role); err != nil {
				return nil, nil, err
			}
			if !r.HasRoles {
				if l, err = task.Config(ctx, l, e.Dir, e.File); err != nil {
					return nil, nil, err
				}
			}
		}
		in.Resolution = res
	}
	d := NewData(ctx, l, in)
	d.Definition, d.Process = r.Definition, r.Process
	if !r.Process && !r.Definition && slices.ContainsFunc(d.Agents(), func(a Agent) bool { return a.Role == r.Role }) {
		d.Process = l.RunMode(r.Role).As == config.RunProcess
	}
	if d.Process && r.Role == RoleReviewer {
		d.Reviewer.RunAs = config.RunProcess // the reviewer's sections go by this
	}
	if d.Layers, err = LoadLayers(l.Config.Paths.RolesDir, d.TaskType(), r.Role); err != nil {
		return nil, nil, err
	}
	for _, p := range d.Layers.Problems {
		warnings = append(warnings, p.String())
	}
	if r.Role == RoleCoordinator {
		setPhase(d, r.Phase)
	}
	return d, warnings, nil
}
