package doctor

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/launch"
	"github.com/mrpdaemon/mh/internal/prompt"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/xdg"
)

// skipped is why a check wasn't done, and what to do about that.
type skipped struct {
	why, fix  string
	onlyFiles bool // the task's models were still noted for checkModels
}

func gitHangs() skipped {
	return skipped{why: fmt.Sprintf("git didn't answer within %s", gitTimeout), fix: "find out why git hangs in the repos"}
}

func (c *checker) checkTasks(ctx context.Context) {
	const name = "tasks"
	if c.tasksErr != nil || c.keyError("paths.tasks_dir") != nil {
		c.warn(name, "correct paths.tasks_dir", "not checked, since mh can't list them")
		return
	}
	var skip skipped
	switch { // task.Config would report these for every task
	case !c.gitWorks():
		skip = skipped{why: "git doesn't work", fix: "fix git first"}
	case c.configInvalid():
		skip = skipped{why: "the config isn't valid", fix: "correct the config first"}
	case slices.ContainsFunc(c.loadErrs, config.CutShort):
		skip = gitHangs()
	case len(c.loadErrs) > 0:
		skip = skipped{why: "a repo's path isn't valid", fix: "correct the repos' paths first"}
	}
	compare := skip == skipped{}
	managed, incomplete := false, false
	for _, e := range c.tasks {
		if !e.Managed() {
			continue
		}
		managed = true
		switch {
		case e.Err != nil:
			c.unreadableTask(e)
		case !compare:
			incomplete = true
		default:
			if s, goOn := c.checkTask(ctx, e); s != (skipped{}) {
				skip, incomplete, compare = s, true, goOn
			}
		}
	}
	switch {
	case incomplete:
		what := "generated files and models"
		if skip.onlyFiles {
			what = "generated files"
		}
		c.warn(name, skip.fix, "%s not checked, since %s", what, skip.why)
	case !managed:
		c.ok(name, "no active tasks")
	}
}

func (c *checker) unreadableTask(e *task.Entry) {
	fix := fmt.Sprintf("correct %s, or upgrade mh if a newer one wrote it", xdg.ShortenHome(task.FilePath(e.Dir)))
	if !task.IsManaged(e.Dir) {
		fix = "mh task new " + e.Name
	}
	c.fail("task "+e.FullName(), fix, "%s", oneLine(e.Err))
}

// checkTask checks the task's roles, and compares its generated files with what a
// launch would write, except for a frozen task: nothing can update them there, and
// the next launch does. It returns why if it can't tell, and whether other tasks are worth a try then.
func (c *checker) checkTask(ctx context.Context, e *task.Entry) (skip skipped, goOn bool) {
	name := "task " + e.FullName()
	if unknown := task.TrackerOf(c.l.Config, e.File).Unknown; unknown != "" {
		c.warn(name, fmt.Sprintf("mh task tracker %s --unset, or add [%s] to the config", e.FullName(), config.KeyPath("trackers", unknown)),
			"the tracker chosen for it, %q, isn't in the config, so it's ignored", unknown)
	}
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	in := harness.Launch{Task: e.FullName(), TaskDir: e.Dir, Version: c.Version}
	var stale []string
	var warnings []harness.FileWarning
	frozen := task.CheckFrozen(e.Dir, "") != nil
	l, err := task.Config(ctx, c.l, e.Dir, e.File)
	if err == nil {
		for _, role := range e.File.TaskType().Roles {
			c.noteModel(l, role, name)
		}
		if !frozen {
			stale, warnings, err = launch.CheckFiles(ctx, l, in)
		}
	}
	if ctx.Err() != nil { // then the errors blame the repos
		return gitHangs(), false
	}
	roles := roleErrors(err)
	var misplaced *prompt.MisplacedError
	switch {
	case len(roles) > 0:
		c.fail(name, "correct the config, or "+c.changeTaskRoles(e, roles), "its roles don't fit the config: %s", joinErrors(roles))
	case errors.As(err, &misplaced):
		m := misplaced.Files[0]
		skip = skipped{why: m.File.Label + " " + prompt.NotInType, fix: c.moveFix(m), onlyFiles: true}
	case err != nil && c.unreadablePrompts(e.File.TaskType()):
		skip = skipped{why: "mh can't read the prompt customizations", fix: "correct those first", onlyFiles: true}
	case err != nil:
		c.fail(name, "correct that; until then, its coordinator can't start", "mh can't generate its files: %s", oneLine(err))
	}
	if len(stale) > 0 {
		fix := "run " + c.newTaskCommand(e) + " in its coordinator, or start one with mh task run " + e.FullName()
		if onlyAtLaunch(ctx, l, in, stale) {
			fix = "exit its coordinator if one runs, then run mh task run " + e.FullName()
		}
		c.warn(name, fix, "missing or out of date: %s", list(stale))
	}
	for _, w := range warnings {
		fix := "move your own settings to settings.local.json next to it, then delete it"
		switch {
		case w.Fix != "" && !w.Unreadable:
			fix = w.Fix
		case w.Unused:
			fix = "delete it if nothing else needs it, since its role isn't a subagent any more"
		case w.Unreadable:
			fix = "make it readable, or remove it"
		}
		c.warn(name, fix, "%s", w.Text)
	}
	if err == nil && len(stale) == 0 && len(warnings) == 0 {
		switch {
		case c.l.Harness("coordinator", e.File.Roles) == config.HarnessPi:
			c.ok(name, "its roles fit the config; with a pi coordinator, it has no generated files")
		case frozen:
			c.ok(name, "its roles fit the config; its generated files aren't checked while it's frozen")
		default:
			c.ok(name, "its generated files are up to date")
		}
	}
	return skip, true
}

// onlyAtLaunch reports whether a running coordinator would leave one of the stale
// files alone, as it can with fx's hook file. l has the task's config.
func onlyAtLaunch(ctx context.Context, l *config.Loaded, in harness.Launch, stale []string) bool {
	if l.Config.Roles.Coordinator.Harness != config.HarnessFx {
		return false
	}
	in.Refresh = true
	refreshed, _, err := launch.CheckFiles(ctx, l, in)
	return err == nil && len(refreshed) < len(stale)
}

// changeTaskRoles says what to change in the task, or in what else led to errs,
// which are about its roles.
func (c *checker) changeTaskRoles(e *task.Entry, errs []*config.KeyError) string {
	if e.File.DefaultProfile == nil {
		return "[roles] in " + xdg.ShortenHome(task.FilePath(e.Dir))
	}
	var settings []config.Setting
	for _, ke := range errs {
		if len(ke.Settings) == 0 {
			settings = append(settings, config.Setting{Key: ke.Key, Source: ke.Source})
		}
		settings = append(settings, ke.Settings...)
	}
	return "change " + c.changeable(settings)
}

// unreadablePrompts reports whether mh can't read the customizations of the
// roles that can have generated files in tasks of type t, which checkPrompts reports.
func (c *checker) unreadablePrompts(t *tasktype.Type) bool {
	return slices.ContainsFunc(t.Roles, func(role string) bool {
		if role == prompt.RoleCoordinator {
			return false
		}
		_, err := prompt.LoadLayers(c.l.Config.Paths.RolesDir, t, role)
		var misplaced *prompt.MisplacedError
		return err != nil && !errors.As(err, &misplaced)
	})
}

func (c *checker) newTaskCommand(e *task.Entry) string {
	h, err := launch.Harness(c.l.Harness("coordinator", e.File.Roles))
	if err != nil {
		return "the new-task command"
	}
	return h.NewTaskCommand()
}
