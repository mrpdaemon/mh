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
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/runner"
)

// StateFile is where Open records the session, window and agent pane, relative to the task folder.
const StateFile = ".mh/runner.toml"

// endingWait is how long starting a session waits for a server that is just ending.
var endingWait = 2 * time.Second

const endingPause = 20 * time.Millisecond

type Runner struct {
	// Socket adds -L <socket> to every call (runner.tmux.socket, for tests).
	Socket string
	// Out receives the attach hint from Focus when there's no client to switch.
	Out io.Writer
	// DebugOut receives every tmux command line when MH_DEBUG=1.
	DebugOut io.Writer
}

type state struct {
	Session string `toml:"session"`
	Window  string `toml:"window"`
	// AgentPane is empty when an older mh opened the window.
	AgentPane string `toml:"agent_pane"`
	// AgentSubmitted: mh pressed Enter after the last command it typed into the
	// agent pane. It only counts while the pane is starting, see checkStarting.
	AgentSubmitted bool `toml:"agent_submitted"`
}

func (r *Runner) Name() string { return "tmux" }

// Inside reports whether mh runs inside tmux. With a test socket, $TMUX names
// another server, so tests set TMUX themselves when they want this path.
func Inside() bool { return os.Getenv("TMUX") != "" }

// WindowSpec describes a window with one or more panes, side by side unless Stacked.
type WindowSpec struct {
	Session, Name, Dir string
	Panes              []Pane
	// Stacked puts the second pane above the first. Only for windows with two panes.
	Stacked bool
	// Zoom makes the last pane active and zooms the window on it. Only task
	// windows set it, and their last pane is the coordinator's.
	Zoom bool
}

// Pane is a shell with Keys, if any, typed into it. Submit presses Enter after them.
type Pane struct {
	Env    map[string]string
	Keys   string
	Submit bool
}

func (p Pane) submits() bool { return p.Submit && p.Keys != "" }

func (r *Runner) Open(ctx context.Context, s runner.SessionSpec) (runner.Handle, error) {
	agent := agentPane(s)
	w := WindowSpec{Session: s.Session, Name: s.Task, Dir: s.TaskDir, Stacked: s.Stacked, Zoom: s.Zoom, Panes: []Pane{{Env: s.Env}, agent}}
	return r.openWindow(ctx, w, func(h runner.Handle, panes []string) error {
		return writeState(s.TaskDir, state{Session: h.Session, Window: h.Window, AgentPane: panes[1], AgentSubmitted: agent.submits()})
	})
}

func agentPane(s runner.SessionSpec) Pane {
	env := maps.Clone(s.Env)
	if env == nil {
		env = map[string]string{}
	}
	maps.Copy(env, s.AgentEnv)
	command := s.AgentCommand
	if len(command) > 0 {
		command = slices.Concat(s.AgentWrapper, command)
	}
	keys := runner.Quote(withoutEnv(command, s.AgentUnset))
	if keys != "" && len(s.Services) > 0 {
		keys = runner.Quote(append([]string{"mh", "service", "start"}, s.Services...)) + " && " + keys
	}
	return Pane{Env: env, Keys: keys, Submit: s.Submit}
}

// withoutEnv prefixes argv with env(1): tmux can't remove a variable from a
// pane, and the pane's shell should keep it.
func withoutEnv(argv, unset []string) []string {
	if len(argv) == 0 || len(unset) == 0 {
		return argv
	}
	prefixed := []string{"env"}
	for _, name := range unset {
		prefixed = append(prefixed, "-u", name)
	}
	return append(prefixed, argv...)
}

func (r *Runner) Relaunch(ctx context.Context, h runner.Handle, taskDir string, build func() (runner.SessionSpec, error)) (runner.Relaunched, error) {
	unknown := runner.Relaunched{Outcome: runner.PaneUnknown}
	st, _ := readState(taskDir)
	// The recorded pane belongs to the recorded window. h is another one when
	// it was found by name, for example after tmux restarted and reused the IDs.
	if st.AgentPane == "" || st.Window != h.Window {
		return unknown, nil
	}
	panes, err := r.panes(ctx)
	if err != nil {
		return runner.Relaunched{}, err
	}
	i := slices.IndexFunc(panes, func(p pane) bool { return p.id == st.AgentPane })
	if i < 0 {
		return r.replaceAgentPane(ctx, h, taskDir, build, st)
	}
	p, err := r.checkStarting(ctx, panes[i], st.AgentSubmitted)
	if err != nil {
		return runner.Relaunched{}, err
	}
	switch {
	case p.window != h.Window: // moved, so what's in it may not be the task's
		return unknown, nil
	case p.dead:
		return r.replaceAgentPane(ctx, h, taskDir, build, st)
	case Inside() && os.Getenv("TMUX_PANE") == p.id:
		return runner.Relaunched{Outcome: runner.PaneOwn}, nil
	case p.starting && st.AgentSubmitted: // C-u wouldn't remove that command
		return runner.Relaunched{Outcome: runner.PaneLaunching}, nil
	case !p.starting && !procx.IsShell(p.command):
		return runner.Relaunched{Outcome: runner.PaneBusy, Command: p.command}, nil
	}

	agent, _, zoom, err := buildAgent(build)
	if err != nil {
		return runner.Relaunched{}, err
	}
	if p.inMode { // copy mode would take the keys
		if _, err := r.run(ctx, "send-keys", "-t", p.id, "-X", "cancel"); err != nil {
			return runner.Relaunched{}, err
		}
	}
	// `mh up` may have left a command typed there.
	if _, err := r.run(ctx, "send-keys", "-t", p.id, "C-u"); err != nil {
		return runner.Relaunched{}, err
	}
	if !sameFolder(p.path, taskDir) {
		agent.Keys = runner.Quote([]string{"cd", taskDir}) + " && " + agent.Keys
	}
	st.AgentSubmitted = agent.submits()
	if err := writeState(taskDir, st); err != nil {
		return runner.Relaunched{}, err
	}
	if zoom {
		if err := r.focusZoom(ctx, p.id); err != nil {
			return runner.Relaunched{}, err
		}
	}
	if err := r.typeKeys(ctx, p.id, agent); err != nil {
		return runner.Relaunched{}, err
	}
	return runner.Relaunched{Outcome: runner.PaneReused}, nil
}

func buildAgent(build func() (runner.SessionSpec, error)) (agent Pane, stacked, zoom bool, err error) {
	s, err := build()
	if err == nil && len(s.AgentCommand) == 0 {
		err = errors.New("no agent command")
	}
	if err != nil {
		return Pane{}, false, false, err
	}
	return agentPane(s), s.Stacked, s.Zoom, nil
}

// replaceAgentPane splits a new agent pane into h and records it. On failure it
// removes the pane.
func (r *Runner) replaceAgentPane(ctx context.Context, h runner.Handle, taskDir string, build func() (runner.SessionSpec, error), st state) (_ runner.Relaunched, err error) {
	if err := checkFolder(taskDir); err != nil {
		return runner.Relaunched{}, err
	}
	agent, stacked, zoom, err := buildAgent(build)
	if err != nil {
		return runner.Relaunched{}, err
	}
	id, err := r.splitPane(ctx, h.Window, taskDir, agent.Env, stacked)
	if err != nil {
		return runner.Relaunched{}, err
	}
	defer func() {
		if err != nil {
			_, _ = r.run(context.WithoutCancel(ctx), "kill-pane", "-t", id)
		}
	}()
	st.AgentPane, st.AgentSubmitted = id, agent.submits()
	if err := writeState(taskDir, st); err != nil {
		return runner.Relaunched{}, err
	}
	if zoom {
		if err := r.focusZoom(ctx, id); err != nil {
			return runner.Relaunched{}, err
		}
	}
	if err := r.typeKeys(ctx, id, agent); err != nil {
		return runner.Relaunched{}, err
	}
	return runner.Relaunched{Outcome: runner.PaneReplaced}, nil
}

func sameFolder(a, b string) bool {
	fa, err := os.Stat(a)
	if err != nil {
		return false
	}
	fb, err := os.Stat(b)
	return err == nil && os.SameFile(fa, fb)
}

// OpenWindow appends a window to w.Session, creating the session if missing. It
// doesn't select the window. On failure it removes whatever it created.
func (r *Runner) OpenWindow(ctx context.Context, w WindowSpec) (runner.Handle, error) {
	return r.openWindow(ctx, w, func(runner.Handle, []string) error { return nil })
}

// openWindow calls built with the pane IDs once all panes exist, before typing into them.
func (r *Runner) openWindow(ctx context.Context, w WindowSpec, built func(h runner.Handle, panes []string) error) (_ runner.Handle, err error) {
	if w.Session == "" || strings.ContainsAny(w.Session, ":.") {
		return runner.Handle{}, fmt.Errorf("invalid tmux session name %q", w.Session)
	}
	if len(w.Panes) == 0 {
		return runner.Handle{}, fmt.Errorf("window %s has no panes", w.Name)
	}
	if err := checkFolder(w.Dir); err != nil {
		return runner.Handle{}, err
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

	args := []string{"new-window", "-d", "-a", "-P", "-F", "#{window_id}\t#{pane_id}", "-t", exactSession(w.Session) + ":{end}", "-n", literal(w.Name), "-c", literal(w.Dir)}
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
		if pane, err = r.splitPane(ctx, pane, w.Dir, p.Env, w.Stacked); err != nil {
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
	if err := built(h, panes); err != nil {
		return runner.Handle{}, err
	}
	if w.Zoom {
		if err := r.focusZoom(ctx, panes[len(panes)-1]); err != nil {
			return runner.Handle{}, err
		}
	}
	for i, p := range w.Panes {
		if err := r.typeKeys(ctx, panes[i], p); err != nil {
			return runner.Handle{}, err
		}
	}
	return h, nil
}

// checkFolder is needed because tmux silently starts panes elsewhere when the
// folder is missing.
func checkFolder(dir string) error {
	fi, err := os.Stat(dir)
	if err == nil && !fi.IsDir() {
		err = fmt.Errorf("%s is not a folder", dir)
	}
	return err
}

// splitPane adds a pane to the right of target, or above it if stacked, and returns its ID.
func (r *Runner) splitPane(ctx context.Context, target, dir string, env map[string]string, stacked bool) (string, error) {
	args := []string{"split-window", "-h"}
	if stacked {
		args = []string{"split-window", "-v", "-b"}
	}
	args = append(args, "-d", "-P", "-F", "#{pane_id}", "-t", target, "-c", literal(dir))
	return r.run(ctx, append(args, runner.EnvArgs(env)...)...)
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

// focusZoom selects pane and leaves its window zoomed on it. select-pane
// unzooms a window that was zoomed on another pane, so read the flag after
// selecting: a window already zoomed on pane stays zoomed.
func (r *Runner) focusZoom(ctx context.Context, pane string) error {
	if _, err := r.run(ctx, "select-pane", "-t", pane); err != nil {
		return err
	}
	zoomed, err := r.run(ctx, "display-message", "-p", "-t", pane, "#{window_zoomed_flag}")
	if err != nil {
		return err
	}
	if zoomed != "1" {
		_, err = r.run(ctx, "resize-pane", "-Z", "-t", pane)
	}
	return err
}

// currentSession is the session mh runs in. Only call it inside tmux.
func (r *Runner) currentSession(ctx context.Context) (string, error) {
	return r.displayCurrent(ctx, "#{session_name}")
}

// displayCurrent expands format for the pane mh runs in. Only call it inside tmux.
func (r *Runner) displayCurrent(ctx context.Context, format string) (string, error) {
	args := []string{"display-message", "-p"}
	if pane := os.Getenv("TMUX_PANE"); pane != "" {
		args = append(args, "-t", pane)
	}
	return r.run(ctx, append(args, format)...)
}

// ensureSession creates session if missing and returns its initial window's ID.
func (r *Runner) ensureSession(ctx context.Context, session, dir string) (string, error) {
	exists := func() bool {
		_, err := r.run(ctx, "has-session", "-t", exactSession(session))
		return err == nil
	}
	if exists() {
		return "", nil
	}
	for deadline := time.Now().Add(endingWait); ; {
		w, err := r.run(ctx, "new-session", "-d", "-P", "-F", "#{window_id}", "-s", literal(session), "-c", literal(dir))
		if err == nil {
			return w, nil
		}
		// Lost a race with another mh creating the same session.
		if exists() {
			return "", nil
		}
		// An ending server's socket took the call, so tmux didn't start a new server.
		if !serverEnding(err) || time.Now().After(deadline) {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(endingPause):
		}
	}
}

type win struct{ session, id, name string }

// windows lists every session's windows, or none when no server is running or
// it's just ending. It leaves out services' windows, whose names can be the same
// as a task's.
func (r *Runner) windows(ctx context.Context) ([]win, error) {
	out, err := r.run(ctx, "list-windows", "-a", "-F", "#{session_name}\t#{window_id}\t#{"+serviceOption+"}\t#{window_name}")
	if err != nil {
		if noServer(err) {
			return nil, nil
		}
		return nil, err
	}
	var wins []win
	for line := range strings.SplitSeq(out, "\n") {
		if f := strings.SplitN(line, "\t", 4); len(f) == 4 && f[2] == "" {
			// tmux stores a backslash in a name as two.
			wins = append(wins, win{f[0], f[1], strings.ReplaceAll(f[3], `\\`, `\`)})
		}
	}
	return wins, nil
}

type pane struct {
	session, window, id string
	dead, inMode        bool
	pid, server         int // the pane's process and the tmux server
	command, path       string
	// starting is set by checkStarting: tmux hasn't run the pane's program yet, or
	// only just did. command says nothing then, and typed keys wait for the program.
	starting bool
}

// starting reports whether a pane's process is still the child that the tmux
// server forked for it: that has the server's name until it execs the pane's
// program. Tests replace it.
var starting = func(pid, server int) bool {
	s, err := procx.Get(server)
	if err != nil {
		return false
	}
	p, err := procx.Get(pid)
	return err == nil && p.Name == s.Name
}

// checkStarting returns p with starting set. If p shows a program that isn't a
// shell, it reads the pane again, since p can be from just before the shell
// started. With a submitted command, such a shell counts as starting, since it may
// not have read the command yet, and so does a starting pane that reads as a
// shell: tmux names the pane's shell when it can't tell what runs there.
func (r *Runner) checkStarting(ctx context.Context, p pane, submitted bool) (pane, error) {
	shell := procx.IsShell(p.command)
	if p.dead || shell && !submitted {
		return p, nil
	}
	if p.starting = starting(p.pid, p.server); p.starting || shell {
		return p, nil
	}
	panes, err := r.panes(ctx)
	if err != nil {
		return pane{}, err
	}
	if i := slices.IndexFunc(panes, func(q pane) bool { return q.id == p.id && q.pid == p.pid }); i >= 0 {
		p = panes[i]
		p.starting = submitted && !p.dead && procx.IsShell(p.command)
	}
	return p, nil
}

// panes lists every session's panes, or none when no server is running or it's just ending.
func (r *Runner) panes(ctx context.Context) ([]pane, error) {
	out, err := r.run(ctx, "list-panes", "-a", "-F", "#{session_name}\t#{window_id}\t#{pane_id}\t#{pane_dead}\t#{pane_in_mode}\t#{pane_pid}\t#{pid}\t#{pane_current_command}\t#{pane_current_path}")
	if err != nil {
		if noServer(err) {
			return nil, nil
		}
		return nil, err
	}
	var panes []pane
	for line := range strings.SplitSeq(out, "\n") {
		if f := strings.SplitN(line, "\t", 9); len(f) == 9 {
			p := pane{session: f[0], window: f[1], id: f[2], dead: f[3] == "1", inMode: f[4] != "0", command: f[7], path: f[8]}
			p.pid, _ = strconv.Atoi(f[5])
			p.server, _ = strconv.Atoi(f[6])
			panes = append(panes, p)
		}
	}
	return panes, nil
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
	prefer := append(r.currentSessions(ctx), st.Session)
	pick := func(match func(win) bool) (runner.Handle, bool) {
		var found []runner.Handle
		for _, w := range wins {
			if match(w) {
				found = append(found, runner.Handle{Session: w.session, Window: w.id})
			}
		}
		return preferred(found, prefer)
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

func (r *Runner) FindPane(ctx context.Context, id string) (runner.Handle, bool, error) {
	if id == "" {
		return runner.Handle{}, false, nil
	}
	panes, err := r.panes(ctx)
	if err != nil {
		return runner.Handle{}, false, err
	}
	var found []runner.Handle
	for _, p := range panes {
		if p.id == id {
			found = append(found, runner.Handle{Session: p.session, Window: p.window})
		}
	}
	h, ok := preferred(found, r.currentSessions(ctx))
	return h, ok, nil
}

// AgentCommand returns the name of the program in the foreground of the task's
// recorded agent pane, such as a shell's when the pane is idle. In that pane
// itself, it's the caller's own name. ok is false if the task has no open window,
// or the pane isn't known, was closed, moved to another window, or has exited. If
// it's still starting, command is empty, and launching reports whether mh already
// submitted a command there.
// It only runs tmux's list commands, which don't start a server.
func (r *Runner) AgentCommand(ctx context.Context, task, taskDir string) (command string, launching, ok bool, err error) {
	st, _ := readState(taskDir)
	if st.Window == "" || st.AgentPane == "" {
		return "", false, false, nil
	}
	wins, err := r.windows(ctx)
	if err != nil {
		return "", false, false, err
	}
	// As in Find: after a restart, tmux may reuse the ID for another window.
	if !slices.ContainsFunc(wins, func(w win) bool { return w.id == st.Window && w.name == task }) {
		return "", false, false, nil
	}
	panes, err := r.panes(ctx)
	if err != nil {
		return "", false, false, err
	}
	i := slices.IndexFunc(panes, func(p pane) bool { return p.id == st.AgentPane && p.window == st.Window })
	if i < 0 {
		return "", false, false, nil
	}
	p, err := r.checkStarting(ctx, panes[i], st.AgentSubmitted)
	switch {
	case err != nil || p.dead:
		return "", false, false, err
	case p.starting:
		return "", st.AgentSubmitted, true, nil
	}
	return p.command, false, true, nil
}

// InAgentPane reports whether mh itself runs in the task's recorded agent pane.
func InAgentPane(taskDir string) bool {
	st, _ := readState(taskDir)
	return Inside() && st.AgentPane != "" && os.Getenv("TMUX_PANE") == st.AgentPane
}

// currentSessions is the session mh runs in, or none outside tmux.
func (r *Runner) currentSessions(ctx context.Context) []string {
	if Inside() {
		if cur, err := r.currentSession(ctx); err == nil {
			return []string{cur}
		}
	}
	return nil
}

// preferred returns the first window found. One linked into several sessions is
// found once per session, and the first of sessions that has it wins: callers put
// the current session first, so that Focus doesn't switch away.
func preferred(found []runner.Handle, sessions []string) (runner.Handle, bool) {
	if len(found) == 0 {
		return runner.Handle{}, false
	}
	for _, s := range sessions {
		if h := (runner.Handle{Session: s, Window: found[0].Window}); slices.Contains(found, h) {
			return h, true
		}
	}
	return found[0], true
}

// Focus selects the window, and switches the client of the session mh runs in to
// it. If that session has none, or outside tmux, it prints how to attach.
func (r *Runner) Focus(ctx context.Context, h runner.Handle) error {
	if _, err := r.run(ctx, "select-window", "-t", h.Window); err != nil {
		return err
	}
	if Inside() {
		out, err := r.displayCurrent(ctx, "#{session_attached} #{session_name}")
		if err != nil {
			return err
		}
		clients, current, _ := strings.Cut(out, " ")
		// Without a client in this session, switch-client would take one from another.
		// For an unknown pane, clients is empty in tmux 3.2 and later; older ones fail above.
		if clients != "" && clients != "0" {
			if current != h.Session {
				_, err = r.run(ctx, "switch-client", "-t", exactSession(h.Session))
			}
			return err
		}
	}
	fmt.Fprintf(r.Out, "attach with: %s\n", r.AttachCommand(h.Session))
	return nil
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

func writeState(taskDir string, st state) error {
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(st); err != nil {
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

// RecordedPane returns the ID of the agent pane recorded for the task, or "".
func RecordedPane(taskDir string) string {
	st, _ := readState(taskDir)
	return st.AgentPane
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
	return stderrHas(err, "no server running") || stderrHas(err, "error connecting to") || serverEnding(err)
}

// serverEnding reports whether tmux reached a server that is just ending: for a
// moment, its socket still takes connections and drops them.
func serverEnding(err error) bool { return stderrHas(err, "server exited") }

func stderrHas(err error, msg string) bool {
	te, ok := errors.AsType[*Error](err)
	return ok && strings.Contains(te.Stderr, msg)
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
	// Or a server that mh starts from a coordinator's shell would pass them to every window.
	cmd.Env = runner.Outside()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", &Error{Args: sub, Stderr: stderr.String(), Err: err}
	}
	return strings.TrimRight(stdout.String(), "\n"), nil
}
