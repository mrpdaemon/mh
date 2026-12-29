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

// readConfig returns the config files' texts, named as in setup.
func readConfig(t *testing.T, e *testutil.Environment) map[string]string {
	t.Helper()
	dir := filepath.Dir(e.ConfigFile)
	more, err := filepath.Glob(filepath.Join(dir, "config.d", "*"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range append(more, e.ConfigFile) {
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
					e := setup(t, map[string]string{"config.toml": native(head + tt.text + tail)})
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
			e := setup(t, files)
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
			e := setup(t, tt.files)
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
	setup(t, map[string]string{"config.toml": mainDefault + "\n[profiles.q]\nnote = \"x\"\n"})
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
