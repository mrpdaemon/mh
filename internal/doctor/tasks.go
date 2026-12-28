package doctor

import (
	"context"
	"fmt"
	"slices"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/launch"
	"github.com/mrpdaemon/mh/internal/prompt"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/xdg"
)

// skipped is why a check wasn't done, and what to do about that.
type skipped struct{ why, fix string }

func (c *checker) checkTasks(ctx context.Context) {
	const name = "tasks"
	if c.tasksErr != nil || c.keyError("paths.tasks_dir") != nil {
		c.warn(name, "correct paths.tasks_dir", "not checked, since mh can't list them")
		return
	}
	var skip skipped
	switch { // task.Config would report these for every task
	case !c.gitWorks():
		skip = skipped{"git doesn't work", "fix git first"}
	case c.configInvalid():
		skip = skipped{"the config isn't valid", "correct the config first"}
	case len(c.loadErrs) > 0:
		skip = skipped{"a repo's path isn't valid", "correct the repos' paths first"}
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
		c.warn(name, skip.fix, "generated files not checked, since %s", skip.why)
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

// checkTask compares the task's generated files with what a launch would write.
// It returns why if it can't tell, and whether other tasks are worth a try then.
func (c *checker) checkTask(ctx context.Context, e *task.Entry) (skip skipped, goOn bool) {
	name := "task " + e.FullName()
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	stale, warnings, err := launch.CheckTaskFiles(ctx, c.l, harness.Launch{Task: e.FullName(), TaskDir: e.Dir, Version: c.Version})
	if ctx.Err() != nil { // then the errors blame the repos
		return skipped{fmt.Sprintf("git didn't answer within %s", gitTimeout), "find out why git hangs in the repos"}, false
	}
	roles := roleErrors(err)
	switch {
	case len(roles) > 0:
		c.fail(name, "correct the config, or "+c.changeTaskRoles(e, roles), "its roles don't fit the config: %s", joinErrors(roles))
	case err != nil && c.unreadablePrompts():
		skip = skipped{"mh can't read the prompt customizations", "correct those first"}
	case err != nil:
		c.fail(name, "correct that; until then, its coordinator can't start", "mh can't generate its files: %s", oneLine(err))
	}
	if len(stale) > 0 {
		c.warn(name, "run "+c.newTaskCommand(e)+" in its coordinator, or start one with mh task run "+e.FullName(),
			"missing or out of date: %s", list(stale))
	}
	for _, w := range warnings {
		fix := "move your own settings to settings.local.json next to it, then delete it"
		switch {
		case w.Unused:
			fix = "delete it if nothing else needs it, since its role isn't a subagent any more"
		case w.Unreadable:
			fix = "make it readable, or remove it"
		}
		c.warn(name, fix, "%s", w.Text)
	}
	if err == nil && len(stale) == 0 && len(warnings) == 0 {
		if c.l.Harness("coordinator", e.File.Roles) == config.HarnessPi {
			c.ok(name, "its roles fit the config; with a pi coordinator, it has no generated files")
		} else {
			c.ok(name, "its generated files are up to date")
		}
	}
	return skip, true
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
// roles that can have generated files, which checkPrompts reports.
func (c *checker) unreadablePrompts() bool {
	return slices.ContainsFunc([]string{prompt.RoleBuilder, prompt.RoleExplorer, prompt.RoleReviewer}, func(role string) bool {
		_, err := prompt.LoadLayers(c.l.Config.Paths.RolesDir, role)
		return err != nil
	})
}

func (c *checker) newTaskCommand(e *task.Entry) string {
	h, err := launch.Harness(c.l.Harness("coordinator", e.File.Roles))
	if err != nil {
		return "the new-task command"
	}
	return h.NewTaskCommand()
}
