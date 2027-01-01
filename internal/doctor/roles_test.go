package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const (
	asSubagent  = ", as a subagent (the coordinator's harness)"
	asProcess   = ", as a separate process (another harness than the coordinator's), with auto permissions"
	fullProcess = ", as a separate process (another harness than the coordinator's), with full permissions"
	setProcess  = ", as a separate process (set by run_as), with auto permissions"

	builderLine  = "ok builder: claude-code, model opus (alias strongest)" + asSubagent
	explorerLine = "ok explorer: claude-code, model opus (alias strongest)" + asSubagent
	reviewerLine = "ok reviewer: agy, its default model, effort high" + asProcess
	profileLine  = "ok profile test (default): the roles above run on it"

	inProfile = " in ~/.config/mh/config.d/00-test-profile.toml"
	// The reviewer's finding when it's a subagent in agy.
	noEffort = `; effort = "high" has no effect for a subagent in agy [remove profiles.test.roles.reviewer.effort` + inProfile + ", unless another harness uses it]"
)

func TestRoles(t *testing.T) {
	const coordinator = "claude-code, model opus (alias strongest), effort high"
	for _, tc := range []struct {
		name, cfg string
		settings  []string
		want      []string
	}{
		{"defaults", "", nil, []string{"ok coordinator: " + coordinator, builderLine, explorerLine, reviewerLine, profileLine}},
		{"agy as the coordinator", "", []string{
			"coordinator.harness=agy", "coordinator.effort=", "builder.model=flash", "reviewer.harness=claude-code", "reviewer.model=opus[1m]",
		}, []string{
			"ok coordinator: agy, its default model; it doesn't report permission prompts, interrupts and session ends",
			"ok builder: agy, model flash" + asSubagent,
			"ok explorer: agy, the coordinator's model" + asSubagent,
			"ok reviewer: claude-code, model opus[1m], effort high" + asProcess,
			profileLine,
		}},
		{"models that aren't Claude's", "", []string{
			"coordinator.model=gpt-9", "reviewer.harness=claude-code", "reviewer.model=reviewer", "reviewer.run_as=process", "models.reviewer=gemini-4-neon",
		}, []string{
			`warn coordinator: claude-code, model gpt-9, effort high; "gpt-9" is neither an alias nor a Claude model that mh knows [correct profiles.test.roles.coordinator.model` + inProfile + `, unless Claude Code takes it]`,
			builderLine, explorerLine,
			`warn reviewer: claude-code, model gemini-4-neon (alias reviewer), effort high` + setProcess + `; "gemini-4-neon" is neither an alias nor a Claude model that mh knows [correct models.reviewer` + inProfile + `, unless Claude Code takes it]`,
			profileLine,
		}},
		{"settings that only a process has", `
[roles]
builder = { timeout = "1h" }
explorer = { timeout = "1h" }
reviewer = { timeout = "1h" }
`, []string{"explorer.harness=agy", "reviewer.harness=", "reviewer.permissions=auto"}, []string{
			"ok coordinator: " + coordinator,
			"warn " + strings.TrimPrefix(builderLine, "ok ") + `; timeout = "1h" has no effect for a subagent [remove roles.builder.timeout with mh config edit, unless the role is a process in some tasks]`,
			"ok explorer: agy, its default model" + asProcess,
			"warn reviewer: claude-code, the coordinator's model, effort high" + asSubagent + `; permissions = "auto" has no effect for a subagent; timeout = "1h" has no effect for a subagent ` +
				"[remove profiles.test.roles.reviewer.permissions" + inProfile + " and roles.reviewer.timeout with mh config edit, unless the role is a process in some tasks]",
			profileLine,
		}},
		{"an unknown coordinator harness", "", []string{"coordinator.harness=nope"}, []string{reviewerLine}},
		{"an invalid builder model", "", []string{"builder.model=flash"}, []string{"ok coordinator: " + coordinator, explorerLine, reviewerLine}},
		{"no valid role", "", []string{"coordinator.harness=nope", "reviewer.harness=nope"}, []string{
			"warn roles: not checked, since no role is valid [correct the config first]",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup(t, tc.cfg, tc.settings...)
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
		agy        = "warn profile agy: coordinator: agy, its default model, effort high; it doesn't report permission prompts, interrupts and session ends; " + subagents + "; reviewer: agy, the coordinator's model, effort high" + asSubagent + noEffort
		own        = `warn profile own: coordinator: claude-code, model gpt-9, effort high; builder: claude-code, model sonnet` + asSubagent + `; explorer: claude-code, model opus (alias strongest)` + asSubagent + `; reviewer: agy, its default model, effort high` + asProcess + `; "gpt-9" is neither an alias nor a Claude model that mh knows [correct profiles.own.roles.coordinator.model with mh config edit, unless Claude Code takes it]`
	)
	wantIn(t, run(), "roles", configured, builderLine, explorerLine, reviewerLine, profileLine, agy, own)

	// Load checks profiles without --set, so only doctor sees this.
	got := in(run("roles.builder.model=haiku"), "roles")
	const want = `warn profile agy: doesn't work with MH_SET or --set: roles.builder: can't be a subagent, since its model "haiku" isn't a model agy subagents take; use inherit, flash_lite, flash, pro, or an empty value for the coordinator's model; for another model, set roles.builder.run_as = "process" (roles.builder.model = "haiku" from --set; roles.coordinator.harness = "agy" from profile agy) [change profiles.agy, MH_SET or --set]`
	if len(got) != 7 || got[5] != want {
		t.Errorf("with --set: %q\nwant %q", got, want)
	}

	// The configured roles' errors aren't repeated for each profile.
	if got := in(run("roles.reviewer.harness=nope"), "roles"); len(got) != 3 {
		t.Errorf("invalid reviewer: %q", got)
	}

	remove(t, filepath.Join(bin, "git"))
	wantIn(t, run(), "roles", configured, builderLine, explorerLine, reviewerLine, profileLine, "warn profiles: not checked, since git doesn't work [fix git first]")
}

// The fix names the alias, and where that's set, if the role's model is one.
func TestUnknownModelFromAnAlias(t *testing.T) {
	e, _ := setup(t, `
[profiles.p.roles]
coordinator = { model = "fast" }
reviewer = { harness = "claude-code", model = "gemini-4-neon", run_as = "process" }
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
reviewer = { harness = "claude-code", model = "custom", run_as = "process" }
[profiles.both.roles]
coordinator = { model = "custom" }
reviewer = { harness = "claude-code", model = "gpt-9", run_as = "process" }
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

// New tasks of a type can't run on the profile that it names if that doesn't work with --set,
// as with the default one, unless it's about a role that the type lacks.
func TestATypesProfileThatDoesNotWork(t *testing.T) {
	const cfg = "[profiles.p.roles.coordinator]\nharness = \"agy\"\n[profiles.q.roles.builder]\ntimeout = \"1h\"\n"
	e, _ := setup(t, cfg)
	survey := tasktypetest.Register(t)
	check := func(profile, named, sets, want string) {
		t.Helper()
		all := strings.Split(sets, ";")
		if named != "" {
			all = append(all, "types."+named+".profile="+profile)
		}
		if got := line(t, run(all...), "roles", "profile "+profile); !strings.HasPrefix(got, want+" profile "+profile+": ") {
			t.Errorf("%s with %q, named by %q: %s\nwant %s", profile, sets, named, got, want)
		}
	}
	for _, tc := range []struct{ role, named, want string }{
		{"builder", "", "warn"},
		{"builder", "development", "fail"},
		{"builder", survey.Name, "warn"},
		{"explorer", survey.Name, "fail"},
	} {
		check("p", tc.named, "roles."+tc.role+".model=haiku", tc.want)
	}

	// Load leaves the profiles out while the config files' roles have errors.
	write(t, e.ConfigFile, cfg+"[roles.reviewer]\ntimeout = \"soon\"\n")
	check("q", "", "runner.kind=terminal", "warn")
	check("q", survey.Name, "runner.kind=terminal", "fail")

	// A new task drops the profile's model for a harness that --set replaces.
	write(t, e.ConfigFile, "[profiles.p.roles]\ncoordinator = { harness = \"agy\" }\nbuilder = { model = \"flash\" }\n")
	check("p", "", "roles.coordinator.harness=claude-code", "warn")
	check("p", "development", "roles.coordinator.harness=claude-code", "ok")
	// Then it can also get the default profile's model, which doesn't suit the new harness.
	testutil.SetProfile(t, e, "builder.harness=claude-code", "reviewer.effort=")
	check("p", "", "roles.builder.harness=agy", "ok")
	check("p", "development", "roles.builder.harness=agy", "fail")

	// A new task records harnesses that the profile doesn't set, but errors name where they're from.
	write(t, e.ConfigFile, "[profiles.p.roles.explorer]\nmodel = \"haiku\"\nrun_as = \"process\"\n")
	testutil.SetProfile(t, e, "builder.harness=", "coordinator.harness=agy")
	for _, explorer := range []string{"", `; roles.explorer.harness = "agy" from profile test`} {
		if explorer != "" {
			testutil.SetProfile(t, e, "explorer.harness=agy")
		}
		got := line(t, run("roles.explorer.run_as=subagent", "types.development.profile=p"), "roles", "profile p")
		want := `(roles.explorer.model = "haiku" from profile p` + explorer +
			`; roles.explorer.run_as = "subagent" from --set; roles.coordinator.harness = "agy" from profile test)`
		if !strings.HasPrefix(got, "fail ") || !strings.Contains(got, want) {
			t.Errorf("got  %s\nwant …%s", got, want)
		}
	}
}

// A profile can make a subagent of a process, whose own settings then have no effect.
func TestProfilesChangeRunModes(t *testing.T) {
	setup(t, `
[roles.builder]
timeout = "1h"
[profiles.p.roles]
builder = { permissions = "auto" }
explorer = { run_as = "process", model = "gpt-9" }
[profiles.q.roles]
builder = { harness = "" }
reviewer = { run_as = "" }
`, "builder.harness=agy", "builder.permissions=full", "reviewer.harness=", "reviewer.run_as=subagent")
	const (
		coordinator = "coordinator: claude-code, model opus (alias strongest), effort high"
		builder     = "builder: agy, its default model" + fullProcess
		reviewer    = "reviewer: claude-code, the coordinator's model, effort high, as a subagent (set by run_as)"
	)
	wantIn(t, run(), "roles", "ok "+coordinator,
		"ok "+builder,
		explorerLine,
		"ok "+reviewer,
		profileLine,
		"warn profile p: "+coordinator+"; builder: agy, its default model"+asProcess+"; explorer: claude-code, model gpt-9, as a separate process (set by run_as), with auto permissions; "+reviewer+
			`; "gpt-9" is neither an alias nor a Claude model that mh knows `+
			"[correct profiles.p.roles.explorer.model with mh config edit, unless Claude Code takes it]",
		"warn profile q: "+coordinator+"; builder: claude-code, the coordinator's model"+asSubagent+"; explorer: claude-code, model opus (alias strongest)"+asSubagent+
			"; reviewer: claude-code, the coordinator's model, effort high"+asSubagent+
			`; permissions = "full" has no effect for a subagent; timeout = "1h" has no effect for a subagent `+
			"[remove profiles.test.roles.builder.permissions"+inProfile+" and roles.builder.timeout with mh config edit, unless the role is a process in some tasks]",
	)
}

func TestCoordinatorWithoutSessions(t *testing.T) {
	setup(t, "", "coordinator.harness=silent", "coordinator.effort=")
	t.Cleanup(config.RegisterInteractive("silent", config.InteractiveHarness{
		Rule:      func(m string) (string, error) { return m, nil },
		Subagents: true,
	}))
	wantIn(t, run(), "roles", "ok coordinator: silent, its default model; it doesn't report sessions, permission prompts and interrupts, "+
		"so mh keeps no document history and can't have it ask before a landing or a deletion",
		"ok builder: silent, the coordinator's model"+asSubagent, "ok explorer: silent, the coordinator's model"+asSubagent, reviewerLine, profileLine)
}

func TestFxCoordinatorRole(t *testing.T) {
	setup(t, "", "coordinator.harness=fx", "coordinator.effort=", "builder.model=", "explorer.model=")
	const role = "ok coordinator: fx, its default model"
	wantLine(t, "roles", "coordinator", role+"; it doesn't report sessions, permission prompts and interrupts, "+
		"so mh keeps no document history and can't have it ask before a landing or a deletion")
	hooked := t.TempDir() // the first fx's answer is remembered
	t.Setenv("PATH", hooked+string(os.PathListSeparator)+os.Getenv("PATH"))
	script(t, hooked, "fx", `echo '{"kind":"hook_list","enabled":true,"hooks":[]}'`)
	wantLine(t, "roles", "coordinator", role)
}

// Where subagents don't take an effort, one that's set is a warning.
func TestSubagentEffort(t *testing.T) {
	setup(t, `
[profiles.c.roles]
coordinator = { harness = "claude-code" }
explorer = { effort = "max" }
[profiles.e.roles]
explorer = { effort = "low" }
[profiles.r.roles]
reviewer = { run_as = "subagent" }
`, "coordinator.harness=agy", "builder.effort=low")
	const (
		coordinator = "coordinator: agy, its default model, effort high; it doesn't report permission prompts, interrupts and session ends"
		builder     = "builder: agy, the coordinator's model, effort low" + asSubagent
		explorer    = "explorer: agy, the coordinator's model" + asSubagent
		reviewer    = "reviewer: agy, the coordinator's model, effort high" + asSubagent
	)
	wantIn(t, run(), "roles", "ok "+coordinator,
		"warn "+builder+`; effort = "low" has no effect for a subagent in agy [remove profiles.test.roles.builder.effort`+inProfile+`, unless another harness uses it]`,
		"ok "+explorer, "warn "+reviewer+noEffort, profileLine,
		"ok profile c: coordinator: claude-code, its default model, effort high; builder: claude-code, the coordinator's model, effort low"+asSubagent+
			"; explorer: claude-code, the coordinator's model, effort max"+asSubagent+"; reviewer: agy, its default model, effort high"+asProcess,
		"warn profile e: "+coordinator+"; "+builder+"; explorer: agy, the coordinator's model, effort low"+asSubagent+"; "+reviewer+
			`; effort = "low" has no effect for a subagent in agy [remove profiles.e.roles.explorer.effort with mh config edit, unless another harness uses it]`,
		// The reviewer's effort is the default profile's, which has the finding.
		"ok profile r: "+coordinator+"; "+builder+"; "+explorer+"; reviewer: agy, the coordinator's model, effort high, as a subagent (set by run_as)",
	)

	// A profile that moves the role to such a harness.
	setup(t, "profiles.a.roles.coordinator.harness = \"agy\"\n", "builder.effort=low", "reviewer.effort=")
	found := run()
	if got := line(t, found, "roles", "builder"); !strings.HasPrefix(got, "ok ") {
		t.Errorf("in Claude Code: %s", got)
	}
	want := "; effort = \"low\" has no effect for a subagent in agy [remove profiles.test.roles.builder.effort" + inProfile + ", unless another harness uses it]"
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
		"warn reviewer: agy, the coordinator's model, effort high"+asSubagent+noEffort)
	if got := in(agy, "config"); len(got) < 2 || !strings.HasPrefix(got[0], `fail roles.builder: can't be a subagent, since its model "opus" isn't a model agy subagents take; `) ||
		!strings.HasSuffix(got[0], `; roles.coordinator.harness = "agy" from --set) [change profiles.test.roles.builder.model`+inProfile+` or models.strongest`+inProfile+` or roles.coordinator.harness in --set]`) {
		t.Errorf("config: %q", got)
	}
}

// The default profile's roles are the configured ones, so its errors hide them.
func TestInvalidDefaultProfile(t *testing.T) {
	const invalid = "warn roles: not checked, since no role is valid [correct the config first]"
	for _, tc := range []struct{ name, roles, want string }{
		{"no coordinator harness, and a key that's no profile's", `builder = { harness = "nope", timeout = "1h" }` + "\n" + `reviewer.harness = ""`, invalid},
		{"no coordinator harness, and an unknown one", `reviewer.harness = "nope"`, invalid},
		{"a key that's no profile's", `coordinator.harness = "claude-code"` + "\n" + `builder = { harness = "nope", timeout = "1h" }` + "\n" + `explorer.timeout = "1h"` + "\n" + `reviewer.run_as = "x"`,
			"ok coordinator: claude-code, its default model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupOwn(t, "roles.profile = \"main\"\n[profiles.main.roles]\n"+tc.roles)
			wantIn(t, run(), "roles", tc.want)
		})
	}
}

// An error about a subagent's model names the key that holds it, for both forms of an alias.
func TestSubagentModelFromAnAlias(t *testing.T) {
	for alias, key := range map[string]string{`"gpt-9"`: "models.local", `{ id = "gpt-9" }`: "models.local.id"} {
		setup(t, "[models]\nlocal = "+alias+"\n", "builder.model=local")
		got := line(t, run(), "config", "profiles.test")
		if want := "; " + key + ` = "gpt-9" from `; !strings.Contains(got, want) {
			t.Errorf("%s: %s\nlacks %s", alias, got, want)
		}
		if want := " [change profiles.test.roles.builder.model" + inProfile + " or " + key + " with mh config edit or profiles.test.roles.coordinator.harness" + inProfile + "]"; !strings.HasSuffix(got, want) {
			t.Errorf("%s: %s\nwant …%s", alias, got, want)
		}
	}
}

// A profile's finding leaves out the problems that it inherits from the
// configured roles, but not its own of the same kind.
func TestProfileRepeatsOnlyItsOwnProblems(t *testing.T) {
	const edit = " with mh config edit"
	for _, tc := range []struct{ name, settings, profile, want string }{
		{"the config's timeout", "reviewer.harness=", `explorer = { model = "sonnet" }`, ""},
		{"the same permissions", "builder.permissions=full", `builder = { permissions = "full" }`,
			`; permissions = "full" has no effect for a subagent [remove profiles.p.roles.builder.permissions` + edit + ", unless the role is a process in some tasks]"},
		{"the same model", "coordinator.model=gpt-9", `coordinator = { model = "gpt-9" }`,
			`; "gpt-9" is neither an alias nor a Claude model that mh knows [correct profiles.p.roles.coordinator.model` + edit + ", unless Claude Code takes it]"},
		{"another role", "builder.harness=agy;builder.permissions=full", `explorer = { model = "sonnet" }`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup(t, "[roles.reviewer]\ntimeout = \"1h\"\n[profiles.p.roles]\n"+tc.profile+"\n", strings.Split(tc.settings, ";")...)
			checkProfileLine(t, tc.want)
		})
	}
}

// checkProfileLine checks the problems and the fix of profile p, which has none if want is empty.
func checkProfileLine(t *testing.T, want string) {
	t.Helper()
	got := line(t, run(), "roles", "profile p")
	if want == "" {
		if !strings.HasPrefix(got, "ok ") {
			t.Errorf("got  %s\nwant no problem", got)
		}
	} else if !strings.HasPrefix(got, "warn ") || !strings.HasSuffix(got, ")"+want) && !strings.HasSuffix(got, " permissions"+want) && !strings.HasSuffix(got, "high"+want) {
		t.Errorf("got  %s\nwant …%s", got, want)
	}
}

func TestKeyErrors(t *testing.T) {
	plain := &config.KeyError{Key: "a", Message: "is wrong"}
	cutShort := &config.KeyError{Key: "b", Message: "couldn't be checked", Err: context.Canceled}
	err := fmt.Errorf("invalid config: %w", errors.Join(plain, errors.New("another"), cutShort))
	if got := keyErrors(err, cutShort); !slices.Equal(got, []*config.KeyError{plain, cutShort, cutShort}) {
		t.Errorf("got %q", got)
	}
}
