package config_test

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/testutil"
)

type edit = config.ProfileEdit

// readConfig returns the config files' texts, named as in setup, without the
// test's default profile.
func readConfig(t *testing.T, e *testutil.Environment) map[string]string {
	t.Helper()
	dir := filepath.Dir(e.ConfigFile)
	more, err := filepath.Glob(filepath.Join(dir, "config.d", "*"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range append(more, e.ConfigFile) {
		if f == testutil.ProfileFile(e) {
			continue
		}
		b, err := os.ReadFile(f)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		name, err := filepath.Rel(dir, f)
		if err != nil {
			t.Fatal(err)
		}
		files[filepath.ToSlash(name)] = string(b)
	}
	return files
}

func checkFiles(t *testing.T, e *testutil.Environment, want map[string]string) {
	t.Helper()
	got := readConfig(t, e)
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if got[name] != want[name] {
			t.Errorf("%s:\n%s\nwant:\n%s\n(%q)", name, got[name], want[name], got[name])
		}
	}
	if len(got) != len(want) {
		t.Errorf("files = %v", slices.Sorted(maps.Keys(got)))
	}
}

// Every form a profile can have, in config.toml between other tables.
func TestEditProfileForms(t *testing.T) {
	const (
		head = "# File.\n[roles]\nprofile = \"main\"\n\n[profiles.main.roles]\ncoordinator = { harness = \"claude-code\" }\n\n"
		tail = "\n# Mine.\n[identity]\ndisplay_name = \"me\"\n"
	)
	set := overrides{"builder": {"effort": "high"}}
	role := overrides{"reviewer": {"model": "x", "harness": "agy"}}
	last := overrides{"builder": nil}
	replaced := overrides{"builder": {"model": "haiku"}}
	for _, tt := range []struct {
		name, text string
		set        string // with the builder's effort added
		role       string // with a reviewer added
		last       string // without the builder, the only role; at the end of the file if it starts with ^
		replaced   string // with only another model for the builder
		removed    string // without the profile
	}{
		{
			name:     "inline tables",
			text:     "# Q.\n[profiles.q.roles]\n# b\nbuilder = { model = \"sonnet\", effort = \"low\" } # why\n",
			set:      "# Q.\n[profiles.q.roles]\n# b\nbuilder = { model = \"sonnet\", effort = \"high\" } # why\n",
			role:     "# Q.\n[profiles.q.roles]\n# b\nbuilder = { model = \"sonnet\", effort = \"low\" } # why\nreviewer = { harness = \"agy\", model = \"x\" }\n",
			last:     "# Q.\n[profiles.q.roles]\n# b\n",
			replaced: "# Q.\n[profiles.q.roles]\n# b\nbuilder = { model = \"haiku\" } # why\n",
		},
		{
			name:     "headers",
			text:     "# Q.\n[profiles.q.roles.builder] # b\nmodel = \"sonnet\"\n# e\neffort = \"low\"\n",
			set:      "# Q.\n[profiles.q.roles.builder] # b\nmodel = \"sonnet\"\n# e\neffort = \"high\"\n",
			role:     "# Q.\n[profiles.q.roles.builder] # b\nmodel = \"sonnet\"\n# e\neffort = \"low\"\n\n[profiles.q.roles.reviewer]\nharness = \"agy\"\nmodel = \"x\"\n",
			last:     "# Q.\n[profiles.q.roles]\n",
			replaced: "# Q.\n[profiles.q.roles.builder] # b\nmodel = \"haiku\"\n# e\n",
		},
		{
			name:     "a header above the roles'",
			text:     "[profiles.q.roles]\n\n[profiles.q.roles.builder]\nmodel = \"sonnet\"\n",
			set:      "[profiles.q.roles]\n\n[profiles.q.roles.builder]\nmodel = \"sonnet\"\neffort = \"high\"\n",
			role:     "[profiles.q.roles]\nreviewer = { harness = \"agy\", model = \"x\" }\n\n[profiles.q.roles.builder]\nmodel = \"sonnet\"\n",
			last:     "[profiles.q.roles]\n",
			replaced: "[profiles.q.roles]\n\n[profiles.q.roles.builder]\nmodel = \"haiku\"\n",
		},
		{
			name:     "dotted keys below profiles",
			text:     "[profiles]\nq.roles.builder.model = \"sonnet\"\nr.roles.builder.model = \"opus\"\n",
			set:      "[profiles]\nq.roles.builder.model = \"sonnet\"\nq.roles.builder.effort = \"high\"\nr.roles.builder.model = \"opus\"\n",
			role:     "[profiles]\nq.roles.builder.model = \"sonnet\"\nq.roles.reviewer = { harness = \"agy\", model = \"x\" }\nr.roles.builder.model = \"opus\"\n",
			last:     "^[profiles]\nr.roles.builder.model = \"opus\"\n",
			replaced: "[profiles]\nq.roles.builder.model = \"haiku\"\nr.roles.builder.model = \"opus\"\n",
			removed:  "[profiles]\nr.roles.builder.model = \"opus\"\n",
		},
		{
			name:     "dotted keys in the profile's table",
			text:     "[profiles.q]\nroles.builder.model = \"sonnet\"\n",
			set:      "[profiles.q]\nroles.builder.model = \"sonnet\"\nroles.builder.effort = \"high\"\n",
			role:     "[profiles.q]\nroles.builder.model = \"sonnet\"\nroles.reviewer = { harness = \"agy\", model = \"x\" }\n",
			last:     "[profiles.q]\n",
			replaced: "[profiles.q]\nroles.builder.model = \"haiku\"\n",
		},
		{
			name:     "nested inline tables",
			text:     "[profiles]\nq = { roles = { builder = { model = \"sonnet\" } } } # why\n",
			set:      "[profiles]\nq = { roles = { builder = { model = \"sonnet\", effort = \"high\" } } } # why\n",
			role:     "[profiles]\nq = { roles = { builder = { model = \"sonnet\" }, reviewer = { harness = \"agy\", model = \"x\" } } } # why\n",
			last:     "[profiles]\nq = {} # why\n",
			replaced: "[profiles]\nq = { roles = { builder = { model = \"haiku\" } } } # why\n",
		},
		{
			name:     "an inline table of roles",
			text:     "[profiles]\nq.roles = { builder = { model = \"sonnet\" } }\n",
			set:      "[profiles]\nq.roles = { builder = { model = \"sonnet\", effort = \"high\" } }\n",
			role:     "[profiles]\nq.roles = { builder = { model = \"sonnet\" }, reviewer = { harness = \"agy\", model = \"x\" } }\n",
			last:     "^[profiles]\n",
			replaced: "[profiles]\nq.roles = { builder = { model = \"haiku\" } }\n",
		},
	} {
		for _, step := range []struct {
			name string
			edit edit
			want string
		}{
			{"set a key", edit{Set: set}, tt.set},
			{"add a role", edit{Set: role}, tt.role},
			{"unset the last role", edit{Unset: last}, tt.last},
			{"replace a role", edit{Unset: last, Set: replaced}, tt.replaced},
			{"remove", edit{Remove: true}, tt.removed},
		} {
			for _, eol := range []string{"\n", "\r\n"} {
				t.Run(tt.name+"/"+step.name+strings.TrimSuffix(eol, "\n"), func(t *testing.T) {
					native := func(s string) string { return strings.ReplaceAll(s, "\n", eol) }
					e := setupOwn(t, map[string]string{"config.toml": native(head + tt.text + tail)})
					step.edit.Name = "q"
					res, err := config.EditProfile(ctx, step.edit)
					if err != nil {
						t.Fatal(err)
					}
					if !slices.Equal(res.Files, []string{e.ConfigFile}) || res.Default || len(res.Skipped) > 0 {
						t.Errorf("result = %+v", res)
					}
					want := head + step.want + tail
					if rest, ok := strings.CutPrefix(step.want, "^"); ok {
						want = head + rest + tail + "\n[profiles.q.roles]\n"
					}
					if step.want == "" {
						want = head + strings.TrimPrefix(tail, "\n")
					}
					checkFiles(t, e, map[string]string{"config.toml": native(want)})
					p := mustLoad(t).Config.Profiles["q"]
					if (p == nil) != step.edit.Remove || p != nil && !reflect.DeepEqual(p.Roles, res.Roles) {
						t.Errorf("profile = %+v, result %v", p, res.Roles)
					}
				})
			}
		}
	}
}

// The forms that can only be at the start of a file, above every header.
func TestEditProfileRootForms(t *testing.T) {
	const tail = "\n[identity]\ndisplay_name = \"me\"\n"
	last := overrides{"builder": nil}
	for _, tt := range []struct{ name, text, set, role, last, replaced, removed string }{
		{
			name:     "dotted keys",
			text:     "profiles.q.roles.builder.model = \"sonnet\"\nprofiles.r.roles.builder.model = \"opus\"\n" + tail,
			set:      "profiles.q.roles.builder.model = \"sonnet\"\nprofiles.q.roles.builder.effort = \"high\"\nprofiles.r.roles.builder.model = \"opus\"\n" + tail,
			role:     "profiles.q.roles.builder.model = \"sonnet\"\nprofiles.q.roles.reviewer = { harness = \"agy\" }\nprofiles.r.roles.builder.model = \"opus\"\n" + tail,
			last:     "profiles.r.roles.builder.model = \"opus\"\n" + tail + "\n[profiles.q.roles]\n",
			replaced: "profiles.q.roles.builder.model = \"haiku\"\nprofiles.r.roles.builder.model = \"opus\"\n" + tail,
			removed:  "profiles.r.roles.builder.model = \"opus\"\n" + tail,
		},
		{
			name:     "an inline table of profiles",
			text:     "profiles = { q = { roles = { builder = { model = \"sonnet\" } } }, r = {} } # why\n" + tail,
			set:      "profiles = { q = { roles = { builder = { model = \"sonnet\", effort = \"high\" } } }, r = {} } # why\n" + tail,
			role:     "profiles = { q = { roles = { builder = { model = \"sonnet\" }, reviewer = { harness = \"agy\" } } }, r = {} } # why\n" + tail,
			last:     "profiles = { q = {}, r = {} } # why\n" + tail,
			replaced: "profiles = { q = { roles = { builder = { model = \"haiku\" } } }, r = {} } # why\n" + tail,
			removed:  "profiles = { r = {} } # why\n" + tail,
		},
	} {
		for _, step := range []struct {
			name string
			edit edit
			want string
		}{
			{"set a key", edit{Set: overrides{"builder": {"effort": "high"}}}, tt.set},
			{"add a role", edit{Set: overrides{"reviewer": {"harness": "agy"}}}, tt.role},
			{"unset the last role", edit{Unset: last}, tt.last},
			{"replace a role", edit{Unset: last, Set: overrides{"builder": {"model": "haiku"}}}, tt.replaced},
			{"remove", edit{Remove: true}, tt.removed},
		} {
			t.Run(tt.name+"/"+step.name, func(t *testing.T) {
				e := setup(t, map[string]string{"config.toml": tt.text})
				step.edit.Name = "q"
				if _, err := config.EditProfile(ctx, step.edit); err != nil {
					t.Fatal(err)
				}
				checkFiles(t, e, map[string]string{"config.toml": step.want})
				if p := mustLoad(t).Config.Profiles; (p["q"] == nil) != step.edit.Remove || p["r"] == nil {
					t.Errorf("profiles = %v", p)
				}
			})
		}
	}
}

func TestEditProfileCreate(t *testing.T) {
	roles := overrides{"reviewer": {"harness": "agy"}, "coordinator": {"effort": "medium", "model": "sonnet"}}
	const block = "[profiles.quick.roles]\ncoordinator = { model = \"sonnet\", effort = \"medium\" }\nreviewer = { harness = \"agy\" }\n"
	for _, tt := range []struct {
		name, text string
		set        overrides
		want       string
	}{
		{"empty file", "", roles, block},
		{"after other tables", mainDefault, roles, mainDefault + "\n" + block},
		{"no final newline", "[roles.builder]\ntimeout = \"1h\"", roles, "[roles.builder]\ntimeout = \"1h\"\n\n" + block},
		{"without roles", mainDefault, nil, mainDefault + "\n[profiles.quick.roles]\n"},
		{
			"profiles in an inline table", "profiles = { a = {} }\n", roles,
			"profiles = { a = {}, quick = { roles = { coordinator = { model = \"sonnet\", effort = \"medium\" }, reviewer = { harness = \"agy\" } } } }\n",
		},
		{"without roles in an inline table", "profiles = { a = {} }\n", nil, "profiles = { a = {}, quick = { roles = {} } }\n"},
		{"the default profile that's missing", "[roles]\nprofile = \"quick\"\n", overrides{"coordinator": {"harness": "claude-code"}},
			"[roles]\nprofile = \"quick\"\n\n[profiles.quick.roles]\ncoordinator = { harness = \"claude-code\" }\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			other := "[profiles.other.roles]\nbuilder = { model = \"haiku\" }\n"
			e := setup(t, map[string]string{"config.toml": tt.text, "config.d/other.toml": other})
			if strings.Contains(tt.text, "profile = ") {
				testutil.NoProfile(t, e)
			}
			res, err := config.EditProfile(ctx, edit{Name: "quick", Create: true, Set: tt.set})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(res.Files, []string{e.ConfigFile}) || res.Default != strings.Contains(tt.text, `"quick"`) || len(res.Roles) != len(tt.set) {
				t.Errorf("result = %+v", res)
			}
			checkFiles(t, e, map[string]string{"config.toml": tt.want, "config.d/other.toml": other})
		})
	}

	e := setup(t, nil)
	testutil.Unsetenv(t, "MH_CONFIG")
	if err := os.RemoveAll(filepath.Dir(e.ConfigFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := config.EditProfile(ctx, edit{Name: "quick", Create: true, Set: roles}); err != nil {
		t.Fatal(err)
	}
	checkFiles(t, e, map[string]string{"config.toml": block})
}

func TestEditProfileFiles(t *testing.T) {
	files := map[string]string{
		"config.toml":     mainDefault,
		"config.d/a.toml": "[profiles.q.roles]\nbuilder = { model = \"sonnet\", effort = \"low\" }\n",
		"config.d/b.toml": "[profiles.q.roles]\nbuilder = { model = \"haiku\" }\nexplorer = { model = \"haiku\" }\n",
		"config.d/c.toml": "[profiles.q]\n",
	}
	for _, tt := range []struct {
		name    string
		edit    edit
		want    map[string]string // the files that change
		skipped []string
	}{
		{name: "a key that two files set", edit: edit{Set: overrides{"builder": {"model": "opus"}}},
			want: map[string]string{"config.d/b.toml": "[profiles.q.roles]\nbuilder = { model = \"opus\" }\nexplorer = { model = \"haiku\" }\n"}},
		{name: "a key that only an earlier file sets", edit: edit{Set: overrides{"builder": {"effort": "high"}}},
			want: map[string]string{"config.d/a.toml": "[profiles.q.roles]\nbuilder = { model = \"sonnet\", effort = \"high\" }\n"}},
		{name: "a new key of a role", edit: edit{Set: overrides{"builder": {"run_as": "process"}}},
			want: map[string]string{"config.d/b.toml": "[profiles.q.roles]\nbuilder = { model = \"haiku\", run_as = \"process\" }\nexplorer = { model = \"haiku\" }\n"}},
		{name: "a new role", edit: edit{Set: overrides{"reviewer": {"harness": "agy"}}},
			want: map[string]string{"config.d/c.toml": "[profiles.q]\n\n[profiles.q.roles]\nreviewer = { harness = \"agy\" }\n"}},
		{name: "unset a key", edit: edit{Unset: overrides{"builder": {"model": "", "harness": ""}, "reviewer": {}}},
			want: map[string]string{
				"config.d/a.toml": "[profiles.q.roles]\nbuilder = { effort = \"low\" }\n",
				"config.d/b.toml": "[profiles.q.roles]\nexplorer = { model = \"haiku\" }\n",
			}, skipped: []string{"builder.harness", "reviewer"}},
		{name: "unset a role", edit: edit{Unset: overrides{"builder": nil}},
			want: map[string]string{"config.d/a.toml": "", "config.d/b.toml": "[profiles.q.roles]\nexplorer = { model = \"haiku\" }\n"}},
		{name: "unset a role and set a key it had", edit: edit{Unset: overrides{"builder": nil}, Set: overrides{"builder": {"model": "haiku"}}},
			want: map[string]string{"config.d/a.toml": ""}},
		{name: "the same values", edit: edit{Set: overrides{"builder": {"model": "haiku", "effort": "low"}}}},
		{name: "nothing to unset", edit: edit{Unset: overrides{"reviewer": {"model": ""}}}, skipped: []string{"reviewer.model"}},
		{name: "unknown names to unset", edit: edit{Unset: overrides{"bulder": nil, "a b": {"model": ""}, "builder": {"modeell": "", "harness": ""}, "explorer": {"model": ""}}},
			want:    map[string]string{"config.d/b.toml": "[profiles.q.roles]\nbuilder = { model = \"haiku\" }\n"},
			skipped: []string{"builder.harness", "builder.modeell", `"a b".model`, "bulder"}},
		{name: "remove", edit: edit{Remove: true}, want: map[string]string{"config.d/a.toml": "", "config.d/b.toml": "", "config.d/c.toml": ""}},
		{name: "remove, whatever is in Set and Unset", edit: edit{Remove: true, Set: overrides{"bulder": {"x": "y"}}, Unset: overrides{"reviewer": nil}},
			want: map[string]string{"config.d/a.toml": "", "config.d/b.toml": "", "config.d/c.toml": ""}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := setupOwn(t, files)
			tt.edit.Name = "q"
			res, err := config.EditProfile(ctx, tt.edit)
			if err != nil {
				t.Fatal(err)
			}
			var changed []string
			for _, name := range slices.Sorted(maps.Keys(tt.want)) {
				changed = append(changed, filepath.Join(filepath.Dir(e.ConfigFile), name))
			}
			if !slices.Equal(res.Files, changed) || !slices.Equal(res.Skipped, tt.skipped) {
				t.Errorf("result = %+v", res)
			}
			want := maps.Clone(files)
			maps.Copy(want, tt.want)
			checkFiles(t, e, want)
		})
	}

	// The last file that defines it keeps the profile.
	e := setup(t, map[string]string{
		"config.toml":     "[profiles.q.roles.builder]\nmodel = \"sonnet\"\n",
		"config.d/a.toml": "[profiles.q.roles.builder]\neffort = \"low\"\n",
	})
	res, err := config.EditProfile(ctx, edit{Name: "q", Unset: overrides{"builder": {"model": "", "effort": ""}}})
	if err != nil || len(res.Files) != 2 || res.Files[0] != e.ConfigFile || len(res.Roles) > 0 {
		t.Errorf("%+v, %v", res, err)
	}
	checkFiles(t, e, map[string]string{"config.toml": "", "config.d/a.toml": "[profiles.q.roles]\n"})
}

func TestEditProfileRefuses(t *testing.T) {
	const q = "[profiles.q.roles]\nbuilder = { model = \"sonnet\" }\n"
	files := map[string]string{"config.toml": mainDefault, "config.d/q.toml": q}
	const nothing = " (nothing was changed)"
	for _, tt := range []struct {
		name  string
		files map[string]string // files by default
		edit  edit
		want  string // $CONFIG is the config folder
	}{
		{name: "existing name", edit: edit{Name: "q", Create: true, Set: overrides{"builder": {"model": "opus"}}},
			want: `profile "q" already exists, in $CONFIG/config.d/q.toml; change it with mh profile set` + nothing},
		{name: "bad name", edit: edit{Name: "a.b", Create: true}, want: `invalid profile name "a.b"; use letters, digits, '-' and '_'` + nothing},
		{name: "no name", edit: edit{Create: true}, want: `invalid profile name ""; use letters, digits, '-' and '_'` + nothing},
		{name: "unknown name", edit: edit{Name: "x", Set: overrides{"builder": {"model": "opus"}}}, want: `no profile named "x"; want one of main, q` + nothing},
		{name: "remove an unknown one", edit: edit{Name: "x", Remove: true}, want: `no profile named "x"; want one of main, q` + nothing},
		{name: "remove the default one", edit: edit{Name: "main", Remove: true},
			want: "main is the default profile; make another one the default first, with mh profile default <name>" + nothing},
		{name: "remove a type's one", files: map[string]string{"config.toml": mainDefault + "[types.development]\nprofile = \"q\"\n", "config.d/q.toml": q},
			edit: edit{Name: "q", Remove: true},
			want: "q is the profile for new tasks in types.development.profile; change that first, with mh config set types.development.profile <name>" + nothing},
		{name: "bad key to set", edit: edit{Name: "q", Set: overrides{"builder": {"timeout": "1h"}}}, want: "roles.builder.timeout: can't be overridden"},
		{name: "unset that leaves another bad key", files: map[string]string{"config.toml": "[profiles.q.roles]\nbuilder = { modeell = \"opus\", efort = \"low\" }\n"},
			edit: edit{Name: "q", Unset: overrides{"builder": {"modeell": ""}}}, want: "profiles.q.roles.builder.efort"},
		{name: "invalid result", edit: edit{Name: "q", Set: overrides{"reviewer": {"harness": "nope"}}},
			want: "with this change, the config is invalid" + nothing + ":\nprofiles.q.roles.reviewer.harness"},
		{name: "invalid in the second of two files", edit: edit{Name: "main", Unset: overrides{"coordinator": {"harness": ""}}},
			files: map[string]string{"config.toml": mainDefault, "config.d/m.toml": "[profiles.main.roles]\ncoordinator = { harness = \"claude-code\" }\n"},
			want:  "profiles.main.roles.coordinator.harness"},
		{name: "invalid TOML", files: map[string]string{"config.toml": "[broken"}, edit: edit{Name: "q", Create: true}, want: "$CONFIG/config.toml: toml"},
		{name: "a value it can't replace", files: map[string]string{"config.toml": "[profiles.q.roles.builder]\nmodel = '''\nx'''\n"},
			edit: edit{Name: "q", Set: overrides{"builder": {"model": "opus"}}},
			want: "can't change profile q in $CONFIG/config.toml: the value of profiles.q.roles.builder.model spans several lines; use mh config edit" + nothing},
		{name: "the same in config.d", files: map[string]string{"config.d/q.toml": "[profiles.q.roles.builder]\nmodel = '''\nx'''\n"},
			edit: edit{Name: "q", Set: overrides{"builder": {"model": "opus"}}}, want: "spans several lines; edit it by hand" + nothing},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.files == nil {
				tt.files = files
			}
			e := setupOwn(t, tt.files)
			before := readConfig(t, e)
			res, err := config.EditProfile(ctx, tt.edit)
			want := strings.ReplaceAll(tt.want, "$CONFIG", filepath.Dir(e.ConfigFile))
			if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), strings.TrimSpace(nothing)) {
				t.Errorf("error = %v, want %q", err, want)
			}
			if !reflect.DeepEqual(res, config.ProfileResult{}) {
				t.Errorf("result = %+v", res)
			}
			checkFiles(t, e, before)
		})
	}
}

func TestEditProfileRepairs(t *testing.T) {
	const (
		harness = "[profiles.q.roles]\nbuilder = { model = \"opus\" }\nreviewer = { harness = \"nope\" }\n"
		key     = "[profiles.q.roles.builder]\nmodeell = \"opus\"\neffort = \"low\"\n"
		role    = "[profiles.q.roles]\nbulder = { model = \"opus\" }\nreviewer = { harness = \"agy\" }\n"
		only    = "[profiles.q.roles.bulder]\nmodel = \"opus\"\n"
	)
	for _, tt := range []struct {
		name, text, broken string // broken is the key that the error is about
		edit               edit
		want               string
	}{
		{"set", harness, "reviewer.harness", edit{Set: overrides{"reviewer": {"harness": "agy"}}}, strings.Replace(harness, "nope", "agy", 1)},
		{"unset", harness, "reviewer.harness", edit{Unset: overrides{"reviewer": {"harness": ""}}}, "[profiles.q.roles]\nbuilder = { model = \"opus\" }\n"},
		{"remove", harness, "reviewer.harness", edit{Remove: true}, ""},
		{"misspelled key", key, "builder.modeell", edit{Unset: overrides{"builder": {"modeell": ""}}}, "[profiles.q.roles.builder]\neffort = \"low\"\n"},
		{"misspelled key, replaced", key, "builder.modeell", edit{Unset: overrides{"builder": {"modeell": ""}}, Set: overrides{"builder": {"model": "opus"}}},
			"[profiles.q.roles.builder]\neffort = \"low\"\nmodel = \"opus\"\n"},
		{"unknown role", role, "bulder", edit{Unset: overrides{"bulder": nil}}, "[profiles.q.roles]\nreviewer = { harness = \"agy\" }\n"},
		{"key of an unknown role", role, "bulder", edit{Unset: overrides{"bulder": {"model": ""}}}, "[profiles.q.roles]\nreviewer = { harness = \"agy\" }\n"},
		{"only an unknown role", only, "bulder", edit{Unset: overrides{"bulder": nil}}, "[profiles.q.roles]\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := setup(t, map[string]string{"config.toml": tt.text})
			loadErr(t, "profiles.q.roles."+tt.broken)
			tt.edit.Name = "q"
			res, err := config.EditProfile(ctx, tt.edit)
			if err != nil || len(res.Skipped) > 0 {
				t.Fatalf("%+v, %v", res, err)
			}
			checkFiles(t, e, map[string]string{"config.toml": tt.want})
			mustLoad(t)
		})
	}
}

func TestEditProfileWarnings(t *testing.T) {
	setupOwn(t, map[string]string{"config.toml": mainDefault + "\n[profiles.q]\nnote = \"x\"\n"})
	t.Setenv("MH_SET", "profiles.q.roles.builder.model=haiku; profiles.main.roles.builder.model=haiku; broken")
	res, err := config.EditProfile(ctx, edit{Name: "q", Set: overrides{"builder": {"model": "opus"}}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range res.Warnings {
		got = append(got, w.Text)
	}
	if len(got) != 2 || !strings.Contains(got[0], "unknown key profiles.q.note") ||
		got[1] != "MH_SET also sets profiles.q.roles.builder.model and overrides the config files" {
		t.Errorf("warnings = %q", got)
	}
	if res.Roles["builder"]["model"] != "opus" {
		t.Errorf("roles = %v, want the files' values", res.Roles)
	}
}

func TestEditProfileWriteFails(t *testing.T) {
	// There's no room in a file name for the temporary file next to it.
	long := "config.d/" + strings.Repeat("x", 245) + ".toml"
	const q = "[profiles.q.roles]\nbuilder = { model = \"sonnet\" }\n"

	e := setup(t, map[string]string{"config.toml": q, long: q})
	_, err := config.EditProfile(ctx, edit{Name: "q", Remove: true})
	if err == nil || !strings.HasSuffix(err.Error(), "(already changed: "+e.ConfigFile+")") {
		t.Errorf("the second file: %v", err)
	}
	checkFiles(t, e, map[string]string{"config.toml": "", long: q})

	e = setup(t, map[string]string{long: q})
	before := readConfig(t, e)
	if _, err = config.EditProfile(ctx, edit{Name: "q", Remove: true}); err == nil || !strings.HasSuffix(err.Error(), "(nothing was changed)") {
		t.Errorf("the only file: %v", err)
	}
	checkFiles(t, e, before)
}

// moveRoles makes a new profile the default one, with the keys of [roles.<role>] in it.
func moveRoles(set overrides) edit {
	return edit{Name: "default", Create: true, Default: true, MoveRoleKeys: true, Set: set}
}

func TestEditProfileDefault(t *testing.T) {
	const (
		roles   = "[profiles.default.roles]\ncoordinator = { harness = \"claude-code\" }\n"
		role    = "[profiles.q.roles]\ncoordinator = { harness = \"claude-code\" }\n"
		profile = "[roles]\nprofile = \"default\"\n"
	)
	set := overrides{"coordinator": {"harness": "claude-code"}}
	for _, tt := range []struct {
		name  string
		files map[string]string
		edit  edit
		want  map[string]string // the files that change
	}{
		{name: "an empty config.toml", edit: moveRoles(overrides{"coordinator": {"harness": "claude-code"}, "reviewer": {"model": "x", "harness": "agy"}}),
			want: map[string]string{"config.toml": profile + "\n" + roles + "reviewer = { harness = \"agy\", model = \"x\" }\n"}},
		{name: "keys that move", edit: moveRoles(set),
			files: map[string]string{"config.toml": "# Mine.\n[roles]\n# b\nbuilder = { model = \"opus\", timeout = \"1h\" }\n\n" +
				"# c\n[roles.coordinator]\nmodel = \"opus\"\neffort = \"low\"\n\n[roles.reviewer]\nharness = \"agy\"\nrun_as = \"process\"\npermissions = \"skip\"\ntimeout = \"2h\" # long\n\n" +
				"[identity]\ndisplay_name = \"me\"\n"},
			want: map[string]string{"config.toml": "# Mine.\n[roles]\n# b\nbuilder = { timeout = \"1h\" }\nprofile = \"default\"\n\n" +
				"[roles.reviewer]\ntimeout = \"2h\" # long\n\n[identity]\ndisplay_name = \"me\"\n\n" + roles}},
		{name: "keys in config.d", edit: moveRoles(set),
			files: map[string]string{
				"config.toml":     "[roles.builder]\nmodel = \"opus\"\n",
				"config.d/a.toml": "[roles.builder]\nmodel = \"haiku\"\ntimeout = \"1h\"\n",
				"config.d/b.toml": "[identity]\ndisplay_name = \"me\"\n\n[roles]\nexplorer = { model = \"haiku\" }\n",
				"config.d/c.toml": "[roles.reviewer]\ntimeout = \"1h\"\n",
			},
			want: map[string]string{
				"config.toml":     profile + "\n" + roles,
				"config.d/a.toml": "[roles.builder]\ntimeout = \"1h\"\n",
				"config.d/b.toml": "[identity]\ndisplay_name = \"me\"\n",
			}},
		{name: "roles in inline tables and dotted keys", edit: moveRoles(set),
			files: map[string]string{
				"config.toml":     "roles.builder.model = \"opus\"\nroles.builder.timeout = \"1h\"\n",
				"config.d/a.toml": "roles = { builder = { model = \"haiku\" } }\n",
				"config.d/b.toml": "roles = { builder = { model = \"haiku\" }, explorer = { timeout = \"1h\" } }\n",
				"config.d/c.toml": "[roles]\n\n[roles.builder]\nmodel = \"haiku\"\n",
			},
			want: map[string]string{
				"config.toml":     "roles.builder.timeout = \"1h\"\nroles.profile = \"default\"\n\n" + roles,
				"config.d/a.toml": "",
				"config.d/b.toml": "roles = { explorer = { timeout = \"1h\" } }\n",
				"config.d/c.toml": "",
			}},
		{name: "roles.profile in config.d", edit: moveRoles(set),
			files: map[string]string{"config.toml": "[roles]\nprofile = \"old\"\n", "config.d/a.toml": "[roles]\nprofile = \"\" # none\n"},
			want:  map[string]string{"config.toml": "[roles]\nprofile = \"old\"\n\n" + roles, "config.d/a.toml": "[roles]\nprofile = \"default\" # none\n"}},
		{name: "profiles in an inline table", edit: moveRoles(set),
			files: map[string]string{"config.toml": "profiles = { a = {} }\n"},
			want: map[string]string{"config.toml": "profiles = { a = {}, default = { roles = { coordinator = { harness = \"claude-code\" } } } }\n\n" +
				profile}},
		{name: "an existing profile", edit: edit{Name: "q", Default: true},
			files: map[string]string{"config.toml": mainDefault, "config.d/q.toml": role},
			want:  map[string]string{"config.toml": strings.Replace(mainDefault, `"main"`, `"q"`, 1)}},
		{name: "already the default", edit: edit{Name: "main", Default: true, MoveRoleKeys: true}, files: map[string]string{"config.toml": mainDefault}},
		{name: "already the default, in another form", edit: edit{Name: "main", Default: true},
			files: map[string]string{"config.toml": strings.Replace(mainDefault, `"main"`, "'main'", 1)}},
		{name: "already the default, on several lines", edit: edit{Name: "main", Default: true},
			files: map[string]string{"config.toml": strings.Replace(mainDefault, `"main"`, "'''\nmain'''", 1)}},
		{name: "a default profile that keys are left beside", edit: edit{Name: "main", MoveRoleKeys: true},
			files: map[string]string{"config.toml": mainDefault, "config.d/a.toml": "[roles.builder]\nmodel = \"haiku\"\n"},
			want:  map[string]string{"config.d/a.toml": ""}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := setupOwn(t, tt.files)
			res, err := config.EditProfile(ctx, tt.edit)
			if err != nil {
				t.Fatal(err)
			}
			checkResult(t, e, res, tt.want)
			if !res.Default || len(res.Skipped) > 0 {
				t.Errorf("result = %+v", res)
			}
			want := map[string]string{}
			maps.Copy(want, tt.files)
			maps.Copy(want, tt.want)
			checkFiles(t, e, want)
			if name, _ := mustLoad(t).DefaultProfile(); name != tt.edit.Name {
				t.Errorf("default profile %q", name)
			}
		})
	}
}

// checkResult checks the files that EditProfile says it changed, and their texts.
func checkResult(t *testing.T, e *testutil.Environment, res config.ProfileResult, want map[string]string) {
	t.Helper()
	var files []string
	texts := map[string]string{}
	add := func(name string) {
		f := filepath.Join(filepath.Dir(e.ConfigFile), name)
		files, texts[f] = append(files, f), want[name]
	}
	if _, ok := want["config.toml"]; ok {
		add("config.toml")
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if name != "config.toml" {
			add(name)
		}
	}
	if !slices.Equal(res.Files, files) || !maps.Equal(res.Texts, texts) {
		t.Errorf("files %q with %q\nwant %q with %q", res.Files, res.Texts, files, texts)
	}
}

// A file that only loses keys of [roles.<role>] doesn't get the profile that's
// left without roles in another one.
func TestEditProfileKeepsItsFile(t *testing.T) {
	e := setupOwn(t, map[string]string{
		"config.toml":     mainDefault + "\n[profiles.q.roles]\nbuilder = { model = \"haiku\" }\n",
		"config.d/a.toml": "[roles.builder]\nmodel = \"haiku\"\n",
	})
	if _, err := config.EditProfile(ctx, edit{Name: "q", Unset: overrides{"builder": nil}, MoveRoleKeys: true}); err != nil {
		t.Fatal(err)
	}
	checkFiles(t, e, map[string]string{"config.toml": mainDefault + "\n[profiles.q.roles]\n", "config.d/a.toml": ""})
}

func TestEditProfileDefaultRefuses(t *testing.T) {
	files := map[string]string{
		"config.toml":     "[roles.coordinator]\nmodel = \"opus\"\n",
		"config.d/a.toml": "[roles.builder]\nmodel = \"haiku\"\n",
	}
	set := overrides{"coordinator": {"harness": "claude-code"}}
	const invalid = "with this change, the config is invalid (nothing was changed):\n"
	for _, tt := range []struct {
		name  string
		files map[string]string // files by default
		edit  edit
		want  string // $CONFIG is the config folder
	}{
		{name: "keys that stay", edit: edit{Name: "default", Create: true, Default: true, Set: set},
			want: invalid + "roles.coordinator.model (from $CONFIG/config.toml): is set in profiles now"},
		{name: "no coordinator's harness", edit: moveRoles(overrides{"builder": {"model": "haiku"}}),
			want: invalid + "profiles.default.roles.coordinator.harness (from $CONFIG/config.toml): must be set"},
		{name: "a harness that doesn't exist", edit: moveRoles(overrides{"coordinator": {"harness": "nope"}}),
			want: invalid + "profiles.default.roles.coordinator.harness (from $CONFIG/config.toml): "},
		{name: "a value that spans lines", edit: moveRoles(set),
			files: map[string]string{"config.toml": files["config.toml"], "config.d/a.toml": "[roles]\nprofile = '''\n'''\n"},
			want:  "can't change profile default in $CONFIG/config.d/a.toml: the value of roles.profile spans several lines; edit it by hand (nothing was changed)"},
		{name: "texts that aren't on disk", edit: edit{Name: "default", Create: true, Default: true, Set: set, Replace: map[string]string{"/x": ""}},
			want: "a profile can't be written on top of texts that aren't in the config files (nothing was changed)"},
		{name: "no texts, but Replace", edit: edit{Name: "default", Create: true, Default: true, Set: set, Replace: map[string]string{}},
			want: "a profile can't be written on top of texts that aren't in the config files (nothing was changed)"},
		{name: "a text for another file", edit: edit{Name: "default", Create: true, Set: set, DryRun: true, Replace: map[string]string{"/x": ""}},
			want: "/x isn't a config file mh reads (nothing was changed)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.files == nil {
				tt.files = files
			}
			e := setupOwn(t, tt.files)
			res, err := config.EditProfile(ctx, tt.edit)
			if want := strings.ReplaceAll(tt.want, "$CONFIG", filepath.Dir(e.ConfigFile)); err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("error = %v, want %q", err, want)
			}
			if !reflect.DeepEqual(res, config.ProfileResult{}) {
				t.Errorf("result = %+v", res)
			}
			checkFiles(t, e, tt.files)
		})
	}
}

func TestEditProfileDryRun(t *testing.T) {
	files := map[string]string{
		"config.toml":     "[roles.builder]\nmodel = \"opus\"\n",
		"config.d/a.toml": "[roles.builder]\nmodel = \"haiku\"\n",
	}
	const added = "[roles]\nprofile = \"default\"\n\n[profiles.default.roles]\ncoordinator = { harness = \"claude-code\" }\n"
	e := setupOwn(t, files)
	dry := moveRoles(overrides{"coordinator": {"harness": "claude-code"}})
	dry.DryRun = true
	res, err := config.EditProfile(ctx, dry)
	if err != nil {
		t.Fatal(err)
	}
	checkResult(t, e, res, map[string]string{"config.toml": added, "config.d/a.toml": ""})
	if !res.Default || res.Roles["coordinator"]["harness"] != "claude-code" {
		t.Errorf("result = %+v", res)
	}
	checkFiles(t, e, files)

	// On top of a config.toml that isn't written yet, also if $MH_CONFIG names it,
	// and of another text that the edit doesn't change but that has to be valid with it.
	const identity = "[identity]\ndisplay_name = \"me\"\n"
	e = setupOwn(t, nil)
	t.Setenv("MH_CONFIG", e.ConfigFile)
	if err := os.Remove(e.ConfigFile); err != nil {
		t.Fatal(err)
	}
	more := filepath.Join(filepath.Dir(e.ConfigFile), "config.d", "a.toml")
	dry.Replace = map[string]string{e.ConfigFile: identity, more: "[models]\nbig = \"opus\"\n"}
	dry.Set["builder"] = map[string]string{"model": "big"}
	if res, err = config.EditProfile(ctx, dry); err != nil {
		t.Fatal(err)
	}
	checkResult(t, e, res, map[string]string{"config.toml": identity + "\n" + added + "builder = { model = \"big\" }\n"})
	checkFiles(t, e, nil)

	dry.Replace[more] = "[models]\nbig = 3\n"
	if _, err = config.EditProfile(ctx, dry); err == nil || !strings.Contains(err.Error(), more) {
		t.Errorf("an invalid text: %v", err)
	}
	dry.Replace = nil
	if _, err = config.EditProfile(ctx, dry); err == nil || !strings.Contains(err.Error(), "MH_CONFIG") {
		t.Errorf("a missing $MH_CONFIG file: %v", err)
	}
}

func TestEditProfileDefaultWarnings(t *testing.T) {
	setupOwn(t, map[string]string{"config.toml": mainDefault + "\n[profiles.q.roles]\ncoordinator = { harness = \"claude-code\" }\n"})
	t.Setenv("MH_SET", "roles.profile=main")
	for _, tt := range []struct {
		edit edit
		want int
	}{{edit{Name: "q"}, 0}, {edit{Name: "q", Default: true}, 1}} {
		res, err := config.EditProfile(ctx, tt.edit)
		if err != nil || len(res.Warnings) != tt.want {
			t.Fatalf("%+v, %v", res, err)
		}
		if tt.want > 0 && res.Warnings[0].Text != "MH_SET also sets roles.profile and overrides the config files" {
			t.Errorf("warning = %q", res.Warnings[0].Text)
		}
	}
}
