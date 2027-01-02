package up

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/runner/tmux"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// unopenable is a window name, escaped for TOML, that can't be opened: no argument
// can contain NUL, so it fails before tmux runs, whatever its version.
const unopenable = `a\u0000b`

type fixture struct {
	*testing.T
	e     *testutil.Environment
	sock  string
	tasks string
	log   string // the stub agents'
	r     *tmux.Runner
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	return &fixture{T: t, e: e, sock: sock, tasks: filepath.Join(e.Root, "tasks"), log: testutil.StubClaude(t), r: &tmux.Runner{Socket: sock}}
}

// write creates path under Root, and its folder.
func (f *fixture) write(path, content string) {
	f.Helper()
	path = filepath.Join(f.e.Root, path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) managed(name, day, harness string) {
	f.Helper()
	f.write("tasks/"+name+"/.mh/task.toml", fmt.Sprintf("schema = 2\nname = %q\ncreated = 2026-01-%sT00:00:00Z\n[roles.coordinator]\nharness = %q\n", name, day, harness))
}

func (f *fixture) unmanaged(name string) {
	f.Helper()
	f.write("tasks/"+name+"/app/.git", "gitdir: elsewhere\n")
}

func (f *fixture) load(runner string, sets ...string) *config.Loaded {
	f.Helper()
	if err := os.WriteFile(f.e.ConfigFile, []byte("[paths]\ntasks_dir = \""+f.tasks+"\"\n"+runner), 0o644); err != nil {
		f.Fatal(err)
	}
	l, err := config.Load(context.Background(), config.Options{Sets: sets})
	if err != nil {
		f.Fatal(err)
	}
	return l
}

// up runs Run and returns each window as "name session outcome", or "name session outcome: reason".
func (f *fixture) up(l *config.Loaded, o Options) (*Result, []string) {
	f.Helper()
	res, err := Run(context.Background(), l, f.r, o)
	if err != nil {
		f.Fatal(err)
	}
	var got []string
	for _, w := range res.Windows {
		s := fmt.Sprintf("%s %s %s", w.Name, w.Session, w.Outcome)
		if w.Reason != "" {
			s += ": " + w.Reason
		}
		got = append(got, s)
	}
	return res, got
}

func (f *fixture) tmux(args ...string) string {
	f.Helper()
	out, err := exec.Command("tmux", append([]string{"-L", f.sock}, args...)...).CombinedOutput()
	if err != nil {
		f.Fatalf("tmux %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *fixture) wait(what string, cond func() bool) {
	f.Helper()
	for deadline := time.Now().Add(10 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			f.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (f *fixture) read(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

func (f *fixture) equal(what string, got, want []string) {
	f.Helper()
	if !slices.Equal(got, want) {
		f.Errorf("%s:\n%s\nwant:\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestRun(t *testing.T) {
	for _, layout := range []string{config.LayoutPerProject, config.LayoutSingle} {
		for _, inside := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s inside=%v", layout, inside), func(t *testing.T) {
				f := newFixture(t)
				if inside {
					testutil.InsideTmux(t, f.sock, "work")
				}
				// As when mh up is run from a coordinator.
				t.Setenv("MH_TASK", "leaked")
				t.Setenv("MH_ROLE", "leaked")
				f.managed("a-new", "02", config.HarnessClaudeCode)
				f.managed("b-old", "01", config.HarnessClaudeCode)
				f.unmanaged("v2")
				envOut := filepath.Join(f.e.Root, "env")
				l := f.load(fmt.Sprintf(`
[[runner.tmux.pinned]]
name = "notes"
dir = %q
panes = ["", "echo \"$PWD ${MH_TASK-unset}\" > %s"]
[[runner.tmux.pinned]]
name = "mail"
dir = %q
session = "misc"
panes = [""]
`, f.e.Home, envOut, f.e.Home), "runner.tmux.layout="+layout)
				s := l.Config.Runner.Tmux.TaskSession("")

				res, got := f.up(l, Options{})
				f.equal("first run", got, []string{"notes " + s + " created", "mail misc created",
					"b-old " + s + " created", "a-new " + s + " created", "v2 " + s + " created"})
				if !res.CommandTyped || res.Attach != s {
					t.Errorf("CommandTyped %v, Attach %q", res.CommandTyped, res.Attach)
				}
				if got, want := f.tmux("list-windows", "-t", "="+s, "-F", "#{window_name} #{window_panes}"), "notes 2\nb-old 2\na-new 2\nv2 2"; got != want {
					t.Errorf("windows = %q, want %q", got, want)
				}
				if inside {
					if got := testutil.TmuxClientSession(t, f.sock); got != "work" {
						t.Errorf("the client was switched to %s", got)
					}
				}
				f.wait("the pinned command", func() bool { return strings.HasSuffix(f.read(envOut), "\n") })
				if got, want := f.read(envOut), f.e.Home+" unset\n"; got != want {
					t.Errorf("pinned pane has %q, want %q", got, want)
				}
				if _, err := os.Stat(filepath.Join(f.tasks, "v2", ".mh")); !os.IsNotExist(err) {
					t.Errorf("unmanaged folder got .mh: %v", err)
				}
				v2Out := filepath.Join(f.e.Root, "v2")
				f.tmux("send-keys", "-t", "="+s+":v2.0", `echo "$PWD ${MH_TASK-unset} ${MH_TASK_DIR-unset} ${MH_ROLE-unset}" > `+v2Out, "Enter")
				f.wait("the unmanaged pane", func() bool { return strings.HasSuffix(f.read(v2Out), "\n") })
				if got, want := f.read(v2Out), filepath.Join(f.tasks, "v2")+" unset unset unset\n"; got != want {
					t.Errorf("unmanaged pane has %q, want %q", got, want)
				}

				agent := "=" + s + ":b-old.1"
				f.wait("the typed command", func() bool { return strings.Contains(f.tmux("capture-pane", "-p", "-J", "-t", agent), "/mh:new-task") })
				if got := f.read(f.log); got != "" {
					t.Errorf("claude ran: %s", got)
				}

				list := func() string {
					return f.tmux("list-windows", "-a", "-F", "#{session_name} #{window_index} #{window_id} #{window_name} #{window_active} #{window_panes}")
				}
				before := list()
				for _, o := range []Options{{}, {Resume: true}, {DryRun: true}} {
					res, got := f.up(l, o)
					f.equal("another run", got, []string{"notes " + s + " open", "mail misc open",
						"b-old " + s + " open", "a-new " + s + " open", "v2 " + s + " open"})
					if res.CommandTyped || res.Attach != s {
						t.Errorf("another run: CommandTyped %v, Attach %q", res.CommandTyped, res.Attach)
					}
				}
				if after := list(); after != before {
					t.Errorf("windows changed:\n%s\nwere:\n%s", after, before)
				}

				f.tmux("send-keys", "-t", agent, "Enter")
				f.wait("claude to run on Enter", func() bool { return strings.HasSuffix(f.read(f.log), "ENV coordinator b-old\n") })
				if got := f.read(f.log); !strings.Contains(got, "[/mh:new-task]\nPWD "+filepath.Join(f.tasks, "b-old")+"\n") {
					t.Errorf("claude log = %q", got)
				}
			})
		}
	}
}

func TestRunStacked(t *testing.T) {
	f := newFixture(t)
	f.managed("active", "01", config.HarnessClaudeCode)
	f.managed("finished", "02", config.HarnessClaudeCode)
	f.write("tasks/finished/progress.md", doneFrontMatter)
	f.unmanaged("v2")
	l := f.load(fmt.Sprintf("[[runner.tmux.pinned]]\nname = \"notes\"\ndir = %q\n", f.e.Home), "runner.tmux.split=stacked")
	_, got := f.up(l, Options{})
	f.equal("windows", got, []string{"notes home created", "active home created", "finished home created: phase done", "v2 home created"})
	const sideBySide, stacked = "first\nright", "first\nbelow"
	for name, want := range map[string]string{"notes": sideBySide, "active": stacked, "finished": stacked, "v2": stacked} {
		if got := f.tmux("list-panes", "-t", "=home:"+name, "-F", "#{?pane_left,right,#{?pane_top,below,first}}"); got != want {
			t.Errorf("panes of %s = %q, want %q", name, got, want)
		}
	}
}

func TestRunZoom(t *testing.T) {
	for _, split := range []string{config.SplitSideBySide, config.SplitStacked} {
		t.Run(split, func(t *testing.T) {
			f := newFixture(t)
			f.managed("active", "01", config.HarnessClaudeCode)
			f.managed("finished", "02", config.HarnessClaudeCode)
			f.write("tasks/finished/progress.md", doneFrontMatter)
			f.unmanaged("v2")
			l := f.load(fmt.Sprintf("[[runner.tmux.pinned]]\nname = \"notes\"\ndir = %q\n", f.e.Home),
				"runner.tmux.zoom=true", "runner.tmux.split="+split)
			_, got := f.up(l, Options{})
			f.equal("windows", got, []string{"notes home created", "active home created", "finished home created: phase done", "v2 home created"})
			for name, zoom := range map[string]bool{"notes": false, "active": true, "finished": true, "v2": false} {
				first, second, active := "", "", ""
				lo, hi := 1<<30, -1
				for _, line := range strings.Split(f.tmux("list-panes", "-t", "=home:"+name, "-F", "#{pane_id} #{pane_active}"), "\n") {
					id, flag, _ := strings.Cut(line, " ")
					n, _ := strconv.Atoi(strings.TrimPrefix(id, "%"))
					if n < lo {
						lo, first = n, id
					}
					if n > hi {
						hi, second = n, id
					}
					if flag == "1" {
						active = id
					}
				}
				wantActive, wantZoom := first, "0"
				if zoom {
					wantActive, wantZoom = second, "1"
				}
				if active != wantActive {
					t.Errorf("%s: active pane %q, want %q", name, active, wantActive)
				}
				if got := f.tmux("display-message", "-p", "-t", "=home:"+name, "#{window_zoomed_flag}"); got != wantZoom {
					t.Errorf("%s: zoomed = %q, want %q", name, got, wantZoom)
				}
			}
		})
	}
}

// TestRunLiveCoordinator checks that a task whose coordinator runs elsewhere
// gets no window until the coordinator has ended.
func TestRunLiveCoordinator(t *testing.T) {
	f := newFixture(t)
	for i, name := range []string{"extra", "live", "unknown"} {
		f.managed(name, fmt.Sprintf("%02d", i+1), config.HarnessClaudeCode)
	}
	pid, stop := testutil.Sleeper(t)
	p, err := procx.Get(pid)
	if err != nil {
		t.Fatal(err)
	}
	for name, rec := range map[string]session.Record{
		"extra":   {Role: session.RoleExtra, PID: pid, PIDStart: p.Start},
		"live":    {Role: session.RoleCoordinator, PID: pid, PIDStart: p.Start},
		"unknown": {Role: session.RoleCoordinator},
	} {
		err := session.Update(filepath.Join(f.tasks, name), "s1", func(r *session.Record, _ bool) (bool, error) {
			*r = rec
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	l := f.load("")
	reason := fmt.Sprintf("its coordinator is running (process %d)", pid)
	unknown := "unknown home skipped: its coordinator is running (unknown process)"
	_, got := f.up(l, Options{DryRun: true})
	f.equal("dry run", got, []string{"extra home would create", "live home skipped: " + reason, unknown})
	_, got = f.up(l, Options{Resume: true})
	f.equal("while it runs", got, []string{"extra home created", "live home skipped: " + reason, unknown})

	stop()
	_, got = f.up(l, Options{DryRun: true})
	f.equal("dry run once it's gone", got, []string{"extra home open", "live home would create", unknown})
	if r, err := session.Load(filepath.Join(f.tasks, "live"), "s1"); err != nil || !r.Ended.IsZero() {
		t.Errorf("--dry-run ended the session: %+v, %v", r, err)
	}
	_, got = f.up(l, Options{})
	f.equal("once it's gone", got, []string{"extra home open", "live home created", unknown})
	if r, err := session.Load(filepath.Join(f.tasks, "live"), "s1"); err != nil || r.EndReason != session.ReasonGone {
		t.Errorf("the dead session wasn't ended: %+v, %v", r, err)
	}
}

// TestRunSweepErrors checks that failing to end a dead session is a warning,
// but failing to read the sessions keeps the window from opening.
func TestRunSweepErrors(t *testing.T) {
	f := newFixture(t)
	f.managed("swept", "01", config.HarnessClaudeCode)
	f.managed("unreadable", "02", config.HarnessClaudeCode)
	// The test's own PID, started at another time: a dead session.
	f.write("tasks/swept/.mh/sessions/s1.toml", fmt.Sprintf("role = \"coordinator\"\nstarted = 2026-01-01T00:00:00Z\npid = %d\npid_start = 2020-01-01T00:00:00Z\n", os.Getpid()))
	f.write("tasks/swept/.mh/sessions/lock/file", "")
	f.write("tasks/unreadable/.mh/sessions", "")
	res, got := f.up(f.load(""), Options{})
	if len(got) != 2 || got[0] != "swept home created" || !strings.HasPrefix(got[1], "unreadable home failed: ") {
		t.Errorf("windows = %q", got)
	}
	if len(res.Warnings) != 1 || !strings.HasPrefix(res.Warnings[0], "checking the sessions of swept: ") {
		t.Errorf("warnings = %q", res.Warnings)
	}
}

func TestRunResume(t *testing.T) {
	f := newFixture(t)
	f.managed("t1", "01", config.HarnessClaudeCode)
	_, got := f.up(f.load(""), Options{Resume: true})
	f.equal("windows", got, []string{"t1 home created"})
	f.wait("claude", func() bool { return strings.HasSuffix(f.read(f.log), "ENV coordinator t1\n") })
}

// TestRunConversationsGone resumes tasks whose last conversations the harnesses have
// deleted: each gets a new one, since mh up never reopens a conversation.
func TestRunConversationsGone(t *testing.T) {
	f := newFixture(t)
	want := []string{}
	prompts := map[string]string{
		config.HarnessClaudeCode: "[/mh:new-task]", config.HarnessAgy: "[-i] [/mh-new-task]",
		config.HarnessPi: "[/mh-new-task]", config.HarnessFx: "[$mh-new-task]",
	}
	for i, harness := range config.InteractiveHarnesses() {
		name := "in-" + harness
		f.managed(name, fmt.Sprintf("%02d", i+1), harness)
		want = append(want, name+" home created")
		if harness != config.HarnessClaudeCode {
			f.log = testutil.StubAgent(t, harness)
		}
		err := session.Update(filepath.Join(f.tasks, name), "s-1", func(r *session.Record, _ bool) (bool, error) {
			r.Harness, r.Role, r.Transcript = harness, session.RoleCoordinator, filepath.Join(f.e.Home, "gone", "s-1.jsonl")
			r.End("gone", time.Now())
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	f.managed("unused", "09", config.HarnessClaudeCode)
	res, got := f.up(f.load(""), Options{Resume: true})
	f.equal("windows", got, append(want, "unused home created"))
	if len(res.Warnings) > 0 {
		t.Errorf("warnings %q", res.Warnings)
	}
	for _, harness := range config.InteractiveHarnesses() {
		name := "in-" + harness
		f.ran(name, 1)
		end := " " + prompts[harness] + "\nPWD " + filepath.Join(f.tasks, name) + "\n"
		if log := f.read(f.log); prompts[harness] == "" || !strings.Contains(log, end) || strings.Contains(log, "s-1") {
			t.Errorf("%s: want %q in:\n%s", harness, end, log)
		}
	}
	f.ran("unused", 1)
}

func TestRunWarnsOnce(t *testing.T) {
	f := newFixture(t)
	f.managed("t1", "01", config.HarnessClaudeCode)
	f.managed("t2", "02", config.HarnessClaudeCode)
	l := f.load("")
	ignored := filepath.Join(filepath.Dir(f.e.ConfigFile), "roles", "reviwer.md")
	if err := os.MkdirAll(filepath.Dir(ignored), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ignored, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, got := f.up(l, Options{})
	f.equal("windows", got, []string{"t1 home created", "t2 home created"})
	if len(res.Warnings) != 1 || !strings.HasPrefix(res.Warnings[0], ignored+" is ignored") {
		t.Errorf("warnings %q", res.Warnings)
	}
}

const doneFrontMatter = "---\nphase: done\napproved: 2026-01-01\n---\n"

func TestRunDone(t *testing.T) {
	const ready = ": phase done"
	f := newFixture(t)
	f.managed("finished", "01", config.HarnessClaudeCode)
	f.write("tasks/finished/progress.md", doneFrontMatter)
	l := f.load("")
	res, got := f.up(l, Options{DryRun: true})
	f.equal("dry run", got, []string{"finished home would create" + ready})
	if res.CommandTyped {
		t.Error("dry run: CommandTyped is set")
	}
	res, got = f.up(l, Options{Resume: true})
	f.equal("only a done task", got, []string{"finished home created" + ready})
	if res.CommandTyped {
		t.Error("only a done task: CommandTyped is set")
	}
	if _, err := os.Stat(filepath.Join(f.e.DataHome, "mh")); !os.IsNotExist(err) {
		t.Errorf("the harness was prepared: %v", err)
	}

	// Anything but valid front matter with phase done gets the command.
	var want []string
	for i, c := range [][2]string{
		{"active", "---\nphase: implementing\napproved: 2026-01-01\n---\n"},
		{"invalid", "---\nphase: done\n---\n"},
		{"missing", "phase: done\n"},
	} {
		f.managed(c[0], fmt.Sprintf("%02d", i+2), config.HarnessClaudeCode)
		f.write("tasks/"+c[0]+"/progress.md", c[1])
		want = append(want, c[0]+" home created")
	}
	f.managed("unreadable", "05", config.HarnessClaudeCode)
	f.write("tasks/unreadable/progress.md/file", "")
	want = append([]string{"finished home open" + ready}, append(want, "unreadable home created")...)
	res, got = f.up(l, Options{Resume: true})
	f.equal("with other tasks", got, want)
	if !res.CommandTyped {
		t.Error("with other tasks: CommandTyped isn't set")
	}
	for _, name := range []string{"active", "invalid", "missing", "unreadable"} {
		f.wait("claude in "+name, func() bool { return strings.Contains(f.read(f.log), "ENV coordinator "+name+"\n") })
	}

	// Text already typed in the pane would end up in front of this command.
	out := filepath.Join(f.e.Root, "out")
	f.tmux("send-keys", "-t", "=home:finished.1", `echo "$MH_TASK $MH_ROLE" > `+out, "Enter")
	f.wait("the done task's agent pane", func() bool { return strings.HasSuffix(f.read(out), "\n") })
	if got := f.read(out); got != "finished coordinator\n" {
		t.Errorf("agent pane has %q", got)
	}
	if got := f.read(f.log); strings.Contains(got, "coordinator finished\n") {
		t.Errorf("claude ran for the done task: %s", got)
	}
}

// TestRunAgy covers what differs from claude-code: agy's files go into the task folder.
func TestRunAgy(t *testing.T) {
	f := newFixture(t)
	f.log = testutil.StubAgent(t, "agy")
	f.managed("finished", "01", config.HarnessAgy)
	f.write("tasks/finished/progress.md", doneFrontMatter)
	f.managed("t1", "02", config.HarnessAgy)
	l := f.load(`[harnesses.agy]
launch_args = ["--settings", '''{"allow": "it's \s+ $HOME"}''']
`)
	dir := filepath.Join(f.tasks, "t1")
	noFiles := func(when, name string) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(f.tasks, name, ".agents")); !os.IsNotExist(err) {
			t.Errorf("%s: %s has .agents: %v", when, name, err)
		}
	}

	f.up(l, Options{DryRun: true})
	noFiles("dry run", "t1")
	noFiles("dry run", "finished")

	_, got := f.up(l, Options{})
	f.equal("windows", got, []string{"finished home created: phase done", "t1 home created"})
	noFiles("up", "finished")
	if _, err := os.Stat(filepath.Join(dir, ".agents", "skills", "mh-new-task", "SKILL.md")); err != nil {
		t.Error(err)
	}

	agent := "=home:t1.1"
	f.wait("the typed command", func() bool {
		return strings.Contains(f.tmux("capture-pane", "-p", "-J", "-t", agent), "-i /mh-new-task")
	})
	// agy gets the added argument only if the command hasn't run yet.
	f.tmux("send-keys", "-t", agent, " added", "Enter")
	f.wait("agy to run on Enter", func() bool { return strings.HasSuffix(f.read(f.log), "ENV coordinator t1\n") })
	want := `ARGS [--no-server] [--settings] [{"allow": "it's \s+ $HOME"}] [-i] [/mh-new-task] [added]` + "\nPWD " + dir + "\nENV coordinator t1\n"
	if got := f.read(f.log); got != want {
		t.Errorf("agy log = %q\nwant %q", got, want)
	}
}

// TestRunFxNotes says once that fx's hooks are off, and for each task that they're trusted.
func TestRunFxNotes(t *testing.T) {
	f := newFixture(t)
	f.log = testutil.StubAgent(t, "fx")
	const off = "fx's hooks are off: fx config set experimental.hooks true turns them on"
	for i, tt := range []struct {
		mode string
		want []string
	}{
		{"off", []string{off}},
		{"on", []string{"trusted mh's hooks for fx in on-1", "trusted mh's hooks for fx in on-2"}},
		{"", nil},
	} {
		t.Setenv("STUB_FX_HOOKS", tt.mode)
		for n := 1; n <= 2; n++ {
			f.managed(fmt.Sprintf("%s-%d", cmp.Or(tt.mode, "stable"), n), fmt.Sprintf("%02d", 2*i+n), config.HarnessFx)
		}
		res, _ := f.up(f.load(""), Options{})
		if !slices.Equal(res.Notes, tt.want) || len(res.Warnings) > 0 {
			t.Errorf("%q: notes %q, warnings %q; want notes %q", tt.mode, res.Notes, res.Warnings, tt.want)
		}
	}
}

func TestRunOpenElsewhere(t *testing.T) {
	f := newFixture(t)
	f.managed("t1", "01", config.HarnessClaudeCode)
	f.unmanaged("v2")
	f.tmux("new-session", "-d", "-s", "other", "-n", "t1")
	for _, name := range []string{"v2", "notes"} {
		f.tmux("new-window", "-d", "-t", "=other:", "-n", name)
	}
	l := f.load(fmt.Sprintf("[[runner.tmux.pinned]]\nname = \"notes\"\ndir = %q\n", f.e.Home))
	// Unlike a task, a pinned window only counts in its own session.
	_, got := f.up(l, Options{})
	f.equal("windows", got, []string{"notes home created", "t1 other open", "v2 other open"})
}

func TestRunAttach(t *testing.T) {
	type pin struct{ name, session, dir string }
	for name, c := range map[string]struct {
		pins []pin
		want string
	}{
		"home preferred":  {[]pin{{"a", "misc", ""}, {"b", "home", ""}, {"c", "more", ""}}, "home"},
		"first with one":  {[]pin{{"a", "home", "gone"}, {"b", "misc", ""}, {"c", "more", ""}}, "misc"},
		"nothing open":    {[]pin{{"a", "home", "gone"}, {unopenable, "misc", ""}}, ""},
		"open beforehand": {[]pin{{"a", "home", "gone"}, {"w", "other", "gone"}}, "other"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.tmux("new-session", "-d", "-s", "other", "-n", "w")
			conf := ""
			for _, p := range c.pins {
				conf += fmt.Sprintf("[[runner.tmux.pinned]]\nname = \"%s\"\nsession = %q\ndir = %q\n", p.name, p.session, filepath.Join(f.e.Home, p.dir))
			}
			if res, got := f.up(f.load(conf), Options{}); res.Attach != c.want {
				t.Errorf("Attach = %q, want %q; windows %q", res.Attach, c.want, got)
			}
		})
	}
}

func TestRunSkipsAndFailures(t *testing.T) {
	f := newFixture(t)
	f.managed("bad-roles", "01", "gone")
	f.managed("same", "02", config.HarnessClaudeCode)
	f.managed("good", "03", config.HarnessClaudeCode)
	f.write("tasks/broken/.mh/task.toml", "schema = [")
	f.write("tasks/empty/.mh/lock", "")
	f.unmanaged("same-v2")
	f.write("file", "")
	file := filepath.Join(f.e.Root, "file")
	conf := ""
	for _, p := range [][2]string{{"missing", file + "-gone"}, {"file", file}, {"same", f.e.Home}, {"same-v2", file}, {unopenable, f.e.Home}} {
		conf += fmt.Sprintf("[[runner.tmux.pinned]]\nname = \"%s\"\ndir = %q\n", p[0], p[1])
	}
	l := f.load(conf)

	const rename = "skipped: a pinned window has the same name; rename it in runner.tmux.pinned"
	check := func(o Options, made, unopened string) {
		t.Helper()
		_, got := f.up(l, o)
		want := []string{
			"missing home skipped: " + file + "-gone does not exist",
			"file home skipped: " + file + " is not a folder",
			"same home " + made,
			"same-v2 home skipped: " + file + " is not a folder",
			"a\x00b home " + unopened,
			"bad-roles home failed: invalid config with the roles in ",
			"same home " + rename,
			"good home " + made,
			"broken  failed: reading ",
			"empty  failed: " + filepath.Join(f.tasks, "empty") + " has .mh/ but no task.toml",
			"same-v2 home " + rename,
		}
		if len(got) != len(want) {
			t.Fatalf("windows = %q", got)
		}
		for i := range want {
			if !strings.HasPrefix(got[i], want[i]) {
				t.Errorf("window %d = %q, want %q…", i, got[i], want[i])
			}
		}
	}
	check(Options{DryRun: true}, "would create", "would create")
	if exec.Command("tmux", "-L", f.sock, "has-session").Run() == nil {
		t.Error("--dry-run started a tmux server")
	}
	for _, p := range []string{filepath.Join(f.e.DataHome, "mh"), filepath.Join(f.tasks, "good", ".mh", "runner.toml")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("--dry-run wrote %s: %v", p, err)
		}
	}

	check(Options{}, "created", "failed: ")
	if got := f.tmux("list-windows", "-a", "-F", "#{window_name}"); got != "same\ngood" {
		t.Errorf("windows = %q", got)
	}
	check(Options{}, "open", "failed: ")
}

func TestRunErrors(t *testing.T) {
	f := newFixture(t)
	f.managed("t1", "01", config.HarnessClaudeCode)
	l := f.load("")
	t.Setenv("PATH", t.TempDir())
	if res, err := Run(context.Background(), l, f.r, Options{}); err == nil || len(res.Windows) != 0 {
		t.Errorf("without tmux: %+v, %v", res, err)
	}
}

// The terminal runner needs no tmux, so neither does this test.
func TestTerminalRunner(t *testing.T) {
	e := testutil.Env(t)
	f := &fixture{T: t, e: e, tasks: filepath.Join(e.Root, "tasks"), r: &tmux.Runner{Socket: "mh-test-unused"}}
	check := func(kind, want string) {
		t.Helper()
		pin := `runner.tmux.pinned=[{name = "pinned", dir = "/"}]`
		res, err := Run(context.Background(), f.load("", "runner.kind="+kind, pin), f.r, Options{})
		if want = "mh up opens tmux windows, but runner.kind is \"" + kind + "\". " + want; len(res.Windows) != 0 || err == nil || err.Error() != want {
			t.Errorf("%s: %+v, %v\nwant %s", kind, res, err, want)
		}
	}
	const none = "There's no task to resume."
	check("terminal", none)

	f.managed("done", "01", config.HarnessClaudeCode)
	f.write("tasks/done/progress.md", "---\nphase: done\napproved: 2026-01-01\n---\n")
	f.managed("running", "02", config.HarnessClaudeCode)
	pid, stop := testutil.Sleeper(t)
	sessiontest.Put(t, filepath.Join(f.tasks, "running"), "s1", session.RoleCoordinator, pid)
	f.write("tasks/broken/.mh/task.toml", "schema = ")
	f.unmanaged("spike")
	check("terminal", none)

	f.managed("a-young", "05", config.HarnessClaudeCode)
	f.managed("z-old", "01", "gone")
	f.managed("extra", "03", config.HarnessClaudeCode)
	sessiontest.Put(t, filepath.Join(f.tasks, "extra"), "s2", session.RoleExtra, pid)
	f.managed("unreadable", "04", config.HarnessClaudeCode)
	f.write("tasks/unreadable/.mh/sessions", "")
	const others = "\n  mh task run extra\n  mh task run unreadable\n  mh task run a-young"
	check("foreground", "Tasks you can resume, each in its own terminal:\n  mh task run z-old"+others)

	stop()
	record := filepath.Join(f.tasks, "running", ".mh", "sessions", "s1.toml")
	before, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	check("terminal", "Tasks you can resume, each in its own terminal:\n  mh task run z-old\n  mh task run running"+others)
	if after, err := os.ReadFile(record); err != nil || string(after) != string(before) {
		t.Errorf("it changed the session record: %v\n%s", err, after)
	}
}

func TestIdlePhase(t *testing.T) {
	survey := tasktypetest.Register(t)
	dir := t.TempDir()
	for _, tc := range []struct{ typ, front, want string }{
		{tasktype.Development.Name, "phase: done\napproved: 2026-01-01", "done"},
		{tasktype.Development.Name, "phase: done", ""}, // invalid
		{tasktype.Development.Name, "phase: rollout\napproved: 2026-01-01", ""},
		{survey.Name, "phase: shelved\napproved: 2026-01-01", "shelved"},
		{survey.Name, "phase: sort\napproved: 2026-01-01", ""},
		{survey.Name, "phase: done\napproved: 2026-01-01", ""}, // invalid
		{tasktype.Review.Name, "phase: done", "done"},
		{tasktype.Review.Name, "phase: posted", "posted"},
		{tasktype.Review.Name, "phase: choosing", ""},
		{"audit", "phase: done\napproved: 2026-01-01", ""}, // unknown
	} {
		if err := os.WriteFile(filepath.Join(dir, "progress.md"), []byte("---\n"+tc.front+"\n---\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, ".mh"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(task.FilePath(dir), []byte(fmt.Sprintf("schema = 5\ntype = %q\n", tc.typ)), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := idlePhase(&task.Entry{Dir: dir}); got != tc.want {
			t.Errorf("%s, %q: %q, want %q", tc.typ, tc.front, got, tc.want)
		}
	}
}

// TestRunByType checks that a survey's window is idle in its own phase for that, and stays so
// after mh down.
func TestRunByType(t *testing.T) {
	f := newFixture(t)
	survey := tasktypetest.Register(t)
	for i, name := range []string{"sorting", "shelved"} {
		f.write("tasks/"+name+"/.mh/task.toml", fmt.Sprintf("schema = 5\ntype = %q\nname = %q\ncreated = 2026-01-%02dT00:00:00Z\n[roles.coordinator]\nharness = %q\n",
			survey.Name, name, i+1, config.HarnessClaudeCode))
	}
	f.write("tasks/sorting/progress.md", "---\nphase: sort\napproved: 2026-01-01\n---\n")
	f.write("tasks/shelved/progress.md", "---\nphase: shelved\napproved: 2026-01-01\n---\n")
	l := f.load("")

	_, err := Run(context.Background(), f.load("", "runner.kind=terminal"), f.r, Options{})
	if err == nil || !strings.HasSuffix(err.Error(), ":\n  mh task run sorting") {
		t.Errorf("the terminal runner: %v", err)
	}
	_, got := f.up(l, Options{DryRun: true})
	f.equal("dry run", got, []string{"sorting home would create", "shelved home would create: phase shelved"})
	res, got := f.up(l, Options{Resume: true})
	f.equal("windows", got, []string{"sorting home created", "shelved home created: phase shelved"})
	if !res.CommandTyped {
		t.Error("CommandTyped isn't set")
	}
	f.ran("sorting", 1)

	f.windDown("sorting", "shelved")
	_, got = f.up(l, Options{Resume: true})
	f.equal("after mh down", got, []string{"sorting home restarted", "shelved home open: phase shelved"})
	f.wantMarked("after mh down")
	f.ran("sorting", 2)
	if got := f.read(f.log); strings.Contains(got, "ENV coordinator shelved\n") {
		t.Errorf("claude ran in the idle window: %s", got)
	}

	f.tmux("kill-window", "-t", "=home:sorting")
	f.tmux("kill-window", "-t", "=home:shelved")
	f.write("tasks/sorting/progress.md", "---\nphase: shelved\napproved: 2026-01-01\n---\n")
	res, got = f.up(l, Options{Resume: true})
	f.equal("only idle windows", got, []string{"sorting home created: phase shelved", "shelved home created: phase shelved"})
	if res.CommandTyped {
		t.Error("CommandTyped is set for idle windows")
	}
}
