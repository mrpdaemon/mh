package hook

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/launch"
	"github.com/mrpdaemon/mh/internal/prompt"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const reload = "Your context was compacted. Run `mh role coordinator` to load your instructions again before you go on."

func (f *fixture) phase(phase string) {
	f.t.Helper()
	f.progress("---\nphase: " + phase + "\napproved: 2026-12-18\n---\n# Progress\n")
}

// load records that session id got the phase's instructions, as mh role does.
func (f *fixture) load(phase, id string) {
	f.t.Helper()
	if err := prompt.SaveLoaded(f.dir, &prompt.Loaded{Phase: phase, Session: id, At: t0}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) wantLoaded(phase, id string, at time.Time) {
	f.t.Helper()
	l, err := prompt.LoadLoaded(f.dir)
	if err != nil || l == nil || l.Phase != phase || l.Session != id || !l.At.Equal(at) {
		f.t.Errorf("loaded %+v, %v; want %s by %s at %v", l, err, phase, id, at)
	}
}

func (f *fixture) wantReminded(phase string) {
	f.t.Helper()
	if got := f.record().RemindedPhase; got != phase {
		f.t.Errorf("reminded_phase %q, want %q", got, phase)
	}
}

// blockReason runs a stop that must block, and returns the reason.
func (f *fixture) blockReason() string {
	f.t.Helper()
	raw := f.run("stop", f.payload("Stop"))
	var out output
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out.Decision != "block" {
		f.t.Fatalf("stop printed %q, %v; want a block", raw, err)
	}
	return out.Reason
}

func reminder(phase string) string {
	return "The phase in progress.md is now `" + phase + "`, but you haven't loaded its instructions."
}

func TestRemindPhaseInline(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	stop := f.payload("Stop")
	f.load("design", recordedID)
	f.phase("design")
	f.quiet("stop", stop)
	f.phase("awaiting-approval") // has the same instructions
	f.quiet("stop", stop)
	f.wantEvents(`phase.changed {"from":"","to":"design"}`, `approval.recorded {"date":"2026-12-18"}`, turnEnded,
		`phase.changed {"from":"design","to":"awaiting-approval"}`, turnEnded)

	f.now = t0.Add(time.Minute)
	f.phase("implementing")
	got := f.blockReason()
	if !strings.HasPrefix(got, reminder("implementing")+" Here they are:\n\n<!-- mh role coordinator, mh 1.2.3-test -->\n") ||
		!strings.Contains(got, "\n## Implement and review each step\n") || !strings.Contains(got, "`mh task add-worktree demo-fix-foo ") ||
		strings.Contains(got, "\n## Find the task\n") || strings.HasSuffix(got, "…") || len(got) > maxText {
		t.Errorf("%d bytes:\n%s", len(got), got)
	}
	f.wantEvents(`phase.changed {"from":"awaiting-approval","to":"implementing"}`)
	f.wantLoaded("implementing", recordedID, f.now)
	f.wantReminded("implementing")
	if r := f.record(); r.Activity != session.Working || !r.InTurn {
		t.Errorf("a blocked turn's record: %+v", r)
	}

	f.quiet("stop", f.payload("Stop-hook-active"))
	f.quiet("stop", stop)
	f.wantEvents(turnEnded, turnEnded)
	f.wantReminded("")

	f.phase("design")
	if got := f.blockReason(); !strings.Contains(got, "\n## Write `design.md`\n") {
		t.Errorf("back in design: %s", got)
	}
	f.wantLoaded("design", recordedID, f.now)
}

// Which sections a phase has, and so whether there's something to load, goes by the task's type.
func TestRemindPhaseType(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	other := *tasktype.Development
	other.Name = "other"
	other.Prompts.Phases = map[string]map[string][]string{prompt.RoleCoordinator: {"all-work": other.Phases}}
	t.Cleanup(tasktype.Register(&other))
	f.load("design", recordedID)
	f.phase("implementing")
	setType := func(name string) {
		write(t, task.FilePath(f.dir), "schema = 5\ntype = \""+name+"\"\n[roles.coordinator]\nharness = \"claude-code\"\n")
	}
	f.log = "stop " + recordedID + ": " + task.FilePath(f.dir) + " has the unknown type"
	for _, name := range []string{"other", "unknown"} {
		setType(name)
		f.quiet("stop", f.payload("Stop"))
		f.wantReminded("")
	}
	setType("development")
	if got := f.blockReason(); !strings.HasPrefix(got, reminder("implementing")) {
		t.Errorf("a development task: %s", got)
	}
}

// The reminder has the same note about generated files as mh role coordinator --phase.
func TestRemindPhaseStaleFiles(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	remind := func(phase string, wantNote bool) {
		t.Helper()
		f.load("outline", recordedID)
		f.set(func(r *session.Record) { r.RemindedPhase = "" })
		f.phase(phase)
		got := f.blockReason()
		if !strings.HasPrefix(got, reminder(phase)+" Here they are:\n\n") || len(got) > maxText {
			t.Errorf("%s: %d bytes: %.300s", phase, len(got), got)
		}
		if noted := strings.HasSuffix(got, "\n\n"+launch.StaleFilesNote); noted != wantNote || strings.Contains(got, launch.StaleFilesNote) != wantNote {
			t.Errorf("%s: noted %v, want %v", phase, noted, wantNote)
		}
		f.wantLoaded(phase, recordedID, f.now)
	}

	for _, phase := range tasktype.Development.Phases {
		if phase != "outline" {
			remind(phase, true)
		}
	}
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	in := harness.Launch{Task: "demo-fix-foo", TaskDir: f.dir, Version: "1.2.3-test"}
	if _, err := launch.WriteTaskFiles(context.Background(), l, in); err != nil {
		t.Fatal(err)
	}
	remind("delivering", false)
	// The reviewer becomes a subagent, which has no definition yet.
	testutil.SetProfile(t, f.e, "reviewer.harness=claude-code")
	remind("delivering", true)
}

// A phase alone renders to less than 8,500 bytes (TestCoordinatorLength in prompt).
func TestRemindPhaseNoteFits(t *testing.T) {
	for _, phase := range tasktype.Development.Phases {
		if n := len(reminder(phase)+" Here they are:\n\n") + 8500 + len("\n\n"+launch.StaleFilesNote); n > maxText {
			t.Errorf("%s: up to %d bytes, over %d", phase, n, maxText)
		}
	}
}

// With a config that doesn't load, the reminder names the command, and since
// nothing got loaded, only reminded_phase keeps it from coming back.
func TestRemindPhaseCommand(t *testing.T) {
	f := setup(t)
	f.log = "stop " + recordedID + ": " // the config's error
	f.set(func(*session.Record) {})
	write(t, f.e.ConfigFile, "[paths")
	stop := f.payload("Stop")
	wantCommand := func(phase string) {
		t.Helper()
		f.phase(phase)
		want := reminder(phase) + " Run `mh role coordinator --phase " + phase + "` before you go on."
		if got := f.blockReason(); got != want {
			t.Errorf("reason %q, want %q", got, want)
		}
		f.wantReminded(phase)
	}

	f.load("design", recordedID)
	wantCommand("implementing")
	f.wantLoaded("design", recordedID, t0)
	f.quiet("stop", f.payload("Stop-hook-active"))
	f.quiet("stop", stop)
	f.wantReminded("implementing")
	wantCommand("done")

	f.load("done", recordedID)
	f.quiet("stop", stop)
	f.wantReminded("")
	wantCommand("implementing")
}

// A turn that the reminder continued can go back to a covered phase.
func TestRemindPhaseClearedInContinuedTurn(t *testing.T) {
	f := setup(t)
	f.log = "stop " + recordedID + ": " // the config's error
	f.set(func(*session.Record) {})
	write(t, f.e.ConfigFile, "[paths")
	f.load("design", recordedID)
	f.phase("implementing")
	f.blockReason()
	f.wantReminded("implementing")

	f.phase("design")
	f.quiet("stop", f.payload("Stop-hook-active"))
	f.wantReminded("")

	f.phase("implementing")
	if got := f.blockReason(); !strings.HasPrefix(got, reminder("implementing")) {
		t.Errorf("reason %s", got)
	}
}

func TestRemindPhaseTooLong(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	file, err := task.Load(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	file.Source = strings.Repeat("x", maxText)
	if err := task.Save(f.dir, file); err != nil {
		t.Fatal(err)
	}
	f.load("design", recordedID)
	f.phase("outline")
	if got := f.blockReason(); !strings.HasSuffix(got, " Run `mh role coordinator --phase outline` before you go on.") {
		t.Errorf("%d bytes: %.300s", len(got), got)
	}
	f.wantLoaded("design", recordedID, t0)
}

// The config is broken, so hooks.log would show it if one of these loaded it.
func TestRemindPhaseQuiet(t *testing.T) {
	implementing := func(f *fixture) { f.phase("implementing") }
	for _, tt := range []struct {
		name, payload string
		setup         func(f *fixture)
		loaded, by    string
	}{
		{"covered", "Stop", implementing, "implementing", recordedID},
		{"everything loaded", "Stop", implementing, "all", recordedID},
		{"stop_hook_active", "Stop-hook-active", implementing, "design", recordedID},
		{"nothing loaded", "Stop", implementing, "", ""},
		{"loaded by another session", "Stop", implementing, "design", "other"},
		{"extra session", "Stop", func(f *fixture) {
			f.phase("implementing")
			f.set(func(r *session.Record) { r.Role = session.RoleExtra })
		}, "design", recordedID},
		{"no progress.md", "Stop", func(*fixture) {}, "design", recordedID},
		{"no front matter", "Stop", func(f *fixture) { f.progress("# Progress\n") }, "design", recordedID},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := setup(t)
			f.set(func(*session.Record) {})
			write(t, f.e.ConfigFile, "[paths")
			if tt.loaded != "" {
				f.load(tt.loaded, tt.by)
			}
			tt.setup(f)
			f.quiet("stop", f.payload(tt.payload))
			f.wantReminded("")
			if tt.loaded != "" {
				f.wantLoaded(tt.loaded, tt.by, t0)
			} else if _, err := os.Stat(f.meta("cache", "prompt.toml")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("prompt.toml: %v", err)
			}
		})
	}
}

func (f *fixture) customize(name, content string) {
	f.t.Helper()
	path := filepath.Join(filepath.Dir(f.e.ConfigFile), "roles", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	write(f.t, path, content)
}

func TestRemindPhaseReplacement(t *testing.T) {
	for _, tt := range []struct{ name, loaded string }{
		{"there at load time", "all"},
		{"added later", "design"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := setup(t)
			f.set(func(r *session.Record) { r.RemindedPhase = "done" })
			f.customize("development/coordinator.md", "Do it my way.\n")
			f.load(tt.loaded, recordedID)
			f.phase("implementing")
			f.quiet("stop", f.payload("Stop"))
			f.wantReminded("")
			f.wantLoaded(tt.loaded, recordedID, t0)
		})
	}

	// Neither of these replaces anything.
	f := setup(t)
	f.set(func(*session.Record) {})
	f.customize("development/coordinator.md", "\n")
	f.customize("development/builder.md", "Build.\n")
	f.load("design", recordedID)
	f.phase("implementing")
	if got := f.blockReason(); !strings.HasPrefix(got, reminder("implementing")+" Here they are:") {
		t.Errorf("reason %s", got)
	}
}

// When mh can't tell whether there's a replacement, the reminder goes ahead.
func TestRemindPhaseUnreadableReplacement(t *testing.T) {
	f := setup(t)
	f.log = "development/coordinator.md"
	f.set(func(*session.Record) {})
	f.customize("development/builder.md", "Build.\n")
	if err := os.Symlink("gone", filepath.Join(filepath.Dir(f.e.ConfigFile), "roles", "development", "coordinator.md")); err != nil {
		t.Fatal(err)
	}
	f.load("design", recordedID)
	f.phase("implementing")
	want := reminder("implementing") + " Run `mh role coordinator --phase implementing` before you go on."
	if got := f.blockReason(); got != want {
		t.Errorf("reason %q, want %q", got, want)
	}
}

// A replacement counts in tasks of its type only, and one that's in no type's folder
// keeps the instructions from being rendered.
func TestRemindPhaseReplacementByType(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	survey := tasktypetest.Register(t)
	f.setType(survey.Name)
	f.load("collect", recordedID)
	f.phase("sort")
	f.customize("survey/coordinator.md", "Do it my way.\n")
	f.quiet("stop", f.payload("Stop"))
	f.wantReminded("")

	if err := os.RemoveAll(filepath.Join(filepath.Dir(f.e.ConfigFile), "roles", "survey")); err != nil {
		t.Fatal(err)
	}
	f.customize("development/coordinator.md", "Do it my way.\n")
	if got := f.blockReason(); !strings.HasPrefix(got, reminder("sort")+" Here they are:\n\n") || !strings.Contains(got, "\n## Sort\n") {
		t.Errorf("a survey with a replacement for development: %s", got)
	}
	f.wantReminded("sort")

	f = setup(t)
	f.log = "isn't in the folder of a type of task: move it to roles/development/coordinator.md"
	f.set(func(*session.Record) {})
	f.customize("coordinator.md", "Do it my way.\n")
	f.load("design", recordedID)
	f.phase("implementing")
	want := reminder("implementing") + " Run `mh role coordinator --phase implementing` before you go on."
	if got := f.blockReason(); got != want {
		t.Errorf("reason %q, want %q", got, want)
	}
}

func TestRemindPhaseCustomized(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	f.customize("development/coordinator/sections/steps.md", "Build {{.Steps}} my way.\n")
	f.customize("_all.d/house.md", "House rules.\n")
	f.load("design", recordedID)
	f.phase("implementing")
	got := f.blockReason()
	if !strings.Contains(got, "\n\n<!-- from roles/development/coordinator/sections/steps.md -->\nBuild {{.Steps}} my way.\n\n") ||
		strings.Contains(got, "\n## Implement and review each step\n") || strings.Contains(got, "House rules") {
		t.Errorf("reason %s", got)
	}
}

// Invalid front matter goes first, and the reminder waits for the next turn end.
func TestRemindPhaseAfterInvalid(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	f.load("design", recordedID)
	f.progress(badFM)
	if got := f.blockReason(); strings.Contains(got, "instructions") {
		t.Errorf("reminded about an unknown phase: %s", got)
	}
	f.progress(validFM)
	f.quiet("stop", f.payload("Stop-hook-active"))
	if got := f.blockReason(); !strings.HasPrefix(got, reminder("implementing")) {
		t.Errorf("reason %s", got)
	}
}

func TestRemindPhaseBrokenLoaded(t *testing.T) {
	f := setup(t)
	f.log = "prompt.toml"
	f.load("design", recordedID)
	write(t, f.meta("cache", "prompt.toml"), "phase = [")
	f.phase("implementing")
	f.quiet("stop", f.payload("Stop"))
}

func TestReloadAfterCompact(t *testing.T) {
	f := setup(t)
	for _, source := range []string{"startup", "resume", "clear"} {
		if out := f.start(source, "a"); out != "" {
			t.Errorf("%s printed %s", source, out)
		}
	}
	want := `{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"` + reload + `"}}` + "\n"
	if out := f.start("compact", "a"); out != want {
		t.Errorf("printed %s, want %s", out, want)
	}
	if out := f.other(true).start("compact", "b"); strings.Contains(out, reload) || !strings.Contains(out, "Another coordinator is live") {
		t.Errorf("an extra session got %s", out)
	}

	// Neither a coordinator nor an extra session.
	f = setup(t)
	f.env["MH_ROLE"] = ""
	if out := f.start("compact", "a"); out != "" {
		t.Errorf("printed %s", out)
	}
}

// A reminder isn't part of the Stop hook's 300 ms, but it shouldn't be slow either.
func BenchmarkStopReminder(b *testing.B) {
	f := setup(b)
	f.set(func(*session.Record) {})
	f.phase("implementing")
	stop := f.payload("Stop")
	for b.Loop() {
		b.StopTimer()
		f.load("design", recordedID)
		f.set(func(r *session.Record) { r.RemindedPhase = "" })
		b.StartTimer()
		if out := f.run("stop", stop); !strings.Contains(out, `"block"`) {
			b.Fatalf("printed %q", out)
		}
	}
}
