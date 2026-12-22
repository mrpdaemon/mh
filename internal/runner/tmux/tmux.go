// Package tmux is the tmux runner (design §10.1): one window per task, with a
// shell pane and an agent pane, in the session the caller names.
package tmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/runner"
)

// StateFile is where Open records the session and window, relative to the task folder.
const StateFile = ".mh/runner.toml"

type Runner struct {
	// Socket adds -L <socket> to every call (runner.tmux_socket, for tests).
	Socket string
	// Out receives the attach hint from Focus outside tmux.
	Out io.Writer
	// DebugOut receives every tmux command line when MH_DEBUG=1.
	DebugOut io.Writer
}

type state struct {
	Session string `toml:"session"`
	Window  string `toml:"window"`
}

func (r *Runner) Name() string { return "tmux" }

// taskVars are dropped from tmux's own environment, or a server that mh starts
// from a coordinator's shell would pass them to every window.
var taskVars = []string{"MH_TASK", "MH_TASK_DIR", "MH_ROLE"}

// Inside reports whether mh runs inside tmux. With a test socket, $TMUX names
// another server, so tests set TMUX themselves when they want this path.
func Inside() bool { return os.Getenv("TMUX") != "" }

// WindowSpec describes a window with one or more panes side by side.
type WindowSpec struct {
	Session, Name, Dir string
	Panes              []Pane
}

// Pane is a shell with Keys, if any, typed into it. Submit presses Enter after them.
type Pane struct {
	Env    map[string]string
	Keys   string
	Submit bool
}

func (r *Runner) Open(ctx context.Context, s runner.SessionSpec) (runner.Handle, error) {
	env := maps.Clone(s.Env)
	if env == nil {
		env = map[string]string{}
	}
	maps.Copy(env, s.AgentEnv)
	w := WindowSpec{Session: s.Session, Name: s.Task, Dir: s.TaskDir, Panes: []Pane{
		{Env: s.Env},
		{Env: env, Keys: runner.Quote(s.AgentCommand), Submit: s.Submit},
	}}
	return r.openWindow(ctx, w, func(h runner.Handle) error { return r.writeState(s.TaskDir, h) })
}

// OpenWindow appends a window to w.Session, creating the session if missing. It
// doesn't select the window. On failure it removes whatever it created.
func (r *Runner) OpenWindow(ctx context.Context, w WindowSpec) (runner.Handle, error) {
	return r.openWindow(ctx, w, func(runner.Handle) error { return nil })
}

// openWindow calls built once all panes exist, before typing into them.
func (r *Runner) openWindow(ctx context.Context, w WindowSpec, built func(runner.Handle) error) (_ runner.Handle, err error) {
	if w.Session == "" || strings.ContainsAny(w.Session, ":.") {
		return runner.Handle{}, fmt.Errorf("invalid tmux session name %q", w.Session)
	}
	if len(w.Panes) == 0 {
		return runner.Handle{}, fmt.Errorf("window %s has no panes", w.Name)
	}
	// tmux silently opens the window elsewhere when the folder is missing.
	if fi, err := os.Stat(w.Dir); err != nil {
		return runner.Handle{}, err
	} else if !fi.IsDir() {
		return runner.Handle{}, fmt.Errorf("%s is not a folder", w.Dir)
	}

	// Creating the session with a placeholder window keeps the real window's
	// creation the same in both cases (new-session -e needs tmux 3.2).
	placeholder, err := r.ensureSession(ctx, w.Session, w.Dir)
	if err != nil {
		return runner.Handle{}, err
	}
	var window string
	defer func() {
		if err == nil {
			return
		}
		for _, id := range []string{window, placeholder} {
			if id != "" {
				_, _ = r.run(context.WithoutCancel(ctx), "kill-window", "-t", id)
			}
		}
	}()

	dir := literal(w.Dir)
	args := []string{"new-window", "-d", "-a", "-P", "-F", "#{window_id}\t#{pane_id}", "-t", exactSession(w.Session) + ":{end}", "-n", literal(w.Name), "-c", dir}
	out, err := r.run(ctx, append(args, runner.EnvArgs(w.Panes[0].Env)...)...)
	if err != nil {
		return runner.Handle{}, err
	}
	window, pane, _ := strings.Cut(out, "\t")
	if placeholder != "" {
		// Take over the placeholder's index, so that windows stay in creation order.
		if _, err := r.run(ctx, "move-window", "-d", "-k", "-s", window, "-t", placeholder); err != nil {
			return runner.Handle{}, err
		}
		placeholder = ""
	}

	panes := []string{pane}
	for _, p := range w.Panes[1:] {
		args := []string{"split-window", "-h", "-d", "-P", "-F", "#{pane_id}", "-t", pane, "-c", dir}
		if pane, err = r.run(ctx, append(args, runner.EnvArgs(p.Env)...)...); err != nil {
			return runner.Handle{}, err
		}
		panes = append(panes, pane)
		// After every split, or the last pane soon gets too narrow to split again.
		if len(w.Panes) > 2 {
			if _, err := r.run(ctx, "select-layout", "-t", window, "even-horizontal"); err != nil {
				return runner.Handle{}, err
			}
		}
	}
	h := runner.Handle{Session: w.Session, Window: window}
	if err := built(h); err != nil {
		return runner.Handle{}, err
	}
	for i, p := range w.Panes {
		if err := r.typeKeys(ctx, panes[i], p); err != nil {
			return runner.Handle{}, err
		}
	}
	return h, nil
}

func (r *Runner) typeKeys(ctx context.Context, pane string, p Pane) error {
	if p.Keys == "" {
		return nil
	}
	_, err := r.run(ctx, "send-keys", "-t", pane, "-l", "--", p.Keys)
	if err == nil && p.Submit {
		_, err = r.run(ctx, "send-keys", "-t", pane, "Enter")
	}
	return err
}

// currentSession is the session mh runs in. Only call it inside tmux.
func (r *Runner) currentSession(ctx context.Context) (string, error) {
	args := []string{"display-message", "-p"}
	if pane := os.Getenv("TMUX_PANE"); pane != "" {
		args = append(args, "-t", pane)
	}
	return r.run(ctx, append(args, "#{session_name}")...)
}

// ensureSession creates session if missing and returns its initial window's ID.
func (r *Runner) ensureSession(ctx context.Context, session, dir string) (string, error) {
	if _, err := r.run(ctx, "has-session", "-t", exactSession(session)); err == nil {
		return "", nil
	}
	w, err := r.run(ctx, "new-session", "-d", "-P", "-F", "#{window_id}", "-s", literal(session), "-c", literal(dir))
	if err != nil {
		// Lost a race with another mh creating the same session.
		if _, herr := r.run(ctx, "has-session", "-t", exactSession(session)); herr == nil {
			return "", nil
		}
		return "", err
	}
	return w, nil
}

type win struct{ session, id, name string }

// windows lists every session's windows, or none when no server is running.
func (r *Runner) windows(ctx context.Context) ([]win, error) {
	out, err := r.run(ctx, "list-windows", "-a", "-F", "#{session_name}\t#{window_id}\t#{window_name}")
	if err != nil {
		if noServer(err) {
			return nil, nil
		}
		return nil, err
	}
	var wins []win
	for line := range strings.SplitSeq(out, "\n") {
		if f := strings.SplitN(line, "\t", 3); len(f) == 3 {
			// tmux stores a backslash in a name as two.
			wins = append(wins, win{f[0], f[1], strings.ReplaceAll(f[2], `\\`, `\`)})
		}
	}
	return wins, nil
}

// FindIn looks up a window by name in one session.
func (r *Runner) FindIn(ctx context.Context, session, name string) (runner.Handle, bool, error) {
	wins, err := r.windows(ctx)
	if err != nil {
		return runner.Handle{}, false, err
	}
	i := slices.IndexFunc(wins, func(w win) bool { return w.session == session && w.name == name })
	if i < 0 {
		return runner.Handle{}, false, nil
	}
	return runner.Handle{Session: session, Window: wins[i].id}, true, nil
}

func (r *Runner) Find(ctx context.Context, task, taskDir string) (runner.Handle, bool, error) {
	wins, err := r.windows(ctx)
	if err != nil {
		return runner.Handle{}, false, err
	}
	st, _ := readState(taskDir)
	// A window linked into several sessions is listed once per session: prefer
	// the current session, so Focus doesn't switch away, then the recorded one.
	var prefer []string
	if Inside() {
		if cur, err := r.currentSession(ctx); err == nil {
			prefer = append(prefer, cur)
		}
	}
	prefer = append(prefer, st.Session)
	pick := func(match func(win) bool) (runner.Handle, bool) {
		var found []win
		for _, w := range wins {
			if match(w) {
				found = append(found, w)
			}
		}
		if len(found) == 0 {
			return runner.Handle{}, false
		}
		best := found[0]
		for _, p := range prefer {
			if i := slices.IndexFunc(found, func(w win) bool { return w.id == best.id && w.session == p }); i >= 0 {
				best = found[i]
				break
			}
		}
		return runner.Handle{Session: best.session, Window: best.id}, true
	}
	// The recorded ID wins, unless tmux restarted and reused it for another window.
	if st.Window != "" {
		if h, ok := pick(func(w win) bool { return w.id == st.Window && w.name == task }); ok {
			return h, true, nil
		}
	}
	h, ok := pick(func(w win) bool { return w.name == task })
	return h, ok, nil
}

func (r *Runner) Focus(ctx context.Context, h runner.Handle) error {
	if _, err := r.run(ctx, "select-window", "-t", h.Window); err != nil {
		return err
	}
	if !Inside() {
		fmt.Fprintf(r.Out, "attach with: %s\n", r.AttachCommand(h.Session))
		return nil
	}
	current, err := r.currentSession(ctx)
	if err != nil {
		return err
	}
	if current != h.Session {
		_, err = r.run(ctx, "switch-client", "-t", exactSession(h.Session))
	}
	return err
}

// AttachCommand is the shell command that attaches to session.
func (r *Runner) AttachCommand(session string) string {
	cmd := []string{"tmux"}
	if r.Socket != "" {
		cmd = append(cmd, "-L", r.Socket)
	}
	return runner.Quote(append(cmd, "attach", "-t", session))
}

func (r *Runner) Close(ctx context.Context, h runner.Handle) error {
	_, err := r.run(ctx, "kill-window", "-t", h.Window)
	return err
}

func (r *Runner) writeState(taskDir string, h runner.Handle) error {
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(state{Session: h.Session, Window: h.Window}); err != nil {
		return err
	}
	return fsx.WriteFileAtomic(filepath.Join(taskDir, StateFile), buf.Bytes(), 0o644)
}

func readState(taskDir string) (state, error) {
	var st state
	_, err := toml.DecodeFile(filepath.Join(taskDir, StateFile), &st)
	return st, err
}

// RecordedWindow returns the window ID Open recorded for the task, or "".
func RecordedWindow(taskDir string) string {
	st, _ := readState(taskDir)
	return st.Window
}

// exactSession makes a target match the session name exactly, not as a prefix.
func exactSession(name string) string { return "=" + name }

// literal escapes an argument that tmux would expand as a format.
func literal(s string) string { return strings.ReplaceAll(s, "#", "##") }

// Error is a failed tmux command.
type Error struct {
	Args   []string
	Stderr string
	Err    error
}

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		msg = e.Err.Error()
	}
	return fmt.Sprintf("tmux %s: %s", e.Args[0], msg)
}

func (e *Error) Unwrap() error { return e.Err }

func noServer(err error) bool {
	var te *Error
	if !errors.As(err, &te) {
		return false
	}
	return strings.Contains(te.Stderr, "no server running") || strings.Contains(te.Stderr, "error connecting to")
}

// run executes tmux and returns its stdout without the final newline.
func (r *Runner) run(ctx context.Context, args ...string) (string, error) {
	sub := args
	// Without -u, tmux prints non-ASCII names as "_" in a non-UTF-8 locale.
	args = append([]string{"-u"}, args...)
	if r.Socket != "" {
		args = append([]string{"-L", r.Socket}, args...)
	}
	if os.Getenv("MH_DEBUG") == "1" && r.DebugOut != nil {
		fmt.Fprintln(r.DebugOut, "+ "+runner.Quote(append([]string{"tmux"}, args...)))
	}
	argv := slices.Clone(args)
	for i, a := range argv {
		// tmux takes a final ";" in any argument as its command separator.
		if s, ok := strings.CutSuffix(a, ";"); ok {
			argv[i] = s + `\;`
		}
	}
	cmd := exec.CommandContext(ctx, "tmux", argv...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(taskVars, name)
	})
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", &Error{Args: sub, Stderr: stderr.String(), Err: err}
	}
	return strings.TrimRight(stdout.String(), "\n"), nil
}
