package agentrun

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/events"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/procx"
	"github.com/mrpdaemon/mh/internal/prompt"
	"github.com/mrpdaemon/mh/internal/runner"
	"github.com/mrpdaemon/mh/internal/task"
)

// Begun is a review by a subagent that `mh agent begin` recorded.
type Begun struct {
	Review       string // its ID, which Finish needs
	TaskDir, Out string // absolute
	Earlier      bool   // --out already has findings
	Brief        string // its text
	Warnings     []string
}

// begunReview is the state file of a review by a subagent, from begin until finish.
type begunReview struct {
	Review    string                   `toml:"review"` // a random ID, so that only this review's finish ends it
	Role      string                   `toml:"role"`
	Harness   string                   `toml:"harness"`
	Model     string                   `toml:"model"`
	Effort    string                   `toml:"effort"`
	Brief     string                   `toml:"brief"`
	Out       string                   `toml:"out"`
	Started   time.Time                `toml:"started"`
	PID       int                      `toml:"pid"`       // the harness's
	OutState  string                   `toml:"out_state"` // see fileState
	Worktrees map[string]begunWorktree `toml:"worktrees"`
}

// begunWorktree is a worktreeState in the state file.
type begunWorktree struct {
	Head       string `toml:"head"`
	StatusHash string `toml:"status_hash"`
	Dirty      bool   `toml:"dirty"`
	Unreadable string `toml:"unreadable,omitempty"`
}

func (b *begunReview) setState(s state) {
	b.Worktrees = map[string]begunWorktree{}
	for d, w := range s {
		b.Worktrees[d] = begunWorktree{Head: w.head, StatusHash: w.statusHash, Dirty: w.dirty, Unreadable: w.unreadable}
	}
}

func (b *begunReview) state() state {
	s := state{}
	for d, w := range b.Worktrees {
		s[d] = worktreeState{head: w.Head, statusHash: w.StatusHash, dirty: w.Dirty, unreadable: w.Unreadable}
	}
	return s
}

// Begin is `mh agent begin reviewer` (design M2.5 §7): it records that a subagent
// of the coordinator starts a review, and what the worktrees are like. It uses
// the request's Role, Brief, Out and Cwd. Another Begin for the same Out replaces
// this one.
func Begin(ctx context.Context, l *config.Loaded, req Request) (*Begun, error) {
	if role := os.Getenv("MH_ROLE"); slices.Contains([]string{prompt.RoleBuilder, prompt.RoleExplorer, prompt.RoleReviewer}, role) {
		return nil, fmt.Errorf("mh agent begin is refused for a %s that's a process of its own (MH_ROLE=%s); it's for a subagent of the coordinator, and mh saves a process's final response itself", role, role)
	}
	r := &run{req: req}
	l, err := r.open(ctx, l, "mh agent begin "+req.Role, req.Role)
	if err != nil {
		return nil, err
	}
	if err := task.CheckWindDownForReviewer(r.taskDir, r.taskName); err != nil {
		return nil, err
	}
	if mode := l.RunMode(req.Role); mode.As != config.RunSubagent {
		return nil, fmt.Errorf("the %s runs %s, so mh agent run %s starts it, not mh agent begin", req.Role, mode, req.Role)
	}
	if err := r.readBrief(); err != nil {
		return nil, err
	}
	last, err := findLastRun(r.taskDir, r.out)
	if err != nil {
		return nil, err
	}
	if err := r.checkLastRun(last); err != nil {
		return nil, err
	}
	harness, err := procx.Harness(os.Getpid())
	if err != nil {
		return nil, fmt.Errorf("mh must be able to see the harness that runs it, and can't: %w; the usual reason is agy's sandbox, so run this command outside it", err)
	}

	role := l.Config.Role(req.Role)
	// Without a model, a process has its harness's default, but a subagent the coordinator's model.
	model := cmp.Or(l.Config.ResolveModel(role.Model), "inherit")
	harnessName, effort := l.Config.RoleHarness(req.Role), role.Effort
	if !config.SubagentEffort(harnessName) {
		effort = ""
	}
	b := &begunReview{Review: newReviewID(), Role: req.Role, Harness: harnessName, Model: model, Effort: effort,
		Brief: r.brief, Out: r.out, Started: time.Now().UTC(), PID: harness.PID, OutState: fileState(r.out)}
	b.setState(snapshot(ctx, r.taskDir))
	if err := os.MkdirAll(runsDir(r.taskDir), 0o755); err != nil {
		return nil, err
	}
	if err := writeRecord(r.paths.Begin, b); err != nil {
		return nil, err
	}
	// A later process run mustn't continue a conversation from before this review.
	if err := r.removeSession(); err != nil {
		return nil, err
	}
	var o Outcome
	r.logEvent(&o, events.RunStarted, events.RunStartedData{Role: b.Role, RunAs: config.RunSubagent, Harness: b.Harness, Model: b.Model,
		Brief: b.Brief, Out: b.Out, PID: b.PID})
	return &Begun{Review: b.Review, TaskDir: r.taskDir, Out: r.out, Earlier: b.OutState != fileMissing, Brief: r.briefText, Warnings: o.Warnings}, nil
}

func newReviewID() string {
	var id [4]byte
	_, _ = rand.Read(id[:]) // never fails
	return fmt.Sprintf("%x", id)
}

// PrintBegun tells the reviewer what to review and how to hand in the findings.
func PrintBegun(w io.Writer, b *Begun) {
	fmt.Fprintf(w, "- Task folder: %s\n- Findings file, which mh agent finish writes: %s\n", b.TaskDir, b.Out)
	if b.Earlier {
		fmt.Fprintf(w, "- Earlier findings, to read first, since the new ones replace them: %s\n", b.Out)
	}
	// Rules that let this command run without a prompt depend on its exact form.
	// The marker is one that findings won't have on a line of their own, unlike EOF.
	finish := runner.Quote([]string{"mh", "agent", "finish", "--out", filepath.Join(NotesDir, filepath.Base(b.Out)), "--review", b.Review})
	fmt.Fprintf(w, `
## Brief

%s

## Finishing the review

Run this from the task folder, as a command of its own, with the complete findings in place of <findings>. No line of the findings may start with MHEND.

%s <<'MHEND'
<findings>
MHEND
`, strings.TrimSpace(b.Brief), finish)
}

// beginAdvice ends an error of Finish: a reviewer that begins only now has read
// the code already, and the review will count for what's there at begin.
const beginAdvice = "The review will cover the commits as they are when you run that, so review anything that changed since you read the code before you finish"

// openReview reads the state file of the review that the request's Review names.
// It's an error if that isn't the open one.
func (r *run) openReview() (*begunReview, error) {
	var b begunReview
	if _, err := toml.DecodeFile(r.paths.Begin, &b); errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("--out %s: no review is open for it, so nothing was saved. If yours had begun, it's finished already, or another run for this file has replaced it: say so in your reply, and don't run mh agent begin again. If it hadn't, run mh agent begin reviewer first. %s", r.req.Out, beginAdvice)
	} else if err != nil {
		return nil, fmt.Errorf("%s: %w; nothing was saved; run mh agent begin reviewer again. %s", r.paths.Begin, err, beginAdvice)
	}
	if r.req.Review != b.Review {
		return nil, fmt.Errorf("--review %s: another review has begun for %s since, so nothing was saved. If you began it yourself, run the command that your latest mh agent begin printed. Otherwise this review no longer counts: say so in your reply, and don't run mh agent begin again", r.req.Review, r.req.Out)
	}
	return &b, nil
}

// Finish is `mh agent finish`: it saves the findings of the review that Begin
// recorded for the request's Out under the ID in Review, and records it as
// finished. After an error the review is still open, and Finish can be called again.
func Finish(ctx context.Context, l *config.Loaded, req Request, findings io.Reader) (*Outcome, error) {
	r := &run{req: req}
	if _, err := r.open(ctx, l, "mh agent finish", prompt.RoleReviewer); err != nil {
		return nil, err
	}
	b, err := r.openReview()
	if err != nil {
		return nil, err
	}
	text, err := io.ReadAll(findings)
	if err != nil {
		return nil, fmt.Errorf("reading the findings: %w", err)
	}
	if strings.TrimSpace(string(text)) == "" {
		return nil, errors.New("no findings on stdin, so nothing was saved; run the command again with the complete findings on stdin")
	}
	found, ok := Findings(string(text))
	if !ok {
		return nil, errors.New("the findings have no \"## Summary\" line, so nothing was saved; add that section and run the command again with the complete findings")
	}

	o := &Outcome{Role: b.Role, Harness: b.Harness, RunAs: config.RunSubagent, Out: r.out, Summary: Summary(found)}
	before := b.state()
	outBefore := b.OutState
	if same := contentState([]byte(found)); fileState(r.out) == same {
		outBefore = same // an earlier finish wrote it, but couldn't save the record
	}
	r.checkUntouched(o, before, snapshot(ctx, r.taskDir), outBefore)
	// Another review may have begun while this read stdin and the worktrees.
	if _, err := r.openReview(); err != nil {
		return nil, err
	}
	if err := fsx.WriteFileAtomic(r.out, []byte(found), 0o644); err != nil {
		return nil, fmt.Errorf("writing the findings: %w", err)
	}
	finished := time.Now().UTC()
	took := finished.Sub(b.Started)
	rec := &Record{Role: b.Role, RunAs: o.RunAs, Harness: b.Harness, Model: b.Model, Effort: b.Effort, Brief: b.Brief, Out: r.out,
		Started: b.Started, Finished: finished, Duration: took.Round(time.Second).String(), Warnings: o.Warnings, Worktrees: before.heads()}
	// Without its record the review doesn't count at landing, so this isn't just a warning.
	if err := writeRecord(r.paths.Record, rec); err != nil {
		return nil, fmt.Errorf("the findings are in %s, but the review isn't recorded as finished: %w; run the command again", r.out, err)
	}
	r.logEvent(o, events.RunFinished, events.RunFinishedData{Out: r.out, DurationS: int64(took / time.Second), Findings: findingCounts(o.Summary)})
	if err := removeFile(r.paths.Begin); err != nil {
		o.Warnings = append(o.Warnings, "couldn't remove "+filepath.Base(r.paths.Begin)+": "+err.Error())
	}
	return o, nil
}
