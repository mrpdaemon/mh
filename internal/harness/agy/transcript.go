package agy

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/transcript"
)

// transcriptName isn't agy's transcript.jsonl next to it, which shortens long
// texts and encodes tool arguments twice.
const transcriptName = "transcript_full.jsonl"

// FindTranscript needs an id or a recorded conversation: agy keeps those of
// all folders together, so there's nowhere to search for the task's.
func (Harness) FindTranscript(_, id string, earlier []harness.Conversation, _ ...string) (*harness.Conversation, error) {
	if id == "" {
		c, err := firstReplied(earlier)
		if err == nil && c == nil {
			err = errors.New("no record of an earlier agy conversation in this task; mh task transcript --session <id> reads one by its ID")
		}
		return c, err
	}
	c := harness.Conversation{ID: id}
	for _, e := range earlier {
		if e.ID == id {
			c = e
		}
	}
	path, err := transcriptFile(c)
	if err != nil {
		return nil, err
	}
	if path == "" {
		dir, err := logDir(id)
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("no agy conversation %s: there's no %s in %s", id, transcriptName, dir)
	}
	c.Transcript = path
	return &c, nil
}

// firstReplied returns the first conversation in which the model has replied, with the file to read, or nil.
func firstReplied(conversations []harness.Conversation) (*harness.Conversation, error) {
	for _, c := range conversations {
		path, err := transcriptFile(c)
		if err != nil {
			return nil, err
		}
		if path == "" {
			continue
		}
		ok, err := replied(path)
		if err != nil {
			return nil, err
		}
		if ok {
			return &harness.Conversation{ID: c.ID, Transcript: path}, nil
		}
	}
	return nil, nil
}

// transcriptFile returns c's transcript, where it was recorded or else in agy's folder, or "" if there's none.
func transcriptFile(c harness.Conversation) (string, error) {
	dir, err := logDir(c.ID)
	if err != nil {
		return "", err
	}
	dirs := []string{dir}
	if c.Transcript != "" {
		dirs = []string{filepath.Dir(c.Transcript), dir}
	}
	for _, d := range dirs {
		p := filepath.Join(d, transcriptName)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p, nil
		}
	}
	return "", nil
}

func logDir(id string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".gemini", "antigravity-cli", "brain", id, ".system_generated", "logs"), nil
}

func replied(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	found := false
	_, err = transcript.EachRecord(f, func(r *record) bool {
		found = r.Type == typeReply
		return !found
	})
	return found, err
}

const typeReply = "PLANNER_RESPONSE"

// record is the part of a transcript line that's read. The format is undocumented; these are the shapes agy 1.6 writes.
type record struct {
	Type      string `json:"type"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
	Content   string `json:"content"`
	ExitCode  *int   `json:"exit_code"`
	ToolCalls []call `json:"tool_calls"`
}

type call struct {
	Name string `json:"name"`
	Args struct {
		Role        string `json:"Role"`
		Prompt      string `json:"Prompt"`
		Recipient   string `json:"Recipient"`
		Message     string `json:"Message"`
		CommandLine string `json:"CommandLine"`
	} `json:"args"`
}

// Condense reads a transcript and keeps what a later session needs to know.
func (Harness) Condense(r io.Reader) (*transcript.Transcript, error) {
	c := condenser{tasks: map[string]int{}}
	malformed, err := transcript.EachRecord(r, func(rec *record) bool {
		c.add(rec)
		return true
	})
	if err != nil {
		return nil, err
	}
	c.t.Malformed = malformed
	return &c.t, nil
}

const (
	noRun          = -1
	statusCanceled = "canceled"
)

type condenser struct {
	t transcript.Transcript
	// calls has the last reply's calls that have no result yet: the entry of an
	// `mh agent run`, or noRun. Results don't name their call, but come in order.
	calls []int
	tasks map[string]int // background task ID of an `mh agent run` to its entry
}

func (c *condenser) add(r *record) {
	c.t.SetTime(r.CreatedAt)
	switch r.Type {
	case "USER_INPUT":
		// What follows the request is agy's: the time, the files and skills it names, changed settings.
		_, text, _ := strings.Cut(r.Content, "<USER_REQUEST>")
		text, _, _ = strings.Cut(text, "</USER_REQUEST>")
		c.t.Add(transcript.Entry{Kind: transcript.KindPrompt, Text: text})
	case typeReply:
		c.t.Add(transcript.Entry{Kind: transcript.KindAssistant, Text: r.Content})
		c.calls = nil
		for _, call := range r.ToolCalls {
			c.calls = append(c.calls, c.call(call))
		}
	case "GENERIC":
		if len(c.calls) > 0 {
			i := c.calls[0]
			c.calls = c.calls[1:]
			if i != noRun {
				c.result(i, r)
			}
		}
	case "SYSTEM_MESSAGE":
		c.message(r.Content)
	case "CHECKPOINT":
		c.t.Add(transcript.Entry{Kind: transcript.KindMarker, Text: "context compacted"})
	}
}

// call returns the entry of an `mh agent run`, or noRun.
func (c *condenser) call(call call) int {
	switch a := call.Args; call.Name {
	case "invoke_subagent":
		c.t.AddDispatch(a.Role, a.Prompt)
	case "send_message":
		c.t.Add(transcript.Entry{Kind: transcript.KindMessage, To: transcript.OneLine(a.Recipient), Text: a.Message})
	case "run_command":
		if i, ok := c.t.AddAgentRun(a.CommandLine); ok {
			return i
		}
	}
	return noRun
}

var (
	taskRE = regexp.MustCompile(`(?m)^Tool is running as a background task with task id: (\S+)$`)
	// endedRE has the task ID, how it ended, and the exit code, if the message gives one. Later lines are the command's output.
	endedRE = regexp.MustCompile(`^\[Message\] .*?\bsender=(\S+) .*?\bcontent=Task id "[^"]*" (finished|was canceled) with result:\n` +
		`(?:Duration: .*\n)?(?:Command exited with code (-?\d+)\.)?`)
)

func (c *condenser) result(i int, r *record) {
	status := "unknown"
	switch {
	case r.Status == "RUNNING":
		status = "running"
		if m := taskRE.FindStringSubmatch(r.Content); m != nil {
			c.tasks[m[1]] = i
		}
	case r.Status == "CANCELED":
		status = statusCanceled
	case r.ExitCode != nil:
		status = "exit " + strconv.Itoa(*r.ExitCode)
	case r.Status == "ERROR":
		status = "failed"
	}
	c.t.Entries[i].Status = status
}

// message sets the status of the background `mh agent run` that a system message says has ended, if any.
func (c *condenser) message(content string) {
	_, content, _ = strings.Cut(content, "<SYSTEM_MESSAGE>\n")
	m := endedRE.FindStringSubmatch(content)
	if m == nil {
		return
	}
	i, ok := c.tasks[m[1]]
	if !ok {
		return
	}
	status := "unknown"
	switch {
	case m[2] != "finished":
		status = statusCanceled
	case m[3] != "":
		status = "exit " + m[3]
	}
	c.t.Entries[i].Status = status
}
