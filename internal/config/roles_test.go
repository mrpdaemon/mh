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
		Rule:      func(m string) (string, error) { return m, nil },
		Subagents: true,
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
		{overrides{"builder": {"model": "gpt-9"}}, `roles.builder: can't be a subagent, since its model "gpt-9" isn't a Claude model`},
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
		{"coordinator": {"harness": "", "model": "", "effort": ""}, "reviewer": {"harness": "x", "model": "x", "effort": "x", "run_as": "x", "permissions": "x"}},
		{"builder": {"harness": "x", "model": "x", "effort": "x", "run_as": "x", "permissions": "x"}, "explorer": {"harness": "", "run_as": ""}},
	} {
		if err := r.Check(); err != nil {
			t.Errorf("%v: %v", r, err)
		}
	}
	for _, c := range []struct {
		roles overrides
		want  string
	}{
		{overrides{"builder": {"timeout": "x"}}, "roles.builder.timeout: can't be overridden; for the builder, only harness, model, effort, run_as, permissions can"},
		{overrides{"coordinator": {"run_as": "x"}}, "roles.coordinator.run_as: can't be overridden; for the coordinator, only harness, model, effort can"},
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
		{"a builder's own harness", overrides{"builder": {"model": "haiku"}, "explorer": {"model": "haiku"}},
			overrides{"builder": {"harness": "fake"}}, overrides{"builder": {"harness": "fake"}, "explorer": {"model": "haiku"}}},
		{"a builder with its own harness, and another coordinator's",
			overrides{"builder": {"harness": "fake", "model": "m"}, "explorer": {"model": "haiku"}}, overrides{"coordinator": {"harness": "other"}},
			overrides{"coordinator": {"harness": "other"}, "builder": {"harness": "fake", "model": "m"}}},
		{"back to the coordinator's harness", overrides{"builder": {"harness": "fake", "model": "m", "effort": "low"}},
			overrides{"builder": {"harness": ""}}, overrides{"builder": {"harness": "", "effort": "low"}}},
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

func TestRoleHarness(t *testing.T) {
	registerOther(t)
	setup(t, map[string]string{
		"config.toml":      "[roles.explorer]\nharness = \"fake\"\n[roles.reviewer]\nharness = \"\"\n",
		"config.d/10.toml": "[roles.builder]\nharness = \"fake\"\n",
		"config.d/20.toml": "[roles.builder]\nharness = \"\"\n",
	})
	l := mustLoad(t, "roles.explorer.harness=agy")
	roles := overrides{"coordinator": {"harness": "other"}, "explorer": {"harness": ""}}
	for role, want := range map[string]struct{ config, file, task, own string }{
		"coordinator": {"claude-code", "claude-code", "other", "other"},
		"builder":     {"claude-code", "claude-code", "other", ""},
		"explorer":    {"agy", "fake", "agy", "agy"},
		"reviewer":    {"claude-code", "claude-code", "other", ""},
	} {
		got := want
		got.config, got.file = l.Config.RoleHarness(role), l.FileHarness(role, nil)
		got.task, got.own = l.Harness(role, roles), l.OwnHarness(role, roles)
		if got != want {
			t.Errorf("%s: %+v, want %+v", role, got, want)
		}
	}
	if got := l.FileHarness("explorer", roles); got != "other" {
		t.Errorf("explorer without --set: %q", got)
	}
}

func TestRoleKeyValues(t *testing.T) {
	registerOther(t)
	setup(t, map[string]string{"config.toml": "[harnesses.custom.headless]\nargv = [\"custom\", \"@access\", \"{prompt}\"]\naccess.full = []\nprompt_via = \"arg\"\noutput.format = \"text\"\n"})
	for _, role := range []string{"builder", "explorer", "reviewer"} {
		mustLoad(t, "roles."+role+".run_as=process", "roles."+role+".permissions=full", "roles."+role+".timeout=90s", "roles."+role+".effort=low")
		mustLoad(t, "roles."+role+".run_as=", "roles."+role+".permissions=auto")
		mustLoad(t, "roles."+role+".harness=custom", "roles."+role+".model=any/model")
		for set, want := range map[string]string{
			"harness=nope":     `no harness named "nope"`,
			"run_as=thread":    `"thread" must be one of subagent, process`,
			"permissions=none": `"none" must be one of auto, full`,
			"timeout=soon":     `"soon" is not a positive duration`,
			"timeout=-1m":      `"-1m" is not a positive duration`,
			"timeout=":         `"" is not a positive duration`,
		} {
			key, _, _ := strings.Cut(set, "=")
			loadErr(t, "roles."+role+"."+key+" (from --set): "+want, "roles."+role+"."+set)
		}
		loadErr(t, `profiles.p.roles.`+role+`.run_as (from --set): "x" must be one of`, "profiles.p.roles."+role+".run_as=x")
	}
	mustLoad(t, "roles.coordinator.harness=other", "roles.coordinator.model=", "roles.builder.harness=other") // without a harnesses table
}

// The rule about models and harnesses is the same in every layer below MH_SET
// and --set.
func TestLayersResetModels(t *testing.T) {
	const (
		file, more = "config.toml", "config.d/10-more.toml"
		kept       = "strongest"
		ccDefault  = "default for claude-code"
	)
	type models struct{ coordinator, builder, explorer, reviewer string }
	for _, c := range []struct {
		name, config, more string
		profile, task      overrides
		env                string
		sets               []string
		want               models
		sources            map[string]string // of role.model; a file by its name here
		reviewer           string            // the resolved model, if not empty
	}{
		{name: "the coordinator's harness", config: "coordinator.harness = 'agy'", want: models{"", "", "", "reviewer"},
			sources: map[string]string{"coordinator": "default for agy", "builder": "default for agy", "explorer": "default for agy", "reviewer": "default"}},
		{name: "a builder's harness", config: "builder.harness = 'fake'", want: models{kept, "", kept, "reviewer"},
			sources: map[string]string{"coordinator": "default", "builder": "default for fake", "explorer": "default"}},
		{name: "a harness with a model", config: "coordinator = {harness = 'agy', model = 'gem'}\nbuilder = {harness = 'fake', model = 'm'}", want: models{"gem", "m", "", "reviewer"},
			sources: map[string]string{"coordinator": file, "builder": file, "explorer": "default for agy"}},
		{name: "a model above the harness", config: "builder.harness = 'fake'", more: "builder.model = 'm'", want: models{kept, "m", kept, "reviewer"},
			sources: map[string]string{"builder": more}},
		{name: "a model below the harness", config: "builder.model = 'haiku'", more: "builder.harness = 'fake'", want: models{kept, "", kept, "reviewer"},
			sources: map[string]string{"builder": "default for fake"}},
		{name: "another harness in config.d", config: "builder = {harness = 'fake', model = 'm'}", more: "builder.harness = 'agy'", want: models{kept, "", kept, "reviewer"},
			sources: map[string]string{"builder": "default for agy"}},
		{name: "the same harness in config.d", config: "builder = {harness = 'fake', model = 'm'}", more: "builder.harness = 'fake'", want: models{kept, "m", kept, "reviewer"},
			sources: map[string]string{"builder": file}},
		{name: "the coordinator's harness by name", config: "builder = {model = 'haiku'}", more: "builder.harness = 'claude-code'", want: models{kept, "haiku", kept, "reviewer"},
			sources: map[string]string{"builder": file}},
		{name: "back to the coordinator's harness", config: "builder = {harness = 'fake', model = 'm'}", more: "builder.harness = ''", want: models{kept, "opus", kept, "reviewer"},
			sources: map[string]string{"builder": ccDefault}},
		{name: "there and back", config: "coordinator.harness = 'agy'", more: "coordinator.harness = 'claude-code'", want: models{"opus", "opus", "opus", "reviewer"},
			sources: map[string]string{"coordinator": ccDefault, "builder": ccDefault}},
		{name: "a profile keeps a builder with its own harness", config: "builder = {harness = 'fake', model = 'm'}", profile: overrides{"coordinator": {"harness": "agy"}},
			want: models{"", "m", "", "reviewer"}, sources: map[string]string{"builder": file, "explorer": "default for agy"}},
		{name: "a builder's harness in a profile", profile: overrides{"builder": {"harness": "fake"}, "explorer": {"harness": "fake", "model": "m"}},
			want: models{kept, "", "m", "reviewer"}, sources: map[string]string{"builder": "default for fake", "explorer": "profile p"}},
		{name: "a builder's harness in a task", config: "builder.model = 'haiku'", task: overrides{"builder": {"harness": "fake"}},
			want: models{kept, "", kept, "reviewer"}, sources: map[string]string{"builder": "default for fake"}},
		{name: "a task that follows the coordinator", config: "builder = {harness = 'fake', model = 'm'}", task: overrides{"builder": {"harness": "", "model": "sonnet"}},
			want: models{kept, "sonnet", kept, "reviewer"}, sources: map[string]string{"builder": "task ABC-1-x"}},
		{name: "a task moves every role", config: "reviewer.harness = ''", task: overrides{"coordinator": {"harness": "agy"}},
			want: models{"", "", "", ""}, sources: map[string]string{"coordinator": "default for agy", "reviewer": "default for agy"}},
		{name: "MH_SET merges key by key", env: "roles.builder.harness=fake", want: models{kept, kept, kept, "reviewer"},
			sources: map[string]string{"builder": "default"}},
		{name: "--set merges key by key", config: "builder.harness = 'fake'", sets: []string{"roles.builder.harness=agy", "roles.builder.model=pro"}, want: models{kept, "pro", kept, "reviewer"},
			sources: map[string]string{"builder": "--set"}},

		// The reviewer's own alias is meant for the harness it's set with.
		{name: "models.reviewer with the harness", config: "reviewer.harness = 'fake'\n[models]\nreviewer = 'x'", want: models{kept, kept, kept, "reviewer"},
			sources: map[string]string{"reviewer": "default"}},
		{name: "models.reviewer above the harness", config: "reviewer.harness = 'fake'", more: "[models]\nreviewer = 'x'", want: models{kept, kept, kept, "reviewer"},
			sources: map[string]string{"reviewer": "default"}},
		{name: "models.reviewer below the harness", config: "[models]\nreviewer = 'x'", more: "reviewer.harness = 'fake'", want: models{kept, kept, kept, ""},
			sources: map[string]string{"reviewer": "default for fake"}},
		{name: "models.reviewer with another reviewer model below", config: "reviewer.model = 'r'", more: "reviewer.harness = 'fake'\n[models]\nreviewer = 'x'", want: models{kept, kept, kept, ""},
			sources: map[string]string{"reviewer": "default for fake"}},
		{name: "models.reviewer, then a third harness", config: "reviewer.harness = 'fake'\n[models]\nreviewer = 'x'", more: "reviewer.harness = 'claude-code'", want: models{kept, kept, kept, ""},
			sources: map[string]string{"reviewer": ccDefault}},
		{name: "models.reviewer and a profile's harness", config: "reviewer.harness = 'fake'\n[models]\nreviewer = 'x'", profile: overrides{"reviewer": {"harness": "claude-code"}},
			want: models{kept, kept, kept, ""}, sources: map[string]string{"reviewer": ccDefault}},
		{name: "models.reviewer and a task's harness", config: "[models]\nreviewer = 'x'", task: overrides{"reviewer": {"harness": "fake"}},
			want: models{kept, kept, kept, ""}, sources: map[string]string{"reviewer": "default for fake"}},
		{name: "models.reviewer from --set over a file's harness", config: "reviewer.harness = 'fake'", sets: []string{"models.reviewer=x"},
			want: models{kept, kept, kept, "reviewer"}, sources: map[string]string{"reviewer": "default"}, reviewer: "x"},
		{name: "models.reviewer from MH_SET over a file's harness", config: "reviewer.harness = 'fake'\n[models]\nreviewer = 'y'", env: "models.reviewer=x",
			want: models{kept, kept, kept, "reviewer"}, sources: map[string]string{"reviewer": "default"}, reviewer: "x"},
		{name: "models.reviewer from --set over a profile's harness", config: "[models]\nreviewer = 'y'", profile: overrides{"reviewer": {"harness": "fake"}}, sets: []string{"models.reviewer=x"},
			want: models{kept, kept, kept, "reviewer"}, sources: map[string]string{"reviewer": "default"}, reviewer: "x"},
		{name: "models.reviewer from MH_SET over a task's harness", config: "reviewer.harness = 'fake'", task: overrides{"reviewer": {"harness": "claude-code", "run_as": "process"}}, env: "models.reviewer=x",
			want: models{kept, kept, kept, "reviewer"}, sources: map[string]string{"reviewer": "default"}, reviewer: "x"},
		{name: "models.reviewer from --set with another reviewer model below", config: "reviewer.model = 'r'", more: "reviewer.harness = 'fake'", sets: []string{"models.reviewer=x"},
			want: models{kept, kept, kept, ""}, sources: map[string]string{"reviewer": "default for fake"}},
		{name: "other aliases from --set aren't kept", config: "builder.harness = 'fake'", sets: []string{"models.strongest=opus", "models.reviewer=x"},
			want: models{kept, "", kept, "reviewer"}, sources: map[string]string{"builder": "default for fake"}, reviewer: "x"},
		{name: "other aliases aren't kept", config: "coordinator.harness = 'agy'\nbuilder = {harness = 'fake', model = 'reviewer'}\nexplorer.harness = 'fake'\nreviewer.run_as = 'process'\n[models]\nstrongest = 'x'\nreviewer = 'x'",
			more: "builder.harness = 'claude-code'", want: models{"", "opus", "", "reviewer"},
			sources: map[string]string{"coordinator": "default for agy", "builder": ccDefault, "explorer": "default for fake"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			// The cases write [roles] and TOML's literal strings for short.
			roles := func(s string) string { return "[roles]\n" + s + "\n" }
			e := setup(t, map[string]string{file: roles(c.config), more: roles(c.more)})
			t.Setenv("MH_SET", c.env)
			l := mustLoad(t, c.sets...)
			var err error
			if c.profile != nil {
				l, err = l.WithRoles(ctx, "profile p", c.profile)
			} else if c.task != nil {
				l, err = l.WithTask(ctx, "ABC-1-x", c.task)
			}
			if err != nil {
				t.Fatal(err)
			}
			r := l.Config.Roles
			if got := (models{r.Coordinator.Model, r.Builder.Model, r.Explorer.Model, r.Reviewer.Model}); got != c.want {
				t.Errorf("models = %+v, want %+v", got, c.want)
			}
			if got := l.Config.ResolveModel(r.Reviewer.Model); c.reviewer != "" && got != c.reviewer {
				t.Errorf("reviewer runs on %q, want %q", got, c.reviewer)
			}
			sources := map[string]string{}
			for role, source := range c.sources {
				if source == file || source == more {
					source = filepath.Join(filepath.Dir(e.ConfigFile), source)
				}
				sources["roles."+role+".model"] = source
			}
			checkSources(t, l, sources)
		})
	}
}

func TestSetHarnessResetsModels(t *testing.T) {
	e := setup(t, map[string]string{"config.toml": "[roles.reviewer]\nmodel = \"r\"\nrun_as = \"process\"\n"})
	if _, err := config.Set(ctx, []string{"roles", "coordinator", "harness"}, "agy", ""); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(e.ConfigFile); err != nil || strings.Contains(string(b), "strongest") || strings.Contains(string(b), "model = \"\"") {
		t.Errorf("%v:\n%s", err, b)
	}
	if got := mustLoad(t).Config.Roles.Coordinator; got != (config.CoordinatorRole{Harness: "agy", Effort: "high"}) {
		t.Errorf("coordinator = %+v", got)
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
	loadErr(t, `profiles.agy: the explorer can't be a subagent, since its model "opus" isn't a model agy subagents take`,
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
	loadErr(t, `profiles.cc: the builder can't be a subagent, since its model "gemini-pro" isn't a Claude model`,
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
		"profiles.bad.roles.builder.timeout=1h":     "profiles.bad.roles.builder.timeout (from %s): can't be overridden",
		"profiles.bad.roles.planner.model=opus":     "profiles.bad.roles.planner (from %s): unknown role",
		"profiles.p.roles.coordinator.harness=nope": `profiles.p.roles.coordinator.harness (from %s): "nope" can't run the coordinator`,
		"profiles.p.roles.reviewer.harness=nope":    `profiles.p.roles.reviewer.harness (from %s): no harness named "nope"`,
		`profiles."a.b".roles.explorer.run_as=x`:    `profiles."a.b".roles.explorer.run_as (from %s): "x" must be one of`,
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
	loadErr(t, `profiles.p: the builder can't be a subagent, since its model "gpt-9"`)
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
timeout = "1h"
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
		`(roles.builder.model = "gem" from profile a; models.gem = "gemini-pro" from ` + e.ConfigFile + "; ",
		"profiles.a.roles.reviewer.harness (from " + more + `): no harness named "nope"`,
		"profiles.b.roles.builder.timeout (from " + e.ConfigFile + "): can't be overridden",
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
