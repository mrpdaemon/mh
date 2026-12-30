package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const moreProfiles = defaultProfiles + "builder = { model = \"strongest\", effort = \"high\" }\n"

// profileSetup writes config.d/default.toml, which is the only file with profiles,
// and a task.toml for each of tasks, which are by name.
func profileSetup(t *testing.T, text string, tasks map[string]string) (dropIn string) {
	t.Helper()
	e := testutil.Env(t)
	testutil.NoProfile(t, e)
	dir := filepath.Join(e.Root, "tasks")
	writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+dir+"\"\n[models]\nstrongest = \"opus\"\n")
	dropIn = filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "default.toml")
	writeTestFile(t, dropIn, text)
	for name, roles := range tasks {
		writeTestFile(t, task.FilePath(filepath.Join(dir, name)), "schema = 3\nname = \""+name+"\"\n"+roles)
	}
	return dropIn
}

const (
	coordinatorRole = "[roles.coordinator]\nharness = \"claude-code\"\n"
	copyOfMain      = "[default_profile]\nname = \"main\"\n[default_profile.roles.coordinator]\nharness = \"claude-code\"\n"
	mainIsDefault   = "[roles]\nprofile = \"main\"\n"
)

// profileTasksFixture has tasks that record a profile, a copy, both and neither.
var profileTasksFixture = map[string]string{
	"a-both":  "profile = \"quick\"\n" + coordinatorRole + copyOfMain,
	"b-copy":  coordinatorRole + copyOfMain,
	"c-quick": "profile = \"quick\"\n" + coordinatorRole,
	"d-none":  coordinatorRole,
	"e-gone":  "profile = \"gone\"\n" + coordinatorRole + copyOfMain,
	"f-twice": "profile = \"main\"\n" + coordinatorRole + copyOfMain,
}

func TestProfileList(t *testing.T) {
	dropIn := profileSetup(t, mainIsDefault+moreProfiles, profileTasksFixture)
	code, out, errOut := run(t, "profile", "list")
	want := `main (default), 4 tasks
  coordinator  claude-code sonnet
  builder      claude-code
  explorer     claude-code
  reviewer     agy

quick, 2 tasks
  coordinator  claude-code haiku
  builder      claude-code strongest
  explorer     claude-code
  reviewer     agy

2 tasks have no copy of a default profile, and follow main
`
	if code != ExitOK || out != want || errOut != "" {
		t.Errorf("exit %d, stderr %q, stdout\n%s\nwant\n%s", code, errOut, out, want)
	}

	t.Setenv("COLUMNS", "200")
	if _, out, _ := run(t, "profile", "list"); out != want {
		t.Errorf("in 200 columns:\n%s\nwant\n%s", out, want)
	}
	t.Setenv("COLUMNS", "20")
	_, narrow, _ := run(t, "profile", "list")
	if !strings.HasPrefix(narrow, "main (default), 4 t…\n  coordinator  clau…\n") || strings.Count(narrow, "\n") != strings.Count(want, "\n") {
		t.Errorf("in 20 columns:\n%s", narrow)
	}
	for line := range strings.Lines(narrow) {
		if n := utf8.RuneCountInString(strings.TrimSuffix(line, "\n")); n > 20 {
			t.Errorf("in 20 columns: %q has %d", line, n)
		}
	}

	code, out, errOut = run(t, "profile", "list", "--json")
	var got struct {
		Default   string `json:"default"`
		Following int    `json:"tasks_following_default"`
		Profiles  []map[string]any
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != ExitOK || errOut != "" {
		t.Fatalf("--json: exit %d, stderr %q, %v\n%s", code, errOut, err, out)
	}
	if got.Default != "main" || got.Following != 2 || len(got.Profiles) != 2 {
		t.Fatalf("--json:\n%s", out)
	}
	quick := got.Profiles[1]
	roles, _ := quick["roles"].(map[string]any)
	delete(quick, "roles")
	if want := map[string]any{
		"name": "quick", "default": false, "files": []any{dropIn}, "tasks": 2.0,
		"own": map[string]any{
			"coordinator": map[string]any{"model": "haiku"}, "builder": map[string]any{"model": "strongest", "effort": "high"},
		},
	}; !reflect.DeepEqual(quick, want) {
		t.Errorf("--json: got %v\nwant %v", quick, want)
	}
	if want := map[string]any{
		"harness": "claude-code", "model": "opus", "effort": "high", "run_as": "subagent", "why": "the coordinator's harness",
		"sources": map[string]any{"model": "profile quick", "effort": "profile quick", "timeout": "default"},
	}; len(roles) != 4 || !reflect.DeepEqual(roles["builder"], want) {
		t.Errorf("--json: roles %v\nwant the builder %v", roles, want)
	}
}

func TestProfileListLongModel(t *testing.T) {
	const model = "provider=http://models.example.com:8080/v1/a-model-with-quite-a-long-name"
	profileSetup(t, mainIsDefault+defaultProfiles+"builder = { harness = \"pi\", model = \"local\" }\n[models]\nlocal = \""+model+"\"\n", nil)
	t.Setenv("COLUMNS", "80")
	code, out, errOut := run(t, "profile", "list")
	if code != ExitOK || errOut != "" || !strings.Contains(out, "\n  builder      pi local\n") || strings.Contains(out, "…") {
		t.Errorf("exit %d, stderr %q, stdout\n%s", code, errOut, out)
	}
	if _, out, _ := run(t, "profile", "list", "--json"); !strings.Contains(out, "\"model\": \""+model+"\"") {
		t.Errorf("--json:\n%s", out)
	}
}

// A profile that names the coordinator's harness shows what it would be as the
// default one. The error is there once.
func TestProfileListWithoutDefault(t *testing.T) {
	const wantErr = "mh: invalid config:\n" + noDefault
	dropIn := profileSetup(t, defaultProfiles, map[string]string{"t1": coordinatorRole})
	code, out, errOut := run(t, "profile", "list")
	want := `main, 0 tasks
  coordinator  claude-code sonnet
  builder      claude-code
  explorer     claude-code
  reviewer     agy

quick (invalid), 0 tasks
`
	if code != ExitFailure || errOut != wantErr || out != want {
		t.Errorf("exit %d, stderr %q, stdout\n%s\nwant\n%s", code, errOut, out, want)
	}
	if _, out, _ := run(t, "profile", "list", "--json"); !strings.HasPrefix(out, "{\n  \"default\": \"\",\n  \"tasks_following_default\": 0,") ||
		!strings.Contains(out, "\"error\": \""+strings.TrimSuffix(noDefault, "\n")+"\"") {
		t.Errorf("--json:\n%s", out)
	}
	if code, out, _ := run(t, "profile", "list", "--set", "roles.profile=main"); code != ExitOK || !strings.HasSuffix(out, "\n\n1 task has no copy of a default profile, and follows main\n") {
		t.Errorf("with a default profile from --set: exit %d\n%s", code, out)
	}
	code, out, errOut = run(t, "profile", "show", "quick")
	header := "profile quick\ndefined in " + dropIn + ", no active tasks record it\n\n"
	want = header + `ROLE         HARNESS  MODEL  EFFORT  RUNS AS
coordinator  -        haiku  -       -
builder      -        -      -       -
explorer     -        -      -       -
reviewer     -        -      -       -
`
	if code != ExitFailure || out != want || errOut != wantErr {
		t.Errorf("show: exit %d, stderr %q, stdout\n%s\nwant\n%s", code, errOut, out, want)
	}
	code, out, errOut = run(t, "profile", "show", "quick", "--verbose")
	if want := header + "coordinator: no harness\n  model = \"haiku\"  # profile quick\n"; code != ExitFailure || !strings.HasPrefix(out, want) || errOut != wantErr {
		t.Errorf("show --verbose: exit %d, stderr %q, stdout\n%s", code, errOut, out)
	}

	writeTestFile(t, dropIn, "")
	if code, out, errOut := run(t, "profile", "list"); code != ExitFailure || out != "no profiles are configured\n" || errOut != wantErr {
		t.Errorf("no profiles: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if _, out, _ := run(t, "profile", "list", "--json"); !strings.Contains(out, `"profiles": []`) {
		t.Errorf("no profiles: %s", out)
	}
}

func TestProfileUnreadableTask(t *testing.T) {
	profileSetup(t, mainIsDefault+defaultProfiles, map[string]string{"bad": "= x\n", "t1": coordinatorRole + copyOfMain})
	for _, args := range [][]string{{"list"}, {"show", "main"}} {
		code, out, errOut := run(t, append([]string{"profile"}, args...)...)
		if code != ExitOK || !strings.HasPrefix(errOut, "mh: warning: task bad isn't counted: reading ") || strings.Count(errOut, "\n") != 1 {
			t.Errorf("%q: exit %d, stderr %q", args, code, errOut)
		}
		if !strings.Contains(out, "main (default), 1 task\n") && !strings.Contains(out, ", 1 active task records it\n") {
			t.Errorf("%q:\n%s", args, out)
		}
	}
}

func TestProfileShow(t *testing.T) {
	dropIn := profileSetup(t, mainIsDefault+moreProfiles, profileTasksFixture)
	header := "profile quick, on top of the default profile main\ndefined in " + dropIn + ", 2 active tasks record it\n\n"
	code, out, errOut := run(t, "profile", "show", "quick")
	want := header + `ROLE         HARNESS       MODEL      EFFORT   RUNS AS
coordinator  claude-code*  haiku      low*     -
builder      claude-code*  strongest  high     subagent
explorer     claude-code*  -          -        subagent
reviewer     agy*          -          medium*  process, auto

* from the default profile main
`
	if code != ExitOK || out != want || errOut != "" {
		t.Errorf("exit %d, stderr %q, stdout\n%s\nwant\n%s", code, errOut, out, want)
	}

	code, out, errOut = run(t, "profile", "show", "quick", "--verbose")
	want = header + `coordinator: claude-code, model haiku, effort low
  harness = "claude-code"  # profile main
  model = "haiku"  # profile quick
  effort = "low"  # profile main
builder: claude-code, model opus (alias strongest), effort high, as a subagent (the coordinator's harness)
  model = "strongest"  # profile quick
  effort = "high"  # profile quick
  timeout = "2h"  # default
explorer: claude-code, the coordinator's model, as a subagent (the coordinator's harness)
  model = ""  # default for claude-code
  timeout = "30m"  # default
reviewer: agy, its default model, effort medium, as a separate process (another harness than the coordinator's), with auto permissions
  harness = "agy"  # profile main
  model = ""  # default for agy
  effort = "medium"  # profile main
  timeout = "30m"  # default
`
	if code != ExitOK || out != want || errOut != "" {
		t.Errorf("--verbose: exit %d, stderr %q, stdout\n%s\nwant\n%s", code, errOut, out, want)
	}

	_, out, _ = run(t, "profile", "show", "main")
	want = "profile main, the default profile\ndefined in " + dropIn + ", 4 active tasks record it\n\n" +
		`ROLE         HARNESS      MODEL   EFFORT  RUNS AS
coordinator  claude-code  sonnet  low     -
builder      claude-code  -       -       subagent
explorer     claude-code  -       -       subagent
reviewer     agy          -       medium  process, auto
`
	if out != want {
		t.Errorf("the default profile:\n%s\nwant\n%s", out, want)
	}
	withoutDefault := []string{"profile", "show", "main", "--set", "roles.profile=", "--set", "roles.reviewer.model=pro"}
	code, out, _ = run(t, withoutDefault...)
	want = "profile main\ndefined in " + dropIn + ", 4 active tasks record it\n\n" +
		`ROLE         HARNESS      MODEL   EFFORT  RUNS AS
coordinator  claude-code  sonnet  low     -
builder      claude-code  -       -       subagent
explorer     claude-code  -       -       subagent
reviewer     agy          pro*    medium  process, auto

* from --set
`
	if code != ExitFailure || out != want {
		t.Errorf("without a default profile: exit %d\n%s\nwant\n%s", code, out, want)
	}
	if _, out, _ = run(t, append(withoutDefault, "--verbose")...); !strings.Contains(out, "  model = \"pro\"  # --set\n") {
		t.Errorf("without a default profile, --verbose:\n%s", out)
	}
	code, out, _ = run(t, "profile", "show", "new", "--set", "profiles.new.roles.builder.model=sonnet")
	if code != ExitOK || !strings.Contains(out, "\ndefined in MH_SET or --set, no active tasks record it\n") {
		t.Errorf("from --set: exit %d\n%s", code, out)
	}

	_, list, _ := run(t, "profile", "list", "--json")
	for name, isDefault := range map[string]bool{"main": true, "quick": false} {
		var all struct{ Profiles []map[string]any }
		var got map[string]any
		_, out, _ := run(t, "profile", "show", name, "--json")
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(list), &all); err != nil {
			t.Fatal(err)
		}
		want := all.Profiles[0]
		if !isDefault {
			want = all.Profiles[1]
		}
		want["default_profile"] = "main"
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s --json: got %v\nwant %v", name, got, want)
		}
		if _, verbose, _ := run(t, "profile", "show", name, "--json", "--verbose"); verbose != out {
			t.Errorf("%s --json --verbose:\n%s\nwant\n%s", name, verbose, out)
		}
	}
}

func TestProfileShowMarks(t *testing.T) {
	const (
		all = "coordinator = { harness = \"claude-code\", model = \"haiku\", effort = \"high\" }\n" +
			"builder = { harness = \"claude-code\", model = \"sonnet\", effort = \"low\", run_as = \"process\", permissions = \"auto\" }\n" +
			"explorer = { harness = \"claude-code\", model = \"haiku\", effort = \"low\" }\n" +
			"reviewer = { harness = \"agy\", model = \"pro\", effort = \"medium\" }\n"
		header = "ROLE         HARNESS      MODEL   EFFORT  RUNS AS\n"
	)
	dropIn := profileSetup(t, mainIsDefault+"[profiles.main.roles]\n"+all+"[profiles.all.roles]\n"+all+"[profiles.some.roles]\nreviewer = { effort = \"low\" }\n", nil)
	for _, tc := range []struct {
		name, profile string
		args          []string
		want          string
	}{
		{"every value is its own", "all", nil, header +
			"coordinator  claude-code  haiku   high    -\n" +
			"builder      claude-code  sonnet  low     process, auto\n" +
			"explorer     claude-code  haiku   low     subagent\n" +
			"reviewer     agy          pro     medium  process, auto\n"},
		{"the run mode and the permissions", "all", []string{"--set", "roles.builder.permissions=full", "--set", "roles.explorer.run_as=subagent"}, header +
			"coordinator  claude-code  haiku   high    -\n" +
			"builder      claude-code  sonnet  low     process, full*\n" +
			"explorer     claude-code  haiku   low     subagent*\n" +
			"reviewer     agy          pro     medium  process, auto\n" +
			"\n* from --set\n"},
		{"two sources", "some", []string{"--set", "roles.explorer.model=sonnet"}, "" +
			"ROLE         HARNESS       MODEL    EFFORT  RUNS AS\n" +
			"coordinator  claude-code*  haiku*   high*   -\n" +
			"builder      claude-code*  sonnet*  low*    process*, auto*\n" +
			"explorer     claude-code*  sonnet*  low*    subagent\n" +
			"reviewer     agy*          pro*     low     process, auto\n" +
			"\n* from the default profile main or --set; --verbose shows which\n"},
	} {
		code, out, errOut := run(t, append([]string{"profile", "show", tc.profile}, tc.args...)...)
		_, table, _ := strings.Cut(out, "\n\n")
		if code != ExitOK || errOut != "" || table != tc.want {
			t.Errorf("%s: exit %d, stderr %q, table\n%s\nwant\n%s", tc.name, code, errOut, table, tc.want)
		}
	}

	// Only the harness's arguments decide what this process may do.
	plain := []string{"--set", "harnesses.plain.headless.argv=[\"plain\"]", "--set", "harnesses.plain.headless.prompt_via=stdin", "--set", "harnesses.plain.headless.output.format=text"}
	if code, out, errOut := run(t, append([]string{"profile", "show", "some", "--set", "roles.explorer.harness=plain"}, plain...)...); code != ExitOK || !strings.Contains(out, "\nexplorer     plain*        haiku*   low*    process\n") {
		t.Errorf("without permissions: exit %d, stderr %q, stdout\n%s", code, errOut, out)
	}

	t.Setenv("MH_SET", "roles.coordinator.effort=max")
	_, out, _ := run(t, "profile", "show", "some", "--set", "roles.explorer.model=sonnet")
	if want := "\n* from the default profile main, MH_SET or --set; --verbose shows which\n"; !strings.HasSuffix(out, want) {
		t.Errorf("three sources:\n%s\nwant %q", out, want)
	}
	t.Setenv("MH_SET", "")

	// The files' own [roles.<role>] are an error, and no source of a value.
	const moved = "[roles.builder]\nmodel = \"sonnet\"\neffort = \"low\"\n[profiles.some.roles]\n"
	for _, tc := range []struct{ text, builder, end string }{
		{mainIsDefault + defaultProfiles + moved + "reviewer = { effort = \"medium\" }\n", "claude-code*  -        -       subagent", "\n\n* from the default profile main\n"},
		{moved + "coordinator = { harness = \"claude-code\" }\n", "claude-code  -      -       subagent", "\nreviewer     claude-code  -      -       subagent\n"},
	} {
		writeTestFile(t, dropIn, tc.text)
		if code, out, _ := run(t, "profile", "show", "some"); code != ExitFailure || !strings.Contains(out, "\nbuilder      "+tc.builder+"\n") || !strings.HasSuffix(out, tc.end) {
			t.Errorf("roles in a config file: exit %d\n%s\nwant the builder %q and the end %q", code, out, tc.builder, tc.end)
		}
	}
}

// An alias can stand for a long ID, which only --verbose and --json print.
func TestRolesTableAlias(t *testing.T) {
	const model = "provider=http://models.example.com:8080/v1/a-model-with-quite-a-long-name"
	profileSetup(t, mainIsDefault+defaultProfiles+"builder = { harness = \"pi\", model = \"local\" }\n[models]\nlocal = \""+model+"\"\n",
		map[string]string{"t1": "profile = \"quick\"\n" + coordinatorRole + "[roles.builder]\nharness = \"pi\"\nmodel = \"local\"\n" + copyOfMain})
	t.Setenv("COLUMNS", "80")
	for _, args := range [][]string{{"profile", "show", "quick"}, {"task", "roles", "t1"}} {
		code, out, errOut := run(t, args...)
		if code != ExitOK || errOut != "" || !strings.Contains(out, "\nbuilder      pi ") || !strings.Contains(out, " local ") || strings.Contains(out, "example.com") {
			t.Errorf("%q: exit %d, stderr %q, stdout\n%s", args, code, errOut, out)
		}
		if _, out, _ := run(t, append(args, "--verbose")...); !strings.Contains(out, "\nbuilder: pi, model "+model+" (alias local), ") {
			t.Errorf("%q --verbose:\n%s", args, out)
		}
		if _, out, _ := run(t, append(args, "--json")...); !strings.Contains(out, "\"model\": \""+model+"\"") {
			t.Errorf("%q --json:\n%s", args, out)
		}
	}
}

func TestRolesTableWidth(t *testing.T) {
	const roles = "coordinator = { harness = \"fx\", model = \"provider/a-model-of-33-characters\", effort = \"high\" }\n" +
		"reviewer = { harness = \"agy\", model = \"a-model\", effort = \"high\" }\n"
	profileSetup(t, mainIsDefault+"[profiles.main.roles]\n"+roles+"[profiles.quick.roles]\nbuilder = { effort = \"high\" }\n",
		map[string]string{"old": "[roles.coordinator]\nharness = \"fx\"\n"})
	for _, args := range [][]string{{"profile", "show", "main"}, {"profile", "show", "quick"}, {"task", "roles", "old"}} {
		table := func(columns string) string {
			t.Helper()
			t.Setenv("COLUMNS", columns)
			code, out, errOut := run(t, args...)
			if code != ExitOK || errOut != "" {
				t.Fatalf("%q: exit %d, stderr %q", args, code, errOut)
			}
			_, out, _ = strings.Cut(out, "\n\n")
			out, _, _ = strings.Cut(out, "\n\n")
			return out
		}
		widest := func(s string) (n int) {
			for line := range strings.Lines(s) {
				n = max(n, utf8.RuneCountInString(strings.TrimSuffix(line, "\n")))
			}
			return n
		}
		whole := table("")
		if !strings.Contains(whole, "process, auto") || strings.Contains(whole, "…") {
			t.Errorf("%q, without a width:\n%s", args, whole)
		}
		if at80 := table("80"); at80 != whole || widest(at80) > 80 {
			t.Errorf("%q, in 80 columns:\n%s", args, at80)
		}
		if at70 := table("70"); widest(at70) != 70 || !strings.Contains(at70, "  pro") || !strings.Contains(at70, "…") {
			t.Errorf("%q, in 70 columns:\n%s", args, at70)
		}
	}
}

// What show prints is what a new task gets.
func TestProfileShowMatchesNewTask(t *testing.T) {
	e, _ := taskSetup(t)
	setDefaultProfile(t, e.ConfigFile, "main")
	for _, name := range []string{"main", "quick"} {
		if code, _, errOut := run(t, "task", "new", "on-"+name, "--repos", "app", "--no-run", "--profile", name); code != ExitOK {
			t.Fatal(errOut)
		}
		describe := func(after string, args ...string) (lines []string) {
			_, out, _ := run(t, args...)
			for line := range strings.Lines(out) {
				for _, role := range config.RoleNames {
					if strings.HasPrefix(line, role+after) {
						// A mark says where a value is from, and can widen its column.
						lines = append(lines, strings.Join(strings.Fields(strings.ReplaceAll(line, "*", "")), " "))
					}
				}
			}
			return lines
		}
		for _, form := range []struct{ after, flag string }{{" ", "--verbose=false"}, {": ", "--verbose"}} {
			got := describe(form.after, "profile", "show", name, form.flag)
			want := describe(form.after, "task", "roles", "on-"+name, form.flag)
			if len(got) != 4 || !reflect.DeepEqual(got, want) {
				t.Errorf("%s, %s: show has\n%q\nand the task\n%q", name, form.flag, got, want)
			}
		}
	}
}

func TestProfileInvalid(t *testing.T) {
	const badQuick = mainIsDefault + defaultProfiles + "reviewer = { harness = \"gone\" }\n"
	dropIn := profileSetup(t, "", nil)
	gone := "profiles.quick.roles.reviewer.harness (from " + dropIn + "): no harness named \"gone\"\n"
	moved := "roles.builder.model (from " + dropIn + "): is set in profiles now; move it to profiles.main.roles.builder.model\n"
	for _, tc := range []struct {
		name, config string
		args         []string
		invalid      string // names of the profiles, with spaces around
		want         string
	}{
		{"one", badQuick, nil, " quick ", "invalid config:\n" + gone},
		{"an unknown role", mainIsDefault + defaultProfiles + "planner = { model = \"opus\" }\n", nil, " quick ",
			"invalid config:\nprofiles.quick.roles.planner (from " + dropIn + "): unknown role; want one of builder, coordinator, explorer, reviewer\n"},
		{"the default one", mainIsDefault + "[profiles.main.roles]\nreviewer = { harness = \"agy\" }\n" + "[profiles.quick.roles]\ncoordinator = { harness = \"agy\" }\n", nil, " main ",
			"invalid config:\nprofiles.main.roles.coordinator.harness (from " + dropIn + "): must be set, since main is the default profile (roles.profile)\n"},
		{"keys outside of it", mainIsDefault + defaultProfiles + "[roles.builder]\nmodel = \"sonnet\"\n", nil, " ", "invalid config:\n" + moved},
		{"no such default", "[roles]\nprofile = \"nope\"\n" + defaultProfiles, nil, " quick ",
			"invalid config:\nroles.profile (from " + dropIn + "): no profile named \"nope\"; want one of main, quick\n"},
		{"the roles", "[roles.builder]\nrun_as = \"x\"\n" + defaultProfiles, nil, " quick ",
			"invalid config:\nroles.builder.run_as (from " + dropIn + "): \"x\" must be one of subagent, process\n" + noDefault},
		{"something else", mainIsDefault + defaultProfiles, []string{"--set", "tracker.kind=jira"}, " ",
			"invalid config:\ntracker.kind (from --set): \"jira\" must be one of none, linear, github\n"},
		{"repaired only for the roles", badQuick, []string{"--set", "roles.reviewer.harness=agy"}, " quick ", "invalid config:\n" + gone},
		{"only with --set", mainIsDefault + defaultProfiles + "builder = { harness = \"claude-code\", run_as = \"subagent\" }\n",
			[]string{"--set", "roles.coordinator.harness=agy", "--set", "roles.explorer.run_as=process", "--set", "roles.explorer.harness=agy", "--set", "roles.builder.model=", "--set", "roles.coordinator.model="}, " quick ",
			"profile quick is invalid:\n" +
				"profiles.quick: the builder can't be a subagent, since it runs in \"claude-code\" and the coordinator in \"agy\" (roles.builder.harness = \"claude-code\" from profile quick; roles.builder.run_as = \"subagent\" from profile quick; roles.coordinator.harness = \"agy\" from --set)\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeTestFile(t, dropIn, tc.config)
			code, out, errOut := run(t, append([]string{"profile", "list"}, tc.args...)...)
			if code != ExitFailure || errOut != "mh: "+tc.want {
				t.Errorf("list: exit %d, stderr\n%s\nwant\nmh: %s", code, errOut, tc.want)
			}
			_, asJSON, _ := run(t, append([]string{"profile", "list", "--json"}, tc.args...)...)
			var list struct{ Profiles []map[string]any }
			if err := json.Unmarshal([]byte(asJSON), &list); err != nil {
				t.Fatal(err)
			}
			blocks := strings.Split(strings.TrimSuffix(out, "\n"), "\n\n")
			if len(blocks) != 2 {
				t.Fatalf("list: want 2 blocks in\n%s", out)
			}
			for i, name := range []string{"main", "quick"} {
				invalid := strings.Contains(tc.invalid, " "+name+" ")
				p := list.Profiles[i]
				header, roles := name, 4
				switch isDefault := p["default"] == true; {
				case isDefault && invalid:
					header += " (default, invalid)"
				case isDefault:
					header += " (default)"
				case invalid:
					header += " (invalid)"
				}
				if invalid {
					roles = 0
				}
				if lines := strings.Split(blocks[i], "\n"); lines[0] != header+", 0 tasks" || len(lines) != 1+roles {
					t.Errorf("list: want %q and %d roles in\n%s", header, roles, blocks[i])
				}
				if (p["error"] != nil) != invalid || (p["roles"] == nil) != invalid {
					t.Errorf("list --json: invalid should be %t in %v", invalid, p)
				}
				code, out, errOut := run(t, append([]string{"profile", "show", name}, tc.args...)...)
				fails := invalid || strings.HasPrefix(tc.want, "invalid config:")
				if !strings.HasPrefix(out, "profile "+name) || !strings.Contains(out, "\n\nROLE ") || !strings.Contains(out, "\nreviewer ") || (code == ExitFailure) != fails || fails && errOut != "mh: "+tc.want {
					t.Errorf("show %s: exit %d, stderr\n%s\nstdout\n%s", name, code, errOut, out)
				}
			}
		})
	}
}

// Every error that makes a profile invalid is on stderr once, and in the JSON.
func TestProfileInvalidReasons(t *testing.T) {
	dropIn := profileSetup(t, "", nil)
	const (
		badReviewer = "reviewer = { harness = \"gone\" }\n"
		subagent    = "builder = { harness = \"claude-code\", run_as = \"subagent\" }\n"
		quickIs     = "profile quick is invalid:\n"
		lacking     = mainIsDefault + "[profiles.main.roles]\nreviewer = { harness = \"agy\" }\n[profiles.quick.roles]\ncoordinator = { model = \"haiku\" }\n"
	)
	var (
		goneAt    = func(key, source string) string { return key + " (from " + source + "): no harness named \"gone\"\n" }
		quickGone = goneAt("profiles.quick.roles.reviewer.harness", dropIn)
		empty     = "roles.coordinator.harness (from --set): \"\" can't run the coordinator; interactive harnesses: " + strings.Join(config.InteractiveHarnesses(), ", ") + "\n"
		missing   = "profiles.main.roles.coordinator.harness (from " + dropIn + "): must be set, since main is the default profile (roles.profile)\n"
		noMain    = "roles.profile (from " + dropIn + "): no profile named \"nope\"; want one of main, quick\n"
		timeout   = "roles.builder.timeout (from " + dropIn + "): \"x\" is not a positive duration such as 30m\n"
		moved     = "roles.builder.model (from " + dropIn + "): is set in profiles now; move it to profiles.main.roles.builder.model\n"
		cantBe    = "the builder can't be a subagent, since it runs in \"claude-code\" and the coordinator in \"agy\" (roles.builder.harness = \"claude-code\" from profile %; roles.builder.run_as = \"subagent\" from profile %; roles.coordinator.harness = \"agy\" from --set)\n"
		inAgy     = []string{"--set", "roles.coordinator.harness=agy", "--set", "roles.coordinator.model=", "--set", "roles.builder.model=", "--set", "roles.explorer.model="}
	)
	for _, tc := range []struct {
		name, config string
		args         []string
		stderr       string // after "invalid config:"
		main, quick  string // their errors in the JSON, or empty
	}{
		{"no harness from --set", mainIsDefault + defaultProfiles, []string{"--set", "roles.coordinator.harness="}, empty, empty, empty},
		{"a bad harness from --set", mainIsDefault + defaultProfiles + "reviewer = { harness = \"agy\" }\n", []string{"--set", "roles.reviewer.harness=gone"},
			goneAt("roles.reviewer.harness", "--set"), goneAt("roles.reviewer.harness", "--set"), goneAt("roles.reviewer.harness", "--set")},
		{"a moved key and --set", mainIsDefault + defaultProfiles + subagent + "[roles.builder]\nmodel = \"sonnet\"\n", inAgy,
			moved + quickIs + "profiles.quick: " + strings.ReplaceAll(cantBe, "%", "quick"), "", "profiles.quick: " + strings.ReplaceAll(cantBe, "%", "quick")},
		{"a bad timeout", mainIsDefault + defaultProfiles + badReviewer + "[roles.builder]\ntimeout = \"x\"\n", nil, timeout + quickIs + quickGone, "", quickGone},
		{"no such default", "[roles]\nprofile = \"nope\"\n" + defaultProfiles + badReviewer, nil, noMain + quickIs + quickGone, "", quickGone + noMain},
		{"the default one too", lacking + badReviewer, nil, missing + quickIs + quickGone, missing, quickGone + missing},
		{"only the default one", lacking, nil, missing, missing, missing},
		{"only the default one, with a harness from --set", lacking, []string{"--set", "roles.coordinator.harness=claude-code"}, missing, missing, ""},
		{"what it inherits", mainIsDefault + strings.Replace(defaultProfiles, "\"agy\"", "\"gone\"", 1), nil,
			goneAt("profiles.main.roles.reviewer.harness", dropIn), goneAt("profiles.main.roles.reviewer.harness", dropIn), goneAt("profiles.main.roles.reviewer.harness", dropIn)},
		{"settings that it inherits", mainIsDefault + strings.Replace(defaultProfiles, "[profiles.quick", subagent+"[profiles.quick", 1), inAgy,
			"roles.builder: " + strings.ReplaceAll(strings.TrimPrefix(cantBe, "the builder "), "%", "main"),
			"profiles.main: " + strings.ReplaceAll(cantBe, "%", "main"), "profiles.quick: " + strings.ReplaceAll(cantBe, "%", "main")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeTestFile(t, dropIn, tc.config)
			for _, asJSON := range []bool{false, true} {
				args := append([]string{"profile", "list"}, tc.args...)
				if asJSON {
					args = append(args, "--json")
				}
				code, out, errOut := run(t, args...)
				if code != ExitFailure || errOut != "mh: invalid config:\n"+tc.stderr {
					t.Errorf("%q: exit %d, stderr\n%s\nwant\nmh: invalid config:\n%s", args, code, errOut, tc.stderr)
				}
				if !asJSON {
					continue
				}
				var list struct{ Profiles []struct{ Error string } }
				if err := json.Unmarshal([]byte(out), &list); err != nil {
					t.Fatal(err)
				}
				for i, want := range []string{tc.main, tc.quick} {
					if got := list.Profiles[i].Error; got != strings.TrimSuffix(want, "\n") {
						t.Errorf("error %d is\n%s\nwant\n%s", i, got, want)
					}
				}
			}
			if _, _, errOut := run(t, append([]string{"profile", "show", "quick"}, tc.args...)...); errOut != "mh: invalid config:\n"+tc.stderr {
				t.Errorf("show quick: stderr\n%s\nwant\nmh: invalid config:\n%s", errOut, tc.stderr)
			}
			if code, _, errOut := run(t, append([]string{"profile", "show", "quick", "--verbose"}, tc.args...)...); code != ExitFailure || errOut != "mh: invalid config:\n"+tc.stderr {
				t.Errorf("show quick --verbose: exit %d, stderr\n%s\nwant\nmh: invalid config:\n%s", code, errOut, tc.stderr)
			}
		})
	}
}

func TestProfileDefault(t *testing.T) {
	dropIn := profileSetup(t, mainIsDefault+defaultProfiles, nil)
	check := func(name string, wantCode int, wantOut, wantErr string, args ...string) {
		t.Helper()
		if code, out, errOut := run(t, append([]string{"profile", "default"}, args...)...); code != wantCode || out != wantOut || errOut != wantErr {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", name, code, out, errOut)
		}
	}
	check("a default profile", ExitOK, "main\n", "")
	check("from --set", ExitOK, "quick\n", "", "--set", "roles.profile=quick", "--set", "profiles.quick.roles.coordinator.harness=agy")
	writeTestFile(t, dropIn, defaultProfiles)
	check("none", ExitFailure, "", "mh: invalid config:\n"+noDefault)
	check("an unknown one", ExitFailure, "", "mh: invalid config:\nroles.profile (from --set): no profile named \"nope\"; want one of main, quick\n", "--set", "roles.profile=nope")
}

func TestProfileErrors(t *testing.T) {
	dropIn := profileSetup(t, mainIsDefault+defaultProfiles, nil)
	for _, args := range [][]string{{"show"}, {"show", "main", "quick"}, {"list", "main"}, {"nope"},
		{"new"}, {"new", "x"}, {"new", "x", "--from", ""}, {"new", "x", "--role", "builder"}, {"new", "x", "--role", "bulder.model=opus"}, {"new", "x", "y", "--from", "main"},
		{"new", "x", "--builder", ""}, {"new", "x", "--from", "main", "--builder", ",,"}, {"new", "x", "--builder", "agy,a,b,c"}, {"set", "main", "--builder", ""},
		{"set", "main"}, {"set", "--unset", "builder"}, {"set", "main", "--role", "builder.mdl=opus"},
		{"set", "main", "--unset", ""}, {"set", "main", "--unset", "a.b.c"}, {"set", "main", "--unset", "builder.model=opus"}, {"set", "main", "--unset", "builder", "--set", "x"},
		{"rm"}, {"rm", "main", "quick"}, {"rm", "main", "--set", "x"},
		{"default", "main", "quick"}, {"default", ""}, {"default", "main", "--set", "x"}} {
		if code, out, errOut := run(t, append([]string{"profile"}, args...)...); code != ExitUsage || out != "" {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
	}
	if b, err := os.ReadFile(dropIn); err != nil || string(b) != mainIsDefault+defaultProfiles {
		t.Errorf("the config changed: %q, %v", b, err)
	}
	for _, args := range [][]string{{"show", "nope"}, {"show", "nope", "--json"}} {
		code, out, errOut := run(t, append([]string{"profile"}, args...)...)
		if code != ExitFailure || out != "" || errOut != "mh: no profile named \"nope\"; want one of main, quick\n" {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
	}
	if err := os.Remove(dropIn); err != nil {
		t.Fatal(err)
	}
	if _, _, errOut := run(t, "profile", "show", "nope"); errOut != "mh: invalid config:\n"+noDefault+"no profile named \"nope\"; none are configured\n" {
		t.Errorf("without profiles: stderr %q", errOut)
	}
}

func TestProfileCompletion(t *testing.T) {
	profileSetup(t, defaultProfiles, nil)
	for _, args := range [][]string{{"show", ""}, {"set", ""}, {"rm", ""}, {"default", ""}, {"new", "x", "--from", ""}} {
		if _, out, _ := run(t, append([]string{"__complete", "profile"}, args...)...); !strings.HasPrefix(out, "main\nquick\n:4\n") {
			t.Errorf("%q: %q", args, out)
		}
	}
	for _, args := range [][]string{{"show", "main", ""}, {"set", "main", ""}, {"rm", "main", ""}, {"default", "main", ""}, {"new", ""}} {
		if _, out, _ := run(t, append([]string{"__complete", "profile"}, args...)...); !strings.HasPrefix(out, ":4\n") {
			t.Errorf("%q: %q", args, out)
		}
	}
}

// profileChange runs a command that changes profiles and checks what it prints.
func profileChange(t *testing.T, wantCode int, wantOut, wantErr string, args ...string) {
	t.Helper()
	code, out, errOut := run(t, append([]string{"profile"}, args...)...)
	if code != wantCode || out != wantOut || errOut != wantErr {
		t.Errorf("%q: exit %d, stdout\n%s\nstderr\n%s\nwant exit %d, stdout\n%s\nstderr\n%s", args, code, out, errOut, wantCode, wantOut, wantErr)
	}
}

func wantFile(t *testing.T, path, want string) {
	t.Helper()
	if b, err := os.ReadFile(path); err != nil || string(b) != want {
		t.Errorf("%s has\n%s\n(%v), want\n%s", path, b, err, want)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestProfileNew(t *testing.T) {
	dropIn := profileSetup(t, mainIsDefault+moreProfiles, nil)
	configFile := filepath.Join(filepath.Dir(filepath.Dir(dropIn)), "config.toml")
	b, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	created := func(name string) string {
		return "created profile " + name + " in " + configFile + "\nTo use it: mh task new <name> --profile " + name + "\n"
	}

	profileChange(t, ExitOK, created("fast"), "", "new", "fast", "--role", "reviewer.harness=claude-code", "--role", "coordinator.effort=medium", "--role", "coordinator.model=sonnet")
	text += "\n[profiles.fast.roles]\ncoordinator = { model = \"sonnet\", effort = \"medium\" }\nreviewer = { harness = \"claude-code\" }\n"
	wantFile(t, configFile, text)

	profileChange(t, ExitOK, created("copy"), "", "new", "copy", "--from", "quick")
	text += "\n[profiles.copy.roles]\ncoordinator = { model = \"haiku\" }\nbuilder = { model = \"strongest\", effort = \"high\" }\n"
	wantFile(t, configFile, text)

	// The copied model is for the old harness. What MH_SET and --set say isn't copied.
	t.Setenv("MH_SET", "profiles.quick.roles.explorer.model=sonnet")
	profileChange(t, ExitOK, created("moved"), "", "new", "moved", "--from", "quick", "--role", "builder.harness=agy", "--set", "profiles.quick.roles.coordinator.model=opus")
	text += "\n[profiles.moved.roles]\ncoordinator = { model = \"haiku\" }\nbuilder = { harness = \"agy\", effort = \"high\" }\n"
	wantFile(t, configFile, text)

	profileChange(t, ExitFailure, "", "mh: profile \"quick\" already exists, in "+dropIn+"; change it with mh profile set (nothing was changed)\n", "new", "quick", "--from", "main")
	profileChange(t, ExitFailure, "", "mh: invalid profile name \"a.b\"; use letters, digits, '-' and '_' (nothing was changed)\n", "new", "a.b", "--from", "main")
	profileChange(t, ExitFailure, "", "mh: no profile named \"nope\"; want one of copy, fast, main, moved, quick (nothing was changed)\n", "new", "x", "--from", "nope")
	profileChange(t, ExitFailure, "", "mh: with this change, the config is invalid (nothing was changed):\nprofiles.x.roles.builder.harness (from "+configFile+"): no harness named \"gone\"\n", "new", "x", "--role", "builder.harness=gone")
	wantFile(t, configFile, text)
	wantFile(t, dropIn, mainIsDefault+moreProfiles)

	t.Setenv("MH_SET", "profiles.env.roles.builder.model=opus")
	profileChange(t, ExitOK, created("env"), "mh: warning: MH_SET also sets profiles.env.roles.builder.model and overrides the config files\n", "new", "env", "--role", "builder.model=sonnet")
}

func TestProfileSet(t *testing.T) {
	dropIn := profileSetup(t, mainIsDefault+moreProfiles, profileTasksFixture)
	configFile := filepath.Join(filepath.Dir(filepath.Dir(dropIn)), "config.toml")
	changed := func(name string) string { return "changed profile " + name + " in " + dropIn + "\n" }
	const (
		quickTasks = "2 active tasks record quick and keep what they were created with. To move one: mh task roles <task> --profile quick\n"
		mainTasks  = "4 active tasks record main and keep what they were created with. To move one: mh task roles <task> --profile main\n"
	)
	replace := func(old, repl string) string { return mainIsDefault + strings.Replace(moreProfiles, old, repl, 1) }

	profileChange(t, ExitOK, changed("quick")+quickTasks, "", "set", "quick", "--role", "coordinator.model=opus", "--role", "coordinator.effort=low")
	wantFile(t, dropIn, replace("{ model = \"haiku\" }", "{ model = \"opus\", effort = \"low\" }"))
	profileChange(t, ExitOK, "profile quick already has these values\n", "mh: note: profile quick doesn't set builder.harness\nmh: note: profile quick doesn't set reviewer\n",
		"set", "quick", "--role", "coordinator.model=opus", "--unset", "reviewer", "--unset", "builder.harness")
	profileChange(t, ExitOK, changed("quick")+quickTasks, "", "set", "quick", "--role", "coordinator.model=haiku", "--unset", "coordinator")
	wantFile(t, dropIn, mainIsDefault+moreProfiles)

	// A role as a whole and one of its keys, in any order, are the whole role.
	for _, args := range [][]string{{"--unset", "builder", "--unset", "builder.model"}, {"--unset", "builder.model", "--unset", "builder"}} {
		profileChange(t, ExitOK, changed("quick")+quickTasks, "", append([]string{"set", "quick"}, args...)...)
		wantFile(t, dropIn, mainIsDefault+defaultProfiles)
		writeTestFile(t, dropIn, mainIsDefault+moreProfiles)
	}

	// Tasks without a copy follow the default profile.
	profileChange(t, ExitOK, changed("main")+mainTasks+"2 tasks have no copy of a default profile and follow the config, so they change now: c-quick, d-none\n", "",
		"set", "main", "--role", "reviewer.effort=high")
	wantFile(t, dropIn, replace("\"medium\"", "\"high\""))

	profileChange(t, ExitFailure, "", "mh: with this change, the config is invalid (nothing was changed):\nprofiles.main.roles.coordinator.harness (from "+dropIn+"): must be set, since main is the default profile (roles.profile)\n",
		"set", "main", "--unset", "coordinator.harness")
	profileChange(t, ExitFailure, "", "mh: no profile named \"nope\"; want one of main, quick (nothing was changed)\n", "set", "nope", "--unset", "builder")
	wantFile(t, dropIn, replace("\"medium\"", "\"high\""))

	// A profile in two files, and a misspelled key.
	writeTestFile(t, dropIn, mainIsDefault+defaultProfiles+"builder = { mdl = \"opus\" }\n")
	b, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, configFile, string(b)+"[profiles.quick.roles]\nbuilder = { mdl = \"opus\", effort = \"low\" }\n")
	profileChange(t, ExitOK, "changed profile quick in "+configFile+"\n"+changed("quick")+quickTasks, "", "set", "quick", "--unset", "builder.mdl")
	wantFile(t, configFile, string(b)+"[profiles.quick.roles]\nbuilder = { effort = \"low\" }\n")
	wantFile(t, dropIn, mainIsDefault+defaultProfiles)
}

// The same profile, with the flags per role and with --role.
func TestProfileNewPerRoleFlags(t *testing.T) {
	const local = "llama-server=http://127.0.0.1:8080/small"
	for _, tc := range []struct {
		name        string
		short, long []string
		want        string
	}{
		{"all roles",
			[]string{"--coordinator", "claude-code,opus[1m],high", "--builder", "pi," + local, "--explorer", ",sonnet", "--reviewer", "agy,,high"},
			[]string{"--role", "coordinator.harness=claude-code", "--role", "coordinator.model=opus[1m]", "--role", "coordinator.effort=high",
				"--role", "builder.harness=pi", "--role", "builder.model=" + local, "--role", "explorer.model=sonnet",
				"--role", "reviewer.harness=agy", "--role", "reviewer.effort=high"},
			"coordinator = { harness = \"claude-code\", model = \"opus[1m]\", effort = \"high\" }\nbuilder = { harness = \"pi\", model = \"" + local + "\" }\n" +
				"explorer = { model = \"sonnet\" }\nreviewer = { harness = \"agy\", effort = \"high\" }\n"},
		{"a moved role loses the copied model",
			[]string{"--from", "quick", "--builder", "agy"},
			[]string{"--from", "quick", "--role", "builder.harness=agy"},
			"coordinator = { model = \"haiku\" }\nbuilder = { harness = \"agy\", effort = \"high\" }\n"},
		{"a moved role with a model",
			[]string{"--from", "quick", "--builder", "agy,pro"},
			[]string{"--from", "quick", "--role", "builder.harness=agy", "--role", "builder.model=pro"},
			"coordinator = { model = \"haiku\" }\nbuilder = { harness = \"agy\", model = \"pro\", effort = \"high\" }\n"},
		{"--role after the other flag",
			[]string{"--builder", ",opus,low", "--role", "builder.model=sonnet"},
			[]string{"--role", "builder.effort=low", "--role", "builder.model=sonnet"},
			"builder = { model = \"sonnet\", effort = \"low\" }\n"},
		{"--role before the other flag",
			[]string{"--role", "builder.model=", "--role", "builder.run_as=process", "--builder", ",opus,low"},
			[]string{"--role", "builder.effort=low", "--role", "builder.model=", "--role", "builder.run_as=process"},
			"builder = { model = \"\", effort = \"low\", run_as = \"process\" }\n"},
		{"the last one of a role's flag wins",
			[]string{"--builder", "agy,pro,high", "--builder", ",opus"},
			[]string{"--role", "builder.model=opus"},
			"builder = { model = \"opus\" }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, flags := range [][]string{tc.short, tc.long} {
				dropIn := profileSetup(t, mainIsDefault+moreProfiles, nil)
				configFile := filepath.Join(filepath.Dir(filepath.Dir(dropIn)), "config.toml")
				before := readTestFile(t, configFile)
				profileChange(t, ExitOK, "created profile x in "+configFile+"\nTo use it: mh task new <name> --profile x\n", "", append([]string{"new", "x"}, flags...)...)
				wantFile(t, configFile, before+"\n[profiles.x.roles]\n"+tc.want)
				wantFile(t, dropIn, mainIsDefault+moreProfiles)
			}
		})
	}
}

func TestProfilePerRoleFlagErrors(t *testing.T) {
	dropIn := profileSetup(t, mainIsDefault+moreProfiles, nil)
	configFile := filepath.Join(filepath.Dir(filepath.Dir(dropIn)), "config.toml")
	before := readTestFile(t, configFile)
	const (
		want    = "want <harness>[,<model>[,<effort>]]"
		invalid = "mh: with this change, the config is invalid (nothing was changed):\n"
	)
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"new", "x"}, ExitUsage, "mh: a new profile needs --coordinator, --builder, --explorer, --reviewer, --role or --from; without them mh asks, which needs a terminal\n"},
		{[]string{"set", "quick"}, ExitUsage, "mh: nothing to change; use --coordinator, --builder, --explorer, --reviewer, --role or --unset\n"},
		{[]string{"new", "x", "--coordinator", "a,b,c,d"}, ExitUsage, "mh: --coordinator \"a,b,c,d\": " + want + "; a model with a comma needs --role\n"},
		{[]string{"set", "quick", "--unset", "builder", "--reviewer", ","}, ExitUsage, "mh: --reviewer \",\": " + want + ", with at least one of them\n"},
		{[]string{"new", "x", "--builder", "gone,opus"}, ExitFailure, invalid + "profiles.x.roles.builder.harness (from " + configFile + "): no harness named \"gone\"\n"},
		{[]string{"new", "x", "--reviewer", "claude-code,no-such-model"}, ExitFailure, invalid + "profiles.x: the reviewer can't be a subagent, since its model \"no-such-model\" "},
		{[]string{"set", "quick", "--reviewer", "claude-code,no-such-model"}, ExitFailure, invalid + "profiles.quick: the reviewer can't be a subagent, since its model \"no-such-model\" "},
	} {
		code, out, errOut := run(t, append([]string{"profile"}, tc.args...)...)
		if code != tc.code || out != "" || !strings.HasPrefix(errOut, tc.want) {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", tc.args, code, out, errOut)
		}
		wantFile(t, configFile, before)
		wantFile(t, dropIn, mainIsDefault+moreProfiles)
	}
}

func TestProfileSetPerRoleFlags(t *testing.T) {
	dropIn := profileSetup(t, mainIsDefault+moreProfiles, nil)
	set := func(builder string, args ...string) {
		t.Helper()
		writeTestFile(t, dropIn, mainIsDefault+moreProfiles)
		profileChange(t, ExitOK, "changed profile quick in "+dropIn+"\nExisting tasks keep what they were created with. To move one: mh task roles <task> --profile quick\n", "",
			append([]string{"set", "quick"}, args...)...)
		wantFile(t, dropIn, mainIsDefault+defaultProfiles+"builder = { "+builder+" }\n")
	}
	set(`model = "strongest", effort = "low"`, "--builder", ",,low")
	set(`model = "strongest", effort = "high", harness = "agy"`, "--builder", "agy")
	set(`model = "sonnet", effort = "low"`, "--role", "builder.model=sonnet", "--builder", ",opus,low")
	set(`effort = "high", harness = "agy"`, "--builder", "agy", "--unset", "builder.model")
	set(`harness = "agy"`, "--builder", "agy", "--unset", "builder")
}

func TestProfileSetTaskNotes(t *testing.T) {
	const always = " To move one: mh task roles <task> --profile quick\n"
	dropIn := profileSetup(t, mainIsDefault+defaultProfiles, map[string]string{"t1": "profile = \"quick\"\n" + coordinatorRole})
	changed := "changed profile quick in " + dropIn + "\n"
	profileChange(t, ExitOK, changed+"1 active task records quick and keeps what it was created with."+always, "", "set", "quick", "--role", "coordinator.effort=low")

	dropIn = profileSetup(t, mainIsDefault+defaultProfiles, map[string]string{"bad": "= x\n"})
	changed = "changed profile quick in " + dropIn + "\n"
	code, out, errOut := run(t, "profile", "set", "quick", "--role", "coordinator.effort=low")
	if code != ExitOK || out != changed+"Existing tasks keep what they were created with."+always || !strings.HasPrefix(errOut, "mh: warning: task bad isn't counted: ") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	// The files are changed by then, so these are only warnings.
	file := filepath.Join(filepath.Dir(dropIn), "file")
	writeTestFile(t, file, "")
	code, out, errOut = run(t, "profile", "set", "quick", "--role", "coordinator.effort=high", "--set", "paths.tasks_dir="+filepath.Join(file, "tasks"))
	if code != ExitOK || !strings.HasPrefix(out, changed+"Existing tasks keep ") || !strings.Contains(errOut, "mh: warning: the active tasks weren't checked: ") {
		t.Errorf("a bad tasks folder: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, out, errOut = run(t, "profile", "set", "quick", "--role", "coordinator.effort=low", "--set", "roles.profile=nope")
	if code != ExitOK || !strings.HasPrefix(out, changed) || !strings.Contains(errOut, "mh: warning: invalid config:\nroles.profile (from --set): no profile named \"nope\"") {
		t.Errorf("a bad --set: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

// Without a default profile, a task can't use any yet.
func TestProfileChangesWithoutDefault(t *testing.T) {
	dropIn := profileSetup(t, defaultProfiles, map[string]string{"t1": "profile = \"quick\"\n" + coordinatorRole})
	configFile := filepath.Join(filepath.Dir(filepath.Dir(dropIn)), "config.toml")
	const next = "The config has no default profile yet. To make it this one: mh profile default "
	profileChange(t, ExitOK, "created profile new in "+configFile+"\n"+next+"new\n", "", "new", "new", "--from", "main")
	profileChange(t, ExitOK, "changed profile quick in "+dropIn+"\n"+next+"quick\n", "", "set", "quick", "--role", "coordinator.effort=low")
	profileChange(t, ExitOK, "removed profile quick from "+dropIn+"\n1 active task records it and keeps running on what it recorded: t1\n", "", "rm", "quick")
}

func TestProfileRm(t *testing.T) {
	dropIn := profileSetup(t, mainIsDefault+defaultProfiles, profileTasksFixture)
	configFile := filepath.Join(filepath.Dir(filepath.Dir(dropIn)), "config.toml")
	b, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, configFile, string(b)+"\n[profiles.quick.roles]\nbuilder = { effort = \"low\" }\n\n[profiles.unused.roles]\nbuilder = { effort = \"low\" }\n")

	profileChange(t, ExitFailure, "", "mh: main is the default profile; make another one the default first, with mh profile default <name> (nothing was changed)\n", "rm", "main")
	profileChange(t, ExitFailure, "", "mh: no profile named \"nope\"; want one of main, quick, unused (nothing was changed)\n", "rm", "nope")
	profileChange(t, ExitOK, "removed profile quick from "+configFile+"\nremoved profile quick from "+dropIn+"\n2 active tasks record it and keep running on what they recorded: a-both, c-quick\n", "", "rm", "quick")
	profileChange(t, ExitOK, "removed profile unused from "+configFile+"\n", "", "rm", "unused")
	wantFile(t, configFile, string(b))
	wantFile(t, dropIn, mainIsDefault+strings.Split(defaultProfiles, "[profiles.quick")[0])

	writeTestFile(t, dropIn, mainIsDefault+defaultProfiles+"[profiles.gone.roles]\n")
	profileChange(t, ExitOK, "removed profile gone from "+dropIn+"\n1 active task records it and keeps running on what it recorded: e-gone\n", "", "rm", "gone")

	// MH_SET still names it.
	t.Setenv("MH_SET", "roles.profile=quick")
	code, out, errOut := run(t, "profile", "rm", "quick")
	if code != ExitOK || !strings.HasPrefix(out, "removed profile quick from "+dropIn+"\n2 active tasks ") || errOut != "mh: warning: invalid config:\nroles.profile (from MH_SET): no profile named \"quick\"; want one of main\n" {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

// An empty name, or one with spaces around it, never stands for a profile.
func TestProfileNameSpaces(t *testing.T) {
	dropIn := profileSetup(t, mainIsDefault+defaultProfiles, nil)
	configFile := filepath.Join(filepath.Dir(filepath.Dir(dropIn)), "config.toml")
	b, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "   ", " main ", "quick\n"} {
		unknown := fmt.Sprintf("mh: no profile named %q; want one of main, quick", name)
		for _, tc := range []struct {
			args []string
			code int
			want string
		}{
			{[]string{"show", name}, ExitFailure, unknown},
			{[]string{"new", name, "--from", "main"}, ExitFailure, fmt.Sprintf("mh: invalid profile name %q; ", name)},
			{[]string{"new", "x", "--from", name}, ExitFailure, unknown},
			{[]string{"set", name, "--role", "builder.effort=low"}, ExitFailure, unknown},
			{[]string{"rm", name}, ExitFailure, unknown},
			{[]string{"default", name}, ExitUsage, fmt.Sprintf("mh: invalid profile name %q: ", name)},
		} {
			if name == "" && tc.args[0] == "new" && tc.args[1] == "x" {
				tc.code, tc.want = ExitUsage, "mh: --from needs a profile name\n"
			}
			code, out, errOut := run(t, append([]string{"profile"}, tc.args...)...)
			if code != tc.code || out != "" || !strings.HasPrefix(errOut, tc.want) {
				t.Errorf("%q: exit %d, stdout %q, stderr %q", tc.args, code, out, errOut)
			}
		}
	}
	wantFile(t, configFile, string(b))
	wantFile(t, dropIn, mainIsDefault+defaultProfiles)
}

func TestProfileChangeDefault(t *testing.T) {
	const other = "[profiles.other.roles]\ncoordinator = { harness = \"agy\" }\n"
	tasks := map[string]string{"t1": coordinatorRole + copyOfMain}
	for _, name := range []string{"n1", "n2", "n3", "n4", "n5", "n6", "n7"} {
		tasks[name] = coordinatorRole
	}
	dropIn := profileSetup(t, mainIsDefault+defaultProfiles+other, tasks)
	configFile := filepath.Join(filepath.Dir(filepath.Dir(dropIn)), "config.toml")
	const follow = "7 tasks have no copy of a default profile and follow the config, so they change now: n1, n2, n3, n4, n5 and 2 more\n"

	profileChange(t, ExitOK, "the default profile is now other (roles.profile in "+dropIn+")\nExisting tasks keep what they were created with. To move one: mh task roles <task> --profile other\n"+follow, "", "default", "other")
	wantFile(t, dropIn, strings.Replace(mainIsDefault, "main", "other", 1)+defaultProfiles+other)
	profileChange(t, ExitOK, "other is already the default profile\n", "", "default", "other")
	profileChange(t, ExitOK, "the default profile is now main (roles.profile in "+dropIn+")\n1 active task records main and keeps what it was created with. To move one: mh task roles <task> --profile main\n"+follow, "", "default", "main")

	refused := func(name, errs string) {
		t.Helper()
		before, err := os.ReadFile(dropIn)
		if err != nil {
			t.Fatal(err)
		}
		profileChange(t, ExitFailure, "", "mh: can't make "+name+" the default profile (nothing was changed):\n"+errs, "default", name)
		wantFile(t, dropIn, string(before))
	}
	refused("nope", "roles.profile (from "+dropIn+"): no profile named \"nope\"; want one of main, other, quick\n")
	refused("quick", "profiles.quick.roles.coordinator.harness (from "+dropIn+"): must be set, since quick is the default profile (roles.profile)\n")
	const subagent = "[profiles.sub.roles]\nbuilder = { harness = \"claude-code\", run_as = \"subagent\" }\n"
	writeTestFile(t, dropIn, mainIsDefault+defaultProfiles+other+subagent)
	refused("other", "profiles.sub: the builder can't be a subagent, since it runs in \"claude-code\" and the coordinator in \"agy\" (roles.builder.harness = \"claude-code\" from profile sub; roles.builder.run_as = \"subagent\" from profile sub; roles.coordinator.harness = \"agy\" from profile other)\n")

	// Without a default profile, so that keys in [roles.<role>] are still fine.
	b, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}
	const keys = "[roles.builder]\nmodel = \"sonnet\"\neffort = \"low\"\n"
	writeTestFile(t, dropIn, defaultProfiles+keys)
	moved := "roles.builder.%s (from " + dropIn + "): is set in profiles now; move it to profiles.main.roles.builder.%[1]s\n"
	refused("main", strings.ReplaceAll(strings.ReplaceAll(moved, "%[1]s", "model"), "%s", "model")+strings.ReplaceAll(strings.ReplaceAll(moved, "%[1]s", "effort"), "%s", "effort"))
	wantFile(t, configFile, string(b))

	// No file sets the key yet, so it goes to config.toml.
	writeTestFile(t, dropIn, defaultProfiles)
	t.Setenv("MH_SET", "roles.profile=main")
	code, out, errOut := run(t, "profile", "default", "main")
	if code != ExitOK || !strings.HasPrefix(out, "the default profile is now main (roles.profile in "+configFile+")\n") || errOut != "mh: warning: MH_SET also sets roles.profile and overrides "+configFile+"\n" {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}

	// The file names a profile that doesn't exist.
	t.Setenv("MH_SET", "")
	writeTestFile(t, dropIn, strings.Replace(mainIsDefault, "main", "nope", 1)+defaultProfiles)
	profileChange(t, ExitFailure, "nope is already the default profile\n", "mh: invalid config:\nroles.profile (from "+dropIn+"): no profile named \"nope\"; want one of main, quick\n", "default", "nope")
}
