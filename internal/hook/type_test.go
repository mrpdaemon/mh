package hook

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/history"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
)

// logged returns the types of the logged events, and empties the log.
func (f *fixture) logged() (types []string) {
	f.t.Helper()
	l, err := events.Read(f.dir, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, ev := range l.Events {
		types = append(types, ev.Type)
	}
	if err := os.Remove(f.meta(events.FileName)); err != nil {
		f.t.Fatal(err)
	}
	return types
}

func (f *fixture) setType(name string) {
	f.t.Helper()
	if err := task.Update(f.dir, func(file *task.File) error { file.Type = name; return nil }); err != nil {
		f.t.Fatal(err)
	}
}

// TestStopWithTaskFile has every task.toml that belongs to a development task.
func TestStopWithTaskFile(t *testing.T) {
	const names = "name = \"fix-foo\"\nfull_name = \"demo-fix-foo\"\n[roles.coordinator]\nharness = \"claude-code\"\n"
	for name, tt := range map[string]struct{ file, log string }{
		"schema 4":        {"schema = 4\n" + names, ""},
		"schema 5":        {"schema = 5\ntype = \"development\"\n" + names, ""},
		"without a type":  {"schema = 5\n" + names, ""},
		"can't be parsed": {"not toml", "task.toml"},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.log = tt.log
			f.set(func(*session.Record) {})
			write(t, task.FilePath(f.dir), tt.file)

			f.progress(validFM)
			f.quiet("stop", f.payload("Stop"))
			if got, want := f.logged(), []string{"phase.changed", "approval.recorded", "step.changed", "turn.ended"}; !slices.Equal(got, want) {
				t.Errorf("valid: events %q, want %q", got, want)
			}
			if !histTagExists(f, "approval-1") {
				t.Error("no snapshot for the approval")
			}
			f.progress(badFM)
			if got := f.blockReason(); !strings.Contains(got, `unknown phase "building"; use one of outline, design, `) {
				t.Errorf("invalid: %s", got)
			}
			if got := f.logged(); !slices.Equal(got, []string{"frontmatter.invalid"}) {
				t.Errorf("invalid: events %q", got)
			}
		})
	}
}

// Without a task.toml, the folder is no task to the hooks.
func TestStopWithoutTaskFile(t *testing.T) {
	f := setup(t)
	if err := os.Remove(task.FilePath(f.dir)); err != nil {
		t.Fatal(err)
	}
	f.progress(badFM)
	f.quiet("stop", f.payload("Stop"))
	f.wantEvents()
}

func TestStopOtherType(t *testing.T) {
	f := setup(t)
	f.setType(tasktypetest.Register(t).Name)
	f.set(func(*session.Record) {})

	f.progress("---\nphase: sort\napproved: 2026-12-18\n---\n")
	f.quiet("stop", f.payload("Stop"))
	f.wantEvents(`phase.changed {"from":"","to":"sort"}`, `approval.recorded {"date":"2026-12-18"}`, turnEnded)
	if hasPendingApproval(f.dir) || histTagExists(f, "approval") {
		t.Error("the approval was tagged, or is to be")
	}

	write(t, filepath.Join(f.dir, "survey.md"), "v1\n")
	write(t, filepath.Join(f.dir, "task.md"), "v1\n")
	f.quiet("stop", f.payload("Stop"))
	f.wantEvents(turnEnded)
	if got := histGit(t, f, "ls-tree", "-r", "--name-only", "HEAD"); got != "progress.md\nsurvey.md" {
		t.Errorf("the snapshot has %q", got)
	}
	write(t, filepath.Join(f.dir, "survey.md"), strings.Repeat("v2\n", 2*maxDiffLines))
	write(t, filepath.Join(f.dir, "task.md"), "v2\n")
	sha := histGit(t, f, "rev-parse", "--short", "HEAD")
	got := parseContext(t, f.run("prompt-submit", f.payload("UserPromptSubmit")))
	if !strings.HasPrefix(got, "The user changed survey.md since ") || !strings.Contains(got, "run `mh task diff survey --since "+sha+"`") {
		t.Errorf("the user's edits: %s", got)
	}
	f.wantEvents(`docs.edited {"files":["survey.md"]}`)

	f.progress(validFM)
	want := "progress.md front matter, line 2: unknown phase \"implementing\"; use one of collect, sort, shelved\n" +
		"progress.md front matter, line 4: unknown key \"steps\"; the allowed keys are phase, approved and waiting\n" +
		"Fix the front matter in progress.md, then end your turn."
	if got := f.blockReason(); got != want {
		t.Errorf("blocked with\n%s\nwant\n%s", got, want)
	}
}

func TestWindDownByType(t *testing.T) {
	f := setup(t)
	survey := tasktypetest.Register(t)
	f.setType(survey.Name)
	f.set(rolesChanged)
	f.windDown()
	f.progress("---\nphase: " + strings.Repeat("x", 2*maxText) + "\n---\n")
	want := "…\nFix the front matter in progress.md, then end your turn.\n\n" + session.RolesNotice + "\n\n" + session.WindDownNotice(survey)
	if got := f.blockReason(); len(got) > maxText || !strings.HasSuffix(got, want) {
		t.Errorf("reason of %d bytes: %s", len(got), got[max(0, len(got)-1500):])
	}
	f.wantTold(f.now)
	f.liftWindDown()
	if out := f.run("prompt-submit", f.payload("UserPromptSubmit")); out != promptContext(session.WindDownLiftedNotice) {
		t.Errorf("after the call-off: %s", out)
	}
}

func TestFrozenByType(t *testing.T) {
	survey := tasktypetest.Register(t)
	f := setup(t)
	f.setType(survey.Name)
	f.freeze()
	if out := f.run("prompt-submit", f.payload("UserPromptSubmit")); out != promptContext(session.FrozenNotice("demo-fix-foo", survey)) {
		t.Errorf("a survey: %s", out)
	}

	f = setup(t)
	f.log = `unknown type "review"`
	f.freeze()
	write(t, task.FilePath(f.dir), "schema = 5\ntype = \"review\"\nname = \"fix-foo\"\n")
	if out := f.run("prompt-submit", f.payload("UserPromptSubmit")); out != promptContext(session.FrozenNotice(filepath.Base(f.dir), nil)) {
		t.Errorf("an unknown type: %s", out)
	}
}

// mh down marks a task whose type this mh doesn't know too, so its session is told.
func TestWindDownUnknownType(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	write(t, task.FilePath(f.dir), "schema = 5\ntype = \"review\"\nname = \"fix-foo\"\n")
	f.windDown()
	if got := f.blockReason(); got != session.WindDownNotice(nil) {
		t.Errorf("at the end of a turn: %s", got)
	}
	f.wantTold(f.now)
	f.liftWindDown()
	if out := f.run("prompt-submit", f.payload("UserPromptSubmit")); out != promptContext(session.WindDownLiftedNotice) {
		t.Errorf("after the call-off: %s", out)
	}
	f.wantTold(time.Time{})

	f.windDown()
	if out := f.run("prompt-submit", f.payload("UserPromptSubmit")); out != promptContext(session.WindDownNotice(nil)) {
		t.Errorf("at a prompt: %s", out)
	}
}

// A turn in a task of a newer mh's type ends as if there were no front matter.
func TestStopUnknownType(t *testing.T) {
	for name, progress := range map[string]string{"valid": validFM, "invalid": badFM} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.log = `unknown type "review"`
			f.set(func(*session.Record) {})
			write(t, task.FilePath(f.dir), "schema = 5\ntype = \"review\"\nname = \"fix-foo\"\n")
			f.progress(progress)
			f.quiet("stop", f.payload("Stop"))
			if got := f.logged(); !slices.Equal(got, []string{"turn.ended"}) {
				t.Errorf("events %q", got)
			}
			if _, err := os.Stat(f.meta("cache", "frontmatter.json")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the front matter was saved: %v", err)
			}
			if _, err := os.Stat(f.meta(history.RepoDir)); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the documents were saved: %v", err)
			}
		})
	}
}

// A task whose history an mh that knows its type has begun.
func TestHistoryUnknownType(t *testing.T) {
	f := setup(t)
	f.set(func(*session.Record) {})
	write(t, filepath.Join(f.dir, "task.md"), "v1\n")
	f.quiet("stop", f.payload("Stop"))

	f.log = `unknown type "review"`
	write(t, task.FilePath(f.dir), "schema = 5\ntype = \"review\"\nname = \"fix-foo\"\n")
	write(t, filepath.Join(f.dir, "task.md"), "v2\n")
	f.quiet("prompt-submit", f.payload("UserPromptSubmit"))
	f.quiet("stop", f.payload("Stop"))
	if got := f.logged(); !slices.Equal(got, []string{"turn.ended", "turn.ended"}) {
		t.Errorf("events %q", got)
	}
	if n := histCommitCount(t, f); n != 1 {
		t.Errorf("%d snapshots, want only the first", n)
	}
}
