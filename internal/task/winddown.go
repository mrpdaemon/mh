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

const (
	// WindDownName is the file in .mh/ that marks a task as winding down. While
	// it's there, mh starts no runs and adds no worktrees in the task.
	WindDownName     = "winddown.toml"
	windDownLockName = "winddown.lock"
)

// WindDown is the mark that mh down sets on a task.
type WindDown struct {
	Since time.Time `toml:"since" json:"since"`
}

func windDownPath(taskDir string) string { return filepath.Join(taskDir, MetaDir, WindDownName) }

func withWindDownLock(taskDir string, fn func() error) error {
	return fsx.WithLock(filepath.Join(taskDir, MetaDir, windDownLockName), fn)
}

// ReadWindDown returns the task's mark, or nil if it has none.
func ReadWindDown(taskDir string) (*WindDown, error) {
	path := windDownPath(taskDir)
	var w WindDown
	_, err := toml.DecodeFile(path, &w)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err == nil && w.Since.IsZero() {
		err = errors.New("it has no since")
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	return &w, nil
}

// SetWindDown marks the task named name, and returns the mark. An existing one
// stays as it is, unless it can't be read. If only logging it failed, there's
// both a mark and an error.
func SetWindDown(taskDir, name string, now time.Time) (WindDown, error) {
	var mark WindDown
	err := withWindDownLock(taskDir, func() error {
		if old, err := ReadWindDown(taskDir); err == nil && old != nil {
			mark = *old
			return nil
		}
		w := WindDown{Since: now.UTC().Truncate(time.Millisecond)}
		var buf bytes.Buffer
		if err := toml.NewEncoder(&buf).Encode(w); err != nil {
			return err
		}
		if err := fsx.WriteFileAtomic(windDownPath(taskDir), buf.Bytes(), 0o644); err != nil {
			return err
		}
		mark = w
		return LogEvent(taskDir, name, events.WindDownStarted, events.WindDownStartedData{Since: events.Time{Time: w.Since}})
	})
	return mark, err
}

// LiftWindDown removes the task's mark, readable or not, and reports whether
// it did. A frozen task's, which a crash left, is only for Unfreeze to remove. by is one of the events.LiftedBy constants. If only logging it
// failed, there's also an error.
func LiftWindDown(taskDir, name, by string) (lifted bool, err error) {
	path := windDownPath(taskDir)
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	err = withWindDownLock(taskDir, func() error {
		if f, err := ReadFrozen(taskDir); f != nil || err != nil {
			return nil //nolint:nilerr // it counts as frozen
		}
		if err := os.Remove(path); errors.Is(err, fs.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		lifted = true
		return LogEvent(taskDir, name, events.WindDownLifted, events.WindDownLiftedData{By: by})
	})
	return lifted, err
}

func coordinatorAdvice(name string) string {
	return fmt.Sprintf("Update progress.md and end your turn. Only the user lifts this, with `mh task run %s` or `mh up` in another terminal", name)
}

// The coordinator's advice doesn't suit a reviewer: it only reads, and would take a command for a fix.
const reviewerAdvice = "Reply with this message and stop"

// SinceText is the mark's time in the local time zone, with the date if that isn't today.
func (w *WindDown) SinceText(now time.Time) string { return sinceText(w.Since, now) }

func sinceText(t, now time.Time) string {
	since, layout := t.Local(), "15:04"
	if since.Format(time.DateOnly) != now.Local().Format(time.DateOnly) {
		layout = "2006-01-02 15:04"
	}
	return since.Format(layout)
}

// CheckWindDown returns an error for the coordinator if the task named name is
// winding down or frozen, or if mh can't tell. An empty name stands for the folder's.
func CheckWindDown(taskDir, name string) error {
	name = cmp.Or(name, filepath.Base(taskDir))
	return checkWindDown(taskDir, name, unfreezeAdvice(name), coordinatorAdvice(name))
}

// CheckWindDownForReviewer is CheckWindDown with an error for a reviewer that's a subagent.
func CheckWindDownForReviewer(taskDir, name string) error {
	return checkWindDown(taskDir, cmp.Or(name, filepath.Base(taskDir)), reviewerAdvice, reviewerAdvice)
}

func checkWindDown(taskDir, name, frozenAdvice, advice string) error {
	if err := checkFrozen(taskDir, name, frozenAdvice); err != nil {
		return err
	}
	w, err := ReadWindDown(taskDir)
	if err != nil {
		return fmt.Errorf("mh can't tell whether %s is winding down, so it starts nothing in it: %w. %s", name, err, advice)
	}
	if w == nil {
		return nil
	}
	return fmt.Errorf("%s is winding down since %s (mh down), so mh starts nothing in it. %s", name, w.SinceText(time.Now()), advice)
}
