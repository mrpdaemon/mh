package tmux

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
		Task: name, TaskDir: dir,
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
	r := &Runner{Session: "mh", Socket: sock, Out: &hint}

	dir1 := taskDir(t, e.Root, "t1")
	out1 := filepath.Join(e.Root, "t1.out")
	h1, err := r.Open(ctx, spec("t1", dir1, out1))
	if err != nil {
		t.Fatal(err)
	}
	if h1.Session != "mh" || !strings.HasPrefix(h1.Window, "@") {
		t.Fatalf("handle = %+v", h1)
	}
	if got, want := waitFile(t, out1), "coordinator|t1|"+dir1+"|it's a;\ntest $HOME\n"; got != want {
		t.Errorf("agent pane got %q, want %q", got, want)
	}
	if got := tmuxOut(t, sock, "list-windows", "-t", "=mh", "-F", "#{window_name}"); got != "t1" {
		t.Errorf("windows in mh = %q, want only t1 (placeholder killed)", got)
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
	if err != nil || !strings.Contains(string(state), `window = "`+h1.Window+`"`) || !strings.Contains(string(state), `session = "mh"`) {
		t.Errorf("runner.toml = %q, %v", state, err)
	}

	dir2 := taskDir(t, e.Root, "t2")
	h2, err := r.Open(ctx, spec("t2", dir2, filepath.Join(e.Root, "t2.out")))
	if err != nil {
		t.Fatal(err)
	}
	if got := tmuxOut(t, sock, "list-windows", "-t", "=mh", "-F", "#{window_name}"); !slices.Equal(slices.Sorted(strings.SplitSeq(got, "\n")), []string{"t1", "t2"}) {
		t.Errorf("windows in mh = %q", got)
	}

	if h, ok, err := r.Find(ctx, "t1", dir1); err != nil || !ok || h != h1 {
		t.Errorf("Find t1 = %+v, %v, %v", h, ok, err)
	}
	// A recorded ID that now names another window falls back to the name.
	if err := os.WriteFile(filepath.Join(dir1, StateFile), []byte(`session = "mh"`+"\n"+`window = "`+h2.Window+`"`+"\n"), 0o644); err != nil {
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
	if got := tmuxOut(t, sock, "list-windows", "-t", "=mh", "-f", "#{window_active}", "-F", "#{window_id}"); got != h1.Window {
		t.Errorf("active window = %s, want %s", got, h1.Window)
	}
	if want := "attach with: tmux -L " + sock + " attach -t mh\n"; hint.String() != want {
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
	r := &Runner{Session: "mh", Socket: sock}
	h, err := r.Open(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	pane := strings.Fields(tmuxOut(t, sock, "list-panes", "-t", h.Window, "-F", "#{pane_id}"))[1]
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if strings.Contains(tmuxOut(t, sock, "capture-pane", "-p", "-t", pane), "it'\\''s a;") {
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
	pane := tmuxOut(t, sock, "new-session", "-d", "-s", "work", "-P", "-F", "#{pane_id}")
	t.Setenv("TMUX", "inside")
	t.Setenv("TMUX_PANE", pane)
	var hint bytes.Buffer
	r := &Runner{Session: "mh", Socket: sock, Out: &hint}
	dir := taskDir(t, e.Root, "t1")
	h, err := r.Open(context.Background(), spec("t1", dir, filepath.Join(e.Root, "t1.out")))
	if err != nil {
		t.Fatal(err)
	}
	if h.Session != "work" {
		t.Errorf("session = %q, want the current one", h.Session)
	}
	if exec.Command("tmux", "-L", sock, "has-session", "-t", "=mh").Run() == nil {
		t.Error("created runner.session inside tmux")
	}
	if err := r.Focus(context.Background(), h); err != nil || hint.Len() != 0 {
		t.Errorf("Focus inside: %v, printed %q", err, hint.String())
	}
}

func TestFindWithoutServer(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	r := &Runner{Session: "mh", Socket: sock}
	if _, ok, err := r.Find(context.Background(), "t1", taskDir(t, e.Root, "t1")); err != nil || ok {
		t.Errorf("Find = %v, %v", ok, err)
	}
}

func TestFindLinkedWindow(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	ctx := context.Background()
	r := &Runner{Session: "mh", Socket: sock}
	dir := taskDir(t, e.Root, "t1")
	h, err := r.Open(ctx, spec("t1", dir, filepath.Join(e.Root, "t1.out")))
	if err != nil {
		t.Fatal(err)
	}
	// "a-other" sorts before "mh" in list-windows -a, so a naive Find would pick it.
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
