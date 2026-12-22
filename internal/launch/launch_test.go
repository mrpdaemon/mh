package launch

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/testutil"
)

type stubHarness struct {
	prepareErr, commandErr error
	calls                  []string
}

func (*stubHarness) Name() string { return "stub" }

func (h *stubHarness) Prepare(context.Context, *config.Loaded, harness.Launch) error {
	h.calls = append(h.calls, "prepare")
	return h.prepareErr
}

func (h *stubHarness) Command(_ *config.Loaded, in harness.Launch) ([]string, error) {
	h.calls = append(h.calls, "command")
	return []string{"stub", in.Source, in.Version}, h.commandErr
}

func loaded(coordinator string) *config.Loaded {
	return &config.Loaded{Config: &config.Config{Roles: config.Roles{Coordinator: config.Role{Harness: coordinator}}}}
}

func TestCoordinator(t *testing.T) {
	h := &stubHarness{}
	remove := Register(h)
	t.Cleanup(remove)
	ctx := context.Background()
	in := harness.Launch{Task: "ABC-1-x", TaskDir: "/tasks/x", Source: "ABC-1", Version: "1.2.3"}
	for _, submit := range []bool{true, false} {
		h.calls = nil
		got, err := Coordinator(ctx, loaded("stub"), in, submit)
		want := runner.SessionSpec{
			Task: "ABC-1-x", TaskDir: "/tasks/x",
			Env:          map[string]string{"MH_TASK": "ABC-1-x", "MH_TASK_DIR": "/tasks/x"},
			AgentEnv:     map[string]string{"MH_ROLE": "coordinator"},
			AgentCommand: []string{"stub", "ABC-1", "1.2.3"},
			Submit:       submit,
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("submit %v: %+v, %v\nwant %+v", submit, got, err, want)
		}
		if !slices.Equal(h.calls, []string{"prepare", "command"}) {
			t.Errorf("submit %v: calls = %v", submit, h.calls)
		}
	}

	h.commandErr = errors.New("no command")
	if _, err := Coordinator(ctx, loaded("stub"), in, true); !errors.Is(err, h.commandErr) {
		t.Errorf("failing Command: %v", err)
	}
	h.prepareErr, h.calls = errors.New("not prepared"), nil
	if _, err := Coordinator(ctx, loaded("stub"), in, true); !errors.Is(err, h.prepareErr) || !slices.Equal(h.calls, []string{"prepare"}) {
		t.Errorf("failing Prepare: %v, calls %v", err, h.calls)
	}

	remove()
	if _, err := Coordinator(ctx, loaded("stub"), in, true); err == nil || !strings.Contains(err.Error(), `"stub"`) {
		t.Errorf("unknown harness: %v", err)
	}
}

func TestHarnessesMatchConfig(t *testing.T) {
	if got, want := slices.Sorted(maps.Keys(harnesses)), config.InteractiveHarnesses(); !slices.Equal(got, want) {
		t.Errorf("launch has %v, config has %v", got, want)
	}
	for name, h := range harnesses {
		if h.Name() != name {
			t.Errorf("%q is registered as %q", h.Name(), name)
		}
	}
}

func TestPathWarning(t *testing.T) {
	testutil.Env(t)
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if got, want := PathWarning(), "mh is not on PATH, so the coordinator can't load its prompt"; got != want {
		t.Errorf("without mh: %q, want %q", got, want)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mh := filepath.Join(dir, "mh")
	if err := os.WriteFile(mh, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, want := PathWarning(), "the coordinator will run "+mh+", not this mh ("+self+")"; got != want {
		t.Errorf("another mh: %q, want %q", got, want)
	}
	if err := os.Remove(mh); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, mh); err != nil {
		t.Fatal(err)
	}
	if got := PathWarning(); got != "" {
		t.Errorf("this mh through a symlink: %q", got)
	}
}
