// Package tmux is the tmux runner (design §10.1): one window per task, a shell
// pane and an agent pane, in the current session or in runner.session.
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
	// Session is used when not inside tmux (runner.session).
	Session string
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

// inside reports whether mh runs inside tmux. With a test socket, $TMUX names
// another server, so tests set TMUX themselves when they want this path.
func inside() bool { return os.Getenv("TMUX") != "" }

func (r *Runner) Open(ctx context.Context, s runner.SessionSpec) (runner.Handle, error) {
	session, err := r.targetSession(ctx)
	if err != nil {
		return runner.Handle{}, err
	}
	// A placeholder window, when creating the session, keeps the task window's
	// creation the same in both cases (new-session -e needs tmux 3.2).
	var placeholder string
	if !inside() {
		if placeholder, err = r.ensureSession(ctx, session, s.TaskDir); err != nil {
			return runner.Handle{}, err
		}
	}
	args := []string{"new-window", "-d", "-P", "-F", "#{window_id}", "-t", exactSession(session) + ":", "-n", s.Task, "-c", s.TaskDir}
	window, err := r.run(ctx, append(args, runner.EnvArgs(s.Env)...)...)
	if err != nil {
		return runner.Handle{}, err
	}
	h := runner.Handle{Session: session, Window: window}
	if placeholder != "" {
		_, _ = r.run(ctx, "kill-window", "-t", placeholder)
	}
	env := maps.Clone(s.Env)
	if env == nil {
		env = map[string]string{}
	}
	maps.Copy(env, s.AgentEnv)
	args = []string{"split-window", "-h", "-d", "-P", "-F", "#{pane_id}", "-t", window, "-c", s.TaskDir}
	pane, err := r.run(ctx, append(args, runner.EnvArgs(env)...)...)
	if err != nil {
		return h, err
	}
	if err := r.writeState(s.TaskDir, h); err != nil {
		return h, err
	}
	if _, err := r.run(ctx, "send-keys", "-t", pane, "-l", "--", runner.Quote(s.AgentCommand)); err != nil {
		return h, err
	}
	if s.Submit {
		if _, err := r.run(ctx, "send-keys", "-t", pane, "Enter"); err != nil {
			return h, err
		}
	}
	return h, nil
}

// targetSession is the current session inside tmux, else the configured one.
func (r *Runner) targetSession(ctx context.Context) (string, error) {
	if !inside() {
		if r.Session == "" {
			return "", errors.New("runner.session is empty")
		}
		return r.Session, nil
	}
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
	w, err := r.run(ctx, "new-session", "-d", "-P", "-F", "#{window_id}", "-s", session, "-c", dir)
	if err != nil {
		// Lost a race with another mh creating the same session.
		if _, herr := r.run(ctx, "has-session", "-t", exactSession(session)); herr == nil {
			return "", nil
		}
		return "", err
	}
	return w, nil
}

func (r *Runner) Find(ctx context.Context, task, taskDir string) (runner.Handle, bool, error) {
	out, err := r.run(ctx, "list-windows", "-a", "-F", "#{session_name}\t#{window_id}\t#{window_name}")
	if err != nil {
		if noServer(err) {
			return runner.Handle{}, false, nil
		}
		return runner.Handle{}, false, err
	}
	type win struct{ session, id, name string }
	var wins []win
	for line := range strings.SplitSeq(out, "\n") {
		if f := strings.SplitN(line, "\t", 3); len(f) == 3 {
			wins = append(wins, win{f[0], f[1], f[2]})
		}
	}
	st, _ := readState(taskDir)
	// A window linked into several sessions is listed once per session: prefer
	// the current session, so Focus doesn't switch away, then the recorded one.
	var prefer []string
	if inside() {
		if cur, err := r.targetSession(ctx); err == nil {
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
	if !inside() {
		cmd := []string{"tmux"}
		if r.Socket != "" {
			cmd = append(cmd, "-L", r.Socket)
		}
		cmd = append(cmd, "attach", "-t", h.Session)
		fmt.Fprintf(r.Out, "attach with: %s\n", runner.Quote(cmd))
		return nil
	}
	current, err := r.targetSession(ctx)
	if err != nil {
		return err
	}
	if current != h.Session {
		_, err = r.run(ctx, "switch-client", "-t", exactSession(h.Session))
	}
	return err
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

// run executes tmux and returns its trimmed stdout.
func (r *Runner) run(ctx context.Context, args ...string) (string, error) {
	if r.Socket != "" {
		args = append([]string{"-L", r.Socket}, args...)
	}
	if os.Getenv("MH_DEBUG") == "1" && r.DebugOut != nil {
		fmt.Fprintln(r.DebugOut, "+ "+runner.Quote(append([]string{"tmux"}, args...)))
	}
	cmd := exec.CommandContext(ctx, "tmux", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		sub := args
		if r.Socket != "" {
			sub = args[2:]
		}
		return "", &Error{Args: sub, Stderr: stderr.String(), Err: err}
	}
	return strings.TrimSpace(stdout.String()), nil
}
