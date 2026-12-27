package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/xdg"
)

// check runs the service's check. failure is empty if it passes, and else says
// why it didn't, on one line. The error is for a check that couldn't run.
func (m *Manager) check(ctx context.Context, name string, s *config.Service) (failure string, err error) {
	home, err := xdg.Home()
	if err != nil {
		return "", err
	}
	timeout := cmp.Or(m.CheckTimeout, 5*time.Second)
	limited, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(limited, "sh", "-c", s.Check)
	cmd.Dir = home
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	// For the output pipe, which a process that the check left behind can hold open.
	cmd.WaitDelay = 200 * time.Millisecond
	var out tail
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return "", interrupted(ctx, name)
	case err == nil, errors.Is(err, exec.ErrWaitDelay):
		return "", nil
	case limited.Err() != nil:
		failure = fmt.Sprintf("no result within %s", timeout)
	case errors.As(err, &exit):
		failure = exit.Error()
	default:
		return "", fmt.Errorf("services.%s.check: %w", name, err)
	}
	if last := fsx.LastLines(string(out), 1); len(last) > 0 {
		failure += ": " + last[0]
	}
	return failure, nil
}

// tail keeps the end of what's written to it.
type tail []byte

func (t *tail) Write(p []byte) (int, error) {
	const size = 4 << 10
	*t = append(*t, p...)
	if len(*t) > 2*size {
		*t = append((*t)[:0], (*t)[len(*t)-size:]...)
	}
	return len(p), nil
}
