// Package prompt assembles role prompts from the embedded sections in
// prompts/ plus config facts (design §11).
package prompt

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/repo"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
)

// Roles mh prints prompts for.
const (
	RoleCoordinator     = "coordinator"
	RoleReviewer        = "reviewer"
	RoleBuilder         = "builder"
	RoleExplorer        = "explorer"
	RoleTaskSummary     = "task-summary"
	RoleFindTaskRepos   = "find-task-repos"
	RoleCleanupBranches = "cleanup-branches"
)

// Roles lists every role, in display order.
var Roles = []string{RoleCoordinator, RoleReviewer, RoleBuilder, RoleExplorer, RoleTaskSummary, RoleFindTaskRepos, RoleCleanupBranches}

// TaskIndependent reports whether the role is about no task, so that mh looks for none.
func TaskIndependent(role string) bool {
	return role == RoleFindTaskRepos || role == RoleCleanupBranches
}

// InAnySession reports whether the role runs in whichever session asks for it.
func InAnySession(role string) bool { return role == RoleTaskSummary || TaskIndependent(role) }

// agentCommand is how the coordinator starts a role as a process (design M2.5 §6.1).
const agentCommand = "mh agent run "

// Data is the template data contract (design §11.3).
type Data struct {
	Role       string
	Version    string
	Identity   Identity
	Paths      Paths
	Models     Models
	Builder    Agent
	Explorer   Agent
	Reviewer   Agent
	Tracker    Tracker // the task's, or the config's [tracker] without a task
	Repos      []Repo
	Resolution Resolution
	Task       *Task
	Type       *tasktype.Type // the task's; see TaskType
	Step       int
	Harness    string
	Layers     *Layers // the user's customizations; nil means none
	Definition bool    // for a generated subagent definition, which outlives changes to the worktrees
	Process    bool    // for a role that runs as a separate process
	Recorded   bool    // for the coordinator: mh has a record of this session, so its hooks work

	// For the coordinator only: a phase or PhaseAll, whether to leave out the
	// core, and why the phase is unknown, if it is.
	Phase        string
	PhaseOnly    bool
	PhaseWarning string

	// The config's trackers besides Tracker, except those of kind none.
	OtherTrackers []Tracker
}

// TaskType returns the type whose prompts these are: development without a task.
func (d Data) TaskType() *tasktype.Type {
	if d.Type == nil {
		return tasktype.Development
	}
	return d.Type
}

// HasSteps reports whether a task of the type records steps.
func (d Data) HasSteps() bool { return d.TaskType().HasKey(tasktype.KeySteps) }

type Identity struct{ DisplayName, GithubOwner, ReviewMarker string }

type Paths struct{ CodeDir, TasksDir string }

// Models are the subagent models as the coordinator's harness names them. Empty
// means the coordinator's model. They mean nothing for a role that's a process.
type Models struct{ Builder, Explorer string }

// Agent is how a role that the coordinator starts runs. Model is as configured,
// with aliases resolved. Command and Timeout are for processes.
type Agent struct{ Role, Harness, Model, RunAs, Command, Timeout string }

func (a Agent) IsProcess() bool { return a.RunAs == config.RunProcess }

// Tracker is a tracker of the config, or of kind none for a task whose type has none. From
// and Mixed are as in task.TrackerChoice, and empty for one of the OtherTrackers.
type Tracker struct {
	Name, Kind, DefaultTeam, DefaultRepo, IDPattern, URLTemplate string
	From                                                         string
	Mixed                                                        []string
}

type Repo struct {
	Name, Label, Path, Kind, DefaultBranch, Delivery, MergeStyle, Stacking string
	FinalReview, SlowInit, Scoping                                         bool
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
	GitHubIssues        []string // those of Issues that are GitHub issues
	Source, Playbook    string
	Worktrees           []Worktree
}

type Worktree struct {
	Dir, Path, Repo, Branch, Base, Delivery, DefaultBranch, Stacking string
	SlowInit                                                         bool
	// PR and Head, its recorded commit, are set for a pull request's worktree, which has no Branch.
	PR   int
	Head string
	// Branches are the recorded branches that share the folder with Branch, as text, or "".
	Branches string
}

// Input is what NewData needs besides the config.
type Input struct {
	Role, Version string
	Step          int
	Cwd           string
	Resolution    *task.Resolution // nil when no lookup ran
	Repos         []repo.Info      // the config's repo.List, or nil to make it
}

// NewData builds the template data. The task comes from a Found resolution of
// a managed task. Most callers want Build, which also finds the task.
func NewData(ctx context.Context, l *config.Loaded, in Input) *Data {
	c := l.Config
	d := &Data{
		Role:       in.Role,
		Version:    in.Version,
		Identity:   Identity{c.Identity.DisplayName, c.Identity.GithubOwner, c.Identity.ReviewMarker},
		Paths:      Paths{c.Paths.CodeDir, c.Paths.TasksDir},
		Models:     Models{l.Models.Builder, l.Models.Explorer},
		Builder:    newAgent(l, RoleBuilder),
		Explorer:   newAgent(l, RoleExplorer),
		Reviewer:   newAgent(l, RoleReviewer),
		Resolution: Resolution{Status: task.None, Cwd: in.Cwd},
		Step:       in.Step,
		Harness:    c.RoleHarness(in.Role),
	}
	d.setTrackers(c, nil)

	branches := map[string]string{}
	repos := in.Repos
	if repos == nil {
		repos = repo.List(ctx, c)
	}
	for _, i := range repos {
		r := c.Repos[i.Name]
		branches[i.Name] = i.DefaultBranch
		d.Repos = append(d.Repos, Repo{
			Name: i.Name, Label: i.Label, Path: i.Path, Kind: i.Kind,
			DefaultBranch: i.DefaultBranch, Delivery: i.Delivery,
			MergeStyle: r.MergeStyle, Stacking: r.Stacking, FinalReview: r.FinalReview,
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
	d.Type = f.TaskType()
	t := &Task{
		Name: f.Name, FullName: e.FullName(), Dir: e.Dir,
		Issues: f.Issues, Source: f.Source, Playbook: f.Playbook,
	}
	if t.Playbook == "" {
		t.Playbook = d.Type.DefaultPlaybook
	}
	for _, ref := range f.Issues {
		if task.IsGitHubIssue(ref) {
			t.GitHubIssues = append(t.GitHubIssues, ref)
		}
	}
	for _, w := range f.Worktrees {
		wt := Worktree{
			Dir: w.Dir, Path: filepath.Join(e.Dir, w.Dir), Repo: w.Repo,
			Branch: w.Branch, Base: w.Base, DefaultBranch: branches[w.Repo],
			PR: w.PR, Head: w.Head,
		}
		if r := c.Repos[w.Repo]; r != nil {
			wt.Delivery, wt.Stacking, wt.SlowInit = r.Delivery, r.Stacking, r.SlowInit
		}
		wt.Branches = sharedBranches(f.Branches, w.Dir)
		t.Worktrees = append(t.Worktrees, wt)
	}
	d.Task = t
	d.setTrackers(c, f)
	return d
}

// sharedBranches lists the recorded branches that share the worktree dir, oldest first,
// as in "`b` from `a`, `c` from `b`".
func sharedBranches(branches []task.Branch, dir string) string {
	var list []string
	for _, b := range branches {
		if b.Repo == dir {
			list = append(list, "`"+b.Branch+"` from `"+b.Base+"`")
		}
	}
	return strings.Join(list, ", ")
}

// setTrackers sets the trackers for the task with the task.toml f, or for no task.
func (d *Data) setTrackers(c *config.Config, f *task.File) {
	choice := task.TrackerOf(c, f)
	d.Tracker = newTracker(choice.Name, choice.Tracker)
	d.Tracker.From, d.Tracker.Mixed = choice.From, choice.Mixed
	d.OtherTrackers = nil
	if choice.Name == "" {
		return
	}
	for _, name := range c.TrackerNames() {
		if t, ok := c.TrackerNamed(name); ok && name != choice.Name && t.Kind != "none" {
			d.OtherTrackers = append(d.OtherTrackers, newTracker(name, t))
		}
	}
}

func newTracker(name string, t config.Tracker) Tracker {
	return Tracker{Name: name, Kind: t.Kind, DefaultTeam: t.DefaultTeam, DefaultRepo: t.DefaultRepo, IDPattern: t.IDPattern, URLTemplate: t.URLTemplate}
}

func newAgent(l *config.Loaded, role string) Agent {
	r := l.Config.Role(role)
	return Agent{
		Role: role, Harness: l.Config.RoleHarness(role), Model: l.Config.ResolveModel(r.Model),
		RunAs: l.RunMode(role).As, Command: agentCommand + role, Timeout: r.Timeout,
	}
}

// Delivers reports whether one of the task's repos has the delivery how. Without
// a task, or a worktree whose repo is configured, it goes by the configured repos.
func (d Data) Delivers(how string) bool {
	return d.anyRepo(func(delivery, _ string) bool { return delivery == how })
}

// Stacks reports whether one of the repos that Delivers looks at is delivered by
// pull request, with the stacking how.
func (d Data) Stacks(how string) bool {
	return d.anyRepo(func(delivery, stacking string) bool { return delivery == "pr" && stacking == how })
}

func (d Data) anyRepo(ok func(delivery, stacking string) bool) bool {
	configured := false
	if d.Task != nil {
		for _, w := range d.Task.Worktrees {
			if w.Delivery != "" && ok(w.Delivery, w.Stacking) {
				return true
			}
			configured = configured || w.Delivery != ""
		}
	}
	return !configured && slices.ContainsFunc(d.Repos, func(r Repo) bool { return ok(r.Delivery, r.Stacking) })
}

// Agents returns the roles that the coordinator starts in a task of the type.
func (d Data) Agents() []Agent {
	return slices.DeleteFunc([]Agent{d.Builder, d.Explorer, d.Reviewer}, func(a Agent) bool { return !d.TaskType().HasRole(a.Role) })
}

// RolesAs names the roles that run as runAs, as in "builders and explorers", or
// returns "" if there are none.
func (d Data) RolesAs(runAs string) string {
	var names []string
	for _, a := range d.Agents() {
		if a.RunAs == runAs {
			names = append(names, a.Role+"s")
		}
	}
	return enumerate(names, "and")
}

// SubagentNames names the generated definitions of the roles that are subagents,
// as in "`mh-builder` or `mh-explorer`".
func (d Data) SubagentNames() string {
	var names []string
	for _, a := range d.Agents() {
		if a.RunAs == config.RunSubagent {
			names = append(names, "`mh-"+a.Role+"`")
		}
	}
	return enumerate(names, "or")
}

func enumerate(names []string, conjunction string) string {
	if n := len(names); n > 1 {
		return strings.Join(names[:n-1], ", ") + " " + conjunction + " " + names[n-1]
	}
	return strings.Join(names, "")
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
