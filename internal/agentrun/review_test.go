package agentrun

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const asSubagent = "roles.reviewer.harness=claude-code;roles.reviewer.run_as=subagent;roles.reviewer.model=opus;roles.reviewer.effort=high"

// newSubagentFixture is newFixture with the reviewer as the coordinator's
// subagent, and this test's process as the harness.
func newSubagentFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, "")
	f.set(asSubagent)
	stubHarness(t, procx.Proc{PID: os.Getpid()}, nil)
	return f
}

func stubHarness(t *testing.T, p procx.Proc, err error) {
	t.Cleanup(procx.StubHarness(func(int) (procx.Proc, error) { return p, err }))
}

func (f *fixture) begin() (*Begun, error) {
	b, err := Begin(context.Background(), f.l, Request{Role: "reviewer", Brief: "notes/brief.md", Out: "notes/review.md", Cwd: f.taskDir})
	if err == nil {
		f.review = b.Review
	}
	return b, err
}

func (f *fixture) mustBegin() *Begun {
	f.t.Helper()
	b, err := f.begin()
	if err != nil {
		f.t.Fatal(err)
	}
	return b
}

func (f *fixture) finish(findings string) (*Outcome, error) {
	return Finish(context.Background(), f.l, Request{Out: "notes/review.md", Review: f.review, Cwd: f.taskDir}, strings.NewReader(findings))
}

func (f *fixture) mustFinish(findings string) *Outcome {
	f.t.Helper()
	o, err := f.finish(findings)
	if err != nil {
		f.t.Fatal(err)
	}
	return o
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, os.ErrNotExist)
}

func TestSubagentReview(t *testing.T) {
	f := newSubagentFixture(t)
	app := filepath.Join(f.taskDir, "app")
	head := testutil.Git(t, app, "rev-parse", "HEAD")
	write(t, f.paths().Session, "s-old\n")

	b := f.mustBegin()
	var out bytes.Buffer
	PrintBegun(&out, b)
	want := "- Task folder: " + f.taskDir + "\n- Findings file, which mh agent finish writes: " + f.out() +
		"\n\n## Brief\n\nReview commit abc in app/.\n\n## Finishing the review\n\n" +
		"Run this from the task folder, as a command of its own, with the complete findings in place of <findings>. No line of the findings may start with MHEND.\n\n" +
		"mh agent finish --out notes/review.md --review " + b.Review + " <<'MHEND'\n<findings>\nMHEND\n"
	if !regexp.MustCompile(`^[0-9a-f]{8}$`).MatchString(b.Review) {
		t.Errorf("review ID %q", b.Review)
	}
	if out.String() != want || len(b.Warnings) != 0 {
		t.Errorf("warnings %q, printed:\n%s\nwant:\n%s", b.Warnings, &out, want)
	}
	if exists(f.paths().Session) {
		t.Error("the saved session of an earlier process run is still there")
	}
	if exists(f.out()) || exists(f.paths().Record) {
		t.Error("begin wrote the findings or a run record")
	}
	if _, warnings := Runs(f.taskDir, f.runEvents()); len(warnings) != 0 {
		t.Errorf("the open review is taken for a broken record: %q", warnings)
	}

	o := f.mustFinish("Here they are.\n\n## Summary\n- Findings: 1 high, 2 medium, 0 low\n\n## Findings\n### 1. [high] `x` $y\nBad.\n\n")
	if got, want := read(t, f.out()), "## Summary\n- Findings: 1 high, 2 medium, 0 low\n\n## Findings\n### 1. [high] `x` $y\nBad.\n"; got != want {
		t.Errorf("findings %q", got)
	}
	if got, want := printed(o), "findings: "+f.out()+"\n\n## Summary\n- Findings: 1 high, 2 medium, 0 low\n"; got != want {
		t.Errorf("printed %q, want %q", got, want)
	}

	rec := readRecord(t, f.paths().Record)
	if rec.Started.IsZero() || rec.Finished.Before(rec.Started) || rec.Duration == "" {
		t.Errorf("times %+v", rec)
	}
	brief := filepath.Join(f.taskDir, "notes", "brief.md")
	wantRec := Record{Role: "reviewer", RunAs: "subagent", Harness: "claude-code", Model: "opus", Effort: "high", Brief: brief, Out: f.out(),
		Started: rec.Started, Finished: rec.Finished, Duration: rec.Duration, Worktrees: map[string]WorktreeHead{"app": {Head: head}}}
	if !reflect.DeepEqual(rec, wantRec) {
		t.Errorf("record %+v, want %+v", rec, wantRec)
	}

	evs := f.runEvents()
	if len(evs) != 2 || evs[0].Type != events.RunStarted || evs[1].Type != events.RunFinished {
		t.Fatalf("events %+v", evs)
	}
	wantStarted := events.RunStartedData{Role: "reviewer", RunAs: "subagent", Harness: "claude-code", Model: "opus", Brief: brief, Out: f.out(), PID: os.Getpid()}
	if d := decode[events.RunStartedData](t, evs[0]); d != wantStarted {
		t.Errorf("run.started %+v, want %+v", d, wantStarted)
	}
	if d := decode[events.RunFinishedData](t, evs[1]); d.Out != f.out() || d.Findings == nil || *d.Findings != (events.Findings{High: 1, Medium: 2}) {
		t.Errorf("run.finished %s", evs[1].Data)
	}

	// The review is closed, so the findings can't be replaced without another begin.
	if _, err := f.finish("## Summary\n- none\n"); err == nil || !strings.Contains(err.Error(), "no review is open") {
		t.Errorf("a second finish: %v", err)
	}

	// A follow-up round.
	out.Reset()
	PrintBegun(&out, f.mustBegin())
	if want := "\n- Earlier findings, to read first, since the new ones replace them: " + f.out() + "\n"; !strings.Contains(out.String(), want) {
		t.Errorf("a follow-up doesn't name the earlier findings:\n%s", &out)
	}
	if o := f.mustFinish("## Summary\n- none\n"); len(o.Warnings) != 0 || read(t, f.out()) != "## Summary\n- none\n" {
		t.Errorf("a follow-up: %+v", o)
	}
}

// agy's subagents can't have an effort, not even the default that a process gets.
func TestSubagentReviewEffort(t *testing.T) {
	const inAgy = "roles.coordinator.harness=agy;roles.coordinator.model=;roles.builder.model=;roles.explorer.model=;roles.reviewer.harness=agy;roles.reviewer.model="
	for _, tc := range []struct{ name, set, want string }{
		{"Claude Code", asSubagent, "high"},
		{"agy, by default", inAgy, ""},
		{"fx", strings.ReplaceAll(inAgy, "=agy", "=fx"), "high"},
		{"agy, set by the user", inAgy + ";roles.reviewer.effort=low", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSubagentFixture(t)
			f.set(tc.set)
			if f.l.Config.Role("reviewer").Effort == "" {
				t.Fatal("the reviewer has no effort in the config")
			}
			f.mustBegin()
			f.mustFinish("## Summary\n- none\n")
			if rec := readRecord(t, f.paths().Record); rec.Effort != tc.want {
				t.Errorf("effort %q, want %q", rec.Effort, tc.want)
			}
		})
	}
}

func TestBeginRefusals(t *testing.T) {
	builders := func(f *fixture) {
		write(f.t, f.paths().Record, "role = \"builder\"\nout = \"x\"\nfinished = 2026-01-01T00:00:00Z\n")
	}
	for _, tc := range []struct {
		name  string
		setup func(f *fixture)
		req   Request
		want  string
	}{
		{"a process", func(f *fixture) { f.set("") }, Request{},
			"the reviewer runs as a separate process (another harness than the coordinator's), so mh agent run reviewer starts it"},
		{"a pi coordinator's", func(f *fixture) { f.set("roles.coordinator.harness=pi;roles.reviewer.harness=pi") }, Request{},
			"the reviewer runs as a separate process (pi has no subagents), so mh agent run reviewer starts it"},
		{"in a builder's process", func(f *fixture) { f.t.Setenv("MH_ROLE", "builder") }, Request{}, "refused for a builder that's a process of its own (MH_ROLE=builder)"},
		{"in an explorer's process", func(f *fixture) { f.t.Setenv("MH_ROLE", "explorer") }, Request{}, "(MH_ROLE=explorer)"},
		{"in a reviewer's process", func(f *fixture) { f.t.Setenv("MH_ROLE", "reviewer") }, Request{}, "(MH_ROLE=reviewer)"},
		{"another role's file", builders, Request{}, "the last run for it was the builder's; pick another name for the reviewer"},
		{"no harness", func(f *fixture) { stubHarness(f.t, procx.Proc{}, errors.New("only shells")) }, Request{}, "can't: only shells; the usual reason is agy's sandbox"},
		{"no brief", nil, Request{Brief: "notes/nope.md"}, "--brief notes/nope.md: no such file"},
		{"out elsewhere", nil, Request{Out: "review.md"}, "must be in the notes/ folder"},
		{"out is a folder", func(f *fixture) { write(f.t, filepath.Join(f.out(), "x"), "") }, Request{}, "isn't a regular file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSubagentFixture(t)
			if tc.setup != nil {
				tc.setup(f)
			}
			req := Request{Role: "reviewer", Brief: "notes/brief.md", Out: "notes/review.md", Cwd: f.taskDir}
			if tc.req.Brief != "" {
				req.Brief = tc.req.Brief
			}
			if tc.req.Out != "" {
				req.Out = tc.req.Out
			}
			if _, err := Begin(context.Background(), f.l, req); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want %q", err, tc.want)
			}
			if exists(f.paths().Begin) || len(f.runEvents()) != 0 {
				t.Error("a refused begin left something behind")
			}
		})
	}
}

// The coordinator's subagents have its MH_ROLE.
func TestBeginAsCoordinator(t *testing.T) {
	f := newSubagentFixture(t)
	t.Setenv("MH_ROLE", "coordinator")
	f.mustBegin()
}

func TestFinishRefusals(t *testing.T) {
	f := newSubagentFixture(t)
	const findings = "## Summary\n- none\n"
	if _, err := f.finish(findings); err == nil || !strings.Contains(err.Error(), "run mh agent begin reviewer first. "+beginAdvice) {
		t.Errorf("without begin: %v", err)
	}
	f.mustBegin()
	for _, tc := range []struct{ in, want string }{
		{"", "no findings on stdin"},
		{" \n\n", "no findings on stdin"},
		{"Looks good.\n### Summary\n- none\n", `no "## Summary" line, so nothing was saved`},
	} {
		if _, err := f.finish(tc.in); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: %v, want %q", tc.in, err, tc.want)
		}
		if exists(f.out()) || exists(f.paths().Record) || len(f.runEvents()) != 1 {
			t.Errorf("%q: something was saved", tc.in)
		}
	}
	f.mustFinish(findings) // still open

	write(t, f.paths().Begin, "started = 1\n")
	if _, err := f.finish(findings); err == nil || !strings.Contains(err.Error(), "run mh agent begin reviewer again. "+beginAdvice) {
		t.Errorf("a broken state file: %v", err)
	}
}

// If the record can't be saved, the review stays open.
func TestFinishWithoutRecord(t *testing.T) {
	f := newSubagentFixture(t)
	f.mustBegin()
	blocker := filepath.Join(f.paths().Record, "x")
	write(t, blocker, "")
	if _, err := f.finish("## Summary\n- none\n"); err == nil || !strings.Contains(err.Error(), "isn't recorded as finished") {
		t.Errorf("error %v", err)
	}
	if evs := f.runEvents(); len(evs) != 1 {
		t.Errorf("events %+v", evs)
	}
	if err := os.RemoveAll(f.paths().Record); err != nil {
		t.Fatal(err)
	}
	if o := f.mustFinish("## Summary\n- none\n"); len(o.Warnings) != 0 {
		t.Errorf("the retry takes mh's own findings for a change: %q", o.Warnings)
	}
}

func TestFinishWarnings(t *testing.T) {
	f := newSubagentFixture(t)
	app, broken := filepath.Join(f.taskDir, "app"), filepath.Join(f.taskDir, "app-gone")
	head := testutil.Git(t, app, "rev-parse", "HEAD")
	if err := task.Update(f.taskDir, func(tf *task.File) error {
		tf.Worktrees = append(tf.Worktrees, task.Worktree{Dir: "app-gone", Repo: "app", Branch: "gone"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A worktree that's unreadable all along is neither a change nor in the record.
	f.mustBegin()
	if o := f.mustFinish("## Summary\n- none\n"); len(o.Warnings) != 0 {
		t.Errorf("nothing changed: %q", o.Warnings)
	}

	f.mustBegin()
	testutil.Commit(t, app, "fix.txt", "fix", "Fix")
	write(t, filepath.Join(broken, "x"), "")
	write(t, f.out(), "## Summary\n- by hand\n")
	o := f.mustFinish("## Summary\n- none\n")
	want := []string{"HEAD or status changed during the run in: app, app-gone", f.out() + " was modified during the run"}
	rec := readRecord(t, f.paths().Record)
	if !reflect.DeepEqual(o.Warnings, want) || !reflect.DeepEqual(rec.Warnings, want) {
		t.Errorf("warnings %q, in the record %q, want %q", o.Warnings, rec.Warnings, want)
	}
	if got := map[string]WorktreeHead{"app": {Head: head}}; !reflect.DeepEqual(rec.Worktrees, got) {
		t.Errorf("worktrees %+v, want those at begin: %+v", rec.Worktrees, got)
	}
	if got, want := printed(o), "findings: "+f.out()+"\nWARNING: "+want[0]+"\nWARNING: "+want[1]+"\n\n## Summary\n- none\n"; got != want {
		t.Errorf("printed %q, want %q", got, want)
	}
}

// A second begin replaces the first, so the review covers the later commits, and
// the first reviewer's findings, which don't, are refused.
func TestBeginTwice(t *testing.T) {
	f := newSubagentFixture(t)
	first := f.mustBegin().Review
	head := testutil.Commit(t, filepath.Join(f.taskDir, "app"), "fix.txt", "fix", "Fix")
	second := f.mustBegin().Review

	late := func(want string) {
		t.Helper()
		f.review = first
		if _, err := f.finish("## Summary\n- late\n"); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "don't run mh agent begin again") {
			t.Errorf("the first review's finish: %v, want %q", err, want)
		}
		f.review = second
	}
	late("--review " + first + ": another review has begun for notes/review.md since, so nothing was saved. " +
		"If you began it yourself, run the command that your latest mh agent begin printed. Otherwise this review no longer counts: say so in your reply")
	if exists(f.out()) || exists(f.paths().Record) || len(f.runEvents()) != 2 {
		t.Error("the first review's findings were saved")
	}

	if o := f.mustFinish("## Summary\n- none\n"); len(o.Warnings) != 0 {
		t.Errorf("warnings %q", o.Warnings)
	}
	if got := readRecord(t, f.paths().Record).Worktrees["app"].Head; got != head {
		t.Errorf("head %s, want %s", got, head)
	}
	late("another run for this file has replaced it")
	if got := read(t, f.out()); got != "## Summary\n- none\n" {
		t.Errorf("findings %q", got)
	}
	if evs := f.runEvents(); len(evs) != 3 || evs[1].Type != events.RunStarted {
		t.Errorf("events %+v", evs)
	}
}

type readerFunc func(p []byte) (int, error)

func (r readerFunc) Read(p []byte) (int, error) { return r(p) }

// A review that begins while the one before it finishes stays open.
func TestBeginDuringFinish(t *testing.T) {
	f := newSubagentFixture(t)
	first := f.mustBegin().Review
	findings := strings.NewReader("## Summary\n- late\n")
	// Finish has checked the ID by the time it reads the findings.
	stdin := readerFunc(func(p []byte) (int, error) {
		if f.review == first {
			f.mustBegin()
		}
		return findings.Read(p)
	})
	_, err := Finish(context.Background(), f.l, Request{Out: "notes/review.md", Review: first, Cwd: f.taskDir}, stdin)
	if err == nil || !strings.Contains(err.Error(), "another review has begun") || strings.Contains(err.Error(), f.review) {
		t.Errorf("error %v", err)
	}
	if exists(f.out()) || exists(f.paths().Record) || len(f.runEvents()) != 2 {
		t.Error("the first review's findings were saved")
	}
	f.mustFinish("## Summary\n- none\n")
}

// Only a finished review has heads, which landing compares.
func TestSubagentFinalReview(t *testing.T) {
	f := newSubagentFixture(t)
	req := Request{Role: "reviewer", Brief: "notes/brief.md", Out: "notes/final-review.md", Cwd: f.taskDir}
	check := func(state string, heads bool) {
		t.Helper()
		rv, err := FinalReview(f.taskDir, f.runEvents())
		if err != nil || rv == nil || rv.State != state || (rv.Heads != nil) != heads {
			t.Errorf("%+v, %v; want %s, heads %v", rv, err, state, heads)
		}
	}
	for range 2 { // the second time, with the record of the first
		b, err := Begin(context.Background(), f.l, req)
		if err != nil {
			t.Fatal(err)
		}
		req.Review = b.Review
		check(StateRunning, false)
		if _, err := Finish(context.Background(), f.l, req, strings.NewReader("## Summary\n- none\n")); err != nil {
			t.Fatal(err)
		}
		check(StateFinished, true)
		time.Sleep(2 * time.Millisecond) // events have milliseconds
	}
}

func TestRunRefusesSubagentReviewer(t *testing.T) {
	f := newSubagentFixture(t)
	f.mustBegin()
	const want = "the reviewer runs as a subagent (set by run_as), so the coordinator starts it, not mh agent run; roles.reviewer.run_as = \"process\" makes it a separate process; " +
		"if your instructions say to run this command, load them again with mh role coordinator"
	if _, err := f.run(`{}`, false); err == nil || err.Error() != want {
		t.Errorf("error %v, want %q", err, want)
	}
	if !exists(f.paths().Begin) {
		t.Error("a refused run ended the review")
	}
}

// Once the reviewer runs as a process, a late finish can't replace its findings.
func TestProcessRunEndsBegunReview(t *testing.T) {
	f := newSubagentFixture(t)
	f.mustBegin()
	f.set("")
	if o := f.mustRun(`{"response":"## Summary\n- by the process\n"}`, false); o.Failure != "" {
		t.Fatalf("outcome %+v", o)
	}
	if _, err := f.finish("## Summary\n- late\n"); err == nil || !strings.Contains(err.Error(), "no review is open") {
		t.Errorf("error %v", err)
	}
	if got := read(t, f.out()); got != "## Summary\n- by the process\n" {
		t.Errorf("findings %q", got)
	}
}
