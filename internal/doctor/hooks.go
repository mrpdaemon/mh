package doctor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/harness/claudecode"
	"github.com/mrpdaemon/mh/internal/harness/fx"
	"github.com/mrpdaemon/mh/internal/harness/pi"
	"github.com/mrpdaemon/mh/internal/launch"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/runner/tmux"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/xdg"
)

// tmuxTimeout bounds the tmux calls for all tasks together.
var tmuxTimeout = 10 * time.Second

func (c *checker) checkHooks(ctx context.Context) {
	c.checkPath()
	if c.l == nil {
		return
	}
	configured, dirs := c.coordinators(config.HarnessClaudeCode)
	if configured || len(dirs) > 0 {
		c.checkPlugin()
	}
	if configured, dirs := c.coordinators(config.HarnessPi); configured || len(dirs) > 0 {
		c.checkExtension()
	}
	c.checkFxHooks(ctx)
	c.checkGlobalPlugin()
	if configured || len(dirs) > 0 {
		c.checkSettings(configured, dirs)
	}
	c.checkSessions(ctx)
}

// coordinators reports whether the default profile, or one that a type names, has a
// coordinator in harness, and returns the folders of the active tasks that have one.
func (c *checker) coordinators(harness string) (configured bool, dirs []string) {
	for _, e := range c.tasks {
		if e.File != nil && c.l.Harness("coordinator", e.File.Roles) == harness {
			dirs = append(dirs, e.Dir)
		}
	}
	configured = !c.rolesUnknown() && c.l.Harness("coordinator", nil) == harness
	return configured || slices.ContainsFunc(c.otherProfiles(), func(name string) bool {
		return c.newTasksRun(name, "coordinator") && c.l.Harness("coordinator", c.l.Config.Profiles[name].Roles) == harness
	}), dirs
}

// checkPath looks at the mh that agents and hooks run.
func (c *checker) checkPath() {
	switch p := launch.FindPathMh(); {
	case p.Path == "":
		c.fail("mh", "run make install, or put mh's folder on PATH", "not found on PATH, so agents and hooks can't run it")
	case p.Same:
		c.ok("mh", "agents and hooks run %s", xdg.ShortenHome(p.Path))
	default:
		c.warn("mh", "run make install, or put this mh's folder first on PATH",
			"agents and hooks run %s, not this mh (%s)", xdg.ShortenHome(p.Path), xdg.ShortenHome(p.Self))
	}
}

func (c *checker) checkPlugin() {
	const name, fix = "plugin", "mh install claude-code; starting a coordinator also does it"
	dir, err := claudecode.PluginDir()
	if err != nil {
		c.warn(name, "set HOME", "%v", err)
		return
	}
	exists, current, err := claudecode.PluginCurrent(dir, c.Version)
	switch dir := xdg.ShortenHome(dir); {
	case err != nil:
		c.warn(name, "make it readable, or remove it", "mh can't read it: %v", err)
	case !exists:
		c.warn(name, fix, "not generated yet: there's no %s", dir)
	case !current:
		c.warn(name, fix, "%s isn't what this mh generates", dir)
	default:
		c.ok(name, "%s is up to date", dir)
	}
}

// checkExtension looks at mh's extension for pi, which only a launch writes.
func (c *checker) checkExtension() {
	const name, fix = "pi extension", "start a coordinator in pi, with mh task new or mh task run; that writes it"
	path, err := pi.ExtensionPath()
	if err != nil {
		c.warn(name, "set HOME", "%v", err)
		return
	}
	exists, current, err := pi.ExtensionCurrent(path)
	switch path := xdg.ShortenHome(path); {
	case err != nil:
		c.warn(name, "make it readable, or remove it", "mh can't read it: %v", err)
	case !exists:
		c.warn(name, fix, "not written yet: there's no %s", path)
	case !current:
		c.warn(name, fix, "%s isn't what this mh writes", path)
	default:
		c.ok(name, "%s is up to date", path)
	}
}

// checkFxHooks says whether the installed fx has hooks, if a role, a task or a
// profile has a coordinator there, and which tasks' folders it doesn't trust.
func (c *checker) checkFxHooks(ctx context.Context) {
	configured, dirs := c.coordinators(config.HarnessFx)
	used := configured || len(dirs) > 0 || slices.ContainsFunc(c.otherProfiles(), func(name string) bool {
		return c.l.Harness("coordinator", c.l.Config.Profiles[name].Roles) == config.HarnessFx
	})
	if !used {
		return
	}
	if _, err := exec.LookPath(config.InteractiveCommand(config.HarnessFx)); err != nil {
		return // checkTools reports it
	}
	const name = "fx hooks"
	state := fx.HookState(ctx, ".") // whether they're on doesn't depend on the folder
	switch {
	case state == fx.Unsupported:
		c.ok(name, "this fx has no hooks; its dev channel has them, as an experiment")
		return
	case state == fx.Off:
		c.warn(name, fx.EnableHooks, "fx's hooks are off, so mh can't see or guard a coordinator there")
		return
	case !state.Applies():
		c.warn(name, "run fx hook list --json, and see what's wrong", "fx didn't say whether it has hooks")
		return
	}
	c.ok(name, "this fx has hooks, and they're on")
	for _, e := range c.tasks {
		if slices.Contains(dirs, e.Dir) && fx.HookState(ctx, e.Dir) == fx.Untrusted {
			c.warn("task "+e.FullName(), "run fx hook trust in "+xdg.ShortenHome(e.Dir),
				"fx doesn't run mh's hooks there, and may refuse prompts, until you trust the folder")
		}
	}
}

func (c *checker) checkGlobalPlugin() {
	const name, fix = "global plugin", "mh install claude-code --global"
	path, version, found, err := claudecode.GlobalPlugin()
	if err != nil {
		c.warn(name, "look for mh@mh in claude plugin list", "mh can't tell whether it's installed: %v", err)
		return
	}
	if !found {
		c.ok(name, "not installed; %s adds mh's commands to the sessions that you start yourself", fix)
		return
	}
	exists, current, err := claudecode.PluginCurrent(path, c.Version)
	switch {
	case err != nil:
		c.warn(name, "make it readable, or run "+fix, "mh can't read it: %v", err)
	case !exists:
		c.warn(name, fix, "installed, but its folder %s is gone", xdg.ShortenHome(path))
	case !current:
		c.warn(name, fix, "version %s is installed, and it isn't what this mh (%s) generates", version, c.Version)
	default:
		c.ok(name, "installed and up to date")
	}
}

// checkSettings looks for Claude Code settings that turn mh's hooks off, in
// taskDirs and, with everywhere, also for tasks that don't exist yet.
func (c *checker) checkSettings(everywhere bool, taskDirs []string) {
	const name = "Claude Code settings"
	var off, unreadable []string
	look := func(dirs []string) {
		found, err := claudecode.HooksOff(c.ManagedDir, dirs)
		off = append(off, found...)
		if err != nil {
			unreadable = append(unreadable, strings.Split(err.Error(), "\n")...)
		}
	}
	if everywhere {
		look(nil)
	}
	if len(taskDirs) > 0 {
		look(taskDirs)
	}
	for _, setting := range unique(off) {
		c.fail(name, "remove that setting", "%s, so mh's hooks don't run: it can't tell what a session does, or keep a task to one coordinator", setting)
	}
	for _, problem := range unique(unreadable) {
		c.warn(name, "correct the file", "mh can't tell whether its hooks are off: %s", problem)
	}
	if len(off) == 0 && len(unreadable) == 0 {
		c.ok(name, "none turns mh's hooks off")
	}
}

// checkSessions looks for coordinators that the hooks didn't record.
func (c *checker) checkSessions(ctx context.Context) {
	const name = "sessions"
	r := c.l.Config.Runner
	if r.Kind != config.RunnerTmux {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, tmuxTimeout)
	defer cancel()
	windows := &tmux.Runner{Socket: r.Tmux.Socket, DebugOut: gitx.DebugOut}
	checked, clean := false, true
	for _, e := range c.tasks {
		if e.File == nil {
			continue
		}
		task, harness := e.FullName(), c.l.Harness("coordinator", e.File.Roles)
		if !config.ReportsSessions(harness, e.Dir) { // what's wrong in this folder alone has a warning of its own
			continue
		}
		command, _, ok, err := windows.AgentCommand(ctx, task, e.Dir)
		if err != nil {
			c.warn(name, "fix tmux first", "not checked, since tmux doesn't work: %v", err)
			return
		}
		checked = true
		if !ok || command == "" || procx.IsShell(command) || isMh(command) {
			continue
		}
		live, err := session.Live(e.Dir)
		if err != nil {
			clean = false
			c.warn("task "+task, "make the folder readable", "mh can't read its sessions: %v", err)
			continue
		}
		if len(live) > 0 {
			continue
		}
		clean = false
		message := fmt.Sprintf("%s runs in the coordinator's pane, but mh has no record of a running session", command)
		fix := "exit it, then run mh task run " + task
		if harness == config.HarnessAgy || harness == config.HarnessFx {
			message += "; " + harness + " reports none before the first prompt"
			fix = "type a prompt if it's a new session, or else " + fix
		}
		c.warn("task "+task, fix, "%s", message)
	}
	if checked && clean {
		c.ok(name, "mh knows the session of every coordinator that runs in a task's window")
	}
}

// isMh reports whether a pane's command is mh, as when someone runs mh doctor
// there by hand.
func isMh(command string) bool { return command == "mh" || command == filepath.Base(os.Args[0]) }

// unique drops repeated items and keeps the order.
func unique(items []string) []string {
	var out []string
	for _, item := range items {
		if !slices.Contains(out, item) {
			out = append(out, item)
		}
	}
	return out
}
