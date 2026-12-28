package doctor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/harness/headless"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/task"
)

// Limits for a tool that prints its version: how long it may run, and how long
// a child that it leaves behind may keep its output open.
var (
	versionTimeout = 10 * time.Second
	versionWait    = 2 * time.Second
)

// tool is a program that mh runs.
type tool struct {
	command  string
	args     []string // come before the version flag
	min      *minimum // nil if its version isn't checked
	neededBy string
	instead  string // what to change to do without it
	optional bool   // a problem is only a warning
}

func gitTool() tool {
	return tool{command: "git", min: minimumFor("git"), neededBy: "every task"}
}

func (c *checker) checkTools(ctx context.Context) {
	c.add(c.git)
	if c.l == nil {
		return
	}
	if r := c.l.Config.Runner; r.Kind == config.RunnerTmux {
		t := tool{command: "tmux", min: minimumFor("tmux"), neededBy: "the tmux runner", instead: `set runner.kind to "terminal"`}
		if r.Tmux.Socket != "" {
			t.args = []string{"-L", r.Tmux.Socket}
		}
		c.add(checkTool(ctx, t))
	}
	for _, t := range c.harnessTools() {
		c.add(checkTool(ctx, t))
	}
	var byPR []string
	for _, name := range c.repoNames() {
		if c.l.Config.Repos[name].Delivery == repo.DeliveryPR {
			byPR = append(byPR, "repo "+name)
		}
	}
	if len(byPR) > 0 {
		c.add(checkTool(ctx, tool{command: "gh", neededBy: "the pull requests of " + list(byPR), optional: true}))
	}
}

// checkTool looks for t on PATH, and compares its version with the entry in
// minimums, if any.
func checkTool(ctx context.Context, t tool) Finding {
	what, orLater := t.command, ""
	if t.min != nil {
		what = t.min.name
		if t.min.version != "" {
			orLater = " " + t.min.version + " or later"
		}
	}
	problem := func(fix, format string, a ...any) Finding {
		f := Finding{Name: t.command, Status: Fail, Message: fmt.Sprintf(format, a...) + "; needed by " + t.neededBy, Fix: fix + " " + what + orLater}
		if t.optional {
			f.Status = Warn
		}
		if t.instead != "" {
			f.Fix += ", or " + t.instead
		}
		return f
	}
	path, err := exec.LookPath(t.command)
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return problem("install", "not found on PATH")
	case err != nil:
		return problem("install", "%v", err)
	case t.min == nil:
		return Finding{Name: t.command, Status: OK, Message: "found at " + path}
	}
	args := append(slices.Clone(t.args), t.min.flag)
	commandLine := strings.Join(append([]string{t.command}, args...), " ")
	out, err := versionOutput(ctx, t.command, args)
	if err != nil {
		return problem("install a working", "%s failed: %v", commandLine, err)
	}
	version := findVersion(out)
	switch {
	case version == "":
		return Finding{
			Name: t.command, Status: Warn, Fix: "check that it's " + what + orLater,
			Message: fmt.Sprintf("can't find a version in what %s prints: %q", commandLine, firstLine(out)),
		}
	case t.min.version != "" && compareVersions(version, t.min.version) < 0:
		return problem("upgrade to", "%s is older than the %s that mh needs", version, t.min.version)
	}
	var notes []string
	if t.min.version != "" {
		notes = append(notes, "needs "+t.min.version)
	}
	if t.min.tested != "" {
		notes = append(notes, "the adapter was tested with "+t.min.tested)
	}
	message := version
	if len(notes) > 0 {
		message += " (" + strings.Join(notes, "; ") + ")"
	}
	return Finding{Name: t.command, Status: OK, Message: message}
}

// versionOutput runs a command that prints its version, and returns its stdout.
func versionOutput(ctx context.Context, command string, args []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	if os.Getenv("MH_DEBUG") == "1" {
		fmt.Fprintln(gitx.DebugOut, "+ "+strings.Join(append([]string{command}, args...), " "))
	}
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.WaitDelay = versionWait
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay): // it succeeded, but left a child behind
		return stdout.String(), nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "", fmt.Errorf("it didn't finish within %s", versionTimeout)
	}
	if line := firstLine(stderr.String()); line != "" {
		err = fmt.Errorf("%w: %s", err, line)
	}
	return "", err
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

// use is one role that runs a command.
type use struct {
	command string
	by      string
	setting string // the key that picks the harness; "" if it can't change
	profile bool   // only a profile has the role
}

// harnessTools returns the agent CLIs that the configured roles, the active
// tasks and the profiles run. They are optional if only profiles use them.
func (c *checker) harnessTools() []tool {
	var commands []string
	uses := map[string][]use{}
	for _, u := range c.harnessUses() {
		if uses[u.command] == nil {
			commands = append(commands, u.command)
		}
		uses[u.command] = append(uses[u.command], u)
	}
	var tools []tool
	for _, command := range commands {
		us := uses[command]
		t := tool{command: command, min: minimumFor(filepath.Base(command))}
		if t.optional = us[0].profile; !t.optional { // profiles come last
			us = slices.DeleteFunc(us, func(u use) bool { return u.profile })
		}
		var by, settings []string
		fixed := false
		for _, u := range us {
			by = append(by, u.by)
			settings = append(settings, u.setting)
			fixed = fixed || u.setting == ""
		}
		t.neededBy = list(by)
		if !fixed {
			t.instead = "change " + list(settings)
		}
		tools = append(tools, t)
	}
	return tools
}

// harnessUses lists what runs the coordinators, and the roles that run as
// processes. It leaves out harnesses that can't have the role, which are config
// errors.
func (c *checker) harnessUses() []use {
	var uses []use
	add := func(role, harness string, u use) {
		if role == "coordinator" {
			u.command = config.InteractiveCommand(harness)
		} else {
			u.command = headlessCommand(c.l.Config.Harnesses[harness])
		}
		if u.command != "" {
			uses = append(uses, u)
		}
	}
	for _, role := range config.RoleNames {
		if c.rolesUnknown() || !runsProgram(c.l, role, nil) {
			continue
		}
		add(role, c.l.Harness(role, nil), use{by: "the " + role, setting: c.harnessSetting(role)})
	}
	for _, e := range c.tasks {
		if e.File == nil {
			continue
		}
		l, roles := task.Base(c.l, e.Dir, e.File), e.File.Roles
		if d := e.File.DefaultProfile; d != nil {
			roles = l.Override(d.Roles, roles) // the task picks those too
		}
		for _, role := range config.RoleNames {
			if !c.picksProgram(l, role, roles) {
				continue
			}
			add(role, l.Harness(role, roles), use{by: "task " + e.FullName() + "'s " + role})
		}
	}
	for _, name := range c.otherProfiles() {
		roles := c.l.Config.Profiles[name].Roles
		for _, role := range config.RoleNames {
			if !c.picksProgram(c.l, role, roles) {
				continue
			}
			add(role, c.l.Harness(role, roles), use{
				by: "profile " + name + "'s " + role, setting: config.KeyPath("profiles", name, "roles", role, "harness"), profile: true,
			})
		}
	}
	return uses
}

// harnessSetting returns the key that picks a configured role's harness.
func (c *checker) harnessSetting(role string) string {
	key := config.KeyPath("roles", role, "harness")
	if name, _ := c.l.DefaultProfile(); name != "" && !c.overridden(key) {
		return config.KeyPath("profiles", name) + "." + key
	}
	return key
}

// overridden reports whether MH_SET or --set gives the key's value.
func (c *checker) overridden(key string) bool {
	source := c.l.Sources[key]
	return source == config.SourceEnv || source == config.SourceFlag
}

// runsProgram reports whether a role is a program of its own when roles is the
// task layer on l, and not a subagent.
func runsProgram(l *config.Loaded, role string, roles config.RoleOverrides) bool {
	return role == "coordinator" || l.RunModeWith(role, roles).As == config.RunProcess
}

// picksProgram reports whether a task's or profile's roles, on top of l, decide
// which program the role runs. Otherwise it's the configured one, which MH_SET and
// --set also put over the task's.
func (c *checker) picksProgram(l *config.Loaded, role string, roles config.RoleOverrides) bool {
	if !runsProgram(l, role, roles) {
		return false
	}
	if !runsProgram(c.l, role, nil) {
		return true
	}
	if l.OwnHarness(role, roles) != "" {
		return c.picksHarness(role, roles)
	}
	// It follows the coordinator's harness, which the configured role may do too.
	return c.l.OwnHarness(role, nil) != "" || c.picksHarness("coordinator", roles)
}

// picksHarness reports whether roles set the role's own harness, and MH_SET and
// --set don't.
func (c *checker) picksHarness(role string, roles config.RoleOverrides) bool {
	_, ok := roles[role]["harness"]
	return ok && !c.overridden(config.KeyPath("roles", role, "harness"))
}

// headlessCommand returns the program that a headless harness runs, or "" if
// that's mh itself or the harness isn't valid.
func headlessCommand(h *config.Harness) string {
	if !h.IsHeadless() {
		return ""
	}
	const mh = "{mh}"
	argv, err := headless.Expand(h.Headless, "", false, map[string]string{"mh": mh})
	if err != nil || strings.Contains(argv[0], mh) {
		return ""
	}
	return argv[0]
}
