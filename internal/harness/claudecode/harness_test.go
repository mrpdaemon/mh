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
	if want := slices.Concat([]string{"claude"}, lastArgs(dir), []string{"/mh:new-task ABC-12"}); err != nil || !slices.Equal(got, want) {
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
		Roles:     config.Roles{Coordinator: config.CoordinatorRole{Model: "opus", Effort: "high"}},
		Harnesses: map[string]*config.Harness{"claude-code": {LaunchArgs: []string{"--permission-mode", "auto"}}},
	}}
	in := harness.Launch{Task: "t1", TaskDir: taskDir, Continue: true}
	live := []string{"s-live"}
	elsewhere := t.TempDir()
	writeSession(t, elsewhere, "s-sub", 0, typed("hi"), reply())
	one, two := harness.Conversation{ID: "s-1"}, harness.Conversation{ID: "s-2"}
	gone, clearedOne := harness.Conversation{ID: "s-gone"}, harness.Conversation{ID: "s-cleared"}
	sub := harness.Conversation{ID: "s-sub", Transcript: TranscriptPath(elsewhere, "s-sub")}
	for _, tc := range []struct {
		earlier []harness.Conversation
		want    string
	}{
		{[]harness.Conversation{two, one}, "s-2"},
		{[]harness.Conversation{gone, clearedOne, one, two}, "s-1"},
		{[]harness.Conversation{sub, one}, "s-1"},
		{[]harness.Conversation{gone, clearedOne}, "s-hand"},
		{nil, "s-hand"},
	} {
		got, err := Harness{}.ContinueCommand(l, in, tc.earlier, live)
		want := slices.Concat([]string{"claude", "--model", "opus", "--effort", "high", "--permission-mode", "auto"}, lastArgs(plugin), []string{"--resume", tc.want})
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%v: %q, %v; want %q", tc.earlier, got, err, want)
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
	_, err := Harness{}.ContinueCommand(l, in, []harness.Conversation{one}, live)
	if err == nil || !strings.HasPrefix(err.Error(), "nothing to continue: ") || !strings.Contains(err.Error(), "mh task run t1 ") {
		t.Errorf("without a conversation: %v", err)
	}
}

func TestFirstRepliedAndFindTranscript(t *testing.T) {
	e := testutil.Env(t)
	taskDir := filepath.Join(e.Root, "tasks", "t1")
	dir := filepath.Join(e.Home, ".claude", "projects", task.ClaudeSlug(taskDir))
	elsewhere := filepath.Join(e.Root, "elsewhere")
	for _, d := range []string{dir, elsewhere} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeSession(t, dir, "s-caller", 0, typed("hi"), reply())
	writeSession(t, dir, "s-hand", time.Minute, typed("hi"), reply())
	writeSession(t, dir, "s-cleared", 2*time.Minute, cleared()...)
	writeSession(t, dir, "s-1", 3*time.Minute, typed("hi"), reply())
	writeSession(t, elsewhere, "s-sub", 4*time.Minute, typed("hi"), reply())

	one, sub := harness.Conversation{ID: "s-1"}, harness.Conversation{ID: "s-sub", Transcript: TranscriptPath(elsewhere, "s-sub")}
	gone, clearedOne := harness.Conversation{ID: "s-gone"}, harness.Conversation{ID: "s-cleared"}
	for _, tc := range []struct {
		conversations []harness.Conversation
		want          string // "" for none
	}{
		{[]harness.Conversation{gone, clearedOne, one, sub}, TranscriptPath(dir, "s-1")},
		{[]harness.Conversation{sub, one}, sub.Transcript},
		{[]harness.Conversation{gone, clearedOne}, ""},
		{nil, ""},
	} {
		c, err := Harness{}.FirstReplied(taskDir, tc.conversations)
		if err != nil || (c == nil) != (tc.want == "") || c != nil && (c.Transcript != tc.want || c.ID+".jsonl" != filepath.Base(tc.want)) {
			t.Errorf("FirstReplied(%v) = %+v, %v; want %q", tc.conversations, c, err, tc.want)
		}
	}
	for _, tc := range []struct {
		c    harness.Conversation
		want string
	}{
		{harness.Conversation{}, TranscriptPath(dir, "s-hand")},
		{clearedOne, TranscriptPath(dir, "s-cleared")},
		{sub, sub.Transcript},
		{one, TranscriptPath(dir, "s-1")},
		{harness.Conversation{ID: "s-1", Transcript: filepath.Join(elsewhere, "gone.jsonl")}, TranscriptPath(dir, "s-1")},
		{harness.Conversation{ID: "s-1", Transcript: elsewhere}, TranscriptPath(dir, "s-1")},
	} {
		c, err := Harness{}.FindTranscript(taskDir, tc.c, "s-caller")
		if err != nil || c.Transcript != tc.want || c.ID+".jsonl" != filepath.Base(tc.want) {
			t.Errorf("FindTranscript(%+v) = %+v, %v; want %s", tc.c, c, err, tc.want)
		}
	}
	if c, err := (Harness{}).FindTranscript(taskDir, harness.Conversation{ID: "s-nope"}); c != nil || err == nil || !strings.Contains(err.Error(), "no session s-nope") {
		t.Errorf("unknown ID: %+v, %v", c, err)
	}
}
