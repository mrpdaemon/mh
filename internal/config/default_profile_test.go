package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
)

const (
	standalone = `
[profiles.main.roles]
coordinator = { harness = "claude-code", model = "sonnet", effort = "low" }
reviewer    = { harness = "agy", effort = "medium" }
`
	mainDefault = "[roles]\nprofile = \"main\"\n" + standalone
)

// errorLines loads the config and returns its errors, with $CONFIG for the
// config folder, and the roles that they're about.
func errorLines(t *testing.T, dir string, sets ...string) (lines, roles []string) {
	t.Helper()
	_, err := config.Load(ctx, config.Options{Sets: sets})
	if err == nil {
		return nil, nil
	}
	for _, err := range err.(interface{ Unwrap() []error }).Unwrap() {
		var ke *config.KeyError
		if !errors.As(err, &ke) {
			t.Fatalf("not a KeyError: %v", err)
		}
		lines = append(lines, strings.ReplaceAll(ke.Error(), dir, "$CONFIG"))
		roles = append(roles, ke.Role)
	}
	return lines, roles
}

func TestDefaultProfile(t *testing.T) {
	const cc = "default for claude-code"
	type role struct{ harness, model, effort string }
	type roles struct{ coordinator, builder, explorer, reviewer role }
	for _, c := range []struct {
		name, config string
		env          string
		sets         []string
		profile      string // on top of the default, if not empty
		want         roles
		sources      map[string]string // below roles.; a file by its name in the config folder
	}{
		{
			name: "roles it leaves out follow the coordinator", config: mainDefault,
			want: roles{role{"claude-code", "sonnet", "low"}, role{"", "", ""}, role{"", "", ""}, role{"agy", "", "medium"}},
			sources: map[string]string{
				"profile":             "config.toml",
				"coordinator.harness": "profile main", "coordinator.model": "profile main", "coordinator.effort": "profile main",
				"builder.harness": "", "builder.model": cc, "builder.timeout": "default", "explorer.model": cc,
				"reviewer.harness": "profile main", "reviewer.model": "default for agy", "reviewer.effort": "profile main",
			},
		},
		{
			name: "complete", config: "roles.profile = 'main'\n[profiles.main.roles]\n" + `
coordinator = { harness = "agy", model = "gem", effort = "high" }
builder     = { harness = "claude-code", model = "sonnet", effort = "low", run_as = "process", permissions = "auto" }
explorer    = { harness = "", model = "flash", effort = "" }
reviewer    = { harness = "claude-code", model = "strongest" }
`,
			want: roles{role{"agy", "gem", "high"}, role{"claude-code", "sonnet", "low"}, role{"", "flash", ""}, role{"claude-code", "strongest", ""}},
			sources: map[string]string{
				"builder.run_as": "profile main", "builder.permissions": "profile main", "explorer.harness": "profile main", "reviewer.model": "profile main",
			},
		},
		{
			name: "only the coordinator's harness", config: "roles.profile = 'main'\nprofiles.main.roles.coordinator.harness = 'claude-code'",
			want:    roles{role{"claude-code", "", ""}, role{"", "", ""}, role{"", "", ""}, role{"", "", ""}},
			sources: map[string]string{"coordinator.model": cc, "coordinator.effort": "", "reviewer.harness": "", "reviewer.model": cc},
		},
		{
			name: "in agy", config: "roles.profile = 'main'\nprofiles.main.roles.coordinator.harness = 'agy'",
			want:    roles{coordinator: role{"agy", "", ""}},
			sources: map[string]string{"coordinator.model": "default for agy", "builder.model": "default for agy", "explorer.model": "default for agy"},
		},
		{
			name: "in pi", config: "roles.profile = 'main'\nprofiles.main.roles.coordinator.harness = 'pi'",
			want:    roles{coordinator: role{"pi", "", ""}},
			sources: map[string]string{"coordinator.model": "default for pi", "builder.model": "default for pi", "reviewer.harness": "", "reviewer.model": "default for pi"},
		},
		{
			name: "in fx", config: "roles.profile = 'main'\nprofiles.main.roles.coordinator.harness = 'fx'",
			want:    roles{coordinator: role{"fx", "", ""}},
			sources: map[string]string{"coordinator.model": "default for fx", "builder.model": "default for fx", "explorer.model": "default for fx"},
		},
		{
			name: "a builder with its own harness", config: mainDefault + "builder.harness = 'fake'",
			want:    roles{role{"claude-code", "sonnet", "low"}, role{"fake", "", ""}, role{"", "", ""}, role{"agy", "", "medium"}},
			sources: map[string]string{"builder.model": "default for fake"},
		},
		{
			name: "MH_SET and --set on top", config: mainDefault, env: "roles.builder.model=haiku", sets: []string{"roles.reviewer.harness=fake", "roles.explorer.run_as=process"},
			want: roles{role{"claude-code", "sonnet", "low"}, role{"", "haiku", ""}, role{"", "", ""}, role{"fake", "", "medium"}},
			sources: map[string]string{
				"builder.model": "MH_SET", "reviewer.harness": "--set", "explorer.run_as": "--set", "reviewer.model": "default for agy",
			},
		},
		{
			name: "named by --set", config: standalone, sets: []string{"roles.profile=main"},
			want:    roles{role{"claude-code", "sonnet", "low"}, role{"", "", ""}, role{"", "", ""}, role{"agy", "", "medium"}},
			sources: map[string]string{"profile": "--set", "coordinator.model": "profile main"},
		},
		{
			name: "changed by --set", config: mainDefault, sets: []string{"profiles.main.roles.builder.model=haiku"},
			want:    roles{role{"claude-code", "sonnet", "low"}, role{"", "haiku", ""}, role{"", "", ""}, role{"agy", "", "medium"}},
			sources: map[string]string{"builder.model": "profile main"},
		},
		{
			name: "another profile", config: mainDefault + "[profiles.quick.roles]\ncoordinator.effort = 'high'\nbuilder.model = 'haiku'", profile: "quick",
			want:    roles{role{"claude-code", "sonnet", "high"}, role{"", "haiku", ""}, role{"", "", ""}, role{"agy", "", "medium"}},
			sources: map[string]string{"coordinator.model": "profile main", "coordinator.effort": "profile quick", "builder.model": "profile quick", "explorer.model": cc},
		},
		{
			name: "another profile with other harnesses", config: mainDefault + "builder.model = 'haiku'\n[profiles.quick.roles]\ncoordinator.harness = 'agy'\nreviewer.harness = 'fake'", profile: "quick",
			want: roles{role{"agy", "", "low"}, role{"", "", ""}, role{"", "", ""}, role{"fake", "", "medium"}},
			sources: map[string]string{
				"coordinator.harness": "profile quick", "coordinator.model": "default for agy", "coordinator.effort": "profile main",
				"builder.model": "default for agy", "reviewer.model": "default for fake",
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := setupOwn(t, map[string]string{"config.toml": c.config})
			t.Setenv("MH_SET", c.env)
			l := mustLoad(t, c.sets...)
			if len(l.Warnings) != 0 {
				t.Errorf("warnings = %q", l.Warnings)
			}
			if c.profile != "" {
				var err error
				if l, err = l.WithRoles(ctx, "profile "+c.profile, l.Config.Profiles[c.profile].Roles); err != nil {
					t.Fatal(err)
				}
			}
			of := func(name string) role {
				r := l.Config.Role(name)
				return role{r.Harness, r.Model, r.Effort}
			}
			if got := (roles{of("coordinator"), of("builder"), of("explorer"), of("reviewer")}); got != c.want {
				t.Errorf("roles = %+v\nwant    %+v", got, c.want)
			}
			sources := map[string]string{}
			for key, source := range c.sources {
				if source == "config.toml" {
					source = e.ConfigFile
				}
				sources["roles."+key] = source
			}
			checkSources(t, l, sources)
		})
	}
}

func TestDefaultProfileErrors(t *testing.T) {
	const (
		file, more = "$CONFIG/config.toml", "$CONFIG/config.d/10.toml"
		none       = "roles.profile: the config has no default profile; run mh init to create one"
	)
	for _, c := range []struct {
		name, config, more string
		sets               []string
		want               []string
		roles              []string // that the errors are about; nil: none is about one
	}{
		{name: "stands alone", config: mainDefault},
		{name: "none", want: []string{none}},
		{
			name: "none, with profiles and roles in files", want: []string{none},
			config: standalone + "[profiles.other.roles.builder]\nrun_as = 'x'\n[roles.reviewer]\nharness = 'agy'\n[roles.builder]\nrun_as = 'process'\nharness = 'claude-code'",
		},
		{
			name: "none, and what else is wrong", config: "[roles]\nprofile = ''\nbuilder.timeout = 'soon'\ncoordinator.harness = 'fake'",
			want: []string{
				`roles.coordinator.harness (from ` + file + `): "fake" can't run the coordinator; interactive harnesses: agy, claude-code, fx, pi`,
				`roles.builder.timeout (from ` + file + `): "soon" is not a positive duration such as 30m`,
				`roles.profile (from ` + file + `): the config has no default profile; run mh init to create one`,
			},
			roles: []string{"coordinator", "builder", ""},
		},
		{
			name: "turned off by --set", config: mainDefault, sets: []string{"roles.profile="},
			want: []string{`roles.profile (from --set): the config has no default profile; run mh init to create one`},
		},
		{
			name: "unknown name", config: "[roles]\nprofile = 'man'\nbuilder.model = 'haiku'\n[profiles.other.roles.builder]\nrun_as = 'x'" + standalone,
			want: []string{`roles.profile (from ` + file + `): no profile named "man"; want one of main, other`},
		},
		{
			name: "no profiles", sets: []string{"roles.profile=main"},
			want: []string{`roles.profile (from --set): no profile named "main"; none are configured`},
		},
		{
			name: "without the coordinator's harness", config: "roles.profile = 'main'", more: "[profiles.main.roles]\ncoordinator.model = 'opus'\nbuilder.harness = 'nope'\n[profiles.other.roles.builder]\nrun_as = 'x'",
			want: []string{
				`profiles.main.roles.coordinator.harness (from ` + more + `): must be set, since main is the default profile (roles.profile)`,
				`profiles.main.roles.builder.harness (from ` + more + `): no harness named "nope"`,
			},
			roles: []string{"coordinator", "builder"},
		},
		{
			name: "with an empty one", config: "roles.profile = 'a.b'\n[profiles.'a.b'.roles]\ncoordinator.harness = ''", more: "profiles.'a.b'.roles.builder.model = 'opus'",
			want:  []string{`profiles."a.b".roles.coordinator.harness (from ` + file + `): must be set, since a.b is the default profile (roles.profile)`},
			roles: []string{"coordinator"},
		},
		{
			name: "one from --set isn't the profile's", config: "roles.profile = 'main'\n[profiles.main]", sets: []string{"roles.coordinator.harness=agy"},
			want:  []string{`profiles.main.roles.coordinator.harness (from ` + file + `): must be set, since main is the default profile (roles.profile)`},
			roles: []string{"coordinator"},
		},
		{
			name: "one from --set, with a reviewer", config: "roles.profile = 'main'\n[profiles.main.roles]\nreviewer = { harness = 'agy', effort = 'high' }", sets: []string{"roles.coordinator.harness=claude-code"},
			want:  []string{`profiles.main.roles.coordinator.harness (from ` + file + `): must be set, since main is the default profile (roles.profile)`},
			roles: []string{"coordinator"},
		},
		{
			name: "and a model from --set that doesn't suit it", config: "roles.profile = 'main'\n[profiles.main]", sets: []string{"roles.coordinator.harness=claude-code", "roles.builder.model=gem"},
			want: []string{
				`roles.builder: can't be a subagent, since its model "gem" isn't a Claude model; Claude Code subagents take opus, sonnet, haiku, fable, or an ID like claude-<family>-…; ` +
					`for another model, set roles.builder.run_as = "process" (roles.builder.model = "gem" from --set; roles.coordinator.harness = "claude-code" from --set)`,
				`profiles.main.roles.coordinator.harness (from ` + file + `): must be set, since main is the default profile (roles.profile)`,
			},
			roles: []string{"builder", "coordinator"},
		},
		{
			name: "a coordinator that can't run", config: "roles.profile = 'main'\nprofiles.main.roles.coordinator.harness = 'fake'",
			want:  []string{`profiles.main.roles.coordinator.harness (from ` + file + `): "fake" can't run the coordinator; interactive harnesses: agy, claude-code, fx, pi`},
			roles: []string{"coordinator"},
		},
		{
			name: "values and a role that can't run", config: mainDefault + "explorer.run_as = 'x'", more: "[models]\ngem = 'gemini-pro'\n[profiles.main.roles]\nbuilder.model = 'gem'\nreviewer.permissions = 'none'",
			want: []string{
				`profiles.main: the builder can't be a subagent, since its model "gemini-pro" isn't a Claude model; Claude Code subagents take opus, sonnet, haiku, fable, or an ID like claude-<family>-…; ` +
					`for another model, set profiles.main.roles.builder.run_as = "process" (roles.builder.model = "gem" from profile main; models.gem = "gemini-pro" from ` + more + `; roles.coordinator.harness = "claude-code" from profile main)`,
				`profiles.main.roles.explorer.run_as (from ` + file + `): "x" must be one of subagent, process`,
				`profiles.main.roles.reviewer.permissions (from ` + more + `): "none" must be one of auto, full`,
			},
			roles: []string{"builder", "explorer", "reviewer"},
		},
		{
			name: "a model of another harness in fx", config: "roles.profile = 'main'\n[profiles.main.roles]\ncoordinator.harness = 'fx'\nbuilder.model = 'opus'",
			want: []string{"profiles.main: the builder can't be a subagent, since its model \"opus\" is another harness's model name; use an ID from `fx models`, such as <provider>/<model>, or an empty value for the coordinator's model " +
				`(roles.builder.model = "opus" from profile main; roles.coordinator.harness = "fx" from profile main)`},
			roles: []string{"builder"},
		},
		{
			name: "a key it can't set", config: mainDefault + "builder.timeout = 'soon'",
			want:  []string{`profiles.main.roles.builder.timeout (from ` + file + `): can't be overridden; for the builder, only harness, model, effort, run_as, permissions can`},
			roles: []string{"builder"},
		},
		{
			name: "keys it can't set, and all that's wrong besides", config: "roles.profile = 'main'\n[profiles.main.roles]\ncoordinator = { harness = 'fake', run_as = 'x' }\nbuilder = { harness = 'nope', timeout = '3h' }\nplanner.model = 'opus'",
			want: []string{
				`profiles.main.roles.builder.timeout (from ` + file + `): can't be overridden; for the builder, only harness, model, effort, run_as, permissions can`,
				`profiles.main.roles.coordinator.run_as (from ` + file + `): can't be overridden; for the coordinator, only harness, model, effort can`,
				`profiles.main.roles.planner (from ` + file + `): unknown role; want one of builder, coordinator, explorer, reviewer`,
				`profiles.main.roles.coordinator.harness (from ` + file + `): "fake" can't run the coordinator; interactive harnesses: agy, claude-code, fx, pi`,
				`profiles.main.roles.builder.harness (from ` + file + `): no harness named "nope"`,
			},
			roles: []string{"builder", "coordinator", "", "coordinator", "builder"},
		},
		{
			name: "a key it can't set, without the coordinator's harness", config: "roles.profile = 'main'\n[profiles.main.roles]\nbuilder = { harness = 'nope', timeout = '1h' }\nreviewer = { harness = 'nope' }",
			want: []string{
				`profiles.main.roles.builder.timeout (from ` + file + `): can't be overridden; for the builder, only harness, model, effort, run_as, permissions can`,
				`profiles.main.roles.coordinator.harness (from ` + file + `): must be set, since main is the default profile (roles.profile)`,
				`profiles.main.roles.builder.harness (from ` + file + `): no harness named "nope"`,
				`profiles.main.roles.reviewer.harness (from ` + file + `): no harness named "nope"`,
			},
			roles: []string{"builder", "coordinator", "builder", "reviewer"},
		},
		{
			// In agy, the builder may turn out to be a subagent, for which permissions don't count.
			name: "what may follow from the missing harness", config: "roles.profile = 'main'\n[harnesses.agy.headless]\nargv = ['agy', '{prompt}']\n[profiles.main.roles]\nbuilder = { harness = 'agy', permissions = 'auto' }\nreviewer = { harness = 'agy', permissions = 'auto', run_as = 'process' }",
			want: []string{
				`profiles.main.roles.coordinator.harness (from ` + file + `): must be set, since main is the default profile (roles.profile)`,
				`profiles.main: the reviewer can't be a separate process with permissions = "auto", since the argv of "agy" has no @access; add it to harnesses.agy.headless.argv ` +
					`(roles.reviewer.permissions = "auto" from profile main; roles.reviewer.harness = "agy" from profile main; roles.reviewer.run_as = "process" from profile main)`,
			},
			roles: []string{"coordinator", "reviewer"},
		},
		{
			// pi has no subagents, so there the reviewer is a process whatever the harness turns out to be.
			name: "what doesn't follow from it, in pi", config: "roles.profile = 'main'\n[profiles.main.roles]\nreviewer = { harness = 'pi', permissions = 'auto' }",
			want: []string{
				`profiles.main.roles.coordinator.harness (from ` + file + `): must be set, since main is the default profile (roles.profile)`,
				`profiles.main: the reviewer can't be a separate process with permissions = "auto", since "pi" has no harnesses.pi.headless.access.auto ` +
					`(roles.reviewer.permissions = "auto" from profile main; roles.reviewer.harness = "pi" from profile main)`,
			},
			roles: []string{"coordinator", "reviewer"},
		},
		{
			name: "a subagent in pi", config: "roles.profile = 'main'\n[profiles.main.roles]\ncoordinator.harness = 'pi'\nreviewer.run_as = 'subagent'",
			want: []string{`profiles.main: the reviewer can't be a subagent, since "pi" has none ` +
				`(roles.reviewer.run_as = "subagent" from profile main; roles.coordinator.harness = "pi" from profile main)`},
			roles: []string{"reviewer"},
		},
		{
			name: "a timeout is the config's", config: mainDefault + "[roles.builder]\ntimeout = 'soon'",
			want:  []string{`roles.builder.timeout (from ` + file + `): "soon" is not a positive duration such as 30m`},
			roles: []string{"builder"},
		},
		{
			name: "a value from --set is the config's", config: mainDefault, sets: []string{"roles.reviewer.harness=nope"},
			want:  []string{`roles.reviewer.harness (from --set): no harness named "nope"`},
			roles: []string{"reviewer"},
		},
		{
			name: "--set repairs the profile only there", config: mainDefault + "builder.harness = 'nope'", sets: []string{"roles.builder.harness=fake"},
			want:  []string{`profiles.main.roles.builder.harness (from ` + file + `): no harness named "nope"`},
			roles: []string{"builder"},
		},
		{name: "--set repairs the profile", config: mainDefault + "builder.harness = 'nope'", sets: []string{"profiles.main.roles.builder.harness=fake"}},
		{name: "--set as an error says", config: mainDefault + "builder.model = 'gem'", sets: []string{"profiles.main.roles.builder.run_as=process"}},
		{
			name: "roles in files", config: mainDefault + "[roles.coordinator]\nharness = 'agy'\n[roles.builder]\ntimeout = '1h'\npermissions = ''\nrun_as = 'x'", more: "roles.builder.run_as = 'process'",
			want: []string{
				`roles.coordinator.harness (from ` + file + `): is set in profiles now; move it to profiles.main.roles.coordinator.harness`,
				`roles.builder.run_as (from ` + file + `): is set in profiles now; move it to profiles.main.roles.builder.run_as`,
				`roles.builder.permissions (from ` + file + `): is set in profiles now; move it to profiles.main.roles.builder.permissions`,
				`roles.builder.run_as (from ` + more + `): is set in profiles now; move it to profiles.main.roles.builder.run_as`,
			},
			roles: []string{"coordinator", "builder", "builder", "builder"},
		},
		{name: "timeouts in files", config: mainDefault + "[roles.builder]\ntimeout = '1h'"},
		{name: "the same keys from --set", config: mainDefault, sets: []string{"roles.builder.harness=fake", "roles.builder.model=m", "roles.builder.effort=low", "roles.builder.run_as=process", "roles.builder.permissions=auto", "roles.coordinator.model=haiku"}},
		{
			name: "another profile on top", config: mainDefault + "[profiles.other.roles]\nexplorer.run_as = 'subagent'\nexplorer.harness = 'agy'",
			want: []string{`profiles.other: the explorer can't be a subagent, since it runs in "agy" and the coordinator in "claude-code" ` +
				`(roles.explorer.harness = "agy" from profile other; roles.explorer.run_as = "subagent" from profile other; roles.coordinator.harness = "claude-code" from profile main)`},
		},
		{
			name: "another profile's model", config: mainDefault + "[profiles.other.roles]\nbuilder.model = 'gem'",
			want: []string{`profiles.other: the builder can't be a subagent, since its model "gem" isn't a Claude model; Claude Code subagents take opus, sonnet, haiku, fable, or an ID like claude-<family>-…; ` +
				`for another model, set profiles.other.roles.builder.run_as = "process" (roles.builder.model = "gem" from profile other; roles.coordinator.harness = "claude-code" from profile main)`},
		},
		{
			name: "another profile isn't checked over a broken one", config: mainDefault + "builder.run_as = 'x'\n[profiles.other.roles]\nexplorer.run_as = 'y'",
			want:  []string{`profiles.main.roles.builder.run_as (from ` + file + `): "x" must be one of subagent, process`},
			roles: []string{"builder"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := setupOwn(t, map[string]string{"config.toml": c.config, "config.d/10.toml": c.more})
			got, roles := errorLines(t, filepath.Dir(e.ConfigFile), c.sets...)
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("errors:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
			want := c.roles
			if want == nil && len(c.want) > 0 {
				want = make([]string, len(c.want))
			}
			if !reflect.DeepEqual(roles, want) {
				t.Errorf("about the roles %q, want %q", roles, want)
			}
		})
	}
}

// What a task's overrides are compared with is the default profile too.
func TestDefaultProfileBelowTask(t *testing.T) {
	setupOwn(t, map[string]string{"config.toml": mainDefault + "builder = { harness = 'fake', model = 'm' }"})
	l := mustLoad(t, "roles.explorer.harness=agy")
	if got := l.Override(overrides{"builder": {"model": "x"}, "reviewer": {"model": "r"}}, overrides{"builder": {"harness": "claude-code"}, "reviewer": {"harness": "agy"}}); !reflect.DeepEqual(got,
		overrides{"builder": {"harness": "claude-code"}, "reviewer": {"harness": "agy", "model": "r"}}) {
		t.Errorf("Override = %v", got)
	}
	if h, own, file := l.Harness("builder", nil), l.OwnHarness("explorer", nil), l.FileHarness("explorer", nil); h != "fake" || own != "agy" || file != "claude-code" {
		t.Errorf("harnesses %q, %q, %q", h, own, file)
	}
	if m := l.RunModeWith("builder", nil); m.As != config.RunProcess {
		t.Errorf("builder runs %v", m)
	}
	got := withTask(t, l, overrides{"builder": {"harness": ""}, "coordinator": {"effort": "high"}})
	if r := got.Config.Roles; r.Builder.Model != "" || r.Coordinator != (config.CoordinatorRole{Harness: "claude-code", Model: "sonnet", Effort: "high"}) {
		t.Errorf("roles = %+v", r)
	}
	checkSources(t, got, map[string]string{
		"roles.builder.harness": "task ABC-1-x", "roles.builder.model": "default for claude-code", "roles.coordinator.model": "profile main",
		"roles.coordinator.effort": "task ABC-1-x", "roles.explorer.harness": "--set",
	})
}

func TestWithDefaultProfile(t *testing.T) {
	const source = "task t, from profile old"
	copied := overrides{"coordinator": {"harness": "agy"}, "builder": {"model": "flash"}}
	for _, c := range []struct {
		name, config, profile string
	}{
		{"in place of the config's", mainDefault + "builder.effort = 'low'\n[roles.builder]\ntimeout = '3h'", "main"},
		{"without one in the config", standalone + "[roles.builder]\ntimeout = '3h'\neffort = 'low'\n[roles.coordinator]\nmodel = 'haiku'", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			setupOwn(t, map[string]string{"config.toml": c.config})
			l := loadWithout(t, "roles.explorer.effort=low")
			name, roles := l.DefaultProfile()
			if name != c.profile || (roles == nil) != (name == "") || name != "" && roles["coordinator"]["model"] != "sonnet" {
				t.Errorf("default profile %q, %v", name, roles)
			}
			before := l.Config.Roles

			base := l.WithDefaultProfile(source, copied)
			for _, got := range []*config.Loaded{base, withTask(t, base, nil)} {
				want := config.Roles{
					Profile:     c.profile,
					Coordinator: config.CoordinatorRole{Harness: "agy"},
					Builder:     config.Role{Model: "flash", Timeout: "3h"},
					Explorer:    config.Role{Effort: "low", Timeout: "30m"},
					Reviewer:    config.Role{Timeout: "30m"},
				}
				if got.Config.Roles != want {
					t.Errorf("roles = %+v\nwant    %+v", got.Config.Roles, want)
				}
				checkSources(t, got, map[string]string{
					"roles.coordinator.harness": source, "roles.coordinator.model": "default for agy", "roles.builder.model": source,
					"roles.builder.effort": "", "roles.explorer.model": "default for agy", "roles.explorer.effort": "--set",
				})
				if now, _ := got.DefaultProfile(); now != c.profile {
					t.Errorf("the config's default profile is %q now", now)
				}
			}
			if got := base.Override(overrides{"builder": {"model": "pro"}}, overrides{"coordinator": {"harness": "agy"}}); got["builder"]["model"] != "pro" {
				t.Errorf("Override = %v", got)
			}
			if l.Config.Roles != before {
				t.Errorf("WithDefaultProfile changed its receiver: %+v", l.Config.Roles)
			}
			if _, err := l.WithDefaultProfile(source, nil).WithTask(ctx, "t", nil); err == nil || !strings.Contains(err.Error(), "roles.coordinator.harness") {
				t.Errorf("no roles: error = %v", err)
			}
		})
	}
}

func TestSetDefaultProfile(t *testing.T) {
	for _, c := range []struct {
		name, config, value string
		want                string // the file, or an error if it's to stay as it was
		refused             bool
	}{
		{name: "without roles", config: strings.TrimPrefix(standalone, "\n"), value: "main",
			want: strings.TrimPrefix(standalone, "\n") + "\n[roles]\nprofile = \"main\"\n"},
		{name: "with a role's table", config: "[roles.builder]\ntimeout = \"1h\" # slow\n" + standalone, value: "main",
			want: "[roles.builder]\ntimeout = \"1h\" # slow\n" + standalone + "\n[roles]\nprofile = \"main\"\n"},
		{name: "in a table", config: "[roles]\nbuilder.timeout = \"1h\"\n" + standalone, value: "main",
			want: "[roles]\nbuilder.timeout = \"1h\"\nprofile = \"main\"\n" + standalone},
		{name: "changed", config: mainDefault + "[profiles.b.roles.coordinator]\nharness = \"agy\"\n", value: "b",
			want: strings.Replace(mainDefault, `"main"`, `"b"`, 1) + "[profiles.b.roles.coordinator]\nharness = \"agy\"\n"},
		{name: "unknown", config: standalone, value: "man", refused: true, want: `no profile named "man"; want one of main`},
		{name: "can't stand alone", config: "[profiles.b.roles.builder]\nmodel = \"opus\"\n", value: "b", refused: true,
			want: "profiles.b.roles.coordinator.harness"},
		{name: "a role's keys in the file", config: "[roles.builder]\nmodel = \"haiku\"\n" + standalone, value: "main", refused: true,
			want: "move it to profiles.main.roles.builder.model"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := setupOwn(t, map[string]string{"config.toml": c.config})
			_, err := config.Set(ctx, []string{"roles", "profile"}, c.value, "")
			want := c.want
			if c.refused {
				want = c.config
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Errorf("error = %v, want it to contain %q", err, c.want)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if b, err := os.ReadFile(e.ConfigFile); err != nil || string(b) != want {
				t.Errorf("%v:\n%s\nwant:\n%s", err, b, want)
			}
			if name, _ := loadWithout(t).DefaultProfile(); !c.refused && name != c.value {
				t.Errorf("default profile = %q", name)
			}
		})
	}

	setupOwn(t, map[string]string{"config.toml": mainDefault})
	if _, err := config.Set(ctx, []string{"roles", "builder", "model"}, "haiku", ""); err == nil || !strings.Contains(err.Error(), "move it to profiles.main.roles.builder.model") {
		t.Errorf("a role's key: error = %v", err)
	}
}

// The commands that repair a config without a default profile can change it, but
// not take the default profile away.
func TestAllowNoProfile(t *testing.T) {
	const quick = "[profiles.quick.roles]\nreviewer = { harness = \"agy\", permissions = \"auto\" }\n"
	isNone := func(err error) bool {
		ke, ok := errors.AsType[*config.KeyError](err)
		return ok && ke.NoProfile && ke.Role == ""
	}
	set := func(key, value string) error {
		path, err := config.SplitKey(key)
		if err != nil {
			t.Fatal(err)
		}
		_, err = config.Set(ctx, path, value, "")
		return err
	}
	edit := func(e config.ProfileEdit) error {
		_, err := config.EditProfile(ctx, e)
		return err
	}
	builder := func(key, value string) overrides { return overrides{"builder": {key: value}} }

	e := setupOwn(t, map[string]string{"config.toml": quick})
	if _, err := config.Load(ctx, config.Options{}); !isNone(err) {
		t.Errorf("Load: %v", err)
	}
	loadWithout(t)
	for name, err := range map[string]error{
		"config set":  set("branch.template", "{task}"),
		"profile new": edit(config.ProfileEdit{Name: "new", Create: true, Set: overrides{"coordinator": {"harness": "agy"}, "builder": {"model": "flash"}}}),
		"profile set": edit(config.ProfileEdit{Name: "quick", Set: builder("effort", "low")}),
		"profile rm":  edit(config.ProfileEdit{Name: "quick", Remove: true}),
	} {
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// What doesn't depend on the default profile is still checked.
	for want, err := range map[string]error{
		`profiles.new.roles.builder.run_as (from ` + e.ConfigFile + `): "x" must be`: edit(config.ProfileEdit{Name: "new", Set: builder("run_as", "x")}),
		`profiles.new: the builder can't be a subagent`:                              edit(config.ProfileEdit{Name: "new", Set: builder("model", "opus")}),
		`profiles.bad.roles.builder.harness (from ` + e.ConfigFile + `): no harness`: edit(config.ProfileEdit{Name: "bad", Create: true, Set: builder("harness", "nope")}),
	} {
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "mh init") {
			t.Errorf("error = %v, want %q", err, want)
		}
	}
	if err := set("roles.profile", "new"); err != nil {
		t.Fatal(err)
	}
	mustLoad(t)
	if err := set("roles.profile", ""); !isNone(err) {
		t.Errorf("unset: %v", err)
	}

	setupOwn(t, map[string]string{"config.toml": "[roles]\nprofile = \"gone\"\n" + quick})
	if _, err := config.Load(ctx, config.Options{AllowNoProfile: true}); err == nil || isNone(err) || !strings.Contains(err.Error(), `no profile named "gone"`) {
		t.Errorf("an unknown name: %v", err)
	}
}

// A config from before default profiles has keys in [roles.<role>], which no
// profile goes on top of. So none of them keeps the config from being changed.
func TestAllowNoProfileWithRoleKeys(t *testing.T) {
	const agy = "[profiles.agy.roles.coordinator]\nharness = \"agy\"\n"
	for _, c := range []struct{ name, config, more string }{
		{name: "a builder's model", config: "[roles.builder]\nmodel = \"opus\"\n"},
		{name: "a reviewer's harness and model", config: "[roles.reviewer]\nharness = \"agy\"\nmodel = \"gemini-4-neon-high\"\n"},
		{name: "a coordinator", config: "[roles.coordinator]\nharness = \"claude-code\"\nmodel = \"opus\"\n[roles.explorer]\nrun_as = \"subagent\"\nharness = \"claude-code\"\n"},
		{name: "keys that don't fit together", config: "[roles.builder]\nmodel = \"opus\"\n", more: "[roles.coordinator]\nharness = \"agy\"\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := setupOwn(t, map[string]string{"config.toml": c.config, "config.d/a.toml": c.more})
			steps := []struct {
				name string
				run  func() error
			}{
				{"profile new", func() error {
					_, err := config.EditProfile(ctx, config.ProfileEdit{Name: "agy", Create: true, Set: overrides{"coordinator": {"harness": "agy"}}})
					return err
				}},
				{"config set", func() error {
					_, err := config.Set(ctx, []string{"tracker", "kind"}, "linear", "")
					return err
				}},
				{"profile set", func() error {
					_, err := config.EditProfile(ctx, config.ProfileEdit{Name: "agy", Set: overrides{"builder": {"model": "flash"}}})
					return err
				}},
			}
			for _, step := range steps {
				if err := step.run(); err != nil {
					t.Errorf("%s: %v", step.name, err)
				}
			}
			none := []string{"roles.profile: the config has no default profile; run mh init to create one"}
			if got, _ := errorLines(t, filepath.Dir(e.ConfigFile)); !reflect.DeepEqual(got, none) {
				t.Errorf("errors %q", got)
			}
		})
	}

	// A copy of a profile for another harness doesn't depend on them either.
	setupOwn(t, map[string]string{"config.toml": "[roles.builder]\nharness = \"claude-code\"\n" + agy})
	l := loadWithout(t)
	if got := l.Override(overrides{"coordinator": {"harness": "claude-code"}, "builder": {"model": "haiku"}}, overrides{"coordinator": {"harness": "agy"}}); got["builder"] != nil {
		t.Errorf("Override kept %v", got["builder"])
	}
}

// Without a default profile, a profile that names the coordinator's harness shows
// what it would be as the default one.
func TestWithProfileWithoutDefault(t *testing.T) {
	setupOwn(t, map[string]string{"config.toml": standalone + "[profiles.quick.roles]\nreviewer = { harness = \"agy\" }\n"})
	for _, sets := range [][]string{nil, {"roles.profile=gone"}} {
		l, loadErr := config.Load(ctx, config.Options{Sets: sets})
		if p, err := l.WithProfile("main"); err != nil || p.Config.Roles.Coordinator.Model != "sonnet" {
			t.Errorf("%q: main: %v", sets, err)
		}
		if _, err := l.WithProfile("quick"); err == nil || err.Error() != loadErr.Error() {
			t.Errorf("%q: quick: %v, want %v", sets, err, loadErr)
		}
	}

	// The files' [roles.<role>] don't count, but MH_SET and --set do.
	setupOwn(t, map[string]string{"config.toml": "[roles.coordinator]\nharness = \"claude-code\"\n[roles.reviewer]\nharness = \"agy\"\n[roles.builder]\nmodel = \"opus\"\ntimeout = \"3h\"\n" +
		"[profiles.main.roles.coordinator]\nharness = \"claude-code\"\n[profiles.quick.roles.coordinator]\nmodel = \"haiku\"\n"})
	t.Setenv("MH_SET", "roles.explorer.model=sonnet")
	l, loadErr := config.Load(ctx, config.Options{Sets: []string{"roles.reviewer.effort=low"}})
	if _, err := l.WithProfile("quick"); err == nil || err.Error() != loadErr.Error() {
		t.Errorf("quick: %v, want %v", err, loadErr)
	}
	p, err := l.WithProfile("main")
	if err != nil {
		t.Fatal(err)
	}
	if r := p.Config.Roles; r.Reviewer != (config.Role{Effort: "low", Timeout: "30m"}) || r.Builder != (config.Role{Timeout: "3h"}) || r.Explorer.Model != "sonnet" {
		t.Errorf("main: %+v", r)
	}
	checkSources(t, p, map[string]string{"roles.reviewer.model": "default for claude-code", "roles.explorer.model": "MH_SET", "roles.reviewer.effort": "--set"})
	t.Setenv("MH_SET", "")
	l, _ = config.Load(ctx, config.Options{Sets: []string{"roles.coordinator.harness=agy"}})
	p, err = l.WithProfile("quick")
	if err != nil || p.Config.Roles.Coordinator.Harness != "agy" {
		t.Errorf("quick with a harness from --set: %v", err)
	}
	// No harness has reset a model, so none is named as the source.
	want := map[string]string{"roles.coordinator.harness": "--set", "roles.coordinator.model": "profile quick"}
	for _, role := range []string{"builder", "explorer", "reviewer"} {
		want["roles."+role+".model"] = ""
	}
	checkSources(t, p, want)
	l, _ = config.Load(ctx, config.Options{})
	p, _ = l.WithProfile("quick")
	want["roles.coordinator.harness"] = ""
	checkSources(t, p, want)
}

func TestWithProfile(t *testing.T) {
	e := setupOwn(t, map[string]string{
		"config.toml":        mainDefault + "[profiles.quick.roles]\ncoordinator = { model = \"haiku\" }\nreviewer = { harness = \"claude-code\" }\n",
		"config.d/10-a.toml": "[profiles.quick.roles.builder]\neffort = \"low\"\n[profiles.other]\n",
	})
	more := filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "10-a.toml")
	l := mustLoad(t, "roles.explorer.model=sonnet", "profiles.new.roles.builder.model=haiku")
	for name, want := range map[string][]string{"main": {e.ConfigFile}, "quick": {e.ConfigFile, more}, "other": {more}, "new": nil, "nope": nil} {
		if got := l.ProfileFiles(name); !reflect.DeepEqual(got, want) {
			t.Errorf("files of %s = %q, want %q", name, got, want)
		}
	}

	if p, err := l.WithProfile("main"); p != l || err != nil {
		t.Errorf("the default profile: %v, and not the config itself", err)
	}
	p, err := l.WithProfile("quick")
	if err != nil {
		t.Fatal(err)
	}
	checkSources(t, p, map[string]string{
		"roles.coordinator.harness": "profile main", "roles.coordinator.model": "profile quick", "roles.coordinator.effort": "profile main",
		"roles.builder.effort": "profile quick", "roles.explorer.model": "--set",
		"roles.reviewer.harness": "profile quick", "roles.reviewer.model": "default for claude-code", "roles.reviewer.effort": "profile main",
	})
	if p, err := l.WithProfile("nope"); p != nil || err == nil || err.Error() != `no profile named "nope"; want one of main, new, other, quick` {
		t.Errorf("an unknown profile: %v", err)
	}

	// An invalid one still has what can be read.
	setupOwn(t, map[string]string{"config.toml": mainDefault + "[profiles.bad.roles]\nbuilder = { effort = \"low\", timeout = \"1h\" }\n"})
	l, _ = config.Load(ctx, config.Options{})
	p, err = l.WithProfile("bad")
	if err == nil || !strings.Contains(err.Error(), "profiles.bad.roles.builder.timeout") || p.Config.Roles.Builder.Effort != "low" || p.Config.Roles.Builder.Timeout != "2h" {
		t.Errorf("an invalid profile: %v", err)
	}
}

// The errors name the key that the value is from.
func TestWithProfileErrors(t *testing.T) {
	const quick = "[profiles.quick.roles]\ncoordinator = { model = \"haiku\" }\nreviewer = { harness = \"claude-code\" }\n"
	e := setupOwn(t, nil)
	missing := "profiles.main.roles.coordinator.harness (from " + e.ConfigFile + "): must be set, since main is the default profile (roles.profile)"
	for _, c := range []struct {
		name, config, env string
		sets              []string
		main, quick       string // their errors, or empty
	}{
		{name: "none", config: mainDefault + quick},
		{name: "no harness from --set", config: mainDefault + quick, sets: []string{"roles.coordinator.harness="},
			main:  `roles.coordinator.harness (from --set): "" can't run the coordinator`,
			quick: `roles.coordinator.harness (from --set): "" can't run the coordinator`},
		{name: "a harness from MH_SET", config: mainDefault + quick, env: "roles.reviewer.harness=gone",
			main: `roles.reviewer.harness (from MH_SET): no harness named "gone"`, quick: `roles.reviewer.harness (from MH_SET): no harness named "gone"`},
		{name: "the profile's own value", config: mainDefault + strings.Replace(quick, `harness = "claude-code"`, `harness = "gone"`, 1),
			quick: "profiles.quick.roles.reviewer.harness (from " + e.ConfigFile + `): no harness named "gone"`},
		{name: "the default profile's value", config: mainDefault + "explorer = { run_as = \"x\" }\n" + quick,
			main:  "profiles.main.roles.explorer.run_as (from " + e.ConfigFile + `): "x" must be one of`,
			quick: "profiles.main.roles.explorer.run_as (from " + e.ConfigFile + `): "x" must be one of`},
		{name: "a default profile without a harness", config: strings.Replace(mainDefault, `harness = "claude-code", `, "", 1) + quick, main: missing, quick: missing},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("MH_SET", c.env)
			if err := os.WriteFile(e.ConfigFile, []byte(c.config), 0o644); err != nil {
				t.Fatal(err)
			}
			l, _ := config.Load(ctx, config.Options{Sets: c.sets})
			for name, want := range map[string]string{"main": c.main, "quick": c.quick} {
				got := ""
				if _, err := l.WithProfile(name); err != nil {
					got = err.Error()
				}
				if !strings.HasPrefix(got, want) || (want == "") != (got == "") || strings.Contains(got, "\n") {
					t.Errorf("%s: got  %s\nwant %s", name, got, want)
				}
			}
		})
	}
}

func TestDefaultProfileFromSetWithoutHarness(t *testing.T) {
	e := setupOwn(t, map[string]string{"config.toml": "[profiles.main.roles]\nreviewer = { harness = \"agy\" }\n"})
	want := []string{"profiles.main.roles.coordinator.harness (from $CONFIG/config.toml): must be set, since main is the default profile (roles.profile)"}
	if got, _ := errorLines(t, filepath.Dir(e.ConfigFile), "roles.profile=main"); !reflect.DeepEqual(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}
