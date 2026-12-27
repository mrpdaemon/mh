package service

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/xdg"
)

// process is the content of state.toml.
type process struct {
	PID     int       `toml:"pid"`
	Started time.Time `toml:"started"`
}

// running says yes when the system can't tell, so that nothing is started twice.
func (p process) running() bool { return procx.Running(p.PID, p.Started) }

func readProcess(dir string) (process, bool) {
	var p process
	_, err := toml.DecodeFile(filepath.Join(dir, stateFile), &p)
	return p, err == nil && p.PID > 0
}

// started reports whether the process still runs. Unlike running, it has to be
// sure that it's the same one.
func (p process) started() (bool, error) {
	now, err := procx.Get(p.PID)
	if errors.Is(err, procx.ErrGone) {
		return false, nil
	}
	return err == nil && procx.SameStart(now.Start, p.Started), err
}

// RunProcess is mh internal run-service: it claims the start command in the file
// that a launch wrote, records this process as the service whose state folder
// the file is in, and replaces it with the command. It reads nothing else, since
// a tmux window doesn't have the environment of the mh that asked for the service.
func RunProcess(command string) error {
	self, err := procx.Get(os.Getpid())
	if err != nil {
		return err
	}
	home, err := xdg.Home()
	if err != nil {
		return err
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		return err
	}
	dir := filepath.Dir(command)
	var start []byte
	// With the lock, whoever finds the command gone also finds the process.
	err = fsx.WithLock(filepath.Join(dir, claimFile), func() error {
		if start, err = os.ReadFile(command); err != nil {
			return err
		}
		// Removing it is the claim, which whoever withdraws the command competes for.
		if err := os.Remove(command); err != nil {
			return err
		}
		var state bytes.Buffer
		if err := toml.NewEncoder(&state).Encode(process{PID: self.PID, Started: self.Start}); err != nil {
			return err
		}
		return fsx.WriteFileNoSync(filepath.Join(dir, stateFile), state.Bytes(), 0o600)
	})
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s has already run or was cancelled; use mh service start %s", command, filepath.Base(dir))
	}
	if err != nil {
		return err
	}
	if err := os.Chdir(home); err != nil {
		return err
	}
	return syscall.Exec(sh, []string{"sh", "-c", string(start)}, runner.Unset(os.Environ(), runner.TaskVars))
}

// Stop ends a service that mh started, also while another mh still waits for it
// to get ready. stopped is false if it wasn't running. It's an *Error if the
// service runs and mh didn't start it, or can't tell.
func (m *Manager) Stop(ctx context.Context, name string) (stopped bool, err error) {
	s, err := m.service(name)
	if err != nil {
		return false, err
	}
	dir := m.dir(name)
	for waited := false; ; waited = true {
		lock, ok, err := m.tryLock(name, lockFile)
		if err != nil {
			return false, err
		}
		if ok {
			defer lock.Close()
			break
		}
		if p, ok := readProcess(dir); ok {
			if ours, _ := p.started(); ours {
				// state.toml stays: it tells the mh that waits that the process ended.
				err := m.end(ctx, name, p)
				return err == nil, err
			}
		}
		if !waited {
			m.progress("another mh is starting or stopping %s; waiting for it", name)
		}
		if sleep(ctx, m.interval()) != nil {
			return false, interrupted(ctx, name)
		}
	}
	if err := m.settle(ctx, name); err != nil {
		return false, err
	}
	if p, ok := readProcess(dir); ok {
		ours, err := p.started()
		if err != nil {
			return false, fail(name, "wasn't stopped: mh can't tell whether PID %d is the process it started: %v", p.PID, err)
		}
		if ours {
			if err := m.end(ctx, name, p); err != nil {
				return false, err
			}
			return true, remove(filepath.Join(dir, stateFile))
		}
	}
	if err := remove(filepath.Join(dir, stateFile)); err != nil {
		return false, err
	}
	failure, err := m.check(ctx, name, s)
	if err != nil {
		return false, err
	}
	if failure == "" {
		return false, fail(name, "is running, but mh didn't start it, so stop it yourself")
	}
	return false, nil
}

// end terminates the service's process group, and kills what's left of it after the grace period.
func (m *Manager) end(ctx context.Context, name string, p process) error {
	target := p.PID
	if group, err := syscall.Getpgid(p.PID); err == nil && group == p.PID {
		target = -p.PID
	}
	m.progress("stopping %s (PID %d)", name, p.PID)
	if err := syscall.Kill(target, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fail(name, "wasn't stopped: PID %d: %v", p.PID, err)
	}
	gone := func() bool { return errors.Is(syscall.Kill(target, 0), syscall.ESRCH) }
	if ok, err := poll(ctx, name, cmp.Or(m.KillGrace, 10*time.Second), gone); ok || err != nil {
		return err
	}
	_ = syscall.Kill(target, syscall.SIGKILL)
	// A zombie that nothing reaps stays in the group, so only the process itself counts here.
	ended := func() bool { return !p.running() }
	if ok, err := poll(ctx, name, 5*time.Second, ended); ok || err != nil {
		return err
	}
	return fail(name, "wasn't stopped: PID %d still runs after SIGKILL", p.PID)
}

func poll(ctx context.Context, name string, limit time.Duration, done func() bool) (bool, error) {
	for deadline := time.Now().Add(limit); !done(); {
		if time.Now().After(deadline) {
			return false, nil
		}
		if sleep(ctx, 50*time.Millisecond) != nil {
			return false, fmt.Errorf("stopping %s: %w", name, ctx.Err())
		}
	}
	return true, nil
}
