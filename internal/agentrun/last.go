package agentrun

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/prompt"
)

// lastRun is the last run for a file name of --out, in any state. Its fields are
// empty if there was none, or if mh can't tell.
type lastRun struct{ role, harness, worktree string }

// findLastRun reads the run record, and the event log for a later run that left
// no record, such as one that's still going.
func findLastRun(taskDir, out string) (lastRun, error) {
	var rec Record
	if _, err := toml.DecodeFile(StatePaths(taskDir, out).Record, &rec); err != nil {
		rec = Record{} // missing, or broken and about to be replaced
	}
	last := lastRun{rec.Role, rec.Harness, rec.Worktree}
	log, err := events.Read(taskDir, 0)
	if err != nil {
		return last, err
	}
	finished := rec.Finished.Truncate(time.Millisecond) // as precise as an event's time
	for _, ev := range log.Events {
		if ev.Type != events.RunStarted && ev.Type != events.RunWaiting || ev.TS.Before(finished) {
			continue
		}
		var d events.RunStartedData
		if json.Unmarshal(ev.Data, &d) != nil || filepath.Base(d.Out) != filepath.Base(out) {
			continue
		}
		last.role = d.Role
		if ev.Type == events.RunStarted { // run.waiting has neither
			last.harness, last.worktree = d.Harness, d.Worktree
		}
	}
	return last, nil
}

// sameSession reports whether r can continue the last run's session, as far as mh can tell.
func (last lastRun) sameSession(r *run) bool {
	return last.harness == "" || last.harness == r.harnessName && last.worktree == r.worktree
}

// checkLastRun refuses a run that would mix with the last one for the same --out,
// and finds the session to resume.
func (r *run) checkLastRun(last lastRun) error {
	name := filepath.Base(r.out)
	if last.role != "" && last.role != r.req.Role {
		return fmt.Errorf("--out %s: the last run for it was the %s's; pick another name for the %s", r.req.Out, last.role, r.req.Role)
	}
	if !r.req.Resume {
		return nil
	}
	if !last.sameSession(r) {
		was, now := "in "+last.harness, "in "+r.harnessName
		if last.harness == r.harnessName {
			was, now = "in worktree "+last.worktree, "for "+r.worktree
		}
		earlier := "report"
		if r.req.Role == prompt.RoleReviewer {
			earlier = "findings"
		}
		return fmt.Errorf("--resume: the last run for %s was %s, and this one is %s; run without --resume, and name the earlier %s in the brief", name, was, now, earlier)
	}
	if !r.adapter.UsesSession() {
		return fmt.Errorf("--resume: harness %q never passes {session}, so it can't resume a run", r.harnessName)
	}
	s, err := os.ReadFile(r.paths.Session)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if r.session = strings.TrimSpace(string(s)); r.session == "" {
		return fmt.Errorf("--resume: no saved session for %s (the earlier run may have failed); run again without --resume", name)
	}
	return nil
}
