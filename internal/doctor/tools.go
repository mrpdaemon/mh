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

	coordinator  bool  // a coordinator needs it, as neededBy says
	coordinators *tool // the same for its coordinators alone, if they need a later version
}

// version returns the oldest version that will do, or "".
func (t tool) version() string {
	switch {
	case t.min == nil:
		return ""
	case t.coordinator && t.min.coordinator != "":
		return t.min.coordinator
	}
	return t.min.version
}

// what names the tool, with the version that it needs.
func (t tool) what() string {
	what := t.command
	if t.min != nil {
		what = t.min.name
	}
	if v := t.version(); v != "" {
		what += " " + v + " or later"
	}
	return what
}

// problem says that t doesn't work. fix comes before what t is.
func (t tool) problem(fix, format string, a ...any) Finding {
	f := Finding{Name: t.command, Status: Fail, Message: fmt.Sprintf(format, a...) + "; needed by " + t.neededBy, Fix: fix + " " + t.what()}
	if t.optional {
		f.Status = Warn
	}
	if t.instead != "" {
		f.Fix += ", or " + t.instead
	}
	return f
}

func (t tool) tooOld(version string) Finding {
	return t.problem("upgrade to", "%s is older than the %s that mh needs", version, t.version())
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
	var byPR, byTracker, gh []string
	for _, name := range c.repoNames() {
		if c.l.Config.Repos[name].Delivery == repo.DeliveryPR {
			byPR = append(byPR, "repo "+name)
		}
	}
	for _, name := range c.l.Config.TrackerNames() {
		if t, _ := c.l.Config.TrackerNamed(name); t.Kind != config.TrackerGitHub {
			continue
		}
		if name == config.DefaultTracker {
			byTracker = append(byTracker, "[tracker]")
		} else {
			byTracker = append(byTracker, "tracker "+name)
		}
	}
	if len(byPR) > 0 {
		gh = append(gh, "the pull requests of "+list(byPR))
	}
	if len(byTracker) > 0 {
		gh = append(gh, "the issues of "+list(byTracker))
	}
	if len(gh) > 0 {
		c.add(checkTool(ctx, tool{command: "gh", neededBy: enumerate(gh), optional: true}))
	}
}

// checkTool looks for t on PATH, and compares its version with the entry in
// minimums, if any.
func checkTool(ctx context.Context, t tool) Finding {
	path, err := exec.LookPath(t.command)
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return t.problem("install", "not found on PATH")
	case err != nil:
		return t.problem("install", "%v", err)
	case t.min == nil:
		return Finding{Name: t.command, Status: OK, Message: "found at " + path}
	}
	args := append(slices.Clone(t.args), t.min.flag)
	commandLine := strings.Join(append([]string{t.command}, args...), " ")
	out, err := versionOutput(ctx, t.command, args)
	if err != nil {
		return t.problem("install a working", "%s failed: %v", commandLine, err)
	}
	version := findVersion(out)
	switch {
	case version == "":
		return Finding{
			Name: t.command, Status: Warn, Fix: "check that it's " + t.what(),
			Message: fmt.Sprintf("can't find a version in what %s prints: %q", commandLine, firstLine(out)),
		}
	case t.min.version != "" && compareVersions(version, t.min.version) < 0:
		return t.tooOld(version)
	case t.coordinators != nil && compareVersions(version, t.coordinators.version()) < 0:
		return t.coordinators.tooOld(version)
	}
	var notes []string
	if v := t.version(); v != "" {
		notes = append(notes, "needs "+v)
	}
	if t.min.tested != "" {
		notes = append(notes, "the adapter was tested with "+t.min.tested)
	}
	message := version
	if line := firstLine(out); t.min.hooksBuild != "" && strings.HasSuffix(line, "(dev)") {
		message = line
		notes = append(notes, "its hooks with the dev build "+t.min.hooksBuild)
	}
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
	command     string
	by          string
	setting     string // the key that picks the harness; "" if it can't change
	profile     bool   // only a profile has the role
	coordinator bool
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
		t := harnessTool(command, uses[command])
		if t.min != nil && t.min.coordinator != "" {
			var coordinators []use
			for _, u := range uses[command] {
				if u.coordinator {
					coordinators = append(coordinators, u)
				}
			}
			if len(coordinators) > 0 {
				c := harnessTool(command, coordinators)
				t.coordinators = &c
			}
		}
		tools = append(tools, t)
	}
	return tools
}

// harnessTool returns the agent CLI that uses run. Those of profiles come last
// in uses, and don't count if there are others.
func harnessTool(command string, uses []use) tool {
	t := tool{command: command, min: minimumFor(filepath.Base(command)), optional: uses[0].profile}
	var by, settings []string
	fixed := false
	for _, u := range uses {
		if u.profile && !t.optional {
			break
		}
		by = append(by, u.by)
		settings = append(settings, u.setting)
		fixed = fixed || u.setting == ""
		t.coordinator = t.coordinator || u.coordinator
	}
	t.neededBy = list(by)
	if !fixed {
		t.instead = "change " + list(settings)
	}
	return t
}

// harnessUses lists what runs the coordinators, and the roles that run as
// processes. It leaves out harnesses that can't have the role, which are config
// errors.
func (c *checker) harnessUses() []use {
	var uses []use
	add := func(role, harness string, u use) {
		if u.coordinator = role == "coordinator"; u.coordinator {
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
