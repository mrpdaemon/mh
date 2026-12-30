package cli

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const defaultProfiles = `
[profiles.main.roles]
coordinator = { harness = "claude-code", model = "sonnet", effort = "low" }
reviewer    = { harness = "agy", effort = "medium" }
[profiles.quick.roles]
coordinator = { model = "haiku" }
`

// noDefault is the error about a config where nothing sets roles.profile.
const noDefault = "roles.profile: the config has no default profile; run mh init to create one\n"

// dropCopy makes a task one from an older mh, which records no default profile.
func dropCopy(t *testing.T, tasks, name string) {
	t.Helper()
	err := task.Update(filepath.Join(tasks, name), func(f *task.File) error { f.DefaultProfile = nil; return nil })
	if err != nil {
		t.Fatal(err)
	}
}

// setDefaultProfile makes a profile the config's default, or none if name is empty.
func setDefaultProfile(t *testing.T, configFile, name string) {
	t.Helper()
	writeTestFile(t, filepath.Join(filepath.Dir(configFile), "config.d", "default.toml"), defaultProfiles+"[roles]\nprofile = \""+name+"\"\n")
}

func TestTaskRolesDefaultProfile(t *testing.T) {
	e, tasks := taskSetup(t)
	ok := func(args ...string) string {
		t.Helper()
		code, out, errOut := run(t, args...)
		if code != ExitOK || errOut != "" {
			t.Fatalf("%q: exit %d, stderr %q", args, code, errOut)
		}
		return out
	}
	firstLine := func(args ...string) string {
		t.Helper()
		line, _, _ := strings.Cut(ok(append([]string{"task", "roles"}, args...)...), "\n")
		return line
	}
	setDefaultProfile(t, e.ConfigFile, "main")
	ok("task", "new", "old", "--repos", "app", "--no-run")
	dropCopy(t, tasks, "old")
	ok("task", "new", "t1", "--repos", "app", "--no-run")
	ok("task", "roles", "t1", "--role", "builder.effort=high")
	const (
		subagent = ", as a subagent (the coordinator's harness)\n"
		process  = ", as a separate process (another harness than the coordinator's), with auto permissions\n"
	)
	table := `task t1, no profile, default profile main

ROLE         HARNESS      MODEL   EFFORT  RUNS AS
coordinator  claude-code  sonnet  low     -
builder      claude-code  -       high    subagent
explorer     claude-code  -       -       subagent
reviewer     agy          -       medium  process, auto
`
	if out := ok("task", "roles", "t1"); out != table {
		t.Errorf("got\n%s\nwant\n%s", out, table)
	}
	want := "task t1, no profile, default profile main\n\n" +
		"coordinator: claude-code, model sonnet, effort low\n" +
		"  harness = \"claude-code\"  # task t1\n" +
		"  model = \"sonnet\"  # task t1, from profile main\n" +
		"  effort = \"low\"  # task t1, from profile main\n" +
		"builder: claude-code, the coordinator's model, effort high" + subagent +
		"  model = \"\"  # default for claude-code\n" +
		"  effort = \"high\"  # task t1\n" +
		"  timeout = \"2h\"  # default\n" +
		"explorer: claude-code, the coordinator's model" + subagent +
		"  model = \"\"  # default for claude-code\n" +
		"  timeout = \"30m\"  # default\n" +
		"reviewer: agy, its default model, effort medium" + process +
		"  harness = \"agy\"  # task t1, from profile main\n" +
		"  model = \"\"  # default for agy\n" +
		"  effort = \"medium\"  # task t1, from profile main\n" +
		"  timeout = \"30m\"  # default\n"
	if out := ok("task", "roles", "t1", "--verbose"); out != want {
		t.Errorf("--verbose: got\n%s\nwant\n%s", out, want)
	}

	// A task without a copy follows the config's.
	oldTable := `task old, no profile, no default profile recorded

ROLE         HARNESS      MODEL    EFFORT   RUNS AS
coordinator  claude-code  sonnet*  low*     -
builder      claude-code  -        -        subagent
explorer     claude-code  -        -        subagent
reviewer     agy*         -        medium*  process, auto

* from the config's default profile main
`
	if out := ok("task", "roles", "old"); out != oldTable {
		t.Errorf("without a copy: got\n%s\nwant\n%s", out, oldTable)
	}
	out := ok("task", "roles", "old", "--verbose")
	for _, want := range []string{"task old, no profile, no default profile recorded\n", "  model = \"sonnet\"  # profile main\n", "  harness = \"agy\"  # profile main\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("without a copy: no %q in\n%s", want, out)
		}
	}

	type roles = config.RoleOverrides
	show := func(name string) (taskRolesJSON, string) {
		t.Helper()
		var got taskRolesJSON
		out := ok("task", "roles", name, "--json")
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatal(err)
		}
		return got, out
	}
	got, _ := show("t1")
	wantCopy := &task.DefaultProfile{Name: "main", Roles: roles{
		"coordinator": {"harness": "claude-code", "model": "sonnet", "effort": "low"}, "reviewer": {"harness": "agy", "effort": "medium"},
	}}
	if got.Profile != "" || !reflect.DeepEqual(got.DefaultProfile, wantCopy) ||
		!reflect.DeepEqual(got.Recorded, roles{"coordinator": {"harness": "claude-code"}, "builder": {"effort": "high"}}) {
		t.Errorf("--json: %+v, copy %+v", got, got.DefaultProfile)
	}
	if s := got.Roles["reviewer"].Sources; s["harness"] != "task t1, from profile main" || s["model"] != "default for agy" {
		t.Errorf("--json: the reviewer's sources are %v", s)
	}
	got, out = show("old")
	if s := got.Roles["coordinator"].Sources; s["model"] != "profile main" || strings.Contains(out, `"default_profile"`) {
		t.Errorf("--json without a copy:\n%s", out)
	}

	// The copy stays when the config changes, and a change prints it too.
	setDefaultProfile(t, e.ConfigFile, "")
	for flag, want := range map[string]string{"--verbose=false": table, "--verbose": want} {
		if code, out, errOut := run(t, "task", "roles", "t1", flag); code != ExitFailure || out != want || !strings.Contains(errOut, "run mh init") {
			t.Errorf("after the config dropped it, %s: exit %d, stderr %q, stdout\n%s", flag, code, errOut, out)
		}
	}
	setDefaultProfile(t, e.ConfigFile, "main")
	changed := ok("task", "roles", "old", "--profile", "quick", "--json")
	if got, out := show("old"); changed != out || got.Profile != "quick" || !reflect.DeepEqual(got.DefaultProfile, wantCopy) {
		t.Errorf("a change printed\n%s\nand then\n%s", changed, out)
	}
	if got := firstLine("old"); got != "task old, profile quick, default profile main" {
		t.Errorf("with a profile: %s", got)
	}
}

func TestTaskStatusDefaultProfile(t *testing.T) {
	e, tasks := taskSetup(t)
	newTask := func(name string, args ...string) {
		t.Helper()
		if code, _, errOut := run(t, append([]string{"task", "new", name, "--repos", "app", "--no-run"}, args...)...); code != ExitOK {
			t.Fatal(errOut)
		}
	}
	setDefaultProfile(t, e.ConfigFile, "main")
	newTask("a-old", "--profile", "quick")
	newTask("b-none")
	dropCopy(t, tasks, "a-old")
	dropCopy(t, tasks, "b-none")
	newTask("c-main")
	newTask("d-quick", "--profile", "quick")

	want := []struct{ name, row, profile, defaultProfile string }{
		{"a-old", "profile:      quick\n", "quick", ""},
		{"b-none", "", "", ""},
		{"c-main", "profile:      none, default profile main\n", "", "main"},
		{"d-quick", "profile:      quick, default profile main\n", "quick", "main"},
	}
	type info struct {
		Name           string
		Profile        *string
		DefaultProfile *string `json:"default_profile"`
	}
	check := func(what string, got info, name, profile, defaultProfile string) {
		t.Helper()
		same := func(got *string, want string) bool {
			return (got == nil) == (want == "") && (got == nil || *got == want)
		}
		if got.Name != name || !same(got.Profile, profile) || !same(got.DefaultProfile, defaultProfile) {
			t.Errorf("%s: %+v, want %s, %q and %q", what, got, name, profile, defaultProfile)
		}
	}
	_, out, _ := run(t, "task", "list", "--json")
	var list []info
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) != len(want) {
		t.Fatalf("list --json: %v\n%s", err, out)
	}
	for i, tc := range want {
		check("list", list[i], tc.name, tc.profile, tc.defaultProfile)
		_, out, _ := run(t, "task", "show", tc.name, "--json")
		var got info
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatal(err)
		}
		check("show", got, tc.name, tc.profile, tc.defaultProfile)
		if _, out, _ := run(t, "task", "status", tc.name); !strings.Contains(out, tc.row) || (tc.row == "") == strings.Contains(out, "profile:") {
			t.Errorf("%s: no %q in\n%s", tc.name, tc.row, out)
		}
	}
}

// A task's own error doesn't hide the config's, which can be the cause.
func TestTaskWithBrokenDefaultProfile(t *testing.T) {
	e, tasks := taskSetup(t)
	testutil.NoProfile(t, e)
	const (
		head    = "schema = 2\nname = \"t1\"\n[roles.coordinator]\nharness = \"claude-code\"\n"
		badTask = head + "[roles.reviewer]\nharness = \"gone\"\n"
		broken  = "[profiles.main.roles]\nreviewer.harness = \"agy\"\n"
		main    = "[roles]\nprofile = \"main\"\n"
	)
	taskFile := task.FilePath(filepath.Join(tasks, "t1"))
	dropIn := filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "default.toml")
	var (
		missing    = "profiles.main.roles.coordinator.harness (from " + dropIn + "): must be set, since main is the default profile (roles.profile)\n"
		tracker    = "tracker.kind (from --set): \"jira\" must be one of none, linear, github\n"
		inTask     = "invalid config with the roles in " + taskFile + ":\n"
		gone       = "roles.reviewer.harness (from task t1): no harness named \"gone\"\n"
		jira       = []string{"--set", "tracker.kind=jira"}
		badProfile = "[profiles.other.roles]\nbuilder.run_as = \"x\"\n"
	)
	for _, tc := range []struct {
		name, task, config string
		args               []string
		want               string
	}{
		{"only the config's", head, main + broken, nil, "invalid config:\n" + missing},
		{"both", badTask, main + broken, nil, "invalid config:\n" + missing + inTask + gone},
		{"one that both have", badTask, main + broken, jira, "invalid config:\n" + missing + inTask + tracker + gone},
		{"nothing but what the task's repeats", badTask, main + "[profiles.main.roles]\ncoordinator.harness = \"claude-code\"\n", jira, inTask + tracker + gone},
		{"an unknown default profile", badTask, "[roles]\nprofile = \"nope\"\n" + broken, nil,
			"invalid config:\nroles.profile (from " + dropIn + "): no profile named \"nope\"; want one of main\n" + inTask + gone},
		{"no default profile", badTask, badProfile, jira, "invalid config:\n" + noDefault + inTask + tracker + gone},
	} {
		writeTestFile(t, taskFile, tc.task)
		writeTestFile(t, dropIn, tc.config)
		for _, cmd := range [][]string{{"task", "roles", "t1"}, {"task", "roles", "t1", "--json"}, {"config", "show", "--task", "t1"}} {
			code, out, errOut := run(t, append(cmd, tc.args...)...)
			if code != ExitFailure || !strings.Contains(out, "claude-code") || errOut != "mh: "+tc.want {
				t.Errorf("%s, %q: exit %d, stderr\n%s\nwant\nmh: %s\nstdout\n%s", tc.name, cmd, code, errOut, tc.want, out)
			}
		}
	}
}

// Only what repairs a config, or doesn't need one, runs without a default profile.
// The rest fails with the same error, which names mh init.
func TestCommandsWithoutDefaultProfile(t *testing.T) {
	e, tasks := taskSetup(t)
	if code, _, errOut := run(t, "task", "new", "t1", "--repos", "app", "--no-run"); code != ExitOK {
		t.Fatal(errOut)
	}
	testutil.NoProfile(t, e)
	before := testutil.Tree(t, tasks)
	for _, args := range [][]string{
		{"task", "list"}, {"task", "status", "t1"}, {"task", "new", "t2", "--no-run"}, {"task", "run", "t1"}, {"role", "coordinator"}, {"repo", "list"}, {"up"},
	} {
		if code, out, errOut := run(t, args...); code != ExitFailure || out != "" || errOut != "mh: invalid config:\n"+noDefault {
			t.Errorf("%q: exit %d, stderr %q, stdout\n%s", args, code, errOut, out)
		}
	}
	if after := testutil.Tree(t, tasks); !reflect.DeepEqual(before, after) {
		t.Errorf("the tasks folder changed: %v", after)
	}

	if code, out, errOut := run(t, "config", "show"); code != ExitFailure || !strings.Contains(out, "\n[roles.builder]\ntimeout = \"2h\"") || errOut != "mh: invalid config:\n"+noDefault {
		t.Errorf("config show: exit %d, stderr %q, stdout\n%s", code, errOut, out)
	}
	if code, out, _ := run(t, "doctor"); code != ExitFailure || !strings.Contains(out, "run mh init to create one") || strings.Contains(out, "can't run the coordinator") {
		t.Errorf("doctor: exit %d\n%s", code, out)
	}
	for _, args := range [][]string{
		{"version"}, {"config", "set", "tracker.kind", "linear"},
		{"profile", "new", "main", "--role", "coordinator.harness=claude-code"}, {"profile", "set", "main", "--role", "builder.effort=low"}, {"profile", "default", "main"},
		{"task", "list"},
	} {
		if code, _, errOut := run(t, args...); code != ExitOK || errOut != "" {
			t.Errorf("%q: exit %d, stderr %q", args, code, errOut)
		}
	}
}
