// Package fakeagent is `mh internal fake-agent`, a stand-in headless harness
// for tests (design §13.2). It reads the prompt on stdin and answers in agy's
// JSON shape, driven by a JSON script named by $MH_FAKE_SCRIPT.
package fakeagent

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Environment variables the fake agent reads.
const (
	EnvScript = "MH_FAKE_SCRIPT" // path of a Script as JSON
	EnvRecord = "MH_FAKE_RECORD" // where to write the prompt it received
	EnvArgs   = "MH_FAKE_ARGS"   // where to write its arguments, on one line
)

// DefaultSession is the session ID when neither the script nor --session gives one.
const DefaultSession = "fake-session"

// DefaultResponse is a valid findings document with zero counts.
const DefaultResponse = `## Summary
- Findings: 0 high, 0 medium, 0 low
- Design questions: none

## Findings
None.

## Design-level questions
None.
`

// Script controls one run. Every field is optional.
type Script struct {
	Response  *string  `json:"response"`   // nil: DefaultResponse
	Status    *string  `json:"status"`     // nil: "SUCCESS"
	ExitCode  int      `json:"exit_code"`  //
	SessionID string   `json:"session_id"` // "": --session, else DefaultSession
	Delay     string   `json:"delay"`      // a Go duration to sleep before answering
	Touch     []string `json:"touch"`      // files to append a line to, as a tampering reviewer would
	Stderr    string   `json:"stderr"`     // written to stderr
	Stdout    *string  `json:"stdout"`     // printed verbatim instead of the JSON answer
	// Commands run in turn with sh in the working directory, their output going to
	// stderr, as a builder that edits, commits or pushes would. Those that fail don't
	// stop the run. Each one's exit status is added to the response.
	Commands []string `json:"commands"`
	// ChildPIDFile makes it start a long-lived child first and write the
	// child's PID here, so tests can check the whole process group is killed.
	ChildPIDFile string `json:"child_pid_file"`
}

// Run is the fake agent. args are the flags that the fake adapter passes.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("fake-agent", flag.ContinueOnError)
	flags.SetOutput(stderr)
	session := flags.String("session", "", "session to resume")
	flags.String("permissions", "", "only recorded")
	flags.Bool("read-only", false, "only recorded")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "fake-agent: unexpected arguments %q\n", flags.Args())
		return 2
	}
	if p := os.Getenv(EnvArgs); p != "" {
		if err := os.WriteFile(p, []byte(strings.Join(args, " ")+"\n"), 0o644); err != nil {
			fmt.Fprintf(stderr, "fake-agent: %v\n", err)
			return 1
		}
	}
	prompt, err := io.ReadAll(stdin)
	if err != nil {
		fmt.Fprintf(stderr, "fake-agent: reading stdin: %v\n", err)
		return 1
	}
	if p := os.Getenv(EnvRecord); p != "" {
		if err := os.WriteFile(p, prompt, 0o644); err != nil {
			fmt.Fprintf(stderr, "fake-agent: %v\n", err)
			return 1
		}
	}
	var s Script
	if p := os.Getenv(EnvScript); p != "" {
		b, err := os.ReadFile(p)
		if err == nil {
			err = json.Unmarshal(b, &s)
		}
		if err != nil {
			fmt.Fprintf(stderr, "fake-agent: script %s: %v\n", p, err)
			return 1
		}
	}

	if s.ChildPIDFile != "" {
		child := exec.Command("sleep", "600")
		if err := child.Start(); err != nil {
			fmt.Fprintf(stderr, "fake-agent: %v\n", err)
			return 1
		}
		if err := os.WriteFile(s.ChildPIDFile, []byte(strconv.Itoa(child.Process.Pid)), 0o644); err != nil {
			fmt.Fprintf(stderr, "fake-agent: %v\n", err)
			return 1
		}
	}
	if s.Delay != "" {
		d, err := time.ParseDuration(s.Delay)
		if err != nil {
			fmt.Fprintf(stderr, "fake-agent: delay: %v\n", err)
			return 1
		}
		time.Sleep(d)
	}
	for _, p := range s.Touch {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err == nil {
			_, err = fmt.Fprintln(f, "touched by fake-agent")
			f.Close()
		}
		if err != nil {
			fmt.Fprintf(stderr, "fake-agent: touch: %v\n", err)
			return 1
		}
	}
	var statuses strings.Builder
	for _, c := range s.Commands {
		cmd := exec.Command("sh", "-c", c)
		cmd.Stdout, cmd.Stderr = stderr, stderr
		status := "ok"
		if err := cmd.Run(); err != nil {
			status = err.Error()
		}
		fmt.Fprintf(&statuses, "%s: %s\n", c, status)
	}
	fmt.Fprint(stderr, s.Stderr)

	if s.Stdout != nil {
		fmt.Fprint(stdout, *s.Stdout)
		return s.ExitCode
	}
	answer := map[string]any{
		"response":        DefaultResponse,
		"status":          "SUCCESS",
		"conversation_id": DefaultSession,
		"usage":           map[string]int{"input_tokens": len(prompt), "output_tokens": 0},
	}
	if s.Response != nil {
		answer["response"] = *s.Response
	}
	if statuses.Len() > 0 {
		answer["response"] = fmt.Sprintf("%s\n%s", answer["response"], statuses.String())
	}
	if s.Status != nil {
		answer["status"] = *s.Status
	}
	switch {
	case s.SessionID != "":
		answer["conversation_id"] = s.SessionID
	case *session != "":
		answer["conversation_id"] = *session
	}
	if err := json.NewEncoder(stdout).Encode(answer); err != nil {
		return 1
	}
	return s.ExitCode
}
