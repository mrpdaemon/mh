package events

import "encoding/json"

// Data for the types mh writes so far. Field names are part of the public
// interface (docs/events.md): renaming one needs a new Version.

// TaskCreatedData is task.created's data: the task's issues when it was created.
type TaskCreatedData struct {
	Source   string   `json:"source"`
	Issues   []string `json:"issues"`
	Playbook string   `json:"playbook"`
}

func (d TaskCreatedData) MarshalJSON() ([]byte, error) {
	type plain TaskCreatedData
	d.Issues = nonNil(d.Issues)
	return marshal(plain(d))
}

// Worktree outcomes.
const (
	OutcomeReady   = "ready"
	OutcomeReused  = "reused"
	OutcomeAdopted = "adopted"
)

// WorktreeAddedData is worktree.added's data. Adopted worktrees have no base.
type WorktreeAddedData struct {
	Dir     string `json:"dir"`
	Repo    string `json:"repo"`
	Branch  string `json:"branch"`
	Base    string `json:"base,omitempty"`
	BaseSHA string `json:"base_sha,omitempty"`
	Outcome string `json:"outcome"`
}

// IssuesAddedData is issues.added's data.
type IssuesAddedData struct {
	IDs []string `json:"ids"`
}

func (d IssuesAddedData) MarshalJSON() ([]byte, error) {
	type plain IssuesAddedData
	d.IDs = nonNil(d.IDs)
	return marshal(plain(d))
}

// RunStartedData is run.started's data. PID is the mh agent run process's own.
type RunStartedData struct {
	Role    string `json:"role"`
	Harness string `json:"harness"`
	Model   string `json:"model"`
	Brief   string `json:"brief"`
	Out     string `json:"out"`
	Resume  bool   `json:"resume"`
	PID     int    `json:"pid"`
}

// RunFinishedData is run.finished's data. Findings is nil when the summary
// has no counts line, and Usage is the harness's raw usage JSON, if any.
type RunFinishedData struct {
	Out       string          `json:"out"`
	Session   string          `json:"session"`
	DurationS int64           `json:"duration_s"`
	Findings  *Findings       `json:"findings,omitempty"`
	Usage     json.RawMessage `json:"usage,omitempty"`
}

// Findings are the counts from a findings file's summary.
type Findings struct {
	High   int `json:"high"`
	Medium int `json:"medium"`
	Low    int `json:"low"`
}

// RunFailedData is run.failed's data.
type RunFailedData struct {
	Out     string `json:"out"`
	Reason  string `json:"reason"`
	Session string `json:"session"`
}

// ArchivedData is archived's data, appended in the moved folder.
type ArchivedData struct {
	OriginalPath string `json:"original_path"`
	Dest         string `json:"dest"`
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
