// Package procx identifies processes by PID and start time, and finds the
// agent harness a hook runs under (design M1 §9.2). It's a leaf: standard
// library only.
package procx

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// startTolerance absorbs macOS's whole seconds and Linux's boot time, which
// can move by a second.
const startTolerance = 2 * time.Second

// maxSteps bounds Harness's walk.
const maxSteps = 16

// ErrGone means there's no such process, or only a zombie of it.
var ErrGone = errors.New("no such process")

// Proc is one running process. Name is the executable's name as the system
// reports it, which Linux cuts to 15 bytes.
type Proc struct {
	PID, PPID int
	Start     time.Time // UTC
	Name      string
	// detached means that it leads a session of its own without a terminal.
	detached bool
}

// Get describes a running process. The error wraps ErrGone when it doesn't
// exist or is a zombie.
func Get(pid int) (Proc, error) {
	if pid <= 0 {
		return Proc{}, gone(pid)
	}
	return get(pid)
}

func gone(pid int) error { return fmt.Errorf("process %d: %w", pid, ErrGone) }

// find is what Harness does. StubHarness replaces it.
var find = func(pid int) (Proc, error) { return harness(pid, Get, sameExe) }

// Harness returns pid's closest ancestor that's neither a shell nor a helper: a
// detached copy of its parent, which some harnesses run each command through. A
// copy with a terminal, or in its parent's session, counts as a harness. A detached
// one can be a harness too, such as a `pi -p` that pi's own shell tool starts, but
// nothing tells it from a helper, so it's passed over.
func Harness(pid int) (Proc, error) { return find(pid) }

// StubHarness makes Harness return what fn does, and returns a function that
// undoes it. For tests.
func StubHarness(fn func(pid int) (Proc, error)) (restore func()) {
	old := find
	find = fn
	return func() { find = old }
}

func harness(pid int, get func(int) (Proc, error), sameExe func(a, b int) bool) (Proc, error) {
	p, err := get(pid)
	if err != nil {
		return Proc{}, err
	}
	for range maxSteps {
		if p.PPID <= 1 {
			return Proc{}, fmt.Errorf("process %d has only shells above it", pid)
		}
		if p, err = get(p.PPID); err != nil {
			return Proc{}, err
		}
		helper := p.detached && p.PPID > 1 && sameExe(p.PID, p.PPID)
		if !IsShell(p.Name) && !helper {
			return p, nil
		}
	}
	return Proc{}, fmt.Errorf("process %d has no harness within %d ancestors", pid, maxSteps)
}

func IsShell(name string) bool {
	name = strings.TrimPrefix(filepath.Base(name), "-") // login shells
	return slices.Contains([]string{"sh", "bash", "dash", "zsh", "fish"}, name)
}

// Running reports whether pid is still the process that started at start. When
// the system can't tell, it says yes, so a failed check never ends a session.
func Running(pid int, start time.Time) bool {
	p, err := Get(pid)
	if err != nil {
		return !errors.Is(err, ErrGone)
	}
	return SameStart(p.Start, start)
}

// RunningSince is Running for a process known only to have been running at the
// time at: it rules out one that took over the PID later.
func RunningSince(pid int, at time.Time) bool {
	p, err := Get(pid)
	if err != nil {
		return !errors.Is(err, ErrGone)
	}
	return !p.Start.After(at.Add(startTolerance))
}

// SameStart reports whether two readings of a PID's start time can be of the
// same process.
func SameStart(a, b time.Time) bool { return a.Sub(b).Abs() <= startTolerance }
