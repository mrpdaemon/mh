package tmux

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/testutil"
)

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
	if err != nil || !strings.Contains(string(state), `window = "`+h1.Window+`"`) || !strings.Contains(string(state), `session = "home"`) {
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

// failTmux makes one tmux subcommand fail, by putting a wrapper first on PATH.
func failTmux(t *testing.T, sub string) {
	t.Helper()
	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := "#!/bin/sh\n[ \"$4\" = " + sub + " ] && { echo boom >&2; exit 1; }\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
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
				failTmux(t, sub)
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
	out := filepath.Join(e.Root, "out")
	_, err := (&Runner{Socket: sock}).OpenWindow(context.Background(), WindowSpec{Session: "home", Name: "w", Dir: e.Root, Panes: []Pane{
		{Keys: `echo "${MH_TASK-unset} ${MH_TASK_DIR-unset} ${MH_ROLE-unset} $MH_OTHER" > ` + out, Submit: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got := waitFile(t, out); got != "unset unset unset leaked\n" {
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
	if got, ok, err := r.Find(ctx, "t1", dir); err != nil || !ok || got != h {
		t.Errorf("Find outside tmux = %+v, %v, %v; want the recorded session", got, ok, err)
	}
	t.Setenv("TMUX", "inside")
	t.Setenv("TMUX_PANE", pane)
	if got, ok, err := r.Find(ctx, "t1", dir); err != nil || !ok || got.Session != "a-other" || got.Window != h.Window {
		t.Errorf("Find inside a-other = %+v, %v, %v; want the current session", got, ok, err)
	}
}
