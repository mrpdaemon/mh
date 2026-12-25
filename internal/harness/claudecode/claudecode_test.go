package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/hook"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestLaunchCommand(t *testing.T) {
	c := &config.Config{
		Models: map[string]string{"strongest": "claude-opus-5-5"},
		Roles:  config.Roles{Coordinator: config.Role{Harness: "claude-code", Model: "strongest", Effort: "high"}},
		Harnesses: map[string]*config.Harness{
			"claude-code": {LaunchArgs: []string{"--permission-mode", "auto"}},
		},
	}
	got := LaunchCommand(c, "/data/plugin", "  ABC-12 it's\turgent\n")
	want := []string{"claude", "--plugin-dir", "/data/plugin", "--model", "claude-opus-5-5", "--effort", "high",
		"--permission-mode", "auto", "/mh:new-task ABC-12 it's urgent"}
	if !slices.Equal(got, want) {
		t.Errorf("LaunchCommand = %q\nwant %q", got, want)
	}
	c.Roles.Coordinator.Effort = ""
	c.Harnesses = nil
	got = LaunchCommand(c, "/p", "")
	if want := []string{"claude", "--plugin-dir", "/p", "--model", "claude-opus-5-5", "/mh:new-task"}; !slices.Equal(got, want) {
		t.Errorf("LaunchCommand without effort = %q", got)
	}
	c.Models["strongest"] = ""
	got = LaunchCommand(c, "/p", "")
	if want := []string{"claude", "--plugin-dir", "/p", "/mh:new-task"}; !slices.Equal(got, want) {
		t.Errorf("LaunchCommand without a model = %q", got)
	}
}

func TestEnsurePlugin(t *testing.T) {
	e := testutil.Env(t)
	dir := filepath.Join(e.DataHome, "mh", "claude-code", "plugin")
	if d, err := PluginDir(); err != nil || d != dir {
		t.Fatalf("PluginDir = %q, %v", d, err)
	}
	if changed, err := EnsurePlugin(dir, "1.2.3"); err != nil || !changed {
		t.Fatalf("first EnsurePlugin = %v, %v", changed, err)
	}
	// The arguments must stay out of the shell command.
	for name, role := range map[string]string{
		"new-task.md":        "coordinator",
		"task-summary.md":    "task-summary",
		"find-task-repos.md": "find-task-repos",
	} {
		cmd, err := os.ReadFile(filepath.Join(dir, "commands", name))
		if err != nil || !strings.Contains(string(cmd), "description: ") ||
			!strings.Contains(string(cmd), "argument-hint: ") ||
			!strings.Contains(string(cmd), "allowed-tools: Bash(mh role:*)\ndisable-model-invocation: true\n---\n") ||
			!strings.HasSuffix(string(cmd), "\n---\n!`mh role "+role+"`\n\n## Arguments\n$ARGUMENTS\n") {
			t.Errorf("%s = %q, %v", name, cmd, err)
		}
	}
	manifest, err := os.ReadFile(filepath.Join(dir, ".claude-plugin", "plugin.json"))
	if err != nil || !bytes.Contains(manifest, []byte(`"version": "1.2.3"`)) || !bytes.Contains(manifest, []byte(`"name": "mh"`)) {
		t.Errorf("plugin.json = %s, %v", manifest, err)
	}
	if changed, err := EnsurePlugin(dir, "1.2.3"); err != nil || changed {
		t.Errorf("unchanged EnsurePlugin = %v, %v", changed, err)
	}
	// A new version, a hand edit or a stray file each trigger a rewrite.
	if changed, err := EnsurePlugin(dir, "1.2.4"); err != nil || !changed {
		t.Errorf("new version EnsurePlugin = %v, %v", changed, err)
	}
	stray := filepath.Join(dir, "commands", "old.md")
	if err := os.WriteFile(stray, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := EnsurePlugin(dir, "1.2.4"); err != nil || !changed {
		t.Errorf("stray file EnsurePlugin = %v, %v", changed, err)
	}
	if _, err := os.Stat(stray); !os.IsNotExist(err) {
		t.Error("stray file survived regeneration")
	}
	// Also a hidden one, which PluginCurrent ignores.
	hidden := filepath.Join(dir, ".hidden")
	if err := os.WriteFile(hidden, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := EnsurePlugin(dir, "1.2.4"); err != nil || !changed {
		t.Errorf("hidden file EnsurePlugin = %v, %v", changed, err)
	}
	// A leftover from an interrupted run is swept by the next regeneration.
	if err := os.MkdirAll(filepath.Join(filepath.Dir(dir), ".plugin-123.old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if changed, err := EnsurePlugin(dir, "1.2.5"); err != nil || !changed {
		t.Errorf("EnsurePlugin = %v, %v", changed, err)
	}
	var names []string
	entries, _ := os.ReadDir(filepath.Dir(dir))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{".lock", "plugin"}) {
		t.Errorf("next to the plugin: %v", names)
	}
}

func TestHooks(t *testing.T) {
	files, err := Files("1.2.3")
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

func TestEnsurePluginConcurrent(t *testing.T) {
	e := testutil.Env(t)
	dir := filepath.Join(e.DataHome, "mh", "claude-code", "plugin")
	if _, err := EnsurePlugin(dir, "1"); err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 8)
	changed := make(chan bool, 8)
	for range 8 {
		go func() {
			c, err := EnsurePlugin(dir, "2")
			changed <- c
			errs <- err
		}()
	}
	n := 0
	for range 8 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
		if <-changed {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d launches regenerated the plugin, want 1", n)
	}
	if changed, err := EnsurePlugin(dir, "2"); err != nil || changed {
		t.Errorf("after the race: %v, %v", changed, err)
	}
}

func TestInstall(t *testing.T) {
	e := testutil.Env(t)
	log := testutil.StubClaude(t)
	ctx := context.Background()
	var out bytes.Buffer
	if err := Install(ctx, "1.0.0", false, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(e.DataHome, "mh", "claude-code")
	calls := readCalls(t, log)
	if want := []string{"[plugin] [validate] [" + dir + "/plugin]"}; !slices.Equal(calls, want) {
		t.Errorf("calls = %q, want %q", calls, want)
	}
	if !strings.Contains(out.String(), "(generated)") || !strings.Contains(out.String(), "plugin: valid") {
		t.Errorf("output = %q", out.String())
	}

	os.Remove(log)
	if err := Install(ctx, "1.0.0", true, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"[plugin] [validate] [" + dir + "/plugin]",
		"[plugin] [validate] [" + dir + "]",
		"[plugin] [marketplace] [list] [--json]",
		"[plugin] [marketplace] [add] [" + dir + "]",
		"[plugin] [list] [--json]",
		"[plugin] [install] [mh@mh]",
	}
	if calls := readCalls(t, log); !slices.Equal(calls, want) {
		t.Errorf("global calls = %q\nwant %q", calls, want)
	}
	if b, err := os.ReadFile(filepath.Join(dir, ".claude-plugin", "marketplace.json")); err != nil || !bytes.Contains(b, []byte(`"source": "./plugin"`)) {
		t.Errorf("marketplace.json = %s, %v", b, err)
	}

	os.Remove(log)
	t.Setenv("STUB_MARKETPLACES", `[{"name":"other"},{"name":"mh"}]`)
	t.Setenv("STUB_PLUGINS", `[{"id":"mh@mh","version":"1.0.0"}]`)
	if err := Install(ctx, "1.0.1", true, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	calls = readCalls(t, log)
	if !slices.Contains(calls, "[plugin] [marketplace] [update] [mh]") || !slices.Contains(calls, "[plugin] [update] [mh@mh]") ||
		slices.Contains(calls, "[plugin] [install] [mh@mh]") {
		t.Errorf("re-install calls = %q", calls)
	}

	t.Setenv("STUB_VALIDATE_FAIL", "1")
	if err := Install(ctx, "1.0.1", true, &out, io.Discard); err == nil || !strings.Contains(err.Error(), "invalid manifest") {
		t.Errorf("failed validation: %v", err)
	}

	t.Setenv("PATH", t.TempDir())
	if err := Install(ctx, "1.0.1", false, &out, io.Discard); err == nil || !strings.Contains(err.Error(), "claude not found") {
		t.Errorf("missing claude: %v", err)
	}
}

// readCalls returns the argument lines the stub claude logged.
func readCalls(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	for line := range strings.SplitSeq(string(b), "\n") {
		if args, ok := strings.CutPrefix(line, "ARGS "); ok {
			calls = append(calls, args)
		}
	}
	return calls
}
