package tmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/gitx"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// gateVar makes the test binary a shell that starts only once the file it names exists.
const gateVar = "MH_TEST_SHELL_GATE"

func TestMain(m *testing.M) {
	if gate := os.Getenv(gateVar); gate != "" {
		for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(gate); err == nil {
				fmt.Fprintln(os.Stderr, syscall.Exec("/bin/sh", []string{"sh"}, os.Environ()))
				break
			}
		}
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func tmuxOut(t *testing.T, socket string, args ...string) string {
	t.Helper()
	out, err := exec.Command("tmux", append([]string{"-L", socket}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("tmux %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func waitFile(t *testing.T, path string) string {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if b, err := os.ReadFile(path); err == nil && bytes.HasSuffix(b, []byte("\n")) {
			return string(b)
		}
	}
	t.Fatalf("%s never appeared", path)
	return ""
}

func taskDir(t *testing.T, root, name string) string {
	t.Helper()
	dir := filepath.Join(root, "tasks", name)
	if err := os.MkdirAll(filepath.Join(dir, ".mh"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// spec types a command that records the agent pane's env, cwd and an awkward argument to out.
func spec(name, dir, out string) runner.SessionSpec {
	return runner.SessionSpec{
		Task: name, TaskDir: dir, Session: "home",
		Env:      map[string]string{"MH_TASK": name, "MH_TASK_DIR": dir},
		AgentEnv: map[string]string{"MH_ROLE": "coordinator"},
		AgentCommand: []string{"sh", "-c", `printf '%s|%s|%s|%s\n' "$MH_ROLE" "$MH_TASK" "$PWD" "$1" > "$2"`,
			"sh", "it's a;\ntest $HOME", out},
		Submit: true,
	}
}

func TestOpenFindFocusClose(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	ctx := context.Background()
	var hint bytes.Buffer
	r := &Runner{Socket: sock, Out: &hint}

	dir1 := taskDir(t, e.Root, "t1")
	out1 := filepath.Join(e.Root, "t1.out")
	h1, err := r.Open(ctx, spec("t1", dir1, out1))
	if err != nil {
		t.Fatal(err)
	}
	if h1.Session != "home" || !strings.HasPrefix(h1.Window, "@") {
		t.Fatalf("handle = %+v", h1)
	}
	if got, want := waitFile(t, out1), "coordinator|t1|"+dir1+"|it's a;\ntest $HOME\n"; got != want {
		t.Errorf("agent pane got %q, want %q", got, want)
	}
	if got := tmuxOut(t, sock, "list-windows", "-t", "=home", "-F", "#{window_name}"); got != "t1" {
		t.Errorf("windows in home = %q, want only t1 (placeholder killed)", got)
	}
	panes := strings.Fields(tmuxOut(t, sock, "list-panes", "-t", h1.Window, "-F", "#{pane_id}"))
	if len(panes) != 2 {
		t.Fatalf("panes = %v", panes)
	}
	shellOut := filepath.Join(e.Root, "shell.out")
	tmuxOut(t, sock, "send-keys", "-t", panes[0], `printf '%s|%s|%s\n' "${MH_ROLE-unset}" "$MH_TASK" "$PWD" > `+shellOut, "Enter")
	if got, want := waitFile(t, shellOut), "unset|t1|"+dir1+"\n"; got != want {
		t.Errorf("shell pane got %q, want %q", got, want)
	}
	state, err := os.ReadFile(filepath.Join(dir1, StateFile))
	if want := fmt.Sprintf("session = \"home\"\nwindow = %q\nagent_pane = %q\nagent_submitted = true\n", h1.Window, panes[1]); err != nil || string(state) != want {
		t.Errorf("runner.toml = %q, %v", state, err)
	}

	dir2 := taskDir(t, e.Root, "t2")
	h2, err := r.Open(ctx, spec("t2", dir2, filepath.Join(e.Root, "t2.out")))
	if err != nil {
		t.Fatal(err)
	}
	if got := tmuxOut(t, sock, "list-windows", "-t", "=home", "-F", "#{window_name}"); got != "t1\nt2" {
		t.Errorf("windows in home = %q", got)
	}

	if h, ok, err := r.Find(ctx, "t1", dir1); err != nil || !ok || h != h1 {
		t.Errorf("Find t1 = %+v, %v, %v", h, ok, err)
	}
	// A recorded ID that now names another window falls back to the name.
	if err := os.WriteFile(filepath.Join(dir1, StateFile), []byte(`session = "home"`+"\n"+`window = "`+h2.Window+`"`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if h, ok, err := r.Find(ctx, "t1", dir1); err != nil || !ok || h != h1 {
		t.Errorf("Find t1 with stale ID = %+v, %v, %v", h, ok, err)
	}
	if _, ok, err := r.Find(ctx, "nope", taskDir(t, e.Root, "nope")); err != nil || ok {
		t.Errorf("Find nope = %v, %v", ok, err)
	}

	if err := r.Focus(ctx, h1); err != nil {
		t.Fatal(err)
	}
	if got := tmuxOut(t, sock, "list-windows", "-t", "=home", "-f", "#{window_active}", "-F", "#{window_id}"); got != h1.Window {
		t.Errorf("active window = %s, want %s", got, h1.Window)
	}
	if want := "attach with: tmux -L " + sock + " attach -t home\n"; hint.String() != want {
		t.Errorf("attach hint = %q, want %q", hint.String(), want)
	}

	if err := r.Close(ctx, h1); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := r.Find(ctx, "t1", dir1); ok {
		t.Error("t1 still found after Close")
	}
}

// TestStacked also relaunches with the other value, as after a config change.
func TestStacked(t *testing.T) {
	for _, opened := range []bool{false, true} {
		for _, relaunched := range []bool{false, true} {
			t.Run(fmt.Sprintf("opened=%v relaunched=%v", opened, relaunched), func(t *testing.T) {
				e := testutil.Env(t)
				r := &Runner{Socket: testutil.Tmux(t)}
				s := spec("t1", taskDir(t, e.Root, "t1"), "")
				run := func(name string, stacked bool, start func()) {
					t.Helper()
					out := filepath.Join(e.Root, name)
					s.Stacked = stacked
					s.AgentCommand = []string{"sh", "-c", `echo "$TMUX_PANE" > "$1"`, "sh", out}
					start()
					agent := strings.TrimSpace(waitFile(t, out))
					if st, err := readState(s.TaskDir); err != nil || st.AgentPane != agent {
						t.Errorf("%s: runner.toml = %+v, %v; the command ran in %s", name, st, err, agent)
					}
					want := "shell 0 0 active\nagent right 0"
					if stacked {
						want = "agent 0 0\nshell 0 below active"
					}
					got := tmuxOut(t, r.Socket, "list-panes", "-t", "=home:t1", "-F",
						"#{?#{==:#{pane_id},"+agent+"},agent,shell} #{?pane_left,right,0} #{?pane_top,below,0}#{?pane_active, active,}")
					if got != want {
						t.Errorf("%s: panes = %q, want %q", name, got, want)
					}
				}

				var h runner.Handle
				run("open", opened, func() {
					var err error
					if h, err = r.Open(context.Background(), s); err != nil {
						t.Fatal(err)
					}
				})
				st, err := readState(s.TaskDir)
				if err != nil {
					t.Fatal(err)
				}
				tmuxOut(t, r.Socket, "kill-pane", "-t", st.AgentPane)
				run("relaunch", relaunched, func() { relaunch(t, r, h, s, runner.Relaunched{Outcome: runner.PaneReplaced}) })
			})
		}
	}
}

func TestOpenWithoutSubmit(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	dir := taskDir(t, e.Root, "t1")
	s := spec("t1", dir, filepath.Join(e.Root, "t1.out"))
	s.Submit = false
	r := &Runner{Socket: sock}
	h, err := r.Open(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	pane := strings.Fields(tmuxOut(t, sock, "list-panes", "-t", h.Window, "-F", "#{pane_id}"))[1]
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if strings.Contains(tmuxOut(t, sock, "capture-pane", "-p", "-J", "-t", pane), "it'\\''s a;") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("command never typed")
		}
	}
	if _, err := os.Stat(filepath.Join(e.Root, "t1.out")); err == nil {
		t.Error("command ran without Submit")
	}
}

func TestInsideTmux(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	testutil.InsideTmux(t, sock, "work")
	var hint bytes.Buffer
	r := &Runner{Socket: sock, Out: &hint}
	h, err := r.Open(context.Background(), spec("t1", taskDir(t, e.Root, "t1"), filepath.Join(e.Root, "t1.out")))
	if err != nil {
		t.Fatal(err)
	}
	if h.Session != "home" {
		t.Errorf("session = %q, want the spec's", h.Session)
	}
	if got := testutil.TmuxClientSession(t, sock); got != "work" {
		t.Errorf("Open switched the client to %q", got)
	}
	if err := r.Focus(context.Background(), h); err != nil || hint.Len() != 0 {
		t.Errorf("Focus inside: %v, printed %q", err, hint.String())
	}
	if got := testutil.TmuxClientSession(t, sock); got != "home" {
		t.Errorf("after Focus the client shows %q", got)
	}
}

func TestFocusClients(t *testing.T) {
	for name, c := range map[string]struct {
		inside func(t *testing.T, sock string)
		client string // the session it shows afterwards
		hint   bool
	}{
		"no client on the server": {func(t *testing.T, sock string) {
			testutil.InsideDetachedTmux(t, sock, "work")
		}, "", true},
		"a client on another session": {func(t *testing.T, sock string) {
			testutil.InsideTmux(t, sock, "user")
			testutil.InsideDetachedTmux(t, sock, "work")
		}, "user", true},
		"the window's session, without a client": {func(t *testing.T, sock string) {
			testutil.InsideDetachedTmux(t, sock, "home")
		}, "", true},
		"the window's session, with a client": {func(t *testing.T, sock string) {
			testutil.InsideTmux(t, sock, "home")
		}, "home", false},
		"unknown pane": {func(t *testing.T, sock string) {
			testutil.InsideTmux(t, sock, "user")
			if exec.Command("tmux", "-L", sock, "display-message", "-p", "-t", "%99", "").Run() != nil {
				t.Skip("tmux before 3.2 fails for an unknown pane")
			}
			t.Setenv("TMUX_PANE", "%99")
		}, "user", true},
	} {
		t.Run(name, func(t *testing.T) {
			e := testutil.Env(t)
			sock := testutil.Tmux(t)
			c.inside(t, sock)
			var hint bytes.Buffer
			r := &Runner{Socket: sock, Out: &hint}
			h, err := r.Open(context.Background(), spec("t1", taskDir(t, e.Root, "t1"), filepath.Join(e.Root, "t1.out")))
			if err != nil {
				t.Fatal(err)
			}
			tmuxOut(t, sock, "new-window", "-t", "=home:", "-n", "front")
			want := ""
			if c.hint {
				want = "attach with: tmux -L " + sock + " attach -t home\n"
			}
			if err := r.Focus(context.Background(), h); err != nil || hint.String() != want {
				t.Errorf("Focus: %v, printed %q, want %q", err, hint.String(), want)
			}
			if got := tmuxOut(t, sock, "display-message", "-p", "-t", "=home:", "#{window_id}"); got != h.Window {
				t.Errorf("window %s is selected, want %s", got, h.Window)
			}
			if got := testutil.TmuxClientSession(t, sock); got != c.client {
				t.Errorf("the client shows %q, want %q", got, c.client)
			}
		})
	}
}

func TestWindowOrder(t *testing.T) {
	for name, c := range map[string]struct {
		conf  string
		first int
	}{
		"defaults":   {"", 0},
		"renumbered": {"set -g base-index 1\nset -g renumber-windows on\n", 1},
	} {
		t.Run(name, func(t *testing.T) {
			e := testutil.Env(t)
			sock := testutil.Tmux(t)
			if err := os.WriteFile(filepath.Join(e.Home, ".tmux.conf"), []byte(c.conf), 0o644); err != nil {
				t.Fatal(err)
			}
			r := &Runner{Socket: sock}
			open := func(name string) runner.Handle {
				t.Helper()
				h, err := r.OpenWindow(context.Background(), WindowSpec{Session: "home", Name: name, Dir: e.Root, Panes: []Pane{{}}})
				if err != nil {
					t.Fatal(err)
				}
				return h
			}
			check := func(want string) {
				t.Helper()
				if got := tmuxOut(t, sock, "list-windows", "-t", "=home", "-F", "#{window_index}#{window_name}#{?window_active,*,}"); got != want {
					t.Errorf("windows = %q, want %q", got, want)
				}
			}
			open("a")
			b := open("b")
			open("c")
			i := c.first
			check(fmt.Sprintf("%da*\n%db\n%dc", i, i+1, i+2))
			// A gap in the middle isn't filled.
			if err := r.Close(context.Background(), b); err != nil {
				t.Fatal(err)
			}
			open("d")
			last := i + 2
			if c.conf != "" {
				last = i + 1
			}
			check(fmt.Sprintf("%da*\n%dc\n%dd", i, last, last+1))
		})
	}
}

func TestOpenWindowPanes(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	ctx := context.Background()
	r := &Runner{Socket: sock}
	// tmux would expand #S and drop the final semicolon.
	dir := filepath.Join(e.Root, "a #S;")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(e.Root, "out")
	w := WindowSpec{Session: "home", Name: `v1.2:x #S \ y;`, Dir: dir, Panes: []Pane{
		{Env: map[string]string{"P": "0"}},
		{Env: map[string]string{"P": "1;"}, Keys: `printf '%s|%s\n' "$P" "$PWD" > ` + out + ";", Submit: true},
		{Keys: "typed only;"},
		{},
	}}
	h, err := r.OpenWindow(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := waitFile(t, out), "1;|"+dir+"\n"; got != want {
		t.Errorf("second pane printed %q, want %q", got, want)
	}
	panes := strings.Split(tmuxOut(t, sock, "list-panes", "-t", h.Window, "-F", "#{pane_id} #{pane_width} #{pane_start_path}"), "\n")
	if len(panes) != 4 {
		t.Fatalf("panes = %q", panes)
	}
	var ids []string
	lo, hi := 1000, 0
	for _, p := range panes {
		f := strings.SplitN(p, " ", 3)
		width, _ := strconv.Atoi(f[1])
		ids, lo, hi = append(ids, f[0]), min(lo, width), max(hi, width)
		if f[2] != dir {
			t.Errorf("pane folder = %q, want %q", f[2], dir)
		}
	}
	if hi-lo > 3 {
		t.Errorf("uneven panes: %q", panes)
	}
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(tmuxOut(t, sock, "capture-pane", "-p", "-J", "-t", ids[2]), "typed only;"); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("third pane: nothing typed")
		}
	}

	if got, ok, err := r.FindIn(ctx, "home", w.Name); err != nil || !ok || got != h {
		t.Errorf("FindIn = %+v, %v, %v", got, ok, err)
	}
	for _, c := range [][2]string{{"hom", w.Name}, {"other", w.Name}, {"home", "v1"}} {
		if _, ok, err := r.FindIn(ctx, c[0], c[1]); err != nil || ok {
			t.Errorf("FindIn%q = %v, %v", c, ok, err)
		}
	}
}

func TestOpenWithoutCommand(t *testing.T) {
	e := testutil.Env(t)
	t.Setenv("MH_DEBUG", "1")
	var debug bytes.Buffer
	r := &Runner{Socket: testutil.Tmux(t), DebugOut: &debug}
	s := spec("t1", taskDir(t, e.Root, "t1"), "")
	s.AgentCommand = nil
	if _, err := r.Open(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if got := debug.String(); !strings.Contains(got, "split-window") || strings.Contains(got, "send-keys") {
		t.Errorf("commands:\n%s", got)
	}
}

func TestOpenWindowInvalid(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	file := filepath.Join(e.Root, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	one := []Pane{{}}
	for _, c := range []struct {
		w    WindowSpec
		want string
	}{
		{WindowSpec{Name: "w", Dir: e.Root, Panes: one}, `invalid tmux session name ""`},
		{WindowSpec{Session: "a.b", Name: "w", Dir: e.Root, Panes: one}, `invalid tmux session name "a.b"`},
		{WindowSpec{Session: "home", Name: "w", Dir: e.Root}, "no panes"},
		{WindowSpec{Session: "home", Name: "w", Dir: file + "-gone", Panes: one}, "no such file"},
		{WindowSpec{Session: "home", Name: "w", Dir: file, Panes: one}, "is not a folder"},
	} {
		if _, err := (&Runner{Socket: sock}).OpenWindow(context.Background(), c.w); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.w, err, c.want)
		}
	}
	if exec.Command("tmux", "-L", sock, "has-session").Run() == nil {
		t.Error("a session was created")
	}
}

func TestOpenWindowCleansUp(t *testing.T) {
	for _, existing := range []bool{false, true} {
		for _, sub := range []string{"new-window", "move-window", "split-window", "select-layout", "send-keys"} {
			if existing && sub == "move-window" {
				continue
			}
			t.Run(fmt.Sprintf("%s existing=%v", sub, existing), func(t *testing.T) {
				e := testutil.Env(t)
				sock := testutil.Tmux(t)
				list := func() string { return tmuxOut(t, sock, "list-windows", "-a", "-F", "#{window_id} #{window_name}") }
				// Keeps the server up, so that list works after home is gone.
				tmuxOut(t, sock, "new-session", "-d", "-s", "other", "-n", "w")
				if existing {
					tmuxOut(t, sock, "new-session", "-d", "-s", "home", "-n", "w")
				}
				before := list()
				testutil.FailTmux(t, sub)
				h, err := (&Runner{Socket: sock}).OpenWindow(context.Background(),
					WindowSpec{Session: "home", Name: "w", Dir: e.Root, Panes: []Pane{{}, {}, {Keys: "true"}}})
				if err == nil || !strings.Contains(err.Error(), "boom") || h != (runner.Handle{}) {
					t.Errorf("OpenWindow = %+v, %v", h, err)
				}
				if got := list(); got != before {
					t.Errorf("windows = %q, want %q", got, before)
				}
			})
		}
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

// TestOpenWindowAfterLastClosed closes the server's last window right before a
// command, which then usually reaches the server while it's ending: one that has
// only just started takes longest to end.
func TestOpenWindowAfterLastClosed(t *testing.T) {
	for _, before := range []string{"has-session", "new-session"} {
		t.Run(before, func(t *testing.T) {
			e := testutil.Env(t)
			t.Setenv("MH_DEBUG", "1")
			sock := testutil.Tmux(t)
			tmuxOut(t, sock, "new-session", "-d", "-s", "other")
			closed := false
			// mh prints a command before it runs it.
			r := &Runner{Socket: sock, DebugOut: writerFunc(func(line []byte) (int, error) {
				if !closed && strings.Contains(string(line), " "+before+" ") {
					closed = true
					tmuxOut(t, sock, "kill-window", "-t", "=other:")
				}
				return len(line), nil
			})}
			if _, err := r.OpenWindow(context.Background(), WindowSpec{Session: "home", Name: "w", Dir: e.Root, Panes: []Pane{{}}}); err != nil {
				t.Fatal(err)
			}
			if got := tmuxOut(t, sock, "list-windows", "-a", "-F", "#{session_name} #{window_name}"); got != "home w" || !closed {
				t.Errorf("windows = %q, closed the last one: %v", got, closed)
			}
		})
	}
}

func TestOpenWindowRetriesWhileServerEnds(t *testing.T) {
	e := testutil.Env(t)
	t.Setenv("MH_DEBUG", "1")
	var debug bytes.Buffer
	r := &Runner{Socket: testutil.Tmux(t), DebugOut: &debug}
	testutil.EndingTmux(t, "new-session", 2)
	if _, err := r.OpenWindow(context.Background(), WindowSpec{Session: "home", Name: "w", Dir: e.Root, Panes: []Pane{{}}}); err != nil {
		t.Fatal(err)
	}
	if got := tmuxOut(t, r.Socket, "list-windows", "-a", "-F", "#{session_name} #{window_name}"); got != "home w" {
		t.Errorf("windows = %q", got)
	}
	if n := strings.Count(debug.String(), " new-session "); n != 3 {
		t.Errorf("%d new-session calls, want 3:\n%s", n, debug.String())
	}
}

func TestOpenWindowGivesUpOnEndingServer(t *testing.T) {
	e := testutil.Env(t)
	r := &Runner{Socket: testutil.Tmux(t)}
	wait := endingWait
	t.Cleanup(func() { endingWait = wait })
	endingWait = 50 * time.Millisecond
	testutil.EndingTmux(t, "new-session", 0)
	_, err := r.OpenWindow(context.Background(), WindowSpec{Session: "home", Name: "w", Dir: e.Root, Panes: []Pane{{}}})
	if err == nil || !strings.Contains(err.Error(), "server exited unexpectedly") {
		t.Errorf("OpenWindow = %v", err)
	}
	if exec.Command("tmux", "-L", r.Socket, "has-session").Run() == nil {
		t.Error("a session was created")
	}
}

func TestOpenCleansUpWithoutState(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	tmuxOut(t, sock, "new-session", "-d", "-s", "home", "-n", "keep")
	dir := filepath.Join(e.Root, "t1")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".mh"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if h, err := (&Runner{Socket: sock}).Open(context.Background(), spec("t1", dir, "")); err == nil {
		t.Errorf("Open = %+v without runner.toml", h)
	}
	if got := tmuxOut(t, sock, "list-windows", "-a", "-F", "#{window_name}"); got != "keep" {
		t.Errorf("windows = %q", got)
	}
}

func TestFindWithoutServer(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	r := &Runner{Socket: sock}
	if _, ok, err := r.Find(context.Background(), "t1", taskDir(t, e.Root, "t1")); err != nil || ok {
		t.Errorf("Find = %v, %v", ok, err)
	}
}

func TestFindWhileServerEnds(t *testing.T) {
	e := testutil.Env(t)
	r := &Runner{Socket: testutil.Tmux(t)}
	ctx := context.Background()
	s := spec("t1", taskDir(t, e.Root, "t1"), filepath.Join(e.Root, "out"))
	if _, err := r.Open(ctx, s); err != nil {
		t.Fatal(err)
	}
	testutil.EndingTmux(t, "list-windows", 0)
	if h, ok, err := r.Find(ctx, s.Task, s.TaskDir); err != nil || ok {
		t.Errorf("Find = %+v, %v, %v", h, ok, err)
	}
	if h, ok, err := r.FindIn(ctx, s.Session, s.Task); err != nil || ok {
		t.Errorf("FindIn = %+v, %v, %v", h, ok, err)
	}
}

func TestNonUTF8Locale(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	t.Setenv("LC_ALL", "C")
	ctx := context.Background()
	r := &Runner{Socket: sock}
	h, err := r.OpenWindow(ctx, WindowSpec{Session: "home", Name: "naïve → x", Dir: e.Root, Panes: []Pane{{}}})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok, err := r.FindIn(ctx, "home", "naïve → x"); err != nil || !ok || got != h {
		t.Errorf("FindIn = %+v, %v, %v; want %+v", got, ok, err, h)
	}
}

func TestServerWithoutTaskVars(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	for _, k := range []string{"MH_TASK", "MH_TASK_DIR", "MH_ROLE", "MH_OTHER"} {
		t.Setenv(k, "leaked")
	}
	vars, err := gitx.AddNoHooks(nil) // as in the session of a review
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range vars {
		name, value, _ := strings.Cut(kv, "=")
		t.Setenv(name, value)
	}
	out := filepath.Join(e.Root, "out")
	_, err = (&Runner{Socket: sock}).OpenWindow(context.Background(), WindowSpec{Session: "home", Name: "w", Dir: e.Root, Panes: []Pane{
		{Keys: `echo "${MH_TASK-unset} ${MH_TASK_DIR-unset} ${MH_ROLE-unset} $MH_OTHER ${GIT_CONFIG_COUNT-unset} ${GIT_CONFIG_KEY_0-unset}" > ` + out, Submit: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got := waitFile(t, out); got != "unset unset unset leaked unset unset\n" {
		t.Errorf("pane has %q", got)
	}
}

func TestFindLinkedWindow(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	ctx := context.Background()
	r := &Runner{Socket: sock}
	dir := taskDir(t, e.Root, "t1")
	h, err := r.Open(ctx, spec("t1", dir, filepath.Join(e.Root, "t1.out")))
	if err != nil {
		t.Fatal(err)
	}
	// "a-other" sorts before "home" in list-windows -a, so a naive Find would pick it.
	pane := tmuxOut(t, sock, "new-session", "-d", "-s", "a-other", "-P", "-F", "#{pane_id}")
	tmuxOut(t, sock, "link-window", "-s", h.Window, "-t", "=a-other:")
	agent := panesOf(t, sock, h)[1]
	if got, ok, err := r.FindPane(ctx, agent); err != nil || !ok || got.Window != h.Window {
		t.Errorf("FindPane outside tmux = %+v, %v, %v", got, ok, err)
	}
	if got, ok, err := r.Find(ctx, "t1", dir); err != nil || !ok || got != h {
		t.Errorf("Find outside tmux = %+v, %v, %v; want the recorded session", got, ok, err)
	}
	t.Setenv("TMUX", "inside")
	t.Setenv("TMUX_PANE", pane)
	if got, ok, err := r.Find(ctx, "t1", dir); err != nil || !ok || got.Session != "a-other" || got.Window != h.Window {
		t.Errorf("Find inside a-other = %+v, %v, %v; want the current session", got, ok, err)
	}
	if got, ok, err := r.FindPane(ctx, agent); err != nil || !ok || got.Session != "a-other" || got.Window != h.Window {
		t.Errorf("FindPane inside a-other = %+v, %v, %v; want the current session", got, ok, err)
	}
}

func TestFindPane(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	ctx := context.Background()
	r := &Runner{Socket: sock}
	if _, ok, err := r.FindPane(ctx, "%0"); err != nil || ok {
		t.Errorf("without a server: %v, %v", ok, err)
	}
	var want []runner.Handle
	for _, name := range []string{"t1", "t2"} {
		h, err := r.Open(ctx, spec(name, taskDir(t, e.Root, name), filepath.Join(e.Root, name+".out")))
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, h)
	}
	for _, h := range want {
		for _, pane := range panesOf(t, sock, h) {
			if got, ok, err := r.FindPane(ctx, pane); err != nil || !ok || got != h {
				t.Errorf("FindPane(%s) = %+v, %v, %v; want %+v", pane, got, ok, err, h)
			}
		}
	}
	for _, pane := range []string{"%99", "%"} {
		if _, ok, err := r.FindPane(ctx, pane); err != nil || ok {
			t.Errorf("FindPane(%q) = %v, %v", pane, ok, err)
		}
	}
	testutil.EndingTmux(t, "list-panes", 0)
	if _, ok, err := r.FindPane(ctx, panesOf(t, sock, want[0])[0]); err != nil || ok {
		t.Errorf("while the server ends: %v, %v", ok, err)
	}
	testutil.FailTmux(t, "list-panes")
	if _, _, err := r.FindPane(ctx, "%99"); err == nil {
		t.Error("FindPane hid a tmux failure")
	}
	if _, ok, err := r.FindPane(ctx, ""); err != nil || ok {
		t.Errorf("without a pane: %v, %v; want no tmux call", ok, err)
	}
}

func panesOf(t *testing.T, sock string, h runner.Handle) []string {
	t.Helper()
	return strings.Fields(tmuxOut(t, sock, "list-panes", "-t", h.Window, "-F", "#{pane_id}"))
}

func waitPane(t *testing.T, sock, pane, format, want string) {
	t.Helper()
	got := ""
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if got = tmuxOut(t, sock, "display-message", "-p", "-t", pane, format); got == want {
			return
		}
	}
	t.Fatalf("%s of %s = %q, want %q", format, pane, got, want)
}

// waitShell waits for any shell, since macOS's /bin/sh runs as bash.
func waitShell(t *testing.T, sock, pane string) {
	t.Helper()
	got := ""
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if got = tmuxOut(t, sock, "display-message", "-p", "-t", pane, "#{pane_current_command}"); procx.IsShell(got) {
			return
		}
	}
	t.Fatalf("%s runs %q, want a shell", pane, got)
}

// relaunchable opens a task window with an idle agent pane, and returns a spec
// whose command appends a line with the pane's MH_ROLE and folder to out.
func relaunchable(t *testing.T, r *Runner, root string) (h runner.Handle, s runner.SessionSpec, agent, out string) {
	t.Helper()
	dir := taskDir(t, root, "it's t1")
	s = spec("t1", dir, "")
	s.AgentCommand = nil
	h, err := r.Open(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	agent = panesOf(t, r.Socket, h)[1]
	waitShell(t, r.Socket, agent)
	out = filepath.Join(root, "relaunch.out")
	s.AgentCommand = []string{"sh", "-c", `echo "$MH_ROLE|$PWD" >> "$1"`, "sh", out}
	return h, s, agent, out
}

func relaunch(t *testing.T, r *Runner, h runner.Handle, s runner.SessionSpec, want runner.Relaunched) {
	t.Helper()
	if got, err := r.Relaunch(context.Background(), h, s.TaskDir, built(s)); err != nil || got != want {
		t.Fatalf("Relaunch = %+v, %v; want %+v", got, err, want)
	}
}

func built(s runner.SessionSpec) func() (runner.SessionSpec, error) {
	return func() (runner.SessionSpec, error) { return s, nil }
}

func TestRelaunchReusesPane(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, sock, pane, elsewhere string){
		"idle": func(*testing.T, string, string, string) {},
		"in another folder": func(t *testing.T, sock, pane, elsewhere string) {
			tmuxOut(t, sock, "send-keys", "-t", pane, "cd "+elsewhere, "Enter")
			waitPane(t, sock, pane, "#{pane_current_path}", elsewhere)
		},
		"in copy mode": func(t *testing.T, sock, pane, _ string) {
			tmuxOut(t, sock, "copy-mode", "-t", pane)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := testutil.Env(t)
			r := &Runner{Socket: testutil.Tmux(t)}
			h, s, agent, out := relaunchable(t, r, e.Root)
			prepare(t, r.Socket, agent, e.Home)
			relaunch(t, r, h, s, runner.Relaunched{Outcome: runner.PaneReused})
			if got, want := waitFile(t, out), "coordinator|"+s.TaskDir+"\n"; got != want {
				t.Errorf("ran %q, want %q", got, want)
			}
			if got := panesOf(t, r.Socket, h); len(got) != 2 {
				t.Errorf("panes = %v", got)
			}
		})
	}
}

// TestAgentUnset covers every way to start the agent command. Only that command
// loses the variables, not the shells around it.
func TestAgentUnset(t *testing.T) {
	e := testutil.Env(t)
	testutil.SetSSHVars(t)
	r := &Runner{Socket: testutil.Tmux(t)}
	s := spec("t1", taskDir(t, e.Root, "t1"), "")
	s.AgentUnset = testutil.SSHVars
	command := s.AgentCommand
	s.AgentCommand = nil
	if p := agentPane(s); p.Keys != "" {
		t.Errorf("without a command, the agent pane gets %q", p.Keys)
	}
	s.AgentCommand = command

	const dump = `env > "$1.tmp" && mv "$1.tmp" "$1"`
	agentRuns := func(name string, start func()) {
		t.Helper()
		out := filepath.Join(e.Root, name)
		s.AgentCommand = []string{"sh", "-c", dump, "sh", out}
		start()
		testutil.CheckSSHVars(t, name, waitFile(t, out), false)
	}
	shellKeeps := func(name, pane string) {
		t.Helper()
		waitShell(t, r.Socket, pane)
		out := filepath.Join(e.Root, name)
		tmuxOut(t, r.Socket, "send-keys", "-t", pane, runner.Quote([]string{"set", "--", out})+"; "+dump, "Enter")
		testutil.CheckSSHVars(t, name, waitFile(t, out), true)
		// mv can outlive the rename, and a relaunch would find the pane busy.
		waitShell(t, r.Socket, pane)
	}

	var h runner.Handle
	agentRuns("new-window", func() {
		var err error
		if h, err = r.Open(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	})
	panes := panesOf(t, r.Socket, h)
	shellKeeps("shell-pane", panes[0])
	shellKeeps("agent-pane-shell", panes[1])
	agentRuns("reused-pane", func() { relaunch(t, r, h, s, runner.Relaunched{Outcome: runner.PaneReused}) })
	tmuxOut(t, r.Socket, "kill-pane", "-t", panes[1])
	agentRuns("replaced-pane", func() { relaunch(t, r, h, s, runner.Relaunched{Outcome: runner.PaneReplaced}) })
}

// TestAgentServices covers every way to start the agent command when it needs services.
func TestAgentServices(t *testing.T) {
	s := runner.SessionSpec{Services: []string{"a", "b"}}
	if p := agentPane(s); p.Keys != "" {
		t.Errorf("without a command, the agent pane gets %q", p.Keys)
	}
	s.AgentWrapper = []string{"wrap", "--"}
	if p := agentPane(s); p.Keys != "" {
		t.Errorf("without a command, the agent pane gets %q", p.Keys)
	}
	s.AgentCommand, s.AgentUnset = []string{"agent", "it's"}, []string{"X"}
	if p := agentPane(s); p.Keys != `mh service start a b && env -u X wrap -- agent 'it'\''s'` {
		t.Errorf("keys with a wrapper = %s", p.Keys)
	}
	s.AgentWrapper = nil
	if p := agentPane(s); p.Keys != `mh service start a b && env -u X agent 'it'\''s'` {
		t.Errorf("keys = %s", p.Keys)
	}
	s.Services = nil
	if p := agentPane(s); p.Keys != `env -u X agent 'it'\''s'` {
		t.Errorf("keys without services = %s", p.Keys)
	}

	e := testutil.Env(t)
	bin := t.TempDir()
	calls, code := filepath.Join(e.Root, "calls"), filepath.Join(e.Root, "code")
	write := func(path, content string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(bin, "mh"), "#!/bin/sh\necho \"$* in $PWD\" >> '"+calls+"'\nexit $(cat '"+code+"')\n", 0o755)
	write(code, "0", 0o644)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := &Runner{Socket: testutil.Tmux(t)}
	h, s, agent, out := relaunchable(t, r, e.Root)
	s.Services = []string{"a", "b"}
	started := "service start a b in " + s.TaskDir + "\n"
	ran := "coordinator|" + s.TaskDir + "\n"

	tmuxOut(t, r.Socket, "send-keys", "-t", agent, "cd "+e.Home, "Enter")
	waitPane(t, r.Socket, agent, "#{pane_current_path}", e.Home)
	relaunch(t, r, h, s, runner.Relaunched{Outcome: runner.PaneReused})
	if got, want := waitFile(t, out)+waitFile(t, calls), ran+started; got != want {
		t.Errorf("reused pane: %q, want %q", got, want)
	}

	waitShell(t, r.Socket, agent)
	write(code, "1", 0o644)
	if err := os.Remove(calls); err != nil {
		t.Fatal(err)
	}
	tmuxOut(t, r.Socket, "kill-pane", "-t", agent)
	relaunch(t, r, h, s, runner.Relaunched{Outcome: runner.PaneReplaced})
	waitFile(t, calls)
	agent = panesOf(t, r.Socket, h)[1]
	tmuxOut(t, r.Socket, "send-keys", "-t", agent, "echo end > "+runner.Quote([]string{code + ".end"}), "Enter")
	waitFile(t, code+".end")
	if got := waitFile(t, out); got != ran {
		t.Errorf("the agent ran without its services: %q", got)
	}
}

func TestRelaunchClearsTypedCommand(t *testing.T) {
	e := testutil.Env(t)
	r := &Runner{Socket: testutil.Tmux(t)}
	out := filepath.Join(e.Root, "out")
	s := spec("t1", taskDir(t, e.Root, "t1"), "")
	s.AgentCommand = []string{"sh", "-c", `echo ran >> "$1"`, "sh", out}
	s.Submit = false
	h, err := r.Open(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	agent := panesOf(t, r.Socket, h)[1]
	waitShell(t, r.Socket, agent)
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(tmuxOut(t, r.Socket, "capture-pane", "-p", "-J", "-t", agent), "echo ran"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("command never typed")
		}
	}

	s.Submit = true
	relaunch(t, r, h, s, runner.Relaunched{Outcome: runner.PaneReused})
	waitFile(t, out)
	// Anything left of the first command would run before this one.
	done := filepath.Join(e.Root, "done")
	tmuxOut(t, r.Socket, "send-keys", "-t", agent, "echo done > "+done, "Enter")
	waitFile(t, done)
	if got := waitFile(t, out); got != "ran\n" {
		t.Errorf("the command printed %q, want one line", got)
	}
}

// lateShell opens a task window whose shells start only once release is called.
// The command in its agent pane appends "opened" to out, and the returned spec's
// "run". Without submit, the first waits for Enter, as after `mh up`.
func lateShell(t *testing.T, submit bool) (r *Runner, h runner.Handle, s runner.SessionSpec, agent, out string, release func()) {
	t.Helper()
	e := testutil.Env(t)
	r = &Runner{Socket: testutil.Tmux(t)}
	gate := filepath.Join(e.Root, "gate")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", self)
	t.Setenv(gateVar, gate)
	out = filepath.Join(e.Root, "out")
	command := func(line string) []string { return []string{"sh", "-c", `echo "$1" >> "$2"`, "sh", line, out} }
	s = spec("t1", taskDir(t, e.Root, "t1"), "")
	s.AgentCommand, s.Submit = command("opened"), submit
	if h, err = r.Open(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	s.AgentCommand, s.Submit = command("run"), true
	return r, h, s, panesOf(t, r.Socket, h)[1], out, func() {
		t.Helper()
		if err := os.WriteFile(gate, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func stubStarting(t *testing.T, fn func() bool) {
	old := starting
	starting = func(int, int) bool { return fn() }
	t.Cleanup(func() { starting = old })
}

// ranOnce checks that one command ran, once, and that it was the one that prints want.
func ranOnce(t *testing.T, sock, agent, out, want string) {
	t.Helper()
	waitFile(t, out)
	done := out + ".done"
	tmuxOut(t, sock, "send-keys", "-t", agent, "echo done > "+done, "Enter")
	waitFile(t, done)
	if got := waitFile(t, out); got != want+"\n" {
		t.Errorf("the commands printed %q, want %s once", got, want)
	}
}

func TestStartingPane(t *testing.T) {
	launching := func(t *testing.T, r *Runner, s runner.SessionSpec, want bool) {
		t.Helper()
		if got, launching, ok, err := r.AgentCommand(context.Background(), s.Task, s.TaskDir); err != nil || !ok || got != "" || launching != want {
			t.Errorf("AgentCommand = %q, %v, %v, %v; want launching %v", got, launching, ok, err, want)
		}
	}
	// left checks that a relaunch types nothing and leaves the zoom alone.
	left := func(t *testing.T, r *Runner, h runner.Handle, s runner.SessionSpec) {
		t.Helper()
		launching(t, r, s, true)
		s.Zoom = true
		var debug bytes.Buffer
		r.DebugOut = &debug
		t.Setenv("MH_DEBUG", "1")
		relaunch(t, r, h, s, runner.Relaunched{Outcome: runner.PaneLaunching})
		for _, sub := range []string{"send-keys", "select-pane", "resize-pane"} {
			if strings.Contains(debug.String(), sub) {
				t.Errorf("commands:\n%s", debug.String())
			}
		}
	}
	t.Run("typed only", func(t *testing.T) {
		r, h, s, agent, out, release := lateShell(t, false)
		stubStarting(t, func() bool { return true })
		launching(t, r, s, false)
		relaunch(t, r, h, s, runner.Relaunched{Outcome: runner.PaneReused})
		left(t, r, h, s)
		release()
		ranOnce(t, r.Socket, agent, out, "run")
	})
	t.Run("submitted", func(t *testing.T) {
		r, h, s, agent, out, release := lateShell(t, true)
		stubStarting(t, func() bool { return true })
		left(t, r, h, s)
		release()
		ranOnce(t, r.Socket, agent, out, "opened")
	})
	t.Run("submitted, reads as a shell", func(t *testing.T) {
		r, h, s, agent, out, release := lateShell(t, true)
		release()
		waitShell(t, r.Socket, agent)
		stubStarting(t, func() bool { return true })
		left(t, r, h, s)
		ranOnce(t, r.Socket, agent, out, "opened")
	})
	t.Run("replaced", func(t *testing.T) {
		r, h, s, agent, out, release := lateShell(t, false)
		stubStarting(t, func() bool { return true })
		tmuxOut(t, r.Socket, "kill-pane", "-t", agent)
		relaunch(t, r, h, s, runner.Relaunched{Outcome: runner.PaneReplaced})
		left(t, r, h, s)
		release()
		ranOnce(t, r.Socket, panesOf(t, r.Socket, h)[1], out, "run")
	})
}

// TestPaneStartsMeanwhile has the shell start after tmux listed the pane, and
// before mh looks at the pane's process.
func TestPaneStartsMeanwhile(t *testing.T) {
	start := func(t *testing.T, r *Runner, agent string, release func()) {
		stubStarting(t, func() bool {
			release()
			waitShell(t, r.Socket, agent)
			return false
		})
	}
	t.Run("Relaunch", func(t *testing.T) {
		r, h, s, agent, out, release := lateShell(t, false)
		start(t, r, agent, release)
		relaunch(t, r, h, s, runner.Relaunched{Outcome: runner.PaneReused})
		ranOnce(t, r.Socket, agent, out, "run")
	})
	t.Run("Relaunch, submitted", func(t *testing.T) {
		r, h, s, agent, out, release := lateShell(t, true)
		start(t, r, agent, release)
		relaunch(t, r, h, s, runner.Relaunched{Outcome: runner.PaneLaunching})
		ranOnce(t, r.Socket, agent, out, "opened")
		relaunch(t, r, h, s, runner.Relaunched{Outcome: runner.PaneReused}) // idle by now
	})
	t.Run("AgentCommand, submitted", func(t *testing.T) {
		r, _, s, agent, _, release := lateShell(t, true)
		start(t, r, agent, release)
		if got, launching, ok, err := r.AgentCommand(context.Background(), s.Task, s.TaskDir); err != nil || !ok || !launching || got != "" {
			t.Errorf("AgentCommand = %q, %v, %v, %v; want launching", got, launching, ok, err)
		}
	})
	t.Run("AgentCommand", func(t *testing.T) {
		r, _, s, agent, _, release := lateShell(t, false)
		start(t, r, agent, release)
		if got, launching, ok, err := r.AgentCommand(context.Background(), s.Task, s.TaskDir); err != nil || !ok || launching || !procx.IsShell(got) {
			t.Errorf("AgentCommand = %q, %v, %v, %v; want a shell", got, launching, ok, err)
		}
	})
}

// TestStarting doesn't cover a real forked child, since a test can't hold one
// before its exec: that it has the server's name until then is taken for granted.
func TestStarting(t *testing.T) {
	e := testutil.Env(t)
	r := &Runner{Socket: testutil.Tmux(t)}
	_, _, agent, _ := relaunchable(t, r, e.Root)
	pid := func(format string) int {
		t.Helper()
		n, err := strconv.Atoi(tmuxOut(t, r.Socket, "display-message", "-p", "-t", agent, format))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	shell, server := pid("#{pane_pid}"), pid("#{pid}")
	for _, c := range []struct {
		name        string
		pid, server int
		want        bool
	}{
		{"a process with the server's name", server, server, true},
		{"a shell", shell, server, false},
		{"no pane process", 0, server, false},
		{"no server", shell, 0, false},
		{"neither", 0, 0, false},
	} {
		if got := starting(c.pid, c.server); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestRelaunchReplacesPane(t *testing.T) {
	for _, dead := range []bool{false, true} {
		t.Run(fmt.Sprintf("dead=%v", dead), func(t *testing.T) {
			e := testutil.Env(t)
			r := &Runner{Socket: testutil.Tmux(t)}
			h, s, agent, out := relaunchable(t, r, e.Root)
			if dead {
				tmuxOut(t, r.Socket, "set-option", "-w", "-t", h.Window, "remain-on-exit", "on")
				tmuxOut(t, r.Socket, "send-keys", "-t", agent, "exit", "Enter")
				waitPane(t, r.Socket, agent, "#{pane_dead}", "1")
			} else {
				tmuxOut(t, r.Socket, "kill-pane", "-t", agent)
			}
			relaunch(t, r, h, s, runner.Relaunched{Outcome: runner.PaneReplaced})
			if got, want := waitFile(t, out), "coordinator|"+s.TaskDir+"\n"; got != want {
				t.Errorf("ran %q, want %q", got, want)
			}
			st, err := readState(s.TaskDir)
			if err != nil || st.Session != h.Session || st.Window != h.Window || st.AgentPane == agent || !slices.Contains(panesOf(t, r.Socket, h), st.AgentPane) {
				t.Errorf("runner.toml = %+v, %v; want a new pane of %+v", st, err, h)
			}
		})
	}
}

func TestRelaunchReplaceCleansUp(t *testing.T) {
	e := testutil.Env(t)
	r := &Runner{Socket: testutil.Tmux(t)}
	h, s, agent, _ := relaunchable(t, r, e.Root)
	tmuxOut(t, r.Socket, "kill-pane", "-t", agent)
	before := panesOf(t, r.Socket, h)
	testutil.FailTmux(t, "send-keys")
	if got, err := r.Relaunch(context.Background(), h, s.TaskDir, built(s)); err == nil || got != (runner.Relaunched{}) {
		t.Errorf("Relaunch = %+v, %v", got, err)
	}
	if got := panesOf(t, r.Socket, h); len(before) != 1 || len(got) != 1 {
		t.Errorf("panes = %v, want %v", got, before)
	}
}

// TestZoom checks the zoom setting: the window opens, and comes back after a
// relaunch, with the agent pane active and the window zoomed on it.
func TestZoom(t *testing.T) {
	// zoomState returns the active pane ID and whether the window is zoomed.
	zoomState := func(t *testing.T, sock string, h runner.Handle) (active, zoomed string) {
		t.Helper()
		for _, line := range strings.Split(tmuxOut(t, sock, "list-panes", "-t", h.Window, "-F", "#{pane_id} #{pane_active}"), "\n") {
			id, flag, _ := strings.Cut(line, " ")
			if flag == "1" {
				active = id
			}
		}
		zoomed = tmuxOut(t, sock, "display-message", "-p", "-t", h.Window, "#{window_zoomed_flag}")
		return active, zoomed
	}
	check := func(t *testing.T, sock string, h runner.Handle, shell, agent string, zoom bool) {
		t.Helper()
		active, zoomed := zoomState(t, sock, h)
		wantActive, wantZoomed := shell, "0"
		if zoom {
			wantActive, wantZoomed = agent, "1"
		}
		if active != wantActive || zoomed != wantZoomed {
			t.Errorf("active pane %s, zoomed %s; want active %s, zoomed %s", active, zoomed, wantActive, wantZoomed)
		}
	}
	// shellOf returns the pane of h that isn't agent.
	shellOf := func(t *testing.T, sock string, h runner.Handle, agent string) string {
		t.Helper()
		for _, p := range panesOf(t, sock, h) {
			if p != agent {
				return p
			}
		}
		t.Fatalf("no pane other than %s in %+v", agent, h)
		return ""
	}
	// checkZoomOrder checks that the zoom sequence, including resize-pane when
	// needed, runs before the command is typed.
	checkZoomOrder := func(t *testing.T, debug string) {
		t.Helper()
		selectAt, flagAt, keysAt, zoomEnd := -1, -1, -1, -1
		for i, line := range strings.Split(debug, "\n") {
			if selectAt < 0 && strings.Contains(line, " select-pane ") {
				selectAt = i
			}
			if flagAt < 0 && strings.Contains(line, " display-message ") && strings.Contains(line, "#{window_zoomed_flag}") {
				flagAt = i
			}
			if strings.Contains(line, " resize-pane ") {
				zoomEnd = max(zoomEnd, i)
			}
			if keysAt < 0 && strings.Contains(line, " send-keys ") && strings.Contains(line, " -l -- ") {
				keysAt = i
			}
		}
		if selectAt < 0 || flagAt < 0 || keysAt < 0 {
			t.Errorf("select-pane line %d, zoom flag line %d, typed keys line %d; want them all:\n%s", selectAt, flagAt, keysAt, debug)
			return
		}
		if zoomEnd = max(zoomEnd, selectAt, flagAt); zoomEnd > keysAt {
			t.Errorf("zoom ends at line %d, typed keys at line %d; want zoom before typing:\n%s", zoomEnd, keysAt, debug)
		}
	}

	for _, c := range []struct {
		name          string
		stacked, zoom bool
	}{
		{"open zoom side by side", false, true},
		{"open zoom stacked", true, true},
		{"open no zoom side by side", false, false},
		{"open no zoom stacked", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := testutil.Env(t)
			sock := testutil.Tmux(t)
			t.Setenv("MH_DEBUG", "1")
			var debug bytes.Buffer
			r := &Runner{Socket: sock, DebugOut: &debug}
			dir := taskDir(t, e.Root, "t1")
			out := filepath.Join(e.Root, "out")
			s := spec("t1", dir, out)
			s.Stacked, s.Zoom = c.stacked, c.zoom
			h, err := r.Open(context.Background(), s)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := waitFile(t, out), "coordinator|t1|"+dir+"|it's a;\ntest $HOME\n"; got != want {
				t.Errorf("agent pane got %q, want %q", got, want)
			}
			st, err := readState(dir)
			if err != nil {
				t.Fatal(err)
			}
			check(t, sock, h, shellOf(t, sock, h, st.AgentPane), st.AgentPane, c.zoom)
			if c.zoom {
				checkZoomOrder(t, debug.String())
			}
		})
	}

	for _, c := range []struct {
		name                string
		stacked, zoom, dead bool
	}{
		{"replaced zoom side by side", false, true, false},
		{"replaced zoom stacked", true, true, false},
		{"replaced zoom dead", false, true, true},
		{"replaced no zoom", false, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := testutil.Env(t)
			t.Setenv("MH_DEBUG", "1")
			var debug bytes.Buffer
			r := &Runner{Socket: testutil.Tmux(t), DebugOut: &debug}
			h, s, old, out := relaunchable(t, r, e.Root)
			s.Stacked, s.Zoom = c.stacked, c.zoom
			if c.dead {
				tmuxOut(t, r.Socket, "set-option", "-w", "-t", h.Window, "remain-on-exit", "on")
				tmuxOut(t, r.Socket, "send-keys", "-t", old, "exit", "Enter")
				waitPane(t, r.Socket, old, "#{pane_dead}", "1")
			} else {
				tmuxOut(t, r.Socket, "kill-pane", "-t", old)
			}
			debug.Reset()
			relaunch(t, r, h, s, runner.Relaunched{Outcome: runner.PaneReplaced})
			if got, want := waitFile(t, out), "coordinator|"+s.TaskDir+"\n"; got != want {
				t.Errorf("ran %q, want %q", got, want)
			}
			st, err := readState(s.TaskDir)
			if err != nil {
				t.Fatal(err)
			}
			if st.AgentPane == old {
				t.Errorf("agent pane wasn't replaced: %s", old)
			}
			check(t, r.Socket, h, shellOf(t, r.Socket, h, st.AgentPane), st.AgentPane, c.zoom)
			if c.zoom {
				checkZoomOrder(t, debug.String())
			}
		})
	}

	for _, c := range []struct {
		name     string
		zoom     bool
		zoomedOn string // "", "agent" or "shell"
	}{
		{"reused zoom", true, ""},
		{"reused zoom already zoomed on agent", true, "agent"},
		{"reused zoom zoomed on shell", true, "shell"},
		{"reused no zoom", false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := testutil.Env(t)
			t.Setenv("MH_DEBUG", "1")
			var debug bytes.Buffer
			r := &Runner{Socket: testutil.Tmux(t), DebugOut: &debug}
			h, s, agent, out := relaunchable(t, r, e.Root)
			s.Zoom = c.zoom
			shell := shellOf(t, r.Socket, h, agent)
			switch c.zoomedOn {
			case "agent":
				tmuxOut(t, r.Socket, "select-pane", "-t", agent)
				tmuxOut(t, r.Socket, "resize-pane", "-Z", "-t", agent)
			case "shell":
				tmuxOut(t, r.Socket, "select-pane", "-t", shell)
				tmuxOut(t, r.Socket, "resize-pane", "-Z", "-t", shell)
			}
			if c.zoomedOn != "" {
				if active, zoomed := zoomState(t, r.Socket, h); zoomed != "1" || (c.zoomedOn == "agent" && active != agent) || (c.zoomedOn == "shell" && active != shell) {
					t.Fatalf("setup: active %s zoomed %s", active, zoomed)
				}
			}
			debug.Reset()
			relaunch(t, r, h, s, runner.Relaunched{Outcome: runner.PaneReused})
			if got, want := waitFile(t, out), "coordinator|"+s.TaskDir+"\n"; got != want {
				t.Errorf("ran %q, want %q", got, want)
			}
			check(t, r.Socket, h, shell, agent, c.zoom)
			if c.zoom {
				checkZoomOrder(t, debug.String())
			}
		})
	}
}

// TestRelaunchLeavesPaneAlone covers the outcomes that must not type anything.
func TestRelaunchLeavesPaneAlone(t *testing.T) {
	record := func(t *testing.T, s runner.SessionSpec, st string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(s.TaskDir, StateFile), []byte(st), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	unknown := runner.Relaunched{Outcome: runner.PaneUnknown}
	for name, c := range map[string]struct {
		prepare func(t *testing.T, r *Runner, h runner.Handle, s runner.SessionSpec, agent string)
		want    runner.Relaunched
	}{
		"own pane": {func(t *testing.T, r *Runner, _ runner.Handle, _ runner.SessionSpec, agent string) {
			// mh itself is in the foreground then, not a shell.
			tmuxOut(t, r.Socket, "send-keys", "-t", agent, "sleep 1000", "Enter")
			waitPane(t, r.Socket, agent, "#{pane_current_command}", "sleep")
			t.Setenv("TMUX", "inside")
			t.Setenv("TMUX_PANE", agent)
		}, runner.Relaunched{Outcome: runner.PaneOwn}},
		"busy": {func(t *testing.T, r *Runner, _ runner.Handle, _ runner.SessionSpec, agent string) {
			tmuxOut(t, r.Socket, "send-keys", "-t", agent, "sleep 1000", "Enter")
			waitPane(t, r.Socket, agent, "#{pane_current_command}", "sleep")
		}, runner.Relaunched{Outcome: runner.PaneBusy, Command: "sleep"}},
		"opened by an older mh": {func(t *testing.T, _ *Runner, h runner.Handle, s runner.SessionSpec, _ string) {
			record(t, s, fmt.Sprintf("session = \"home\"\nwindow = %q\n", h.Window))
		}, unknown},
		"another window recorded": {func(t *testing.T, _ *Runner, _ runner.Handle, s runner.SessionSpec, agent string) {
			record(t, s, fmt.Sprintf("session = \"home\"\nwindow = \"@99\"\nagent_pane = %q\n", agent))
		}, unknown},
		"no runner.toml": {func(t *testing.T, _ *Runner, _ runner.Handle, s runner.SessionSpec, _ string) {
			if err := os.Remove(filepath.Join(s.TaskDir, StateFile)); err != nil {
				t.Fatal(err)
			}
		}, unknown},
		"pane moved away": {func(t *testing.T, r *Runner, _ runner.Handle, _ runner.SessionSpec, agent string) {
			tmuxOut(t, r.Socket, "break-pane", "-d", "-s", agent)
		}, unknown},
		"pane moved away and dead": {func(t *testing.T, r *Runner, _ runner.Handle, _ runner.SessionSpec, agent string) {
			tmuxOut(t, r.Socket, "break-pane", "-d", "-s", agent)
			tmuxOut(t, r.Socket, "set-option", "-w", "-t", agent, "remain-on-exit", "on")
			tmuxOut(t, r.Socket, "send-keys", "-t", agent, "exit", "Enter")
			waitPane(t, r.Socket, agent, "#{pane_dead}", "1")
		}, unknown},
	} {
		t.Run(name, func(t *testing.T) {
			e := testutil.Env(t)
			var debug bytes.Buffer
			r := &Runner{Socket: testutil.Tmux(t), DebugOut: &debug}
			h, s, agent, _ := relaunchable(t, r, e.Root)
			s.Zoom = true
			c.prepare(t, r, h, s, agent)
			t.Setenv("MH_DEBUG", "1")
			debug.Reset()
			got, err := r.Relaunch(context.Background(), h, s.TaskDir, func() (runner.SessionSpec, error) {
				t.Error("the spec was built")
				return s, nil
			})
			if err != nil || got != c.want {
				t.Errorf("Relaunch = %+v, %v; want %+v", got, err, c.want)
			}
			for _, sub := range []string{"send-keys", "split-window", "new-window", "select-pane", "resize-pane"} {
				if strings.Contains(debug.String(), sub) {
					t.Errorf("commands:\n%s", debug.String())
				}
			}
		})
	}
}

// TestRelaunchBuildFails checks that tmux is left as it was when there's no command to run.
func TestRelaunchBuildFails(t *testing.T) {
	broken := errors.New("broken config")
	for name, build := range map[string]func() (runner.SessionSpec, error){
		"error":      func() (runner.SessionSpec, error) { return runner.SessionSpec{}, broken },
		"no command": built(runner.SessionSpec{}),
	} {
		for _, closed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s closed=%v", name, closed), func(t *testing.T) {
				e := testutil.Env(t)
				var debug bytes.Buffer
				r := &Runner{Socket: testutil.Tmux(t), DebugOut: &debug}
				h, s, agent, _ := relaunchable(t, r, e.Root)
				if closed {
					tmuxOut(t, r.Socket, "kill-pane", "-t", agent)
				} else {
					tmuxOut(t, r.Socket, "copy-mode", "-t", agent)
				}
				t.Setenv("MH_DEBUG", "1")
				debug.Reset()
				got, err := r.Relaunch(context.Background(), h, s.TaskDir, build)
				if err == nil || got != (runner.Relaunched{}) || name == "error" && !errors.Is(err, broken) {
					t.Errorf("Relaunch = %+v, %v", got, err)
				}
				for _, sub := range []string{"send-keys", "split-window"} {
					if strings.Contains(debug.String(), sub) {
						t.Errorf("commands:\n%s", debug.String())
					}
				}
			})
		}
	}
}

func TestAgentCommand(t *testing.T) {
	record := func(t *testing.T, dir string, st state) {
		t.Helper()
		if err := writeState(dir, st); err != nil {
			t.Fatal(err)
		}
	}
	busy := func(t *testing.T, r *Runner, _ runner.Handle, _, agent string) {
		tmuxOut(t, r.Socket, "send-keys", "-t", agent, "sleep 1000", "Enter")
		waitPane(t, r.Socket, agent, "#{pane_current_command}", "sleep")
	}
	for name, c := range map[string]struct {
		prepare func(t *testing.T, r *Runner, h runner.Handle, dir, agent string)
		want    string // "shell" for any, "" for not ok
	}{
		"idle": {func(*testing.T, *Runner, runner.Handle, string, string) {}, "shell"},
		"busy": {busy, "sleep"},
		"linked into another session": {func(t *testing.T, r *Runner, h runner.Handle, dir, agent string) {
			busy(t, r, h, dir, agent)
			tmuxOut(t, r.Socket, "new-session", "-d", "-s", "other")
			tmuxOut(t, r.Socket, "link-window", "-d", "-s", h.Window, "-t", "other:")
		}, "sleep"},
		"closed": {func(t *testing.T, r *Runner, _ runner.Handle, _, agent string) {
			tmuxOut(t, r.Socket, "kill-pane", "-t", agent)
		}, ""},
		"exited": {func(t *testing.T, r *Runner, h runner.Handle, _, agent string) {
			tmuxOut(t, r.Socket, "set-option", "-w", "-t", h.Window, "remain-on-exit", "on")
			tmuxOut(t, r.Socket, "send-keys", "-t", agent, "exit", "Enter")
			waitPane(t, r.Socket, agent, "#{pane_dead}", "1")
		}, ""},
		"moved away": {func(t *testing.T, r *Runner, _ runner.Handle, _, agent string) {
			tmuxOut(t, r.Socket, "break-pane", "-d", "-s", agent)
		}, ""},
		"the window's name is another task's": {func(t *testing.T, r *Runner, h runner.Handle, _, _ string) {
			tmuxOut(t, r.Socket, "rename-window", "-t", h.Window, "t2")
		}, ""},
		"another window recorded": {func(t *testing.T, _ *Runner, _ runner.Handle, dir, agent string) {
			record(t, dir, state{Session: "home", Window: "@99", AgentPane: agent})
		}, ""},
		"opened by an older mh": {func(t *testing.T, _ *Runner, h runner.Handle, dir, _ string) {
			record(t, dir, state{Session: "home", Window: h.Window})
		}, ""},
		"no runner.toml": {func(t *testing.T, _ *Runner, _ runner.Handle, dir, _ string) {
			if err := os.Remove(filepath.Join(dir, StateFile)); err != nil {
				t.Fatal(err)
			}
		}, ""},
		"no server": {func(_ *testing.T, r *Runner, _ runner.Handle, _, _ string) {
			testutil.KillTmux(r.Socket)
		}, ""},
		"server ends before list-windows": {func(t *testing.T, _ *Runner, _ runner.Handle, _, _ string) {
			testutil.EndingTmux(t, "list-windows", 0)
		}, ""},
		"server ends before list-panes": {func(t *testing.T, _ *Runner, _ runner.Handle, _, _ string) {
			testutil.EndingTmux(t, "list-panes", 0)
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e := testutil.Env(t)
			var debug bytes.Buffer
			r := &Runner{Socket: testutil.Tmux(t), DebugOut: &debug}
			h, s, agent, _ := relaunchable(t, r, e.Root)
			c.prepare(t, r, h, s.TaskDir, agent)
			// Inside tmux, Find would also ask for the current session.
			t.Setenv("TMUX", "inside")
			t.Setenv("MH_DEBUG", "1")
			debug.Reset()
			got, launching, ok, err := r.AgentCommand(context.Background(), s.Task, s.TaskDir)
			if err != nil || launching || ok != (c.want != "") || (c.want == "shell" && !procx.IsShell(got)) || (c.want != "shell" && got != c.want) {
				t.Errorf("AgentCommand = %q, %v, %v, %v; want %q", got, launching, ok, err, c.want)
			}
			for line := range strings.Lines(debug.String()) {
				if !strings.Contains(line, " list-windows ") && !strings.Contains(line, " list-panes ") {
					t.Errorf("ran %s", line)
				}
			}
		})
	}
	t.Run("tmux fails", func(t *testing.T) {
		e := testutil.Env(t)
		r := &Runner{Socket: testutil.Tmux(t)}
		_, s, _, _ := relaunchable(t, r, e.Root)
		testutil.FailTmux(t, "list-panes")
		if got, launching, ok, err := r.AgentCommand(context.Background(), s.Task, s.TaskDir); err == nil || launching || ok || got != "" {
			t.Errorf("AgentCommand = %q, %v, %v, %v; want an error", got, launching, ok, err)
		}
	})
}

// TestAgentCommandAfterKillServer usually reaches the server while it's ending.
func TestAgentCommandAfterKillServer(t *testing.T) {
	e := testutil.Env(t)
	r := &Runner{Socket: testutil.Tmux(t)}
	dir := taskDir(t, e.Root, "t1")
	if err := writeState(dir, state{Session: "home", Window: "@0", AgentPane: "%0"}); err != nil {
		t.Fatal(err)
	}
	tmuxOut(t, r.Socket, "new-session", "-d", "-s", "home", "-n", "t1")
	tmuxOut(t, r.Socket, "kill-server")
	if got, launching, ok, err := r.AgentCommand(context.Background(), "t1", dir); err != nil || ok || launching {
		t.Errorf("AgentCommand = %q, %v, %v, %v", got, launching, ok, err)
	}
}
