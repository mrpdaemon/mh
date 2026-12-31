package task

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// LockName is the lock file in .mh/, held for any read-modify-write of task.toml.
const LockName = "lock"

// now is the timestamp task.toml records: UTC, whole seconds.
func now() time.Time { return time.Now().UTC().Truncate(time.Second) }

// Save writes f to taskDir's task.toml atomically, in the current schema.
// Callers hold the lock.
func Save(taskDir string, f *File) error {
	f.Schema = SchemaVersion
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
	return fsx.WithLock(filepath.Join(meta, LockName), fn)
}

// TryLocked runs fn while holding the lock of the managed task at taskDir, unless
// another command holds it: a landing or an archive does for its whole run. ran says
// whether fn ran. Unlike the others, it never creates .mh/.
func TryLocked(taskDir string, fn func() error) (ran bool, err error) {
	lock, ok, err := fsx.TryLock(filepath.Join(taskDir, MetaDir, LockName))
	if err != nil || !ok {
		return false, err
	}
	defer lock.Close()
	return true, fn()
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
// standalone task of type t named name, whose Roles fn must set.
func loadOrCreate(taskDir, name string, t *tasktype.Type, fn func(f *File, created bool) error) error {
	return withLock(taskDir, func() error {
		f, err := Load(taskDir)
		created := errors.Is(err, fs.ErrNotExist)
		switch {
		case created:
			f = &File{Type: t.Name, Name: name, FullName: name, Created: now(), Playbook: t.DefaultPlaybook, Issues: []string{}}
		case err != nil:
			return err
		}
		if err := fn(f, created); err != nil {
			return err
		}
		return Save(taskDir, f)
	})
}
