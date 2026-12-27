// Package config loads mh's layered configuration (design §5): built-in
// defaults, config.toml, config.d/*.toml, MH_SET and --set.
package config

import (
	_ "embed"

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
	Models    map[string]string   `toml:"models"`
	Branch    Branch              `toml:"branch"`
	Repos     map[string]*Repo    `toml:"repos"`
	Roles     Roles               `toml:"roles"`
	Profiles  map[string]*Profile `toml:"profiles"`
	Tracker   Tracker             `toml:"tracker"`
	Runner    Runner              `toml:"runner"`
	Harnesses map[string]*Harness `toml:"harnesses"`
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
	DefaultBranch  string   `toml:"default_branch"`
	Init           []string `toml:"init"`
	SlowInit       bool     `toml:"slow_init"`
	Scoping        bool     `toml:"scoping"`
	BranchTemplate string   `toml:"branch_template"`
}

type Roles struct {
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
}

type Runner struct {
	Kind        string   `toml:"kind"`
	Layout      string   `toml:"layout"`
	HomeSession string   `toml:"home_session"`
	Session     string   `toml:"session"`
	Split       string   `toml:"split"`
	Pinned      []Pinned `toml:"pinned"`
	// TmuxSocket adds -L <socket> to every tmux call. Internal, for tests.
	TmuxSocket string `toml:"tmux_socket"`
}

// InTerminal reports whether coordinators run in the current terminal, not in tmux windows.
func (r Runner) InTerminal() bool { return r.Kind == RunnerTerminal || r.Kind == RunnerForeground }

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
func (r Runner) TaskSession(project string) string {
	switch {
	case r.Layout == LayoutSingle:
		return r.Session
	case project == "":
		return r.HomeSession
	}
	return project
}

// Harness configures an agent CLI. LaunchArgs is for interactive harnesses (see
// IsInteractive); a Headless table lets mh agent run drive it (design §13.1).
// UnsetEnv names variables that mh removes from the harness's environment, in
// both cases. Kind is optional, and only KindHeadless is valid.
type Harness struct {
	Kind       string    `toml:"kind"`
	LaunchArgs []string  `toml:"launch_args"`
	UnsetEnv   []string  `toml:"unset_env"`
	Headless   *Headless `toml:"headless"`
}

type Headless struct {
	Argv        []string            `toml:"argv"`
	PromptVia   string              `toml:"prompt_via"`
	MaxArgBytes int                 `toml:"max_arg_bytes"`
	Groups      map[string][]string `toml:"groups"`
	Output      Output              `toml:"output"`
}

type Output struct {
	Format   string   `toml:"format"`
	Response []string `toml:"response"`
	Session  string   `toml:"session"`
	Status   string   `toml:"status"`
	Success  []string `toml:"success"`
	Usage    string   `toml:"usage"`
}

// Values of runner.kind.
const (
	RunnerTmux       = "tmux"
	RunnerTerminal   = "terminal"
	RunnerForeground = "foreground" // the old name of RunnerTerminal
)

// Values of runner.layout.
const (
	LayoutPerProject = "per-project"
	LayoutSingle     = "single"
)

// Values of runner.split.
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

// Built-in harness and role names.
const (
	HarnessClaudeCode = "claude-code"
	HarnessAgy        = "agy"
	KindHeadless      = "headless"
)
