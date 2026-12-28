package task

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const defaultProfiles = `
[models]
smart = "sonnet"

[profiles.main.roles]
coordinator = { harness = "claude-code", model = "smart", effort = "low" }
reviewer    = { harness = "agy", effort = "medium" }

[profiles.next.roles]
coordinator = { harness = "other", model = "big" }
builder     = { model = "small" }

[profiles.quick.roles]
coordinator = { model = "haiku" }
`

// copied are the roles of the profile main above.
func copied() config.RoleOverrides {
	return config.RoleOverrides{
		"coordinator": {"harness": "claude-code", "model": "smart", "effort": "low"},
		"reviewer":    {"harness": "agy", "effort": "medium"},
	}
}

func mainCopy() *DefaultProfile { return &DefaultProfile{Name: "main", Roles: copied()} }

func nextCopy() *DefaultProfile {
	return &DefaultProfile{Name: "next", Roles: config.RoleOverrides{"coordinator": {"harness": "other", "model": "big"}, "builder": {"model": "small"}}}
}

// defaultFixture has the profiles above, with main as the default, and a second
// interactive harness.
func defaultFixture(t *testing.T) *fixture {
	t.Helper()
	t.Cleanup(config.RegisterInteractive("other", config.InteractiveHarness{
		Rule:      func(m string) (string, error) { return m, nil },
		Subagents: true,
	}))
	f := newFixture(t, defaultProfiles)
	f.override("roles.profile = 'main'")
	return f
}

// override replaces the config file that goes on top of config.toml.
func (f *fixture) override(content string) {
	f.t.Helper()
	writeFile(f.t, filepath.Join(filepath.Dir(f.env.ConfigFile), "config.d", "z.toml"), content)
	f.reload()
}

// taskWithDefault is taskWithRoles for a task with a copy of a default profile.
func (f *fixture) taskWithDefault(name, profile string, d *DefaultProfile, roles config.RoleOverrides) (dir string) {
	f.t.Helper()
	dir = f.taskWithRoles(name, profile, roles)
	if err := Update(dir, func(tf *File) error { tf.DefaultProfile = d; return nil }); err != nil {
		f.t.Fatal(err)
	}
	return dir
}

// config returns what the task's roles run on.
func (f *fixture) config(name string) *config.Loaded {
	f.t.Helper()
	e := f.entry(name)
	l, err := Config(context.Background(), f.l, e.Dir, e.File)
	if err != nil {
		f.t.Fatal(err)
	}
	return l
}

func TestNewCopiesDefaultProfile(t *testing.T) {
	f := defaultFixture(t)
	dir := f.new(NewOptions{Name: "t1"}).Dir
	b, err := os.ReadFile(FilePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"schema = 3\nprofile = \"\"\n", "[default_profile]\nname = \"main\"\n",
		"[default_profile.roles.coordinator]\neffort = \"low\"\nharness = \"claude-code\"\nmodel = \"smart\"\n",
		"[roles.coordinator]\nharness = \"claude-code\"\n"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("no %q in\n%s", want, b)
		}
	}

	for _, tc := range []struct{ name, config, coordinator, effort string }{
		{"no change", "roles.profile = 'main'", "sonnet", ""},
		{"another default", "roles.profile = 'next'", "sonnet", ""},
		{"no default", "roles.profile = ''\nroles.builder.effort = 'high'", "sonnet", ""},
		{"an edited default", "roles.profile = 'main'\nprofiles.main.roles.coordinator.model = 'haiku'\nprofiles.main.roles.builder.effort = 'high'", "sonnet", ""},
		{"a removed profile", "roles.profile = 'only'\nprofiles.only.roles.coordinator.harness = 'agy'", "sonnet", ""},
		{"an edited alias", "roles.profile = 'main'\nmodels.smart = 'opus'", "opus", ""},
	} {
		f.override(tc.config)
		l := f.config("t1")
		r := l.Config.Roles
		if got := l.Config.ResolveModel(r.Coordinator.Model); r.Coordinator.Harness != "claude-code" || got != tc.coordinator || r.Coordinator.Effort != "low" ||
			r.Builder.Model != "opus" || r.Builder.Effort != tc.effort || r.Reviewer.Harness != "agy" || r.Reviewer.Effort != "medium" {
			t.Errorf("%s: roles %+v", tc.name, r)
		}
		for key, want := range map[string]string{
			"coordinator.harness": "task t1", "coordinator.model": "task t1, from profile main",
			"reviewer.harness": "task t1, from profile main", "builder.model": "default for claude-code",
		} {
			if got := l.Sources["roles."+key]; got != want {
				t.Errorf("%s: %s from %q, want %q", tc.name, key, got, want)
			}
		}
	}

	f.override("roles.profile = 'next'")
	f.new(NewOptions{Name: "t2"})
	if r := f.config("t2").Config.Roles; r.Coordinator.Harness != "other" || r.Coordinator.Model != "big" || r.Builder.Model != "small" || r.Reviewer.Harness != "" {
		t.Errorf("created after the change: %+v", r)
	}
}

func TestNewWithDefaultProfile(t *testing.T) {
	f := defaultFixture(t)
	type roles = config.RoleOverrides
	const main, none = "roles.profile = 'main'", "roles.profile = ''"
	for _, tc := range []struct {
		name, config, set, profile string
		given                      roles
		wantProfile                string
		wantDefault                *DefaultProfile
		want                       roles
	}{
		{name: "plain", config: main, wantDefault: mainCopy(), want: claudeOnly()},
		{name: "by-name", config: main, profile: "main", wantDefault: mainCopy(), want: claudeOnly()},
		{name: "by-name-role", config: main, profile: "main", given: roles{"reviewer": {"model": "m1"}}, wantDefault: mainCopy(),
			want: roles{"coordinator": {"harness": "claude-code"}, "reviewer": {"harness": "agy", "model": "m1"}}},
		{name: "profile", config: main, profile: "quick", wantProfile: "quick", wantDefault: mainCopy(),
			want: roles{"coordinator": {"harness": "claude-code", "model": "haiku"}}},
		{name: "set", config: main, set: "roles.profile=next", wantDefault: nextCopy(), want: roles{"coordinator": {"harness": "other"}}},
		{name: "set-harness", config: main, set: "roles.coordinator.harness=other", wantDefault: mainCopy(), want: roles{"coordinator": {"harness": "other"}}},
		{name: "no-default", config: none, want: claudeOnly()},
		{name: "no-default-profile", config: none, profile: "main", wantProfile: "main", want: copied()},
	} {
		t.Setenv("MH_SET", tc.set)
		f.override(tc.config)
		o := NewOptions{Name: tc.name, Profile: tc.profile, Roles: tc.given}
		tf, err := Load(f.new(o).Dir)
		if err != nil {
			t.Fatal(err)
		}
		if tf.Profile != tc.wantProfile || !reflect.DeepEqual(tf.DefaultProfile, tc.wantDefault) || !reflect.DeepEqual(tf.Roles, tc.want) {
			t.Errorf("%s: recorded %q, %+v, %v", tc.name, tf.Profile, tf.DefaultProfile, tf.Roles)
		}
		if res := f.new(o); res.Created {
			t.Errorf("%s: the re-run created the task", tc.name)
		}
	}
}

func TestNewRerunDefaultProfile(t *testing.T) {
	f := defaultFixture(t)
	f.new(NewOptions{Name: "plain"})
	f.new(NewOptions{Name: "quick", Profile: "quick"})
	f.override("roles.profile = 'next'")
	for _, tc := range []struct{ task, profile, want string }{
		{"plain", "", ""},
		{"plain", "main", ""},
		{"plain", "next", `--profile next: only the default profile, "main", is recorded`},
		{"plain", "quick", `--profile quick: only the default profile, "main", is recorded`},
		{"quick", "quick", ""},
		{"quick", "main", `--profile main: the recorded profile is "quick"`},
	} {
		_, err := New(context.Background(), f.l, NewOptions{Name: tc.task, Profile: tc.profile})
		if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s with --profile %q: %v, want %q", tc.task, tc.profile, err, tc.want)
		}
	}
}

// Tasks from an older mh have no copy, so they follow the config.
func TestTaskWithoutDefaultProfile(t *testing.T) {
	f := defaultFixture(t)
	dir := filepath.Join(f.tasks, "t1")
	const content = "schema = 2\nname = \"t1\"\n[roles.coordinator]\nharness = \"claude-code\"\n[roles.reviewer]\neffort = \"high\"\n"
	writeTaskFile(t, dir, content)
	for _, upgraded := range []bool{false, true} {
		for _, tc := range []struct{ config, model, source, reviewer string }{
			{"roles.profile = 'main'", "smart", "profile main", "agy"},
			{"roles.profile = 'next'", "opus", "default for claude-code", ""},
			{"roles.profile = ''", "strongest", "default", "agy"},
		} {
			f.override(tc.config)
			l := f.config("t1")
			if r := l.Config.Roles; r.Coordinator.Harness != "claude-code" || r.Coordinator.Model != tc.model || l.Sources["roles.coordinator.model"] != tc.source ||
				r.Reviewer.Harness != tc.reviewer || r.Reviewer.Effort != "high" {
				t.Errorf("upgraded %v, %s: %+v, model from %s", upgraded, tc.config, r, l.Sources["roles.coordinator.model"])
			}
		}
		f.override("roles.profile = 'main'")
		if _, _, err := AddIssues(f.entry("t1"), []string{"ABC-1"}); err != nil {
			t.Fatal(err)
		}
		if tf := f.entry("t1").File; tf.Schema != 3 || tf.DefaultProfile != nil {
			t.Errorf("written as %+v", tf)
		}
	}

	writeTaskFile(t, dir, content+"[default_profile]\nname = \"next\"\n")
	if tf := f.entry("t1").File; tf.DefaultProfile != nil {
		t.Errorf("schema 2 has a default profile: %+v", tf.DefaultProfile)
	}
}

func TestWritersKeepDefaultProfile(t *testing.T) {
	for _, w := range writers {
		t.Run(w.name, func(t *testing.T) {
			f := defaultFixture(t)
			dir := f.taskWithDefault("t1", "quick", mainCopy(), claudeOnly())
			f.override("roles.profile = 'next'")
			if err := w.write(f); err != nil {
				t.Fatal(err)
			}
			tf, err := Load(dir)
			if err != nil || !reflect.DeepEqual(tf.DefaultProfile, mainCopy()) || tf.Profile != "quick" || !reflect.DeepEqual(tf.Roles, claudeOnly()) {
				t.Errorf("written as %+v, %v", tf, err)
			}
		})
	}
}

func TestLoadBadDefaultProfile(t *testing.T) {
	dir := t.TempDir()
	const coordinator = "[default_profile.roles.coordinator]\nharness = \"agy\"\n"
	for _, tc := range []struct{ name, content, want string }{
		{"key", coordinator + "[default_profile.roles.builder]\ntimeout = \"1h\"\n", "default_profile.roles.builder.timeout: can't be overridden"},
		{"role", coordinator + "[default_profile.roles.boss]\nmodel = \"x\"\n", "default_profile.roles.boss: unknown role"},
		{"no roles", "", "default_profile.roles.coordinator.harness must be set"},
		{"no harness", "[default_profile.roles.coordinator]\nmodel = \"x\"\n", "default_profile.roles.coordinator.harness must be set"},
	} {
		writeTaskFile(t, dir, "schema = 3\nname = \"x\"\n[roles.coordinator]\nharness = \"agy\"\n[default_profile]\nname = \"main\"\n"+tc.content)
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), FilePath(dir)+": "+tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestChangeRolesDefaultProfile(t *testing.T) {
	f := defaultFixture(t)
	type roles = config.RoleOverrides
	otherOnly := roles{"coordinator": {"harness": "other"}}
	const next, none = "roles.profile = 'next'", "roles.profile = ''"
	for _, tc := range []struct {
		name, config string
		set          string // MH_SET
		profile      string
		old          *DefaultProfile
		roles        roles
		o            ChangeOptions
		wantProfile  string
		wantDefault  *DefaultProfile
		want         roles
		unchanged    bool
	}{
		// The config's default is another one than the task's copy.
		{name: "a role keeps the copy", config: next, profile: "quick", old: mainCopy(), roles: roles{"coordinator": {"harness": "claude-code", "model": "haiku"}},
			o: ChangeOptions{Roles: roles{"reviewer": {"model": "m1"}}}, wantProfile: "quick", wantDefault: mainCopy(),
			want: roles{"coordinator": {"harness": "claude-code", "model": "haiku"}, "reviewer": {"harness": "agy", "model": "m1"}}},
		{name: "reset", config: next, old: mainCopy(), roles: roles{"coordinator": {"harness": "claude-code"}, "reviewer": {"harness": "claude-code"}},
			o: ChangeOptions{Reset: []string{"reviewer"}}, wantDefault: mainCopy(), want: claudeOnly()},
		{name: "reset the coordinator", config: next, profile: "quick", old: mainCopy(), roles: roles{"coordinator": {"harness": "agy", "model": "m"}},
			o: ChangeOptions{Reset: []string{"coordinator"}}, wantDefault: mainCopy(), want: claudeOnly()},
		{name: "reset without a default in the config", config: none, old: nextCopy(), roles: claudeOnly(),
			o: ChangeOptions{Reset: []string{"coordinator"}}, wantDefault: nextCopy(), want: otherOnly},
		{name: "reset without a copy", config: next, roles: claudeOnly(), o: ChangeOptions{Reset: []string{"coordinator"}}, want: otherOnly},
		{name: "a role without a copy", config: next, roles: otherOnly, o: ChangeOptions{Roles: roles{"explorer": {"effort": "low"}}},
			want: roles{"coordinator": {"harness": "other"}, "explorer": {"effort": "low"}}},

		{name: "profile", config: next, old: mainCopy(), roles: roles{"coordinator": {"harness": "claude-code"}, "reviewer": {"effort": "high"}},
			o: ChangeOptions{Profile: "quick"}, wantProfile: "quick", wantDefault: nextCopy(), want: roles{"coordinator": {"harness": "other", "model": "haiku"}}},
		{name: "the default profile", config: next, profile: "quick", old: mainCopy(), roles: roles{"coordinator": {"harness": "claude-code", "model": "haiku"}},
			o: ChangeOptions{Profile: "next"}, wantDefault: nextCopy(), want: otherOnly},
		{name: "the default profile and a role", config: next, old: mainCopy(), roles: claudeOnly(),
			o: ChangeOptions{Profile: "next", Roles: roles{"builder": {"effort": "low"}}}, wantDefault: nextCopy(),
			want: roles{"coordinator": {"harness": "other"}, "builder": {"effort": "low"}}},
		{name: "the default profile, for a task without a copy", config: next, roles: otherOnly, o: ChangeOptions{Profile: "next"}, wantDefault: nextCopy(), want: otherOnly},
		{name: "only the default's values differ", config: "roles.profile = 'main'", old: &DefaultProfile{Name: "main", Roles: claudeOnly()}, roles: claudeOnly(),
			o: ChangeOptions{Profile: "main"}, wantDefault: mainCopy(), want: claudeOnly()},
		{name: "only the default's name differs", config: "roles.profile = 'main'", old: &DefaultProfile{Name: "old", Roles: copied()}, roles: claudeOnly(),
			o: ChangeOptions{Profile: "main"}, wantDefault: mainCopy(), want: claudeOnly()},
		{name: "profile without a default in the config", config: none, old: nextCopy(), roles: otherOnly, o: ChangeOptions{Profile: "main"}, wantProfile: "main", want: copied()},

		{name: "the default profile's harness beats MH_SET", config: "roles.profile = 'main'", set: "roles.coordinator.harness=other", old: nextCopy(), roles: otherOnly,
			o: ChangeOptions{Profile: "main"}, wantDefault: mainCopy(), want: claudeOnly()},
		{name: "--role beats both", config: "roles.profile = 'main'", set: "roles.coordinator.harness=other", old: nextCopy(), roles: otherOnly,
			o: ChangeOptions{Profile: "main", Roles: roles{"coordinator": {"harness": "agy"}}}, wantDefault: mainCopy(), want: roles{"coordinator": {"harness": "agy"}}},
		{name: "a reset takes the harness from MH_SET", config: "roles.profile = 'main'", set: "roles.coordinator.harness=other", old: mainCopy(), roles: claudeOnly(),
			o: ChangeOptions{Profile: "main", Reset: []string{"coordinator"}}, wantDefault: mainCopy(), want: otherOnly},

		{name: "the same default", config: "roles.profile = 'main'", old: mainCopy(), roles: claudeOnly(), o: ChangeOptions{Profile: "main"},
			wantDefault: mainCopy(), want: claudeOnly(), unchanged: true},
		{name: "nothing to reset", config: next, old: mainCopy(), roles: claudeOnly(), o: ChangeOptions{Reset: []string{"reviewer"}},
			wantDefault: mainCopy(), want: claudeOnly(), unchanged: true},
	} {
		t.Setenv("MH_SET", tc.set)
		f.override(tc.config)
		name := strings.NewReplacer(" ", "-", ",", "", "'", "").Replace(tc.name)
		dir := f.taskWithDefault(name, tc.profile, tc.old, tc.roles)
		tc.o.CheckHarness = noCoordinator
		res, err := ChangeRoles(context.Background(), f.l, dir, tc.o)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		tf, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		if res.Changed == tc.unchanged || tf.Profile != tc.wantProfile || !reflect.DeepEqual(tf.DefaultProfile, tc.wantDefault) || !reflect.DeepEqual(tf.Roles, tc.want) {
			t.Errorf("%s: changed %v, recorded %q, %+v, %v", tc.name, res.Changed, tf.Profile, tf.DefaultProfile, tf.Roles)
		}
		if res.Changed {
			if now := f.config(name); !reflect.DeepEqual(res.New.Config.Roles, now.Config.Roles) || !reflect.DeepEqual(res.New.Sources, now.Sources) {
				t.Errorf("%s: New has %+v from %v\nthe task runs on %+v from %v", tc.name, res.New.Config.Roles, res.New.Sources, now.Config.Roles, now.Sources)
			}
		}
		if res, err := ChangeRoles(context.Background(), f.l, dir, tc.o); err != nil || res.Changed {
			t.Errorf("%s, again: %+v, %v", tc.name, res, err)
		}
	}
}

func TestChangeRolesDefaultProfileEvent(t *testing.T) {
	f := defaultFixture(t)
	dir := f.taskWithDefault("t1", "", &DefaultProfile{Name: "old", Roles: claudeOnly()}, claudeOnly())
	change := func(config, want string) {
		t.Helper()
		f.override(config)
		if _, err := ChangeRoles(context.Background(), f.l, dir, ChangeOptions{Profile: "quick", CheckHarness: noCoordinator}); err != nil {
			t.Fatal(err)
		}
		read, err := events.Read(dir, 0)
		if err != nil || len(read.Events) == 0 {
			t.Fatalf("events: %+v, %v", read, err)
		}
		if got := string(read.Events[len(read.Events)-1].Data); got != want {
			t.Errorf("event %s\nwant  %s", got, want)
		}
	}
	const (
		quick = `"profile":"quick","roles":{"coordinator":{"harness":"claude-code","model":"haiku"}}`
		main  = `{` + quick + `,"default_profile":{"name":"main","roles":{"coordinator":{"effort":"low","harness":"claude-code","model":"smart"},"reviewer":{"effort":"medium","harness":"agy"}}}}`
	)
	change("roles.profile = 'main'", `{"from":{"profile":"","roles":{"coordinator":{"harness":"claude-code"}},"default_profile":{"name":"old","roles":{"coordinator":{"harness":"claude-code"}}}},"to":`+main+`}`)
	change("roles.profile = ''", `{"from":`+main+`,"to":{`+quick+`}}`)
}

func TestChangeRolesDefaultProfileRefused(t *testing.T) {
	f := defaultFixture(t)
	dir := f.taskWithDefault("t1", "", mainCopy(), claudeOnly())
	before := testutil.Tree(t, dir)
	f.override("roles.profile = 'next'")
	_, err := ChangeRoles(context.Background(), f.l, dir, ChangeOptions{Profile: "quick", Roles: config.RoleOverrides{"reviewer": {"harness": "gone"}}, CheckHarness: noCoordinator})
	if err == nil || !strings.Contains(err.Error(), `no harness named "gone"`) {
		t.Errorf("error = %v", err)
	}
	if after := testutil.Tree(t, dir); !reflect.DeepEqual(before, after) {
		t.Errorf("the task folder changed: %v", after)
	}
}
