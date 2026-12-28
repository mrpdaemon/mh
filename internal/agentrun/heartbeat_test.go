package agentrun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
)

func TestMinutes(t *testing.T) {
	for d, want := range map[time.Duration]string{
		time.Minute + 3*time.Millisecond: "1m",
		10*time.Minute - time.Second:     "10m",
		time.Hour:                        "1h0m",
		65 * time.Minute:                 "1h5m",
	} {
		if got := minutes(d); got != want {
			t.Errorf("minutes(%v) = %q, want %q", d, got, want)
		}
	}
}

// registerQuiet adds a harness whose coordinator needs the heartbeat.
func registerQuiet(t *testing.T) {
	t.Cleanup(config.RegisterInteractive("quiet", config.InteractiveHarness{
		Rule: func(m string) (string, error) { return m, nil }, Subagents: true, NeedsProgress: true,
	}))
}

// beatingRun runs the reviewer with a heartbeat and returns the lines it printed.
func (f *fixture) beatingRun(ctx context.Context, script string, beat time.Duration) (*Outcome, []string) {
	f.t.Helper()
	file := filepath.Join(f.root, "script.json")
	write(f.t, file, script)
	req := f.request(Request{Role: "reviewer", Out: "notes/review.md", Heartbeat: beat}, file)
	var lines []string // under -race, this also checks that no line comes after the run
	req.Progress = func(line string) { lines = append(lines, line) }
	o, err := Run(ctx, f.l, req)
	if err != nil {
		f.t.Fatal(err)
	}
	return o, lines
}

func TestHeartbeat(t *testing.T) {
	registerQuiet(t)
	f := newFixture(t, "")
	for _, tt := range []struct {
		coordinator string
		beat        time.Duration
		want        bool
	}{
		{"quiet", interval, true},
		{"quiet", 0, false},
		{"claude-code", interval, false},
	} {
		f.set("roles.coordinator.harness=" + tt.coordinator)
		o, lines := f.beatingRun(context.Background(), `{"delay":"300ms"}`, tt.beat)
		if o.Failure != "" || len(lines) > 0 != tt.want {
			t.Errorf("%+v: %q, outcome %+v", tt, lines, o)
		}
		for _, line := range lines {
			if !strings.HasPrefix(line, "still running after ") {
				t.Errorf("%+v: line %q", tt, line)
			}
		}
	}
}

func TestHeartbeatDuringServiceWait(t *testing.T) {
	registerQuiet(t)
	f := newServiceFixture(t, "exec sleep 100")
	f.set("roles.coordinator.harness=quiet")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	o, lines := f.beatingRun(ctx, `{}`, interval)
	if o.Failure == "" {
		t.Fatalf("outcome %+v", o)
	}
	f.wantEvents(events.RunWaiting, events.RunFailed)
	if out := strings.Join(lines, "\n"); !strings.Contains(out, "starting a; ") || !strings.Contains(out, "still running after ") {
		t.Errorf("lines:\n%s", out)
	}
}

// The harness that reads mh's output may be gone before the run ends. Only a write
// to stdout or stderr can end a process then, so a child does it.
func TestHeartbeatWithoutReader(t *testing.T) {
	const child = "MH_TEST_HEARTBEAT_CHILD"
	if os.Getenv(child) == "1" {
		failed := make(chan error, 1)
		defer heartbeat(time.Millisecond, func(line string) {
			if _, err := fmt.Fprintln(os.Stderr, line); err != nil {
				select {
				case failed <- err:
				default:
				}
			}
		})()
		select {
		case err := <-failed:
			if !errors.Is(err, syscall.EPIPE) {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("no write failed")
		}
		return
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	defer w.Close()
	cmd := exec.Command(self, "-test.run=^TestHeartbeatWithoutReader$")
	cmd.Env = append(os.Environ(), child+"=1")
	cmd.Stderr = w
	if out, err := cmd.Output(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}
