// Package config loads mh's layered configuration (design §5): built-in
// defaults, config.toml, config.d/*.toml, MH_SET and --set.
package config

import (
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

//go:embed defaults.toml
var defaultsTOML string

// Default returns the built-in default of a string key as defaults.toml has it,
// with ~ and {variables} unexpanded.
func Default(path ...string) string {
	data := map[string]any{}
	if _, err := toml.Decode(defaultsTOML, &data); err != nil {
		panic(err) // Load would have failed
	}
	v, _ := lookup([]layer{{data: data}}, path...)
	s, _ := v.(string)
	return s
}

// Config is the effective configuration. Paths are absolute after Load.
type Config struct {
	Paths     Paths               `toml:"paths"`
	Identity  Identity            `toml:"identity"`
	Models    map[string]Model    `toml:"models"`
	Branch    Branch              `toml:"branch"`
	Repos     map[string]*Repo    `toml:"repos"`
	Roles     Roles               `toml:"roles"`
	Profiles  map[string]*Profile `toml:"profiles"`
	Tracker   Tracker             `toml:"tracker"`
	Trackers  map[string]*Tracker `toml:"trackers,omitempty"`
	GitHub    GitHub              `toml:"github"`
	Down      Down                `toml:"down"`
	Runner    Runner              `toml:"runner"`
	Harnesses map[string]*Harness `toml:"harnesses"`
	// Services, like Trackers, is left out of what mh prints when there are none.
	Services map[string]*Service `toml:"services,omitempty"`
	// Types has what's configured for a type of task, by its name in tasktype.
	Types map[string]*TypeConfig `toml:"types,omitempty"`
}

// TypeConfig is what a config says about a type of task.
type TypeConfig struct {
	Profile string `toml:"profile"` // for new tasks without --profile; empty: the default profile
}

type Paths struct {
	CodeDir  string `toml:"code_dir"`
	TasksDir string `toml:"tasks_dir"`
	HooksDir string `toml:"hooks_dir"`
	RolesDir string `toml:"roles_dir"`
}

type Identity struct {
	DisplayName  string `toml:"display_name"`
	GithubOwner  string `toml:"github_owner"`
	ReviewMarker string `toml:"review_marker"`
}

// Model is what an alias stands for. In a file it's a string, or a table if it
// needs services.
type Model struct {
	ID    string   `toml:"id"`
	Needs []string `toml:"needs"`
	table bool     // written as a table
}

// UnmarshalTOML takes both forms. Validation reports a table without an ID.
func (m *Model) UnmarshalTOML(v any) error {
	switch v := v.(type) {
	case string:
		*m = Model{ID: v}
		return nil
	case map[string]any:
		*m = Model{table: true}
		if id, ok := v["id"]; ok {
			if m.ID, ok = id.(string); !ok {
				return errors.New("id must be a string")
			}
		}
		if needs, ok := v["needs"]; ok {
			items, ok := needs.([]any)
			for _, item := range items {
				var name string
				if name, ok = item.(string); !ok {
					break
				}
				m.Needs = append(m.Needs, name)
			}
			if !ok {
				return errors.New("needs must be an array of strings")
			}
		}
		return nil
	}
	return errors.New("a model alias must be a string, or a table with id and needs")
}

// Service is something that models or harnesses need running, such as a local
// model server. Check and Start are shell commands.
type Service struct {
	Check        string `toml:"check"`
	Start        string `toml:"start"`
	ReadyTimeout string `toml:"ready_timeout"`
	MaxParallel  int    `toml:"max_parallel"` // 0 means no limit
}

type Branch struct {
	StandaloneTemplate string `toml:"standalone_template"`
	Template           string `toml:"template"`
}

type Repo struct {
	Path           string   `toml:"path"`
	Label          string   `toml:"label"`
	Kind           string   `toml:"kind"`
	Delivery       string   `toml:"delivery"`
	FinalReview    bool     `toml:"final_review"`
	MergeStyle     string   `toml:"merge_style"`
	Stacking       string   `toml:"stacking"`
	DefaultBranch  string   `toml:"default_branch"`
	Init           []string `toml:"init"`
	SlowInit       bool     `toml:"slow_init"`
	Scoping        bool     `toml:"scoping"`
	BranchTemplate string   `toml:"branch_template"`
	Tracker        string   `toml:"tracker"` // see Config.TrackerNamed
}

// Values of Repo.Stacking (design M3 §6.4).
const (
	StackingManual  = "manual"
	StackingGhStack = "gh-stack" // GitHub's extension for gh; only for repos on GitHub
)

type Roles struct {
	Profile     string          `toml:"profile"` // the default profile, or empty
	Coordinator CoordinatorRole `toml:"coordinator"`
	Builder     Role            `toml:"builder"`
	Explorer    Role            `toml:"explorer"`
	Reviewer    Role            `toml:"reviewer"`
}

type CoordinatorRole struct {
	Harness string `toml:"harness"`
	Model   string `toml:"model"`
	Effort  string `toml:"effort"`
}

// Role is a role other than the coordinator (design M2.5 §5.1). An empty
// Harness means the coordinator's; see Config.RoleHarness.
type Role struct {
	Harness     string `toml:"harness"`
	Model       string `toml:"model"`
	Effort      string `toml:"effort"`
	RunAs       string `toml:"run_as"`
	Timeout     string `toml:"timeout"`
	Permissions string `toml:"permissions"`
}

// Profile is a named set of role overrides a task can be created with.
type Profile struct {
	Roles RoleOverrides `toml:"roles"`
}

type Tracker struct {
	Kind        string `toml:"kind"`
	DefaultTeam string `toml:"default_team"`
	IDPattern   string `toml:"id_pattern"`
	URLTemplate string `toml:"url_template"`
	DefaultRepo string `toml:"default_repo"` // owner/repo, for the kind TrackerGitHub
}

// TrackerGitHub is the Tracker.Kind for GitHub Issues. Its id_pattern, url_template
// and default_team are ignored.
const TrackerGitHub = "github"

// DefaultTracker names [tracker] wherever a tracker is named.
const DefaultTracker = "default"

// TrackerNamed returns the tracker with that name, and whether there is one. An
// empty name means the default one, too.
func (c *Config) TrackerNamed(name string) (Tracker, bool) {
	if name == "" || name == DefaultTracker {
		return c.Tracker, true
	}
	if t := c.Trackers[name]; t != nil {
		return *t, true
	}
	return Tracker{}, false
}

// UnknownTracker returns the error for a name that no tracker has.
func (c *Config) UnknownTracker(name string) error {
	return fmt.Errorf("no tracker named %q; the config has %s", name, strings.Join(c.TrackerNames(), ", "))
}

// TrackerNames returns the names of all trackers: DefaultTracker, then the others, sorted.
func (c *Config) TrackerNames() []string {
	names := []string{DefaultTracker}
	for _, name := range sortedKeys(c.Trackers) {
		if name != DefaultTracker { // an invalid config can have it
			names = append(names, name)
		}
	}
	return names
}

// GitHub is for what mh asks GitHub about pull requests.
type GitHub struct {
	MaxAge string `toml:"max_age"`
}

// Limit returns how old an answer may be before mh asks again. The config is valid, so
// it parses.
func (g GitHub) Limit() time.Duration {
	limit, _ := time.ParseDuration(g.MaxAge)
	return limit
}

// Down is for mh down.
type Down struct {
	Wait string `toml:"wait"`
}

// Limit returns how long mh down waits by default. The config is valid, so it parses.
func (d Down) Limit() time.Duration {
	limit, _ := time.ParseDuration(d.Wait)
	return limit
}

type Runner struct {
	Kind string     `toml:"kind"`
	Tmux TmuxRunner `toml:"tmux"`
}

// InTerminal reports whether coordinators run in the current terminal, not in tmux windows.
func (r Runner) InTerminal() bool { return r.Kind == RunnerTerminal || r.Kind == RunnerForeground }

// TmuxRunner configures the windows that mh opens in tmux.
type TmuxRunner struct {
	Layout      string   `toml:"layout"`
	HomeSession string   `toml:"home_session"`
	Session     string   `toml:"session"`
	Split       string   `toml:"split"`
	Zoom        bool     `toml:"zoom"`
	Pinned      []Pinned `toml:"pinned"`
	// Socket adds -L <socket> to every tmux call. Internal, for tests.
	Socket string `toml:"socket"`
}

// Pinned is a tmux window that isn't a task's. Each pane entry is a command to
// run in that pane, or empty for a plain shell.
type Pinned struct {
	Name    string   `toml:"name" json:"name"`
	Dir     string   `toml:"dir" json:"dir"`
	Session string   `toml:"session" json:"session"`
	Panes   []string `toml:"panes" json:"panes"`
}

// TaskSession returns the tmux session for a project's windows, or for windows
// without a project when project is empty.
func (t TmuxRunner) TaskSession(project string) string {
	switch {
	case t.Layout == LayoutSingle:
		return t.Session
	case project == "":
		return t.HomeSession
	}
	return project
}

// Harness configures an agent CLI. LaunchArgs is for interactive harnesses (see
// IsInteractive); a Headless table lets mh agent run drive it (design §13.1).
// UnsetEnv names variables that mh removes from the harness's environment, in
// both cases. Needs names services. Kind is optional, and only KindHeadless is valid.
// Without Models, mh doesn't know which models the harness has.
type Harness struct {
	Kind       string     `toml:"kind"`
	LaunchArgs []string   `toml:"launch_args"`
	UnsetEnv   []string   `toml:"unset_env"`
	Needs      []string   `toml:"needs"`
	Models     *ModelList `toml:"models"`
	Headless   *Headless  `toml:"headless"`
}

// ModelList says how to list the harness's models: with the command Argv, whose
// output is in Format, or else as List. Package modellist reads it.
type ModelList struct {
	Argv   []string `toml:"argv"`
	Format string   `toml:"format"`
	// For FormatJSON: the dotted path to the array, and those in each object of it.
	Items       string `toml:"items"`
	ID          string `toml:"id"`
	Name        string `toml:"name"`
	ItemEfforts string `toml:"item_efforts"`
	// For FormatTable: the header names of the cells that make up an ID.
	Columns []string `toml:"columns"`
	List    []string `toml:"list"`
	Efforts []string `toml:"efforts"` // of every model that has none of its own
	// An ID can end in "-" and one of these: the effort of a role whose model is the rest.
	EffortSuffixes []string `toml:"effort_suffixes"`
}

type Headless struct {
	Argv        []string            `toml:"argv"`
	PromptVia   string              `toml:"prompt_via"`
	Session     string              `toml:"session"` // SessionGiven, or empty: the harness picks its ID
	MaxArgBytes int                 `toml:"max_arg_bytes"`
	Access      Access              `toml:"access"`
	ReadOnly    []string            `toml:"read_only"`
	Groups      map[string][]string `toml:"groups"`
	Output      Output              `toml:"output"`
}

// Access has the arguments for each value of permissions, which @access in argv
// stands for. A nil list means that the harness doesn't offer the value.
type Access struct {
	Auto []string `toml:"auto"`
	Full []string `toml:"full"`
}

type Output struct {
	Format   string   `toml:"format"`
	Response []string `toml:"response"`
	Session  string   `toml:"session"`
	Error    []string `toml:"error"`
	Status   string   `toml:"status"`
	Success  []string `toml:"success"`
	Usage    string   `toml:"usage"`
	Limit    Limit    `toml:"limit"`
}

// Limit describes how a failed run says that the harness is out of usage. Both
// are regular expressions; without Match, no failure counts as a limit. ResetIn's
// first group is the time until the reset, such as 1d2h or 36m46s.
type Limit struct {
	Match   string `toml:"match"`
	ResetIn string `toml:"reset_in"`
}

// Values of runner.kind.
const (
	RunnerTmux       = "tmux"
	RunnerTerminal   = "terminal"
	RunnerForeground = "foreground" // the old name of RunnerTerminal
)

// Values of runner.tmux.layout.
const (
	LayoutPerProject = "per-project"
	LayoutSingle     = "single"
)

// Values of runner.tmux.split.
const (
	SplitSideBySide = "side-by-side"
	SplitStacked    = "stacked"
)

// Values of roles.<role>.run_as and roles.<role>.permissions.
const (
	RunSubagent     = "subagent"
	RunProcess      = "process"
	PermissionsAuto = "auto"
	PermissionsFull = "full"
)

// SessionGiven as harnesses.<h>.headless.session means that mh picks the session ID.
const SessionGiven = "given"

// Values of harnesses.<h>.models.format.
const (
	FormatLines = "lines"
	FormatJSON  = "json"
	FormatTable = "table"
)

// Built-in harness and role names.
const (
	HarnessClaudeCode = "claude-code"
	HarnessAgy        = "agy"
	HarnessPi         = "pi"
	HarnessFx         = "fx"
	KindHeadless      = "headless"
)
