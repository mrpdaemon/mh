// Package prompt assembles role prompts from the embedded sections in
// prompts/ plus config facts (design §11).
package prompt

import (
	"context"
	"path/filepath"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/task"
)

// Roles mh prints prompts for.
const (
	RoleCoordinator   = "coordinator"
	RoleReviewer      = "reviewer"
	RoleBuilder       = "builder"
	RoleExplorer      = "explorer"
	RoleTaskSummary   = "task-summary"    // runs in whichever session asks for it
	RoleFindTaskRepos = "find-task-repos" // runs in whichever session asks for it
)

// Roles lists every role, in display order.
var Roles = []string{RoleCoordinator, RoleReviewer, RoleBuilder, RoleExplorer, RoleTaskSummary, RoleFindTaskRepos}

// DefaultPlaybook is used when a task doesn't name one.
const DefaultPlaybook = "coordinated"

// ReviewerCommand is how agents start a review (design §13.3).
const ReviewerCommand = "mh agent run reviewer"

// Data is the template data contract (design §11.3).
type Data struct {
	Role       string
	Version    string
	Identity   Identity
	Paths      Paths
	Models     Models
	Reviewer   Reviewer
	Tracker    Tracker
	Repos      []Repo
	Resolution Resolution
	Task       *Task
	Step       int
	Harness    string
	Layers     *Layers // the user's customizations; nil means none
	Definition bool    // for a generated subagent definition, which outlives changes to the worktrees

	// For the coordinator only: a phase or PhaseAll, whether to leave out the
	// core, and why the phase is unknown, if it is.
	Phase        string
	PhaseOnly    bool
	PhaseWarning string
}

type Identity struct{ DisplayName, GithubOwner, ReviewMarker string }

type Paths struct{ CodeDir, TasksDir string }

// Models are the subagent models as the coordinator's harness names them.
type Models struct{ Builder, Explorer string }

type Reviewer struct{ Harness, Model, Command, Timeout string }

type Tracker struct{ Kind, DefaultTeam, IDPattern, URLTemplate string }

type Repo struct {
	Name, Label, Path, Kind, DefaultBranch, Delivery, MergeStyle string
	FinalReview, SlowInit, Scoping                               bool
}

// Resolution is how mh looked for the task: Cwd is the working directory, and
// Matches the names of the tasks found.
type Resolution struct {
	Status, Cwd string
	Matches     []string
}

type Task struct {
	Name, FullName, Dir string
	Issues              []string
	Source, Playbook    string
	Worktrees           []Worktree
}

type Worktree struct {
	Dir, Path, Repo, Branch, Base, Delivery, DefaultBranch string
	SlowInit                                               bool
}

// Input is what NewData needs besides the config.
type Input struct {
	Role, Version string
	Step          int
	Cwd           string
	Resolution    *task.Resolution // nil when no lookup ran
}

// NewData builds the template data. The task comes from a Found resolution of
// a managed task. Most callers want Build, which also finds the task.
func NewData(ctx context.Context, l *config.Loaded, in Input) *Data {
	c := l.Config
	d := &Data{
		Role:     in.Role,
		Version:  in.Version,
		Identity: Identity{c.Identity.DisplayName, c.Identity.GithubOwner, c.Identity.ReviewMarker},
		Paths:    Paths{c.Paths.CodeDir, c.Paths.TasksDir},
		Models:   Models{l.Models.Builder, l.Models.Explorer},
		Reviewer: Reviewer{
			Harness: c.Roles.Reviewer.Harness,
			Model:   c.ResolveModel(c.Roles.Reviewer.Model),
			Command: ReviewerCommand,
			Timeout: c.Roles.Reviewer.Timeout,
		},
		Tracker:    Tracker{c.Tracker.Kind, c.Tracker.DefaultTeam, c.Tracker.IDPattern, c.Tracker.URLTemplate},
		Resolution: Resolution{Status: task.None, Cwd: in.Cwd},
		Step:       in.Step,
		Harness:    harnessFor(c, in.Role),
	}

	branches := map[string]string{}
	for _, i := range repo.List(ctx, c) {
		r := c.Repos[i.Name]
		branches[i.Name] = i.DefaultBranch
		d.Repos = append(d.Repos, Repo{
			Name: i.Name, Label: i.Label, Path: i.Path, Kind: i.Kind,
			DefaultBranch: i.DefaultBranch, Delivery: i.Delivery,
			MergeStyle: r.MergeStyle, FinalReview: r.FinalReview,
			SlowInit: r.SlowInit, Scoping: r.Scoping,
		})
	}

	res := in.Resolution
	if res == nil {
		return d
	}
	d.Resolution.Status = res.Status
	for _, m := range res.Matches {
		d.Resolution.Matches = append(d.Resolution.Matches, m.Name)
	}
	if res.Status != task.Found || len(res.Matches) != 1 || res.Matches[0].Entry == nil || res.Matches[0].Entry.File == nil {
		return d
	}
	e := res.Matches[0].Entry
	f := e.File
	t := &Task{
		Name: f.Name, FullName: e.FullName(), Dir: e.Dir,
		Issues: f.Issues, Source: f.Source, Playbook: f.Playbook,
	}
	if t.Playbook == "" {
		t.Playbook = DefaultPlaybook
	}
	for _, w := range f.Worktrees {
		wt := Worktree{
			Dir: w.Dir, Path: filepath.Join(e.Dir, w.Dir), Repo: w.Repo,
			Branch: w.Branch, Base: w.Base, DefaultBranch: branches[w.Repo],
		}
		if r := c.Repos[w.Repo]; r != nil {
			wt.Delivery, wt.SlowInit = r.Delivery, r.SlowInit
		}
		t.Worktrees = append(t.Worktrees, wt)
	}
	d.Task = t
	return d
}

// ScopingRepos returns registered repos included in scoping, preserving order.
func (d Data) ScopingRepos() []Repo {
	var out []Repo
	for _, r := range d.Repos {
		if r.Scoping {
			out = append(out, r)
		}
	}
	return out
}

// SkippedRepos returns registered repos excluded from scoping, preserving order.
func (d Data) SkippedRepos() []Repo {
	var out []Repo
	for _, r := range d.Repos {
		if !r.Scoping {
			out = append(out, r)
		}
	}
	return out
}

// harnessFor returns the harness a role runs in. Builders and explorers are
// subagents of the coordinator, so they share its harness.
func harnessFor(c *config.Config, role string) string {
	if role == RoleReviewer {
		return c.Roles.Reviewer.Harness
	}
	return c.Roles.Coordinator.Harness
}
