package e2e

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestProfileCommands creates, changes and removes profiles around two tasks, which
// keep running on what they were created with.
func TestProfileCommands(t *testing.T) {
	e := testutil.Env(t)
	terminalSetup(t, e, "")

	type role struct {
		Harness, Model, Effort string
		RunAs                  string `json:"run_as"`
	}
	roles := func(args ...string) map[string]role {
		t.Helper()
		var got struct{ Roles map[string]role }
		if err := json.Unmarshal([]byte(mustMH(t, e.Root, append(args, "--json")...).stdout), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Roles) != 4 {
			t.Fatalf("%q: roles %v", args, got.Roles)
		}
		return got.Roles
	}
	// What show prints is what a new task gets.
	newTask := func(name, profile string, flags ...string) map[string]role {
		t.Helper()
		mustMH(t, e.Root, append([]string{"task", "new", name, "--repos", "app", "--no-run"}, flags...)...)
		got := roles("task", "roles", name)
		if shown := roles("profile", "show", profile); !reflect.DeepEqual(got, shown) {
			t.Errorf("%s runs on\n%v\nand %s is shown as\n%v", name, got, profile, shown)
		}
		return got
	}

	mustMH(t, e.Root, "profile", "new", "main", "--role", "coordinator.harness=claude-code", "--role", "coordinator.model=sonnet", "--role", "reviewer.harness=agy")
	mustMH(t, e.Root, "profile", "default", "main")
	mustMH(t, e.Root, "profile", "new", "quick", "--role", "coordinator.model=haiku", "--role", "builder.effort=low")
	quickTask := newTask("t1", "quick", "--profile", "quick")
	mainTask := newTask("t2", "main")
	if c, b := quickTask["coordinator"], quickTask["builder"]; c.Harness != "claude-code" || c.Model != "haiku" || b.Effort != "low" || mainTask["coordinator"].Model != "sonnet" {
		t.Errorf("the tasks run on %v and %v", quickTask, mainTask)
	}
	unchanged := func(when string) {
		t.Helper()
		for name, want := range map[string]map[string]role{"t1": quickTask, "t2": mainTask} {
			if got := roles("task", "roles", name); !reflect.DeepEqual(got, want) {
				t.Errorf("%s, %s runs on\n%v\nwant\n%v", when, name, got, want)
			}
		}
	}

	r := mustMH(t, e.Root, "profile", "set", "quick", "--role", "coordinator.model=opus", "--unset", "builder")
	if !strings.Contains(r.stdout, "\n1 active task records quick and keeps ") {
		t.Errorf("profile set: %+v", r)
	}
	mustMH(t, e.Root, "profile", "set", "main", "--role", "reviewer.harness=claude-code")
	if got := roles("profile", "show", "quick"); got["coordinator"].Model != "opus" || got["builder"].Effort == "low" || got["reviewer"].Harness != "claude-code" {
		t.Errorf("after profile set, quick is %v", got)
	}
	unchanged("after profile set")

	mustMH(t, e.Root, "profile", "new", "next", "--from", "main", "--role", "coordinator.effort=high")
	if r := mh(t, e.Root, nil, "profile", "rm", "main"); r.code != 1 || !strings.Contains(r.stderr, "main is the default profile") {
		t.Errorf("removing the default profile: %+v", r)
	}
	mustMH(t, e.Root, "profile", "default", "next")
	if r := mustMH(t, e.Root, "profile", "default"); r.stdout != "next\n" {
		t.Errorf("profile default: %+v", r)
	}
	unchanged("after profile default")

	mustMH(t, e.Root, "profile", "rm", "main")
	mustMH(t, e.Root, "profile", "rm", "quick")
	unchanged("after profile rm")
	if r := mh(t, e.Root, nil, "task", "roles", "t1", "--profile", "quick"); r.code != 1 || !strings.Contains(r.stderr, `no profile named "quick"; want one of next`) {
		t.Errorf("task roles with a removed profile: %+v", r)
	}
	newTask("t3", "next")

	mustMH(t, e.Root, "profile", "new", "short", "--coordinator", "claude-code,haiku,low", "--builder", ",sonnet", "--reviewer", "agy,,medium")
	short := newTask("t4", "short", "--profile", "short")
	if c, b, r := short["coordinator"], short["builder"], short["reviewer"]; c.Harness != "claude-code" || c.Model != "haiku" || c.Effort != "low" ||
		b.Model != "sonnet" || r.Harness != "agy" || r.Effort != "medium" {
		t.Errorf("with a flag per role, the task runs on %v", short)
	}
}
