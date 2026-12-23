package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestHarness(t *testing.T) {
	e := testutil.Env(t)
	dir := filepath.Join(e.DataHome, "mh", "claude-code", "plugin")
	l := &config.Loaded{Config: &config.Config{}}
	in := harness.Launch{Task: "t1", TaskDir: e.Root, Source: "ABC-12", Version: "1.2.3"}

	if err := (Harness{}).Prepare(context.Background(), l, in); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, ".claude-plugin", "plugin.json")); err != nil || !strings.Contains(string(b), `"version": "1.2.3"`) {
		t.Errorf("plugin.json = %s, %v", b, err)
	}
	got, err := Harness{}.Command(l, in)
	if want := []string{"claude", "--plugin-dir", dir, "/mh:new-task ABC-12"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("Command = %q, %v; want %q", got, err, want)
	}

	// A file where the plugin's parent folder should be.
	if err := os.RemoveAll(filepath.Dir(dir)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Dir(dir), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := (Harness{}).Prepare(context.Background(), l, in); err == nil || !strings.HasPrefix(err.Error(), "generating the Claude Code plugin: ") {
		t.Errorf("Prepare without a usable data folder: %v", err)
	}
}

func TestContinueCommand(t *testing.T) {
	e := testutil.Env(t)
	plugin := filepath.Join(e.DataHome, "mh", "claude-code", "plugin")
	taskDir := filepath.Join(e.Root, "tasks", "t1")
	dir := filepath.Join(e.Home, ".claude", "projects", task.ClaudeSlug(taskDir))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeSession(t, dir, "s-caller", 0, typed("hi"), reply())
	writeSession(t, dir, "s-headless", time.Minute, with(user("review"), "entrypoint", "sdk-cli"), reply())
	writeSession(t, dir, "s-live", 2*time.Minute, typed("hi"), reply())
	writeSession(t, dir, "s-cleared", 3*time.Minute, cleared()...)
	writeSession(t, dir, "s-hand", 4*time.Minute, typed("hi"), reply())
	writeSession(t, dir, "s-1", 5*time.Minute, typed("hi"), reply())
	writeSession(t, dir, "s-2", 6*time.Minute, typed("hi"), reply())
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s-caller")

	l := &config.Loaded{Config: &config.Config{
		Roles:     config.Roles{Coordinator: config.Role{Model: "opus", Effort: "high"}},
		Harnesses: map[string]*config.Harness{"claude-code": {LaunchArgs: []string{"--permission-mode", "auto"}}},
	}}
	in := harness.Launch{Task: "t1", TaskDir: taskDir, Continue: true}
	live := []string{"s-live"}
	for _, tc := range []struct {
		sessions []string
		want     string
	}{
		{[]string{"s-2", "s-1"}, "s-2"},
		{[]string{"s-gone", "s-cleared", "s-1", "s-2"}, "s-1"},
		{[]string{"s-gone", "s-cleared"}, "s-hand"},
		{nil, "s-hand"},
	} {
		got, err := Harness{}.ContinueCommand(l, in, tc.sessions, live)
		want := []string{"claude", "--plugin-dir", plugin, "--model", "opus", "--effort", "high", "--permission-mode", "auto", "--resume", tc.want}
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: %q, %v; want %q", tc.sessions, got, err, want)
		}
	}
	if !slices.Equal(live, []string{"s-live"}) {
		t.Errorf("live = %q", live)
	}

	for _, id := range []string{"s-hand", "s-1", "s-2"} {
		if err := os.Remove(TranscriptPath(dir, id)); err != nil {
			t.Fatal(err)
		}
	}
	_, err := Harness{}.ContinueCommand(l, in, []string{"s-1"}, live)
	if err == nil || !strings.HasPrefix(err.Error(), "nothing to continue: ") || !strings.Contains(err.Error(), "mh task run t1 ") {
		t.Errorf("without a conversation: %v", err)
	}
}
