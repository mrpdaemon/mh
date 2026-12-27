package config_test

import (
	"fmt"
	"path/filepath"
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
	noReviewer  = "as a separate process (mh can't run reviewers as subagents yet)"

	errPrefix  = "error: "
	errOther   = errPrefix + "can't be a subagent, since it runs in"
	errNone    = errPrefix + "can't be a subagent, since \"fake\" has none"
	errProcess = errPrefix + "can't be a separate process, since"
	errUnknown = errPrefix + `no harness named "gone"`
	errRunAs   = errPrefix + `"thread" must be one of subagent, process`
)

// Every combination of the coordinator's harness, a role's harness and its
// run_as, with the rule as designed and with what mh can do so far.
func TestRunModes(t *testing.T) {
	registerOther(t) // with subagents, but no headless table
	t.Cleanup(config.RegisterInteractive("fake", config.InteractiveHarness{}))
	t.Cleanup(config.RegisterInteractive("bare", config.InteractiveHarness{}))
	runAs := []string{"", "subagent", "process", "thread"}
	unknown := [4]string{errUnknown, errUnknown, errUnknown, errRunAs}
	normal := map[string][4]string{ // by the role's harness; "=" is the coordinator's name
		"":     {subagent, subagentSet, processSet, errRunAs},
		"=":    {subagent, subagentSet, processSet, errRunAs},
		"fx":   {other, errOther, processSet, errRunAs},
		"bare": {errProcess, errOther, errProcess, errRunAs},
		"gone": unknown,
	}
	for coordinator, want := range map[string]map[string][4]string{
		"claude-code": normal,
		"agy":         normal,
		"fake": {
			"":     {noSubagents, errNone, processSet, errRunAs},
			"=":    {noSubagents, errNone, processSet, errRunAs},
			"fx":   normal["fx"],
			"bare": normal["bare"],
			"gone": unknown,
		},
		"other": {
			"":     {subagent, subagentSet, errProcess, errRunAs},
			"=":    {subagent, subagentSet, errProcess, errRunAs},
			"fx":   normal["fx"],
			"bare": normal["bare"],
			"gone": unknown,
		},
	} {
		for harness, outcomes := range want {
			if harness == "=" {
				harness = coordinator
			}
			for i, outcome := range outcomes {
				for _, role := range []string{"builder", "explorer", "reviewer"} {
					name := fmt.Sprintf("%s in %q, run_as %q, with %s", role, harness, runAs[i], coordinator)
					// The other roles are subagents, or processes in fx, whatever this one does.
					cfg := "[harnesses.fx.headless]\nargv = ['fx', '{prompt}']\nprompt_via = 'arg'\noutput.format = 'text'\n[roles]\n" +
						fmt.Sprintf("coordinator.harness = %q\n%s = {harness = %q, run_as = %q}\n", coordinator, role, harness, runAs[i])
					for _, r := range []string{"builder", "explorer", "reviewer"} {
						if r != role {
							cfg += r + ".harness = 'fx'\n"
						}
					}
					setup(t, map[string]string{"config.toml": cfg})
					restore := config.AllowPending()
					checkRunMode(t, name, role, outcome, "")
					restore()

					pending := ""
					switch {
					case strings.HasPrefix(outcome, errPrefix):
					case role != "reviewer" && strings.HasPrefix(outcome, "as a separate process"):
						pending = "mh can't run the " + role + " as a separate process yet"
					case role == "reviewer" && outcome == subagentSet:
						pending = "mh can't run the reviewer as a subagent yet"
					case role == "reviewer" && outcome == subagent:
						if outcome = noReviewer; coordinator == "other" {
							outcome = errProcess
						}
					}
					checkRunMode(t, name+", for now", role, outcome, pending)
				}
			}
		}
	}
}

func checkRunMode(t *testing.T, name, role, want, pending string) {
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
	if mode.String() != want || mode.Pending != pending {
		t.Errorf("%s: %s, pending %q\nwant %s, pending %q", name, mode, mode.Pending, want, pending)
	}
	if got := l.RunModeWith(role, nil); got != mode {
		t.Errorf("%s: RunModeWith gives %+v, not %+v", name, got, mode)
	}
	pe := l.PendingError(role)
	switch {
	case pending == "" && pe != nil:
		t.Errorf("%s: %v", name, pe)
	case pending != "" && (pe == nil || pe.Message != pending || pe.Role != role || !strings.Contains(l.CheckRunnable().Error(), pe.Error())):
		t.Errorf("%s: %v\nwant %s, also in: %v", name, pe, pending, l.CheckRunnable())
	}
}

func TestCheckRunnable(t *testing.T) {
	registerOther(t)
	e := setup(t, map[string]string{"config.toml": "[roles]\nbuilder.harness = 'fake'\nreviewer = {harness = '', run_as = 'subagent'}\n"})
	l := mustLoad(t)
	want := `roles.builder: mh can't run the builder as a separate process yet (roles.builder.harness = "fake" from ` + e.ConfigFile + `; roles.coordinator.harness = "claude-code" from default)` + "\n" +
		`roles.reviewer: mh can't run the reviewer as a subagent yet (roles.reviewer.run_as = "subagent" from ` + e.ConfigFile + ")"
	if err := l.CheckRunnable(); err == nil || err.Error() != want {
		t.Errorf("error = %v\nwant    %s", err, want)
	}
	roles := overrides{"builder": {"harness": ""}, "reviewer": {"run_as": ""}}
	if err := withTask(t, l, roles).CheckRunnable(); err != nil {
		t.Errorf("a task without them: %v", err)
	}
	if got := l.RunModeWith("builder", roles); got.As != config.RunSubagent {
		t.Errorf("RunModeWith = %+v", got)
	}
	// The coordinator's harness can make a process of a role that names its own.
	e = setup(t, map[string]string{"config.toml": "[roles.builder]\nharness = 'claude-code'\n"})
	l = mustLoad(t)
	want = `roles.builder: mh can't run the builder as a separate process yet (roles.builder.harness = "claude-code" from ` + e.ConfigFile + `; roles.coordinator.harness = "agy" from task ABC-1-x)`
	if err := withTask(t, l, overrides{"coordinator": {"harness": "agy"}}).PendingError("builder"); err == nil || err.Error() != want {
		t.Errorf("another coordinator: %v\nwant %s", err, want)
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
		follows     = "[roles.reviewer]\nharness = \"\"\n"
		pOther      = "[profiles.p.roles.coordinator]\nharness = \"other\"\n"
		pFollows    = "[profiles.p.roles.reviewer]\nharness = \"\"\n"
		builder     = "[roles.builder]\nharness = \"claude-code\"\nrun_as = \"subagent\"\n"

		claudeModel = " isn't a Claude model; Claude Code subagents take opus, sonnet, haiku, fable, or an ID like claude-<family>-…"
		agyModel    = " isn't a model agy subagents take; use inherit, flash_lite, flash, pro, or an empty value for the coordinator's model"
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
		{"a profile's reviewer", coordinator, pFollows, nil, "profiles.p: the reviewer " + notHeadless,
			`roles.reviewer.harness = "" from profile p; roles.coordinator.harness = "other" from FILE`},
		{"a profile's reviewer from --set", coordinator, "", []string{"profiles.p.roles.reviewer.harness="}, "profiles.p: the reviewer " + notHeadless,
			`roles.reviewer.harness = "" from profile p; roles.coordinator.harness = "other" from FILE`},
		{"a profile's coordinator", follows, pOther, nil, "profiles.p: the reviewer " + notHeadless,
			`roles.reviewer.harness = "" from FILE; roles.coordinator.harness = "other" from profile p`},
		{"both in a profile", "", pOther + pFollows, nil, "profiles.p: the reviewer " + notHeadless,
			`roles.reviewer.harness = "" from profile p; roles.coordinator.harness = "other" from profile p`},
		{"the reviewer from --set", coordinator, "", []string{"roles.reviewer.harness="}, "roles.reviewer: " + notHeadless,
			`roles.reviewer.harness = "" from --set; roles.coordinator.harness = "other" from FILE`},
		{"the coordinator from --set", follows, "", []string{"roles.coordinator.harness=other"}, "roles.reviewer: " + notHeadless,
			`roles.reviewer.harness = "" from FILE; roles.coordinator.harness = "other" from --set`},
		{"the reviewer in config.d", coordinator, follows, nil, "roles.reviewer: " + notHeadless,
			`roles.reviewer.harness = "" from MORE; roles.coordinator.harness = "other" from FILE`},
		{"a reviewer in the coordinator's harness", coordinator, "", []string{"roles.reviewer.harness=other"}, "roles.reviewer: " + notHeadless,
			`roles.reviewer.harness = "other" from --set`},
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
		{"a process's model for a subagent", "[roles.builder]\nrun_as = \"process\"\nmodel = \"gpt-9\"\n", "[profiles.p.roles.builder]\nrun_as = \"\"\n", nil,
			`profiles.p: the builder can't be a subagent, since its model "gpt-9"` + claudeModel,
			`roles.builder.model = "gpt-9" from FILE; roles.builder.run_as = "" from profile p; roles.coordinator.harness = "claude-code" from default`},
		{"a process's model for another coordinator's subagent", "[roles.builder]\nharness = \"agy\"\nmodel = \"g\"\n", "[profiles.p.roles.coordinator]\nharness = \"agy\"\n", nil,
			`profiles.p: the builder can't be a subagent, since its model "g"` + agyModel,
			`roles.builder.model = "g" from FILE; roles.builder.harness = "agy" from FILE; roles.coordinator.harness = "agy" from profile p`},
		{"an alias", "[roles.builder]\nmodel = \"cheap\"\n[models]\ncheap = \"haiku\"\n", "", []string{"models.cheap=g"},
			`roles.builder: can't be a subagent, since its model "g"` + claudeModel,
			`roles.builder.model = "cheap" from FILE; models.cheap = "g" from --set; roles.coordinator.harness = "claude-code" from default`},
		{"an alias table in a profile", "[models.\"my.model\"]\nid = \"g\"\n", "[profiles.p.roles.builder]\nmodel = \"my.model\"\n", nil,
			`profiles.p: the builder can't be a subagent, since its model "g"` + claudeModel,
			`roles.builder.model = "my.model" from profile p; models."my.model".id = "g" from FILE; roles.coordinator.harness = "claude-code" from default`},
	} {
		t.Run(c.name, func(t *testing.T) {
			registerOther(t)
			t.Cleanup(config.RegisterInteractive("solo", config.InteractiveHarness{}))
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
	mustLoad(t, follows, reviewer) // a process, for now
	sub := []string{follows, "roles.reviewer.run_as=subagent"}
	mustLoad(t, sub...)
	loadErr(t, `roles.reviewer: can't be a subagent, since its model "gemini-x" isn't a Claude model`, append(sub, reviewer)...)
	t.Cleanup(config.AllowPending())
	mustLoad(t, follows)
	mustLoad(t, reviewer, follows, "roles.reviewer.run_as=process")
	loadErr(t, `roles.reviewer: can't be a subagent, since its model "gemini-x" isn't a Claude model`, follows, reviewer)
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
	check(l, "builder", "agy, its default model, effort low, "+other)
	check(l, "explorer", "claude-code, model haiku, "+subagent)
	check(l, "reviewer", "agy, its default model, effort high, "+other)
	agy := withTask(t, l, overrides{"coordinator": {"harness": "agy"}})
	check(agy, "explorer", "agy, the coordinator's model, "+subagent)
	check(agy, "reviewer", "agy, its default model, effort high, "+noReviewer)

	tables := mustLoad(t, "models.local.id=haiku", "roles.explorer.model=local", "models.own.id=", "roles.reviewer.model=own")
	check(tables, "explorer", "claude-code, model haiku (alias local), "+subagent)
	check(tables, "reviewer", "agy, its default model (alias own), effort high, "+other)
}
