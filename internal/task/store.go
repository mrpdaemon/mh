package task

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/fsx"
)

// LockName is the lock file in .mh/, held for any read-modify-write of task.toml.
const LockName = "lock"

// Playbook is the only playbook M0 has.
const Playbook = "coordinated"

// now is the timestamp task.toml records: UTC, whole seconds.
func now() time.Time { return time.Now().UTC().Truncate(time.Second) }

// Save writes f to taskDir's task.toml atomically. Callers hold the lock.
func Save(taskDir string, f *File) error {
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	enc.Indent = ""
	if err := enc.Encode(f); err != nil {
		return err
	}
	return fsx.WriteFileAtomic(FilePath(taskDir), buf.Bytes(), 0o644)
}

// withLock runs fn while holding taskDir's .mh/lock, creating .mh/ if needed.
// The flock is released when the file closes, even if mh dies.
func withLock(taskDir string, fn func() error) error {
	meta := filepath.Join(taskDir, MetaDir)
	if err := os.MkdirAll(meta, 0o755); err != nil {
		return err
	}
	lf, err := os.OpenFile(filepath.Join(meta, LockName), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lf.Close()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("locking %s: %w", lf.Name(), err)
	}
	return fn()
}

// Update loads task.toml under the lock, lets fn change it, and saves it. If
// fn returns an error nothing is saved.
func Update(taskDir string, fn func(*File) error) error {
	return withLock(taskDir, func() error {
		f, err := Load(taskDir)
		if err != nil {
			return err
		}
		if err := fn(f); err != nil {
			return err
		}
		return Save(taskDir, f)
	})
}

// loadOrCreate is Update for task new: a missing task.toml starts as a new
// standalone task named name.
func loadOrCreate(taskDir, name string, fn func(f *File, created bool) error) error {
	return withLock(taskDir, func() error {
		f, err := Load(taskDir)
		created := errors.Is(err, fs.ErrNotExist)
		switch {
		case created:
			f = &File{Schema: SchemaVersion, Name: name, FullName: name, Created: now(), Playbook: Playbook, Issues: []string{}}
		case err != nil:
			return err
		}
		if err := fn(f, created); err != nil {
			return err
		}
		return Save(taskDir, f)
	})
}
