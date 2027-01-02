package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/harness/claudecode"
	"github.com/mrpdaemon/mh/internal/launch"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/prompt"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestRole(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	for _, name := range []string{"one", "two"} {
		writeTestFile(t, task.FilePath(filepath.Join(tasks, name)), "schema = 1\nname = \""+name+"\"\nissues = [\"ABC-1\"]\n")
	}
	inOne := filepath.Join(tasks, "one")

	for _, args := range [][]string{
		{"role"},
		{"role", "boss"},
		{"role", "coordinator", "--step", "1"},
		{"role", "builder", "--step", "0"},
		{"role", "builder", "--task", ""},
		{"role", "coordinator", "--phase", ""},
		{"role", "coordinator", "--phase", "nope"},
		{"role", "builder", "--phase", "design"},
		{"role", "reviewer", "--phase", ""},
		{"role", "task-summary", "--step", "1"},
		{"role", "task-summary", "--phase", "design"},
		{"role", "coordinator", "--sections", "--phase", "all"},
		{"role", "builder", "--sections", "--step", "1"},
		{"role", "find-task-repos", "--step", "1"},
		{"role", "find-task-repos", "--phase", "design"},
		{"role", "find-task-repos", "--task", "one"},
		{"role", "find-task-repos", "--task", ""},
		{"role", "find-task-repos", "--sections", "--task", "one"},
		{"role", "cleanup-branches", "--step", "1"},
		{"role", "cleanup-branches", "--phase", "design"},
		{"role", "cleanup-branches", "--task", "one"},
		{"role", "cleanup-branches", "--task", ""},
		{"role", "cleanup-branches", "--sections", "--task", "one"},
	} {
		if code, _, errOut := run(t, args...); code != ExitUsage {
			t.Errorf("%v: exit %d, stderr %q", args, code, errOut)
		}
	}
	for _, role := range []string{"find-task-repos", "cleanup-branches"} {
		if code, _, errOut := run(t, "role", role, "--task", "one"); code != ExitUsage || !strings.Contains(errOut, "--task does not apply to the "+role+" role") {
			t.Errorf("%s --task: exit %d, stderr %q", role, code, errOut)
		}
	}

	t.Chdir(e.Root)
	code, out, errOut := run(t, "role", "coordinator")
	if code != ExitOK || !strings.HasPrefix(out, "<!-- mh role coordinator, mh 1.2.3-test -->") ||
		!strings.Contains(out, "mh found no task") || !strings.Contains(out, "## Facts") {
		t.Errorf("no task: exit %d, stderr %q\n%s", code, errOut, out)
	}

	t.Chdir(inOne)
	code, out, _ = run(t, "role", "coordinator")
	if code != ExitOK || !strings.Contains(out, "This session belongs to task `one`") {
		t.Errorf("cwd task: exit %d\n%s", code, out)
	}

	writeTestFile(t, filepath.Join(inOne, "progress.md"), "---\nphase: design\n---\n")
	const core, design, outline = "\n## Find the task\n", "\n## Write `design.md`\n", "\n## Read the source\n"
	for _, tc := range []struct {
		args                  []string
		core, design, outline bool
	}{
		{nil, true, true, false},
		{[]string{"--phase", "outline"}, false, false, true},
		{[]string{"--phase", "all"}, true, true, true},
	} {
		code, out, errOut = run(t, append([]string{"role", "coordinator"}, tc.args...)...)
		if code != ExitOK || errOut != "" || strings.Contains(out, core) != tc.core ||
			strings.Contains(out, design) != tc.design || strings.Contains(out, outline) != tc.outline {
			t.Errorf("%q: exit %d, stderr %q\n%s", tc.args, code, errOut, out)
		}
	}
	code, out, _ = run(t, "__complete", "role", "coordinator", "--phase", "")
	if code != ExitOK || !strings.HasPrefix(out, "outline\ndesign\nawaiting-approval\nimplementing\ndelivering\nrollout\ndone\nsummary\nreviewing\nchoosing\nposted\nall\n") {
		t.Errorf("--phase completion: %q", out)
	}

	// --task wins over the working directory, without a conflict.
	code, out, _ = run(t, "role", "builder", "--task", "two", "--step", "3")
	if code != ExitOK || !strings.Contains(out, "`two` in") || !strings.Contains(out, "notes/step-3-impl.md") {
		t.Errorf("--task: exit %d\n%s", code, out)
	}
	t.Setenv("MH_TASK", "two")
	code, out, _ = run(t, "role", "explorer")
	if code != ExitOK || !strings.Contains(out, "(`two` in") {
		t.Errorf("MH_TASK: exit %d\n%s", code, out)
	}

	t.Setenv("MH_TASK", "nope")
	code, out, errOut = run(t, "role", "coordinator")
	if code != ExitFailure || !strings.Contains(errOut, `MH_TASK "nope" matches no task; if a sandbox hides mh's config`) || out != "" {
		t.Errorf("unknown MH_TASK: exit %d, stderr %q\n%s", code, errOut, out)
	}
	code, out, _ = run(t, "role", "coordinator", "--task", "one")
	if code != ExitOK || !strings.Contains(out, "This session belongs to task `one`") {
		t.Errorf("--task with an unknown MH_TASK: exit %d\n%s", code, out)
	}
	t.Setenv("MH_TASK", "ABC-1")
	code, out, errOut = run(t, "role", "coordinator")
	if code != ExitOK || !strings.Contains(errOut, `warning: MH_TASK "ABC-1" matches several tasks: one, two`) || !strings.Contains(out, "Candidates: `one`, `two`") {
		t.Errorf("ambiguous MH_TASK: exit %d, stderr %q", code, errOut)
	}
	code, _, errOut = run(t, "role", "reviewer", "--task", "nope")
	if code != ExitFailure || !strings.Contains(errOut, `--task "nope" matches no task`) {
		t.Errorf("unknown --task: exit %d, stderr %q", code, errOut)
	}
	writeTestFile(t, task.FilePath(filepath.Join(tasks, "broken")), "schema = [\n")
	code, _, errOut = run(t, "role", "reviewer", "--task", "broken")
	if code != ExitFailure || !strings.Contains(errOut, "broken/.mh/task.toml") {
		t.Errorf("broken task.toml: exit %d, stderr %q", code, errOut)
	}
	code, _, errOut = run(t, "role", "reviewer", "--task", "ABC-1")
	if code != ExitFailure || !strings.Contains(errOut, "matches several tasks: one, two") {
		t.Errorf("ambiguous --task: exit %d, stderr %q", code, errOut)
	}
}

func TestRolePhaseByType(t *testing.T) {
	tasks := typeSetup(t)
	t.Chdir(tasks)
	const survey, development = "collect, sort, shelved, all", "outline, design, awaiting-approval, implementing, delivering, rollout, done, all"
	for _, tc := range []struct{ task, phase, want string }{ // want is a text of the prompt, or the phases in the error
		{"sur", "collect", "## Collect"},
		{"sur", "shelved", "## Shelve"},
		{"sur", "all", "## Survey rules"},
		{"sur", "design", survey},
		{"sur", "", survey},
		{"dev", "design", "## Write `design.md`"},
		{"dev", "sort", development},
		{"", "outline", "## Read the source"},
		{"", "sort", development},
	} {
		args := []string{"role", "coordinator", "--phase", tc.phase}
		if tc.task != "" {
			args = append(args, "--task", tc.task)
		}
		code, out, errOut := run(t, args...)
		if tc.want == survey || tc.want == development {
			if want := "mh: unknown phase \"" + tc.phase + "\"; use one of " + tc.want + "\n"; code != ExitUsage || out != "" || !strings.HasPrefix(errOut, want) {
				t.Errorf("%q: exit %d, stderr %q, want %q", args, code, errOut, want)
			}
		} else if code != ExitOK || !strings.Contains(out, "\n"+tc.want+"\n") {
			t.Errorf("%q: exit %d, stderr %q\n%s", args, code, errOut, out)
		}
	}

	if code, out, errOut := run(t, "role", "coordinator", "--task", "sur"); code != ExitOK || !strings.Contains(out, "for the `collect` phase") || !strings.Contains(out, "\n# Survey `sur`\n") {
		t.Errorf("without --phase: exit %d, stderr %q\n%s", code, errOut, out)
	}
	if code, out, _ := run(t, "role", "coordinator", "--sections", "--task", "sur"); code != ExitOK || !strings.Contains(out, "\nrules         core           built in, protected\n") || strings.Contains(out, "outline") {
		t.Errorf("--sections: exit %d\n%s", code, out)
	}
	if _, out, _ := run(t, "__complete", "role", "coordinator", "--phase", ""); !strings.HasPrefix(out, strings.ReplaceAll(strings.TrimSuffix(development, "all")+"summary, reviewing, choosing, posted, "+survey, ", ", "\n")+"\n") {
		t.Errorf("completion: %q", out)
	}
}

func TestRoleRunMode(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	for name, runAs := range map[string]string{"subagents": "subagent", "processes": "process"} {
		writeTestFile(t, task.FilePath(filepath.Join(tasks, name)), "schema = 2\nname = \""+name+"\"\n"+
			"[roles.coordinator]\nharness = \"claude-code\"\n[roles.builder]\nrun_as = \""+runAs+"\"\n[roles.explorer]\nrun_as = \""+runAs+"\"\n")
	}
	t.Chdir(e.Root)

	const noAgents = "Don't start any agents of your own"
	inProcess := []string{noAgents, "Nobody can answer during this run", "as your final response"}
	check := func(process bool, texts []string, wantErr string, args ...string) {
		t.Helper()
		code, out, errOut := run(t, append([]string{"role"}, args...)...)
		if code != ExitOK || errOut != wantErr {
			t.Errorf("%q: exit %d, stderr %q, want %q", args, code, errOut, wantErr)
		}
		for _, text := range texts {
			if strings.Contains(out, text) != process {
				t.Errorf("%q: %q is in the prompt: %v, want %v", args, text, !process, process)
			}
		}
	}
	for _, role := range []string{"builder", "explorer"} {
		runAs := "roles." + role + ".run_as="
		check(false, inProcess, "", role)
		check(true, inProcess, "", role, "--set", runAs+"process")
		check(false, inProcess, "", role, "--task", "subagents")
		check(true, inProcess, "", role, "--task", "subagents", "--set", runAs+"process")
		check(true, inProcess, "", role, "--task", "processes")
		check(false, inProcess, "", role, "--task", "processes", "--set", runAs+"subagent")

		code, out, errOut := run(t, "role", role, "--task", "processes", "--set", "roles."+role+".harness=agy", "--set", runAs+"subagent")
		if code != ExitFailure || out != "" || !strings.Contains(errOut, "invalid config") || !strings.Contains(errOut, "can't be a subagent") {
			t.Errorf("%s can't be a subagent: exit %d, stderr %q\n%s", role, code, errOut, out)
		}
	}

	check(true, []string{noAgents}, "", "reviewer")
	check(true, []string{noAgents}, "", "reviewer", "--task", "subagents")
	check(false, []string{noAgents}, "", "reviewer", "--set", "roles.reviewer.harness=")
	check(false, []string{noAgents}, "", "reviewer", "--task", "subagents", "--set", "roles.reviewer.harness=", "--set", "roles.reviewer.run_as=subagent")
	check(true, []string{noAgents}, "", "reviewer", "--set", "roles.reviewer.harness=", "--set", "roles.reviewer.run_as=process")
}

func TestRoleCustomized(t *testing.T) {
	e := testutil.Env(t)
	t.Chdir(e.Root)
	roles := filepath.Join(filepath.Dir(e.ConfigFile), "roles")
	writeTestFile(t, filepath.Join(roles, "_all.d", "house.md"), "House rules.\n")
	writeTestFile(t, filepath.Join(roles, "development", "builder", "sections", "nope.md"), "x\n")
	writeTestFile(t, filepath.Join(roles, "reviwer.md"), "x\n")
	unknownRole := "mh: warning: " + filepath.Join(roles, "reviwer.md") + " is ignored: "
	unknownSection := "mh: warning: " + filepath.Join(roles, "development", "builder", "sections", "nope.md") + " is ignored: "

	for role, warnings := range map[string][]string{"builder": {unknownRole, unknownSection}, "coordinator": {unknownRole}} {
		code, out, errOut := run(t, "role", role)
		if code != ExitOK || !strings.HasSuffix(out, "\n\n<!-- from roles/_all.d/house.md -->\nHouse rules.\n") {
			t.Errorf("%s: exit %d\n%s", role, code, out)
		}
		lines := strings.SplitAfter(strings.TrimSuffix(errOut, "\n"), "\n")
		if !slices.EqualFunc(lines, warnings, strings.HasPrefix) {
			t.Errorf("%s: stderr %q, want %q", role, errOut, warnings)
		}
	}

	if err := os.Symlink("gone", filepath.Join(roles, "builder.d")); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := run(t, "role", "builder"); code != ExitFailure || out != "" || !strings.Contains(errOut, filepath.Join(roles, "builder.d")) {
		t.Errorf("unreadable: exit %d, stderr %q\n%s", code, errOut, out)
	}
}

// A replacement in no type's folder stops the role in a task of any type and without one.
func TestRoleMisplacedReplacement(t *testing.T) {
	tasks := typeSetup(t)
	t.Chdir(tasks)
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "mh", "roles", "coordinator", "sections", "order.md")
	writeTestFile(t, path, "Order it my way.\n")
	want := "mh: prompt customizations: " + path + " isn't in the folder of a type of task: move it to roles/survey/coordinator/sections/order.md\n"
	for _, args := range [][]string{{}, {"--sections"}, {"--phase", "all"}, {"--task", "dev"}, {"--task", "sur"}} {
		if code, out, errOut := run(t, append([]string{"role", "coordinator"}, args...)...); code != ExitFailure || out != "" || errOut != want {
			t.Errorf("%q: exit %d, stderr %q, want %q\n%s", args, code, errOut, want, out)
		}
	}
	if code, _, errOut := run(t, "role", "explorer"); code != ExitOK || errOut != "" {
		t.Errorf("another role: exit %d, stderr %q", code, errOut)
	}

	moved := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(path))), "survey", "coordinator", "sections")
	if err := os.MkdirAll(moved, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, filepath.Join(moved, "order.md")); err != nil {
		t.Fatal(err)
	}
	for task, mine := range map[string]bool{"dev": false, "sur": true} {
		code, out, errOut := run(t, "role", "coordinator", "--phase", "all", "--task", task)
		if code != ExitOK || errOut != "" || strings.Contains(out, "<!-- from roles/survey/coordinator/sections/order.md -->\nOrder it my way.\n") != mine {
			t.Errorf("%s, moved: exit %d, stderr %q\n%s", task, code, errOut, out)
		}
	}
}

func TestRoleSections(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	dir := filepath.Join(tasks, "one")
	writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	writeTestFile(t, task.FilePath(dir), "schema = 1\nname = \"one\"\n")
	writeTestFile(t, filepath.Join(dir, "progress.md"), "---\nphase: design\n---\n")
	t.Chdir(e.Root)
	roles := filepath.Join(filepath.Dir(e.ConfigFile), "roles")
	writeTestFile(t, filepath.Join(roles, "_all.d", "house.md"), "x\n")
	writeTestFile(t, filepath.Join(roles, "development", "coordinator", "sections", "design.md"), "x\n")
	writeTestFile(t, filepath.Join(roles, "development", "coordinator", "sections", "gates.md"), "x\n")

	code, out, errOut := run(t, "role", "coordinator", "--sections", "--task", "one")
	if want := `SECTION           PHASES                             SOURCE
locate            core                               built in
  principles      core                               built in
state             core                               built in, protected
resume            core                               built in
gates             core                               built in, protected
agents            core                               built in
sources           outline                            built in
task-doc          outline                            built in
design            design, awaiting-approval          replaced by ~/.config/mh/roles/development/coordinator/sections/design.md
approval          design, awaiting-approval          built in
coordinate        implementing, delivering, rollout  built in
steps             implementing                       built in
reviews           implementing, delivering, rollout  built in
parallelism       implementing                       built in
deliver           delivering, rollout                built in
  commit-message  delivering, rollout                built in
pull-requests     delivering, rollout                built in
delivered         delivering, rollout, done          built in
notes             core                               built in
facts             core                               built in
house.md          core                               added from ~/.config/mh/roles/_all.d/house.md
`; code != ExitOK || out != want {
		t.Errorf("coordinator: exit %d\n%s\nwant\n%s", code, out, want)
	}
	if want := "mh: warning: " + filepath.Join(roles, "development", "coordinator", "sections", "gates.md") + " is ignored: "; !strings.HasPrefix(errOut, want) || strings.Count(errOut, "\n") != 1 {
		t.Errorf("stderr %q, want %q", errOut, want)
	}

	writeTestFile(t, filepath.Join(roles, "development", "reviewer.md"), "x\n")
	code, out, errOut = run(t, "role", "reviewer", "--sections")
	if want := `SECTION      SOURCE
reviewer.md  replaced by ~/.config/mh/roles/development/reviewer.md
read-only    built in, protected
format       built in, protected
notes        built in
facts        built in
house.md     added from ~/.config/mh/roles/_all.d/house.md
`; code != ExitOK || out != want || errOut != "" {
		t.Errorf("reviewer: exit %d, stderr %q\n%s\nwant\n%s", code, errOut, out, want)
	}

	outside := filepath.Join(e.Root, "home-2", "roles")
	writeTestFile(t, filepath.Join(outside, "_all", "sections", "principles.md"), "x\n")
	_, out, _ = run(t, "role", "builder", "--sections", "--set", "paths.roles_dir="+outside)
	if want := "\n  principles      replaced by " + filepath.Join(outside, "_all", "sections", "principles.md") + "\n"; !strings.Contains(out, want) {
		t.Errorf("a roles_dir outside the home folder:\n%s\nwant %q", out, want)
	}
}

func TestRoleFindTaskRepos(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	appDir := testutil.Clone(t, testutil.Origin(t))
	infraDir := testutil.Clone(t, testutil.Origin(t))
	writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n"+
		"[repos.app]\npath = \""+appDir+"\"\n"+
		"[repos.infra]\npath = \""+infraDir+"\"\nscoping = false\n")

	t.Chdir(e.Root)
	t.Setenv("MH_TASK", "nope")
	code, out, errOut := run(t, "role", "find-task-repos")
	if code != ExitOK || errOut != "" || !strings.HasPrefix(out, "<!-- mh role find-task-repos, mh 1.2.3-test -->") {
		t.Fatalf("find-task-repos: exit %d, stderr %q\n%s", code, errOut, out)
	}
	_, facts, ok := strings.Cut(out, "## Facts")
	if !ok {
		t.Fatalf("missing Facts section:\n%s", out)
	}
	for _, want := range []string{"`app`: `" + appDir + "`", "**Skipped repos** (`scoping = false`): `infra`."} {
		if !strings.Contains(facts, want) {
			t.Errorf("facts lack %q:\n%s", want, facts)
		}
	}

	// Customizations and --sections work for find-task-repos while still skipping task resolution.
	roles := filepath.Join(filepath.Dir(e.ConfigFile), "roles")
	writeTestFile(t, filepath.Join(roles, "_all.d", "house.md"), "House rules.\n")
	writeTestFile(t, filepath.Join(roles, "find-task-repos.d", "extra.md"), "Extra scoping rule.\n")
	writeTestFile(t, filepath.Join(roles, "find-task-repos", "sections", "role.md"), "Scope my way.\n")
	writeTestFile(t, filepath.Join(roles, "find-task-repos", "sections", "nope.md"), "x\n")

	code, out, errOut = run(t, "role", "find-task-repos")
	wantWarn := "mh: warning: " + filepath.Join(roles, "find-task-repos", "sections", "nope.md") + " is ignored: "
	if code != ExitOK || !strings.HasPrefix(errOut, wantWarn) || strings.Count(errOut, "\n") != 1 {
		t.Fatalf("customized find-task-repos: exit %d, stderr %q", code, errOut)
	}
	for _, want := range []string{
		"<!-- from roles/find-task-repos/sections/role.md -->\nScope my way.",
		"<!-- from roles/_all.d/house.md -->\nHouse rules.",
		"<!-- from roles/find-task-repos.d/extra.md -->\nExtra scoping rule.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("customized output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "# mh find task repos") {
		t.Errorf("built-in role section was not replaced:\n%s", out)
	}

	code, out, errOut = run(t, "role", "find-task-repos", "--sections")
	wantSections := `SECTION   SOURCE
role      replaced by ~/.config/mh/roles/find-task-repos/sections/role.md
facts     built in
house.md  added from ~/.config/mh/roles/_all.d/house.md
extra.md  added from ~/.config/mh/roles/find-task-repos.d/extra.md
`
	if code != ExitOK || out != wantSections || !strings.HasPrefix(errOut, wantWarn) {
		t.Errorf("find-task-repos --sections: exit %d, stderr %q\n%s\nwant\n%s", code, errOut, out, wantSections)
	}
}

func TestRoleCleanupBranches(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	appDir := testutil.Clone(t, testutil.Origin(t))
	infraDir := testutil.Clone(t, testutil.Origin(t))
	writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n"+
		"[repos.app]\npath = \""+appDir+"\"\n"+
		"[repos.infra]\npath = \""+infraDir+"\"\nscoping = false\n")

	t.Chdir(e.Root)
	t.Setenv("MH_TASK", "nope")
	code, out, errOut := run(t, "role", "cleanup-branches")
	if code != ExitOK || errOut != "" || !strings.HasPrefix(out, "<!-- mh role cleanup-branches, mh 1.2.3-test -->") {
		t.Fatalf("exit %d, stderr %q\n%s", code, errOut, out)
	}
	_, facts, _ := strings.Cut(out, "## Facts")
	for _, want := range []string{"`app`: `" + appDir + "`", "`infra`: `" + infraDir + "`", "`" + filepath.Join(tasks, task.ArchivedDir) + "`"} {
		if !strings.Contains(facts, want) {
			t.Errorf("facts lack %q:\n%s", want, facts)
		}
	}

	roles := filepath.Join(filepath.Dir(e.ConfigFile), "roles")
	writeTestFile(t, filepath.Join(roles, "_all.d", "house.md"), "House rules.\n")
	writeTestFile(t, filepath.Join(roles, "cleanup-branches.d", "extra.md"), "Extra cleanup rule.\n")
	writeTestFile(t, filepath.Join(roles, "cleanup-branches", "sections", "role.md"), "Clean up my way.\n")

	code, out, errOut = run(t, "role", "cleanup-branches")
	if code != ExitOK || errOut != "" {
		t.Fatalf("customized: exit %d, stderr %q", code, errOut)
	}
	for _, want := range []string{
		"<!-- from roles/cleanup-branches/sections/role.md -->\nClean up my way.",
		"<!-- from roles/_all.d/house.md -->\nHouse rules.",
		"<!-- from roles/cleanup-branches.d/extra.md -->\nExtra cleanup rule.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("customized output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "# mh cleanup branches") {
		t.Errorf("built-in role section was not replaced:\n%s", out)
	}

	code, out, errOut = run(t, "role", "cleanup-branches", "--sections")
	const wantSections = `SECTION   SOURCE
role      replaced by ~/.config/mh/roles/cleanup-branches/sections/role.md
facts     built in
house.md  added from ~/.config/mh/roles/_all.d/house.md
extra.md  added from ~/.config/mh/roles/cleanup-branches.d/extra.md
`
	if code != ExitOK || out != wantSections || errOut != "" {
		t.Errorf("--sections: exit %d, stderr %q\n%s\nwant\n%s", code, errOut, out, wantSections)
	}
}

func TestRoleClaims(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	dir := filepath.Join(tasks, "one")
	writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	writeTestFile(t, task.FilePath(dir), "schema = 1\nname = \"one\"\nfull_name = \"demo-one\"\n")
	t.Chdir(dir)
	p := startHarness(t)
	save := func(id, role string, p procx.Proc, ended time.Time) {
		t.Helper()
		err := session.Update(dir, id, func(r *session.Record, _ bool) (bool, error) {
			*r = session.Record{Role: role, Started: time.Now(), PID: p.PID, PIDStart: p.Start, Ended: ended}
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	const prompt = "<!-- mh role coordinator"
	role := func(wantOut, wantRole string, args ...string) {
		t.Helper()
		code, out, errOut := run(t, append([]string{"role"}, args...)...)
		if code != ExitOK || !strings.HasPrefix(out, wantOut) || errOut != "" {
			t.Errorf("exit %d, stderr %q\n%.200s", code, errOut, out)
		}
		if lost := strings.HasPrefix(wantOut, "Another"); lost &&
			(strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "`/mh:new-task` claims the role for this session.\n")) {
			t.Errorf("not just mh role's notice: %.500s", out)
		}
		if r, err := session.Load(dir, "me"); err != nil || r.Role != wantRole {
			t.Errorf("record %+v, %v; want role %q", r, err, wantRole)
		}
	}

	// A session that has ended isn't this one, whatever its process.
	save("me", "", p, time.Now())
	role(prompt, "", "coordinator")

	save("me", "", p, time.Time{})
	windDown := func() {
		t.Helper()
		if _, err := task.SetWindDown(dir, "demo-one", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	windDown()
	role("SECTION ", "", "coordinator", "--sections")
	role("<!-- mh role builder", "", "builder")
	role("<!-- mh role task-summary", "", "task-summary")
	role("<!-- mh role find-task-repos", "", "find-task-repos")
	role("<!-- mh role cleanup-branches", "", "cleanup-branches")
	role(prompt, "coordinator", "coordinator")
	windDown()                                 // the claim lifted the first one
	role(prompt, "coordinator", "coordinator") // again, without a second claim

	self, err := procx.Get(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	save("me", "", p, time.Time{})
	save("holder", "coordinator", self, time.Time{})
	role("Another coordinator is live for the mh task `demo-one`", "extra", "coordinator")
	role("SECTION ", "extra", "coordinator", "--sections")
	role("<!-- mh role explorer", "extra", "explorer")

	for harness, command := range map[string]string{"claude-code": "/mh:new-task", "agy": "/mh-new-task"} {
		err := session.Update(dir, "me", func(r *session.Record, _ bool) (bool, error) {
			r.Harness = harness
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, out, _ := run(t, "role", "coordinator"); !strings.HasSuffix(out, " ended, `"+command+"` claims the role for this session.\n") {
			t.Errorf("%s: %s", harness, out)
		}
	}
	role("<!-- mh role task-summary", "extra", "task-summary")
	role("<!-- mh role find-task-repos", "extra", "find-task-repos")
	role("<!-- mh role cleanup-branches", "extra", "cleanup-branches")

	save("holder", "coordinator", self, time.Now())
	role(prompt, "coordinator", "coordinator")

	l, err := events.Read(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ev := range l.Events {
		got = append(got, ev.Type+" "+ev.Task+" "+ev.Session)
	}
	if want := []string{"winddown.started demo-one ", "session.claimed demo-one me", "winddown.lifted demo-one ", "winddown.started demo-one ",
		"session.claimed demo-one me", "winddown.lifted demo-one "}; !slices.Equal(got, want) {
		t.Errorf("events %q, want %q", got, want)
	}
}

func TestRoleRecordsPhase(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	dir := filepath.Join(tasks, "one")
	writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	writeTestFile(t, task.FilePath(dir), "schema = 1\nname = \"one\"\n")
	writeTestFile(t, filepath.Join(dir, "progress.md"), "---\nphase: design\n---\n")
	t.Chdir(dir)
	p := startHarness(t)
	self, err := procx.Get(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	save := func(id, role string, p procx.Proc) {
		t.Helper()
		err := session.Update(dir, id, func(r *session.Record, _ bool) (bool, error) {
			*r = session.Record{Role: role, Started: time.Now(), PID: p.PID, PIDStart: p.Start}
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	cache := filepath.Join(dir, ".mh", "cache")
	// role runs mh role and returns the phase it recorded, "" for none.
	role := func(args ...string) string {
		t.Helper()
		if err := os.RemoveAll(cache); err != nil {
			t.Fatal(err)
		}
		if code, _, errOut := run(t, append([]string{"role"}, args...)...); code != ExitOK || errOut != "" {
			t.Errorf("%q: exit %d, stderr %q", args, code, errOut)
		}
		l, err := prompt.LoadLoaded(dir)
		if err != nil {
			t.Fatal(err)
		}
		if l == nil {
			return ""
		}
		if l.Session != "me" || time.Since(l.At) > time.Minute {
			t.Errorf("%q recorded %+v", args, l)
		}
		return l.Phase
	}

	if got := role("coordinator"); got != "" {
		t.Errorf("recorded %q without a session", got)
	}
	save("me", "", p)
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"builder"}, ""},
		{[]string{"coordinator"}, "design"},
		{[]string{"coordinator", "--sections"}, ""},
		{[]string{"coordinator", "--phase", "implementing"}, "implementing"},
		{[]string{"coordinator", "--phase", "all"}, "all"},
	} {
		if got := role(tt.args...); got != tt.want {
			t.Errorf("%q recorded %q, want %q", tt.args, got, tt.want)
		}
	}

	// A full replacement has no phases.
	replacement := filepath.Join(filepath.Dir(e.ConfigFile), "roles", "development", "coordinator.md")
	writeTestFile(t, replacement, "Do it my way.\n")
	for _, args := range [][]string{{"coordinator"}, {"coordinator", "--phase", "implementing"}} {
		if got := role(args...); got != "all" {
			t.Errorf("%q with a full replacement recorded %q", args, got)
		}
	}
	if err := os.Remove(replacement); err != nil {
		t.Fatal(err)
	}

	save("me", "", p)
	save("holder", "coordinator", self)
	if got := role("coordinator"); got != "" {
		t.Errorf("a lost claim recorded %q", got)
	}

	// A failed write doesn't cost the prompt.
	save("holder", "", self)
	if err := os.RemoveAll(cache); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, cache, "in the way")
	code, out, errOut := run(t, "role", "coordinator")
	if code != ExitOK || !strings.HasPrefix(out, "<!-- mh role coordinator") || !strings.Contains(errOut, "mh: warning: recording the loaded phase: ") {
		t.Errorf("exit %d, stderr %q\n%.200s", code, errOut, out)
	}
}

// mh missed the end of an earlier session of the same process.
func TestRoleAfterMissedEnd(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, tt := range []struct {
		name      string
		started   time.Time // the current session's; the replaced one started an hour ago
		brokenLog bool
	}{
		{"new session", now, false},
		{"resumed older session", now.Add(-2 * time.Hour), false},
		{"failing event log", now, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := testutil.Env(t)
			tasks := filepath.Join(e.Root, "tasks")
			dir := filepath.Join(tasks, "one")
			writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
			writeTestFile(t, task.FilePath(dir), "schema = 1\nname = \"one\"\n")
			t.Chdir(dir)
			p := startHarness(t)
			for id, r := range map[string]session.Record{
				"me":       {Started: tt.started, ActivitySince: now},
				"replaced": {Started: now.Add(-time.Hour), ActivitySince: now.Add(-time.Minute), Role: session.RoleCoordinator},
			} {
				r.PID, r.PIDStart = p.PID, p.Start
				err := session.Update(dir, id, func(rec *session.Record, _ bool) (bool, error) { *rec = r; return true, nil })
				if err != nil {
					t.Fatal(err)
				}
			}
			if tt.brokenLog {
				if err := os.Mkdir(filepath.Join(dir, ".mh", events.FileName), 0o755); err != nil {
					t.Fatal(err)
				}
			}

			code, out, errOut := run(t, "role", "coordinator")
			if code != ExitOK || !strings.HasPrefix(out, "<!-- mh role coordinator") || strings.Contains(errOut, "mh: warning: ") != tt.brokenLog {
				t.Errorf("exit %d, stderr %q\n%.300s", code, errOut, out)
			}
			if r, err := session.Load(dir, "me"); err != nil || r.Role != session.RoleCoordinator || !r.Ended.IsZero() {
				t.Errorf("current session: %+v, %v", r, err)
			}
			if r, err := session.Load(dir, "replaced"); err != nil || r.EndReason != session.ReasonGone {
				t.Errorf("replaced session: %+v, %v", r, err)
			}
		})
	}
}

func TestRoleRegistryErrors(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores permissions")
	}
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	dir := filepath.Join(tasks, "one")
	writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	writeTestFile(t, task.FilePath(dir), "schema = 1\nname = \"one\"\n")
	t.Chdir(dir)
	p := startHarness(t)
	self, err := procx.Get(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	sessions := filepath.Join(dir, ".mh", "sessions")
	t.Cleanup(func() { _ = os.Chmod(sessions, 0o755) })
	for _, tt := range []struct{ holder, want string }{
		{"", "<!-- mh role coordinator"},
		{"coordinator", "Another coordinator is live"},
	} {
		_ = os.Chmod(sessions, 0o755)
		for id, r := range map[string]session.Record{
			"me":     {Started: time.Now(), PID: p.PID, PIDStart: p.Start},
			"holder": {Started: time.Now(), PID: self.PID, PIDStart: self.Start, Role: tt.holder},
		} {
			err := session.Update(dir, id, func(rec *session.Record, _ bool) (bool, error) { *rec = r; return true, nil })
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chmod(sessions, 0o555); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := run(t, "role", "coordinator")
		if code != ExitOK || !strings.HasPrefix(out, tt.want) || !strings.Contains(errOut, "mh: warning: claiming the coordinator role: ") {
			t.Errorf("holder %q: exit %d, stderr %q\n%.200s", tt.holder, code, errOut, out)
		}
		if l, err := prompt.LoadLoaded(dir); l != nil || err != nil {
			t.Errorf("holder %q: a failed claim recorded %+v, %v", tt.holder, l, err)
		}
	}
}

// A refresh during a session trusts fx's changed hooks, but only a launch says that they're off.
func TestRoleTrustsFxHooks(t *testing.T) {
	for mode, want := range map[string]string{"on": "mh: note: trusted mh's hooks for fx in one\n", "off": "", "": ""} {
		e := testutil.Env(t)
		testutil.StubAgent(t, "fx")
		t.Setenv("STUB_FX_HOOKS", mode)
		tasks := filepath.Join(e.Root, "tasks")
		dir := filepath.Join(tasks, "one")
		writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
		writeTestFile(t, task.FilePath(dir), "schema = 2\nname = \"one\"\n[roles.coordinator]\nharness = \"fx\"\n[roles.builder]\nmodel = \"\"\n[roles.explorer]\nmodel = \"\"\n")
		startHarness(t)
		t.Setenv("MH_ROLE", "coordinator")
		t.Setenv("MH_TASK_DIR", dir)
		code, _, errOut := run(t, "role", "coordinator", "--task", "one")
		if code != ExitOK || errOut != want {
			t.Errorf("%q: exit %d, stderr %q, want %q", mode, code, errOut, want)
		}
		if _, err := os.Stat(filepath.Join(dir, ".fx", "hooks.json")); os.IsNotExist(err) != (mode == "") {
			t.Errorf("%q: the hook file: %v", mode, err)
		}
		t.Setenv("MH_ROLE", "")
		code, _, errOut = run(t, "task", "roles", "one", "--role", "coordinator.harness=claude-code")
		if code != ExitOK || strings.Contains(errOut, "warning") {
			t.Errorf("%q: another harness: exit %d, stderr %q", mode, code, errOut)
		}
		if _, err := os.Stat(filepath.Join(dir, ".fx")); !os.IsNotExist(err) {
			t.Errorf("%q: another harness left .fx: %v", mode, err)
		}
	}
}

// A refresh leaves a trusted hook file alone if the user would have to trust the new
// one, and --phase doesn't ask for a refresh because of it.
func TestRoleKeepsFxHooks(t *testing.T) {
	e := testutil.Env(t)
	testutil.StubAgent(t, "fx")
	t.Setenv("STUB_FX_HOOKS", "on")
	tasks := filepath.Join(e.Root, "tasks")
	dir := filepath.Join(tasks, "one")
	writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	writeTestFile(t, task.FilePath(dir), "schema = 2\nname = \"one\"\n[roles.coordinator]\nharness = \"fx\"\n[roles.builder]\nmodel = \"\"\n[roles.explorer]\nmodel = \"\"\n")
	hooks := filepath.Join(dir, ".fx", "hooks.json")
	const older = "{\n\"hooks\": {\n\"Stop\": [{\"hooks\": [{\"type\": \"command\", \"command\": \"mh hook stop fx\"}]}]\n}}\n"
	writeTestFile(t, hooks, older)
	writeTestFile(t, filepath.Join(dir, ".mcp.json"), "{}")
	trust := exec.Command("fx", "hook", "trust")
	trust.Dir = dir
	if out, err := trust.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	startHarness(t)
	t.Setenv("MH_ROLE", "coordinator")
	t.Setenv("MH_TASK_DIR", dir)
	code, _, errOut := run(t, "role", "coordinator", "--task", "one")
	if code != ExitOK || strings.Count(errOut, "\n") != 1 || !strings.HasPrefix(errOut, "mh: warning: "+hooks+" is out of date, but mh kept it for this session: ") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	if b, err := os.ReadFile(hooks); err != nil || string(b) != older {
		t.Errorf("the hook file: %q, %v", b, err)
	}
	if code, out, errOut := run(t, "role", "coordinator", "--task", "one", "--phase", "design"); code != ExitOK || errOut != "" || strings.Contains(out, launch.StaleFilesNote) {
		t.Errorf("--phase: exit %d, stderr %q, stale: %v", code, errOut, strings.Contains(out, launch.StaleFilesNote))
	}
}

func TestRoleWritesTaskFiles(t *testing.T) {
	e := testutil.Env(t)
	tasks := filepath.Join(e.Root, "tasks")
	dir := filepath.Join(tasks, "one")
	writeTestFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n")
	writeTestFile(t, task.FilePath(dir), "schema = 1\nname = \"one\"\n")
	t.Chdir(dir)
	p := startHarness(t)
	self, err := procx.Get(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	save := func(id, role string, p procx.Proc) {
		t.Helper()
		err := session.Update(dir, id, func(r *session.Record, _ bool) (bool, error) {
			*r = session.Record{Role: role, Started: time.Now(), PID: p.PID, PIDStart: p.Start}
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	builder := filepath.Join(dir, ".claude", "agents", "mh-builder.md")
	wantStale := false // whether --phase says that the files are out of date
	// role runs mh role coordinator and reports whether it ended with the note about changed definitions.
	role := func(wantErr string, args ...string) (noted bool) {
		t.Helper()
		code, out, errOut := run(t, append([]string{"role", "coordinator"}, args...)...)
		if code != ExitOK || !strings.Contains(errOut, wantErr) || wantErr == "" && errOut != "" {
			t.Errorf("%q: exit %d, stderr %q", args, code, errOut)
		}
		if stale := strings.HasSuffix(out, "\n\n"+launch.StaleFilesNote+"\n"); stale != (wantStale && slices.Contains(args, "--phase")) {
			t.Errorf("%q: says that the files are out of date: %v", args, stale)
		}
		if strings.Contains(out, "**Subagent definitions changed.**") {
			if !strings.HasPrefix(out, "<!-- mh role coordinator") || !strings.HasSuffix(out, "\n\n"+claudecode.DefinitionsChangedNote+"\n") {
				t.Errorf("%q: the note isn't at the end of the prompt:\n%s", args, out)
			}
			return true
		}
		return false
	}
	exists := func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}

	for _, args := range [][]string{nil, {"--phase", "design"}} {
		if role("", args...) || exists(builder) {
			t.Errorf("%q wrote the definitions without a session", args)
		}
	}
	save("me", "", p)
	save("holder", "coordinator", self)
	if role("") || exists(builder) {
		t.Error("wrote the definitions while another coordinator is live")
	}
	save("holder", "", self)
	wantStale = true
	for _, args := range [][]string{{"--sections"}, {"--phase", "design"}, {"--phase", "all"}} {
		if role("", args...) || exists(builder) {
			t.Errorf("%q wrote the definitions", args)
		}
	}
	if role("") {
		t.Error("noted definitions that are new")
	}
	if b, err := os.ReadFile(builder); err != nil || !strings.Contains(string(b), "<!-- mh role builder, mh 1.2.3-test -->") {
		t.Errorf("builder = %q, %v", b, err)
	}
	wantStale = false
	if role("") || role("", "--phase", "design") {
		t.Error("noted unchanged definitions")
	}

	ignored := filepath.Join(filepath.Dir(e.ConfigFile), "roles", "reviwer.md")
	writeTestFile(t, ignored, "x\n")
	if role(ignored + " is ignored") {
		t.Error("noted unchanged definitions, with a warning")
	}
	if _, _, errOut := run(t, "role", "coordinator"); strings.Count(errOut, "is ignored") != 1 {
		t.Errorf("the warning isn't shown once: %q", errOut)
	}
	if err := os.Remove(ignored); err != nil {
		t.Fatal(err)
	}

	writeTestFile(t, filepath.Join(filepath.Dir(e.ConfigFile), "roles", "builder.d", "house.md"), "House rules.\n")
	wantStale = true
	if role("", "--phase", "design") {
		t.Error("--phase printed the note about changed definitions")
	}
	wantStale = false
	if !role("") {
		t.Error("no note about a changed definition")
	}
	if role("") {
		t.Error("noted the same change twice")
	}

	if err := os.RemoveAll(filepath.Join(dir, ".claude")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, ".claude"), "")
	if role("mh: warning: generating Claude Code's subagent definitions: ") {
		t.Error("noted a failed write")
	}

	if err := os.Remove(filepath.Join(dir, ".claude")); err != nil {
		t.Fatal(err)
	}

	// agy gets its files, but not Claude Code's note.
	writeTestFile(t, task.FilePath(dir), "schema = 2\nname = \"one\"\n[roles.coordinator]\nharness = \"agy\"\n")
	agyBuilder := filepath.Join(dir, ".agents", "agents", "mh-builder.md")
	writeTestFile(t, agyBuilder, "old\n")
	wantStale = true
	role("", "--phase", "design")
	// So does a role that has become a subagent, which has no definition yet.
	writeTestFile(t, task.FilePath(dir), "schema = 2\nname = \"one\"\n[roles.coordinator]\nharness = \"agy\"\n[roles.reviewer]\nrun_as = \"process\"\n")
	role("")
	writeTestFile(t, task.FilePath(dir), "schema = 2\nname = \"one\"\n[roles.coordinator]\nharness = \"agy\"\n")
	role("", "--phase", "design")
	writeTestFile(t, agyBuilder, "old\n")
	if role("") {
		t.Error("printed Claude Code's note in agy")
	}
	if b, err := os.ReadFile(agyBuilder); err != nil || !strings.Contains(string(b), "House rules.") {
		t.Errorf("agy's builder = %q, %v", b, err)
	}
}
