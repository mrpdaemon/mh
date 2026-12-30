package task

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fsx"
)

// FrozenName is the file in .mh/ that marks a task as frozen: set aside until the
// user unfreezes it. Unlike the wind-down's mark, nothing else lifts it.
const FrozenName = "frozen.toml"

const maxFrozenNote = 1 << 10 // in events, which have a limit per line

// Frozen is the mark of a frozen task.
type Frozen struct {
	Since time.Time `toml:"since" json:"since"`
	Note  string    `toml:"note,omitempty" json:"note"`
}

func frozenPath(taskDir string) string { return filepath.Join(taskDir, MetaDir, FrozenName) }

// ReadFrozen returns the task's mark, or nil if it has none. With an error, the
// task counts as frozen.
func ReadFrozen(taskDir string) (*Frozen, error) {
	path := frozenPath(taskDir)
	var f Frozen
	_, err := toml.DecodeFile(path, &f)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err == nil && f.Since.IsZero() {
		err = errors.New("it has no since")
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	return &f, nil
}

// Freeze marks the task named name as frozen, ends its wind-down, and returns the
// mark. An existing one stays as it is, unless it can't be read. If only a later
// part failed, there's both a mark and an error.
func Freeze(taskDir, name, note string, now time.Time) (Frozen, error) {
	var mark Frozen
	err := withWindDownLock(taskDir, func() error {
		var logErr error
		if old, err := ReadFrozen(taskDir); err == nil && old != nil {
			mark = *old
		} else {
			f := Frozen{Since: now.UTC().Truncate(time.Millisecond), Note: note}
			if err := writeFrozen(taskDir, f); err != nil {
				return err
			}
			mark = f
			logErr = logFrozen(taskDir, name, f)
		}
		return errors.Join(removeIfThere(windDownPath(taskDir)), logErr)
	})
	return mark, err
}

// SetFrozenNote replaces the note of a frozen task, and returns the mark. If only
// logging it failed, there's both a mark and an error.
func SetFrozenNote(taskDir, name, note string) (Frozen, error) {
	var mark Frozen
	err := withWindDownLock(taskDir, func() error {
		old, err := ReadFrozen(taskDir)
		if err != nil {
			return err
		}
		if old == nil {
			return fmt.Errorf("%s isn't frozen", cmp.Or(name, filepath.Base(taskDir)))
		}
		if old.Note == note {
			mark = *old
			return nil
		}
		f := Frozen{Since: old.Since, Note: note}
		if err := writeFrozen(taskDir, f); err != nil {
			return err
		}
		mark = f
		return logFrozen(taskDir, name, f)
	})
	return mark, err
}

// Unfreeze removes the task's mark, and a wind-down's that a crash left next to it.
// It returns the removed mark, which is empty if it couldn't be read, or nil if
// there was none. If only logging it failed, there's also an error.
func Unfreeze(taskDir, name string) (*Frozen, error) {
	path := frozenPath(taskDir)
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var removed *Frozen
	err := withWindDownLock(taskDir, func() error {
		mark, err := ReadFrozen(taskDir)
		if err == nil && mark == nil {
			return nil
		}
		if err != nil {
			mark = &Frozen{}
		}
		// The frozen mark goes last, so that a crash leaves the task frozen.
		if err := removeIfThere(windDownPath(taskDir)); err != nil {
			return err
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		removed = mark
		return LogEvent(taskDir, name, events.TaskUnfrozen, events.TaskUnfrozenData{Since: events.Time{Time: mark.Since}})
	})
	return removed, err
}

func writeFrozen(taskDir string, f Frozen) error {
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(f); err != nil {
		return err
	}
	return fsx.WriteFileAtomic(frozenPath(taskDir), buf.Bytes(), 0o644)
}

func logFrozen(taskDir, name string, f Frozen) error {
	return LogEvent(taskDir, name, events.TaskFrozen,
		events.TaskFrozenData{Since: events.Time{Time: f.Since}, Note: events.Truncate(f.Note, maxFrozenNote)})
}

func removeIfThere(path string) error {
	if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// SinceText is WindDown.SinceText for the time of this mark.
func (f *Frozen) SinceText(now time.Time) string { return sinceText(f.Since, now) }

// CheckFrozen returns an error if the task named name is frozen, or if mh can't
// tell. An empty name stands for the folder's.
func CheckFrozen(taskDir, name string) error {
	name = cmp.Or(name, filepath.Base(taskDir))
	return checkFrozen(taskDir, name, unfreezeAdvice(name))
}

// SplitFrozen separates the frozen tasks from the active ones, both in the order of
// entries. One whose mark can't be read counts as frozen, with an error that names it.
func SplitFrozen(entries []*Entry) (active, frozen []*Entry, errs []error) {
	for _, e := range entries {
		f, err := ReadFrozen(e.Dir)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s counts as frozen: %w", e.FullName(), err))
		}
		if f != nil || err != nil {
			frozen = append(frozen, e)
		} else {
			active = append(active, e)
		}
	}
	return active, frozen, errs
}

func unfreezeAdvice(name string) string {
	return fmt.Sprintf("Only the user brings it back, with `mh task unfreeze %s` in another terminal", name)
}

func checkFrozen(taskDir, name, advice string) error {
	f, err := ReadFrozen(taskDir)
	if err != nil {
		return fmt.Errorf("mh can't tell whether %s is frozen, so it starts nothing in it: %w. %s", name, err, advice)
	}
	if f == nil {
		return nil
	}
	return fmt.Errorf("%s is frozen since %s (mh task freeze), so mh starts nothing in it. %s", name, f.SinceText(time.Now()), advice)
}
