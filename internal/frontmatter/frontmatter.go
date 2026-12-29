// Package frontmatter reads the YAML front matter at the top of a task's
// progress.md: parsing, validation, warnings and the diff between two versions
// (design M1 §7).
package frontmatter

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	FileName = "progress.md"
	// MaxSize caps the front matter block, delimiters included.
	MaxSize = 64 << 10
)

// State says what Load or Parse found.
type State string

const (
	None    State = "none"    // no progress.md
	Missing State = "missing" // no front matter in it
	Invalid State = "invalid"
	OK      State = "ok"
)

// Phases.
const (
	PhaseOutline          = "outline"
	PhaseDesign           = "design"
	PhaseAwaitingApproval = "awaiting-approval"
	PhaseImplementing     = "implementing"
	PhaseDelivering       = "delivering"
	PhaseRollout          = "rollout"
	PhaseDone             = "done"
)

// Step statuses.
const (
	StatusTodo         = "todo"
	StatusImplementing = "implementing"
	StatusInReview     = "in-review"
	StatusFixing       = "fixing"
	StatusDone         = "done"
)

// Waiting kinds.
const (
	WaitingApproval = "approval"
	WaitingDecision = "decision"
	WaitingQuestion = "question"
)

// FrontMatter is a valid block's content. Parse never leaves Steps or a step's
// Needs nil, so they encode as [].
type FrontMatter struct {
	Phase    string   `json:"phase"`
	Approved string   `json:"approved"` // YYYY-MM-DD, or "" until approved
	Steps    []Step   `json:"steps"`
	Waiting  *Waiting `json:"waiting"`
	Next     string   `json:"next"`
}

type Step struct {
	ID       int    `json:"id"`
	Title    string `json:"title"`
	Worktree string `json:"worktree"`
	Status   string `json:"status"`
	Needs    []int  `json:"needs"`
}

// Active reports whether the step is being worked on.
func (s Step) Active() bool {
	return s.Status == StatusImplementing || s.Status == StatusInReview || s.Status == StatusFixing
}

// Waiting is what the task needs from the user.
type Waiting struct {
	Kind    string `json:"kind"`
	Summary string `json:"summary"`
}

// Problem is an error or warning, worded for the agent that wrote the file.
// Line is the line in progress.md, or 0 for a problem with the block as a
// whole, whose Message then reads on from "progress.md front matter".
type Problem struct {
	Line    int
	Message string
}

func (p Problem) String() string {
	if p.Line == 0 {
		return FileName + " front matter " + p.Message
	}
	return fmt.Sprintf("%s front matter, line %d: %s", FileName, p.Line, p.Message)
}

type Result struct {
	State       State
	FrontMatter *FrontMatter // set only when State is OK
	Errors      []Problem    // in line order
	lines       lines
}

// lines are the positions Warnings reports.
type lines struct {
	waiting int
	steps   []stepLines // parallel to FrontMatter.Steps
}

type stepLines struct{ worktree, status int }

// Load parses the front matter of the task in taskDir. It fails only when
// progress.md exists but can't be read.
func Load(taskDir string) (*Result, error) {
	f, err := os.Open(filepath.Join(taskDir, FileName))
	if errors.Is(err, fs.ErrNotExist) {
		return &Result{State: None}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxSize+1))
	if err != nil {
		return nil, err
	}
	return Parse(b), nil
}

// Parse parses the front matter at the top of b, the content of progress.md.
func Parse(b []byte) *Result {
	block, failure := findBlock(b)
	if failure != nil {
		return failure
	}
	return parseBlock(block)
}

// findBlock returns the block from its opening "---" up to its closing one, so
// that line numbers in it are the file's.
func findBlock(b []byte) (block []byte, failure *Result) {
	truncated := len(b) > MaxSize
	if truncated {
		b = b[:MaxSize+1]
	}
	b = bytes.TrimPrefix(b, []byte("\ufeff"))
	for start := 0; start < len(b); {
		line, _, complete := bytes.Cut(b[start:], []byte("\n"))
		// A line cut off by the size limit may only look like a delimiter.
		delimiter := string(bytes.TrimRight(line, " \t\r")) == "---" && (complete || !truncated)
		switch {
		case start == 0 && !delimiter:
			return nil, &Result{State: Missing}
		case start > 0 && delimiter:
			return b[:start], nil
		}
		start += len(line) + 1
	}
	if len(b) == 0 {
		return nil, &Result{State: Missing}
	}
	message := "has no closing `---` line"
	if truncated {
		message = fmt.Sprintf("is larger than %d KB", MaxSize>>10)
	}
	return nil, &Result{State: Invalid, Errors: []Problem{{Message: message}}}
}

// Warnings returns the problems that don't make the front matter invalid.
// worktrees are the folder names of the task's worktrees.
func (r *Result) Warnings(worktrees []string) []Problem {
	if r.State != OK {
		return nil
	}
	fm := r.FrontMatter
	var ps problems
	for i, s := range fm.Steps {
		at := r.lines.steps[i]
		if s.Status != StatusTodo {
			if s.Worktree == "" {
				ps.add(at.worktree, "step %d is %s but has no worktree", s.ID, s.Status)
			} else if s.Active() && !slices.Contains(worktrees, s.Worktree) { // a done step's may have left the task
				ps.add(at.worktree, "step %d's worktree %q isn't one of the task's worktrees", s.ID, s.Worktree)
			}
		}
		if s.Active() && fm.Phase != PhaseImplementing && fm.Phase != PhaseDelivering {
			ps.add(at.status, "step %d is %s while the phase is %s", s.ID, s.Status, fm.Phase)
		}
	}
	if fm.Phase == PhaseDone && fm.Waiting != nil {
		ps.add(r.lines.waiting, "the phase is done but `waiting` is still set")
	}
	return ps.sorted()
}

type problems []Problem

func (ps *problems) add(line int, format string, args ...any) {
	*ps = append(*ps, Problem{Line: line, Message: fmt.Sprintf(format, args...)})
}

func (ps problems) sorted() []Problem {
	slices.SortStableFunc(ps, func(a, b Problem) int { return a.Line - b.Line })
	return ps
}

func list(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	last := len(words) - 1
	return strings.Join(words[:last], ", ") + " and " + words[last]
}
