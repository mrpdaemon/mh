package session

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/procx"
)

const (
	ext      = ".toml"
	lockName = "lock"
)

// IDs become file names, so they can't hold separators or start with a dot.
var idRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ValidID reports whether id can name a session's record.
func ValidID(id string) bool { return idRE.MatchString(id) }

func folder(taskDir string) string { return filepath.Join(taskDir, ".mh", "sessions") }

func checkID(id string) error {
	if !ValidID(id) {
		return fmt.Errorf("invalid session ID %q", id)
	}
	return nil
}

// Load reads one record without locking. The error wraps fs.ErrNotExist when
// there's none, or its file doesn't parse.
func Load(taskDir, id string) (*Record, error) {
	if err := checkID(id); err != nil {
		return nil, err
	}
	return read(taskDir, id)
}

// Update passes id's record to fn under the lock, and saves it if fn says so.
// Without a record, exists is false and r is new; fn may replace *r as a whole.
// An error from fn saves nothing. A record saved without a start time gets the
// current one.
func Update(taskDir, id string, fn func(r *Record, exists bool) (save bool, err error)) error {
	if err := checkID(id); err != nil {
		return err
	}
	return withLock(taskDir, func() error {
		r, err := read(taskDir, id)
		exists := err == nil
		if errors.Is(err, fs.ErrNotExist) {
			r = &Record{ID: id}
		} else if err != nil {
			return err
		}
		save, err := fn(r, exists)
		if err != nil || !save {
			return err
		}
		r.ID = id
		if r.Started.IsZero() {
			r.Started = seconds(time.Now())
		}
		return write(taskDir, r)
	})
}

// List returns the task's sessions, newest first, after ending the dead ones.
// task is the full name, for the events. If that sweep fails, List returns the
// error along with the records, which are still good to use.
func List(taskDir, task string) ([]*Record, error) { return sweep(taskDir, task, dead) }

// EndStale is for a session that starts: it ends the dead sessions, and any
// other session of process p, which id has replaced. p can be the zero Proc
// when the harness process is unknown.
func EndStale(taskDir, task, id string, p procx.Proc) error {
	_, err := sweep(taskDir, task, func(r *Record) bool {
		replaced := p.PID != 0 && r.PID == p.PID && r.ID != id && r.Ended.IsZero() && procx.SameStart(r.PIDStart, p.Start)
		return replaced || dead(r)
	})
	return err
}

func dead(r *Record) bool { return r.Ended.IsZero() && !r.Live() }

// sweep ends every stale record as gone, logging session.ended for each. It
// takes the lock only when there's one to end.
func sweep(taskDir, task string, stale func(*Record) bool) ([]*Record, error) {
	recs, err := readAll(taskDir)
	if err != nil || !slices.ContainsFunc(recs, stale) {
		return recs, err
	}
	err = withLock(taskDir, func() error {
		locked, err := readAll(taskDir)
		if err != nil {
			return err
		}
		recs = locked
		var evs []events.Event
		var errs []error
		for i, r := range recs {
			if !stale(r) {
				continue
			}
			// Saved before it's logged, so a failing write can't log it every time.
			now, ended := time.Now(), *r
			ended.End(ReasonGone, now)
			if err := write(taskDir, &ended); err != nil {
				errs = append(errs, err)
				continue
			}
			recs[i] = &ended
			ev, err := events.New(task, events.SessionEnded, events.SessionEndedData{Reason: ReasonGone})
			if err != nil {
				errs = append(errs, err)
				continue
			}
			ev.Session, ev.TS = r.ID, events.Time{Time: now}
			evs = append(evs, ev)
		}
		return errors.Join(append(errs, events.Append(taskDir, evs...))...)
	})
	return recs, err
}

// withLock creates sessions/ when needed, but never .mh/: a folder that has one
// counts as a managed task.
func withLock(taskDir string, fn func() error) error {
	if err := os.Mkdir(folder(taskDir), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return fsx.WithLock(filepath.Join(folder(taskDir), lockName), fn)
}

// read loads id's record. A file that doesn't parse, or has no start time, such
// as one a power cut emptied, counts as missing.
func read(taskDir, id string) (*Record, error) {
	b, err := os.ReadFile(filepath.Join(folder(taskDir), id+ext))
	if err != nil {
		return nil, err
	}
	r := &Record{}
	if _, err := toml.Decode(string(b), r); err != nil || r.Started.IsZero() {
		return nil, fmt.Errorf("session %s: %w", id, fs.ErrNotExist)
	}
	r.ID = id
	return r, nil
}

func write(taskDir string, r *Record) error {
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	enc.Indent = ""
	if err := enc.Encode(r); err != nil {
		return err
	}
	return fsx.WriteFileNoSync(filepath.Join(folder(taskDir), r.ID+ext), buf.Bytes(), 0o644)
}

// readAll returns the readable records, newest first.
func readAll(taskDir string) ([]*Record, error) {
	entries, err := os.ReadDir(folder(taskDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var recs []*Record
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ext)
		if !ok || checkID(id) != nil {
			continue
		}
		if r, err := read(taskDir, id); err == nil {
			recs = append(recs, r)
		}
	}
	slices.SortFunc(recs, func(a, b *Record) int {
		return cmp.Or(b.Started.Compare(a.Started), cmp.Compare(a.ID, b.ID))
	})
	return recs, nil
}
