package hook

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
)

const (
	logName = "hooks.log"
	maxLog  = 1 << 20

	maxLogEntry = 2 << 10 // room for a panic's innermost frames
)

// writeLog appends the call's errors to .mh/hooks.log, one line each. Outside
// a task there's nowhere to write them.
func (r *run) writeLog() {
	if len(r.errs) == 0 || !r.managed {
		return
	}
	id := "-"
	if session.ValidID(r.payload.SessionID) {
		id = r.payload.SessionID
	}
	var b strings.Builder
	for _, err := range r.errs {
		entry := fmt.Sprintf("%s %s %s: %v", r.in.Now.UTC().Format(time.RFC3339), cmp.Or(r.in.Event, "-"), id, err)
		b.WriteString(events.Truncate(strings.Join(strings.Fields(entry), " "), maxLogEntry) + "\n")
	}
	path := filepath.Join(r.taskDir, task.MetaDir, logName)
	rotate(path)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(b.String())
}

func rotate(path string) {
	full := func() bool {
		fi, err := os.Stat(path)
		return err == nil && fi.Size() > maxLog
	}
	if !full() {
		return
	}
	// Locking the log itself: a call that waited for one another call has just
	// moved away then sees the new, small file.
	_ = fsx.WithLock(path, func() error {
		if !full() {
			return nil
		}
		return os.Rename(path, path+".1")
	})
}
