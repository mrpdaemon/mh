package doctor

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const mainDefault = `
[roles]
profile = "main"
[profiles.main.roles]
coordinator = { harness = "claude-code", model = "sonnet" }
reviewer    = { harness = "agy" }
`

// copyOfMain is what a task records of the profile above.
func copyOfMain() *task.DefaultProfile {
	return &task.DefaultProfile{Name: "main", Roles: config.RoleOverrides{
		"coordinator": {"harness": "claude-code", "model": "sonnet"}, "reviewer": {"harness": "agy"},
	}}
}

func TestDefaultProfileRoles(t *testing.T) {
	const (
		coordinator = "coordinator: claude-code, model sonnet"
		builder     = "builder: claude-code, the coordinator's model" + asSubagent
		explorer    = "explorer: claude-code, the coordinator's model" + asSubagent
		reviewer    = "reviewer: agy, its default model" + asProcess
		own         = "ok profile main (default): the roles above run on it"
	)
	_, bin := setupOwn(t, mainDefault+`
[profiles.quick.roles]
coordinator = { model = "haiku" }
`)
	configured := []string{"ok " + coordinator, "ok " + builder, "ok " + explorer, "ok " + reviewer, own}
	wantIn(t, run(), "roles", append(configured, "ok profile quick: coordinator: claude-code, model haiku; "+builder+"; "+explorer+"; "+reviewer)...)
	remove(t, filepath.Join(bin, "git"))
	wantIn(t, run(), "roles", append(configured, "warn profiles: not checked, since git doesn't work [fix git first]")...)

	// With no other profile, nothing needs git.
	_, bin = setupOwn(t, mainDefault)
	remove(t, filepath.Join(bin, "git"))
	wantIn(t, run(), "roles", configured...)

}

// A problem of the default profile is reported once, on its key.
func TestDefaultProfileProblems(t *testing.T) {
	setupOwn(t, strings.Replace(mainDefault, "sonnet", "gpt-9", 1)+"[profiles.quick.roles.builder]\nmodel = \"haiku\"\n")
	findings := run()
	const fix = " [correct profiles.main.roles.coordinator.model with mh config edit, unless Claude Code takes it]"
	if got := line(t, findings, "roles", "coordinator"); !strings.HasPrefix(got, "warn ") || !strings.HasSuffix(got, fix) {
		t.Errorf("an unknown model: %s", got)
	}
	for _, name := range []string{"profile main (default)", "profile quick"} {
		if got := line(t, findings, "roles", name); !strings.HasPrefix(got, "ok ") {
			t.Errorf("an unknown model: %s", got)
		}
	}
}

// No role is ok that has an error, or whose run mode depends on the missing harness.
func TestDefaultProfileWithoutACoordinatorHarness(t *testing.T) {
	const (
		none   = "warn roles: not checked, since no role is valid [correct the config first]"
		repair = "roles.coordinator.harness=claude-code"
	)
	for _, tc := range []struct{ name, roles, want string }{
		{"only a reviewer", `reviewer.harness = "agy"`, none},
		{"a reviewer that could be a subagent", `reviewer = { harness = "claude-code", model = "flash" }`, none},
		{"a reviewer that's a process", `reviewer = { harness = "agy", run_as = "process" }`, "ok reviewer: agy, its default model" + setProcess},
		{"a reviewer in a harness that can't be the coordinator's", `reviewer.harness = "fake"`, "ok reviewer: fake, "},
		{"a reviewer in a harness without subagents", `reviewer.harness = "pi"`, "ok reviewer: pi, "},
		{"a reviewer with an error", `reviewer = { harness = "agy", permissions = "x" }`, none},
		{"a builder with its own harness", `builder = { harness = "agy", run_as = "process" }`, none},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupOwn(t, "roles.profile = \"main\"\n[profiles.main.roles]\n"+tc.roles)
			for _, sets := range [][]string{nil, {repair}} {
				findings := run(sets...)
				if got := in(findings, "roles"); len(got) != 1 || !strings.HasPrefix(got[0], tc.want) {
					t.Errorf("%q: %q, want %q", sets, got, tc.want)
				}
				if got := line(t, findings, "config", "profiles.main.roles.coordinator.harness"); !strings.HasPrefix(got, "fail ") {
					t.Errorf("%q: %q", sets, in(findings, "config"))
				}
			}
		})
	}
}

func TestDefaultProfileTools(t *testing.T) {
	_, bin := setupOwn(t, mainDefault+`
[profiles.p.roles.reviewer]
harness = "fx"
[profiles.q.roles.reviewer]
harness = "agy"
`)
	for _, name := range []string{"claude", "agy", "fx"} {
		remove(t, filepath.Join(bin, name))
	}
	const agy = "fail agy: not found on PATH; needed by the reviewer [install agy 1.6.2 or later, or change "
	for _, tc := range []struct {
		tool, want string
		sets       []string
	}{
		{"claude", "fail claude: not found on PATH; needed by the coordinator [install Claude Code 2.1.357 or later, or change profiles.main.roles.coordinator.harness]", nil},
		{"agy", agy + "profiles.main.roles.reviewer.harness]", nil},
		{"agy", agy + "roles.reviewer.harness]", []string{"roles.reviewer.harness=agy"}},
		{"fx", "warn fx: not found on PATH; needed by profile p's reviewer [install fx, or change profiles.p.roles.reviewer.harness]", nil},
		// The default isn't also a set of overrides on itself.
		{"agy", "warn agy: not found on PATH; needed by profile q's reviewer [install agy 1.6.2 or later, or change profiles.q.roles.reviewer.harness]",
			[]string{"profiles.main.roles.reviewer.harness=fake"}},
		{"agy", "warn agy: not found on PATH; needed by profile main's reviewer and profile q's reviewer [install agy 1.6.2 or later, or change profiles.main.roles.reviewer.harness and profiles.q.roles.reviewer.harness]",
			[]string{"roles.profile=other", "profiles.other.roles.coordinator.harness=claude-code"}},
	} {
		if got := toolLine(t, tc.tool, tc.sets...); got != tc.want {
			t.Errorf("%s with %q: %s\nwant %s", tc.tool, tc.sets, got, tc.want)
		}
	}
}

// A task with a copy needs the harnesses of the copy, whatever the config's default is.
func TestToolsOfTasksWithACopy(t *testing.T) {
	const next = "[roles]\nprofile = \"next\"\n[profiles.next.roles.coordinator]\nharness = \"claude-code\"\n"
	e, bin := setupOwn(t, next)
	remove(t, filepath.Join(bin, "agy"))
	remove(t, filepath.Join(bin, "fx"))
	newTask(t, e, "plain", task.File{})
	if got := toolLine(t, "agy"); got != "" {
		t.Errorf("a task that follows the config: %s", got)
	}

	newTask(t, e, "old", task.File{DefaultProfile: copyOfMain()})
	const needed = "fail agy: not found on PATH; needed by task old's reviewer [install agy 1.6.2 or later]"
	if got := toolLine(t, "agy"); got != needed {
		t.Errorf("the copy's reviewer: %s", got)
	}
	if got := toolLine(t, "agy", "roles.reviewer.harness=claude-code"); got != "" {
		t.Errorf("--set overrides it: %s", got)
	}
	write(t, e.ConfigFile, "")
	if got := toolLine(t, "agy"); got != "fail agy: not found on PATH; needed by task old's reviewer [install agy 1.6.2 or later]" {
		t.Errorf("without a default profile in the config: %s", got)
	}

	// The config's reviewer isn't the task's.
	write(t, e.ConfigFile, next+"[profiles.next.roles.reviewer]\nharness = \"fx\"\n")
	if got := toolLine(t, "fx"); got != "fail fx: not found on PATH; needed by the reviewer [install fx, or change profiles.next.roles.reviewer.harness]" {
		t.Errorf("the config's reviewer: %s", got)
	}
	if got := toolLine(t, "agy"); got != needed {
		t.Errorf("another reviewer in the config: %s", got)
	}
	newTask(t, e, "old", task.File{DefaultProfile: copyOfMain(), Roles: config.RoleOverrides{"coordinator": {"harness": "claude-code"}, "reviewer": {"harness": "fake"}}})
	if got := toolLine(t, "agy"); got != "" {
		t.Errorf("--role in the task overrides the copy: %s", got)
	}
}

// What comes from a task changes with mh task roles, not in the config files.
func TestTaskWithACopyThatDoesNotFit(t *testing.T) {
	testutil.RequireGit(t)
	e, _ := setup(t, "[models]\nfast = \"flash\"\n")
	d := copyOfMain()
	d.Roles["builder"] = map[string]string{"model": "fast"}
	d.Roles["explorer"] = map[string]string{"model": "fast"}
	newTask(t, e, "a", task.File{DefaultProfile: d, Roles: config.RoleOverrides{"coordinator": {"harness": "claude-code"}, "reviewer": {"harness": "nope"}}})
	got := line(t, run(), "tasks", "task a")
	const (
		edit = " with mh task roles a --role "
		fix  = " [correct the config, or change roles.builder.model" + edit + "builder.model=<value> or models.fast with mh config edit" +
			" or roles.coordinator.harness" + edit + "coordinator.harness=<value> or roles.explorer.model" + edit + "explorer.model=<value>" +
			" or roles.reviewer.harness" + edit + "reviewer.harness=<value>]"
	)
	if !strings.HasPrefix(got, "fail task a: its roles don't fit the config: ") || !strings.HasSuffix(got, fix) {
		t.Errorf("got  %s\nwant …%s", got, fix)
	}
}

// Which roles are configured isn't known then, so doctor doesn't check mh's built-in ones instead.
func TestUnknownDefaultProfile(t *testing.T) {
	e, bin := setupOwn(t, strings.Replace(mainDefault, `profile = "main"`, `profile = "daily"`, 1))
	remove(t, filepath.Join(bin, "agy"))
	remove(t, filepath.Join(bin, "claude"))
	findings := run()
	if got := line(t, findings, "config", "roles.profile"); !strings.HasPrefix(got, `fail roles.profile: no profile named "daily"; want one of main`) {
		t.Errorf("config: %q", in(findings, "config"))
	}
	wantIn(t, findings, "roles", "warn roles: not checked, since roles.profile names no profile [correct roles.profile first]")
	if got := in(findings, "tools"); len(got) != 2 || !strings.HasPrefix(got[0], "ok git: ") || !strings.HasPrefix(got[1], "ok tmux: ") {
		t.Errorf("tools: %q", got)
	}
	if got := in(findings, "hooks"); slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, " plugin: ") && !strings.Contains(s, "global") }) {
		t.Errorf("hooks: %q", got)
	}

	// A task has what it records, but not the built-in reviewer.
	newTask(t, e, "plain", task.File{})
	if got := toolLine(t, "agy"); got != "" {
		t.Errorf("a task without a copy: %s", got)
	}
	newTask(t, e, "old", task.File{DefaultProfile: copyOfMain()})
	if got := toolLine(t, "agy"); got != "fail agy: not found on PATH; needed by task old's reviewer [install agy 1.6.2 or later]" {
		t.Errorf("a task with a copy: %s", got)
	}
	if got := toolLine(t, "claude"); got != "fail claude: not found on PATH; needed by task old's coordinator and task plain's coordinator [install Claude Code 2.1.357 or later]" {
		t.Errorf("the tasks' coordinators: %s", got)
	}
}

// The role runs on something else once the key is moved, so neither it nor any profile is ok.
func TestKeysLeftInRoles(t *testing.T) {
	const none = "roles: not checked, since no role is valid"
	for _, tc := range []struct {
		name, roles string
		want        []string // the start of each finding, after its status
	}{
		{"the reviewer's harness", `reviewer.harness = "fx"`, []string{"coordinator: ", "builder: ", "explorer: "}},
		{"the coordinator's model", `coordinator.model = "opus"`, []string{"builder: ", "explorer: ", "reviewer: "}},
		{"the coordinator's harness, which others follow", `coordinator.harness = "agy"`, []string{"reviewer: "}},
		{"every role", "coordinator.harness = \"claude-code\"\nreviewer.model = \"m\"", []string{none}},
		{"only a timeout", `builder.timeout = "1h"`, []string{"coordinator: ", "builder: ", "explorer: ", "reviewer: ", "profile main (default): ", "profile quick: "}},
		{"only a bad timeout", `reviewer.timeout = "x"`, []string{"coordinator: ", "builder: ", "explorer: "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupOwn(t, "[roles]\nprofile = \"main\"\n"+tc.roles+"\n"+strings.Replace(mainDefault, "[roles]\nprofile = \"main\"\n", "", 1)+
				"[profiles.quick.roles.coordinator]\nmodel = \"haiku\"\n")
			got := in(run(), "roles")
			if !slices.EqualFunc(got, tc.want, func(got, want string) bool {
				_, rest, _ := strings.Cut(got, " ")
				return strings.HasPrefix(rest, want)
			}) {
				t.Errorf("got %q\nwant %q", got, tc.want)
			}
		})
	}
}
