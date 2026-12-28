package config_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
)

// The outcomes of TestRunModes.
const (
	subagent    = "as a subagent (the coordinator's harness)"
	subagentSet = "as a subagent (set by run_as)"
	other       = "as a separate process (another harness than the coordinator's)"
	noSubagents = "as a separate process (fake has no subagents)"
	processSet  = "as a separate process (set by run_as)"

	withAuto = ", with auto permissions"
	withFull = ", with full permissions"

	errPrefix  = "error: "
	errOther   = errPrefix + "can't be a subagent, since it runs in"
	errNone    = errPrefix + "can't be a subagent, since \"fake\" has none"
	errProcess = errPrefix + "can't be a separate process, since"
	errUnknown = errPrefix + `no harness named "gone"`
	errRunAs   = errPrefix + `"thread" must be one of subagent, process`
)

// Every combination of the coordinator's harness, a role's harness and its run_as.
func TestRunModes(t *testing.T) {
	registerOther(t) // with subagents, but no headless table
	t.Cleanup(config.RegisterInteractive("fake", config.InteractiveHarness{}))
	t.Cleanup(config.RegisterInteractive("bare", config.InteractiveHarness{}))
	runAs := []string{"", "subagent", "process", "thread"}
	unknown := [4]string{errUnknown, errUnknown, errUnknown, errRunAs}
	normal := map[string][4]string{ // by the role's harness; "=" is the coordinator's name
		"":       {subagent, subagentSet, processSet, errRunAs},
		"=":      {subagent, subagentSet, processSet, errRunAs},
		"custom": {other, errOther, processSet, errRunAs},
		"bare":   {errProcess, errOther, errProcess, errRunAs},
		"gone":   unknown,
	}
	for coordinator, want := range map[string]map[string][4]string{
		"claude-code": normal,
		"agy":         normal,
		"fx":          normal,
		"fake": {
			"":       {noSubagents, errNone, processSet, errRunAs},
			"=":      {noSubagents, errNone, processSet, errRunAs},
			"custom": normal["custom"],
			"bare":   normal["bare"],
			"gone":   unknown,
		},
		"other": {
			"":       {subagent, subagentSet, errProcess, errRunAs},
			"=":      {subagent, subagentSet, errProcess, errRunAs},
			"custom": normal["custom"],
			"bare":   normal["bare"],
			"gone":   unknown,
		},
	} {
		for harness, outcomes := range want {
			if harness == "=" {
				harness = coordinator
			}
			for i, outcome := range outcomes {
				for _, role := range []string{"builder", "explorer", "reviewer"} {
					name := fmt.Sprintf("%s in %q, run_as %q, with %s", role, harness, runAs[i], coordinator)
					// The other roles are subagents, or processes in custom, whatever this one does.
					cfg := "[harnesses.custom.headless]\nargv = ['custom', '@access', '{prompt}']\naccess.full = []\nprompt_via = 'arg'\noutput.format = 'text'\n[roles]\n" +
						fmt.Sprintf("coordinator.harness = %q\n%s = {harness = %q, run_as = %q}\n", coordinator, role, harness, runAs[i])
					for _, r := range []string{"builder", "explorer", "reviewer"} {
						if r != role {
							cfg += r + ".harness = 'custom'\n"
						}
					}
					setup(t, map[string]string{"config.toml": cfg})
					checkRunMode(t, name, role, outcome)
				}
			}
		}
	}
}

func checkRunMode(t *testing.T, name, role, want string) {
	t.Helper()
	l, err := config.Load(ctx, config.Options{})
	if msg, ok := strings.CutPrefix(want, errPrefix); ok {
		if err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: error %v\nwant %s", name, err, msg)
		}
		return
	}
	if err != nil {
		t.Errorf("%s: %v", name, err)
		return
	}
	mode := l.RunMode(role)
	if mode.String() != want {
		t.Errorf("%s: %s\nwant %s", name, mode, want)
	}
	if got := l.RunModeWith(role, nil); got != mode {
		t.Errorf("%s: RunModeWith gives %+v, not %+v", name, got, mode)
	}
}

func TestRunModeWith(t *testing.T) {
	setup(t, map[string]string{"config.toml": "[roles.builder]\nharness = 'fake'\n"})
	l := mustLoad(t)
	if got := l.RunMode("builder"); got.As != config.RunProcess {
		t.Errorf("a builder in another harness: %+v", got)
	}
	if got := l.RunModeWith("builder", overrides{"builder": {"harness": ""}}); got.As != config.RunSubagent {
		t.Errorf("RunModeWith = %+v", got)
	}
	// The coordinator's harness can make a process of a role that names its own.
	setup(t, map[string]string{"config.toml": "[roles.builder]\nharness = 'claude-code'\n"})
	l = withTask(t, mustLoad(t), overrides{"coordinator": {"harness": "agy"}})
	if got := l.RunMode("builder"); got.As != config.RunProcess {
		t.Errorf("another coordinator: %+v", got)
	}
	// --set stays on top of a task.
	l = mustLoad(t, "roles.explorer.run_as=process")
	if got := l.RunModeWith("explorer", overrides{"explorer": {"run_as": "subagent"}}); got.As != config.RunProcess {
		t.Errorf("RunModeWith and --set = %+v", got)
	}
}

// An error about a combination of settings lists the ones that matter, each with
// the value that it has in the source it names.
func TestRunModeErrors(t *testing.T) {
	const (
		coordinator = "[roles.coordinator]\nharness = \"other\"\n"
		process     = "[roles.reviewer]\nrun_as = \"process\"\n"
		follows     = "[roles.reviewer]\nharness = \"\"\n"
		pOther      = "[profiles.p.roles.coordinator]\nharness = \"other\"\n"
		pFollows    = "[profiles.p.roles.reviewer]\nharness = \"\"\n"
		builder     = "[roles.builder]\nharness = \"claude-code\"\nrun_as = \"subagent\"\n"

		claudeModel = " isn't a Claude model; Claude Code subagents take opus, sonnet, haiku, fable, or an ID like claude-<family>-…"
		agyModel    = " isn't a model agy subagents take; use inherit, flash_lite, flash, pro, or an empty value for the coordinator's model"
		orProcess   = `; for another model, set roles.builder.run_as = "process"`
		pProcess    = `; for another model, set profiles.p.roles.builder.run_as = "process"`
		notHeadless = `can't be a separate process, since "other" isn't headless`
	)
	apart := func(builder, coordinator string) string {
		return fmt.Sprintf("can't be a subagent, since it runs in %q and the coordinator in %q", builder, coordinator)
	}
	for _, c := range []struct {
		name, config, more string
		sets               []string
		want               string // the key and message
		settings           string // FILE is config.toml, and MORE a file in config.d
	}{
		{"a profile's reviewer", coordinator + process, pFollows, nil, "profiles.p: the reviewer " + notHeadless,
			`roles.reviewer.harness = "" from profile p; roles.reviewer.run_as = "process" from FILE; roles.coordinator.harness = "other" from FILE`},
		{"a profile's reviewer from --set", coordinator + process, "", []string{"profiles.p.roles.reviewer.harness="}, "profiles.p: the reviewer " + notHeadless,
			`roles.reviewer.harness = "" from profile p; roles.reviewer.run_as = "process" from FILE; roles.coordinator.harness = "other" from FILE`},
		{"a profile's coordinator", process + "harness = \"\"\n", pOther, nil, "profiles.p: the reviewer " + notHeadless,
			`roles.reviewer.harness = "" from FILE; roles.reviewer.run_as = "process" from FILE; roles.coordinator.harness = "other" from profile p`},
		{"both in a profile", process, pOther + pFollows, nil, "profiles.p: the reviewer " + notHeadless,
			`roles.reviewer.harness = "" from profile p; roles.reviewer.run_as = "process" from FILE; roles.coordinator.harness = "other" from profile p`},
		{"the reviewer from --set", coordinator + process, "", []string{"roles.reviewer.harness="}, "roles.reviewer: " + notHeadless,
			`roles.reviewer.harness = "" from --set; roles.reviewer.run_as = "process" from FILE; roles.coordinator.harness = "other" from FILE`},
		{"the coordinator from --set", process + "harness = \"\"\n", "", []string{"roles.coordinator.harness=other"}, "roles.reviewer: " + notHeadless,
			`roles.reviewer.harness = "" from FILE; roles.reviewer.run_as = "process" from FILE; roles.coordinator.harness = "other" from --set`},
		{"the reviewer in config.d", coordinator + process, follows, nil, "roles.reviewer: " + notHeadless,
			`roles.reviewer.harness = "" from MORE; roles.reviewer.run_as = "process" from FILE; roles.coordinator.harness = "other" from FILE`},
		{"a reviewer in the coordinator's harness", coordinator + process, "", []string{"roles.reviewer.harness=other"}, "roles.reviewer: " + notHeadless,
			`roles.reviewer.harness = "other" from --set; roles.reviewer.run_as = "process" from FILE`},
		{"a process in another harness", "[roles.builder]\nharness = \"other\"\n", "", nil, "roles.builder: " + notHeadless,
			`roles.builder.harness = "other" from FILE; roles.coordinator.harness = "claude-code" from default`},
		{"a process from --set", coordinator, "", []string{"roles.builder.run_as=process"}, "roles.builder: " + notHeadless,
			`roles.builder.run_as = "process" from --set; roles.coordinator.harness = "other" from FILE`},
		{"a process whatever the coordinator's harness", "[roles.builder]\nharness = \"other\"\n", "", []string{"roles.builder.run_as=process"}, "roles.builder: " + notHeadless,
			`roles.builder.harness = "other" from FILE; roles.builder.run_as = "process" from --set`},
		{"a subagent, then another harness", "[roles.builder]\nrun_as = \"subagent\"\n", "[roles.builder]\nharness = \"agy\"\n", nil, "roles.builder: " + apart("agy", "claude-code"),
			`roles.builder.harness = "agy" from MORE; roles.builder.run_as = "subagent" from FILE; roles.coordinator.harness = "claude-code" from default`},
		{"another harness, then a subagent", "[roles.builder]\nharness = \"agy\"\n", "", []string{"roles.builder.run_as=subagent"}, "roles.builder: " + apart("agy", "claude-code"),
			`roles.builder.harness = "agy" from FILE; roles.builder.run_as = "subagent" from --set; roles.coordinator.harness = "claude-code" from default`},
		{"another coordinator for a subagent", builder, "[profiles.p.roles.coordinator]\nharness = \"agy\"\n", nil, "profiles.p: the builder " + apart("claude-code", "agy"),
			`roles.builder.harness = "claude-code" from FILE; roles.builder.run_as = "subagent" from FILE; roles.coordinator.harness = "agy" from profile p`},
		{"another coordinator for a process", coordinator + "[roles.builder]\nharness = \"other\"\n", "[profiles.p.roles.coordinator]\nharness = \"claude-code\"\n", nil,
			"profiles.p: the builder " + notHeadless, `roles.builder.harness = "other" from FILE; roles.coordinator.harness = "claude-code" from profile p`},
		{"a harness set twice, around run_as", "[roles.builder]\nharness = \"other\"\n", builder, []string{"roles.builder.harness=agy"}, "roles.builder: " + apart("agy", "claude-code"),
			`roles.builder.harness = "agy" from --set; roles.builder.run_as = "subagent" from MORE; roles.coordinator.harness = "claude-code" from default`},
		{"the default harness again", "[roles.builder]\nrun_as = \"subagent\"\nharness = \"agy\"\n", "[roles.coordinator]\nharness = \"claude-code\"\n", nil, "roles.builder: " + apart("agy", "claude-code"),
			`roles.builder.harness = "agy" from FILE; roles.builder.run_as = "subagent" from FILE; roles.coordinator.harness = "claude-code" from MORE`},
		{"a coordinator without subagents", "[roles]\ncoordinator.harness = \"solo\"\nexplorer.harness = \"fake\"\n", "", []string{"roles.builder.run_as=subagent"},
			`roles.builder: can't be a subagent, since "solo" has none`, `roles.builder.run_as = "subagent" from --set; roles.coordinator.harness = "solo" from FILE`},
		{"a reviewer under pi", "[roles.reviewer]\nharness = \"\"\nrun_as = \"subagent\"\n", "[profiles.p.roles.coordinator]\nharness = \"pi\"\n", nil,
			`profiles.p: the reviewer can't be a subagent, since "pi" has none`,
			`roles.reviewer.harness = "" from FILE; roles.reviewer.run_as = "subagent" from FILE; roles.coordinator.harness = "pi" from profile p`},
		{"a role that follows a coordinator without subagents", "[roles]\ncoordinator.harness = \"solo\"\nexplorer.harness = \"fake\"\n", "[roles.builder]\nharness = \"\"\n", nil,
			`roles.builder: can't be a separate process, since "solo" isn't headless`, `roles.builder.harness = "" from MORE; roles.coordinator.harness = "solo" from FILE`},
		{"a reviewer's model", "[roles.reviewer]\nharness = \"\"\nmodel = \"opus[1m]\"\n", "", nil,
			`roles.reviewer: can't be a subagent, since its model "opus[1m]"` + claudeModel + `; for another model, set roles.reviewer.run_as = "process"`,
			`roles.reviewer.model = "opus[1m]" from FILE; roles.reviewer.harness = "" from FILE; roles.coordinator.harness = "claude-code" from default`},
		{"a model where the role can't be a process", "[roles]\ncoordinator.harness = \"strict\"\nbuilder.harness = \"fake\"\nexplorer.harness = \"fake\"\n", "[roles.reviewer]\nharness = \"\"\nmodel = \"x\"\n", nil,
			`roles.reviewer: can't be a subagent, since its model "x" is bad`,
			`roles.reviewer.model = "x" from MORE; roles.reviewer.harness = "" from MORE; roles.coordinator.harness = "strict" from FILE`},
		{"a process's model for a subagent", "[roles.builder]\nrun_as = \"process\"\nmodel = \"gpt-9\"\n", "[profiles.p.roles.builder]\nrun_as = \"\"\n", nil,
			`profiles.p: the builder can't be a subagent, since its model "gpt-9"` + claudeModel + pProcess,
			`roles.builder.model = "gpt-9" from FILE; roles.builder.run_as = "" from profile p; roles.coordinator.harness = "claude-code" from default`},
		{"a process's model for another coordinator's subagent", "[roles.builder]\nharness = \"agy\"\nmodel = \"g\"\n", "[profiles.p.roles.coordinator]\nharness = \"agy\"\n", nil,
			`profiles.p: the builder can't be a subagent, since its model "g"` + agyModel + pProcess,
			`roles.builder.model = "g" from FILE; roles.builder.harness = "agy" from FILE; roles.coordinator.harness = "agy" from profile p`},
		{"an alias", "[roles.builder]\nmodel = \"cheap\"\n[models]\ncheap = \"haiku\"\n", "", []string{"models.cheap=g"},
			`roles.builder: can't be a subagent, since its model "g"` + claudeModel + orProcess,
			`roles.builder.model = "cheap" from FILE; models.cheap = "g" from --set; roles.coordinator.harness = "claude-code" from default`},
		{"an alias table in a profile", "[models.\"my.model\"]\nid = \"g\"\n", "[profiles.p.roles.builder]\nmodel = \"my.model\"\n", nil,
			`profiles.p: the builder can't be a subagent, since its model "g"` + claudeModel + pProcess,
			`roles.builder.model = "my.model" from profile p; models."my.model".id = "g" from FILE; roles.coordinator.harness = "claude-code" from default`},
	} {
		t.Run(c.name, func(t *testing.T) {
			registerOther(t)
			t.Cleanup(config.RegisterInteractive("solo", config.InteractiveHarness{}))
			t.Cleanup(config.RegisterInteractive("strict", config.InteractiveHarness{
				Rule:      func(string) (string, error) { return "", errors.New("is bad") },
				Subagents: true,
			}))
			e := setup(t, map[string]string{"config.toml": c.config, "config.d/10-more.toml": c.more})
			more := filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "10-more.toml")
			_, err := config.Load(ctx, config.Options{Sets: c.sets})
			want := c.want + " (" + strings.NewReplacer("FILE", e.ConfigFile, "MORE", more).Replace(c.settings) + ")"
			if err == nil || err.Error() != want {
				t.Errorf("error = %v\nwant    %s", err, want)
			}
		})
	}
}

// Only a subagent's model has to suit the coordinator's harness.
func TestRunModeDecidesModels(t *testing.T) {
	setup(t, nil)
	const model = "roles.builder.model=any/model"
	loadErr(t, `roles.builder: can't be a subagent, since its model "any/model" isn't a Claude model`, model)
	loadErr(t, `roles.builder: can't be a subagent, since its model "any/model" isn't a Claude model`, model, "roles.builder.harness=claude-code", "roles.builder.run_as=subagent")
	for _, set := range []string{"roles.builder.run_as=process", "roles.builder.harness=fake"} {
		l := mustLoad(t, model, set)
		if want := (config.SubagentModels{Builder: "any/model", Explorer: "opus"}); l.Models != want || l.DefinitionModels != want {
			t.Errorf("%s: models = %+v, %+v", set, l.Models, l.DefinitionModels)
		}
	}
	mustLoad(t, "roles.explorer.run_as=process", "roles.explorer.model=")

	const follows, reviewer = "roles.reviewer.harness=", "roles.reviewer.model=gemini-x"
	mustLoad(t, reviewer) // in agy
	mustLoad(t, reviewer, follows, "roles.reviewer.run_as=process")
	for _, sets := range [][]string{{follows}, {follows, "roles.reviewer.run_as=subagent"}} {
		mustLoad(t, sets...)
		loadErr(t, `roles.reviewer: can't be a subagent, since its model "gemini-x" isn't a Claude model`, append(sets, reviewer)...)
	}
}

func TestDescribeRole(t *testing.T) {
	setup(t, map[string]string{"config.toml": "[roles]\nbuilder = {harness = 'agy', effort = 'low'}\nexplorer.model = 'haiku'\n"})
	l := mustLoad(t)
	check := func(l *config.Loaded, role, want string) {
		t.Helper()
		if got := l.DescribeRole(role); got != want {
			t.Errorf("%s: %s\nwant %s", role, got, want)
		}
	}
	check(l, "coordinator", "claude-code, model opus (alias strongest), effort high")
	check(l, "builder", "agy, its default model, effort low, "+other+withFull)
	check(l, "explorer", "claude-code, model haiku, "+subagent)
	check(l, "reviewer", "agy, its default model, effort high, "+other+withAuto)
	agy := withTask(t, l, overrides{"coordinator": {"harness": "agy"}})
	check(agy, "explorer", "agy, the coordinator's model, "+subagent)
	check(agy, "reviewer", "agy, the coordinator's model, effort high, "+subagent)

	tables := mustLoad(t, "models.local.id=haiku", "roles.explorer.model=local", "models.own.id=", "roles.reviewer.model=own")
	check(tables, "explorer", "claude-code, model haiku (alias local), "+subagent)
	check(tables, "reviewer", "agy, its default model (alias own), effort high, "+other+withAuto)
}

// fx's own roles are its subagents, with their effort, unless their model is one
// left over from another harness. No run_as helps then, so the error offers none.
func TestFxSubagents(t *testing.T) {
	setup(t, nil)
	fx := []string{"roles.coordinator.harness=fx", "roles.coordinator.model=", "roles.builder.model=", "roles.explorer.model=", "roles.reviewer.harness=fx"}
	with := func(sets ...string) []string { return slices.Concat(fx, sets) }
	l := mustLoad(t, with("roles.builder.effort=low", `harnesses.fx.launch_args=["--permission-mode", "ask"]`)...)
	for role, want := range map[string]string{
		"coordinator": "fx, its default model, effort high",
		"builder":     "fx, the coordinator's model, effort low, " + subagent,
		"explorer":    "fx, the coordinator's model, " + subagent,
		"reviewer":    "fx, the coordinator's model, effort high, " + subagent,
	} {
		if got := l.DescribeRole(role); got != want {
			t.Errorf("%s: %s\nwant %s", role, got, want)
		}
	}
	if !config.SubagentEffort("fx") {
		t.Error("the efforts have no effect")
	}

	for _, model := range []string{"some-vendor/some-model", "anthropic/claude-opus-5.5", "google/gemini-flash", "some-model"} {
		if l := mustLoad(t, with("roles.builder.model="+model)...); l.DefinitionModels.Builder != model {
			t.Errorf("%s: the definition has %q", model, l.DefinitionModels.Builder)
		}
	}
	const others = "is another harness's model name; use an ID from `fx models`, such as <provider>/<model>, or an empty value for the coordinator's model"
	const noProvider = "has no provider; write the model with it, as in anthropic/claude-opus-5.5"
	for model, want := range map[string]string{
		"opus": others, "opus[1m]": others, "claude-opus-5-6": others, "claude-opus-5.5[1m]": others, "default": others, "opusplan": others,
		"inherit": others, "flash_lite": others, "flash": others, "pro": others,
		"claude-opus-5.5": noProvider,
	} {
		_, err := config.Load(ctx, config.Options{Sets: with("roles.builder.model=" + model)})
		want = fmt.Sprintf("roles.builder: can't be a subagent, since its model %q %s (roles.builder.model = %q from --set; roles.coordinator.harness = \"fx\" from --set)", model, want, model)
		if err == nil || err.Error() != want {
			t.Errorf("error = %v\nwant    %s", err, want)
		}
	}
}

// Neither pi nor fx runs a role of the other one's coordinator as a subagent, and pi none at all.
func TestRolesAcrossPiAndFx(t *testing.T) {
	setup(t, nil)
	const (
		piHasNone = "as a separate process (pi has no subagents)"
		noAuto    = withFull + ", since pi doesn't offer auto"
	)
	for coordinator, want := range map[string]map[string]string{
		"pi": {
			"builder":  "fx, its default model, " + other + withFull,
			"explorer": "pi, its default model, " + piHasNone + noAuto,
			"reviewer": "fx, its default model, effort high, " + other + withAuto,
		},
		"fx": {
			"builder":  "pi, its default model, " + other + withFull,
			"explorer": "fx, the coordinator's model, " + subagent,
			"reviewer": "pi, its default model, effort high, " + other + noAuto,
		},
	} {
		role := map[string]string{"pi": "fx", "fx": "pi"}[coordinator]
		sets := []string{"roles.coordinator.harness=" + coordinator, "roles.coordinator.model=", "roles.explorer.model=",
			"roles.builder.harness=" + role, "roles.builder.model=", "roles.reviewer.harness=" + role, "roles.reviewer.model="}
		l := mustLoad(t, sets...)
		for name, want := range want {
			if got := l.DescribeRole(name); got != want {
				t.Errorf("%s with a coordinator in %s: %s\nwant %s", name, coordinator, got, want)
			}
		}
		if _, err := config.Load(ctx, config.Options{Sets: append(sets, "roles.builder.run_as=subagent")}); err == nil || !strings.Contains(err.Error(), "roles.builder: can't be a subagent, since ") {
			t.Errorf("a subagent in %s with a coordinator in %s: %v", role, coordinator, err)
		}
	}
}
