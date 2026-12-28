package service

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// placeManager has services with the given limits. Nothing in them ever runs.
func placeManager(t *testing.T, limits map[string]int) *Manager {
	t.Helper()
	testutil.Env(t)
	c := &config.Config{Services: map[string]*config.Service{}}
	for name, n := range limits {
		c.Services[name] = &config.Service{MaxParallel: n}
	}
	m, err := New(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.Interval = 10 * time.Millisecond
	return m
}

func acquire(t *testing.T, m *Manager, names ...string) (release func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	release, err := m.Acquire(ctx, names, func(name string) { t.Errorf("waits for %s", name) })
	if err != nil {
		t.Fatal(err)
	}
	return release
}

func TestThirdRunWaits(t *testing.T) {
	m := placeManager(t, map[string]int{"a": 2})
	first, second := acquire(t, m, "a"), acquire(t, m, "a")
	defer first()
	waiting, done := make(chan string, 10), make(chan error)
	go func() {
		release, err := m.Acquire(context.Background(), []string{"a"}, func(name string) { waiting <- name })
		if err == nil {
			release()
		}
		done <- err
	}()
	if name := <-waiting; name != "a" {
		t.Errorf("waits for %q", name)
	}
	select {
	case err := <-done:
		t.Fatalf("got a place while both were taken: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	second()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("never got the free place")
	}
	if n := len(waiting); n != 0 {
		t.Errorf("told %d more times that it waits", n)
	}
}

func TestNoLimit(t *testing.T) {
	m := placeManager(t, map[string]int{"a": 0})
	for range 5 {
		defer acquire(t, m, "a")()
	}
}

func TestCancelledWaitGivesPlacesBack(t *testing.T) {
	m := placeManager(t, map[string]int{"a": 1, "b": 1})
	defer acquire(t, m, "b")()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := m.Acquire(ctx, []string{"b", "a"}, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Acquire = %v", err)
	}
	acquire(t, m, "a", "a")()
	// Before it waits for a place in b.
	if _, err := m.Acquire(context.Background(), []string{"b", "x"}, func(string) { t.Error("waits") }); err == nil {
		t.Error("no error for an unknown service")
	}
}

func TestKilledHolder(t *testing.T) {
	m := placeManager(t, map[string]int{"a": 1})
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), holdVar+"="+m.Dir)
	if _, err := cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "held <nil>\n" {
		t.Fatalf("the holder said %q, %v", line, err)
	}
	waiting, done := make(chan string, 1), make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := m.Acquire(ctx, []string{"a"}, func(name string) { waiting <- name })
		done <- err
	}()
	<-waiting
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func TestSameTwoServices(t *testing.T) {
	m := placeManager(t, map[string]int{"a": 1, "b": 1})
	m.Interval = time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	errs := make(chan error)
	for _, names := range [][]string{{"a", "b"}, {"b", "a"}} {
		go func() {
			for range 50 {
				release, err := m.Acquire(ctx, names, nil)
				if err != nil {
					errs <- err
					return
				}
				release()
			}
			errs <- nil
		}()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
}
