package task

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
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
		Rule: func(m string) (string, error) { return m, nil },
	}))
	want := config.RoleOverrides{
		"coordinator": {"harness": "claude-code", "effort": ""},
		"builder":     {"model": "strongest"},
		"reviewer":    {"harness": "fake", "model": "m1"},
	}
	for _, w := range writers {
		t.Run(w.name, func(t *testing.T) {
			// The config's coordinator harness never replaces the recorded one.
			f := newFixture(t, "[roles.coordinator]\nharness = \"other\"\n")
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
				if after.Schema != 2 || after.Profile != tc.profile || !reflect.DeepEqual(after.Roles, tc.roles) {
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
		Rule: func(m string) (string, error) { return m, nil },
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
		{"key", coordinator + "[roles.builder]\nharness = \"x\"\n", "roles.builder.harness: can't be overridden"},
		{"role", coordinator + "[roles.boss]\nmodel = \"x\"\n", "roles.boss: unknown role"},
		{"type", coordinator + "effort = 3\n", "effort"},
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
		Rule: func(m string) (string, error) { return m, nil },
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
			"builder":     {"model": "tiny"},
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
			"builder":     {"model": "small"},
			"reviewer":    {"harness": "fake", "model": "m1"},
		}},
		{name: "other --set roles", set: "roles.reviewer.harness=fake;roles.reviewer.model=m1", given: roles{"reviewer": {"effort": "low"}}, want: roles{
			"coordinator": {"harness": "claude-code"},
			"reviewer":    {"effort": "low"},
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

func TestReviewerModelKeepsHarness(t *testing.T) {
	f := rolesFixture(t)
	dir := f.new(NewOptions{Name: "t1", Roles: config.RoleOverrides{"reviewer": {"model": "gemini"}}}).Dir
	writeFile(t, filepath.Join(filepath.Dir(f.env.ConfigFile), "config.d", "reviewer.toml"), "[roles.reviewer]\nharness = \"fake\"\n")
	f.reload()
	l, err := Config(context.Background(), f.l, dir, f.entry("t1").File)
	if err != nil {
		t.Fatal(err)
	}
	if r := l.Config.Roles.Reviewer; f.c.Roles.Reviewer.Harness != "fake" || r.Harness != "agy" || r.Model != "gemini" {
		t.Errorf("reviewer %+v", r)
	}
}

func TestNewSharedHarness(t *testing.T) {
	f := newFixture(t, "")
	// fake is headless already, so it can now have both roles.
	t.Cleanup(config.RegisterInteractive("fake", config.InteractiveHarness{
		Rule: func(m string) (string, error) { return m, nil },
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
		{"key", "", roles{"builder": {"harness": "x"}}, "can't be overridden"},
		{"coordinator harness", "quick", roles{"coordinator": {"harness": "fake"}}, `"fake" can't run the coordinator`},
		{"empty coordinator harness", "", roles{"coordinator": {"harness": ""}}, `"" can't run the coordinator`},
		{"reviewer harness", "other", roles{"reviewer": {"harness": "gone"}}, `no harness named "gone"`},
		{"reviewer can't run headless", "", roles{"reviewer": {"harness": "other"}}, `no harness named "other"`},
		{"builder model", "", roles{"builder": {"model": "gemini"}}, "isn't a Claude model"},
		{"empty explorer model", "", roles{"explorer": {"model": ""}}, "isn't a Claude model"},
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
		for _, want := range append(tc.want, "roles are fixed when the task is created", FilePath(dir), "nothing was changed") {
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
