package fsx

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// WithLock runs fn while holding an exclusive flock on path, creating the file
// if needed. The lock is released when the file closes, even if mh dies.
func WithLock(path string, fn func() error) error {
	lf, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lf.Close()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("locking %s: %w", path, err)
	}
	return fn()
}

// TryLock takes an exclusive flock on path if nobody holds it, creating the
// file if needed. Closing the file releases the lock. ok is false if it's taken.
func TryLock(path string) (lock *os.File, ok bool, err error) {
	lf, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, false, err
	}
	switch err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); {
	case err == nil:
		return lf, true, nil
	case errors.Is(err, syscall.EWOULDBLOCK):
		lf.Close()
		return nil, false, nil
	default:
		lf.Close()
		return nil, false, fmt.Errorf("locking %s: %w", path, err)
	}
}
