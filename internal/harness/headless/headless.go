// Package headless runs declarative headless harness adapters (design §13.1):
// it expands the adapter's argv, hands over the prompt, runs the command in
// its own process group with a timeout, and parses what it prints.
package headless

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/runner"
)

// Prompt delivery modes.
const (
	ViaArg   = "arg"
	ViaStdin = "stdin"
	ViaFile  = "file"
)

// DefaultKillGrace is how long the process group gets between SIGTERM and SIGKILL.
const DefaultKillGrace = 10 * time.Second

// Cancelled is the failure of a run that its context ended.
const Cancelled = "cancelled"

// DebugOut receives the expanded command line when MH_DEBUG=1.
var DebugOut io.Writer = os.Stderr

// Invocation is one run of an adapter.
type Invocation struct {
	Prompt                 string
	Model, Effort, Session string // empty values drop the groups that use them
	Access                 string // the value of permissions; empty drops @access
	ReadOnly               bool   // fills @read_only
	PromptFile             string // where file mode writes the prompt
	MH                     string // {mh}; defaults to the running executable
	Dir                    string
	UnsetEnv               []string // names removed from the inherited environment
	Env                    []string // added after that
	Timeout                time.Duration
	KillGrace              time.Duration // defaults to DefaultKillGrace
	Stdout, Stderr         io.Writer     // copies of the output, e.g. the run's .json and .log files; written concurrently, so not one shared writer
}

// Result is what a run produced. Output is nil when the output couldn't be
// parsed; ParseErr says why. A failed copy to Invocation.Stdout or Stderr is
// in WriteErr; the output in Stdout is complete regardless.
type Result struct {
	Argv      []string
	ExitCode  int // -1 when killed by a signal
	TimedOut  bool
	Timeout   time.Duration
	Cancelled bool // the context ended the run
	Duration  time.Duration
	Stdout    []byte
	Output    *Output
	ParseErr  error
	WriteErr  error
	Limit     *Limit // set if the run failed because the harness is out of usage
}

// Limit is a usage limit that a run ran into.
type Limit struct {
	Reset time.Time // UTC, in whole seconds; zero if unknown
}

// Output is the parsed harness output.
type Output struct {
	Response, Session, Status string
	Error                     string // the harness's error message, which words a failure and tells a limit
	StatusOK                  bool   // status is one of output.success, or no success list applies
	Usage                     []byte // raw JSON, or nil
	Text                      bool   // Response is all of stdout, not a field of a JSON result
}

// Failure returns why the run failed (design §13.3), or "" if it succeeded.
func (r *Result) Failure() string {
	switch {
	case r.Cancelled:
		return Cancelled
	case r.TimedOut:
		return "timed out after " + r.Timeout.String()
	case r.ExitCode != 0:
		reason := fmt.Sprintf("exit status %d", r.ExitCode)
		if m := r.message(); m != "" {
			reason += ": " + m
		}
		return reason
	case r.ParseErr != nil:
		return "unparseable output: " + r.ParseErr.Error()
	case !r.Output.StatusOK:
		return fmt.Sprintf("status %q", r.Output.Status)
	case strings.TrimSpace(r.Output.Response) == "":
		return "empty response"
	}
	return ""
}

// maxMessage is the most characters of the harness's message a failure shows.
const maxMessage = 200

// message returns the first non-blank line of a JSON result's error, or else of
// its response, which says why a failed run failed. Text output gives "": its
// first line may be part of a normal answer.
func (r *Result) message() string {
	if r.Output == nil || r.Output.Text {
		return ""
	}
	text := cmp.Or(strings.TrimSpace(r.Output.Error), strings.TrimSpace(r.Output.Response))
	line, _, _ := strings.Cut(text, "\n")
	line = strings.TrimSpace(line)
	if c := []rune(line); len(c) > maxMessage {
		line = string(c[:maxMessage-1]) + "…"
	}
	return line
}

var placeholder = regexp.MustCompile(`\{([a-z_]+)\}`)

// Expand renders the adapter's argv. "@name" becomes the group's arguments
// when every placeholder in them is non-empty, and nothing otherwise. @access
// becomes those for access, and @read_only the read-only ones if readOnly is set.
// Without a value for a placeholder, these two are an error: dropping them would
// change what the harness may do. Substitution is one pass, so values are never
// expanded again.
func Expand(h *config.Headless, access string, readOnly bool, vars map[string]string) ([]string, error) {
	sub := func(s string) string {
		return placeholder.ReplaceAllStringFunc(s, func(m string) string {
			if v, ok := vars[m[1:len(m)-1]]; ok {
				return v
			}
			return m
		})
	}
	if access != "" && !h.Offers(access) {
		return nil, fmt.Errorf("the adapter doesn't offer %q permissions", access)
	}
	var argv []string
	for _, a := range h.Argv {
		name, isGroup := strings.CutPrefix(a, "@")
		if !isGroup {
			argv = append(argv, sub(a))
			continue
		}
		if name == config.ArgAccess && access == "" || name == config.ArgReadOnly && !readOnly {
			continue
		}
		group, ok := h.Group(name, access)
		if !ok {
			return nil, fmt.Errorf("argv uses undefined group %s", a)
		}
		complete := true
		for _, g := range group {
			for _, m := range placeholder.FindAllStringSubmatch(g, -1) {
				if vars[m[1]] == "" {
					if name == config.ArgAccess || name == config.ArgReadOnly {
						return nil, fmt.Errorf("%s needs a value for %s", a, m[0])
					}
					complete = false
				}
			}
		}
		if complete {
			for _, g := range group {
				argv = append(argv, sub(g))
			}
		}
	}
	if len(argv) == 0 || argv[0] == "" {
		return nil, errors.New("argv is empty")
	}
	return argv, nil
}

// Run executes the adapter once. It returns an error only when the command
// couldn't be set up or started; everything about the run itself, including
// a timeout or cancellation, is in Result.
func Run(ctx context.Context, h *config.Headless, inv Invocation) (*Result, error) {
	vars := map[string]string{
		"model": inv.Model, "effort": inv.Effort, "session": inv.Session,
		"mh": inv.MH, "prompt_file": inv.PromptFile,
	}
	if vars["mh"] == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		vars["mh"] = exe
	}
	switch h.PromptVia {
	case ViaArg:
		if h.MaxArgBytes > 0 && len(inv.Prompt) > h.MaxArgBytes {
			return nil, fmt.Errorf("the prompt is %d bytes, more than the %d this harness takes as an argument (max_arg_bytes)", len(inv.Prompt), h.MaxArgBytes)
		}
		vars["prompt"] = inv.Prompt
	case ViaFile:
		if inv.PromptFile == "" {
			return nil, errors.New("file prompt mode needs a prompt file path")
		}
		if err := fsx.WriteFileAtomic(inv.PromptFile, []byte(inv.Prompt), 0o600); err != nil {
			return nil, err
		}
	case ViaStdin:
	default:
		return nil, fmt.Errorf("unknown prompt_via %q", h.PromptVia)
	}
	argv, err := Expand(h, inv.Access, inv.ReadOnly, vars)
	if err != nil {
		return nil, err
	}
	if os.Getenv("MH_DEBUG") == "1" {
		fmt.Fprintln(DebugOut, "+ "+debugLine(argv, inv.Prompt))
	}
	grace := inv.KillGrace
	if grace <= 0 {
		grace = DefaultKillGrace
	}

	// Our own pipes, so the harness's exit is seen apart from its output,
	// which grandchildren may hold open.
	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		return nil, err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = inv.Dir
	cmd.Env = append(runner.Unset(os.Environ(), inv.UnsetEnv), inv.Env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout, cmd.Stderr = outW, errW
	if h.PromptVia == ViaStdin {
		cmd.Stdin = strings.NewReader(inv.Prompt)
	}
	cmd.WaitDelay = grace // bounds the stdin copy if the harness never reads it

	if err := ctx.Err(); err != nil {
		outR.Close()
		outW.Close()
		errR.Close()
		errW.Close()
		return nil, err
	}
	start := time.Now()
	err = cmd.Start()
	outW.Close()
	errW.Close()
	if err != nil {
		outR.Close()
		errR.Close()
		return nil, fmt.Errorf("starting %s: %w", argv[0], err)
	}
	res := &Result{Argv: argv, Timeout: inv.Timeout}
	var stdout bytes.Buffer
	copies := &copier{}
	copies.run(outR, &stdout, inv.Stdout)
	copies.run(errR, nil, inv.Stderr)

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var timeout <-chan time.Time
	if inv.Timeout > 0 {
		t := time.NewTimer(inv.Timeout)
		defer t.Stop()
		timeout = t.C
	}
	g := &group{pgid: cmd.Process.Pid, grace: grace}
	var waitErr error
	select {
	case waitErr = <-done:
	case <-timeout:
		res.TimedOut = true
		g.terminate()
	case <-ctx.Done():
		res.Cancelled = true
		g.terminate()
	}
	if g.termSent {
		select {
		case waitErr = <-done:
		case <-time.After(time.Until(g.deadline)):
			g.kill()
			waitErr = <-done
		}
	}
	ended := time.Now()
	// The harness is gone; clear out whatever it left in its group.
	g.sweep()
	res.Duration = time.Since(start)
	res.ExitCode = cmd.ProcessState.ExitCode()

	copies.wait(grace, outR, errR)
	res.Stdout = stdout.Bytes()
	res.WriteErr = copies.err
	var ee *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &ee) && !errors.Is(waitErr, exec.ErrWaitDelay) {
		return nil, waitErr
	}
	res.Output, res.ParseErr = Parse(h.Output, res.Stdout)
	if !res.Cancelled && !res.TimedOut && res.Failure() != "" {
		res.Limit = parseLimit(h.Output.Limit, res.Output, ended)
	}
	return res, nil
}

// group is the harness's process group.
type group struct {
	pgid     int
	grace    time.Duration
	termSent bool
	deadline time.Time // when SIGKILL follows SIGTERM
}

func (g *group) terminate() {
	if !g.termSent {
		g.termSent = true
		g.deadline = time.Now().Add(g.grace)
		_ = syscall.Kill(-g.pgid, syscall.SIGTERM)
	}
}

func (g *group) kill() { _ = syscall.Kill(-g.pgid, syscall.SIGKILL) }

// alive counts zombies, so where nothing reaps orphans a sweep waits out the grace period.
func (g *group) alive() bool { return syscall.Kill(-g.pgid, 0) == nil }

// sweep terminates processes left in the group, then kills any that are
// still there when the grace period ends.
func (g *group) sweep() {
	if !g.alive() {
		return
	}
	g.terminate()
	for g.alive() && time.Now().Before(g.deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if g.alive() {
		g.kill()
	}
}

// copier copies the harness's output pipes. A failed copy to an extra
// writer is recorded and that writer dropped, so the harness never blocks
// on a full pipe.
type copier struct {
	wg  sync.WaitGroup
	mu  sync.Mutex
	err error
}

func (c *copier) run(r io.Reader, buf *bytes.Buffer, extra io.Writer) {
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		b := make([]byte, 32*1024)
		for {
			n, err := r.Read(b)
			if n > 0 {
				if buf != nil {
					buf.Write(b[:n])
				}
				if extra != nil {
					if _, werr := extra.Write(b[:n]); werr != nil {
						c.mu.Lock()
						if c.err == nil {
							c.err = werr
						}
						c.mu.Unlock()
						extra = nil
					}
				}
			}
			if err != nil {
				return
			}
		}
	}()
}

// wait waits for the copies to reach EOF, closing the pipes after grace in
// case a process outside the group still holds them.
func (c *copier) wait(grace time.Duration, pipes ...*os.File) {
	finished := make(chan struct{})
	go func() { c.wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(grace):
		for _, p := range pipes {
			p.Close()
		}
		<-finished
	}
	for _, p := range pipes {
		p.Close()
	}
}

// debugLine shell-quotes argv for MH_DEBUG, eliding a long inline prompt.
func debugLine(argv []string, prompt string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		if len(prompt) > 80 && strings.Contains(a, prompt) {
			a = strings.ReplaceAll(a, prompt, fmt.Sprintf("<prompt, %d bytes>", len(prompt)))
		}
		parts[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(parts, " ")
}
