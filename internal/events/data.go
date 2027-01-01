package events

import (
	"encoding/json"
	"time"
)

// Data for the types mh writes or builds so far. Field names are part of the
// public interface (docs/events.md): renaming one needs a new Version.

// TaskCreatedData is task.created's data: the task's issues when it was created.
type TaskCreatedData struct {
	Type     string   `json:"type,omitempty"`
	Source   string   `json:"source"`
	Issues   []string `json:"issues"`
	Playbook string   `json:"playbook"`
	Tracker  string   `json:"tracker,omitempty"`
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

// WorktreeAddedData is worktree.added's data. Adopted worktrees have no base, and a pull
// request's has PR and Head in place of a branch.
type WorktreeAddedData struct {
	Dir     string `json:"dir"`
	Repo    string `json:"repo"`
	Branch  string `json:"branch"`
	Base    string `json:"base,omitempty"`
	BaseSHA string `json:"base_sha,omitempty"`
	PR      int    `json:"pr,omitempty"`
	Head    string `json:"head,omitempty"`
	Outcome string `json:"outcome"`
}

// WorktreeRemovedData is worktree.removed's data. Branch is the recorded one, and
// Branches are those that were deleted.
type WorktreeRemovedData struct {
	Dir          string          `json:"dir"`
	Repo         string          `json:"repo"`
	Branch       string          `json:"branch"`
	Branches     []DeletedBranch `json:"branches"`
	DetachedHead string          `json:"detached_head,omitempty"`
	Autostash    string          `json:"autostash,omitempty"`
	Forced       bool            `json:"forced"`
}

func (d WorktreeRemovedData) MarshalJSON() ([]byte, error) {
	type plain WorktreeRemovedData
	d.Branches = nonNil(d.Branches)
	return marshal(plain(d))
}

// BranchAddedData is branch.added's data. Dir is the worktree that got the branch.
type BranchAddedData struct {
	Repo    string `json:"repo"`
	Dir     string `json:"dir"`
	Branch  string `json:"branch"`
	Base    string `json:"base"`
	BaseSHA string `json:"base_sha"`
}

// BranchMovedData is branch.moved's data. From and To are commit IDs, and Number is the
// pull request's.
type BranchMovedData struct {
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	From   string `json:"from"`
	To     string `json:"to"`
	Number int    `json:"number"`
}

// DeletedBranch is a branch that mh deleted, and the commit it was at.
type DeletedBranch struct {
	Name string `json:"name"`
	SHA  string `json:"sha"`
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

// RolesChangedData is roles.changed's data.
type RolesChangedData struct {
	From RecordedRoles `json:"from"`
	To   RecordedRoles `json:"to"`
}

// RecordedRoles are a task's profile and role overrides, by role and key, and its
// copy of the default profile, if it has one.
type RecordedRoles struct {
	Profile        string                       `json:"profile"`
	Roles          map[string]map[string]string `json:"roles"`
	DefaultProfile *RecordedProfile             `json:"default_profile,omitempty"`
}

// RecordedProfile is a profile as a task recorded it, by role and key.
type RecordedProfile struct {
	Name  string                       `json:"name"`
	Roles map[string]map[string]string `json:"roles"`
}

// TrackerChangedData is tracker.changed's data: the names that the task recorded,
// or "" for none.
type TrackerChangedData struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// SessionStartedData is session.started's data. PID is the harness process, or
// 0 when it wasn't found; Pane is its tmux pane, if any.
type SessionStartedData struct {
	Harness    string `json:"harness"`
	Role       string `json:"role"`
	Source     string `json:"source"`
	Transcript string `json:"transcript"`
	PID        int    `json:"pid"`
	Pane       string `json:"pane"`
}

// SessionClaimedData is session.claimed's data. The event's Session is the one
// that claimed the role.
type SessionClaimedData struct {
	Role string `json:"role"`
}

// SessionEndedData is session.ended's data. The event's Session is the one that
// ended, whoever noticed.
type SessionEndedData struct {
	Reason string `json:"reason"`
}

// PermissionRequestedData is permission.requested's data. Without a tool, mh
// doesn't know who asks; with only a tool, it's the session itself.
type PermissionRequestedData struct {
	Message   string `json:"message"`
	Tool      string `json:"tool,omitempty"`
	AgentType string `json:"agent_type,omitempty"`
}

// DocsEditedData is docs.edited's data: the task documents the user changed
// since the last snapshot.
type DocsEditedData struct {
	Files []string `json:"files"`
}

func (d DocsEditedData) MarshalJSON() ([]byte, error) {
	type plain DocsEditedData
	d.Files = nonNil(d.Files)
	return marshal(plain(d))
}

// FrontmatterInvalidData is frontmatter.invalid's data: the first 10 errors at
// most, worded for the agent.
type FrontmatterInvalidData struct {
	Errors []string `json:"errors"`
}

func (d FrontmatterInvalidData) MarshalJSON() ([]byte, error) {
	type plain FrontmatterInvalidData
	d.Errors = nonNil(d.Errors)
	return marshal(plain(d))
}

// Reasons of run.waiting.
const (
	WaitPlace = "place" // all of the service's max_parallel places are taken
	WaitStart = "start" // the service isn't up yet
)

// RunWaitingData is run.waiting's data. PID is the mh agent run process's own.
type RunWaitingData struct {
	Role    string `json:"role"`
	Out     string `json:"out"`
	Service string `json:"service"`
	Reason  string `json:"reason"`
	PID     int    `json:"pid"`
}

// RunStartedData is run.started's data. Worktree and Step are a builder's, and
// PID is the mh agent run process's own, or the harness's if RunAs is a subagent.
type RunStartedData struct {
	Role     string `json:"role"`
	RunAs    string `json:"run_as,omitempty"`
	Harness  string `json:"harness"`
	Model    string `json:"model"`
	Brief    string `json:"brief"`
	Out      string `json:"out"`
	Resume   bool   `json:"resume"`
	Worktree string `json:"worktree,omitempty"`
	Step     int    `json:"step,omitempty"`
	PID      int    `json:"pid"`
}

// RunFinishedData is run.finished's data. Findings is nil when the summary
// has no counts line, Commits is nil unless a builder ran, and Usage is the
// harness's raw usage JSON, if any.
type RunFinishedData struct {
	Out       string          `json:"out"`
	Session   string          `json:"session"`
	DurationS int64           `json:"duration_s"`
	Findings  *Findings       `json:"findings,omitempty"`
	Commits   *int            `json:"commits,omitempty"`
	Usage     json.RawMessage `json:"usage,omitempty"`
}

// Findings are the counts from a findings file's summary.
type Findings struct {
	High   int `json:"high"`
	Medium int `json:"medium"`
	Low    int `json:"low"`
}

// RunFailedData is run.failed's data. Limit is nil unless the harness is out of usage.
type RunFailedData struct {
	Harness string `json:"harness"`
	Model   string `json:"model"`
	Out     string `json:"out"`
	Reason  string `json:"reason"`
	Session string `json:"session"`
	Limit   *Limit `json:"limit,omitempty"`
}

// Limit is a harness's usage limit that a run ran into. Reset is in UTC, and zero if unknown.
type Limit struct {
	Reset time.Time `json:"reset,omitzero" toml:"reset,omitempty"` // in TOML, omitzero is only for numbers
}

// WindDownStartedData is winddown.started's data. Since is the mark's time.
type WindDownStartedData struct {
	Since Time `json:"since"`
}

// What lifted a wind-down.
const (
	LiftedByUp      = "up"
	LiftedByRun     = "run"
	LiftedBySession = "session"
)

// WindDownLiftedData is winddown.lifted's data.
type WindDownLiftedData struct {
	By string `json:"by"`
}

// TaskFrozenData is task.frozen's data: the mark.
type TaskFrozenData struct {
	Since Time   `json:"since"`
	Note  string `json:"note"`
}

// TaskUnfrozenData is task.unfrozen's data. Since is the removed mark's time, or
// zero if it couldn't be read.
type TaskUnfrozenData struct {
	Since Time `json:"since,omitzero"`
}

// LandedData is landed's data: the landing's entry in .mh/landings.toml, whose
// time is the event's TS. Commits is 0 and Before "" if mh recovered the record.
type LandedData struct {
	Repo          string `json:"repo"`
	Worktree      string `json:"worktree"`
	Branch        string `json:"branch"`
	DefaultBranch string `json:"default_branch"`
	Before        string `json:"before"`
	SHA           string `json:"sha"`
	Commits       int    `json:"commits"`
	Approved      string `json:"approved"`
	Reviewed      string `json:"reviewed"`
}

// ArchivedData is archived's data, appended in the moved folder. AbsorbedBy is
// the full name of the task this one continues in, if any.
type ArchivedData struct {
	OriginalPath string `json:"original_path"`
	Dest         string `json:"dest"`
	AbsorbedBy   string `json:"absorbed_by,omitempty"`
}

// PhaseChangedData is phase.changed's data. From is "" when there was no
// front matter before.
type PhaseChangedData struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// ApprovalRecordedData is approval.recorded's data. Date is YYYY-MM-DD.
type ApprovalRecordedData struct {
	Date string `json:"date"`
}

// StepChangedData is step.changed's data. From is "" for an added step, and To
// for a removed one.
type StepChangedData struct {
	ID       int    `json:"id"`
	Worktree string `json:"worktree"`
	From     string `json:"from"`
	To       string `json:"to"`
}

// WaitingSetData is waiting.set's data.
type WaitingSetData struct {
	Kind    string `json:"kind"`
	Summary string `json:"summary"`
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// PRChangedData is pr.changed's data: what changed about a pull request since mh last
// asked GitHub, and the reviews and comments that are new.
type PRChangedData struct {
	Repo    string     `json:"repo"`
	Branch  string     `json:"branch"`
	Number  int        `json:"number"`
	URL     string     `json:"url"`
	Changes []PRChange `json:"changes"`
	Reviews []PRReview `json:"reviews"`
}

func (d PRChangedData) MarshalJSON() ([]byte, error) {
	type plain PRChangedData
	d.Changes, d.Reviews = nonNil(d.Changes), nonNil(d.Reviews)
	return marshal(plain(d))
}

// PRChange is one changed field. From is "" when mh first sees the pull request.
type PRChange struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// PRReview is a review of a pull request, or a comment on it. Its fields are those of
// github.Remark, which this package can't import.
type PRReview struct {
	Kind     string    `json:"kind"`
	URL      string    `json:"url"`
	Author   string    `json:"author"`
	Own      bool      `json:"own"`
	State    string    `json:"state"`
	Commit   string    `json:"commit"`
	Comments int       `json:"comments"`
	At       time.Time `json:"at"`
}
