package config_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
)

func TestSetInInlineTable(t *testing.T) {
	const text = `# mine
[models]
local = { id = "p/m", needs = ["llama"] } # why

[profiles.quick.roles]
reviewer = { harness = "agy" }

[services.llama]
check = "true"
`
	e := setup(t, map[string]string{"config.toml": text})
	want := text
	for _, tt := range []struct{ key, value, old, new string }{
		{"models.local.id", "p/n", `"p/m"`, `"p/n"`},
		{"models.local.needs", "[]", `["llama"]`, "[]"},
		{"profiles.quick.roles.reviewer.effort", "high", `"agy" }`, `"agy", effort = "high" }`},
	} {
		path, err := config.SplitKey(tt.key)
		if err != nil {
			t.Fatal(err)
		}
		want = strings.Replace(want, tt.old, tt.new, 1)
		res, err := config.Set(context.Background(), path, tt.value, "")
		if err != nil || !res.Changed {
			t.Errorf("%s: %+v, %v", tt.key, res, err)
		}
		if got, err := os.ReadFile(e.ConfigFile); err != nil || string(got) != want {
			t.Errorf("%s: %v, got\n%s\nwant\n%s", tt.key, err, got, want)
		}
	}

	_, err := config.Set(context.Background(), []string{"models", "local"}, "x", "")
	if err == nil || !strings.Contains(err.Error(), "models.local is an inline table; use mh config edit (nothing was changed)") {
		t.Errorf("the whole table: %v", err)
	}
	if got, err := os.ReadFile(e.ConfigFile); err != nil || string(got) != want {
		t.Errorf("after a refusal: %v, got\n%s", err, got)
	}
}
