package config_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
)

type overrides = config.RoleOverrides

// registerOther adds an interactive harness that takes any model and has no default of its own.
func registerOther(t *testing.T) {
	t.Helper()
	t.Cleanup(config.RegisterInteractive("other", config.InteractiveHarness{
		Rule: func(m string) (string, error) { return m, nil },
	}))
}

func withTask(t *testing.T, l *config.Loaded, roles overrides) *config.Loaded {
	t.Helper()
	got, err := l.WithTask(ctx, "ABC-1-x", roles)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func checkSources(t *testing.T, l *config.Loaded, want map[string]string) {
	t.Helper()
	for key, src := range want {
		if got := l.Sources[key]; got != src {
			t.Errorf("source of %s = %q, want %q", key, got, src)
		}
	}
}

func TestTaskLayerOrder(t *testing.T) {
	e := setup(t, map[string]string{"config.d/10-a.toml": `
bogus = 1
[repos.r]
path = "/nonexistent/r"
[roles.coordinator]
effort = "low"
[roles.builder]
model = "haiku"
[roles.reviewer]
model = "from-file"
effort = "low"
`})
	t.Setenv("MH_SET", "roles.reviewer.model=from-env")
	l := mustLoad(t, "roles.explorer.model=haiku")
	if len(l.Warnings) != 2 {
		t.Errorf("load warnings = %q", l.Warnings)
	}
	got := withTask(t, l, overrides{
		"builder":  {"model": "sonnet"},
		"explorer": {"model": "sonnet"},
		"reviewer": {"model": "from-task", "effort": ""},
	})
	r := got.Config.Roles
	if r.Builder.Model != "sonnet" || r.Explorer.Model != "haiku" || r.Reviewer.Model != "from-env" ||
		r.Reviewer.Effort != "" || r.Coordinator.Effort != "low" {
		t.Errorf("roles = %+v", r)
	}
	if got.Models != (config.SubagentModels{Builder: "sonnet", Explorer: "haiku"}) {
		t.Errorf("models = %+v", got.Models)
	}
	checkSources(t, got, map[string]string{
		"roles.builder.model":      "task ABC-1-x",
		"roles.explorer.model":     config.SourceFlag,
		"roles.reviewer.model":     config.SourceEnv,
		"roles.reviewer.effort":    "task ABC-1-x",
		"roles.coordinator.effort": filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "10-a.toml"),
		"roles.coordinator.model":  config.SourceDefault,
	})
	if len(got.Warnings) != 0 {
		t.Errorf("warnings repeated: %q", got.Warnings)
	}
	if got.ConfigFile != l.ConfigFile || got.ReposFile != l.ReposFile || !strings.HasPrefix(got.Config.Paths.TasksDir, e.Home) {
		t.Errorf("config file %q, repos file %q, paths %+v", got.ConfigFile, got.ReposFile, got.Config.Paths)
	}
	var b bytes.Buffer
	if err := got.WriteTOML(&b); err != nil || !strings.Contains(b.String(), "model = \"sonnet\"  # task ABC-1-x\n") {
		t.Errorf("config show, %v:\n%s", err, b.String())
	}

	// A second task layer replaces the first, and the original is untouched.
	again := withTask(t, got, overrides{"reviewer": {"effort": "medium"}})
	if r := again.Config.Roles; r.Builder.Model != "haiku" || r.Reviewer.Effort != "medium" {
		t.Errorf("replaced layer: roles = %+v", r)
	}
	if l.Config.Roles.Builder.Model != "haiku" || l.Config.Roles.Reviewer.Effort != "low" {
		t.Errorf("WithTask changed its receiver: %+v", l.Config.Roles)
	}
}

func TestWithTaskErrors(t *testing.T) {
	setup(t, nil)
	l := mustLoad(t)
	if got, err := l.WithTask(ctx, "t1", overrides{"reviewer": {"timeout": "1h"}}); got != nil || err == nil ||
		!strings.Contains(err.Error(), "task t1: roles.reviewer.timeout: ") {
		t.Errorf("bad key: %v, %v", got != nil, err)
	}
	for _, c := range []struct {
		roles overrides
		want  string
	}{
		{overrides{"coordinator": {"harness": "fake"}}, `roles.coordinator.harness (from task t1): "fake" can't run the coordinator`},
		{overrides{"builder": {"model": "gpt-9"}}, `roles.builder.model (from task t1): "gpt-9" isn't a Claude model`},
		{overrides{"reviewer": {"harness": "nope"}}, `roles.reviewer.harness (from task t1): no harness named "nope"`},
	} {
		got, err := l.WithTask(ctx, "t1", c.roles)
		if got == nil || err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: loaded %v, error %v; want %q", c.roles, got != nil, err, c.want)
		}
	}
}

func TestCheckAndParseRole(t *testing.T) {
	for _, r := range []overrides{
		nil,
		{"coordinator": {"harness": "", "model": "", "effort": ""}, "reviewer": {"harness": "x", "model": "x", "effort": "x"}},
		{"builder": {"model": "x"}, "explorer": {"model": "x"}},
	} {
		if err := r.Check(); err != nil {
			t.Errorf("%v: %v", r, err)
		}
	}
	for _, c := range []struct {
		roles overrides
		want  string
	}{
		{overrides{"builder": {"harness": "x"}}, "roles.builder.harness: can't be overridden; for the builder, only model can"},
		{overrides{"coordinator": {"timeout": "x"}}, "roles.coordinator.timeout: can't be overridden; for the coordinator, only harness, model, effort can"},
		{overrides{"planner": {}}, "roles.planner: unknown role; want one of builder, coordinator, explorer, reviewer"},
		{overrides{"reviewer": {"b": "", "a": ""}, "builder": {"model": ""}}, "roles.reviewer.a: "},
	} {
		if err := c.roles.Check(); err == nil || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%v: error = %v, want %q", c.roles, err, c.want)
		}
	}

	for in, want := range map[string][3]string{
		"reviewer.model=opus":  {"reviewer", "model", "opus"},
		"coordinator.model=":   {"coordinator", "model", ""},
		"builder.model= a=b ":  {"builder", "model", "a=b"},
		"coordinator.effort=1": {"coordinator", "effort", "1"},
	} {
		role, key, value, err := config.ParseRole(in)
		if got := [3]string{role, key, value}; err != nil || got != want {
			t.Errorf("ParseRole(%q) = %q, %v", in, got, err)
		}
	}
	for in, want := range map[string]string{
		"reviewer.model":         "want <role>.<key>=<value>",
		"model=opus":             "want <role>.<key>=<value>",
		"roles.reviewer.model=x": "want <role>.<key>=<value>",
		"reviewer..model=x":      "want <role>.<key>=<value>",
		"reviewer.timeout=1m":    "roles.reviewer.timeout: can't be overridden",
		"planner.model=x":        "unknown role",
	} {
		if _, _, _, err := config.ParseRole(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ParseRole(%q): error = %v, want %q", in, err, want)
		}
	}
}

// A model never carries over to a harness it wasn't chosen for.
func TestHarnessChangeResetsModels(t *testing.T) {
	const otherConfig = `
[roles.coordinator]
harness = "other"
model = "gemini-pro"
effort = "low"
[roles.builder]
model = "gemini-pro"
[roles.explorer]
model = "gemini-flash"
[roles.reviewer]
model = "gemini-pro"
`
	type models struct{ coordinator, builder, explorer, reviewer string }
	for _, c := range []struct {
		name, config string
		sets         []string
		roles        overrides
		want         models
		sources      map[string]string
	}{
		{
			name: "coordinator harness only", config: "[roles.reviewer]\nmodel = \"r\"\n",
			roles: overrides{"coordinator": {"harness": "other"}}, want: models{"", "", "", "r"},
			sources: map[string]string{
				"roles.coordinator.harness": "task ABC-1-x", "roles.coordinator.model": "default for other",
				"roles.builder.model": "default for other", "roles.explorer.model": "default for other",
				"roles.coordinator.effort": config.SourceDefault,
			},
		},
		{
			name:  "overridden models stay",
			roles: overrides{"coordinator": {"harness": "other"}, "builder": {"model": "gemini-pro"}},
			want:  models{"", "gemini-pro", "", "reviewer"},
			sources: map[string]string{
				"roles.builder.model": "task ABC-1-x", "roles.explorer.model": "default for other",
			},
		},
		{
			name:  "a coordinator model doesn't keep the subagents'",
			roles: overrides{"coordinator": {"harness": "other", "model": "gemini-pro"}},
			want:  models{"gemini-pro", "", "", "reviewer"},
		},
		{
			name: "drift: the config moved to another harness", config: otherConfig,
			roles: overrides{"coordinator": {"harness": "claude-code"}}, want: models{"opus", "opus", "opus", "gemini-pro"},
			sources: map[string]string{"roles.coordinator.model": "default for claude-code"},
		},
		{
			name: "same harness", config: otherConfig,
			roles: overrides{"coordinator": {"harness": "other"}}, want: models{"gemini-pro", "gemini-pro", "gemini-flash", "gemini-pro"},
		},
		{
			name: "reviewer", config: "[roles.reviewer]\nmodel = \"r\"\n",
			roles: overrides{"reviewer": {"harness": "fake"}}, want: models{"strongest", "strongest", "strongest", ""},
			sources: map[string]string{"roles.reviewer.model": "default for fake", "roles.reviewer.effort": config.SourceDefault},
		},
		{
			name:  "reviewer with a model",
			roles: overrides{"reviewer": {"harness": "fake", "model": "x"}}, want: models{"strongest", "strongest", "strongest", "x"},
		},
		{
			name: "--set wins over the default", sets: []string{"roles.coordinator.model=flag"},
			roles: overrides{"coordinator": {"harness": "other"}}, want: models{"flag", "", "", "reviewer"},
		},
		{
			name: "--set merges key by key", sets: []string{"roles.coordinator.harness=other", "roles.reviewer.harness=fake"},
			want: models{"strongest", "strongest", "strongest", "reviewer"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			registerOther(t)
			setup(t, map[string]string{"config.toml": c.config})
			l := withTask(t, mustLoad(t, c.sets...), c.roles)
			r := l.Config.Roles
			if got := (models{r.Coordinator.Model, r.Builder.Model, r.Explorer.Model, r.Reviewer.Model}); got != c.want {
				t.Errorf("models = %+v, want %+v", got, c.want)
			}
			checkSources(t, l, c.sources)
		})
	}
}

func TestOverride(t *testing.T) {
	registerOther(t)
	setup(t, nil)
	l := mustLoad(t)
	other := overrides{
		"coordinator": {"harness": "other", "model": "gemini-pro", "effort": "low"},
		"builder":     {"model": "gemini-flash"},
		"reviewer":    {"harness": "fake", "model": "r"},
	}
	for _, c := range []struct {
		name             string
		base, over, want overrides
	}{
		{"nothing", nil, nil, overrides{}},
		{"no base", nil, overrides{"builder": {"model": "sonnet"}}, overrides{"builder": {"model": "sonnet"}}},
		{"same harness", other, overrides{"coordinator": {"harness": "other"}, "reviewer": {"effort": ""}}, overrides{
			"coordinator": {"harness": "other", "model": "gemini-pro", "effort": "low"},
			"builder":     {"model": "gemini-flash"},
			"reviewer":    {"harness": "fake", "model": "r", "effort": ""},
		}},
		{"another coordinator harness", other, overrides{"coordinator": {"harness": "claude-code"}}, overrides{
			"coordinator": {"harness": "claude-code", "effort": "low"},
			"reviewer":    {"harness": "fake", "model": "r"},
		}},
		{"with new models", other, overrides{"coordinator": {"harness": "claude-code", "model": "sonnet"}, "builder": {"model": "haiku"}}, overrides{
			"coordinator": {"harness": "claude-code", "model": "sonnet", "effort": "low"},
			"builder":     {"model": "haiku"},
			"reviewer":    {"harness": "fake", "model": "r"},
		}},
		{"another reviewer harness", other, overrides{"reviewer": {"harness": "agy"}}, overrides{
			"coordinator": {"harness": "other", "model": "gemini-pro", "effort": "low"},
			"builder":     {"model": "gemini-flash"},
			"reviewer":    {"harness": "agy"},
		}},
		// Without a harness in base, its models were chosen for the config's.
		{"harness only in the config", overrides{"coordinator": {"model": "sonnet"}, "builder": {"model": "haiku"}},
			overrides{"coordinator": {"harness": "other"}}, overrides{"coordinator": {"harness": "other"}}},
		{"the config's harness", overrides{"coordinator": {"model": "sonnet"}},
			overrides{"coordinator": {"harness": "claude-code"}}, overrides{"coordinator": {"harness": "claude-code", "model": "sonnet"}}},
	} {
		if got := l.Override(c.base, c.over); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if other["coordinator"]["model"] != "gemini-pro" || other["reviewer"]["harness"] != "fake" {
		t.Errorf("Override changed its base: %v", other)
	}

	// A profile with --role on top, all the way through the task layer.
	r := withTask(t, l, l.Override(other, overrides{"coordinator": {"harness": "claude-code"}})).Config.Roles
	if r.Coordinator.Model != "strongest" || r.Coordinator.Effort != "low" || r.Builder.Model != "strongest" || r.Reviewer.Harness != "fake" {
		t.Errorf("roles = %+v", r)
	}
}

func TestHarness(t *testing.T) {
	registerOther(t)
	setup(t, nil)
	other := overrides{"coordinator": {"harness": "other"}}
	for _, c := range []struct {
		set   string
		roles overrides
		want  string
	}{
		{"", nil, "claude-code"},
		{"", overrides{"coordinator": {"model": "opus"}}, "claude-code"},
		{"", other, "other"},
		{"roles.coordinator.harness=claude-code", other, "claude-code"},
	} {
		t.Setenv("MH_SET", c.set)
		if got := mustLoad(t).Harness("coordinator", c.roles); got != c.want {
			t.Errorf("MH_SET=%s with %v: %q, want %q", c.set, c.roles, got, c.want)
		}
	}
}

func TestEmptyCoordinatorModel(t *testing.T) {
	registerOther(t)
	setup(t, nil)
	for _, sets := range [][]string{
		{"roles.coordinator.model="},
		{"roles.coordinator.model=reviewer"},
		{"roles.coordinator.harness=other", "roles.coordinator.model="},
	} {
		c := mustLoad(t, sets...).Config
		if m := c.ResolveModel(c.Roles.Coordinator.Model); m != "" {
			t.Errorf("%v: model = %q", sets, m)
		}
	}
}

func TestProfiles(t *testing.T) {
	registerOther(t)
	setup(t, map[string]string{"config.toml": `
[profiles.small.roles.coordinator]
harness = "other"
[profiles.full.roles.coordinator]
harness = "other"
model = "gemini-pro"
effort = ""
[profiles.full.roles.builder]
model = "gemini-flash"
[profiles.full.roles.reviewer]
harness = "fake"
[profiles.empty]
`})
	l := mustLoad(t)
	if len(l.Warnings) != 0 {
		t.Errorf("warnings = %q", l.Warnings)
	}
	want := overrides{
		"coordinator": {"harness": "other", "model": "gemini-pro", "effort": ""},
		"builder":     {"model": "gemini-flash"},
		"reviewer":    {"harness": "fake"},
	}
	if got := l.Config.Profiles["full"].Roles; !reflect.DeepEqual(got, want) {
		t.Errorf("profile = %v, want %v", got, want)
	}
	if l.Config.Profiles["empty"] == nil || l.Config.Roles.Coordinator.Harness != "claude-code" {
		t.Errorf("profiles = %v, roles = %+v", l.Config.Profiles, l.Config.Roles)
	}
}

func TestAgyProfiles(t *testing.T) {
	setup(t, map[string]string{"config.toml": `
[profiles.agy.roles.coordinator]
harness = "agy"
[profiles.agy.roles.reviewer]
harness = "claude-code"
[profiles.models.roles.coordinator]
harness = "agy"
model = "gemini-pro"
[profiles.models.roles.builder]
model = "flash"
`})
	l := mustLoad(t)
	for name, want := range map[string]config.SubagentModels{"agy": {}, "models": {Builder: "flash"}} {
		got := withTask(t, l, l.Config.Profiles[name].Roles)
		if got.Models != want || got.Config.Roles.Coordinator.Effort != "high" {
			t.Errorf("%s: models %+v, coordinator %+v", name, got.Models, got.Config.Roles.Coordinator)
		}
	}
	loadErr(t, `profiles.agy.roles.explorer.model (from --set): "opus" isn't a model agy subagents take`,
		"profiles.agy.roles.explorer.model=opus")
}

func TestProfileSurvivesUnrelatedSet(t *testing.T) {
	registerOther(t)
	setup(t, map[string]string{"config.toml": "[profiles.p.roles.coordinator]\nharness = \"claude-code\"\n"})
	// Over these, the profile would give Claude Code a gemini builder.
	mustLoad(t, "roles.coordinator.harness=other", "roles.builder.model=gemini-pro")
}

// The files' models were chosen for their coordinator harness, not the profile's.
func TestProfileResetsModels(t *testing.T) {
	registerOther(t)
	setup(t, map[string]string{"config.toml": `
[roles.coordinator]
harness = "other"
[roles.builder]
model = "gemini-pro"
[roles.explorer]
model = "gemini-pro"
[profiles.cc.roles.coordinator]
harness = "claude-code"
`})
	mustLoad(t)
	loadErr(t, `profiles.cc.roles.builder.model (from --set): "gemini-pro" isn't a Claude model`,
		"profiles.cc.roles.builder.model=gemini-pro")
}

func TestProfilesFromSets(t *testing.T) {
	registerOther(t)
	e := setup(t, map[string]string{"config.toml": "[profiles.p.roles.coordinator]\nharness = \"claude-code\"\n"})
	l := mustLoad(t, "profiles.new.roles.coordinator.harness=other", "profiles.new.roles.builder.model=gemini-pro",
		"roles.builder.model=haiku", "models.strongest=sonnet")
	if got := l.Config.Profiles["new"].Roles["builder"]["model"]; got != "gemini-pro" {
		t.Errorf("builder model = %q", got)
	}
	for set, want := range map[string]string{
		"profiles.bad.roles.builder.harness=agy":    "profiles.bad.roles.builder.harness (from %s): can't be overridden",
		"profiles.bad.roles.planner.model=opus":     "profiles.bad.roles.planner (from %s): unknown role",
		"profiles.p.roles.coordinator.harness=nope": `profiles.p.roles.coordinator.harness (from %s): "nope" can't run the coordinator`,
		"profiles.p.roles.reviewer.harness=nope":    `profiles.p.roles.reviewer.harness (from %s): no harness named "nope"`,
		`profiles."a.b".roles.explorer.model=gpt-9`: `profiles."a.b".roles.explorer.model (from %s): "gpt-9" isn't a Claude model`,
	} {
		loadErr(t, fmt.Sprintf(want, config.SourceFlag), set)
		t.Setenv("MH_SET", set)
		loadErr(t, fmt.Sprintf(want, config.SourceEnv))
		t.Setenv("MH_SET", "")
	}

	// A --set can also repair a file's profile.
	if err := os.WriteFile(e.ConfigFile, []byte("[profiles.p.roles.builder]\nmodel = \"gpt-9\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	loadErr(t, "profiles.p.roles.builder.model (from "+e.ConfigFile+")")
	mustLoad(t, "profiles.p.roles.builder.model=opus")
}

func TestProfileErrors(t *testing.T) {
	e := setup(t, map[string]string{
		"config.toml": `
[models]
gem = "gemini-pro"
[profiles.a.roles.builder]
model = "gem"
[profiles.b.roles.builder]
harness = "agy"
[profiles."c.d".roles.coordinator]
harness = "fake"
[profiles.e.roles.planner]
`,
		"config.d/10-b.toml": `
[profiles.a.roles.reviewer]
harness = "nope"
[profiles.f.roles.planner]
model = "opus"
`,
	})
	more := filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "10-b.toml")
	for _, want := range []string{
		"profiles.a.roles.builder.model (from " + e.ConfigFile + `): "gemini-pro" (alias models.gem, from ` + e.ConfigFile + ") isn't a Claude model",
		"profiles.a.roles.reviewer.harness (from " + more + `): no harness named "nope"`,
		"profiles.b.roles.builder.harness (from " + e.ConfigFile + "): can't be overridden",
		`profiles."c.d".roles.coordinator.harness (from ` + e.ConfigFile + `): "fake" can't run the coordinator`,
		"profiles.e.roles.planner (from " + e.ConfigFile + "): unknown role",
		"profiles.f.roles.planner (from " + more + "): unknown role",
	} {
		loadErr(t, want)
	}

	// The config's own role errors aren't repeated for each profile.
	setup(t, map[string]string{"config.toml": `
[roles.builder]
model = "gpt-9"
[profiles.a.roles.reviewer]
model = "x"
`})
	_, err := config.Load(ctx, config.Options{})
	if err == nil || !strings.Contains(err.Error(), "roles.builder.model") || strings.Contains(err.Error(), "profiles.") {
		t.Errorf("error = %v", err)
	}

	setup(t, map[string]string{"config.toml": "[profiles.a.roles.builder]\nmodel = 3\n"})
	loadErr(t, "config.toml")
}
