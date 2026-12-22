package claudecode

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
