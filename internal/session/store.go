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

// IDs become file names, so they can't hold separators or start with a dot. fx's
// can start with - or _.
var idRE = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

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

// All returns the task's sessions, ended ones too, newest first. Unlike List,
// it neither locks nor writes. Unreadable records are left out.
func All(taskDir string) ([]*Record, error) {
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

// Live is All without the sessions that no longer run.
func Live(taskDir string) ([]*Record, error) {
	recs, err := All(taskDir)
	return slices.DeleteFunc(recs, func(r *Record) bool { return !r.Live() }), err
}

// Claim makes session id the task's coordinator, unless another one is live:
// then id becomes an extra session, and Claim returns the other. task is the
// full name, for the event. A holder counts even when there's also an error.
func Claim(taskDir, task, id string) (holder *Record, err error) {
	if err := checkID(id); err != nil {
		return nil, err
	}
	err = withLock(taskDir, func() error {
		r, err := read(taskDir, id)
		if err != nil {
			return err
		}
		recs, err := All(taskDir)
		if err != nil {
			return err
		}
		role := RoleCoordinator
		if holder = Holder(recs, id); holder != nil {
			role = RoleExtra
		}
		if r.Role == role {
			return nil
		}
		r.Role = role
		if err := write(taskDir, r); err != nil || holder != nil {
			return err
		}
		return logEvent(taskDir, task, id, time.Now(), events.SessionClaimed, events.SessionClaimedData{Role: role})
	})
	return holder, err
}

// MarkRolesChanged has the hooks tell the task's coordinator sessions that its
// roles changed. Ended ones count, since they can be reopened. It returns the live
// coordinator, or nil. One that runs in process caller isn't marked, and self is
// true, even with an error: the caller can tell it directly.
func MarkRolesChanged(taskDir string, caller procx.Proc) (live *Record, self bool, err error) {
	recs, err := All(taskDir)
	if err != nil {
		return nil, false, err
	}
	live = Coordinator(recs)
	callerID := ""
	// By session, since the process may have run others before, such as before /clear.
	if own := ByProcess(recs, caller); own != nil && own.Role == RoleCoordinator {
		live, self, callerID = own, true, own.ID
	}
	unmarked := func(r *Record) bool {
		return r.Role == RoleCoordinator && r.ID != callerID && !r.RolesChanged
	}
	if !slices.ContainsFunc(recs, unmarked) {
		return live, self, nil
	}
	return live, self, withLock(taskDir, func() error {
		recs, err := All(taskDir)
		if err != nil {
			return err
		}
		var errs []error
		for _, r := range recs {
			if unmarked(r) {
				r.RolesChanged = true
				errs = append(errs, write(taskDir, r))
			}
		}
		return errors.Join(errs...)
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
		replaced := p.PID != 0 && r.ID != id && r.open() && r.runs(p)
		return replaced || dead(r)
	})
	return err
}

func dead(r *Record) bool { return r.Ended.IsZero() && !r.Live() }

// sweep ends every stale record as gone, logging session.ended for each. It
// takes the lock only when there's one to end.
func sweep(taskDir, task string, stale func(*Record) bool) ([]*Record, error) {
	recs, err := All(taskDir)
	if err != nil || !slices.ContainsFunc(recs, stale) {
		return recs, err
	}
	err = withLock(taskDir, func() error {
		locked, err := All(taskDir)
		if err != nil {
			return err
		}
		recs = locked
		var errs []error
		for _, r := range recs {
			if stale(r) {
				errs = append(errs, end(taskDir, task, r, ReasonGone))
			}
		}
		return errors.Join(errs...)
	})
	return recs, err
}

// end ends r and logs it, with the lock held. It's saved before it's logged, so
// a failing write can't log it every time, and r changes only once it's saved.
func end(taskDir, task string, r *Record, reason string) error {
	now, ended := time.Now(), *r
	ended.End(reason, now)
	if err := write(taskDir, &ended); err != nil {
		return err
	}
	*r = ended
	return logEvent(taskDir, task, r.ID, now, events.SessionEnded, events.SessionEndedData{Reason: reason})
}

func logEvent(taskDir, task, id string, now time.Time, typ string, data any) error {
	ev, err := events.New(task, typ, data)
	if err != nil {
		return err
	}
	ev.Session, ev.TS = id, events.Time{Time: now}
	return events.Append(taskDir, ev)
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
