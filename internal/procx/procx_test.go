package procx

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/testutil"
)

const helperVar = "PROCX_TEST_HELPER"

// TestMain lets the test binary stand in for a hook ("harness") or for any
// long-running process ("wait", until stdin closes).
func TestMain(m *testing.M) {
	switch os.Getenv(helperVar) {
	case "harness":
		p, err := Harness(os.Getpid())
		fmt.Println(p.PID, err)
		os.Exit(0)
	case "wait":
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestGetSelf(t *testing.T) {
	p, err := Get(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if p.PID != os.Getpid() || p.PPID != os.Getppid() || p.Name == "" {
		t.Errorf("got %+v, want PID %d and PPID %d", p, os.Getpid(), os.Getppid())
	}
	if age := time.Since(p.Start); age < -startTolerance || age > time.Hour {
		t.Errorf("start %v is %v ago", p.Start, age)
	}
	if p.Start.Location() != time.UTC {
		t.Errorf("start is in %v, want UTC", p.Start.Location())
	}
}

func TestRunning(t *testing.T) {
	p, err := Get(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		pid   int
		shift time.Duration
		want  bool
	}{
		{p.PID, 0, true},
		{p.PID, time.Second, true},
		{p.PID, -time.Second, true},
		{p.PID, 3 * time.Second, false},
		{p.PID, -time.Hour, false},
		{0, 0, false},
		{-1, 0, false},
	} {
		if got := Running(tt.pid, p.Start.Add(tt.shift)); got != tt.want {
			t.Errorf("Running(%d, start%+v) = %v, want %v", tt.pid, tt.shift, got, tt.want)
		}
	}
}

func TestRunningSince(t *testing.T) {
	p, err := Get(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		pid   int
		shift time.Duration
		want  bool
	}{
		{p.PID, 0, true},
		{p.PID, time.Hour, true},
		{p.PID, -time.Second, true},
		{p.PID, -3 * time.Second, false},
		{0, 0, false},
	} {
		if got := RunningSince(tt.pid, p.Start.Add(tt.shift)); got != tt.want {
			t.Errorf("RunningSince(%d, start%+v) = %v, want %v", tt.pid, tt.shift, got, tt.want)
		}
	}
}

func TestZombieAndReaped(t *testing.T) {
	testutil.Env(t)
	for name, get := range map[string]func(int) (Proc, error){"Get": Get, "psGet": psGet} {
		t.Run(name, func(t *testing.T) {
			if name == "psGet" {
				needPS(t)
			}
			cmd := exec.Command("sh", "-c", "exit 0")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			pid := cmd.Process.Pid
			var err error
			for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
				if _, err = get(pid); err != nil {
					break
				}
			}
			if !errors.Is(err, ErrGone) {
				t.Errorf("zombie: got %v, want ErrGone", err)
			}
			if err := syscall.Kill(pid, 0); err != nil {
				t.Errorf("the child was no zombie: %v", err)
			}
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
			if _, err := get(pid); !errors.Is(err, ErrGone) {
				t.Errorf("reaped: got %v, want ErrGone", err)
			}
		})
	}
}

func TestImpossiblePID(t *testing.T) {
	for name, get := range map[string]func(int) (Proc, error){"Get": Get, "psGet": psGet} {
		if _, err := get(1 << 30); !errors.Is(err, ErrGone) {
			t.Errorf("%s: got %v, want ErrGone", name, err)
		}
	}
}

func TestHarnessThroughShells(t *testing.T) {
	testutil.Env(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for name, script := range map[string]string{
		"one shell":  `"$1"; true`,
		"two shells": `sh -c '"$1"; true' sh "$1"; true`,
		"exec":       `exec "$1"`,
	} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command("sh", "-c", script, "sh", self)
			cmd.Env = append(os.Environ(), helperVar+"=harness")
			out, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			if got, want := strings.TrimSpace(string(out)), fmt.Sprintf("%d <nil>", os.Getpid()); got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

func TestHarnessWalk(t *testing.T) {
	// chain gives PIDs 100, 101, …, each the parent of the one before.
	chain := func(names ...string) func(int) (Proc, error) {
		return func(pid int) (Proc, error) {
			i := pid - 100
			if i < 0 || i >= len(names) {
				return Proc{}, gone(pid)
			}
			ppid := pid + 1
			if i == len(names)-1 {
				ppid = 1
			}
			return Proc{PID: pid, PPID: ppid, Name: names[i]}, nil
		}
	}
	shells := func(n int) []string { return strings.Split(strings.Repeat("sh ", n), " ")[:n] }
	for _, tt := range []struct {
		name  string
		procs []string
		want  int // 0: an error
	}{
		{"direct", []string{"mh", "claude"}, 101},
		{"every shell", []string{"mh", "sh", "bash", "dash", "zsh", "fish", "-zsh", "/bin/bash", "2.1.357", "tmux"}, 108},
		{"not quite a shell", []string{"mh", "bash", "bash-helper"}, 102},
		{"starts at the parent", []string{"claude", "node"}, 101},
		{"stops at PID 1", []string{"mh", "bash"}, 0},
		{"child of PID 1", []string{"mh"}, 0},
		{"16th ancestor", append(append([]string{"mh"}, shells(15)...), "claude"), 116},
		{"17th ancestor", append(append([]string{"mh"}, shells(16)...), "claude"), 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p, err := harness(100, chain(tt.procs...))
			if p.PID != tt.want || (err == nil) != (tt.want != 0) {
				t.Errorf("got PID %d and error %v, want PID %d", p.PID, err, tt.want)
			}
		})
	}
	if _, err := harness(99, chain("mh")); !errors.Is(err, ErrGone) {
		t.Errorf("missing process: got %v, want ErrGone", err)
	}
	full := chain(append([]string{"mh"}, shells(20)...)...)
	for _, lost := range []int{101, 116} { // the first and the last ancestor it looks at
		_, err := harness(100, func(pid int) (Proc, error) {
			if pid == lost {
				return Proc{}, gone(pid)
			}
			return full(pid)
		})
		if !errors.Is(err, ErrGone) {
			t.Errorf("process %d exits during the walk: got %v, want ErrGone", lost, err)
		}
	}
}

func TestStubHarness(t *testing.T) {
	const missing = 1 << 30
	is := func(what string, want int) {
		t.Helper()
		if p, err := Harness(missing); p.PID != want || (want == 0) != errors.Is(err, ErrGone) {
			t.Errorf("%s: got PID %d and error %v, want PID %d", what, p.PID, err, want)
		}
	}
	stub := func(pid int) func() {
		return StubHarness(func(got int) (Proc, error) {
			if got != missing {
				t.Errorf("the stub got PID %d", got)
			}
			return Proc{PID: pid}, nil
		})
	}
	is("the real lookup", 0)
	outer := stub(7)
	is("stubbed", 7)
	inner := stub(8)
	is("a nested stub", 8)
	inner()
	is("the nested stub undone", 7)
	outer()
	is("both undone", 0)
}
