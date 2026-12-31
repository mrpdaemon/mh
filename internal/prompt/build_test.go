package prompt

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestBuild goes from a fixture config and task folders through Build and
// Render, complementing the goldens, which start from hand-built Data.
func TestBuild(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	main := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[tracker]\nkind = \"linear\"\n"+
		"[repos.app]\npath = \""+main+"\"\nlabel = \"The App\"\ndelivery = \"pr\"\n"+
		"[repos.infra]\npath = \""+filepath.Join(e.Root, "infra")+"\"\nlabel = \"Infra\"\nscoping = false\n")
	managed := filepath.Join(tasks, "fix-foo")
	writeFile(t, task.FilePath(managed), "schema = 1\nname = \"fix-foo\"\nissues = [\"ABC-12\"]\n"+
		"[[worktrees]]\ndir = \"app\"\nrepo = \"app\"\nbranch = \"fix-foo\"\nbase = \"origin/main\"\n")
	legacy := filepath.Join(tasks, "legacy")
	testutil.Git(t, main, "worktree", "add", "--quiet", "-b", "legacy", filepath.Join(legacy, "app"), "origin/main")
	elsewhere := filepath.Join(e.Root, "elsewhere", "t2")
	writeFile(t, task.FilePath(elsewhere), "schema = 1\nname = \"t2\"\n")

	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	build := func(r Request) (string, []string, error) {
		t.Helper()
		d, warnings, err := Build(context.Background(), l, r)
		if err != nil {
			return "", warnings, err
		}
		var b bytes.Buffer
		if err := Render(&b, d); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(b.String(), "<no value>") {
			t.Errorf("%+v rendered <no value>", r)
		}
		return b.String(), warnings, nil
	}

	out, warnings, err := build(Request{Role: RoleCoordinator, Version: "v", Cwd: filepath.Join(managed, "notes")})
	if err != nil || len(warnings) > 0 {
		t.Fatalf("cwd: %v, %v", err, warnings)
	}
	for _, want := range []string{
		"This session belongs to task `fix-foo`",
		"playbook `coordinated`. Issues: `ABC-12`.",
		"`app/`: repo `app`, branch `fix-foo`, cut from `origin/main`; delivery `pr`, default branch `main`",
		"`app` (The App): `" + main + "`; git, delivery `pr`, default branch `main`",
		"**Tracker:** `linear`",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("coordinator lacks %q", want)
		}
	}

	// An unmanaged task found from the working directory renders as no task, with a warning.
	out, warnings, err = build(Request{Role: RoleCoordinator, Cwd: filepath.Join(legacy, "app")})
	if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], "isn't managed by mh") ||
		!strings.Contains(out, "mh found no task for this session (working directory") || strings.Contains(out, "Candidates") {
		t.Errorf("unmanaged cwd: %v, %v", err, warnings)
	}
	if _, _, err = build(Request{Role: RoleBuilder, Task: "legacy"}); err == nil || !strings.Contains(err.Error(), "isn't managed by mh") {
		t.Errorf("unmanaged --task: %v", err)
	}

	// A warning about MH_TASK doesn't claim the working directory was searched.
	out, warnings, err = build(Request{Role: RoleCoordinator, EnvTask: "legacy", Cwd: filepath.Join(managed, "notes")})
	if err != nil || len(warnings) != 1 || strings.Contains(out, "(working directory") || !strings.Contains(out, "mh found no task for this session.") {
		t.Errorf("unmanaged MH_TASK: %v, %v", err, warnings)
	}
	for _, role := range Roles {
		if TaskIndependent(role) {
			continue
		}
		_, _, err = build(Request{Role: role, EnvTask: "nope", Cwd: filepath.Join(managed, "notes")})
		if err == nil || !strings.Contains(err.Error(), `MH_TASK "nope" matches no task; if a sandbox hides mh's config`) {
			t.Errorf("%s with an unmatched MH_TASK: %v", role, err)
		}
	}
	// find-task-repos skips task resolution, so a stale MH_TASK or unmanaged cwd
	// succeeds without warnings and renders configured scoping and skipped repos.
	for _, r := range []Request{
		{Role: RoleFindTaskRepos, Version: "v", EnvTask: "nope", Cwd: filepath.Join(managed, "notes")},
		{Role: RoleFindTaskRepos, Version: "v", Cwd: filepath.Join(legacy, "app")},
	} {
		out, warnings, err = build(r)
		if err != nil || len(warnings) > 0 {
			t.Fatalf("%+v: %v, %v", r, err, warnings)
		}
		for _, want := range []string{
			"`app` (The App): `" + main + "`; git, delivery `pr`, default branch `main`",
			"- **Skipped repos** (`scoping = false`): `infra` (Infra).",
			"**Tracker:** `linear`",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%+v lacks %q\n%s", r, want, out)
			}
		}
	}
	// find-task-repos still loads customization layers and surfaces their problems.
	rolesDir := l.Config.Paths.RolesDir
	writeFile(t, filepath.Join(rolesDir, "_all.d", "house.md"), "House rules.\n")
	writeFile(t, filepath.Join(rolesDir, "find-task-repos.d", "local.md"), "Local rule.\n")
	writeFile(t, filepath.Join(rolesDir, "find-task-repos", "sections", "nope.md"), "x\n")
	out, warnings, err = build(Request{Role: RoleFindTaskRepos, Version: "v", EnvTask: "nope", Cwd: filepath.Join(legacy, "app")})
	if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], `has no section "nope"`) {
		t.Fatalf("find-task-repos layers: %v, %q", err, warnings)
	}
	if !strings.HasSuffix(out, "\n\n<!-- from roles/_all.d/house.md -->\nHouse rules.\n\n<!-- from roles/find-task-repos.d/local.md -->\nLocal rule.\n") {
		t.Errorf("find-task-repos layers output:\n%s", out)
	}
	// cleanup-branches does both too, and its facts have every repo, whatever its scoping.
	writeFile(t, filepath.Join(rolesDir, "cleanup-branches.d", "local.md"), "Local cleanup rule.\n")
	writeFile(t, filepath.Join(rolesDir, "cleanup-branches", "sections", "nope.md"), "x\n")
	for _, r := range []Request{
		{Role: RoleCleanupBranches, Version: "v", EnvTask: "nope", Cwd: filepath.Join(managed, "notes")},
		{Role: RoleCleanupBranches, Version: "v", Cwd: filepath.Join(legacy, "app")},
	} {
		out, warnings, err = build(r)
		if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], `has no section "nope"`) {
			t.Fatalf("%+v: %v, %q", r, err, warnings)
		}
		for _, want := range []string{
			"`app` (The App): `" + main + "`; git, default branch `main`",
			"`infra` (Infra): `" + filepath.Join(e.Root, "infra") + "`; ",
			"archived tasks `" + filepath.Join(tasks, task.ArchivedDir) + "`.",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%+v lacks %q\n%s", r, want, out)
			}
		}
		if !strings.HasSuffix(out, "\n\n<!-- from roles/_all.d/house.md -->\nHouse rules.\n\n<!-- from roles/cleanup-branches.d/local.md -->\nLocal cleanup rule.\n") {
			t.Errorf("%+v layers output:\n%s", r, out)
		}
	}
	if err := os.RemoveAll(rolesDir); err != nil {
		t.Fatal(err)
	}
	if _, _, err = build(Request{Role: RoleCoordinator, Task: "nope"}); err == nil || err.Error() != `--task "nope" matches no task` {
		t.Errorf("unmatched --task: %v", err)
	}

	// The task's roles shape the prompt, whichever way the task is found.
	t.Cleanup(config.RegisterInteractive("other", config.InteractiveHarness{
		Rule:      func(m string) (string, error) { return "other/" + m, nil },
		Subagents: true,
	}))
	roles := filepath.Join(tasks, "roles")
	writeFile(t, task.FilePath(roles), "schema = 2\nname = \"roles\"\n[roles.coordinator]\nharness = \"other\"\n"+
		"[roles.builder]\nmodel = \"b1\"\n[roles.reviewer]\nharness = \"fake\"\nmodel = \"r1\"\n")
	for _, r := range []Request{{TaskDir: roles}, {Task: "roles"}, {EnvTask: "roles"}, {Cwd: roles}} {
		r.Role = RoleBuilder
		d, warnings, err := Build(context.Background(), l, r)
		if err != nil || len(warnings) > 0 {
			t.Fatalf("%+v: %v, %v", r, err, warnings)
		}
		if d.Harness != "other" || d.Models != (Models{Builder: "other/b1"}) || d.Builder != (Agent{"builder", "other", "b1", "subagent", "mh agent run builder", "2h"}) ||
			d.Reviewer != (Agent{"reviewer", "fake", "r1", "process", "mh agent run reviewer", "30m"}) {
			t.Errorf("%+v: harness %q, models %+v, builder %+v, reviewer %+v", r, d.Harness, d.Models, d.Builder, d.Reviewer)
		}
	}
	writeFile(t, task.FilePath(roles), "schema = 2\nname = \"roles\"\n[roles.coordinator]\nharness = \"other\"\n[roles.builder]\nharness = \"fake\"\n")
	for role, want := range map[string]string{RoleCoordinator: "other", RoleBuilder: "fake", RoleExplorer: "other", RoleReviewer: "agy", RoleTaskSummary: "other"} {
		if d, _, err := Build(context.Background(), l, Request{Role: role, TaskDir: roles}); err != nil || d.Harness != want {
			t.Errorf("%s: %+v, %v; want harness %q", role, d, err, want)
		}
	}
	writeFile(t, task.FilePath(roles), "schema = 2\nname = \"roles\"\n[roles.coordinator]\nharness = \"gone\"\n")
	for _, r := range []Request{{Role: RoleBuilder, Task: "roles"}, {Role: RoleBuilder, Cwd: roles}} {
		if _, _, err := Build(context.Background(), l, r); err == nil || !strings.Contains(err.Error(), task.FilePath(roles)) {
			t.Errorf("%+v with roles that don't fit the config: %v", r, err)
		}
	}

	// Roles that are processes, and a prompt for one.
	writeFile(t, task.FilePath(roles), "schema = 2\nname = \"roles\"\n[roles.coordinator]\nharness = \"claude-code\"\n[roles.builder]\nharness = \"fake\"\nmodel = \"b1\"\n[roles.explorer]\nrun_as = \"process\"\n")
	d, _, err := Build(context.Background(), l, Request{Role: RoleBuilder, TaskDir: roles, Step: 2, Process: true})
	if err != nil || !d.Process || d.Step != 2 || d.Harness != "fake" ||
		d.Builder != (Agent{"builder", "fake", "b1", "process", "mh agent run builder", "2h"}) ||
		d.Explorer != (Agent{"explorer", "claude-code", "opus", "process", "mh agent run explorer", "30m"}) {
		t.Errorf("processes: %+v, %v", d, err)
	}

	// A known folder works outside tasks_dir, and wins over the hints.
	out, _, err = build(Request{Role: RoleReviewer, TaskDir: elsewhere, Task: "fix-foo"})
	if err != nil || !strings.Contains(out, "**Task:** `t2` in `"+elsewhere+"`") {
		t.Errorf("TaskDir: %v\n%s", err, out)
	}
	if _, _, err = build(Request{Role: RoleReviewer, TaskDir: e.Root}); err == nil {
		t.Error("TaskDir accepted a folder that isn't a task")
	}
}

// TestBuildRunMode checks that a prompt is for how its role runs, as the task's
// roles say or, without a task, the config.
func TestBuildRunMode(t *testing.T) {
	e := testutil.Env(t)
	ctx := context.Background()
	tasks := filepath.Join(e.Root, "tasks")
	dir := filepath.Join(tasks, "t1")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	load := func(roles ...string) *config.Loaded {
		t.Helper()
		testutil.NoProfile(t, e)
		testutil.SetProfile(t, e, roles...)
		l, err := config.Load(ctx, config.Options{})
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	defaults := load()

	const (
		claude          = "coordinator.harness=claude-code"
		agy             = "coordinator.harness=agy"
		pi              = "coordinator.harness=pi"
		fx              = "coordinator.harness=fx"
		builderProcess  = "builder.run_as=process"
		explorerProcess = "explorer.run_as=process"
		follows         = "reviewer.harness="
		reviewerProcess = "reviewer.run_as=process"
	)
	for _, tt := range []struct {
		name             string
		roles, processes []string
	}{
		{"subagents", []string{claude}, []string{RoleReviewer}},
		{"builder", []string{claude, builderProcess}, []string{RoleBuilder, RoleReviewer}},
		{"explorer", []string{claude, explorerProcess}, []string{RoleExplorer, RoleReviewer}},
		{"another harness", []string{claude, "builder.harness=agy", "explorer.harness=agy"}, []string{RoleBuilder, RoleExplorer, RoleReviewer}},
		{"subagent reviewer", []string{claude, follows}, nil},
		{"agy subagents", []string{agy}, nil},
		{"agy reviewer", []string{agy, reviewerProcess}, []string{RoleReviewer}},
		{"agy processes", []string{agy, builderProcess, explorerProcess, reviewerProcess}, []string{RoleBuilder, RoleExplorer, RoleReviewer}},
		{"pi", []string{pi}, []string{RoleBuilder, RoleExplorer, RoleReviewer}},
		{"pi reviewer", []string{pi, follows}, []string{RoleBuilder, RoleExplorer, RoleReviewer}},
		{"fx subagents", []string{fx, follows}, nil},
		{"fx, another harness's reviewer", []string{fx}, []string{RoleReviewer}},
		{"fx processes", []string{fx, builderProcess, explorerProcess, follows, reviewerProcess}, []string{RoleBuilder, RoleExplorer, RoleReviewer}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			taskFile := "schema = 2\nname = \"t1\"\n"
			for _, r := range tt.roles {
				key, value, _ := strings.Cut(r, "=")
				taskFile += "roles." + key + " = \"" + value + "\"\n"
			}
			writeFile(t, task.FilePath(dir), taskFile)
			for from, l := range map[string]*config.Loaded{"task": defaults, "config": load(tt.roles...)} {
				for _, role := range Roles {
					r := Request{Role: role, Cwd: e.Root}
					if from == "task" {
						if TaskIndependent(role) {
							continue // never has a task
						}
						r = Request{Role: role, TaskDir: dir}
					}
					want := slices.Contains(tt.processes, role)
					d, warnings, err := Build(ctx, l, r)
					if err != nil {
						t.Fatalf("%s, roles from the %s: %v", role, from, err)
					}
					if d.Process != want {
						t.Errorf("%s, roles from the %s: process %v, want %v", role, from, d.Process, want)
					}
					if len(warnings) > 0 {
						t.Errorf("%s, roles from the %s: warnings %q", role, from, warnings)
					}

					checkReviewer := func(what string, d *Data, subagent bool) {
						t.Helper()
						if role == RoleReviewer && strings.Contains(render(t, d), "`mh agent finish`") != subagent {
							t.Errorf("%s of the reviewer, roles from the %s: how to finish as a subagent: %v, want %v", what, from, !subagent, subagent)
						}
					}
					checkReviewer("prompt", d, !want)
					if role == RoleBuilder || role == RoleExplorer {
						if want := d.Harness == "agy" && !want; strings.Contains(render(t, d), "with `send_message`") != want {
							t.Errorf("%s, roles from the %s: send_message %v, want %v", role, from, !want, want)
						}
					}

					r.Definition = true
					if d, warnings, err := Build(ctx, l, r); err != nil || d.Process || len(warnings) > 0 {
						t.Errorf("definition of the %s, roles from the %s: %+v, %q, %v", role, from, d, warnings, err)
					} else {
						checkReviewer("definition", d, !want)
					}
					r.Definition, r.Process = false, true
					if d, warnings, err := Build(ctx, l, r); err != nil || !d.Process || len(warnings) > 0 {
						t.Errorf("process of the %s, roles from the %s: %+v, %q, %v", role, from, d, warnings, err)
					} else {
						checkReviewer("process", d, false)
					}
				}
			}
		})
	}
}

// With a coordinator in pi or fx and the other roles in the other one, each role gets the
// notes for its own harness, if there are any, and the coordinator those on how to start it.
func TestBuildAcrossPiAndFx(t *testing.T) {
	e := testutil.Env(t)
	ctx := context.Background()
	for _, tt := range []struct{ coordinator, others, start, not string }{
		{"pi", "fx", "Start each `mh agent run` with the `mh_agent_run` tool", "mh-runner"},
		{"fx", "pi", "with the profile `mh-runner` for each run", "mh_agent_run"},
	} {
		sets := []string{"roles.coordinator.harness=" + tt.coordinator, "roles.coordinator.model="}
		for _, role := range []string{RoleBuilder, RoleExplorer, RoleReviewer} {
			sets = append(sets, "roles."+role+".harness="+tt.others, "roles."+role+".model=")
		}
		l, err := config.Load(ctx, config.Options{AllowMissing: true, Sets: sets})
		if err != nil {
			t.Fatal(err)
		}
		for _, role := range []string{RoleCoordinator, RoleBuilder, RoleExplorer, RoleReviewer} {
			d, _, err := Build(ctx, l, Request{Role: role, Cwd: e.Root})
			if err != nil {
				t.Fatal(err)
			}
			text, harness := render(t, d), tt.others
			if role == RoleCoordinator {
				harness = tt.coordinator
				if !strings.Contains(text, tt.start) || strings.Contains(text, tt.not) {
					t.Errorf("the notes of a coordinator in %s don't say how to start a role in %s", harness, tt.others)
				}
			} else if !d.Process {
				t.Errorf("the %s in %s isn't a process", role, harness)
			}
			for _, name := range []string{"pi", "fx"} {
				want := name == harness && (name == "fx" || role == RoleCoordinator)
				if got := strings.Contains(text, "\n## "+name+" notes\n"); got != want {
					t.Errorf("the %s in %s: notes for %s: %v, want %v", role, harness, name, got, want)
				}
			}
		}
	}
}
