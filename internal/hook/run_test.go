package hook

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// withPipeline changes an event's pipeline for the duration of the test, the
// way a later item will.
func withPipeline(t *testing.T, event string, steps ...step) {
	t.Helper()
	old := pipelines[event]
	t.Cleanup(func() { pipelines[event] = old })
	p := old
	p.steps = steps
	pipelines[event] = p
}

// tree lists dir's files with their modification times, to show that nothing was written.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		b.WriteString(path + " " + fi.ModTime().String() + "\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestFindTask(t *testing.T) {
	f := setup(t)
	f.env = map[string]string{}
	tasks := filepath.Dir(f.dir)
	archived := filepath.Join(tasks, ".archived-tasks", "old")
	elsewhere := filepath.Join(f.e.Root, "elsewhere")
	f.addTask(archived)
	f.addTask(elsewhere)
	sub := filepath.Join(f.dir, "mh", "internal")
	unmanaged := filepath.Join(tasks, "v2")
	for _, dir := range []string{sub, unmanaged} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(f.e.Root, "link")
	if err := os.Symlink(filepath.Join(f.dir, "mh"), link); err != nil {
		t.Fatal(err)
	}
	linkedTasks := filepath.Join(f.e.Root, "linked-tasks")
	if err := os.Symlink(tasks, linkedTasks); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name, taskDir, cwd string
		want               string // the folder that gets the record
	}{
		{"MH_TASK_DIR", f.dir, f.e.Root, f.dir},
		{"a subfolder", "", sub, f.dir},
		{"a symlink into the task", "", filepath.Join(link, "internal"), f.dir},
		{"a removed worktree under a symlink", "", filepath.Join(linkedTasks, "fix-foo", "gone"), f.dir},
		{"a stale MH_TASK_DIR", filepath.Join(tasks, "gone"), f.dir, f.dir},
		{"outside", "", f.e.Root, ""},
		{"tasks_dir itself", "", tasks, ""},
		{"archived", "", archived, ""},
		{"unmanaged", unmanaged, unmanaged, ""},
		{"not under tasks_dir", "", elsewhere, ""},
		{"relative", "fix-foo", "fix-foo", ""},
	} {
		f.env["MH_TASK_DIR"] = tt.taskDir
		before := tree(t, f.e.Root)
		f.quiet("session-start", f.payload("SessionStart-startup", `"cwd": "`+f.dir+`"`, `"cwd": "`+tt.cwd+`"`))
		if tt.want == "" {
			if after := tree(t, f.e.Root); after != before {
				t.Errorf("%s: something was written:\n%s", tt.name, after)
			}
			continue
		}
		if _, err := session.Load(tt.want, recordedID); err != nil {
			t.Errorf("%s: %v", tt.name, err)
		}
		if err := os.RemoveAll(filepath.Join(tt.want, ".mh", "sessions")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConfigLoading(t *testing.T) {
	f := setup(t)
	delete(f.env, "MH_TASK_DIR")
	loads := 0
	loadPaths = func() (config.Paths, error) { loads++; return config.LoadPaths() }
	t.Cleanup(func() { loadPaths = config.LoadPaths })
	loaded := func(event, stdin string) bool {
		loads = 0
		f.quiet(event, stdin)
		return loads > 0
	}

	outside := []string{`"cwd": "` + f.dir + `"`, `"cwd": "` + f.e.Root + `"`}
	if loaded("post-tool", f.payload("PostToolUse", outside...)) || loaded("session-start", f.payload("SessionStart-startup", outside...)) {
		t.Error("loaded outside a task")
	}
	f.set(func(*session.Record) {})
	if loaded("post-tool", f.payload("PostToolUse")) {
		t.Error("loaded for a tool call without a change")
	}
	f.setActivity(session.Permission)
	if !loaded("post-tool", f.payload("PostToolUse")) || f.record().Activity != session.Working {
		t.Error("not loaded for a change")
	}
}

// Hooks only need tasks_dir from the config.
func TestConfigErrors(t *testing.T) {
	f := setup(t)
	delete(f.env, "MH_TASK_DIR")
	stdin := f.payload("PostToolUse")
	t.Chdir(f.e.Root) // where the relative tasks_dir below would fit
	tasks := "[paths]\ntasks_dir = \"" + filepath.Dir(f.dir) + "\"\n"
	for _, tt := range []struct {
		config string
		want   bool
	}{
		{tasks + "[runner]\nkind = \"screen\"\n[repos.x]\npath = \"/\"\n", true},
		{tasks + "hooks_dir = \"relative\"\n", true},
		{"[paths]\ntasks_dir = \"" + filepath.Base(filepath.Dir(f.dir)) + "\"\n", false},
		{"[paths", false},
	} {
		write(t, f.e.ConfigFile, tt.config)
		f.setActivity(session.Permission)
		f.quiet("post-tool", stdin)
		if got := f.record().Activity == session.Working; got != tt.want {
			t.Errorf("found the task: %v, want %v, with\n%s", got, tt.want, tt.config)
		}
	}
}

func TestPostToolWritesNothing(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	if err := os.Remove(f.meta("sessions", "lock")); err != nil {
		t.Fatal(err)
	}
	before := tree(t, f.dir)
	f.quiet("post-tool", f.payload("PostToolUse"))
	f.quiet("post-tool", f.payload("PostToolUse-subagent"))
	if after := tree(t, f.dir); after != before {
		t.Errorf("before\n%safter\n%s", before, after)
	}
}

func TestOtherRoles(t *testing.T) {
	f := setup(t)
	f.env["MH_ROLE"] = "reviewer"
	before := tree(t, f.dir)
	for _, event := range Events() {
		f.quiet(event, f.payload("Stop"))
	}
	if after := tree(t, f.dir); after != before {
		t.Errorf("a reviewer's hooks wrote:\n%s", after)
	}
}

// Without MH_ROLE a session is recorded, but never blocked, and doesn't log
// front-matter changes.
func TestNotCoordinator(t *testing.T) {
	f := setup(t)
	f.env["MH_ROLE"] = ""
	f.progress(badFM)
	f.quiet("stop", f.payload("Stop"))
	f.progress(validFM)
	f.quiet("stop", f.payload("Stop"))
	f.wantEvents(f.started("", ""), turnEnded, turnEnded)
}

func TestBadPayloads(t *testing.T) {
	f := setup(t)
	f.log = "stop -: the payload has no usable session_id"
	f.progress(badFM)
	for _, stdin := range []string{
		"", "garbage", "[]", "null", "{", `{"session_id": 5}`, `{"session_id": "../../x"}`, `{"session_id": ""}`,
		"\x00\xff", strings.Repeat("[", 3<<20),
	} {
		f.quiet("stop", stdin)
	}
	f.wantEvents()

	// What came before the damage counts.
	f.set(func(r *session.Record) { r.Activity = session.Permission })
	f.quiet("post-tool", strings.TrimSuffix(f.payload("PostToolUse"), "}\n")+`,"x`)
	f.wantActivity(session.Working, t0)
}

func TestOversizedPayload(t *testing.T) {
	f := setup(t)
	f.setActivity(session.Permission)
	f.quiet("post-tool", f.payload("PostToolUse", `"ok"`, `"`+strings.Repeat("x", 3*maxPayload)+`"`))
	f.wantActivity(session.Working, t0)
}

func TestUnknownEvent(t *testing.T) {
	f := setup(t)
	f.log = "future " + recordedID + ": unknown event"
	f.quiet("future", f.payload("Stop"))
	f.quiet("", f.payload("Stop"))
	f.wantEvents()
}

func TestLaterStepBlocks(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	blocks := func(reason string) step {
		return func(r *run) error { r.block(reason); return nil }
	}
	withPipeline(t, "stop", checkFrontmatter, endTurn, blocks("Two."), blocks("Three."))

	f.progress(validFM)
	want := `{"decision":"block","reason":"Two.\n\nThree."}` + "\n"
	if got := f.run("stop", f.payload("Stop")); got != want {
		t.Errorf("printed %s, want %s", got, want)
	}
	f.wantEvents(validEvents...)
	if got := f.record().Activity; got != session.Working {
		t.Errorf("a blocked session is %s", got)
	}

	f.progress(badFM)
	if got := f.run("stop", f.payload("Stop")); !strings.HasSuffix(got, `then end your turn.\n\nTwo.\n\nThree."}`+"\n") {
		t.Errorf("printed %s", got)
	}
	f.quiet("stop", f.payload("Stop-hook-active"))
	if got := f.record().Activity; got != session.Idle {
		t.Errorf("an ended turn's session is %s", got)
	}
}

func TestContext(t *testing.T) {
	f := setup(t)
	adds := func(line string) step {
		return func(r *run) error { r.addContext(line); return nil }
	}
	withPipeline(t, "prompt-submit", startTurn, adds("You edited <task.md>."), adds("Reload."))
	want := `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"You edited <task.md>.\nReload."}}` + "\n"
	if got := f.run("prompt-submit", f.payload("UserPromptSubmit")); got != want {
		t.Errorf("printed %s, want %s", got, want)
	}

	withPipeline(t, "session-start", adds(strings.Repeat("€", maxText)))
	if got := f.run("session-start", f.payload("SessionStart-compact")); len(got) > maxText+200 || !strings.HasSuffix(got, `€…"}}`+"\n") {
		t.Errorf("printed %d bytes", len(got))
	}
}

func TestFailingSteps(t *testing.T) {
	f := setup(t)
	f.log = "stop " + recordedID + ": panic: boom"
	f.set(func(*session.Record) {})
	f.progress(badFM)
	withPipeline(t, "stop",
		func(*run) error { panic("boom") },
		func(*run) error { return errors.New("line one\nline two") },
		func(r *run) error {
			r.change(func(rec *session.Record) error {
				rec.Source = "half done"
				_ = r.emit(events.WaitingCleared, nil)
				var none []int
				_ = none[len(r.events)]
				return nil
			})
			return nil
		},
		checkFrontmatter, endTurn)
	if got := f.run("stop", f.payload("Stop")); !strings.Contains(got, `"decision":"block"`) {
		t.Errorf("printed %q", got)
	}
	l, err := events.Read(f.dir, 0)
	if err != nil || len(l.Events) != 1 || l.Events[0].Type != events.FrontmatterInvalid {
		t.Errorf("%+v, %v", l, err)
	}
	if r := f.record(); r.Source != "" {
		t.Errorf("a failed change was saved: %+v", r)
	}
	b, err := os.ReadFile(f.meta(logName))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "2026-12-20T18:00:00Z stop ") || !strings.Contains(lines[0], "run_test.go:") ||
		!strings.HasSuffix(lines[1], ": line one line two") || !strings.Contains(lines[2], "index out of range") {
		t.Errorf("hooks.log:\n%s", b)
	}
}

func TestSaves(t *testing.T) {
	f := setup(t)
	f.log = "failed change"
	f.set(func(*session.Record) {})
	var saved []string
	save := func(name string) func() error {
		return func() error { saved = append(saved, name); return nil }
	}
	withPipeline(t, "turn-aborted", func(r *run) error { r.saves = append(r.saves, save("alone")); return nil })
	f.quiet("turn-aborted", f.payload("Interrupt-stop"))
	withPipeline(t, "turn-aborted", func(r *run) error {
		r.change(func(rec *session.Record) error {
			r.saves = append(r.saves, save("failed"))
			return errors.Join(r.start(rec, ""), errors.New("failed change"))
		})
		r.change(func(*session.Record) error { r.saves = append(r.saves, save("kept")); return nil })
		return nil
	})
	f.quiet("turn-aborted", f.payload("Interrupt-stop"))
	if want := []string{"alone", "kept"}; !slices.Equal(saved, want) {
		t.Errorf("saved %q, want %q", saved, want)
	}
	f.wantEvents()
}

func TestReadOnlyMeta(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores permissions")
	}
	f := setup(t)
	f.progress(badFM)
	if err := os.Chmod(f.meta(), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(f.meta(), 0o755) })
	for _, event := range Events() {
		out := f.run(event, f.payload("Stop"))
		if blocked := strings.HasPrefix(out, `{"decision":"block"`); blocked != (event == "stop") || !blocked && out != "" {
			t.Errorf("%s printed %q", event, out)
		}
	}
}

func TestLogRotation(t *testing.T) {
	f := setup(t)
	f.log = "unknown event"
	write(t, f.meta(logName), strings.Repeat("x", maxLog))
	f.quiet("future", f.payload("Stop"))
	if _, err := os.Stat(f.meta(logName + ".1")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("rotated at the limit: %v", err)
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { f.quiet("future", f.payload("Stop")) })
	}
	wg.Wait()
	old, err := os.Stat(f.meta(logName + ".1"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(f.meta(logName))
	if err != nil {
		t.Fatal(err)
	}
	if old.Size() <= maxLog || len(b) == 0 || len(b) > 2000 {
		t.Errorf("hooks.log.1 has %d bytes, hooks.log %d", old.Size(), len(b))
	}
}

func TestConcurrentCalls(t *testing.T) {
	f := setup(t)
	f.progress(validFM)
	const each = 8
	var wg sync.WaitGroup
	call := func(event, payload string) {
		stdin := f.payload(payload)
		for range each {
			wg.Go(func() { f.quiet(event, stdin) })
		}
	}
	call("prompt-submit", "UserPromptSubmit")
	call("notification", "Notification-permission-prompt")
	call("post-tool", "PostToolUse")
	call("stop", "Stop")
	for range each {
		wg.Go(func() {
			if _, err := session.List(f.dir, "demo-fix-foo"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	l, err := events.Read(f.dir, 0)
	if err != nil || l.Malformed > 0 {
		t.Fatalf("%+v, %v", l, err)
	}
	got := map[string]int{}
	for _, ev := range l.Events {
		got[ev.Type]++
	}
	want := map[string]int{
		events.SessionStarted: 1, events.SessionClaimed: 1, events.PermissionRequested: each, events.TurnEnded: each,
		events.PhaseChanged: 1, events.ApprovalRecorded: 1, events.StepChanged: 1,
	}
	for _, typ := range slices.Concat(eventTypes(got), eventTypes(want)) {
		if got[typ] != want[typ] {
			t.Errorf("%d %s events, want %d", got[typ], typ, want[typ])
		}
	}
	f.record()
}

func eventTypes(m map[string]int) []string {
	var types []string
	for typ := range m {
		types = append(types, typ)
	}
	return types
}

// A session-end and sweeps that find the process gone log one end together.
func TestEndDuringSweep(t *testing.T) {
	f := setup(t)
	f.set(func(r *session.Record) { r.PIDStart = t0.AddDate(-1, 0, 0) })
	stdin := f.payload("SessionEnd-exit")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { f.quiet("session-end", stdin) })
		wg.Go(func() {
			if _, err := session.List(f.dir, "demo-fix-foo"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	f.wantEvents(`session.ended {"reason":"` + f.record().EndReason + `"}`)
}

func benchmark(b *testing.B, event, stdin string, env map[string]string) {
	b.Helper()
	for b.Loop() {
		Run(b.Context(), Input{
			Event: event, Stdin: strings.NewReader(stdin), Stdout: failingWriter{b}, PID: os.Getpid(), Now: t0,
			Getenv: func(k string) string { return env[k] },
		})
	}
}

type failingWriter struct{ b *testing.B }

func (w failingWriter) Write(p []byte) (int, error) {
	w.b.Errorf("printed %s", p)
	return len(p), nil
}

func BenchmarkNoTask(b *testing.B) {
	testutil.Env(b)
	f := &fixture{t: b, dir: b.TempDir()}
	benchmark(b, "post-tool", f.payload("PostToolUse"), nil)
}

func BenchmarkPostToolUnchanged(b *testing.B) {
	f := setup(b)
	f.set(func(*session.Record) {})
	small := f.payload("PostToolUse")
	b.Run("launched by mh", func(b *testing.B) { benchmark(b, "post-tool", small, f.env) })
	b.Run("found by cwd", func(b *testing.B) { benchmark(b, "post-tool", small, nil) })
	b.Run("subagent", func(b *testing.B) { benchmark(b, "post-tool", f.payload("PostToolUse-subagent"), f.env) })
	large := f.payload("PostToolUse", `"ok"`, `"`+strings.Repeat("x", 2*maxPayload)+`"`)
	b.Run("2 MB response", func(b *testing.B) { benchmark(b, "post-tool", large, f.env) })
}

func BenchmarkPromptSubmitByCwd(b *testing.B) {
	f := setup(b)
	f.set(func(*session.Record) {})
	var c strings.Builder
	c.WriteString("[paths]\ntasks_dir = \"" + filepath.Dir(f.dir) + "\"\n")
	for i := range 12 {
		dir := filepath.Join(f.e.Root, fmt.Sprintf("repo%d", i))
		if err := os.Mkdir(dir, 0o755); err != nil {
			b.Fatal(err)
		}
		fmt.Fprintf(&c, "[repos.repo%d]\npath = %q\n", i, dir)
	}
	write(b, f.e.ConfigFile, c.String())
	benchmark(b, "prompt-submit", f.payload("UserPromptSubmit"), nil)
}
