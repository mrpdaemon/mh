package task

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const schema2 = `schema = 2
name = "t1"
full_name = "t1"
profile = "quick"

[roles.coordinator]
harness = "claude-code"
effort = ""

[roles.builder]
model = "strongest"

[roles.reviewer]
harness = "fake"
model = "m1"
`

func claudeOnly() config.RoleOverrides {
	return config.RoleOverrides{"coordinator": {"harness": "claude-code"}}
}

// writers are the commands that rewrite an existing task.toml.
var writers = []struct {
	name  string
	write func(f *fixture) error
}{
	{"task new", func(f *fixture) error {
		f.new(NewOptions{Name: "t1", Repos: []string{"app"}, From: "again"})
		return nil
	}},
	{"add-repo", func(f *fixture) error {
		_, err := AddRepo(context.Background(), f.c, f.entry("t1"), "app", Stdio{Out: &bytes.Buffer{}})
		return err
	}},
	{"add-worktree", func(f *fixture) error {
		_, err := AddWorktree(context.Background(), f.c, f.entry("t1"), WorktreeOptions{Repo: "app", Name: "x"}, Stdio{Out: &bytes.Buffer{}})
		return err
	}},
	{"add-issue", func(f *fixture) error {
		_, _, err := AddIssues(f.entry("t1"), []string{"ABC-1"})
		return err
	}},
}

func TestWritersKeepRoles(t *testing.T) {
	t.Cleanup(config.RegisterInteractive("other", config.InteractiveHarness{
		Rule:      func(m string) (string, error) { return m, nil },
		Subagents: true,
	}))
	want := config.RoleOverrides{
		"coordinator": {"harness": "claude-code", "effort": ""},
		"builder":     {"model": "strongest"},
		"reviewer":    {"harness": "fake", "model": "m1"},
	}
	for _, w := range writers {
		t.Run(w.name, func(t *testing.T) {
			// The config's coordinator harness never replaces the recorded one.
			f := newFixture(t, "", "coordinator.harness=other")
			dir := filepath.Join(f.tasks, "t1")
			for _, tc := range []struct {
				name, content, profile string
				roles                  config.RoleOverrides
			}{
				{"schema 2", schema2, "quick", want},
				{"schema 1", "schema = 1\nname = \"t1\"\n", "", claudeOnly()},
			} {
				writeTaskFile(t, dir, tc.content)
				before, err := Load(dir)
				if err != nil {
					t.Fatal(err)
				}
				if before.Profile != tc.profile || !reflect.DeepEqual(before.Roles, tc.roles) {
					t.Errorf("%s: read as %q, %v", tc.name, before.Profile, before.Roles)
				}
				if err := w.write(f); err != nil {
					t.Fatal(err)
				}
				after, err := Load(dir)
				if err != nil {
					t.Fatal(err)
				}
				if after.Schema != 5 || after.Profile != tc.profile || !reflect.DeepEqual(after.Roles, tc.roles) {
					t.Errorf("%s: written as schema %d, %q, %v", tc.name, after.Schema, after.Profile, after.Roles)
				}
				if len(after.Issues)+len(after.Worktrees) == 0 {
					t.Errorf("%s: nothing was written", tc.name)
				}
				testutil.Git(t, f.app, "worktree", "prune")
				for _, wt := range after.Worktrees {
					testutil.Git(t, f.app, "worktree", "remove", "--force", filepath.Join(dir, wt.Dir))
				}
			}
		})
	}
}

func TestNewRecordsCoordinatorHarness(t *testing.T) {
	t.Cleanup(config.RegisterInteractive("other", config.InteractiveHarness{
		Rule:      func(m string) (string, error) { return m, nil },
		Subagents: true,
	}))
	f := newFixture(t, "")
	roles := func(dir string) config.RoleOverrides {
		t.Helper()
		tf, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		return tf.Roles
	}
	t1 := f.new(NewOptions{Name: "t1"}).Dir
	if got := roles(t1); !reflect.DeepEqual(got, claudeOnly()) {
		t.Errorf("roles %v", got)
	}

	t.Setenv("MH_SET", "roles.coordinator.harness=other;roles.coordinator.model=m;roles.reviewer.harness=fake")
	f.reload()
	other := config.RoleOverrides{"coordinator": {"harness": "other"}}
	if got := roles(f.new(NewOptions{Name: "t2"}).Dir); !reflect.DeepEqual(got, other) {
		t.Errorf("with MH_SET: roles %v", got)
	}
	f.new(NewOptions{Name: "t1", Issues: []string{"ABC-1"}})
	if got := roles(t1); !reflect.DeepEqual(got, claudeOnly()) {
		t.Errorf("re-run: roles %v", got)
	}

	// Adopting a folder without .mh/ creates the task.
	adopted := filepath.Join(f.tasks, "t3")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "t3", filepath.Join(adopted, "app"))
	f.new(NewOptions{Name: "t3", Repos: []string{"app"}})
	if got := roles(adopted); !reflect.DeepEqual(got, other) {
		t.Errorf("adopted: roles %v", got)
	}
}

func TestLoadBadRoles(t *testing.T) {
	dir := t.TempDir()
	const coordinator = "[roles.coordinator]\nharness = \"claude-code\"\n"
	for _, tc := range []struct{ name, roles, want string }{
		{"key", coordinator + "[roles.builder]\ntimeout = \"1h\"\n", "roles.builder.timeout: can't be overridden"},
		{"role", coordinator + "[roles.boss]\nmodel = \"x\"\n", "roles.boss: unknown role"},
		{"type", coordinator + "effort = 3\n", "effort"},
		{"a newer mh's key", coordinator + "[roles.reviewer]\nservices = \"x\"\n", "roles.reviewer.services: can't be overridden"},
		{"no roles", "", "roles.coordinator.harness must be set"},
		{"empty harness", "[roles.coordinator]\nharness = \"\"\n", "roles.coordinator.harness must be set"},
	} {
		writeTaskFile(t, dir, "schema = 2\nname = \"x\"\n"+tc.roles)
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), FilePath(dir)) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestConfig(t *testing.T) {
	f := newFixture(t, "")
	dir := filepath.Join(f.tasks, "t1")
	writeTaskFile(t, dir, schema2)
	tf := f.entry("t1").File
	l, err := Config(context.Background(), f.l, dir, tf)
	if err != nil {
		t.Fatal(err)
	}
	if r := l.Config.Roles.Reviewer; r.Harness != "fake" || r.Model != "m1" || l.Sources["roles.reviewer.model"] != "task t1" {
		t.Errorf("reviewer %+v from %q", r, l.Sources["roles.reviewer.model"])
	}

	// A task.toml without a name goes by its folder.
	tf.Name, tf.FullName = "", ""
	tf.Roles.Set("reviewer", "harness", "gone")
	l, err = Config(context.Background(), f.l, dir, tf)
	if l == nil || err == nil || !strings.Contains(err.Error(), FilePath(dir)) ||
		!strings.Contains(err.Error(), `roles.reviewer.harness (from task t1): no harness named "gone"`) {
		t.Errorf("invalid: %v", err)
	}
}

// Tearing down must work even when the config no longer fits the task's roles.
func TestTeardownRolesDontFit(t *testing.T) {
	f := newFixture(t, "")
	for _, archive := range []bool{true, false} {
		dir := f.new(NewOptions{Name: "t1", Repos: []string{"app"}}).Dir
		if err := Update(dir, func(tf *File) error {
			tf.Roles.Set("coordinator", "harness", "gone")
			tf.Roles.Set("reviewer", "harness", "gone")
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := Config(context.Background(), f.l, dir, f.entry("t1").File); err == nil {
			t.Fatal("the roles fit the config")
		}
		res := f.teardown("t1", false, archive)
		if res.Refused || len(res.Errors) > 0 || f.branchExists(f.app, "t1") {
			t.Errorf("archive %v: problems %q, errors %q", archive, res.Problems, res.Errors)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("archive %v kept the folder", archive)
		}
	}
}

const profiles = `
[profiles.quick.roles.coordinator]
model = "sonnet"
[profiles.quick.roles.reviewer]
model = "reviewer"
effort = "low"

[profiles.other.roles.coordinator]
harness = "other"
model = "big"
effort = "max"
[profiles.other.roles.builder]
model = "small"
[profiles.other.roles.reviewer]
harness = "fake"

[profiles.empty]
`

// rolesFixture has the profiles above, and a second interactive harness.
func rolesFixture(t *testing.T) *fixture {
	t.Helper()
	t.Cleanup(config.RegisterInteractive("other", config.InteractiveHarness{
		Rule:      func(m string) (string, error) { return m, nil },
		Subagents: true,
	}))
	return newFixture(t, profiles)
}

func TestNewRecordsOverrides(t *testing.T) {
	f := rolesFixture(t)
	type roles = config.RoleOverrides
	for i, tc := range []struct {
		name, set, profile string
		given, want        roles
	}{
		{name: "nothing", want: claudeOnly()},
		{name: "empty profile", profile: "empty", want: claudeOnly()},
		// Aliases stay aliases, and a reviewer model brings its harness.
		{name: "profile", profile: "quick", want: roles{
			"coordinator": {"harness": "claude-code", "model": "sonnet"},
			"reviewer":    {"harness": "agy", "model": "reviewer", "effort": "low"},
		}},
		{name: "role on a profile", profile: "other", given: roles{"builder": {"model": "tiny"}, "reviewer": {"model": "m1"}}, want: roles{
			"coordinator": {"harness": "other", "model": "big", "effort": "max"},
			"builder":     {"harness": "", "model": "tiny"},
			"reviewer":    {"harness": "fake", "model": "m1"},
		}},
		{name: "role changes the profile's harness", profile: "other", given: roles{"coordinator": {"harness": "claude-code"}}, want: roles{
			"coordinator": {"harness": "claude-code", "effort": "max"},
			"reviewer":    {"harness": "fake"},
		}},
		{name: "--set changes the profile's harness", set: "roles.coordinator.harness=claude-code", profile: "other", want: roles{
			"coordinator": {"harness": "claude-code", "effort": "max"},
			"reviewer":    {"harness": "fake"},
		}},
		{name: "empty values", given: roles{"coordinator": {"model": ""}, "reviewer": {"effort": ""}}, want: roles{
			"coordinator": {"harness": "claude-code", "model": ""},
			"reviewer":    {"effort": ""},
		}},
		{name: "reviewer model with --set harness", set: "roles.reviewer.harness=fake", given: roles{"reviewer": {"model": "m1"}}, want: roles{
			"coordinator": {"harness": "claude-code"},
			"reviewer":    {"harness": "fake", "model": "m1"},
		}},
		{name: "--set changes the harness of a profile's reviewer model", set: "roles.reviewer.harness=fake", profile: "quick", want: roles{
			"coordinator": {"harness": "claude-code", "model": "sonnet"},
			"reviewer":    {"effort": "low"},
		}},
		{name: "the same, with nothing else for the reviewer", set: "roles.reviewer.harness=fake;profiles.empty.roles.reviewer.model=m1", profile: "empty", want: claudeOnly()},
		{name: "the same, with --role reviewer.model", set: "roles.reviewer.harness=fake", profile: "quick", given: roles{"reviewer": {"model": "m1"}}, want: roles{
			"coordinator": {"harness": "claude-code", "model": "sonnet"},
			"reviewer":    {"harness": "fake", "model": "m1", "effort": "low"},
		}},
		{name: "--set gives the config files' reviewer harness", set: "roles.reviewer.harness=agy", profile: "quick", want: roles{
			"coordinator": {"harness": "claude-code", "model": "sonnet"},
			"reviewer":    {"harness": "agy", "model": "reviewer", "effort": "low"},
		}},
		{name: "a profile's own reviewer harness keeps its model", set: "roles.reviewer.harness=agy;profiles.other.roles.reviewer.model=m1", profile: "other", want: roles{
			"coordinator": {"harness": "other", "model": "big", "effort": "max"},
			"builder":     {"harness": "", "model": "small"},
			"reviewer":    {"harness": "fake", "model": "m1"},
		}},
		{name: "other --set roles", set: "roles.reviewer.harness=fake;roles.reviewer.model=m1", given: roles{"reviewer": {"effort": "low"}}, want: roles{
			"coordinator": {"harness": "claude-code"},
			"reviewer":    {"effort": "low"},
		}},
		{name: "a builder's own harness", given: roles{"builder": {"harness": "fake", "run_as": "process", "permissions": "auto"}}, want: roles{
			"coordinator": {"harness": "claude-code"},
			"builder":     {"harness": "fake", "run_as": "process", "permissions": "auto"},
		}},
		{name: "builder model with --set harness", set: "roles.builder.harness=fake", given: roles{"builder": {"model": "m1"}}, want: roles{
			"coordinator": {"harness": "claude-code"},
			"builder":     {"harness": "fake", "model": "m1"},
		}},
		{name: "--set changes the harness of a profile's builder model", set: "roles.builder.harness=fake", profile: "other", want: roles{
			"coordinator": {"harness": "other", "model": "big", "effort": "max"},
			"reviewer":    {"harness": "fake"},
		}},
		{name: "--role gives the builder another harness than the profile", profile: "other", given: roles{"builder": {"harness": "fake"}}, want: roles{
			"coordinator": {"harness": "other", "model": "big", "effort": "max"},
			"builder":     {"harness": "fake"},
			"reviewer":    {"harness": "fake"},
		}},
	} {
		t.Setenv("MH_SET", tc.set)
		f.reload()
		o := NewOptions{Name: "t" + strconv.Itoa(i), Profile: tc.profile, Roles: tc.given}
		res := f.new(o)
		tf, err := Load(res.Dir)
		if err != nil {
			t.Fatal(err)
		}
		if tf.Profile != tc.profile || !reflect.DeepEqual(tf.Roles, tc.want) {
			t.Errorf("%s: recorded %q, %v, want %v", tc.name, tf.Profile, tf.Roles, tc.want)
		}
		in := Describe(context.Background(), f.c, f.entry(o.Name))
		if in.Profile != tc.profile || !reflect.DeepEqual(in.Roles, tc.want) {
			t.Errorf("%s: described as %q, %v", tc.name, in.Profile, in.Roles)
		}
		// Running the same command again is fine.
		if res := f.new(o); res.Created {
			t.Errorf("%s: the re-run created the task", tc.name)
		}
	}
}

func TestNewTypeProfile(t *testing.T) {
	f := rolesFixture(t)
	survey := tasktypetest.Register(t)
	t.Setenv("MH_SET", "types.development.profile=quick;types.survey.profile=other")
	f.reload()
	type roles = config.RoleOverrides
	quick := roles{
		"coordinator": {"harness": "claude-code", "model": "sonnet"},
		"reviewer":    {"harness": "agy", "model": "reviewer", "effort": "low"},
	}
	for i, tc := range []struct {
		name        string
		typ         *tasktype.Type
		profile     string
		given       roles
		wantProfile string
		want        roles
	}{
		{name: "development", wantProfile: "quick", want: quick},
		{name: "development, by its type", typ: tasktype.Development, wantProfile: "quick", want: quick},
		{name: "survey", typ: survey, wantProfile: "other", want: roles{
			"coordinator": {"harness": "other", "model": "big", "effort": "max"},
			"builder":     {"harness": "", "model": "small"},
			"reviewer":    {"harness": "fake"},
		}},
		{name: "--profile wins", typ: survey, profile: "quick", wantProfile: "quick", want: quick},
		{name: "the default profile wins", profile: "test", want: claudeOnly()},
		{name: "--role wins", given: roles{"coordinator": {"model": "haiku"}}, wantProfile: "quick", want: roles{
			"coordinator": {"harness": "claude-code", "model": "haiku"},
			"reviewer":    {"harness": "agy", "model": "reviewer", "effort": "low"},
		}},
	} {
		res := f.new(NewOptions{Name: "t" + strconv.Itoa(i), Type: tc.typ, Profile: tc.profile, Roles: tc.given})
		tf, err := Load(res.Dir)
		if err != nil || tf.Profile != tc.wantProfile || !reflect.DeepEqual(tf.Roles, tc.want) || tf.DefaultProfile.Name != "test" {
			t.Errorf("%s: %+v, %v\nwant profile %q, %v", tc.name, tf, err, tc.wantProfile, tc.want)
		}
	}
}

func TestNewTypeProfileOnExistingTask(t *testing.T) {
	f := rolesFixture(t)
	for _, name := range []string{"plain", "quick"} {
		profile := ""
		if name == "quick" {
			profile = "quick"
		}
		before, err := Load(f.new(NewOptions{Name: name, Repos: []string{"app"}, Profile: profile}).Dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("MH_SET", "types.development.profile=other")
		f.reload()
		res := f.new(NewOptions{Name: name, Repos: []string{"lib"}})
		after, err := Load(res.Dir)
		if err != nil || res.Failed() || len(after.Worktrees) != 2 || res.Roles != nil ||
			after.Profile != profile || !reflect.DeepEqual(after.Roles, before.Roles) {
			t.Errorf("%s: %+v, %v\nwas %+v", name, after, err, before)
		}
		t.Setenv("MH_SET", "")
		f.reload()
	}
}

func TestReviewerModelKeepsHarness(t *testing.T) {
	f := rolesFixture(t)
	dir := f.new(NewOptions{Name: "t1", Roles: config.RoleOverrides{"reviewer": {"model": "gemini"}}}).Dir
	testutil.SetProfile(t, f.env, "reviewer.harness=fake")
	f.reload()
	tf := f.entry("t1").File
	if h := tf.Roles["reviewer"]["harness"]; h != "agy" {
		t.Errorf("recorded harness %q", h)
	}
	tf.DefaultProfile = nil // the copy would keep the harness too
	l, err := Config(context.Background(), f.l, dir, tf)
	if err != nil {
		t.Fatal(err)
	}
	if r := l.Config.Roles.Reviewer; f.c.Roles.Reviewer.Harness != "fake" || r.Harness != "agy" || r.Model != "gemini" {
		t.Errorf("reviewer %+v", r)
	}
}

func TestBuilderModelKeepsHarness(t *testing.T) {
	f := rolesFixture(t)
	dir := f.new(NewOptions{Name: "t1", Roles: config.RoleOverrides{"builder": {"model": "sonnet"}}}).Dir
	testutil.SetProfile(t, f.env, "builder.harness=fake")
	f.reload()
	tf := f.entry("t1").File
	if h, ok := tf.Roles["builder"]["harness"]; !ok || h != "" {
		t.Errorf("recorded harness %q, %v; want an empty one", h, ok)
	}
	tf.DefaultProfile = nil // the copy would keep the harness too
	l, err := Config(context.Background(), f.l, dir, tf)
	if err != nil {
		t.Fatal(err)
	}
	if h := l.Config.RoleHarness("builder"); f.c.RoleHarness("builder") != "fake" || h != "claude-code" || l.Models.Builder != "sonnet" {
		t.Errorf("builder in %s, %+v", h, l.Models)
	}
}

func TestNewSharedHarness(t *testing.T) {
	f := newFixture(t, "")
	// fake is headless already, so it can now have both roles.
	t.Cleanup(config.RegisterInteractive("fake", config.InteractiveHarness{
		Rule:      func(m string) (string, error) { return m, nil },
		Subagents: true,
	}))
	o := NewOptions{Name: "t1", Roles: config.RoleOverrides{"coordinator": {"harness": "fake"}, "reviewer": {"harness": "fake"}}}
	if res := f.new(o); res.SharedHarness != "fake" {
		t.Errorf("created: %q", res.SharedHarness)
	}
	if res := f.new(o); res.SharedHarness != "" {
		t.Errorf("re-run: %q", res.SharedHarness)
	}
	if res := f.new(NewOptions{Name: "t2"}); res.SharedHarness != "" {
		t.Errorf("different harnesses: %q", res.SharedHarness)
	}
}

func TestNewRefusesRoles(t *testing.T) {
	f := rolesFixture(t)
	type roles = config.RoleOverrides
	// A v2-style folder must not become a task either.
	adopted := filepath.Join(f.tasks, "v2")
	testutil.Git(t, f.app, "worktree", "add", "--quiet", "-b", "v2", filepath.Join(adopted, "app"))
	for _, tc := range []struct {
		name, profile string
		given         roles
		want          string
	}{
		{"profile", "nope", nil, `no profile named "nope"; want one of empty, other, quick`},
		{"key", "", roles{"builder": {"timeout": "1h"}}, "can't be overridden"},
		{"builder harness", "", roles{"builder": {"harness": "gone"}}, `no harness named "gone"`},
		{"coordinator harness", "quick", roles{"coordinator": {"harness": "fake"}}, `"fake" can't run the coordinator`},
		{"empty coordinator harness", "", roles{"coordinator": {"harness": ""}}, `"" can't run the coordinator`},
		{"reviewer harness", "other", roles{"reviewer": {"harness": "gone"}}, `no harness named "gone"`},
		{"reviewer can't run headless", "", roles{"reviewer": {"harness": "other"}}, `"other" isn't headless`},
		{"builder model", "", roles{"builder": {"model": "gemini"}}, "isn't a Claude model"},
		{"reviewer model", "", roles{"reviewer": {"harness": "", "model": "opus[1m]"}}, `for another model, set roles.reviewer.run_as = "process"`},
	} {
		for _, name := range []string{"t1", "v2"} {
			_, err := New(context.Background(), f.l, NewOptions{Name: name, Repos: []string{"app"}, Profile: tc.profile, Roles: tc.given})
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "nothing was changed") {
				t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
			}
		}
		for _, path := range []string{filepath.Join(f.tasks, "t1"), filepath.Join(adopted, MetaDir)} {
			if exists(path) {
				t.Fatalf("%s: %s was created", tc.name, path)
			}
		}
	}
	res := f.new(NewOptions{Name: "v2", Repos: []string{"app"}, Profile: "other"})
	if tf, err := Load(adopted); err != nil || !res.Created || tf.Profile != "other" || tf.Roles["coordinator"]["harness"] != "other" {
		t.Errorf("adopted: %+v, %v", tf, err)
	}
}

func TestNewDescribesChangedRoles(t *testing.T) {
	const (
		asSubagent = ", as a subagent (the coordinator's harness)"
		asProcess  = ", as a separate process (another harness than the coordinator's), with auto permissions"
	)
	f := rolesFixture(t)
	for i, tc := range []struct {
		set, profile string
		given        config.RoleOverrides
		want         []RoleLine
	}{
		{},
		{set: "roles.reviewer.model=m1"}, // the config's, as far as the task goes
		{given: config.RoleOverrides{"builder": {"model": "strongest"}, "reviewer": {"harness": "agy"}}},
		{set: `services.s.check=true;models.own.id=;models.own.needs=["s"];models.local.id=haiku`,
			given: config.RoleOverrides{"builder": {"model": "local"}, "reviewer": {"model": "own"}}, want: []RoleLine{
				{"builder", "claude-code, model haiku (alias local)" + asSubagent},
				{"reviewer", "agy, its default model (alias own), effort high" + asProcess},
			}},
		{profile: "quick", want: []RoleLine{
			{"coordinator", "claude-code, model sonnet, effort high"},
			{"reviewer", "agy, its default model, effort low" + asProcess},
		}},
		{profile: "other", given: config.RoleOverrides{"explorer": {"effort": "low"}}, want: []RoleLine{
			{"coordinator", "other, model big, effort max"},
			{"builder", "other, model small" + asSubagent},
			{"explorer", "other, the coordinator's model, effort low" + asSubagent},
			{"reviewer", "fake, its default model, effort high" + asProcess},
		}},
	} {
		t.Setenv("MH_SET", tc.set)
		f.reload()
		o := NewOptions{Name: "t" + strconv.Itoa(i), Profile: tc.profile, Roles: tc.given}
		if res := f.new(o); !reflect.DeepEqual(res.Roles, tc.want) {
			t.Errorf("%d: %q\nwant %q", i, res.Roles, tc.want)
		}
		if res := f.new(o); res.Roles != nil {
			t.Errorf("%d, run again: %q", i, res.Roles)
		}
	}
}

func TestNewRerunRoles(t *testing.T) {
	f := rolesFixture(t)
	type roles = config.RoleOverrides
	dir := filepath.Join(f.tasks, "t1")
	const schema1 = "schema = 1\nname = \"t1\"\n"
	for _, tc := range []struct {
		name, content, profile string
		given                  roles
		want                   []string // parts of the error; none if it's allowed
	}{
		// quick now has other roles than when the task was created.
		{"same profile", schema2, "quick", nil, nil},
		{"same roles", schema2, "", roles{"coordinator": {"harness": "claude-code", "effort": ""}, "reviewer": {"model": "m1"}}, nil},
		{"another profile", schema2, "other", nil, []string{`--profile other: the recorded profile is "quick"`}},
		{"another profile, not in the config", schema2, "gone", nil, []string{`--profile gone: the recorded profile is "quick"`}},
		{"other roles", schema2, "quick", roles{"reviewer": {"model": "m2", "effort": "low"}, "builder": {"model": "strongest"}},
			[]string{`--role reviewer.model=m2: the recorded value is "m1"`, "--role reviewer.effort=low: no value is recorded"}},
		{"empty isn't unset", schema2, "", roles{"coordinator": {"model": ""}}, []string{"--role coordinator.model=: no value is recorded"}},
		{"schema 1, same harness", schema1, "", roles{"coordinator": {"harness": "claude-code"}}, nil},
		{"schema 1, another harness", schema1, "", roles{"coordinator": {"harness": "other"}},
			[]string{`--role coordinator.harness=other: the recorded value is "claude-code"`}},
		{"schema 1, profile", schema1, "quick", nil, []string{"--profile quick: no profile is recorded"}},
	} {
		writeTaskFile(t, dir, tc.content)
		_, err := New(context.Background(), f.l, NewOptions{Name: "t1", Issues: []string{"ABC-1"}, Repos: []string{"app"}, Profile: tc.profile, Roles: tc.given})
		b, _ := os.ReadFile(FilePath(dir))
		if len(tc.want) == 0 {
			if err != nil || !strings.Contains(string(b), "ABC-1") {
				t.Errorf("%s: %v\n%s", tc.name, err, b)
			}
			testutil.Git(t, f.app, "worktree", "remove", "--force", filepath.Join(dir, "app"))
			continue
		}
		for _, want := range append(tc.want, "mh task roles t1 changes them", FilePath(dir), "nothing was changed") {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v, want %q", tc.name, err, want)
			}
		}
		if err != nil && strings.Contains(err.Error(), "builder") {
			t.Errorf("%s: names a matching role: %v", tc.name, err)
		}
		if string(b) != tc.content || exists(filepath.Join(dir, "app")) {
			t.Errorf("%s: the task changed:\n%s", tc.name, b)
		}
	}
}

// taskWithRoles records a task with these roles, as given.
func (f *fixture) taskWithRoles(name, profile string, roles config.RoleOverrides) (dir string) {
	f.t.Helper()
	dir = filepath.Join(f.tasks, name)
	mkdir(f.t, filepath.Join(dir, MetaDir))
	if err := Save(dir, &File{Name: name, FullName: name, Profile: profile, Roles: roles}); err != nil {
		f.t.Fatal(err)
	}
	return dir
}

func noCoordinator() error { return nil }

func TestChangeRoles(t *testing.T) {
	f := rolesFixture(t)
	type roles = config.RoleOverrides
	// Follows the coordinator, which runs in another harness than the config's.
	followers := roles{
		"coordinator": {"harness": "other", "model": "big", "effort": "max"},
		"builder":     {"harness": "", "model": "small", "effort": "low"},
		"explorer":    {"harness": "fake", "model": "m1"},
		"reviewer":    {"harness": "fake", "model": "m2"},
	}
	// A profile whose builder follows the coordinator's harness that it names.
	const pinned = "profiles.pinned.roles.coordinator.harness=claude-code;profiles.pinned.roles.builder.model=sonnet;profiles.pinned.roles.builder.effort=low"
	pinnedRoles := roles{"coordinator": {"harness": "claude-code"}, "builder": {"harness": "", "model": "sonnet", "effort": "low"}}
	for i, tc := range []struct {
		name, set   string
		flag        []string // --set
		oldProfile  string
		old         roles
		o           ChangeOptions
		wantProfile string
		want        roles
	}{
		{name: "a model brings its harness", old: claudeOnly(), o: ChangeOptions{Roles: roles{"builder": {"model": "sonnet"}, "reviewer": {"model": "gemini"}}},
			want: roles{"coordinator": {"harness": "claude-code"}, "builder": {"harness": "", "model": "sonnet"}, "reviewer": {"harness": "agy", "model": "gemini"}}},
		{name: "a model keeps the recorded harness", old: followers, oldProfile: "other", o: ChangeOptions{Roles: roles{"reviewer": {"model": "m3"}}}, wantProfile: "other",
			want: roles{"coordinator": followers["coordinator"], "builder": followers["builder"], "explorer": followers["explorer"], "reviewer": {"harness": "fake", "model": "m3"}}},
		{name: "a harness drops the model", old: followers, o: ChangeOptions{Roles: roles{"reviewer": {"harness": "agy"}}},
			want: roles{"coordinator": followers["coordinator"], "builder": followers["builder"], "explorer": followers["explorer"], "reviewer": {"harness": "agy"}}},
		{name: "a harness with a model", old: followers, o: ChangeOptions{Roles: roles{"reviewer": {"harness": "agy", "model": "m2"}}},
			want: roles{"coordinator": followers["coordinator"], "builder": followers["builder"], "explorer": followers["explorer"], "reviewer": {"harness": "agy", "model": "m2"}}},
		{name: "the same harness keeps the model", old: followers, o: ChangeOptions{Roles: roles{"reviewer": {"harness": "fake", "effort": "low"}}},
			want: roles{"coordinator": followers["coordinator"], "builder": followers["builder"], "explorer": followers["explorer"], "reviewer": {"harness": "fake", "model": "m2", "effort": "low"}}},
		{name: "the coordinator's harness moves the roles that follow it", old: followers, oldProfile: "other", o: ChangeOptions{Roles: roles{"coordinator": {"harness": "claude-code"}}}, wantProfile: "other",
			want: roles{"coordinator": {"harness": "claude-code", "effort": "max"}, "builder": {"harness": "", "effort": "low"}, "explorer": followers["explorer"], "reviewer": followers["reviewer"]}},
		{name: "the same with a model for one that follows", old: followers, o: ChangeOptions{Roles: roles{"coordinator": {"harness": "claude-code"}, "builder": {"model": "opus"}}},
			want: roles{"coordinator": {"harness": "claude-code", "effort": "max"}, "builder": {"harness": "", "model": "opus", "effort": "low"}, "explorer": followers["explorer"], "reviewer": followers["reviewer"]}},
		{name: "a model without a harness, from an older mh", old: roles{"coordinator": {"harness": "claude-code"}, "builder": {"model": "opus"}}, o: ChangeOptions{Roles: roles{"explorer": {"effort": "low"}}},
			want: roles{"coordinator": {"harness": "claude-code"}, "builder": {"model": "opus"}, "explorer": {"effort": "low"}}},

		{name: "reset", old: followers, oldProfile: "other", o: ChangeOptions{Reset: []string{"reviewer", "explorer"}}, wantProfile: "other",
			want: roles{"coordinator": followers["coordinator"], "builder": followers["builder"]}},
		{name: "reset, then a value", old: followers, o: ChangeOptions{Reset: []string{"reviewer"}, Roles: roles{"reviewer": {"effort": "low"}}},
			want: roles{"coordinator": followers["coordinator"], "builder": followers["builder"], "explorer": followers["explorer"], "reviewer": {"effort": "low"}}},
		{name: "reset the coordinator", old: followers, o: ChangeOptions{Reset: []string{"coordinator"}},
			want: roles{"coordinator": {"harness": "claude-code"}, "builder": {"harness": "", "effort": "low"}, "explorer": followers["explorer"], "reviewer": followers["reviewer"]}},
		{name: "reset the coordinator to the harness it had", old: followers, o: ChangeOptions{Reset: []string{"coordinator"}, Roles: roles{"coordinator": {"harness": "other"}}},
			want: roles{"coordinator": {"harness": "other"}, "builder": followers["builder"], "explorer": followers["explorer"], "reviewer": followers["reviewer"]}},
		{name: "reset the last role", oldProfile: "quick", old: roles{"coordinator": {"harness": "claude-code"}, "reviewer": {"effort": "low"}}, o: ChangeOptions{Reset: []string{"reviewer"}},
			want: claudeOnly()},
		{name: "reset everything", oldProfile: "other", old: followers, o: ChangeOptions{Reset: config.RoleNames}, want: claudeOnly()},

		{name: "profile", oldProfile: "other", old: followers, o: ChangeOptions{Profile: "quick"}, wantProfile: "quick", want: roles{
			"coordinator": {"harness": "claude-code", "model": "sonnet"}, "reviewer": {"harness": "agy", "model": "reviewer", "effort": "low"}}},
		{name: "profile with a harness", old: claudeOnly(), o: ChangeOptions{Profile: "other"}, wantProfile: "other", want: roles{
			"coordinator": {"harness": "other", "model": "big", "effort": "max"}, "builder": {"harness": "", "model": "small"}, "reviewer": {"harness": "fake"}}},
		{name: "profile, then a harness", old: followers, o: ChangeOptions{Profile: "other", Roles: roles{"coordinator": {"harness": "claude-code"}}}, wantProfile: "other", want: roles{
			"coordinator": {"harness": "claude-code", "effort": "max"}, "reviewer": {"harness": "fake"}}},
		{name: "profile, reset and role", old: followers, o: ChangeOptions{Profile: "other", Reset: []string{"coordinator"}, Roles: roles{"reviewer": {"model": "m1"}}}, wantProfile: "other", want: roles{
			"coordinator": {"harness": "claude-code"}, "reviewer": {"harness": "fake", "model": "m1"}}},
		{name: "an empty profile keeps its name", oldProfile: "other", old: followers, o: ChangeOptions{Profile: "empty"}, wantProfile: "empty", want: claudeOnly()},
		{name: "a profile that's reset", old: followers, o: ChangeOptions{Profile: "quick", Reset: []string{"coordinator", "reviewer"}}, want: claudeOnly()},
		{name: "another harness than an otherwise empty profile's", oldProfile: "bare", old: roles{"coordinator": {"harness": "other"}},
			o: ChangeOptions{Roles: roles{"coordinator": {"harness": "claude-code"}}}, want: claudeOnly()},

		{name: "MH_SET doesn't change what's recorded", set: "roles.coordinator.harness=other;roles.reviewer.harness=agy", oldProfile: "quick",
			old:         roles{"coordinator": {"harness": "claude-code", "model": "sonnet"}, "builder": {"harness": "", "model": "opus"}, "reviewer": {"harness": "fake", "model": "m2"}},
			o:           ChangeOptions{Roles: roles{"explorer": {"effort": "low"}}},
			wantProfile: "quick",
			want: roles{"coordinator": {"harness": "claude-code", "model": "sonnet"}, "builder": {"harness": "", "model": "opus"}, "reviewer": {"harness": "fake", "model": "m2"},
				"explorer": {"effort": "low"}}},
		{name: "MH_SET gives a new model's harness", set: "roles.reviewer.harness=fake", old: claudeOnly(), o: ChangeOptions{Roles: roles{"reviewer": {"model": "m1"}}},
			want: roles{"coordinator": {"harness": "claude-code"}, "reviewer": {"harness": "fake", "model": "m1"}}},
		{name: "--role beats MH_SET", set: "roles.coordinator.harness=other", old: claudeOnly(), o: ChangeOptions{Roles: roles{"coordinator": {"harness": "claude-code", "effort": "low"}}},
			want: roles{"coordinator": {"harness": "claude-code", "effort": "low"}}},
		{name: "a profile's harness beats MH_SET", set: "roles.coordinator.harness=other;profiles.empty.roles.coordinator.harness=claude-code", old: followers,
			o: ChangeOptions{Profile: "empty"}, wantProfile: "empty", want: claudeOnly()},
		{name: "a reset takes the harness from MH_SET", set: "roles.coordinator.harness=other", old: roles{"coordinator": {"harness": "claude-code", "model": "opus"}}, o: ChangeOptions{Reset: []string{"coordinator"}},
			want: roles{"coordinator": {"harness": "other"}}},
		{name: "MH_SET changes the harness of a profile's model", set: "roles.reviewer.harness=fake", old: claudeOnly(), o: ChangeOptions{Profile: "quick"}, wantProfile: "quick", want: roles{
			"coordinator": {"harness": "claude-code", "model": "sonnet"}, "reviewer": {"effort": "low"}}},
		// The profile's models were chosen for the harness that's recorded, whatever MH_SET and --set say.
		{name: "MH_SET keeps a follower's model with a profile's harness", set: "roles.coordinator.harness=other;" + pinned, old: followers,
			o: ChangeOptions{Profile: "pinned"}, wantProfile: "pinned", want: pinnedRoles},
		{name: "--set does too", set: pinned, flag: []string{"roles.coordinator.harness=other"}, old: followers,
			o: ChangeOptions{Profile: "pinned"}, wantProfile: "pinned", want: pinnedRoles},
		{name: "the same with other models in MH_SET", set: "roles.coordinator.harness=claude-code;roles.builder.model=opus;roles.explorer.model=opus", old: claudeOnly(),
			o: ChangeOptions{Profile: "other"}, wantProfile: "other", want: roles{
				"coordinator": {"harness": "other", "model": "big", "effort": "max"}, "builder": {"harness": "", "model": "small"}, "reviewer": {"harness": "fake"}}},
		{name: "--role names the harness that the profile leaves to the config", set: "roles.coordinator.harness=other;profiles.empty.roles.builder.model=sonnet", old: followers,
			o: ChangeOptions{Profile: "empty", Roles: roles{"coordinator": {"harness": "claude-code"}}}, wantProfile: "empty", want: roles{
				"coordinator": {"harness": "claude-code"}, "builder": {"harness": "", "model": "sonnet"}}},
		{name: "--role names another harness than the profile", set: "roles.coordinator.harness=other;" + pinned, old: claudeOnly(),
			o: ChangeOptions{Profile: "pinned", Roles: roles{"coordinator": {"harness": "agy"}}}, wantProfile: "pinned", want: roles{
				"coordinator": {"harness": "agy"}, "builder": {"effort": "low"}}},
		{name: "MH_SET gives the harness that the profile leaves to the config", set: "roles.coordinator.harness=other;profiles.empty.roles.builder.model=sonnet;profiles.empty.roles.builder.effort=low", old: claudeOnly(),
			o: ChangeOptions{Profile: "empty"}, wantProfile: "empty", want: roles{"coordinator": {"harness": "other"}, "builder": {"effort": "low"}}},
		{name: "MH_SET gives the follower its own harness", set: "roles.coordinator.harness=other;roles.builder.harness=fake;" + pinned, old: followers,
			o: ChangeOptions{Profile: "pinned"}, wantProfile: "pinned", want: roles{"coordinator": {"harness": "claude-code"}, "builder": {"effort": "low"}}},
	} {
		t.Setenv("MH_SET", tc.set)
		f.reload()
		if tc.flag != nil {
			var err error
			if f.l, err = config.Load(context.Background(), config.Options{Sets: tc.flag}); err != nil {
				t.Fatal(err)
			}
		}
		dir := f.taskWithRoles("t"+strconv.Itoa(i), tc.oldProfile, tc.old)
		checked := false
		tc.o.CheckHarness = func() error { checked = true; return nil }
		res, err := ChangeRoles(context.Background(), f.l, dir, tc.o)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		tf, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		if tf.Profile != tc.wantProfile || !reflect.DeepEqual(tf.Roles, tc.want) || !res.Changed || !reflect.DeepEqual(res.File, tf) {
			t.Errorf("%s: recorded %q, %v\nwant %q, %v", tc.name, tf.Profile, tf.Roles, tc.wantProfile, tc.want)
		}
		oldHarness := ""
		if h := tc.old["coordinator"]["harness"]; h != tc.want["coordinator"]["harness"] {
			oldHarness = h
		}
		if res.OldHarness != oldHarness || checked != (oldHarness != "") {
			t.Errorf("%s: old harness %q, want %q; checked %v", tc.name, res.OldHarness, oldHarness, checked)
		}

		// The same change again does nothing, unless it depends on what was recorded.
		before, _ := os.ReadFile(FilePath(dir))
		if res, err := ChangeRoles(context.Background(), f.l, dir, tc.o); err != nil || res.Changed {
			t.Errorf("%s, again: %+v, %v", tc.name, res, err)
		}
		if after, _ := os.ReadFile(FilePath(dir)); !bytes.Equal(before, after) {
			t.Errorf("%s, again: wrote %s", tc.name, after)
		}
	}
}

func TestChangeRolesResult(t *testing.T) {
	f := rolesFixture(t)
	const asProcess = ", as a separate process (another harness than the coordinator's), with auto permissions"
	dir := f.taskWithRoles("t1", "", claudeOnly())
	reviewer := RoleChange{"reviewer", "agy, its default model, effort high" + asProcess, "agy, its default model, effort low" + asProcess}
	coordinator := RoleChange{"coordinator", "claude-code, model opus (alias strongest), effort high", "claude-code, model sonnet, effort high"}
	for _, tc := range []struct {
		name                string
		roles               config.RoleOverrides
		want                []RoleChange
		coordinator, others bool
	}{
		{"the coordinator", config.RoleOverrides{"coordinator": {"model": "sonnet"}}, []RoleChange{coordinator}, true, false},
		{"another role", config.RoleOverrides{"reviewer": {"effort": "low"}}, []RoleChange{reviewer}, false, true},
		{"the config's value", config.RoleOverrides{"explorer": {"model": "strongest"}}, nil, false, false},
	} {
		res, err := ChangeRoles(context.Background(), f.l, dir, ChangeOptions{Roles: tc.roles, CheckHarness: noCoordinator})
		if err != nil {
			t.Fatal(err)
		}
		if !res.Changed || !reflect.DeepEqual(res.Roles, tc.want) || res.CoordinatorChanged() != tc.coordinator || res.OthersChanged() != tc.others || res.SharedHarness != "" {
			t.Errorf("%s: %+v", tc.name, res)
		}
	}

	res, err := ChangeRoles(context.Background(), f.l, dir, ChangeOptions{Profile: "quick", Roles: config.RoleOverrides{"reviewer": {"harness": "claude-code"}}, CheckHarness: noCoordinator})
	if err != nil || res.SharedHarness != "claude-code" {
		t.Fatalf("shared harness: %+v, %v", res, err)
	}
	read, err := events.Read(dir, 3)
	if err != nil || len(read.Events) != 1 {
		t.Fatalf("events: %+v, %v", read, err)
	}
	want := `{"from":{"profile":"","roles":{"coordinator":{"harness":"claude-code","model":"sonnet"},"explorer":{"harness":"","model":"strongest"},"reviewer":{"effort":"low"}}},` +
		`"to":{"profile":"quick","roles":{"coordinator":{"harness":"claude-code","model":"sonnet"},"reviewer":{"effort":"low","harness":"claude-code"}},` +
		`"default_profile":{"name":"test","roles":{"builder":{"model":"strongest"},"coordinator":{"effort":"high","harness":"claude-code","model":"strongest"},` +
		`"explorer":{"model":"strongest"},"reviewer":{"effort":"high","harness":"agy","model":"reviewer"}}}}}`
	if ev := read.Events[0]; ev.Type != events.RolesChanged || ev.Task != "t1" || ev.Session != "" || string(ev.Data) != want {
		t.Errorf("event %+v with %s\nwant %s", ev, ev.Data, want)
	}
}

func TestChangeRolesSchema1(t *testing.T) {
	f := rolesFixture(t)
	dir := filepath.Join(f.tasks, "t1")
	const schema1 = "schema = 1\nname = \"t1\"\n"
	writeTaskFile(t, dir, schema1)
	same := ChangeOptions{Roles: config.RoleOverrides{"coordinator": {"harness": "claude-code"}}, CheckHarness: noCoordinator}
	if res, err := ChangeRoles(context.Background(), f.l, dir, same); err != nil || res.Changed {
		t.Errorf("no change: %+v, %v", res, err)
	}
	if b, _ := os.ReadFile(FilePath(dir)); string(b) != schema1 {
		t.Errorf("no change wrote %s", b)
	}
	if _, err := ChangeRoles(context.Background(), f.l, dir, ChangeOptions{Profile: "other", CheckHarness: noCoordinator}); err != nil {
		t.Fatal(err)
	}
	if tf, err := Load(dir); err != nil || tf.Schema != 5 || tf.Profile != "other" || tf.Roles["coordinator"]["harness"] != "other" {
		t.Errorf("recorded %+v, %v", tf, err)
	}
}

func TestChangeRolesRefuses(t *testing.T) {
	f := rolesFixture(t)
	type roles = config.RoleOverrides
	dir := f.taskWithRoles("t1", "quick", roles{"coordinator": {"harness": "claude-code"}, "reviewer": {"effort": "low"}})
	if err := Update(dir, func(*File) error { return nil }); err != nil { // creates the lock file
		t.Fatal(err)
	}
	before := testutil.Tree(t, dir)
	running := errors.New("a coordinator is running")
	for _, tc := range []struct {
		name string
		o    ChangeOptions
		want string
	}{
		{"profile", ChangeOptions{Profile: "nope"}, `no profile named "nope"; want one of empty, other, quick`},
		{"harness", ChangeOptions{Roles: roles{"reviewer": {"harness": "gone"}}}, `invalid roles for t1:` + "\n" + `roles.reviewer.harness (from task t1): no harness named "gone"`},
		{"empty coordinator harness", ChangeOptions{Roles: roles{"coordinator": {"harness": ""}}}, `"" can't run the coordinator`},
		{"builder model", ChangeOptions{Roles: roles{"builder": {"model": "gemini"}}}, "isn't a Claude model"},
		{"reviewer model", ChangeOptions{Roles: roles{"reviewer": {"harness": "", "model": "opus[1m]"}}}, `for another model, set roles.reviewer.run_as = "process"`},
		{"live coordinator", ChangeOptions{Roles: roles{"coordinator": {"harness": "other"}}}, running.Error()},
		{"live coordinator, by a profile", ChangeOptions{Profile: "other"}, running.Error()},
	} {
		tc.o.CheckHarness = func() error { return running }
		if _, err := ChangeRoles(context.Background(), f.l, dir, tc.o); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
		if after := testutil.Tree(t, dir); !maps.Equal(before, after) {
			t.Errorf("%s: the task folder changed: %v", tc.name, after)
		}
	}
	// Everything but the harness can change while a coordinator runs.
	o := ChangeOptions{Roles: roles{"coordinator": {"model": "sonnet", "effort": "low"}}, CheckHarness: func() error { return running }}
	if res, err := ChangeRoles(context.Background(), f.l, dir, o); err != nil || !res.Changed {
		t.Errorf("model and effort: %+v, %v", res, err)
	}
}

// The command is the way to repair a task whose roles no longer fit the config.
func TestChangeRolesRepairs(t *testing.T) {
	f := rolesFixture(t)
	dir := f.taskWithRoles("t1", "", config.RoleOverrides{"coordinator": {"harness": "gone", "model": "x"}, "reviewer": {"harness": "gone"}})
	if _, err := ChangeRoles(context.Background(), f.l, dir, ChangeOptions{Reset: []string{"reviewer"}, CheckHarness: noCoordinator}); err == nil {
		t.Error("an invalid result was recorded")
	}
	res, err := ChangeRoles(context.Background(), f.l, dir, ChangeOptions{Reset: []string{"reviewer", "coordinator"}, CheckHarness: noCoordinator})
	if err != nil {
		t.Fatal(err)
	}
	if res.OldHarness != "gone" || res.Old.Config.Roles.Coordinator.Harness != "gone" || !reflect.DeepEqual(f.entry("t1").File.Roles, claudeOnly()) {
		t.Errorf("result %+v", res)
	}
}

func TestChangeRolesCheckLaunch(t *testing.T) {
	f := rolesFixture(t)
	type roles = config.RoleOverrides
	dir := f.taskWithRoles("t1", "", claudeOnly())
	if err := Update(dir, func(*File) error { return nil }); err != nil { // creates the lock file
		t.Fatal(err)
	}
	var calls []string
	var harnessErr, launchErr error
	change := func(r roles) (*ChangeResult, error) {
		calls = nil
		return ChangeRoles(context.Background(), f.l, dir, ChangeOptions{
			Roles:        r,
			CheckHarness: func() error { calls = append(calls, "harness"); return harnessErr },
			CheckLaunch: func(merged *config.Loaded) error {
				calls = append(calls, "launch in "+merged.Config.Roles.Coordinator.Harness)
				return launchErr
			},
		})
	}
	other := roles{"coordinator": {"harness": "other"}}
	before := testutil.Tree(t, dir)
	running := errors.New("a coordinator is running")
	launchErr = errors.New("no terminal")
	for _, tc := range []struct {
		name       string
		roles      roles
		harnessErr error
		want       error
		calls      []string
	}{
		{"launch", other, nil, launchErr, []string{"harness", "launch in other"}},
		{"launch, the same harness", roles{"reviewer": {"effort": "low"}}, nil, launchErr, []string{"launch in claude-code"}},
		{"harness", other, running, running, []string{"harness"}},
		{"nothing new", claudeOnly(), nil, nil, nil},
	} {
		harnessErr = tc.harnessErr
		if _, err := change(tc.roles); !errors.Is(err, tc.want) || !slices.Equal(calls, tc.calls) {
			t.Errorf("%s: %v, want %v; calls %q, want %q", tc.name, err, tc.want, calls, tc.calls)
		}
		if after := testutil.Tree(t, dir); !maps.Equal(before, after) {
			t.Errorf("%s: the task folder changed: %v", tc.name, after)
		}
	}
	harnessErr, launchErr = nil, nil
	if res, err := change(other); err != nil || !res.Changed || !slices.Equal(calls, []string{"harness", "launch in other"}) {
		t.Errorf("allowed: %+v, %v, calls %q", res, err, calls)
	}
}

// Roles whose check didn't finish aren't called invalid, and nothing is recorded.
func TestRoleChecksCancelled(t *testing.T) {
	f := newFixture(t, "")
	sub := filepath.Join(f.app, "sub") // git has to tell that it's in a repo
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(f.env.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.env.ConfigFile, string(text)+"[repos.sub]\npath = \""+sub+"\"\n")
	f.reload()
	dir := f.new(NewOptions{Name: "t1", Repos: []string{"app"}}).Dir
	file, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tt := range []struct {
		name, want string
		run        func() error
	}{
		{"config", "the config with the roles in " + FilePath(dir) + " wasn't fully checked:\n", func() error {
			_, err := Config(ctx, f.l, dir, file)
			return err
		}},
		{"new task", "the roles for the new task weren't fully checked (nothing was changed):\n", func() error {
			_, err := New(ctx, f.l, NewOptions{Name: "t2", Repos: []string{"app"}})
			return err
		}},
		{"change", "the roles for t1 weren't fully checked:\n", func() error {
			_, err := ChangeRoles(ctx, f.l, dir, ChangeOptions{Roles: config.RoleOverrides{"reviewer": {"effort": "low"}}})
			return err
		}},
	} {
		if err := tt.run(); !config.CutShort(err) || !strings.HasPrefix(err.Error(), tt.want) {
			t.Errorf("%s: error %v", tt.name, err)
		}
	}
	if got, err := Load(dir); err != nil || !reflect.DeepEqual(got, file) {
		t.Errorf("task.toml: %+v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(f.tasks, "t2")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("t2's folder: %v", err)
	}
}
