package fx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/xdg"
)

var hooksFile = filepath.Join(".fx", "hooks.json")

// hooks is the task's hook file. fx refuses a session's prompts once the file has
// changed, until it's trusted again, so keep the text the same where you can. The
// timeouts are in seconds.
const hooks = `{
  "hooks": {
    "SessionStart":      [{"hooks": [{"type": "command", "command": "mh hook session-start fx", "timeout": 10}]}],
    "SessionEnd":        [{"hooks": [{"type": "command", "command": "mh hook session-end fx", "timeout": 10}]}],
    "UserPromptSubmit":  [{"hooks": [{"type": "command", "command": "mh hook prompt-submit fx", "timeout": 10}]}],
    "PreModelRequest":   [{"hooks": [{"type": "command", "command": "mh hook model-call fx", "timeout": 10}]}],
    "PreToolUse":        [{"matcher": "shell", "hooks": [{"type": "command", "command": "mh hook pre-tool fx", "timeout": 10}]}],
    "PermissionRequest": [{"hooks": [{"type": "command", "command": "mh hook permission-request fx", "timeout": 10}]}],
    "PostToolUse":       [{"hooks": [{"type": "command", "command": "mh hook post-tool fx", "timeout": 10}]}],
    "PostToolBatch":     [{"hooks": [{"type": "command", "command": "mh hook post-tool fx", "timeout": 10}]}],
    "Stop":              [{"hooks": [{"type": "command", "command": "mh hook stop fx", "timeout": 30}]}],
    "StopFailure":       [{"hooks": [{"type": "command", "command": "mh hook turn-aborted fx", "timeout": 10}]}],
    "Interrupt":         [{"hooks": [{"type": "command", "command": "mh hook turn-aborted fx", "timeout": 10}]}],
    "PostCompact":       [{"hooks": [{"type": "command", "command": "mh hook compacted fx", "timeout": 10}]}]
  }
}
`

const (
	// EnableHooks is the command that turns on fx's hooks.
	EnableHooks = "fx config set experimental.hooks true"

	hooksOff = "fx's hooks are off: " + EnableHooks + " turns them on"
)

// hookTimeout limits each `fx hook` command. A variable for the tests.
var hookTimeout = 5 * time.Second

// State is what the installed fx does with mh's hooks in a folder.
type State int

const (
	Unknown     State = iota // there's no fx, or it didn't answer
	Unsupported              // this fx has no hooks, as the stable one
	Off                      // the user's settings have them off
	Untrusted                // on, but the folder's hooks wait for `fx hook trust`
	On
)

// Applies reports whether this fx runs hooks in a folder that's trusted.
func (s State) Applies() bool { return s == Untrusted || s == On }

func init() {
	config.RegisterHookProbe(config.HarnessFx, func(dir string) config.Hooks {
		if knownWithout(dir) {
			return config.HooksNone
		}
		switch l := listHooks(context.Background(), dir); l.state {
		case On:
			// Each launch writes the file, so without one, no coordinator is hidden.
			if _, err := os.Lstat(filepath.Join(dir, hooksFile)); err == nil && !l.runs {
				return config.HooksMissing
			}
			return config.HooksApply
		case Untrusted:
			return config.HooksUntrusted
		default:
			return config.HooksNone
		}
	})
}

// hookList is what fx says about the hooks in a folder.
type hookList struct {
	state   State
	runs    bool // at least one of mh's hooks runs
	refused bool // fx marks trust in the folder as refused
	// Hooks that aren't mh's and wait for trust, which `fx hook trust` would also
	// give: in the folder, and elsewhere, such as in the user's own hook file.
	othersHere, othersElsewhere bool
}

var lists = struct {
	sync.Mutex
	known map[listKey]hookList
}{known: map[listKey]hookList{}}

// listKey has the fx on PATH, so that a test's stub doesn't get another one's answers.
type listKey struct{ fx, dir string }

func newListKey(dir string) listKey {
	path, _ := exec.LookPath("fx")
	return listKey{path, dir}
}

// HookState asks the installed fx about its hooks in dir, once per command and folder.
func HookState(ctx context.Context, dir string) State { return listHooks(ctx, dir).state }

func listHooks(ctx context.Context, dir string) hookList {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return hookList{}
	}
	lists.Lock()
	defer lists.Unlock()
	key := newListKey(dir)
	l, ok := lists.known[key]
	if !ok {
		l = askHooks(ctx, dir)
		if ctx.Err() == nil {
			lists.known[key] = l
		}
	}
	return l
}

// knownWithout reports whether fx was already asked about another folder than dir, and
// has no hooks there, or gave no answer. Only the trust and the hooks in the file depend
// on the folder, so the probe needn't ask, and maybe wait, again. listHooks does, since its
// answers decide about the hook file, and one folder's broken file might make fx fail.
func knownWithout(dir string) bool {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	lists.Lock()
	defer lists.Unlock()
	key := newListKey(dir)
	if _, ok := lists.known[key]; ok {
		return false
	}
	for k, l := range lists.known {
		if k.fx == key.fx && !l.state.Applies() {
			return true
		}
	}
	return false
}

// forgetHooks has the next listHooks ask again.
func forgetHooks(dir string) {
	lists.Lock()
	defer lists.Unlock()
	delete(lists.known, newListKey(dir))
}

func askHooks(ctx context.Context, dir string) hookList {
	out, err := runHook(ctx, dir, "list", "--json")
	var answer struct {
		Kind    string
		Enabled bool
		Refused any `json:"trust_refused"` // its type is unknown, so any value but false counts
		Hooks   []struct{ Command, Layer, Status string }
	}
	exit, exited := errors.AsType[*exec.ExitError](err)
	switch {
	case err != nil && (!exited || exit.ExitCode() < 0): // a negative code is a signal's
		return hookList{state: Unknown}
	case err != nil, json.Unmarshal(out, &answer) != nil, answer.Kind != "hook_list":
		return hookList{state: Unsupported}
	case !answer.Enabled:
		return hookList{state: Off}
	}
	l := hookList{state: On, refused: answer.Refused != nil && answer.Refused != false}
	for _, h := range answer.Hooks {
		here := h.Layer == "project"
		own := here && ownHook.MatchString(h.Command)
		waits := h.Status == "waiting" || h.Status == "changed"
		switch {
		case own && waits:
			l.state = Untrusted
		case own:
			l.runs = l.runs || h.Status == "runs"
		case waits && here:
			l.othersHere = true
		case waits:
			l.othersElsewhere = true
		}
	}
	return l
}

// runHook runs `fx hook <args>` in dir and returns its stdout.
func runHook(ctx context.Context, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, hookTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "fx", append([]string{"hook"}, args...)...)
	cmd.Dir = dir
	cmd.WaitDelay = 200 * time.Millisecond
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		if line, _, _ := strings.Cut(strings.TrimSpace(string(exit.Stderr)), "\n"); line != "" {
			err = fmt.Errorf("%w: %s", err, line)
		}
	}
	return out, err
}

// ownHook matches the commands in mh's hook files, those of other versions too.
var ownHook = regexp.MustCompile(`^mh hook [a-z-]+ fx$`)

type hookGroup struct {
	Matcher string
	Hooks   []struct{ Type, Command string }
}

// parseHooks returns the hooks in a hook file as "<event> <matcher> <command>", and
// whether they and the rest of the file could all be mh's.
func parseHooks(content []byte) (found []string, own bool) {
	var file map[string]json.RawMessage
	var events map[string][]hookGroup
	if json.Unmarshal(content, &file) != nil || json.Unmarshal(file["hooks"], &events) != nil {
		return nil, false
	}
	own = len(file) == 1
	for event, groups := range events {
		for _, g := range groups {
			for _, h := range g.Hooks {
				found = append(found, event+" "+g.Matcher+" "+h.Command)
				own = own && h.Type == "command" && ownHook.MatchString(h.Command)
			}
		}
	}
	return found, own
}

// hooksCheck is what to do about a task's hook file.
type hooksCheck struct {
	stale      bool   // missing or out of date: mh may write it
	foreign    bool   // it isn't only mh's
	warning    string // why fx may not run all of mh's hooks
	unreadable bool
}

// checkHooks compares the task's hook file with mh's. It writes nothing.
func checkHooks(taskDir string) hooksCheck {
	path := filepath.Join(taskDir, hooksFile)
	have, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if _, err := os.Lstat(path); err != nil { // else it's a broken symlink, which mh didn't make
			return hooksCheck{stale: true}
		}
	}
	if err != nil {
		return hooksCheck{foreign: true, unreadable: true,
			warning: fmt.Sprintf("mh can't read %s, so it left the file alone, and fx may not run mh's hooks: %v", path, err)}
	}
	if bytes.Equal(have, []byte(hooks)) {
		return hooksCheck{}
	}
	found, own := parseHooks(have)
	if own || harness.LoadGenerated(taskDir).Has(hooksFile, have) {
		return hooksCheck{stale: true}
	}
	c := hooksCheck{foreign: true}
	want, _ := parseHooks([]byte(hooks))
	if slices.ContainsFunc(want, func(h string) bool { return !slices.Contains(found, h) }) {
		c.warning = fmt.Sprintf("%s isn't only mh's, so mh left it alone, and it lacks some of mh's hooks. "+
			"To get mh's version, %s", path, moveHooks)
	}
	return c
}

const moveHooks = "move your own hooks to ~/.fx/hooks.json, then delete the file"

// writeHooks brings the task's hook file up to date and has fx trust it, or removes
// it if this fx has no hooks.
func writeHooks(ctx context.Context, in harness.Launch, res *harness.TaskFiles) error {
	list := listHooks(ctx, in.TaskDir)
	switch list.state {
	case Unknown:
		return nil
	case Unsupported:
		removeHooks(in, res)
		return nil
	}
	c := checkHooks(in.TaskDir)
	res.Warn(c.warning)
	if why := list.keep(in, c); why != "" {
		res.Warn(why)
		return nil
	}
	if !c.foreign {
		_, warning, err := harness.WriteFiles(in.TaskDir, map[string][]byte{hooksFile: []byte(hooks)})
		res.Warn(warning)
		if err != nil {
			return err
		}
	}
	if list.state == Off {
		res.LaunchNotes = append(res.LaunchNotes, hooksOff)
		return nil
	}
	if c.stale {
		forgetHooks(in.TaskDir)
	}
	if list = listHooks(ctx, in.TaskDir); list.state == Untrusted {
		list.trust(ctx, in, c.foreign, res)
	}
	return nil
}

// keep returns why a refresh during a session leaves an outdated hook file alone,
// or "": fx trusts the file, and mh wouldn't have it trust the new one. The next
// launch writes it, where the user sees the warning.
func (l hookList) keep(in harness.Launch, c hooksCheck) string {
	if !in.Refresh || !c.stale || l.state != On || !l.runs {
		return ""
	}
	others := l.others(in.TaskDir, c.foreign)
	if len(others) == 0 {
		return ""
	}
	return fmt.Sprintf("%s is out of date, but mh kept it for this session: fx would refuse prompts after a change until you run fx hook trust, "+
		"and mh leaves that to you, since %s. The next launch writes the new one", filepath.Join(in.TaskDir, hooksFile), strings.Join(others, " and "))
}

// others returns why mh leaves the trust in the task's folder to the user.
func (l hookList) others(taskDir string, foreign bool) []string {
	var others []string
	if foreign {
		others = append(others, hooksFile+" isn't only mh's")
	}
	if _, err := os.Lstat(filepath.Join(taskDir, ".mcp.json")); !errors.Is(err, fs.ErrNotExist) {
		others = append(others, "trust would also cover the servers in its .mcp.json")
	}
	if l.othersElsewhere || l.othersHere && !foreign {
		others = append(others, "trust would also cover other new or changed hooks, which fx hook list shows")
	}
	if l.refused {
		others = append(others, "fx says that trust was refused there")
	}
	return others
}

// trust has fx trust the task's folder, unless that would cover more than mh's
// hooks or go against the user's no.
func (l hookList) trust(ctx context.Context, in harness.Launch, foreign bool, res *harness.TaskFiles) {
	others := l.others(in.TaskDir, foreign)
	why := "mh left that to you, since " + strings.Join(others, " and ")
	if len(others) == 0 {
		_, err := runHook(ctx, in.TaskDir, "trust")
		forgetHooks(in.TaskDir)
		if err == nil && HookState(ctx, in.TaskDir) != Untrusted {
			res.Notes = append(res.Notes, "trusted mh's hooks for fx in "+in.Task)
			return
		}
		why = "fx hook trust changed nothing"
		if err != nil {
			why = fmt.Sprintf("fx hook trust failed: %v", err)
		}
	}
	res.Warn(fmt.Sprintf("fx doesn't run mh's hooks in %s, and may refuse prompts there, until you run fx hook trust in %s: %s",
		in.Task, xdg.ShortenHome(in.TaskDir), why))
}

// removeHooks removes the task's hook file if it's still as mh wrote it.
func removeHooks(in harness.Launch, res *harness.TaskFiles) {
	if !ownsHooks(in.TaskDir) {
		return
	}
	removed, warnings := harness.RemoveGenerated(in.TaskDir, map[string][]byte{hooksFile: []byte(hooks)}, nil)
	for _, w := range warnings {
		res.Warn(w)
	}
	if len(removed) > 0 {
		res.Notes = append(res.Notes, fmt.Sprintf("removed mh's hooks for fx from %s, since fx hook list doesn't work, as in an fx without hooks", in.Task))
	}
}

// ownsHooks reports whether the task's hook file is still as mh wrote it.
func ownsHooks(taskDir string) bool {
	have, err := os.ReadFile(filepath.Join(taskDir, hooksFile))
	return err == nil && (string(have) == hooks || harness.LoadGenerated(taskDir).Has(hooksFile, have))
}
