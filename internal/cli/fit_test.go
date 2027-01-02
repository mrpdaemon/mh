package cli

import (
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// Each command that doesn't fit a survey or a review, or is for a role that it lacks, refuses
// before it changes anything, however it finds the task.
func TestCommandsByType(t *testing.T) {
	tasks := typeSetup(t)
	newReview(t, "rev")
	outside, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"sur", "rev"} {
		dir := filepath.Join(tasks, name)
		testutil.Git(t, tasks, "init", "--quiet", filepath.Join(dir, "app")) // for mh repo init
		writeTestFile(t, filepath.Join(dir, "notes", "brief.md"), "Look at it.\n")
	}

	refuses := func(name, fits, cwd, env, command string, args ...string) {
		t.Helper()
		t.Chdir(cwd)
		t.Setenv("MH_TASK", env)
		before := testutil.Tree(t, tasks)
		argv := append(strings.Fields(command)[1:], args...)
		typ := map[string]string{"dev": "development", "sur": "survey", "rev": "review"}[name]
		want := "mh: " + command + " is for " + fits + " tasks; " + name + " is a " + typ + " task\n"
		if code, stdout, errOut := run(t, argv...); code != ExitFailure || stdout != "" || errOut != want {
			t.Errorf("%q in %s: exit %d, stderr %q, want %q, stdout:\n%s", argv, cwd, code, errOut, want, stdout)
		}
		if !maps.Equal(testutil.Tree(t, tasks), before) {
			t.Errorf("%q changed something", argv)
		}
	}
	const dev, devSurvey, devReview = "development", "development and survey", "development and review"
	both := []string{"sur", "rev"}
	covered := map[string][]string{}
	for _, tc := range []struct {
		command string
		names   []string // the tasks that it doesn't fit
		fits    string
		args    []string // after the task
	}{
		{"mh task land", both, dev, []string{"--repo", "app", "--approved", "0123456789"}},
		{"mh task preview", both, dev, nil},
		{"mh task add-worktree", both, dev, []string{"app", "--name", "x"}},
		{"mh task rm-worktree", both, dev, []string{"app-x"}},
		{"mh task add-branch", both, dev, []string{"app", "--name", "x"}},
		{"mh task sync", both, dev, nil},
		{"mh task tracker", []string{"rev"}, devSurvey, nil},
		{"mh review refresh", []string{"dev", "sur"}, "review", nil},
	} {
		for _, name := range tc.names {
			covered[name] = append(covered[name], tc.command)
			dir := filepath.Join(tasks, name)
			refuses(name, tc.fits, outside, "", tc.command, append([]string{name}, tc.args...)...)
			refuses(name, tc.fits, dir, "", tc.command, tc.args...)
			refuses(name, tc.fits, dir, "dev", tc.command, tc.args...)
			refuses(name, tc.fits, outside, name, tc.command, tc.args...)
		}
	}
	for _, name := range both {
		covered[name] = append(covered[name], "mh task add-repo", "mh task new", "mh repo init")
		refuses(name, dev, outside, "", "mh task add-repo", name, "app")
		refuses(name, dev, outside, "", "mh task new", name, "--repos", "app", "--issue", "acme/widgets#1", "--no-run")
		refuses(name, dev, outside, "", "mh task new", name) // before it asks for the repos
		refuses(name, dev, filepath.Join(tasks, name, "app"), "", "mh repo init")
	}
	covered["rev"] = append(covered["rev"], "mh task add-issue")
	refuses("rev", devSurvey, outside, "", "mh task add-issue", "rev", "acme/widgets#1")
	for _, name := range []string{"dev", "sur"} {
		covered[name] = append(covered[name], "mh review add")
		refuses(name, "review", filepath.Join(tasks, name), "", "mh review add", "acme/app#1")
	}
	survey, _ := tasktype.Get("survey")
	for name, typ := range map[string]*tasktype.Type{"dev": tasktype.Development, "sur": survey, "rev": tasktype.Review} {
		for _, c := range typ.Excludes {
			if !slices.Contains(covered[name], c) {
				t.Errorf("%s has no test in %s", c, name)
			}
		}
	}

	for _, tc := range []struct{ name, role, fits string }{{"sur", "builder", dev}, {"sur", "reviewer", devReview}, {"rev", "builder", dev}} {
		dir := filepath.Join(tasks, tc.name)
		brief, out := filepath.Join(dir, "notes", "brief.md"), filepath.Join(dir, "notes", "out.md")
		command := "mh role " + tc.role
		refuses(tc.name, tc.fits, outside, "", command, "--task", tc.name)
		refuses(tc.name, tc.fits, outside, "", command, "--task", tc.name, "--sections")
		refuses(tc.name, tc.fits, dir, "", command)
		refuses(tc.name, tc.fits, outside, tc.name, command)
		args := []string{"--brief", brief, "--out", out}
		if tc.role == "reviewer" {
			refuses(tc.name, tc.fits, outside, "", "mh agent begin reviewer", args...)
			refuses(tc.name, tc.fits, outside, "", "mh agent finish", "--out", out, "--review", "01234567")
		} else {
			args = append(args, "--worktree", filepath.Join(dir, "app"))
		}
		refuses(tc.name, tc.fits, outside, "", "mh agent run "+tc.role, args...)
	}

	t.Chdir(outside)
	t.Setenv("MH_TASK", "")
	for _, args := range [][]string{
		{"task", "preview", "dev"}, {"task", "sync", "dev"}, {"role", "builder", "--task", "dev"}, {"role", "builder"},
		{"role", "explorer", "--task", "sur"}, {"role", "task-summary", "--task", "sur"}, {"task", "status", "sur"},
		{"role", "explorer", "--task", "rev"}, {"role", "reviewer", "--task", "rev"}, {"role", "task-summary", "--task", "rev"}, {"task", "status", "rev"},
	} {
		if code, _, errOut := run(t, args...); code != ExitOK || strings.Contains(errOut, " is for ") {
			t.Errorf("%q: exit %d, stderr %q", args, code, errOut)
		}
	}
}

func TestTaskRolesByType(t *testing.T) {
	tasks := typeSetup(t)
	dir := filepath.Join(tasks, "sur")
	const table = `task sur, no profile, default profile test

ROLE         HARNESS      MODEL      EFFORT  RUNS AS
coordinator  claude-code  strongest  high    -
explorer     claude-code  strongest  -       subagent
`
	if code, out, errOut := run(t, "task", "roles", "sur"); code != ExitOK || out != table || errOut != "" {
		t.Errorf("exit %d, stderr %q\n%s\nwant\n%s", code, errOut, out, table)
	}
	if _, out, _ := run(t, "task", "roles", "sur", "--verbose"); !strings.Contains(out, "\nexplorer: ") || strings.Contains(out, "\nbuilder: ") || strings.Contains(out, "\nreviewer: ") {
		t.Errorf("--verbose:\n%s", out)
	}
	var s struct{ Roles map[string]any }
	_, out, _ := run(t, "task", "roles", "sur", "--json")
	if err := json.Unmarshal([]byte(out), &s); err != nil || !slices.Equal(slices.Sorted(maps.Keys(s.Roles)), []string{"coordinator", "explorer"}) {
		t.Errorf("--json: %v\n%s", err, out)
	}

	before := testutil.Tree(t, dir)
	for _, tc := range []struct {
		role string
		args []string
	}{
		{"builder", []string{"roles", "--builder", "claude-code,sonnet"}},
		{"builder", []string{"roles", "--role", "builder.model=sonnet", "--explorer", ",haiku"}},
		{"reviewer", []string{"roles", "--reset", "reviewer"}},
		{"reviewer", []string{"roles", "--reset", "reviewer", "--json"}},
		{"builder", []string{"run", "--builder", ",sonnet"}},
	} {
		want := "mh: sur is a survey task, which has no " + tc.role + "; its roles are coordinator, explorer\n"
		if code, out, errOut := run(t, append([]string{"task"}, append(tc.args, "sur")...)...); code != ExitUsage || out != "" || !strings.HasPrefix(errOut, want) {
			t.Errorf("%q: exit %d, stderr %q, want %q\n%s", tc.args, code, errOut, want, out)
		}
	}
	if !maps.Equal(testutil.Tree(t, dir), before) {
		t.Error("the refusals changed something")
	}
	if code, out, errOut := run(t, "task", "roles", "sur", "--explorer", ",haiku"); code != ExitOK || !strings.HasPrefix(out, "explorer: ") {
		t.Errorf("the explorer's: exit %d, stderr %q\n%s", code, errOut, out)
	}
}

// What's recorded for a role that the type lacks is in nobody's way, since no flag can change it.
func TestBrokenRoleThatTheTypeLacks(t *testing.T) {
	tasks := typeSetup(t)
	const broken = "[roles.coordinator]\nharness = \"claude-code\"\n[roles.builder]\nharness = \"gone\"\n"
	writeTestFile(t, filepath.Join(tasks, "sur", ".mh", "task.toml"), "schema = 5\ntype = \"survey\"\nname = \"sur\"\n"+broken)
	writeTestFile(t, filepath.Join(tasks, "dev", ".mh", "task.toml"), "schema = 5\nname = \"dev\"\n"+broken)
	for _, args := range [][]string{
		{"task", "roles"}, {"role", "coordinator", "--task"}, {"role", "explorer", "--task"}, {"config", "show", "--task"},
		{"task", "roles", "--coordinator", "agy"},
	} {
		if code, _, errOut := run(t, append(args, "sur")...); code != ExitOK || strings.Contains(errOut, "gone") {
			t.Errorf("%q in a survey: exit %d, stderr %q", args, code, errOut)
		}
		if code, _, errOut := run(t, append(args, "dev")...); code != ExitFailure || !strings.Contains(errOut, `no harness named "gone"`) {
			t.Errorf("%q in a development task: exit %d, stderr %q", args, code, errOut)
		}
	}
}

// A command that's renamed would no longer be refused.
func TestExcludesAreCommands(t *testing.T) {
	paths := map[string]bool{}
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		paths[cmd.CommandPath()] = cmd.Runnable()
		for _, c := range cmd.Commands() {
			walk(c)
		}
	}
	walk(newRoot("test", io.Discard, io.Discard))
	for _, typ := range append(tasktype.All(), tasktypetest.New()) {
		for _, c := range typ.Excludes {
			if !paths[c] {
				t.Errorf("%s excludes %q, which is no command", typ.Name, c)
			}
		}
	}
}
