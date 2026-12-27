package service

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/runner/tmux"
	"github.com/mrpdaemon/mh/internal/xdg"
)

// Launcher runs a service's process so that it outlives mh, and shows its
// output. dir is the service's state folder. where says where the output is, as
// in "its output is in <where>".
type Launcher interface {
	Launch(ctx context.Context, name, dir string, argv []string) (where string, err error)
	// Tail returns the last lines of output, or nothing if they can't be read.
	Tail(ctx context.Context, name, dir string) (where string, lines []string)
}

// Tmux runs each service in a tmux window of its own, in Session.
type Tmux struct {
	Runner  *tmux.Runner
	Session string
}

func (t *Tmux) Launch(ctx context.Context, name, _ string, argv []string) (string, error) {
	home, err := xdg.Home()
	if err != nil {
		return "", err
	}
	h, err := t.Runner.RunService(ctx, t.Session, name, home, argv)
	if err != nil {
		return "", fmt.Errorf(`runner.kind is "tmux", and tmux doesn't work here (%w). Type this in a terminal where it does: mh service start %s`, err, name)
	}
	return window(h.Session, name), nil
}

func (t *Tmux) Tail(ctx context.Context, name, _ string) (string, []string) {
	h, text, err := t.Runner.ServiceOutput(ctx, name)
	if err != nil {
		return "", nil
	}
	return window(h.Session, name), fsx.LastLines(text, tailLines)
}

func window(session, name string) string {
	return fmt.Sprintf("tmux session %s, window %s", session, name)
}

// Background runs each service as a process without a terminal, with its output
// in the state folder's log.
type Background struct{}

func (Background) Launch(_ context.Context, _, dir string, argv []string) (string, error) {
	path := filepath.Join(dir, logFile)
	// A new file, since what's left of the last process may still write to the old one.
	if err := remove(path); err != nil {
		return "", err
	}
	log, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return "", err
	}
	defer log.Close()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = log, log
	// A session of its own, so that closing the terminal or Ctrl-C doesn't reach it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	go func() { _ = cmd.Wait() }() // or it stays a zombie while this mh runs
	return xdg.ShortenHome(path), nil
}

func (Background) Tail(_ context.Context, _, dir string) (string, []string) {
	path := filepath.Join(dir, logFile)
	return xdg.ShortenHome(path), fsx.TailFile(path, tailLines)
}
