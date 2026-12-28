// An external test, since the hook package imports this one.
package claudecode_test

import (
	"bytes"
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mrpdaemon/mh/internal/harness/claudecode"
	"github.com/mrpdaemon/mh/internal/hook"
)

func TestHooks(t *testing.T) {
	files, err := claudecode.Files("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	type command struct {
		Type, Command string
		Args          []string
		Timeout       int
	}
	var got struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []command
		}
	}
	dec := json.NewDecoder(bytes.NewReader(files[filepath.Join("hooks", "hooks.json")]))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&got); err != nil {
		t.Fatal(err)
	}
	want := map[string]struct {
		matcher, event string
		timeout        int
	}{
		"SessionStart":       {"", "session-start", 10},
		"SessionEnd":         {"", "session-end", 10},
		"UserPromptSubmit":   {"", "prompt-submit", 10},
		"Stop":               {"", "stop", 30},
		"StopFailure":        {"", "turn-aborted", 10},
		"Interrupt":          {"", "turn-aborted", 10},
		"Notification":       {"permission_prompt", "notification", 10},
		"PermissionRequest":  {"*", "permission-request", 10},
		"PostToolUse":        {"*", "post-tool", 10},
		"PostToolUseFailure": {"*", "post-tool", 10},
	}
	if g, w := slices.Sorted(maps.Keys(got.Hooks)), slices.Sorted(maps.Keys(want)); !slices.Equal(g, w) {
		t.Errorf("events %q, want %q", g, w)
	}
	used := map[string]bool{}
	for name, groups := range got.Hooks {
		w := want[name]
		if len(groups) != 1 || len(groups[0].Hooks) != 1 {
			t.Errorf("%s: %+v, want one command", name, groups)
			continue
		}
		c := groups[0].Hooks[0]
		if groups[0].Matcher != w.matcher || c.Type != "command" || c.Command != "mh" || !slices.Equal(c.Args, []string{"hook", w.event}) || c.Timeout != w.timeout {
			t.Errorf("%s: %+v, want %+v", name, groups[0], w)
			continue
		}
		if event := c.Args[len(c.Args)-1]; !slices.Contains(hook.Events(), event) {
			t.Errorf("%s runs mh hook %s, which mh doesn't know", name, event)
		} else {
			used[event] = true
		}
	}
	if u := slices.Sorted(maps.Keys(used)); !slices.Equal(u, hook.Events()) {
		t.Errorf("the plugin uses the events %q; mh hook has %q", u, hook.Events())
	}
}
