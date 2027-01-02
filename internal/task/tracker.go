package task

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
)

// Values of TrackerChoice.From.
const (
	TrackerFromTask    = "task"    // recorded in task.toml
	TrackerFromRepos   = "repos"   // all of the task's repos name it
	TrackerFromDefault = "default" // the config's [tracker]
)

// TrackerChoice is the tracker that a task has, and why. Without a Name, it's that of a
// task whose type has none.
type TrackerChoice struct {
	Name    string
	Tracker config.Tracker
	From    string
	// Mixed has the trackers of the task's repos if they differ, which is why the
	// task has the default one. It's empty if the task has a choice of its own.
	Mixed []string
	// Unknown is a recorded name that the config doesn't have. It's ignored.
	Unknown string
}

// Plain reports whether the task just has [tracker], with nothing to say about it.
func (t TrackerChoice) Plain() bool {
	return t.Name == "" || t.From == TrackerFromDefault && len(t.Mixed) == 0 && t.Unknown == ""
}

// differs reports whether a task that had t now gets another tracker, or gets it
// for another reason.
func (t TrackerChoice) differs(now TrackerChoice) bool {
	return t.Name != now.Name || t.From != now.From || (len(t.Mixed) > 0) != (len(now.Mixed) > 0)
}

func (t TrackerChoice) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Name    string   `json:"name"`
		Kind    string   `json:"kind"`
		From    string   `json:"from"`
		Mixed   []string `json:"mixed"`
		Unknown string   `json:"unknown"`
	}{t.Name, t.Tracker.Kind, t.From, append([]string{}, t.Mixed...), t.Unknown})
}

// TrackerOf returns the tracker of the task with the task.toml f: its own choice,
// else the one that its repos agree on, else [tracker]. A nil f gives [tracker], and a
// task whose type refuses mh task tracker has none.
func TrackerOf(c *config.Config, f *File) TrackerChoice {
	choice := TrackerChoice{Name: config.DefaultTracker, Tracker: c.Tracker, From: TrackerFromDefault}
	if f == nil {
		return choice
	}
	if !f.TaskType().Allows("mh task tracker") {
		return TrackerChoice{Tracker: config.Tracker{Kind: "none"}}
	}
	if f.Tracker != "" {
		if t, ok := c.TrackerNamed(f.Tracker); ok {
			return TrackerChoice{Name: f.Tracker, Tracker: t, From: TrackerFromTask}
		}
		choice.Unknown = f.Tracker
	}
	used := map[string]bool{}
	for _, w := range f.Worktrees {
		if r := c.Repos[w.Repo]; r != nil {
			used[cmp.Or(r.Tracker, config.DefaultTracker)] = true
		}
	}
	names := slices.DeleteFunc(c.TrackerNames(), func(name string) bool { return !used[name] })
	switch {
	case len(names) > 1:
		choice.Mixed = names
	case len(names) == 1 && names[0] != config.DefaultTracker:
		choice.Name, choice.From = names[0], TrackerFromRepos
		choice.Tracker, _ = c.TrackerNamed(names[0])
	}
	return choice
}

// withTracker adds the tracker of the task e, which was read before r's change.
func (r *RepoResult) withTracker(c *config.Config, e *Entry) *RepoResult {
	if f, err := Load(e.Dir); err == nil {
		r.Tracker = new(TrackerOf(c, f))
		r.TrackerChanged = TrackerOf(c, e.File).differs(*r.Tracker)
	}
	return r
}

// TrackerChange is the outcome of SetTracker.
type TrackerChange struct {
	Now      TrackerChoice
	Changed  bool // false if that was recorded already
	Warnings []string
}

// SetTracker records name as a managed task's own choice of tracker, or no choice
// if it's empty. The caller checks that the config has it.
func SetTracker(c *config.Config, e *Entry, name string) (*TrackerChange, error) {
	if err := requireManaged(e); err != nil {
		return nil, err
	}
	res := &TrackerChange{}
	var before, fullName string
	err := Update(e.Dir, func(f *File) error {
		before, fullName = f.Tracker, f.FullName
		f.Tracker = name
		res.Now = TrackerOf(c, f)
		if before == name {
			return errUnchanged
		}
		return nil
	})
	if errors.Is(err, errUnchanged) {
		return res, nil
	} else if err != nil {
		return nil, err
	}
	res.Changed = true
	logWarning(&res.Warnings, e.Dir, fullName, events.TrackerChanged, events.TrackerChangedData{From: before, To: name})
	return res, nil
}

// checkTracker returns an error if o gives a tracker other than the one f records.
// taskDir is only for the message.
func checkTracker(taskDir string, f *File, o NewOptions) error {
	if o.Tracker == "" || o.Tracker == f.Tracker {
		return nil
	}
	recorded := "no tracker"
	if f.Tracker != "" {
		recorded = fmt.Sprintf("tracker %q", f.Tracker)
	}
	return fmt.Errorf("--tracker %s: %s records %s; mh task tracker %s --use %s changes that (nothing was changed)",
		o.Tracker, FilePath(taskDir), recorded, f.nameIn(taskDir), o.Tracker)
}
