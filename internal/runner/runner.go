// Package runner opens the session a task's coordinator runs in (design §10).
// Implementations live in runner/tmux and runner/terminal.
package runner

import (
	"context"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/gitx"
)

type Runner interface {
	Name() string
	// Open creates the task's session if missing and types the launch command into the agent pane.
	Open(ctx context.Context, s SessionSpec) (Handle, error)
	// Find looks up the window of the task with full name task, whose folder is taskDir.
	Find(ctx context.Context, task, taskDir string) (Handle, bool, error)
	// FindPane looks up the window that holds a pane.
	FindPane(ctx context.Context, pane string) (Handle, bool, error)
	// Relaunch types the launch command into the agent pane of an open window,
	// when that pane is free. The caller has checked that no coordinator is live.
	// Only then does it call build, and before it changes anything.
	Relaunch(ctx context.Context, h Handle, taskDir string, build func() (SessionSpec, error)) (Relaunched, error)
	// Focus selects or attaches to the window, or prints how to attach.
	Focus(ctx context.Context, h Handle) error
	Close(ctx context.Context, h Handle) error
}

type SessionSpec struct {
	Task, TaskDir string
	// Session is the tmux session to open the window in.
	Session string
	// Stacked puts the agent pane above the shell instead of to its right.
	Stacked bool
	// Zoom makes the agent pane the active one and zooms its window around it.
	Zoom bool
	// Env goes to every pane (MH_TASK, MH_TASK_DIR); AgentEnv only to the agent pane (MH_ROLE).
	Env, AgentEnv map[string]string
	// AgentUnset names variables removed from the agent command's environment only.
	AgentUnset []string
	// Services have to be up before the agent command runs. The tmux runner types
	// mh service start in front of it; for the terminal runner, the caller starts them.
	Services []string
	// AgentCommand is the argv; the runner shell-quotes it when typing.
	AgentCommand []string
	// AgentWrapper, if any, goes in front of AgentCommand: a command that changes its own
	// environment and then replaces itself with its arguments.
	AgentWrapper []string
	// Submit false types the command without pressing Enter (used by `mh up` in M1).
	Submit bool
}

// Handle identifies an open window.
type Handle struct {
	Session string
	Window  string // tmux window ID, e.g. "@3"
}

// Relaunched is what Relaunch did, or why it did nothing.
type Relaunched struct {
	Outcome RelaunchOutcome
	// Command is the program running in the agent pane, for PaneBusy.
	Command string
}

type RelaunchOutcome string

const (
	// PaneReused: the command was typed into the agent pane.
	PaneReused RelaunchOutcome = "reused"
	// PaneReplaced: the agent pane was closed, so the command was typed into a new one.
	PaneReplaced RelaunchOutcome = "replaced"
	// PaneOwn: mh itself runs in the agent pane, so the caller should exec the command there.
	PaneOwn RelaunchOutcome = "own pane"
	// PaneBusy: something other than a shell runs in the agent pane.
	PaneBusy RelaunchOutcome = "busy"
	// PaneLaunching: mh already submitted a command there, and the pane's shell is still starting.
	PaneLaunching RelaunchOutcome = "launching"
	// PaneUnknown: mh doesn't know which of the window's panes is the agent's.
	PaneUnknown RelaunchOutcome = "unknown"
)

// TaskVars tie a process to a task. Anything that outlives the task, such as a
// tmux server or a service, runs without them.
var TaskVars = []string{"MH_TASK", "MH_TASK_DIR", "MH_ROLE"}

// Outside returns mh's environment for what isn't part of the task whose agent mh may run
// under: without TaskVars, and without the git settings that mh gives to agents.
func Outside() []string {
	return gitx.StripConfig(Unset(os.Environ(), TaskVars))
}

// Quote renders argv as a POSIX shell command line. Elements made only of safe
// characters stay bare; everything else is single-quoted. "=" counts as unsafe
// because zsh expands a word starting with it.
func Quote(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = quoteArg(a)
	}
	return strings.Join(parts, " ")
}

func quoteArg(s string) string {
	safe := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			strings.ContainsRune("-_./:@+,%", r)
	}
	if s != "" && strings.IndexFunc(s, func(r rune) bool { return !safe(r) }) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Environ returns base with the variables of each map set, later maps winning.
func Environ(base []string, envs ...map[string]string) []string {
	set := map[string]string{}
	for _, m := range envs {
		maps.Copy(set, m)
	}
	env := make([]string, 0, len(base)+len(set))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if _, ok := set[k]; !ok {
			env = append(env, kv)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(set)) {
		env = append(env, k+"="+set[k])
	}
	return env
}

// Unset returns base without the named variables.
func Unset(base, names []string) []string {
	env := make([]string, 0, len(base))
	for _, kv := range base {
		if k, _, _ := strings.Cut(kv, "="); !slices.Contains(names, k) {
			env = append(env, kv)
		}
	}
	return env
}

// EnvArgs returns "-e K=V" pairs for tmux, in key order.
func EnvArgs(m map[string]string) []string {
	var args []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		args = append(args, "-e", k+"="+m[k])
	}
	return args
}
