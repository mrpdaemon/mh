package testutil_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestProfile(t *testing.T) {
	e := testutil.Env(t)
	check := func(what, profile string, coordinator, builder, reviewer config.Role) {
		t.Helper()
		l, err := config.Load(context.Background(), config.Options{})
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		c := l.Config
		if name, _ := l.DefaultProfile(); name != profile {
			t.Errorf("%s: default profile %q, want %q", what, name, profile)
		}
		for role, want := range map[string]config.Role{"coordinator": coordinator, "builder": builder, "explorer": builder, "reviewer": reviewer} {
			got := c.Role(role)
			got.Timeout = ""
			if got.Model = c.ResolveModel(got.Model); got != want {
				t.Errorf("%s: %s %+v, want %+v", what, role, got, want)
			}
		}
	}
	claude, agy := config.Role{Harness: "claude-code", Model: "opus", Effort: "high"}, config.Role{Harness: "agy", Effort: "high"}
	check("by default", testutil.ProfileName, claude, config.Role{Model: "opus"}, agy)

	testutil.SetProfile(t, e, "coordinator.harness=agy", "reviewer.effort=low")
	check("another harness", testutil.ProfileName, config.Role{Harness: "agy", Effort: "high"}, config.Role{}, config.Role{Harness: "agy", Effort: "low"})
	testutil.SetProfile(t, e, "models.strongest=sonnet", "coordinator.harness=claude-code", "coordinator.model=strongest", "builder.model=haiku", "explorer.model=haiku")
	check("back again", testutil.ProfileName, config.Role{Harness: "claude-code", Model: "sonnet", Effort: "high"}, config.Role{Model: "haiku"}, config.Role{Harness: "agy", Effort: "low"})

	testutil.NoProfile(t, e)
	if _, err := os.Stat(filepath.Dir(testutil.ProfileFile(e))); !os.IsNotExist(err) {
		t.Errorf("config.d is left: %v", err)
	}
	testutil.NoProfile(t, e)
	testutil.SetProfile(t, e)
	check("from the start", testutil.ProfileName, claude, config.Role{Model: "opus"}, agy)
}
