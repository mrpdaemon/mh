package config_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
)

const quickProfile = "[profiles.quick.roles]\nbuilder = { effort = \"low\" }\n"

func TestTypeProfiles(t *testing.T) {
	setup(t, map[string]string{"config.toml": quickProfile + "[types.survey]\nprofile = \"quick\"\n"})
	loadErr(t, "types.survey") // not registered yet
	survey := tasktypetest.Register(t)
	c := mustLoad(t).Config
	if d, s := c.TypeProfile(tasktype.Development), c.TypeProfile(survey); d != "" || s != "quick" {
		t.Errorf("development %q, survey %q", d, s)
	}
	c = mustLoad(t, "types.development.profile=quick", "types.survey.profile=").Config
	if d, s := c.TypeProfile(tasktype.Development), c.TypeProfile(survey); d != "quick" || s != "" {
		t.Errorf("with --set: development %q, survey %q", d, s)
	}
}

func TestTypeErrors(t *testing.T) {
	for _, tt := range []struct {
		name, more string // more is config.d/more.toml
		sets       []string
		survey     bool // register it
		want       []string
	}{
		{name: "unknown type", more: "[types.audit]\nprofile = \"quick\"\n",
			want: []string{`types.audit (from $CONFIG/config.d/more.toml): unknown type of task "audit"; the types are: development, review`}},
		{name: "without keys", more: "[types.audit]\n",
			want: []string{`types.audit (from $CONFIG/config.d/more.toml): unknown type of task "audit"; the types are: development, review`}},
		{name: "from --set, with another type", sets: []string{"types.audit.profile=nope"}, survey: true,
			want: []string{`types.audit (from --set): unknown type of task "audit"; the types are: development, review, survey`}},
		{name: "unknown profile", more: "[types.development]\nprofile = \"nope\"\n",
			want: []string{`types.development.profile (from $CONFIG/config.d/more.toml): no profile named "nope"; want one of quick, test`}},
		{name: "of another type", more: "[types.survey]\nprofile = \"nope\"\n[types.development]\nprofile = \"quick\"\n", survey: true,
			want: []string{`types.survey.profile (from $CONFIG/config.d/more.toml): no profile named "nope"; want one of quick, test`}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := setup(t, map[string]string{"config.toml": quickProfile, "config.d/more.toml": tt.more})
			if tt.survey {
				tasktypetest.Register(t)
			}
			got, _ := errorLines(t, filepath.Dir(e.ConfigFile), tt.sets...)
			if !slices.Equal(got, tt.want) {
				t.Errorf("errors = %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestTypeUnknownKey(t *testing.T) {
	setup(t, map[string]string{"config.toml": "[types.development]\nprofil = \"quick\"\n"})
	if l := mustLoad(t); !hasWarning(l, "unknown key types.development.profil") {
		t.Errorf("warnings = %v", l.Warnings)
	}
}

// MH_SET doesn't keep a profile from being removed, as with the default one.
func TestRemoveTypeProfile(t *testing.T) {
	e := setup(t, map[string]string{"config.toml": quickProfile})
	tasktypetest.Register(t)
	for _, name := range []string{"survey", "development"} {
		if _, err := config.Set(ctx, []string{"types", name, "profile"}, "quick", ""); err != nil {
			t.Fatal(err)
		}
	}
	_, err := config.EditProfile(ctx, edit{Name: "quick", Remove: true})
	if want := "quick is the profile for new tasks in types.development.profile, types.survey.profile; change that first, " +
		"with mh config set types.development.profile <name> (nothing was changed)"; err == nil || err.Error() != want {
		t.Errorf("error = %v, want %s", err, want)
	}
	if err := os.WriteFile(e.ConfigFile, []byte(quickProfile), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MH_SET", "types.development.profile=quick")
	if _, err := config.EditProfile(ctx, edit{Name: "quick", Remove: true}); err != nil {
		t.Error(err)
	}
}
