package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/xdg"
)

func (c *checker) checkConfig(context.Context) {
	if c.l == nil {
		for _, err := range c.loadErrs {
			c.fail("files", "correct it, then run mh doctor again", "%v (the checks that need the config were skipped)", err)
		}
		return
	}
	c.checkFiles()
	c.checkTrackers()
	c.checkAliases()
	c.checkTaskRepos()
}

// checkFiles reports what's wrong with the config, except for the repos' paths,
// which checkRepos reports.
func (c *checker) checkFiles() {
	clean := !c.configInvalid()
	for _, err := range c.loadErrs {
		var ke *config.KeyError
		switch {
		case !errors.As(err, &ke):
			c.fail("files", "correct it with mh config edit", "%v", err)
		case !c.isRepoPath(ke.Key):
			fix := "correct it " + c.where(ke.Source)
			if len(ke.Settings) > 0 {
				fix = "change " + c.changeable(ke.Settings)
			} else if ke.NoProfile {
				fix = c.addProfile(ke)
			}
			c.fail(ke.Key, fix, "%s", ke.Detail())
		}
	}
	for _, w := range c.l.Warnings {
		if !c.isRepoPath(w.Key) {
			clean = false
			fix := "correct or remove it"
			if w.Renamed {
				fix = "rename or remove it"
			}
			c.warn(w.Key, fix, "%s", w.Text)
		}
	}
	if c.l.Config.Runner.Kind == config.RunnerForeground {
		clean = false
		c.warn("runner.kind", fmt.Sprintf("set it to %q %s", config.RunnerTerminal, c.where(c.l.Sources["runner.kind"])),
			"%q is the old name of %q", config.RunnerForeground, config.RunnerTerminal)
	}
	if !clean {
		return
	}
	file := xdg.ShortenHome(c.l.ConfigFile)
	_, err := os.Stat(c.l.ConfigFile)
	missing := errors.Is(err, fs.ErrNotExist)
	more, _ := filepath.Glob(filepath.Join(filepath.Dir(c.l.ReposFile), "*.toml")) // as Load does
	switch {
	case missing && len(more) == 0:
		c.ok("files", "there are no config files yet; mh init writes them")
	case missing:
		c.ok("files", "config.d/ is valid; there's no %s", file)
	case len(more) == 0:
		c.ok("files", "%s is valid", file)
	default:
		c.ok("files", "%s and config.d/ are valid", file)
	}
}

// configInvalid reports whether the config has errors other than the repos' paths.
func (c *checker) configInvalid() bool {
	return slices.ContainsFunc(c.loadErrs, func(err error) bool {
		var ke *config.KeyError
		return !errors.As(err, &ke) || !c.isRepoPath(ke.Key)
	})
}

// addProfile says how to correct ke, which is about a config without a default profile.
func (c *checker) addProfile(ke *config.KeyError) string {
	if ke.Source == config.SourceEnv || ke.Source == config.SourceFlag {
		return "correct it " + c.where(ke.Source) // mh init doesn't read those
	}
	return "mh init"
}

// where says how to change a value from source, which is as in Loaded.Sources.
func (c *checker) where(source string) string {
	switch {
	case source == config.SourceDefault || source == c.l.ConfigFile:
		return "with mh config edit"
	case source == config.SourceEnv || source == config.SourceFlag || filepath.IsAbs(source):
		return "in " + xdg.ShortenHome(source)
	}
	return "in the config files" // a default for a profile's harness
}

// checkTrackers looks for keys that a tracker's kind doesn't use, and for default repos
// that leave open which one #12 means.
func (c *checker) checkTrackers() {
	for _, name := range c.l.Config.TrackerNames() {
		t, _ := c.l.Config.TrackerNamed(name)
		table := "tracker"
		if name != config.DefaultTracker {
			table = config.KeyPath("trackers", name)
		}
		if c.keyError(table+".kind") != nil {
			continue // reported already
		}
		unused := []string{"default_repo"}
		if t.Kind == config.TrackerGitHub {
			unused = []string{"default_team", "id_pattern", "url_template"}
		}
		var set, places []string
		keys := map[string][]string{} // by where they're set
		for _, key := range unused {
			source := c.l.Sources[table+"."+key]
			if config.IsDefault(source) {
				continue
			}
			set = append(set, key)
			place := c.where(source)
			if keys[place] == nil {
				places = append(places, place)
			}
			keys[place] = append(keys[place], table+"."+key)
		}
		if len(set) == 0 {
			continue
		}
		for i, place := range places {
			places[i] = enumerate(keys[place]) + " " + place
		}
		c.warn(table, "remove "+strings.Join(places, "; "), "a tracker of kind %q ignores %s", t.Kind, enumerate(set))
	}

	repos := slices.DeleteFunc(task.DefaultRepos(c.l.Config), func(r task.DefaultRepo) bool { return c.keyError(r.Key) != nil })
	if len(repos) < 2 {
		return
	}
	var options []string
	for _, r := range repos {
		options = append(options, fmt.Sprintf("%s#12 (%s)", r.Repo, r.Key))
	}
	c.warn("default_repo", "keep only one of these default repos, or write such issues in full, as 'owner/repo#12'",
		"mh refuses '#12', since it could be %s", strings.Join(options, " or "))
}

// checkAliases looks for aliases of aliases, since ResolveModel and Needs resolve
// only once. One that gets the right model and needs anyway is fine.
func (c *checker) checkAliases() {
	models := c.l.Config.Models
	clean := true
	for _, name := range sortedKeys(models) {
		value, needs := models[name].ID, models[name].Needs
		next, ok := models[value]
		lost := slices.DeleteFunc(slices.Clone(next.Needs), func(s string) bool { return slices.Contains(needs, s) })
		if !ok || next.ID == value && len(lost) == 0 {
			continue
		}
		clean = false
		key := c.l.Config.AliasKey(name)
		other, model, without := "", "the name of a model", ""
		if next.ID == value {
			model = fmt.Sprintf("%q", value)
		} else {
			other = fmt.Sprintf(", for %q", next.ID)
		}
		fix := fmt.Sprintf("set %s to %s", key, model)
		if len(lost) > 0 {
			without = ", without the services that the alias needs: " + strings.Join(lost, ", ")
			fix = fmt.Sprintf("set %s to %s, and %s to %s", config.KeyPath("models", name, "id"), model,
				config.KeyPath("models", name, "needs"), config.Value{Value: slices.Concat(needs, lost)}.TOML())
		}
		c.warn(key, fix, "%q is an alias too%s, but mh resolves only one: it uses %q as the model%s", value, other, value, without)
	}
	if clean {
		c.ok("aliases", "none names another alias")
	}
}

// checkTaskRepos looks for repos that active tasks use but the config doesn't have.
func (c *checker) checkTaskRepos() {
	const name = "task repos"
	if c.keyError("paths.tasks_dir") != nil {
		return // reported already
	}
	if c.tasksErr != nil {
		c.fail(name, "make paths.tasks_dir a folder that you can read", "can't list the tasks: %v", c.tasksErr)
		return
	}
	missing := map[string][]string{}
	for _, e := range c.tasks {
		if e.File == nil {
			continue
		}
		for _, w := range e.File.Worktrees {
			if c.l.Config.Repos[w.Repo] == nil && !slices.Contains(missing[w.Repo], e.FullName()) {
				missing[w.Repo] = append(missing[w.Repo], e.FullName())
			}
		}
	}
	for _, r := range sortedKeys(missing) {
		c.fail("repo "+r, "mh repo add <path> --name "+r, "not registered, but used by task %s", list(missing[r]))
	}
	switch {
	case len(missing) > 0:
	case len(c.tasks) == 0:
		c.ok(name, "no active tasks")
	default:
		c.ok(name, "every active task's repos are registered")
	}
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
