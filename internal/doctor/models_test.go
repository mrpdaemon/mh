package doctor

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const (
	agyCalls = "ARGS [models]\n"
	fxCalls  = "ARGS [models] [--json]\n"
	piCalls  = "ARGS [--list-models] [--no-approve]\n"
)

// modelLists are what the stubs print.
var modelLists = map[string]string{
	"agy": "gemini-4-neon-low\ngemini-4-neon-high\ngemini-4-carbon-low\ngemini-4-carbon-medium\ngemini-4-carbon-high\ngemini-pro-orchestrator\n",
	"fx":  `{"models":[{"id":"zai/glm-5.4"},{"id":"zai/glm-4.7"},{"id":"deepseek/deepseek-v4.1-flash"}]}`,
	"pi":  "provider  model\nopenai    gpt-9\nllama.cpp  small-GGUF\n",
}

// setupModels is setup with stubs of agy, fx and pi, which list modelLists. It
// returns the stubs' folder of lists and their log, too.
func setupModels(t *testing.T, cfg string, settings ...string) (e *testutil.Environment, lists, log string) {
	t.Helper()
	e, _ = setup(t, cfg, settings...)
	lists = t.TempDir()
	t.Setenv("STUB_MODELS", lists)
	for name, content := range modelLists {
		log = testutil.StubAgent(t, name)
		write(t, filepath.Join(lists, name), content)
	}
	return e, lists, log
}

// calls returns how often a stub was called with these arguments, a line of its log.
func calls(t *testing.T, log, args string) int {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil && !errors.Is(err, fs.ErrNotExist) { // no stub was called
		t.Fatal(err)
	}
	return strings.Count(string(b), args)
}

func wantModels(t *testing.T, findings []Finding, want ...string) {
	t.Helper()
	wantIn(t, findings, "models", want...)
	if Failed(findings) {
		t.Errorf("failed: %+v", findings)
	}
}

func TestUnlistedModels(t *testing.T) {
	setupModels(t, `
[profiles.a.roles]
reviewer = { harness = "agy", model = "gemini-4-noen", effort = "high" }
[profiles.f.roles]
reviewer = { harness = "fx", model = "zai/glm-4.4" }
[profiles.p.roles]
reviewer = { harness = "pi", model = "gtp-9" }
[profiles.q.roles]
reviewer = { harness = "pi", model = "something-else-entirely" }
`)
	wantModels(t, run(),
		`warn agy: "gemini-4-noen" isn't a model that agy lists; the closest is gemini-4-neon; used by profile a's reviewer [correct profiles.a.roles.reviewer.model with mh config edit, unless agy takes it without listing it]`,
		`warn fx: "zai/glm-4.4" isn't a model that fx lists; the closest are zai/glm-5.4 and zai/glm-4.7; used by profile f's reviewer [correct profiles.f.roles.reviewer.model with mh config edit, unless fx takes it without listing it]`,
		`warn pi: "gtp-9" isn't a model that pi lists; the closest is openai/gpt-9; used by profile p's reviewer [correct profiles.p.roles.reviewer.model with mh config edit, unless pi takes it without listing it]`,
		`warn pi: "something-else-entirely" isn't a model that pi lists; it lists none with a similar name; used by profile q's reviewer [correct profiles.q.roles.reviewer.model with mh config edit, unless pi takes it without listing it; pi --list-models --no-approve prints those that it lists]`,
	)
}

func TestUnlistedModelFromAnAlias(t *testing.T) {
	setupModels(t, `
[models]
cheap = "zai/glm-4.4"
table = { id = "zai/glm-4.4" }
[profiles.a.roles]
reviewer = { harness = "fx", model = "cheap" }
[profiles.b.roles]
builder = { harness = "fx", model = "cheap" }
`)
	const start = `warn fx: "zai/glm-4.4" (`
	const closest = `) isn't a model that fx lists; the closest are zai/glm-5.4 and zai/glm-4.7; used by `
	const unless = " with mh config edit, unless fx takes it without listing it]"
	wantModels(t, run(), start+"alias cheap"+closest+"profile a's reviewer and profile b's builder [correct models.cheap"+unless)
	// The configured reviewer has the same alias as profile a's, which isn't named again.
	wantModels(t, run("roles.reviewer.harness=fx", "roles.reviewer.model=cheap", "roles.reviewer.effort="),
		start+"alias cheap"+closest+"the reviewer and profile b's builder [correct models.cheap"+unless)
	wantModels(t, run("roles.explorer.harness=fx", "roles.explorer.model=table"),
		start+"aliases table and cheap"+closest+"the explorer, profile a's reviewer and profile b's builder [correct models.table.id with mh config edit and models.cheap"+unless)
}

func TestListedModels(t *testing.T) {
	setupModels(t, `
[profiles.a.roles]
reviewer = { harness = "agy", model = "gemini-4-neon-high", effort = "" }
[profiles.b.roles]
reviewer = { harness = "agy", model = "gemini-4-neon", effort = "high" }
[profiles.c.roles]
reviewer = { harness = "agy", model = "gemini-4-carbon", effort = "" }
[profiles.f.roles]
reviewer = { harness = "fx", model = "zai/glm-4.7" }
[profiles.p.roles]
reviewer = { harness = "pi", model = "openai/gpt-9" }
`)
	wantModels(t, run(),
		"ok agy: agy models lists 6 models; 2 of the 3 in use are among them; gemini-4-carbon is listed only with an effort, and used without one",
		"ok fx: fx models --json lists 3 models; the one in use is among them",
		"ok pi: pi --list-models --no-approve lists 2 models; the one in use is among them",
	)

	// Listed models are counted next to the warnings about others.
	setupModels(t, `
[profiles.a.roles]
builder = { harness = "agy", model = "gemini-4-neon", effort = "xhigh" }
explorer = { harness = "agy", model = "gemini-pro-orchestrator" }
reviewer = { model = "gemini-4-carbon", effort = "max" }
[profiles.b.roles]
reviewer = { model = "gemini-4-carbon", effort = "low" }
`)
	const unless = " with mh config edit, unless agy takes it without listing it]"
	wantModels(t, run(),
		"ok agy: agy models lists 6 models; 1 of the 3 in use is among them",
		`warn agy: agy lists "gemini-4-neon" only with the efforts low and high, not with xhigh; used by profile a's builder [correct profiles.a.roles.builder.effort`+unless,
		`warn agy: agy lists "gemini-4-carbon" only with the efforts low, medium and high, not with max; used by profile a's reviewer [correct profiles.a.roles.reviewer.effort`+unless,
	)
}

func TestModelsThatCantBeListed(t *testing.T) {
	_, lists, log := setupModels(t, `
[profiles.a.roles]
builder = { harness = "agy", model = "gemini-4-noen" }
[profiles.b.roles]
reviewer = { model = "gemini-4-neon" }
`, "explorer.harness=agy", "explorer.model=nope", "reviewer.model=gemini-4-neon")
	write(t, filepath.Join(lists, "agy.fail"), "Loading...\nyou aren't signed in\n")
	wantModels(t, run(), "warn agy: not compared: agy models failed: exit status 1: you aren't signed in [run agy models to see why]")
	if n := calls(t, log, agyCalls); n != 1 {
		t.Errorf("%d calls", n)
	}
}

func TestModelsThatHang(t *testing.T) {
	_, bin := setup(t, "", "reviewer.model=gemini-4-neon")
	setFor(t, &modelsTimeout, 200*time.Millisecond)
	script(t, bin, "agy", `[ "$1" = --version ] && { echo 1.7.0; exit; }`+"\nexec sleep 1000")
	wantModels(t, run(), "warn agy: not compared: agy models didn't finish within 200ms [run agy models to see why]")
}

func TestNoModelsToCompare(t *testing.T) {
	for name, tc := range map[string]struct {
		cfg      string
		settings []string
	}{
		"only Claude Code":        {"", []string{"reviewer.harness="}},
		"the harnesses' defaults": {"[profiles.p.roles]\ncoordinator = { harness = \"fx\" }\nreviewer = { harness = \"pi\" }\n", nil},
		"an agy subagent's tier":  {"", []string{"coordinator.harness=agy", "builder.model=flash", "models.reviewer="}},
		"a fixed list": {"[harnesses.agy.models]\nargv = []\nlist = [\"gemini-4-neon\"]\n",
			[]string{"reviewer.model=gemini-4-noen"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, log := setupModels(t, tc.cfg, tc.settings...)
			wantModels(t, run())
			if n := calls(t, log, agyCalls) + calls(t, log, fxCalls) + calls(t, log, piCalls); n != 0 {
				t.Errorf("%d calls", n)
			}
		})
	}
}

// One harness has the models of several roles, profiles and tasks.
func TestModelsAreListedOnce(t *testing.T) {
	testutil.RequireGit(t)
	e, _, log := setupModels(t, `
[profiles.a.roles]
builder = { harness = "agy", model = "gemini-4-carbon-low" }
[profiles.b.roles]
reviewer = { model = "gemini-4-noen" }
`, "explorer.harness=agy", "explorer.model=gemini-4-neon-low", "reviewer.model=gemini-4-neon")
	newTask(t, e, "same", task.File{})
	newTask(t, e, "own", task.File{
		DefaultProfile: &task.DefaultProfile{Name: "old", Roles: config.RoleOverrides{
			"coordinator": {"harness": "claude-code"}, "explorer": {"harness": "agy", "model": "gemini-4-carbn"},
		}},
		Roles: config.RoleOverrides{"coordinator": {"harness": "claude-code"}, "reviewer": {"harness": "agy", "model": "gemini-4-noen"}},
	})
	const unless = ", unless agy takes it without listing it]"
	wantModels(t, run(),
		"ok agy: agy models lists 6 models; 3 of the 5 in use are among them",
		`warn agy: "gemini-4-noen" isn't a model that agy lists; the closest is gemini-4-neon; used by profile b's reviewer and task own's reviewer `+
			"[correct profiles.b.roles.reviewer.model with mh config edit and roles.reviewer.model with mh task roles own --role reviewer.model=<value>"+unless,
		`warn agy: "gemini-4-carbn" isn't a model that agy lists; the closest are gemini-4-carbon and gemini-4-neon; used by task own's explorer `+
			"[correct roles.explorer.model with mh task roles own --role explorer.model=<value>"+unless,
	)
	if n := calls(t, log, agyCalls); n != 1 {
		t.Errorf("%d calls", n)
	}
}

// A profile or a task that has the configured role's model from the same key isn't named.
func TestInheritedUnlistedModel(t *testing.T) {
	testutil.RequireGit(t)
	e, _, _ := setupModels(t, "[profiles.p.roles.builder]\nmodel = \"sonnet\"\n", "reviewer.model=gemini-4-noen")
	newTask(t, e, "a", task.File{})
	wantModels(t, run(), `warn agy: "gemini-4-noen" isn't a model that agy lists; the closest is gemini-4-neon; used by the reviewer `+
		"[correct profiles.test.roles.reviewer.model"+inProfile+", unless agy takes it without listing it]")
}

// The tasks group says when the tasks' models aren't compared.
func TestModelsOfSkippedTasks(t *testing.T) {
	testutil.RequireGit(t)
	e, _, _ := setupModels(t, "", "reviewer.model=gemini-4-neon")
	dir := newTask(t, e, "a", task.File{Roles: config.RoleOverrides{
		"coordinator": {"harness": "claude-code"}, "reviewer": {"harness": "agy", "model": "gemini-4-noen"},
	}})
	generate(t, "a", dir, testVersion)
	const unlisted = `warn agy: "gemini-4-noen" isn't a model that agy lists; the closest is gemini-4-neon; used by task a's reviewer ` +
		"[correct roles.reviewer.model with mh task roles a --role reviewer.model=<value>, unless agy takes it without listing it]"
	findings := run("tracker.kind=jira")
	wantIn(t, findings, "tasks", "warn tasks: generated files and models not checked, since the config isn't valid [correct the config first]")
	wantIn(t, findings, "models", "ok agy: agy models lists 6 models; the one in use is among them")

	link := filepath.Join(filepath.Dir(e.ConfigFile), "roles", "builder.md")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", link); err != nil {
		t.Fatal(err)
	}
	findings = run()
	wantIn(t, findings, "tasks", "warn tasks: generated files not checked, since mh can't read the prompt customizations [correct those first]")
	wantIn(t, findings, "models", "ok agy: agy models lists 6 models; 1 of the 2 in use is among them", unlisted)
}

func TestModelsThatNeedServices(t *testing.T) {
	const cfg = `
[models]
local = { id = "llama-server=http://127.0.0.1:8080/small", needs = ["llama"] }
both = { id = "llama-server=http://127.0.0.1:8080/big", needs = ["llama", "proxy"] }
[services.llama]
check = "true"
start = "serve"
[services.proxy]
check = "true"
start = "serve"
[profiles.p.roles]
reviewer = { harness = "pi", model = "local" }
builder = { harness = "pi", model = "local" }
`
	_, _, log := setupModels(t, cfg)
	wantIn(t, run(), "models", "ok pi: not asked: local needs the service llama, so it isn't compared")
	wantIn(t, run("roles.explorer.harness=pi", "roles.explorer.model=both"), "models",
		"ok pi: not asked: both needs the services llama and proxy and local needs the service llama, so they aren't compared")
	if n := calls(t, log, piCalls); n != 0 {
		t.Errorf("%d calls", n)
	}
	wantIn(t, run("roles.explorer.harness=pi", "roles.explorer.model=openai/gpt-9"), "models",
		"ok pi: pi --list-models --no-approve lists 2 models; the one in use is among them; local needs the service llama, so it isn't compared")
	got := in(run("roles.explorer.harness=pi", "roles.explorer.model=openai/gpt-8"), "models")
	if len(got) != 2 || got[0] != "ok pi: pi --list-models --no-approve lists 2 models; local needs the service llama, so it isn't compared" ||
		!strings.HasPrefix(got[1], `warn pi: "openai/gpt-8" isn't a model that pi lists; the closest is openai/gpt-9; `) {
		t.Errorf("an unlisted one too: %q", got)
	}
	// The harness itself can need one.
	wantIn(t, run("roles.explorer.harness=fx", "roles.explorer.model=zai/glm-4.4", `harnesses.fx.needs=["proxy"]`), "models",
		"ok fx: not asked: zai/glm-4.4 needs the service proxy, so it isn't compared",
		"ok pi: not asked: local needs the service llama, so it isn't compared")
}

func TestModelsOfAMissingHarness(t *testing.T) {
	setup(t, "[profiles.p.roles]\nreviewer = { harness = \"pi\", model = \"nope\" }\n") // it has no pi
	findings := run()
	wantModels(t, findings)
	if got := line(t, findings, "tools", "pi"); !strings.HasPrefix(got, "warn pi: not found on PATH") {
		t.Error(got)
	}
}

func TestSubagentModels(t *testing.T) {
	setupModels(t, "", "coordinator.harness=fx", "coordinator.model=zai/glm-4.7", "builder.model=zai/glm-4.4", "models.reviewer=")
	wantModels(t, run(),
		"ok fx: fx models --json lists 3 models; 1 of the 2 in use is among them",
		`warn fx: "zai/glm-4.4" isn't a model that fx lists; the closest are zai/glm-5.4 and zai/glm-4.7; used by the builder [correct profiles.test.roles.builder.model`+inProfile+", unless fx takes it without listing it]")
}

// A models table with an error is the config group's finding.
func TestModelsOfAnInvalidTable(t *testing.T) {
	_, _, log := setupModels(t, "[harnesses.agy.models]\nformat = \"xml\"\n", "reviewer.model=gemini-4-neon")
	findings := run()
	wantIn(t, findings, "models")
	if got := line(t, findings, "config", "harnesses.agy.models.format"); !strings.HasPrefix(got, "fail ") || calls(t, log, agyCalls) != 0 {
		t.Error(got)
	}
}

// --set gives every role the model, so the profile and the task have nothing of their own to correct.
func TestUnlistedModelFromASetting(t *testing.T) {
	testutil.RequireGit(t)
	e, _, _ := setupModels(t, `
[profiles.p.roles]
reviewer = { effort = "low" }
`)
	newTask(t, e, "a", task.File{
		DefaultProfile: &task.DefaultProfile{Name: "old", Roles: config.RoleOverrides{
			"coordinator": {"harness": "claude-code"}, "reviewer": {"harness": "agy", "effort": "low"},
		}},
		Roles: config.RoleOverrides{"coordinator": {"harness": "claude-code"}},
	})
	const start = `warn agy: "gemini-4-neno" isn't a model that agy lists; the closest is gemini-4-neon; used by the reviewer [correct roles.reviewer.model in `
	const unless = ", unless agy takes it without listing it]"
	wantModels(t, run("roles.reviewer.model=gemini-4-neno"), start+"--set"+unless)
	t.Setenv("MH_SET", "roles.reviewer.model=gemini-4-neno")
	wantModels(t, run(), start+"MH_SET"+unless)

	// The efforts have keys of their own, and that's what counts if one is wrong.
	t.Setenv("MH_SET", "roles.reviewer.model=gemini-4-carbon")
	testutil.SetProfile(t, e, "reviewer.effort=xhigh")
	write(t, e.ConfigFile, "[profiles.p.roles]\nreviewer = { effort = \"xhigh\" }\n[profiles.q.roles]\nbuilder = { effort = \"low\" }\n")
	wantModels(t, run(),
		`warn agy: agy lists "gemini-4-carbon" only with the efforts low, medium and high, not with xhigh; used by the reviewer and profile p's reviewer `+
			"[correct profiles.test.roles.reviewer.effort"+inProfile+" and profiles.p.roles.reviewer.effort with mh config edit"+unless)
}

// The default profile's effort can be right for the model that the role has there.
func TestInheritedEffort(t *testing.T) {
	testutil.RequireGit(t)
	e, _, _ := setupModels(t, `
[profiles.p.roles]
reviewer = { harness = "agy", model = "gemini-4-neon" }
`, "reviewer.harness=claude-code", "reviewer.run_as=process", "reviewer.effort=max")
	const (
		start  = `warn agy: agy lists "gemini-4-neon" only with the efforts low and high, not with max; used by `
		own    = "set profiles.p.roles.reviewer.effort with mh profile set p --role reviewer.effort=<value>"
		unless = ", unless agy takes it without listing it]"
	)
	wantModels(t, run(), start+"profile p's reviewer ["+own+unless)

	// A task without a copy of the default profile inherits it too.
	newTask(t, e, "a", task.File{Roles: config.RoleOverrides{
		"coordinator": {"harness": "claude-code"}, "reviewer": {"harness": "agy", "model": "gemini-4-neon"},
	}})
	wantModels(t, run(), start+"profile p's reviewer and task a's reviewer ["+own+" and roles.reviewer.effort with mh task roles a --role reviewer.effort=<value>"+unless)
	remove(t, filepath.Join(e.Home, "Code", "tasks", "a"))

	// With the configured role's model, it's the default profile's effort that's wrong.
	testutil.SetProfile(t, e, "reviewer.harness=agy", "reviewer.model=gemini-4-neon", "reviewer.run_as=")
	wantModels(t, run(), start+"the reviewer [correct profiles.test.roles.reviewer.effort"+inProfile+unless)
	testutil.SetProfile(t, e, "reviewer.model=gemini-4-carbon")
	wantModels(t, run(),
		`warn agy: agy lists "gemini-4-carbon" only with the efforts low, medium and high, not with max; used by the reviewer [correct profiles.test.roles.reviewer.effort`+inProfile+unless,
		start+"profile p's reviewer ["+own+unless)

	wantModels(t, run("roles.reviewer.effort=xhigh"),
		`warn agy: agy lists "gemini-4-carbon" only with the efforts low, medium and high, not with xhigh; used by the reviewer [correct roles.reviewer.effort in --set`+unless,
		strings.Replace(start, "max", "xhigh", 1)+"profile p's reviewer [correct roles.reviewer.effort in --set"+unless)
}

// The default profile's model can be right for a subagent there, and not for the process that inherits it.
func TestInheritedSubagentModel(t *testing.T) {
	testutil.RequireGit(t)
	e, _, _ := setupModels(t, `
[models]
tier = "pro"
[profiles.p.roles]
coordinator = { harness = "claude-code" }
`, "coordinator.harness=agy", "builder.harness=agy", "builder.model=pro", "reviewer.effort=")
	const (
		start   = `warn agy: "pro"`
		usedBy  = " isn't a model that agy lists; it lists none with a similar name; used by profile p's builder"
		builder = "set profiles.p.roles.builder.model with mh profile set p --role builder.model=<value>"
		unless  = ", unless agy takes it without listing it; agy models prints those that it lists]"
	)
	wantModels(t, run(), start+usedBy+" ["+builder+unless)

	newTask(t, e, "a", task.File{Roles: config.RoleOverrides{"coordinator": {"harness": "claude-code"}}})
	wantModels(t, run(), start+usedBy+" and task a's builder ["+builder+" and roles.builder.model with mh task roles a --role builder.model=<value>"+unless)
	remove(t, filepath.Join(e.Home, "Code", "tasks", "a"))

	// The alias is right for the default profile, too.
	testutil.SetProfile(t, e, "builder.model=tier")
	wantModels(t, run(), start+" (alias tier)"+usedBy+" ["+builder+unless)
}

func TestModelsUsedWithoutAnEffort(t *testing.T) {
	setupModels(t, "", "reviewer.model=gemini-4-neon", "reviewer.effort=")
	const without = "ok agy: agy models lists 6 models; gemini-4-neon is listed only with an effort, and used without one"
	wantModels(t, run(), without)
	wantModels(t, run("roles.explorer.harness=agy", "roles.explorer.model=gemini-4-carbon"),
		"ok agy: agy models lists 6 models; gemini-4-carbon and gemini-4-neon are listed only with an effort, and used without one")
}

// tools only checks the harness's own command, so a missing one of the list is said here.
func TestMissingListCommand(t *testing.T) {
	_, lists, _ := setupModels(t, `
[harnesses.agy.models]
argv = ["agy-wraper", "models"]
`, "reviewer.model=gemini-4-noen")
	const missing = `warn agy: not compared: agy-wraper models can't run: exec: "agy-wraper": executable file not found in $PATH [install agy-wraper, or correct harnesses.agy.models.argv with mh config edit]`
	wantModels(t, run(), missing)

	testutil.StubAgent(t, "agy-wraper")
	write(t, filepath.Join(lists, "agy-wraper"), "gemini-4-neon-low\n")
	if got := in(run(), "models"); len(got) != 1 || !strings.Contains(got[0], "the closest is gemini-4-neon;") {
		t.Errorf("with the wrapper: %q", got)
	}
}
