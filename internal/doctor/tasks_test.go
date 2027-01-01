package doctor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/harness/agy"
	"github.com/mrpdaemon/mh/internal/launch"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// generate writes the task's generated files as mh version would.
func generate(t *testing.T, name, dir, version string) {
	t.Helper()
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := launch.WriteTaskFiles(context.Background(), l, harness.Launch{Task: name, TaskDir: dir, Version: version}); err != nil {
		t.Fatal(err)
	}
}

func TestTaskFiles(t *testing.T) {
	testutil.RequireGit(t)
	e, _ := setup(t, "")
	claude := newTask(t, e, "a", task.File{})
	agy := newTask(t, e, "b", task.File{Roles: config.RoleOverrides{"coordinator": {"harness": "agy"}}})
	newTask(t, e, ".archived-tasks/old", task.File{})
	write(t, filepath.Join(e.Home, "Code", "tasks", "v2", "app", ".git"), "gitdir: /nowhere") // not managed
	const (
		fixA  = " [run /mh:new-task in its coordinator, or start one with mh task run a]"
		fixB  = " [run /mh-new-task in its coordinator, or start one with mh task run b]"
		fineA = "ok task a: its generated files are up to date"
		fineB = "ok task b: its generated files are up to date"
	)
	wantIn(t, run(), "tasks",
		"warn task a: missing or out of date: .claude/agents/mh-builder.md, .claude/agents/mh-explorer.md and .claude/settings.json"+fixA,
		"warn task b: missing or out of date: .agents/agents/mh-builder.md, .agents/agents/mh-explorer.md, .agents/agents/mh-reviewer.md and 2 more"+fixB)
	generate(t, "a", claude, "0.9")
	generate(t, "b", agy, testVersion)
	wantIn(t, run(), "tasks", "warn task a: missing or out of date: .claude/agents/mh-builder.md and .claude/agents/mh-explorer.md"+fixA, fineB)
	generate(t, "a", claude, testVersion)
	wantIn(t, run(), "tasks", fineA, fineB)

	settings := filepath.Join(claude, ".claude", "settings.json")
	write(t, settings, "{}")
	remove(t, filepath.Join(claude, ".claude", "agents", "mh-builder.md"))
	got := in(run(), "tasks")
	if len(got) != 3 || got[0] != "warn task a: missing or out of date: .claude/agents/mh-builder.md"+fixA ||
		!strings.HasPrefix(got[1], "warn task a: "+settings+" isn't as mh last wrote it") ||
		!strings.HasSuffix(got[1], " [move your own settings to settings.local.json next to it, then delete it]") || got[2] != fineB {
		t.Errorf("own settings: %q", got)
	}
	generate(t, "a", claude, testVersion)
	remove(t, settings)
	if err := os.Symlink("gone.json", settings); err != nil {
		t.Fatal(err)
	}
	got = in(run(), "tasks")
	if len(got) != 2 || !strings.HasPrefix(got[0], "warn task a: mh can't read "+settings+", ") || !strings.HasSuffix(got[0], " [make it readable, or remove it]") {
		t.Errorf("unreadable settings: %q", got)
	}
}

// TestFrozenTaskFiles checks that only the generated files of a frozen task are left out.
func TestFrozenTaskFiles(t *testing.T) {
	testutil.RequireGit(t)
	e, _ := setup(t, "")
	newTask(t, e, "a", task.File{})
	own := newTask(t, e, "b", task.File{Tracker: "old"})
	write(t, filepath.Join(own, ".claude", "settings.json"), "{}")
	unreadable := newTask(t, e, "c", task.File{})
	odd := newTask(t, e, "d", task.File{Roles: config.RoleOverrides{"coordinator": {"harness": "claude-code"}, "builder": {"model": "flash"}}})
	pi := newTask(t, e, "e", task.File{Roles: config.RoleOverrides{"coordinator": {"harness": "pi"}}})
	for _, dir := range []string{own, odd, pi} {
		if _, err := task.Freeze(dir, "", "", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(unreadable, ".mh", task.FrozenName), "broken")
	const frozen = ": its roles fit the config; its generated files aren't checked while it's frozen"
	got := in(run(), "tasks")
	for i, want := range []string{
		"warn task a: missing or out of date: ",
		`warn task b: the tracker chosen for it, "old", isn't in the config`,
		"ok task b" + frozen,
		"ok task c" + frozen,
		"fail task d: its roles don't fit the config: ",
		"ok task e: its roles fit the config; with a pi coordinator, it has no generated files",
	} {
		if i >= len(got) || !strings.HasPrefix(got[i], want) {
			t.Fatalf("got:\n  %s\nline %d isn't %q", strings.Join(got, "\n  "), i+1, want)
		}
	}
	if len(got) != 6 {
		t.Errorf("got %q", got)
	}
}

// unseenHarness is agy, but without session records.
type unseenHarness struct{ agy.Harness }

func (unseenHarness) Name() string { return "unseen" }

func TestUnusedTaskFiles(t *testing.T) {
	testutil.RequireGit(t)
	e, _ := setup(t, "")
	t.Cleanup(launch.Register(unseenHarness{}))
	t.Cleanup(config.RegisterInteractive("unseen", config.InteractiveHarness{
		Rule:      func(string) (string, error) { return "", nil },
		Subagents: true,
	}))
	roles := config.RoleOverrides{"coordinator": {"harness": "unseen"}}
	dir := newTask(t, e, "a", task.File{Roles: roles})
	generate(t, "a", dir, testVersion)
	roles.Set("builder", "harness", "claude-code")
	newTask(t, e, "a", task.File{Roles: roles})
	const fix = " [run /mh-new-task in its coordinator, or start one with mh task run a]"
	wantIn(t, run(), "tasks", "warn task a: missing or out of date: .agents/agents/mh-builder.md"+fix)

	builder := filepath.Join(dir, ".agents", "agents", "mh-builder.md")
	write(t, builder, "mine")
	wantIn(t, run(), "tasks", "warn task a: "+builder+" isn't as mh last wrote it, so mh left it alone "+
		"[delete it if nothing else needs it, since its role isn't a subagent any more]")
	generate(t, "a", dir, testVersion)
	remove(t, builder)
	wantIn(t, run(), "tasks", "ok task a: its generated files are up to date")
}

func TestTaskWithoutGeneratedFiles(t *testing.T) {
	testutil.RequireGit(t)
	e, _ := setup(t, "")
	newTask(t, e, "a", task.File{Roles: config.RoleOverrides{"coordinator": {"harness": "pi"}}})
	wantIn(t, run(), "tasks", "ok task a: its roles fit the config; with a pi coordinator, it has no generated files")
}

func TestTaskWithAnUnknownTracker(t *testing.T) {
	testutil.RequireGit(t)
	e, _ := setup(t, "[trackers.github]\n")
	const fine = ": its generated files are up to date"
	generate(t, "a", newTask(t, e, "a", task.File{Tracker: "old"}), testVersion)
	generate(t, "b", newTask(t, e, "b", task.File{Tracker: "github"}), testVersion)
	generate(t, "c", newTask(t, e, "c", task.File{Tracker: "default"}), testVersion)
	wantIn(t, run(), "tasks",
		`warn task a: the tracker chosen for it, "old", isn't in the config, so it's ignored [mh task tracker a --unset, or add [trackers.old] to the config]`,
		"ok task a"+fine, "ok task b"+fine, "ok task c"+fine)
	wantIn(t, run("trackers.old.kind=none"), "tasks", "ok task a"+fine, "ok task b"+fine, "ok task c"+fine)
}

func TestTasksWithErrors(t *testing.T) {
	testutil.RequireGit(t)
	e, bin := setup(t, "")
	tasks := filepath.Join(e.Home, "Code", "tasks")
	generate(t, "fine", newTask(t, e, "fine", task.File{}), testVersion)
	newTask(t, e, "odd", task.File{Roles: config.RoleOverrides{"coordinator": {"harness": "claude-code"}, "builder": {"model": "flash"}}})
	broken := filepath.Join(tasks, "broken", ".mh", "task.toml")
	write(t, broken, "schema = ")
	if err := os.MkdirAll(filepath.Join(tasks, "empty", ".mh"), 0o755); err != nil {
		t.Fatal(err)
	}
	const fine = "ok task fine: its generated files are up to date"
	check := func(what string, findings []Finding, want ...string) {
		t.Helper()
		got := in(findings, "tasks")
		want = append([]string{
			"fail task broken: reading " + broken + ": toml: ",
			"fail task empty: " + filepath.Join(tasks, "empty") + " has .mh/ but no task.toml; re-run mh task new empty to recreate it [mh task new empty]",
		}, want...)
		if len(got) != len(want) {
			t.Fatalf("%s: %q\nwant %q", what, got, want)
		}
		for i := range want {
			if !strings.HasPrefix(got[i], want[i]) {
				t.Errorf("%s: %s\nwant %s", what, got[i], want[i])
			}
		}
	}
	findings := run()
	check("all", findings, fine, `fail task odd: its roles don't fit the config: roles.builder: can't be a subagent, since its model "flash" isn't a Claude model; `)
	if got := line(t, findings, "tasks", "task broken"); !strings.HasSuffix(got, " [correct ~/Code/tasks/broken/.mh/task.toml, or upgrade mh if a newer one wrote it]") {
		t.Error(got)
	}
	if got := line(t, findings, "tasks", "task odd"); !strings.HasSuffix(got, " [correct the config, or [roles] in ~/Code/tasks/odd/.mh/task.toml]") {
		t.Error(got)
	}

	check("invalid config", run("tracker.kind=jira"), "warn tasks: generated files and models not checked, since the config isn't valid [correct the config first]")

	// Customizations that can't be read are the prompts group's finding.
	link := filepath.Join(filepath.Dir(e.ConfigFile), "roles", "builder.md")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", link); err != nil {
		t.Fatal(err)
	}
	check("unreadable customizations", run(), `fail task odd: its roles don't fit the config: `,
		"warn tasks: generated files not checked, since mh can't read the prompt customizations [correct those first]")
	remove(t, link)

	remove(t, filepath.Join(bin, "git"))
	check("without git", run(), "warn tasks: generated files and models not checked, since git doesn't work [fix git first]")
}

// Only a reviewer that's a subagent has a file that its customizations go into.
func TestTasksWithABrokenReviewer(t *testing.T) {
	testutil.RequireGit(t)
	e, _ := setup(t, "", "reviewer.harness=")
	generate(t, "a", newTask(t, e, "a", task.File{}), testVersion)
	link := filepath.Join(filepath.Dir(e.ConfigFile), "roles", "reviewer.md")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", link); err != nil {
		t.Fatal(err)
	}
	wantIn(t, run("roles.reviewer.run_as=process"), "tasks", "ok task a: its generated files are up to date")
	wantIn(t, run(), "tasks", "warn tasks: generated files not checked, since mh can't read the prompt customizations [correct those first]")

	remove(t, link)
	write(t, link, "Mine.")
	wantIn(t, run("roles.reviewer.run_as=process"), "tasks", "ok task a: its generated files are up to date")
	wantIn(t, run(), "tasks", "warn tasks: generated files not checked, since roles/reviewer.md isn't in the folder of a type of task [move it to ~/.config/mh/roles/development/reviewer.md or ~/.config/mh/roles/review/reviewer.md, or copy it to each one that should have it]")
	remove(t, link)
	write(t, filepath.Join(filepath.Dir(link), "audit", "reviewer.md"), "x") // of no type that mh has
	wantIn(t, run(), "tasks", "ok task a: its generated files are up to date")
}

// The config group calls the config valid then, so tasks mustn't blame it.
func TestTasksWithAnInvalidRepoPath(t *testing.T) {
	testutil.RequireGit(t)
	e, _ := setup(t, "[repos.plain]\n[repos.relative]\npath = \"x\"\n")
	if err := os.MkdirAll(filepath.Join(e.Home, "Code", "plain"), 0o755); err != nil {
		t.Fatal(err)
	}
	newTask(t, e, "a", task.File{})
	findings := run()
	if got := line(t, findings, "config", "files"); !strings.HasPrefix(got, "ok files: ") {
		t.Error(got)
	}
	wantIn(t, findings, "tasks", "warn tasks: generated files and models not checked, since a repo's path isn't valid [correct the repos' paths first]")

	wantIn(t, run("tracker.kind=jira"), "tasks", "warn tasks: generated files and models not checked, since the config isn't valid [correct the config first]")
}

func TestTaskWhereGitHangs(t *testing.T) {
	e, bin := setup(t, "[repos.app]\n")
	if err := os.MkdirAll(filepath.Join(e.Home, "Code", "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	newTask(t, e, "a", task.File{})
	newTask(t, e, "b", task.File{})
	setFor(t, &gitTimeout, 500*time.Millisecond)
	// Loading the config asks git about each repo once, and that still works.
	asked := filepath.Join(t.TempDir(), "asked")
	script(t, bin, "git", `[ "$1" = --version ] && { echo git version 2.40.1; exit; }
[ -e '`+asked+`' ] && exec sleep 1000
echo x > '`+asked+`'; echo true`)
	wantIn(t, run(), "tasks", "warn tasks: generated files and models not checked, since git didn't answer within 500ms [find out why git hangs in the repos]")
}

// A role that the task's type lacks can't break the task.
func TestTaskWithABrokenRoleOfAnotherType(t *testing.T) {
	testutil.RequireGit(t)
	e, _ := setup(t, "")
	roles := config.RoleOverrides{"coordinator": {"harness": "claude-code"}, "builder": {"harness": "gone"}}
	generate(t, "a", newTask(t, e, "a", task.File{Type: tasktypetest.Register(t).Name, Roles: roles}), testVersion)
	wantIn(t, run(), "tasks", "ok task a: its generated files are up to date")
	newTask(t, e, "a", task.File{Type: "development", Roles: roles})
	if got := in(run(), "tasks"); len(got) != 1 || !strings.HasPrefix(got[0], "fail task a: its roles don't fit the config: ") {
		t.Errorf("a development task: %q", got)
	}
}
