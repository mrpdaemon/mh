package tmux

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestServiceWindowIsNoTask has a service and a task with the same name.
func TestServiceWindowIsNoTask(t *testing.T) {
	e := testutil.Env(t)
	r := &Runner{Socket: testutil.Tmux(t)}
	ctx := context.Background()
	svc, err := r.RunService(ctx, "home", "llama", e.Home, []string{"true"})
	if err != nil {
		t.Fatal(err)
	}
	if got := tmuxOut(t, r.Socket, "list-windows", "-t", "=home", "-F", "#{window_name}"); got != "llama" {
		t.Errorf("windows = %q", got)
	}
	dir := taskDir(t, e.Root, "llama")
	if h, ok, err := r.Find(ctx, "llama", dir); ok || err != nil {
		t.Errorf("Find = %+v, %v, %v", h, ok, err)
	}
	if h, ok, err := r.FindIn(ctx, "home", "llama"); ok || err != nil {
		t.Errorf("FindIn = %+v, %v, %v", h, ok, err)
	}
	s := spec("llama", dir, filepath.Join(e.Root, "out"))
	task, err := r.Open(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if h, ok, err := r.Find(ctx, "llama", dir); !ok || err != nil || h != task || h == svc {
		t.Errorf("Find = %+v, %v, %v; want %+v", h, ok, err, task)
	}
	if h, _, err := r.ServiceOutput(ctx, "llama"); err != nil || h != svc {
		t.Errorf("ServiceOutput = %+v, %v; want %+v", h, err, svc)
	}
}

func TestRunServiceAgain(t *testing.T) {
	for name, c := range map[string]struct {
		prepare func(t *testing.T, r *Runner, pane string)
		reused  bool
	}{
		"idle": {func(*testing.T, *Runner, string) {}, true},
		"copy mode and typed text": {func(t *testing.T, r *Runner, pane string) {
			tmuxOut(t, r.Socket, "send-keys", "-t", pane, "false ")
			tmuxOut(t, r.Socket, "copy-mode", "-t", pane)
		}, true},
		"busy": {func(t *testing.T, r *Runner, pane string) {
			tmuxOut(t, r.Socket, "send-keys", "-t", pane, "exec sleep 100", "Enter")
			waitPane(t, r.Socket, pane, "#{pane_current_command}", "sleep")
		}, false},
		"pane closed": {func(t *testing.T, r *Runner, pane string) {
			tmuxOut(t, r.Socket, "split-window", "-d", "-t", pane)
			tmuxOut(t, r.Socket, "kill-pane", "-t", pane)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			e := testutil.Env(t)
			r := &Runner{Socket: testutil.Tmux(t)}
			run := func(word string) runner.Handle {
				t.Helper()
				out := filepath.Join(e.Root, word)
				h, err := r.RunService(context.Background(), "home", "llama", e.Home, []string{"sh", "-c", `echo "$1-said" | tee "$2"`, "sh", word, out})
				if err != nil {
					t.Fatal(err)
				}
				waitFile(t, out)
				return h
			}
			first := run("one")
			pane := panesOf(t, r.Socket, first)[0]
			waitShell(t, r.Socket, pane)
			c.prepare(t, r, pane)
			second := run("two")
			if (first == second) != c.reused {
				t.Errorf("windows %+v and %+v, want the same: %v", first, second, c.reused)
			}
			waitShell(t, r.Socket, panesOf(t, r.Socket, second)[0])
			h, text, err := r.ServiceOutput(context.Background(), "llama")
			if err != nil || h != second || !strings.Contains(text, "two-said") || strings.Contains(text, "one-said") {
				t.Errorf("ServiceOutput = %+v, %q, %v", h, text, err)
			}
		})
	}
}

func TestRunServiceCleansUp(t *testing.T) {
	for _, sub := range []string{"set-option", "rename-window", "send-keys"} {
		t.Run(sub, func(t *testing.T) {
			e := testutil.Env(t)
			r := &Runner{Socket: testutil.Tmux(t)}
			tmuxOut(t, r.Socket, "new-session", "-d", "-s", "home", "-n", "w")
			testutil.FailTmux(t, sub)
			if _, err := r.RunService(context.Background(), "home", "llama", e.Home, []string{"true"}); err == nil || !strings.Contains(err.Error(), "boom") {
				t.Errorf("RunService = %v", err)
			}
			if got := tmuxOut(t, r.Socket, "list-windows", "-a", "-F", "#{window_name}"); got != "w" {
				t.Errorf("windows = %q", got)
			}
		})
	}
}

func TestServiceWhileServerEnds(t *testing.T) {
	for _, sub := range []string{"list-windows", "list-panes"} {
		t.Run(sub, func(t *testing.T) {
			e := testutil.Env(t)
			r := &Runner{Socket: testutil.Tmux(t)}
			ctx := context.Background()
			first, err := r.RunService(ctx, "home", "llama", e.Home, []string{"true"})
			if err != nil {
				t.Fatal(err)
			}
			waitShell(t, r.Socket, panesOf(t, r.Socket, first)[0])
			testutil.EndingTmux(t, sub, 0)
			if sub == "list-windows" {
				if h, _, err := r.ServiceOutput(ctx, "llama"); err == nil || !strings.Contains(err.Error(), "service llama has no tmux window") {
					t.Errorf("ServiceOutput = %+v, %v", h, err)
				}
			}
			if h, err := r.RunService(ctx, "home", "llama", e.Home, []string{"true"}); err != nil || h == first {
				t.Errorf("RunService = %+v, %v; want a new window", h, err)
			}
		})
	}
}
