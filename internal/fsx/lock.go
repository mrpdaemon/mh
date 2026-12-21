package fsx

import (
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
