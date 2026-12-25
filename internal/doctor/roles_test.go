package doctor

import (
	"path/filepath"
	"strings"
	"testing"
)

const (
	builderLine  = "ok builder: subagent in claude-code, model opus (alias strongest)"
	explorerLine = "ok explorer: subagent in claude-code, model opus (alias strongest)"
	reviewerLine = "ok reviewer: agy, its default model, effort high"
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
			"ok builder: subagent in agy, model flash",
			"ok explorer: subagent in agy, the coordinator's model",
			"ok reviewer: claude-code, model opus[1m], effort high",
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
			`warn reviewer: claude-code, model gemini-4-neon (alias reviewer), effort high; "gemini-4-neon" is neither an alias nor a Claude model that mh knows [correct models.reviewer with mh config edit, unless Claude Code takes it]`,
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
		subagents  = "builder: subagent in agy, the coordinator's model; explorer: subagent in agy, the coordinator's model"
		agy        = "ok profile agy: coordinator: agy, its default model, effort high; it doesn't report permission prompts, interrupts and session ends; " + subagents + "; reviewer: agy, its default model, effort high"
		own        = `warn profile own: coordinator: claude-code, model gpt-9, effort high; builder: subagent in claude-code, model sonnet; explorer: subagent in claude-code, model opus (alias strongest); reviewer: agy, its default model, effort high; "gpt-9" is neither an alias nor a Claude model that mh knows [correct profiles.own.roles.coordinator.model with mh config edit, unless Claude Code takes it]`
	)
	wantIn(t, run(), "roles", configured, builderLine, explorerLine, reviewerLine, agy, own)

	// Load checks profiles without --set, so only doctor sees this.
	got := in(run("roles.builder.model=haiku"), "roles")
	const want = `warn profile agy: doesn't work with MH_SET or --set: roles.builder.model (from --set): "haiku" isn't a model agy subagents take; use inherit, flash_lite, flash, pro, or an empty value for the coordinator's model [change profiles.agy, MH_SET or --set]`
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
	const cfg = "[models]\nfast = \"haiku\"\n[profiles.p.roles.builder]\nmodel = \"fast\"\n[profiles.q.roles.builder]\neffort = \"high\"\n"
	e, _ := setup(t, cfg)
	got := line(t, run("models.fast=flash"), "roles", "profile p")
	const want = `warn profile p: doesn't work with MH_SET or --set: roles.builder.model (from profile p): "flash" (alias models.fast, from --set) isn't a Claude model; `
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
