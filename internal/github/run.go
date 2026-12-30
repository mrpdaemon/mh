// Package github asks GitHub about pull requests, through the gh CLI, and keeps
// the last answer in a cache file (design M3 §5).
package github

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/mrpdaemon/mh/internal/gitx"
)

// Runner runs gh with args and returns its stdout, also when gh fails: it prints
// the answer and exits with 1 if part of a query failed.
type Runner func(ctx context.Context, args []string, stdin []byte) (stdout []byte, err error)

var (
	ErrNoGh    = errors.New("gh isn't on PATH")
	ErrTimeout = errors.New("gh didn't finish in time")
)

// Error is a failed gh command.
type Error struct {
	Args     []string
	Stderr   string
	ExitCode int // -1 if gh didn't run or was killed
	Err      error
}

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		msg = e.Err.Error()
	}
	return commandLine(e.Args) + ": " + msg
}

func (e *Error) Unwrap() error { return e.Err }

// Reason is a failed lookup's error in one line.
func Reason(err error) string {
	var failed *Error
	switch {
	case !errors.As(err, &failed):
		line, _, _ := strings.Cut(err.Error(), "\n")
		return line
	case failed.ExitCode == 4: // gh's code for a missing login
		return "gh isn't logged in"
	case strings.Contains(failed.Stderr, "HTTP 401"):
		return "GitHub doesn't accept gh's login"
	}
	line, _, _ := strings.Cut(strings.TrimSpace(failed.Stderr), "\n")
	if line = strings.TrimPrefix(line, "gh: "); line == "" {
		return "gh failed: " + failed.Err.Error()
	}
	return line
}

func commandLine(args []string) string { return strings.Join(append([]string{"gh"}, args...), " ") }

var timeout = 10 * time.Second // a variable for the tests

// Run is the Runner that runs the gh on PATH. It never prompts, and gives up
// after 10 seconds with ErrTimeout.
func Run(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
	if os.Getenv("MH_DEBUG") == "1" {
		fmt.Fprintln(gitx.DebugOut, "+ "+commandLine(args))
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "gh", args...)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1")
	cmd.WaitDelay = 5 * time.Second
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay): // it succeeded, but left a child behind
		return stdout.Bytes(), nil
	case errors.Is(err, exec.ErrNotFound):
		return nil, ErrNoGh
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case runCtx.Err() != nil:
		return nil, ErrTimeout
	}
	code := -1
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	}
	return stdout.Bytes(), &Error{Args: args, Stderr: stderr.String(), ExitCode: code, Err: err}
}
