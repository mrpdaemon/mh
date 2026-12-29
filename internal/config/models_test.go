package config_test

import (
	"slices"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
)

func TestModelLists(t *testing.T) {
	setup(t, nil)
	l := mustLoad(t)
	for _, name := range []string{"agy", "claude-code", "fake", "fx", "pi"} {
		if l.Config.Harnesses[name].Models == nil {
			t.Errorf("%s has no models table", name)
		}
	}

	// A list replaces a command, whose format is still there.
	l = mustLoad(t, "harnesses.pi.models.argv=[]", `harnesses.pi.models.list=["a/b"]`)
	if m := l.Config.Harnesses["pi"].Models; len(m.Argv) != 0 || !slices.Equal(m.List, []string{"a/b"}) || m.Format != config.FormatTable || len(m.Efforts) == 0 {
		t.Errorf("pi's models: %+v", m)
	}
	// Inline JSON isn't a placeholder.
	mustLoad(t, `harnesses.agy.models.argv=["agy", '{"a":1}']`)
}

func TestModelListWithoutHeadless(t *testing.T) {
	setup(t, nil)
	t.Cleanup(config.RegisterInteractive("other", config.InteractiveHarness{Command: "other"}))
	mustLoad(t, `harnesses.other.models.list=["m"]`)
	loadErr(t, "harnesses.other.models.format", `harnesses.other.models.argv=["other", "models"]`)
}

func TestEffortSuffixes(t *testing.T) {
	setup(t, nil)
	if got := mustLoad(t).Config.Harnesses["agy"].Models.EffortSuffixes; !slices.Contains(got, "high") {
		t.Errorf("agy's effort suffixes: %v", got)
	}
	const key, wrong = "harnesses.agy.models.effort_suffixes", " (from --set): must not have an empty entry"
	mustLoad(t, key+"=[]")
	loadErr(t, key+wrong, key+`=["low", ""]`)
	loadErr(t, key+wrong, key+`=[" "]`, "harnesses.agy.models.argv=[]", `harnesses.agy.models.list=["m-low"]`)
}

func TestSameModels(t *testing.T) {
	for name, want := range map[string]bool{"fx": true, "agy": false, "claude-code": false, "pi": false, "nope": false} {
		if got := config.SameModels(name); got != want {
			t.Errorf("SameModels(%s) = %v", name, got)
		}
	}
}

func TestSubagentChoices(t *testing.T) {
	setup(t, nil)
	want := []string{"flash_lite", "flash", "pro"}
	if got := config.SubagentChoices("agy"); !slices.Equal(got, want) {
		t.Errorf("SubagentChoices(agy) = %v, want %v", got, want)
	}
	for _, model := range want {
		mustLoad(t, "roles.coordinator.harness=agy", "roles.coordinator.model=", "roles.explorer.model=", "roles.builder.model="+model)
	}
	for _, name := range []string{"claude-code", "fx", "pi", "nope"} {
		if got := config.SubagentChoices(name); got != nil {
			t.Errorf("SubagentChoices(%s) = %v, want none", name, got)
		}
	}
}
