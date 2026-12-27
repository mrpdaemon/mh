package agentrun

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/prompt"
)

// finalReviewPattern matches the findings files, always in notes/, that make a run a final review.
const finalReviewPattern = "final-review*.md"

// Review is the state of a final review.
type Review struct {
	RunStatus
	Heads    map[string]WorktreeHead // nil unless the run finished and has a current record
	Warnings []string                // the run's own, such as "HEAD or status changed during the run"
}

// FinalReview returns the last reviewer run, in any state, whose findings file
// is notes/final-review*.md, or nil. evs are all of the task's events.
func FinalReview(taskDir string, evs []events.Event) (*Review, error) {
	runs, _ := Runs(taskDir, evs)
	for _, r := range runs {
		name := filepath.Base(r.Out)
		// An unknown role counts, or an earlier review would pass for the last one.
		if ok, _ := filepath.Match(finalReviewPattern, name); !ok || r.Role != "" && r.Role != prompt.RoleReviewer {
			continue
		}
		rv := &Review{RunStatus: r}
		var rec Record
		path := StatePaths(taskDir, r.Out).Record
		if _, err := toml.DecodeFile(path, &rec); errors.Is(err, fs.ErrNotExist) {
			return rv, nil
		} else if err != nil {
			return nil, fmt.Errorf("run record %s: %w", path, err)
		}
		// Writing the last run's record can fail, which leaves an earlier run's.
		if rec.Finished.Before(lastStarted(evs, name)) {
			return rv, nil
		}
		rv.Warnings = rec.Warnings
		if r.State == StateFinished {
			rv.Heads = rec.Worktrees
		}
		return rv, nil
	}
	return nil, nil
}

// lastStarted is when the last logged run for the findings file name started, or began to wait, or zero.
func lastStarted(evs []events.Event, name string) time.Time {
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type != events.RunStarted && evs[i].Type != events.RunWaiting {
			continue
		}
		var d struct{ Out string }
		if json.Unmarshal(evs[i].Data, &d) == nil && filepath.Base(d.Out) == name {
			return evs[i].TS.Time
		}
	}
	return time.Time{}
}
