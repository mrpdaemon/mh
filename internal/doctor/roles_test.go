package doctor

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
)

const (
	asSubagent = ", as a subagent (the coordinator's harness)"
	asProcess  = ", as a separate process (another harness than the coordinator's)"
	notYet     = ", as a separate process (mh can't run reviewers as subagents yet)"

	builderLine  = "ok builder: claude-code, model opus (alias strongest)" + asSubagent
	explorerLine = "ok explorer: claude-code, model opus (alias strongest)" + asSubagent
	reviewerLine = "ok reviewer: agy, its default model, effort high" + asProcess
)

func TestRoles(t *testing.T) {
	const coordinator = "claude-code, model opus (alias strongest), effort high"
	for _, tc := range []struct {
		name, cfg string
		want      []string
	}{
		{"defaults", "", []string{"ok coordinator: " + coordinator, builderLine, explorerLine, reviewerLine}},
		{"agy as the coordinator", `
[roles]
coordinator = { harness = "agy", model = "", effort = "" }
builder = { model = "flash" }
explorer = { model = "" }
reviewer = { harness = "claude-code", model = "opus[1m]" }
`, []string{
			"ok coordinator: agy, its default model; it doesn't report permission prompts, interrupts and session ends",
			"ok builder: agy, model flash" + asSubagent,
			"ok explorer: agy, the coordinator's model" + asSubagent,
			"ok reviewer: claude-code, model opus[1m], effort high" + asProcess,
		}},
		{"models that aren't Claude's", `
[roles]
coordinator = { model = "gpt-9" }
reviewer = { harness = "claude-code", model = "reviewer" }
[models]
reviewer = "gemini-4-neon"
`, []string{
			`warn coordinator: claude-code, model gpt-9, effort high; "gpt-9" is neither an alias nor a Claude model that mh knows [correct roles.coordinator.model with mh config edit, unless Claude Code takes it]`,
			builderLine, explorerLine,
			`warn reviewer: claude-code, model gemini-4-neon (alias reviewer), effort high` + notYet + `; "gemini-4-neon" is neither an alias nor a Claude model that mh knows [correct models.reviewer with mh config edit, unless Claude Code takes it]`,
		}},
		{"an unknown coordinator harness", "roles.coordinator.harness = \"nope\"\n", []string{reviewerLine}},
		{"an invalid builder model", "roles.builder.model = \"flash\"\n", []string{"ok coordinator: " + coordinator, explorerLine, reviewerLine}},
		{"no valid role", "roles.coordinator.harness = \"nope\"\nroles.reviewer.harness = \"nope\"\n", []string{
			"warn roles: not checked, since no role is valid [correct the config first]",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup(t, tc.cfg)
			wantIn(t, run(), "roles", tc.want...)
		})
	}
}

func TestProfiles(t *testing.T) {
	_, bin := setup(t, `
[repos.gone]
[profiles.agy.roles.coordinator]
harness = "agy"
[profiles.bad.roles.explorer]
model = "flash"
[profiles.own.roles]
coordinator = { model = "gpt-9" }
builder = { model = "sonnet" }
`)
	const (
		configured = "ok coordinator: claude-code, model opus (alias strongest), effort high"
		subagents  = "builder: agy, the coordinator's model" + asSubagent + "; explorer: agy, the coordinator's model" + asSubagent
		agy        = "ok profile agy: coordinator: agy, its default model, effort high; it doesn't report permission prompts, interrupts and session ends; " + subagents + "; reviewer: agy, its default model, effort high" + notYet
		own        = `warn profile own: coordinator: claude-code, model gpt-9, effort high; builder: claude-code, model sonnet` + asSubagent + `; explorer: claude-code, model opus (alias strongest)` + asSubagent + `; reviewer: agy, its default model, effort high` + asProcess + `; "gpt-9" is neither an alias nor a Claude model that mh knows [correct profiles.own.roles.coordinator.model with mh config edit, unless Claude Code takes it]`
	)
	wantIn(t, run(), "roles", configured, builderLine, explorerLine, reviewerLine, agy, own)

	// Load checks profiles without --set, so only doctor sees this.
	got := in(run("roles.builder.model=haiku"), "roles")
	const want = `warn profile agy: doesn't work with MH_SET or --set: roles.builder: can't be a subagent, since its model "haiku" isn't a model agy subagents take; use inherit, flash_lite, flash, pro, or an empty value for the coordinator's model (roles.builder.model = "haiku" from --set; roles.coordinator.harness = "agy" from profile agy) [change profiles.agy, MH_SET or --set]`
	if len(got) != 6 || got[4] != want {
		t.Errorf("with --set: %q\nwant %q", got, want)
	}

	// The configured roles' errors aren't repeated for each profile.
	if got := in(run("roles.reviewer.harness=nope"), "roles"); len(got) != 3 {
		t.Errorf("invalid reviewer: %q", got)
	}

	remove(t, filepath.Join(bin, "git"))
	wantIn(t, run(), "roles", configured, builderLine, explorerLine, reviewerLine, "warn profiles: not checked, since git doesn't work [fix git first]")
}

// The fix names the alias, and where that's set, if the role's model is one.
func TestUnknownModelFromAnAlias(t *testing.T) {
	e, _ := setup(t, `
[profiles.p.roles]
coordinator = { model = "fast" }
reviewer = { harness = "claude-code", model = "gemini-4-neon" }
`)
	more := filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "models.toml")
	write(t, more, "[models]\nstrongest = \"gpt-9\"\nfast = \"gpt-9-mini\"\n")
	fix := func(name string, sets ...string) string {
		t.Helper()
		got := line(t, run(append(sets, "roles.builder.model=opus", "roles.explorer.model=opus")...), "roles", name)
		_, fix, _ := strings.Cut(got, " [")
		return fix
	}
	if got, want := fix("coordinator"), "correct models.strongest in ~/.config/mh/config.d/models.toml, unless Claude Code takes it]"; got != want {
		t.Errorf("config.d: %s\nwant %s", got, want)
	}
	if got, want := fix("coordinator", "models.strongest=gpt-8"), "correct models.strongest in --set, unless Claude Code takes it]"; got != want {
		t.Errorf("--set: %s\nwant %s", got, want)
	}
	if got, want := fix("profile p"), "correct models.fast in ~/.config/mh/config.d/models.toml and profiles.p.roles.reviewer.model with mh config edit, unless Claude Code takes it]"; got != want {
		t.Errorf("profile: %s\nwant %s", got, want)
	}

	write(t, more, "[models]\nstrongest = {id = \"gpt-9\"}\nfast = \"gpt-9-mini\"\n")
	if got, want := fix("coordinator"), "correct models.strongest.id in ~/.config/mh/config.d/models.toml, unless Claude Code takes it]"; got != want {
		t.Errorf("alias table: %s\nwant %s", got, want)
	}
}

func TestProfileRepeatsNoUnknownModel(t *testing.T) {
	setup(t, `
[models]
custom = "gpt-9"
[profiles.alias.roles]
coordinator = { model = "custom" }
reviewer = { harness = "claude-code", model = "custom" }
[profiles.both.roles]
coordinator = { model = "custom" }
reviewer = { harness = "claude-code", model = "gpt-9" }
`)
	const unknown = `; "gpt-9" is neither an alias nor a Claude model that mh knows`
	findings := run()
	for name, fix := range map[string]string{
		"profile alias": "correct models.custom with mh config edit, unless Claude Code takes it",
		"profile both":  "correct models.custom with mh config edit and profiles.both.roles.reviewer.model with mh config edit, unless Claude Code takes it",
	} {
		got := line(t, findings, "roles", name)
		if strings.Count(got, unknown) != 1 || !strings.HasSuffix(got, unknown+" ["+fix+"]") {
			t.Errorf("got  %s\nwant one %q and the fix %q", got, unknown, fix)
		}
	}
}

// Errors name the profile as such, not as a task.
func TestProfileErrorsNameTheProfile(t *testing.T) {
	const cfg = "[models]\nfast = \"haiku\"\n[profiles.p.roles.builder]\nmodel = \"fast\"\n[profiles.q.roles.builder]\ntimeout = \"1h\"\n"
	e, _ := setup(t, cfg)
	got := line(t, run("models.fast=flash"), "roles", "profile p")
	const want = `warn profile p: doesn't work with MH_SET or --set: roles.builder: can't be a subagent, since its model "flash" isn't a Claude model; `
	if !strings.HasPrefix(got, want) {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	// Load leaves the profiles out while the config files' roles have errors.
	write(t, e.ConfigFile, cfg+"[roles.reviewer]\ntimeout = \"soon\"\n")
	got = line(t, run(), "roles", "profile q")
	if !strings.HasPrefix(got, "warn profile q: ") || strings.Contains(got, "task") {
		t.Errorf("an invalid key: %s", got)
	}
}

// What mh can't do yet is a failure for the config, and a warning for a profile
// that adds it.
func TestRolesThatMhCantRunYet(t *testing.T) {
	setup(t, `
[roles]
builder = { harness = "agy", permissions = "full" }
reviewer = { harness = "", run_as = "subagent" }
[profiles.p.roles]
builder = { permissions = "auto" }
explorer = { run_as = "process", model = "gpt-9" }
[profiles.q.roles]
builder = { harness = "" }
reviewer = { run_as = "" }
`)
	const (
		coordinator = "coordinator: claude-code, model opus (alias strongest), effort high"
		builder     = "builder: agy, its default model" + asProcess
		reviewer    = "reviewer: claude-code, the coordinator's model, effort high, as a subagent (set by run_as)"
	)
	wantIn(t, run(), "roles", "ok "+coordinator,
		"fail "+builder+`; mh can't run the builder as a separate process yet; permissions = "full" has no effect yet `+
			"[change roles.builder.harness with mh config edit; remove roles.builder.permissions with mh config edit]",
		explorerLine,
		"fail "+reviewer+"; mh can't run the reviewer as a subagent yet [change roles.reviewer.run_as with mh config edit]",
		"warn profile p: "+coordinator+"; "+builder+"; explorer: claude-code, model gpt-9, as a separate process (set by run_as); "+reviewer+
			`; permissions = "auto" has no effect yet; mh can't run the explorer as a separate process yet; "gpt-9" is neither an alias nor a Claude model that mh knows `+
			"[remove profiles.p.roles.builder.permissions with mh config edit; change profiles.p.roles.explorer.run_as with mh config edit; "+
			"correct profiles.p.roles.explorer.model with mh config edit, unless Claude Code takes it]",
		"ok profile q: "+coordinator+"; builder: claude-code, model opus"+asSubagent+"; explorer: claude-code, model opus (alias strongest)"+asSubagent+
			"; reviewer: claude-code, its default model, effort high"+notYet,
	)
	if got, want := line(t, run("roles.explorer.run_as=process"), "roles", "explorer"),
		"mh can't run the explorer as a separate process yet [change roles.explorer.run_as in --set]"; !strings.HasPrefix(got, "fail ") || !strings.HasSuffix(got, want) {
		t.Errorf("--set: %s\nwant %s", got, want)
	}

	t.Cleanup(config.AllowPending())
	for _, f := range run() {
		if f.Group == "roles" && f.Status == Fail {
			t.Errorf("once mh can run them: %+v", f)
		}
	}
}

// Where subagents don't take an effort, one that's set is a warning.
func TestSubagentEffort(t *testing.T) {
	setup(t, `
[roles.coordinator]
harness = "agy"
[roles.builder]
effort = "low"
[profiles.c.roles]
coordinator = { harness = "claude-code" }
explorer = { effort = "max" }
[profiles.e.roles]
explorer = { effort = "low" }
[profiles.r.roles]
reviewer = { run_as = "subagent" }
`)
	const (
		coordinator = "coordinator: agy, its default model, effort high; it doesn't report permission prompts, interrupts and session ends"
		builder     = "builder: agy, the coordinator's model, effort low" + asSubagent
		explorer    = "explorer: agy, the coordinator's model" + asSubagent
		reviewer    = "reviewer: agy, its default model, effort high"
	)
	wantIn(t, run(), "roles", "ok "+coordinator,
		"warn "+builder+`; effort = "low" has no effect for a subagent in agy [remove roles.builder.effort with mh config edit, unless another harness uses it]`,
		"ok "+explorer, "ok "+reviewer+notYet,
		"ok profile c: coordinator: claude-code, model opus, effort high; builder: claude-code, model opus, effort low"+asSubagent+
			"; explorer: claude-code, model opus, effort max"+asSubagent+"; "+reviewer+asProcess,
		"warn profile e: "+coordinator+"; "+builder+"; explorer: agy, the coordinator's model, effort low"+asSubagent+"; "+reviewer+notYet+
			`; effort = "low" has no effect for a subagent in agy [remove profiles.e.roles.explorer.effort with mh config edit, unless another harness uses it]`,
		// The reviewer's effort is a built-in default, so there's nothing to remove.
		"warn profile r: "+coordinator+"; "+builder+"; "+explorer+"; reviewer: agy, the coordinator's model, effort high, as a subagent (set by run_as)"+
			"; mh can't run the reviewer as a subagent yet [change profiles.r.roles.reviewer.run_as with mh config edit]",
	)

	// A profile that moves the role to such a harness.
	setup(t, "roles.builder.effort = \"low\"\nprofiles.a.roles.coordinator.harness = \"agy\"\n")
	found := run()
	if got := line(t, found, "roles", "builder"); !strings.HasPrefix(got, "ok ") {
		t.Errorf("in Claude Code: %s", got)
	}
	want := "; effort = \"low\" has no effect for a subagent in agy [remove roles.builder.effort with mh config edit, unless another harness uses it]"
	if got := line(t, found, "roles", "profile a"); !strings.HasPrefix(got, "warn ") || !strings.HasSuffix(got, want) {
		t.Errorf("got  %s\nwant …%s", got, want)
	}
}

// An invalid key hides only its own role, unless other roles depend on it.
func TestInvalidRoleKeys(t *testing.T) {
	const coordinator = "ok coordinator: claude-code, model opus (alias strongest), effort high"
	setup(t, "")
	wantIn(t, run("roles.builder.run_as=thread", "roles.explorer.permissions=none"), "roles", coordinator, reviewerLine)
	wantIn(t, run("roles.reviewer.timeout=soon", "roles.explorer.harness=nope"), "roles", coordinator, builderLine)
	wantIn(t, run("roles.reviewer.harness=", "roles.coordinator.harness=nope"), "roles",
		"warn roles: not checked, since no role is valid [correct the config first]")
	wantIn(t, run("roles.reviewer.run_as=subagent", "roles.coordinator.harness=nope"), "roles",
		"warn roles: not checked, since no role is valid [correct the config first]")

	// The errors are about the builder and explorer, though the coordinator's harness led to them.
	agy := run("roles.coordinator.harness=agy", "roles.coordinator.model=")
	wantIn(t, agy, "roles", "ok coordinator: agy, its default model, effort high; it doesn't report permission prompts, interrupts and session ends",
		"ok reviewer: agy, its default model, effort high"+notYet)
	if got := in(agy, "config"); len(got) < 2 || !strings.HasPrefix(got[0], `fail roles.builder: can't be a subagent, since its model "opus" isn't a model agy subagents take; `) ||
		!strings.HasSuffix(got[0], `; roles.coordinator.harness = "agy" from --set) [change roles.coordinator.harness in --set]`) {
		t.Errorf("config: %q", got)
	}
}

// An error about a subagent's model names the key that holds it, for both forms of an alias.
func TestSubagentModelFromAnAlias(t *testing.T) {
	for alias, key := range map[string]string{`"gpt-9"`: "models.local", `{ id = "gpt-9" }`: "models.local.id"} {
		setup(t, "[models]\nlocal = "+alias+"\n[roles.builder]\nmodel = \"local\"\n")
		got := line(t, run(), "config", "roles.builder")
		if want := "; " + key + ` = "gpt-9" from `; !strings.Contains(got, want) {
			t.Errorf("%s: %s\nlacks %s", alias, got, want)
		}
		if want := " [change roles.builder.model with mh config edit or " + key + " with mh config edit]"; !strings.HasSuffix(got, want) {
			t.Errorf("%s: %s\nwant …%s", alias, got, want)
		}
	}
}

// The fix leaves out a model that was reset, since no file sets it.
func TestFixLeavesOutResetModels(t *testing.T) {
	setup(t, "roles.coordinator.harness = \"agy\"\n")
	got := line(t, run("roles.coordinator.harness=claude-code"), "config", "roles.builder")
	if want := `(roles.builder.model = "" from default for agy; roles.coordinator.harness = "claude-code" from --set) [change roles.coordinator.harness in --set]`; !strings.HasSuffix(got, want) {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// The fix says which of the settings are the profile's.
func TestProfileMakesAProcess(t *testing.T) {
	setup(t, "[roles.builder]\nharness = \"claude-code\"\n[profiles.p.roles.coordinator]\nharness = \"agy\"\n")
	got := line(t, run(), "roles", "profile p")
	if want := "; mh can't run the builder as a separate process yet [change roles.builder.harness with mh config edit or profiles.p.roles.coordinator.harness with mh config edit]"; !strings.HasPrefix(got, "warn ") || !strings.HasSuffix(got, want) {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// A profile's finding leaves out the problems that it inherits from the
// configured roles, but not its own of the same kind.
func TestProfileRepeatsOnlyItsOwnProblems(t *testing.T) {
	t.Cleanup(config.RegisterInteractive("solo", config.InteractiveHarness{}))
	t.Cleanup(config.RegisterInteractive("solo2", config.InteractiveHarness{}))
	const (
		solo    = "[harnesses.solo.headless]\nargv = [\"claude\"]\nprompt_via = \"stdin\"\noutput.format = \"text\"\n[harnesses.solo2.headless]\nargv = [\"claude\"]\nprompt_via = \"stdin\"\noutput.format = \"text\"\n"
		pending = "; mh can't run the builder as a separate process yet"
		edit    = " with mh config edit"
	)
	for _, tc := range []struct{ name, roles, profile, want string }{
		{"its own harness", `builder = { harness = "agy" }`, `builder = { harness = "fake" }`,
			pending + " [change profiles.p.roles.builder.harness" + edit + "]"},
		{"its own run_as", `builder = { harness = "agy" }`, `builder = { run_as = "process" }`,
			pending + " [change roles.builder.harness" + edit + " or profiles.p.roles.builder.run_as" + edit + "]"},
		{"the same permissions", `builder = { permissions = "full" }`, `builder = { permissions = "full" }`,
			`; permissions = "full" has no effect yet [remove profiles.p.roles.builder.permissions` + edit + "]"},
		{"the same model", `coordinator = { model = "gpt-9" }`, `coordinator = { model = "gpt-9" }`,
			`; "gpt-9" is neither an alias nor a Claude model that mh knows [correct profiles.p.roles.coordinator.model` + edit + ", unless Claude Code takes it]"},
		{"another role", `builder = { harness = "agy", permissions = "full" }`, `explorer = { model = "sonnet" }`, ""},

		// The builder's harness is the config's, whatever the coordinator's is.
		{"the coordinator's harness, not set in the config", `builder = { harness = "agy" }`, `coordinator = { harness = "claude-code" }`, ""},
		{"another harness for the coordinator", "coordinator = { harness = \"claude-code\" }\nbuilder = { harness = \"fake\" }", `coordinator = { harness = "agy" }`, ""},
		{"run_as and another harness for the coordinator", `builder = { run_as = "process" }`, `coordinator = { harness = "agy" }`, ""},

		// Without the config's run_as, the coordinator's harness would still be a problem.
		{"another reason", `builder = { harness = "claude-code", run_as = "process" }`, `coordinator = { harness = "agy" }`,
			pending + " [change roles.builder.harness" + edit + " or roles.builder.run_as" + edit + " or profiles.p.roles.coordinator.harness" + edit + "]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup(t, "[roles]\n"+tc.roles+"\n[profiles.p.roles]\n"+tc.profile+"\n")
			checkProfileLine(t, tc.want)
		})
	}
	t.Run("a coordinator's harness without subagents", func(t *testing.T) {
		setup(t, solo+"[roles]\ncoordinator = { harness = \"solo\" }\nexplorer = { harness = \"agy\" }\n[profiles.p.roles]\ncoordinator = { harness = \"solo2\" }\n")
		checkProfileLine(t, pending+" [change profiles.p.roles.coordinator.harness"+edit+"]")
	})
}

// checkProfileLine checks the problems and the fix of profile p, which has none if want is empty.
func checkProfileLine(t *testing.T, want string) {
	t.Helper()
	got := line(t, run(), "roles", "profile p")
	if want == "" {
		if !strings.HasPrefix(got, "ok ") {
			t.Errorf("got  %s\nwant no problem", got)
		}
	} else if !strings.HasPrefix(got, "warn ") || !strings.HasSuffix(got, ")"+want) && !strings.HasSuffix(got, "high"+want) {
		t.Errorf("got  %s\nwant …%s", got, want)
	}
}
