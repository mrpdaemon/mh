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

// Each command that doesn't fit a survey, or is for a role that it lacks, refuses before it
// changes anything, however it finds the task.
func TestCommandsByType(t *testing.T) {
	tasks := typeSetup(t)
	sur := filepath.Join(tasks, "sur")
	inside := filepath.Join(sur, "app")
	testutil.Git(t, tasks, "init", "--quiet", inside) // for mh repo init
	brief := filepath.Join(sur, "notes", "brief.md")
	writeTestFile(t, brief, "Look at it.\n")
	outside, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(sur, "notes", "out.md")

	covered := map[string]bool{}
	refuses := func(cwd, env, command string, args ...string) {
		t.Helper()
		covered[command] = true
		t.Chdir(cwd)
		t.Setenv("MH_TASK", env)
		before := testutil.Tree(t, tasks)
		argv := append(strings.Fields(command)[1:], args...)
		want := "mh: " + command + " is for development tasks; sur is a survey task\n"
		if code, stdout, errOut := run(t, argv...); code != ExitFailure || stdout != "" || errOut != want {
			t.Errorf("%q in %s: exit %d, stderr %q, want %q, stdout:\n%s", argv, cwd, code, errOut, want, stdout)
		}
		if !maps.Equal(testutil.Tree(t, tasks), before) {
			t.Errorf("%q changed something", argv)
		}
	}
	land := []string{"--repo", "app", "--approved", "0123456789"}
	for _, tc := range []struct {
		command string
		args    []string // after the task
	}{
		{"mh task land", land},
		{"mh task preview", nil},
		{"mh task add-worktree", []string{"app", "--name", "x"}},
		{"mh task rm-worktree", []string{"app-x"}},
		{"mh task add-branch", []string{"app", "--name", "x"}},
		{"mh task sync", nil},
	} {
		refuses(outside, "", tc.command, append([]string{"sur"}, tc.args...)...)
		refuses(sur, "", tc.command, tc.args...)
		refuses(sur, "dev", tc.command, tc.args...)
		refuses(outside, "sur", tc.command, tc.args...)
	}
	refuses(outside, "", "mh task add-repo", "sur", "app")
	refuses(outside, "", "mh task new", "sur", "--repos", "app", "--issue", "acme/widgets#1", "--no-run")
	refuses(inside, "", "mh repo init")
	survey, _ := tasktype.Get("survey")
	for _, c := range survey.Excludes {
		if !covered[c] {
			t.Errorf("%s has no test", c)
		}
	}

	for _, role := range []string{"builder", "reviewer"} {
		refuses(outside, "", "mh role "+role, "--task", "sur")
		refuses(outside, "", "mh role "+role, "--task", "sur", "--sections")
		refuses(sur, "", "mh role "+role)
		refuses(outside, "sur", "mh role "+role)
	}
	refuses(outside, "", "mh agent run builder", "--brief", brief, "--out", out, "--worktree", inside)
	refuses(outside, "", "mh agent run reviewer", "--brief", brief, "--out", out)
	refuses(outside, "", "mh agent begin reviewer", "--brief", brief, "--out", out)
	refuses(outside, "", "mh agent finish", "--out", out, "--review", "01234567")

	t.Chdir(outside)
	t.Setenv("MH_TASK", "")
	for _, args := range [][]string{
		{"task", "preview", "dev"}, {"task", "sync", "dev"}, {"role", "builder", "--task", "dev"}, {"role", "builder"},
		{"role", "explorer", "--task", "sur"}, {"role", "task-summary", "--task", "sur"}, {"task", "status", "sur"},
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
