package pi

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestCommands(t *testing.T) {
	e := testutil.Env(t)
	path := filepath.Join(e.DataHome, "mh", "pi", "mh.ts")
	replied := writeSession(t, filepath.Join(e.Root, "tasks", "t1", "sessions", "replied.jsonl"), typed("hi"), reply(text("ok")))
	unanswered := writeSession(t, filepath.Join(e.Root, "unanswered.jsonl"), typed("hi"))
	in := harness.Launch{Task: "t1", TaskDir: filepath.Join(e.Root, "tasks", "t1"), Source: "  ABC-12 it's\t\"urgent\"\n"}
	earlier := []harness.Conversation{
		conv("s-gone", filepath.Join(e.Root, "gone.jsonl")), conv("s-unanswered", unanswered), conv("s-1", filepath.Join("sessions", "replied.jsonl")),
	}
	args := map[string]*config.Harness{"pi": {LaunchArgs: []string{"--tools", "+grep"}}}
	for _, c := range []struct {
		name          string
		model, effort string
		harnesses     map[string]*config.Harness
		want          []string // up to -e
	}{
		{"everything", "strongest", "high", args, []string{"pi", "--model", "local/big", "--thinking", "high", "--no-approve", "--tools", "+grep"}},
		{"nothing", "", "", nil, []string{"pi", "--no-approve"}},
		{"effort without a model", "unset", "low", nil, []string{"pi", "--thinking", "low", "--no-approve"}},
	} {
		l := &config.Loaded{Config: &config.Config{
			Models:    map[string]config.Model{"strongest": {ID: "local/big"}, "unset": {}},
			Roles:     config.Roles{Coordinator: config.CoordinatorRole{Harness: "pi", Model: c.model, Effort: c.effort}},
			Harnesses: c.harnesses,
		}}
		want := append(slices.Clone(c.want), "-e", path)
		if got, err := (Harness{}).Command(l, in); err != nil || !slices.Equal(got, append(slices.Clone(want), `/mh-new-task ABC-12 it's "urgent"`)) {
			t.Errorf("%s: %q, %v", c.name, got, err)
		}
		if got, err := (Harness{}).ContinueCommand(l, in, earlier, nil); err != nil || !slices.Equal(got, append(slices.Clone(want), "--session", replied)) {
			t.Errorf("%s, continue: %q, %v", c.name, got, err)
		}
		for _, none := range [][]harness.Conversation{nil, earlier[:2]} {
			got, err := Harness{}.ContinueCommand(l, in, none, nil)
			if got != nil || err == nil || !strings.HasPrefix(err.Error(), "nothing to continue: ") || !strings.Contains(err.Error(), "mh task run t1 ") {
				t.Errorf("%s, nothing to continue: %q, %v", c.name, got, err)
			}
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("a command wrote the extension: %v", err)
	}
}

func TestExtension(t *testing.T) {
	testutil.Env(t)
	path, err := ExtensionPath()
	if err != nil {
		t.Fatal(err)
	}
	check := func(when string, wantExists, wantCurrent bool) {
		t.Helper()
		if exists, current, err := ExtensionCurrent(path); exists != wantExists || current != wantCurrent || err != nil {
			t.Errorf("%s: exists %v, current %v, %v", when, exists, current, err)
		}
	}
	prepare := func() error { return Harness{}.Prepare(context.Background(), nil, harness.Launch{}) }
	check("before", false, false)
	for _, content := range []string{"", "// changed\n"} {
		if content != "" {
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			check("changed", true, false)
		}
		if err := prepare(); err != nil {
			t.Fatal(err)
		}
		check("written", true, true)
	}
	old, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := prepare(); err != nil {
		t.Fatal(err)
	}
	if now, err := os.Stat(path); err != nil || !os.SameFile(old, now) {
		t.Errorf("an extension that's up to date was written again: %v", err)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if exists, current, err := ExtensionCurrent(path); !exists || current || err == nil {
		t.Errorf("a folder: exists %v, current %v, %v", exists, current, err)
	}
	if err := prepare(); err == nil || !strings.HasPrefix(err.Error(), "generating pi's extension: ") {
		t.Errorf("a folder in its place: %v", err)
	}
}
