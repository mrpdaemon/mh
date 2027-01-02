// Package launch builds a task's coordinator session in whichever interactive
// harness its config names (harnesses design §3.3).
package launch

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/harness/agy"
	"github.com/mrpdaemon/mh/internal/harness/claudecode"
	"github.com/mrpdaemon/mh/internal/harness/fx"
	"github.com/mrpdaemon/mh/internal/harness/pi"
	"github.com/mrpdaemon/mh/internal/runner"
	registry "github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
)

// harnesses holds the implementations; config lists the same names.
var harnesses = []harness.Interactive{claudecode.Harness{}, agy.Harness{}, pi.Harness{}, fx.Harness{}}

// Harnesses returns every interactive harness, always in the same order.
func Harnesses() []harness.Interactive { return slices.Clone(harnesses) }

// Register adds an implementation and returns a function that removes it. For tests.
func Register(h harness.Interactive) (remove func()) {
	name := h.Name()
	if indexOf(name) >= 0 {
		panic("launch: harness " + name + " is already registered")
	}
	harnesses = append(harnesses, h)
	return func() {
		if i := indexOf(name); i >= 0 {
			harnesses = slices.Delete(harnesses, i, i+1)
		}
	}
}

// Harness returns the implementation of an interactive harness.
func Harness(name string) (harness.Interactive, error) {
	i := indexOf(name)
	if i < 0 {
		return nil, fmt.Errorf("mh can't run a coordinator in harness %q", name)
	}
	return harnesses[i], nil
}

func indexOf(name string) int {
	return slices.IndexFunc(harnesses, func(h harness.Interactive) bool { return h.Name() == name })
}

// Earlier returns the conversations in recs of coordinators that ran in the
// named harness, the last active first, leaving out the IDs in skip.
func Earlier(recs []*registry.Record, name string, skip ...string) []harness.Conversation {
	var earlier []harness.Conversation
	for _, r := range registry.Previous(recs, "") {
		if r.Harness == name && !slices.Contains(skip, r.ID) {
			earlier = append(earlier, harness.Conversation{ID: r.ID, Transcript: r.Transcript})
		}
	}
	return earlier
}

// Messages are what a launch has to tell the user, a line each.
type Messages struct{ Warnings, Notes []string }

// Coordinator prepares the coordinator harness that the task's task.toml names
// and returns the session to open, plus messages for the user. With submit false
// the command is typed but not run.
func Coordinator(ctx context.Context, l *config.Loaded, in harness.Launch, submit bool) (runner.SessionSpec, Messages, error) {
	l, spec, err := session(ctx, l, in)
	if err != nil {
		return runner.SessionSpec{}, Messages{}, err
	}
	if spec.AgentWrapper != nil {
		if err := checkTree(ctx, l.Config, in.TaskDir); err != nil {
			return runner.SessionSpec{}, Messages{}, err
		}
	}
	h, err := Harness(l.Config.Roles.Coordinator.Harness)
	if err != nil {
		return runner.SessionSpec{}, Messages{}, err
	}
	// Before the files are written, so that nothing is written when there's nothing to continue.
	argv, afresh, err := command(h, l, in)
	if err != nil {
		return runner.SessionSpec{}, Messages{}, err
	}
	var msgs Messages
	if afresh != "" {
		msgs.Warnings = append(msgs.Warnings, afresh)
	}
	if err := h.Prepare(ctx, l, in); err != nil {
		return runner.SessionSpec{}, msgs, err
	}
	files, err := writeTaskFiles(ctx, h, l, in)
	msgs.Warnings = append(msgs.Warnings, files.Warnings...)
	msgs.Notes = slices.Concat(files.Notes, files.LaunchNotes)
	if err != nil {
		return runner.SessionSpec{}, msgs, err
	}
	spec.AgentCommand, spec.Submit = argv, submit
	return spec, msgs, nil
}

// WriteTaskFiles updates the generated files in the task folder for a
// coordinator that's already running.
func WriteTaskFiles(ctx context.Context, l *config.Loaded, in harness.Launch) (harness.TaskFiles, error) {
	l, _, err := session(ctx, l, in)
	if err != nil {
		return harness.TaskFiles{}, err
	}
	h, err := Harness(l.Config.Roles.Coordinator.Harness)
	if err != nil {
		return harness.TaskFiles{}, err
	}
	in.Refresh = true
	return writeTaskFiles(ctx, h, l, in)
}

func writeTaskFiles(ctx context.Context, h harness.Interactive, l *config.Loaded, in harness.Launch) (harness.TaskFiles, error) {
	files, err := h.WriteTaskFiles(ctx, l, in)
	if err != nil {
		return files, err
	}
	_, warnings := harness.RemoveGenerated(in.TaskDir, unusedFiles(ctx, h, l, in), nil)
	files.Warnings = append(files.Warnings, warnings...)
	return files, nil
}

// unusedFiles returns the files that mh generates in the harness, but not for the
// task's current roles, such as the definition of a role that became a process.
// It's only for harnesses that don't report sessions: mh can't tell a running
// coordinator there about the change, so the definition mustn't stay usable. `mh
// hook` leaves them out: it mustn't run the harness to ask whether it reports them.
func unusedFiles(ctx context.Context, h harness.Interactive, l *config.Loaded, in harness.Launch) map[string][]byte {
	if in.InHook || config.ReportsSessions(h.Name(), in.TaskDir) {
		return nil
	}
	files, err := h.GeneratedFiles(ctx, l, in)
	if err != nil { // then nil may only mean that mh can't tell
		return nil
	}
	maps.DeleteFunc(files, func(_ string, content []byte) bool { return content != nil })
	return files
}

// StaleFilesNote tells a coordinator that loads only a phase's instructions that
// its generated files weren't updated, though those instructions may need them.
const StaleFilesNote = "**Generated files out of date.** The files that mh generates in the task folder, such as the definitions of your subagents, " +
	"don't fit this version of mh or its config any more. Run `mh role coordinator`, without `--phase`, before you start a subagent. It updates them."

// CheckTaskFiles returns what a launch, or WriteTaskFiles if in.Refresh is set, would
// write, remove or leave alone, as harness.Interactive describes. It writes nothing. As for a launch, reading the
// task's config can run git in its repos.
func CheckTaskFiles(ctx context.Context, l *config.Loaded, in harness.Launch) (stale []string, warnings []harness.FileWarning, err error) {
	l, _, err = session(ctx, l, in)
	if err != nil {
		return nil, nil, err
	}
	return CheckFiles(ctx, l, in)
}

// CheckFiles is CheckTaskFiles for a caller that has the task's config, as from
// task.Config.
func CheckFiles(ctx context.Context, l *config.Loaded, in harness.Launch) (stale []string, warnings []harness.FileWarning, err error) {
	h, err := Harness(l.Config.Roles.Coordinator.Harness)
	if err != nil {
		return nil, nil, err
	}
	stale, warnings, err = h.CheckTaskFiles(ctx, l, in)
	unused, left := harness.CheckRemoval(in.TaskDir, unusedFiles(ctx, h, l, in))
	stale = append(stale, unused...)
	slices.Sort(stale)
	return stale, append(warnings, left...), err
}

// RemoveTaskFiles removes the files mh generated in the task folder for a
// coordinator in the named harness, if they're still as mh wrote them, and the
// folders this leaves empty (design M2.5 §12). It returns the removed paths, and
// warnings for the user about problems and files left alone. l has the roles the
// files were made with: unlike the other functions here, this one doesn't take
// them from task.toml, which may already have new ones.
func RemoveTaskFiles(ctx context.Context, l *config.Loaded, in harness.Launch, harnessName string) (removed, warnings []string) {
	h, err := Harness(harnessName)
	if err != nil {
		return nil, []string{fmt.Sprintf("%v, so it left the files of that harness in the task folder", err)}
	}
	files, err := h.GeneratedFiles(ctx, l, in)
	return harness.RemoveGenerated(in.TaskDir, files, err)
}

// Command returns the command that Coordinator would run, or why there's none, such
// as nothing to continue. It takes the coordinator's harness from l, not from
// task.toml, and writes nothing.
func Command(ctx context.Context, l *config.Loaded, in harness.Launch) ([]string, error) {
	f, err := task.Load(in.TaskDir)
	if err != nil {
		return nil, err
	}
	if gates.Untrusted(f) {
		if err := checkTree(ctx, l.Config, in.TaskDir); err != nil {
			return nil, err
		}
	}
	h, err := Harness(l.Config.Roles.Coordinator.Harness)
	if err != nil {
		return nil, err
	}
	argv, _, err := command(h, l, in)
	return argv, err
}

// command also returns why the command starts a new conversation, if in asks to continue the last one.
func command(h harness.Interactive, l *config.Loaded, in harness.Launch) (argv []string, afresh string, err error) {
	if in.Continue {
		argv, err = continueCommand(h, l, in)
		why, ok := errors.AsType[harness.StartAfresh](err)
		if !ok {
			return argv, "", err
		}
		afresh = string(why)
	}
	argv, err = h.Command(l, in)
	return argv, afresh, err
}

func continueCommand(h harness.Interactive, l *config.Loaded, in harness.Launch) ([]string, error) {
	recs, err := registry.All(in.TaskDir)
	if err != nil {
		return nil, fmt.Errorf("reading the task's sessions: %w", err)
	}
	var live []string
	for _, r := range recs {
		if r.Live() {
			live = append(live, r.ID)
		}
	}
	// A coordinator may have started since the caller found none.
	return h.ContinueCommand(l, in, Earlier(recs, h.Name(), live...), live)
}

// Idle returns the same session as Coordinator, but with no command in it. It
// doesn't prepare the harness.
func Idle(ctx context.Context, l *config.Loaded, in harness.Launch) (runner.SessionSpec, error) {
	_, spec, err := session(ctx, l, in)
	return spec, err
}

// session returns the task's config and its session, without a command.
func session(ctx context.Context, l *config.Loaded, in harness.Launch) (*config.Loaded, runner.SessionSpec, error) {
	f, err := task.Load(in.TaskDir)
	if err != nil {
		return nil, runner.SessionSpec{}, err
	}
	if l, err = task.Config(ctx, l, in.TaskDir, f); err != nil {
		return nil, runner.SessionSpec{}, err
	}
	var unset []string
	if h := l.Config.Harnesses[l.Config.Roles.Coordinator.Harness]; h != nil {
		unset = h.UnsetEnv
	}
	var wrapper []string
	if gates.Untrusted(f) {
		if wrapper, err = treeWrapper(in.TaskDir); err != nil {
			return nil, runner.SessionSpec{}, err
		}
	}
	return l, runner.SessionSpec{
		Task: in.Task, TaskDir: in.TaskDir,
		Session:  l.Config.Runner.Tmux.TaskSession(f.Project),
		Stacked:  l.Config.Runner.Tmux.Split == config.SplitStacked,
		Zoom:     l.Config.Runner.Tmux.Zoom,
		Env:      map[string]string{"MH_TASK": in.Task, "MH_TASK_DIR": in.TaskDir},
		AgentEnv: map[string]string{"MH_ROLE": "coordinator"}, AgentUnset: unset, AgentWrapper: wrapper,
		Services: l.CoordinatorNeeds(f.TaskType().Roles),
	}, nil
}

// PathMh describes the mh that agents and hooks run.
type PathMh struct {
	Path string // the mh on PATH, or "" if there's none
	Self string // this binary, or "" if the system can't tell
	Same bool   // Path is this binary, also through a symlink, or Self is unknown
}

// FindPathMh looks up mh on PATH. It doesn't run it.
func FindPathMh() PathMh {
	onPath, err := exec.LookPath("mh")
	if err != nil {
		return PathMh{}
	}
	self, err := os.Executable()
	if err != nil {
		return PathMh{Path: onPath, Same: true}
	}
	return PathMh{Path: onPath, Self: self, Same: sameFile(onPath, self)}
}

// PathWarning says why the coordinator's `mh role` won't run this binary, or returns "".
func PathWarning() string {
	switch p := FindPathMh(); {
	case p.Path == "":
		return "mh is not on PATH, so the coordinator can't load its prompt"
	case p.Same:
		return ""
	default:
		return fmt.Sprintf("the coordinator will run %s, not this mh (%s)", p.Path, p.Self)
	}
}

func sameFile(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		return a == b
	}
	sa, errA := os.Stat(ra)
	sb, errB := os.Stat(rb)
	return errA == nil && errB == nil && os.SameFile(sa, sb)
}
