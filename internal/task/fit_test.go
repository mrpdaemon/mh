package task

import (
	"context"
	"io"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestFit(t *testing.T) {
	survey := tasktypetest.Register(t)
	chore := tasktypetest.New()
	chore.Name, chore.Excludes, chore.Roles = "chore", []string{"mh task sync"}, []string{"coordinator", "reviewer"}
	t.Cleanup(tasktype.Register(chore))

	unknown := filepath.Join(t.TempDir(), "next")
	writeTaskFile(t, unknown, "schema = 5\ntype = \"audit\"\n")
	_, err := Load(unknown)
	entries := map[string]*Entry{
		"dev":     {Name: "dev", File: &File{FullName: "demo-dev", Type: "development"}},
		"sur":     {Name: "sur", File: &File{FullName: "demo-sur", Type: survey.Name}},
		"cho":     {Name: "cho", File: &File{Type: chore.Name}},
		"folder":  {Name: "folder", Dir: t.TempDir()},
		"unknown": {Name: "next", Dir: unknown, Err: err},
	}
	for _, tc := range []struct{ entry, command, role, want string }{
		{"dev", "mh task land", "", ""},
		{"sur", "mh task land", "", "mh task land is for development and chore tasks; demo-sur is a survey task"},
		{"sur", "mh task sync", "", "mh task sync is for development tasks; demo-sur is a survey task"},
		{"cho", "mh task sync", "", "mh task sync is for development tasks; cho is a chore task"},
		{"cho", "mh task land", "", ""},
		{"sur", "mh task status", "", ""},
		{"folder", "mh task land", "", ""},
		{"unknown", "mh task land", "", ""},
		{"dev", "mh role builder", "builder", ""},
		{"sur", "mh role builder", "builder", "mh role builder is for development tasks; demo-sur is a survey task"},
		{"sur", "mh agent finish", "reviewer", "mh agent finish is for development, review and chore tasks; demo-sur is a survey task"},
		{"sur", "mh role explorer", "explorer", ""},
		{"sur", "mh role task-summary", "task-summary", ""},
		{"unknown", "mh role builder", "builder", ""},
	} {
		err := CheckCommand(entries[tc.entry], tc.command)
		if tc.role != "" {
			err = CheckRole(entries[tc.entry], tc.command, tc.role)
		}
		if got := errorText(err); got != tc.want {
			t.Errorf("%s in %s: %q, want %q", tc.command, tc.entry, got, tc.want)
		}
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestNoWorktreesByType(t *testing.T) {
	f := newFixture(t, "")
	f.new(NewOptions{Name: "s1", Type: tasktypetest.Register(t)})
	e, stdio, ctx := f.entry("s1"), Stdio{Out: io.Discard}, context.Background()
	before := testutil.Tree(t, f.tasks)
	const want = "s1 is a survey task, which has no worktrees, so it takes no repos (nothing was changed)"
	if r, err := AddRepo(ctx, f.c, e, "app", stdio); r != nil || errorText(err) != want {
		t.Errorf("AddRepo: %+v, %v", r, err)
	}
	if r, err := AddWorktree(ctx, f.c, e, WorktreeOptions{Repo: "app", Name: "x"}, stdio); r != nil || errorText(err) != want {
		t.Errorf("AddWorktree: %+v, %v", r, err)
	}
	if !maps.Equal(testutil.Tree(t, f.tasks), before) {
		t.Error("the refusals changed something")
	}
}

// What a profile says about a role that the type lacks is recorded, but no change to mention.
func TestRoleChangesByType(t *testing.T) {
	f := newFixture(t, "")
	survey := tasktypetest.Register(t)
	roles := config.RoleOverrides{"builder": {"model": "sonnet"}, "explorer": {"model": "haiku"}, "reviewer": {"harness": "claude-code"}}
	res := f.new(NewOptions{Name: "s1", Type: survey, Roles: roles})
	if len(res.Roles) != 1 || res.Roles[0].Role != "explorer" || res.SharedHarness != "" {
		t.Errorf("a new survey: %+v, shared harness %q", res.Roles, res.SharedHarness)
	}
	if res := f.new(NewOptions{Name: "d1", Roles: roles}); len(res.Roles) != 3 || res.SharedHarness == "" {
		t.Errorf("a new development task: %+v, shared harness %q", res.Roles, res.SharedHarness)
	}
	change, err := ChangeRoles(context.Background(), f.l, res.Dir, ChangeOptions{Roles: config.RoleOverrides{"builder": {"model": "opus"}}})
	if err != nil || !change.Changed || len(change.Roles) != 0 || change.OthersChanged() || change.SharedHarness != "" {
		t.Errorf("a change of the builder in a survey: %+v, %v", change, err)
	}
}

// A role that the type lacks can't be wrong, neither when the task is made nor later. The
// type's own roles still can.
func TestRolesThatTheTypeLacksAreNotChecked(t *testing.T) {
	f := newFixture(t, "")
	survey, ctx := tasktypetest.Register(t), context.Background()
	builder := config.RoleOverrides{"builder": {"harness": "claude-code", "run_as": "subagent"}}
	dir := f.new(NewOptions{Name: "s1", Type: survey, Roles: builder}).Dir
	f.new(NewOptions{Name: "d1", Roles: builder})
	coordinator := ChangeOptions{Roles: config.RoleOverrides{"coordinator": {"harness": "agy"}}, CheckHarness: func() error { return nil }}
	if res, err := ChangeRoles(ctx, f.l, dir, coordinator); err != nil || res.OldHarness != "claude-code" {
		t.Errorf("a survey's coordinator: %+v, %v", res, err)
	}
	if _, err := ChangeRoles(ctx, f.l, filepath.Join(f.tasks, "d1"), coordinator); err == nil || !strings.Contains(err.Error(), "roles.builder: can't be a subagent") {
		t.Errorf("a development task's coordinator: %v", err)
	}

	gone := config.RoleOverrides{"builder": {"harness": "gone"}}
	f.new(NewOptions{Name: "s2", Type: survey, Roles: gone})
	if _, err := New(ctx, f.l, NewOptions{Name: "d2", Roles: gone}); err == nil || !strings.Contains(err.Error(), `no harness named "gone"`) {
		t.Errorf("a development task with a harness that's gone: %v", err)
	}
	for role, want := range map[string]string{"builder": "", "reviewer": "", "explorer": `roles.explorer.harness (from task s1): no harness named "gone"`} {
		l, err := Config(ctx, f.l, dir, &File{FullName: "s1", Type: survey.Name, Roles: config.RoleOverrides{"coordinator": {"harness": "claude-code"}, role: {"harness": "gone"}}})
		if l == nil || (err == nil) != (want == "") || !strings.Contains(errorText(err), want) {
			t.Errorf("a %s whose harness is gone: %v, want %q", role, err, want)
		}
	}
}
