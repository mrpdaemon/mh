package claudecode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/harness"
)

const settingsFile = ".claude/settings.json"

// Commands that run without a prompt: those that only report, and those with which a
// reviewer that's a subagent begins and finishes a review, which start no other
// program. `mh agent run` isn't one: with --set it could start any program.
// They're allowed at launch, not in settings.json: Claude Code asks whether to
// trust each folder that has allow rules, even below a trusted one.
var allowed = []gates.Command{
	{"mh", "role"},
	{"mh", "task", "status"},
	{"mh", "task", "preview"},
	{"mh", "task", "diff"},
	{"mh", "task", "transcript"},
	{"mh", "agent", "begin"},
	{"mh", "agent", "finish"},
}

// Settings returns the task's settings.json with the gate rules (design M2 §8.2).
func Settings(gatesPushes bool) ([]byte, error) {
	var s struct {
		Permissions struct {
			Ask []string `json:"ask"`
		} `json:"permissions"`
	}
	ask := slices.Concat(gates.Always, gates.Issues, gates.PRs)
	if gatesPushes {
		ask = slices.Concat(ask, gates.Pushes)
	}
	s.Permissions.Ask = rules(ask)
	b, err := json.MarshalIndent(s, "", "  ")
	return append(b, '\n'), err
}

// rules returns the Bash permission rules for cmds, with or without arguments.
// gates.AnyWord is also Claude Code's wildcard, but there it matches any text.
func rules(cmds []gates.Command) []string {
	var rs []string
	for _, c := range cmds {
		rs = append(rs, "Bash("+strings.Join(c, " ")+" *)")
	}
	return rs
}

// settingsCheck is what to do about a task's settings.json. With neither stale
// nor a warning, its content is up to date.
type settingsCheck struct {
	path       string
	stale      bool   // missing, or as mh last wrote it but out of date: mh may write it
	warning    string // why mh must leave the file alone
	unreadable bool   // that's because mh can't read it
}

// checkSettings compares the task's settings.json with want. It writes nothing.
func checkSettings(taskDir string, want []byte) settingsCheck {
	c := settingsCheck{path: filepath.Join(taskDir, filepath.FromSlash(settingsFile))}
	have, readErr := os.ReadFile(c.path)
	missing := errors.Is(readErr, fs.ErrNotExist)
	if missing {
		_, err := os.Lstat(c.path)
		missing = err != nil // else it's a broken symlink, which mh didn't make
	}
	switch {
	case readErr == nil && bytes.Equal(have, want):
	case missing, readErr == nil && harness.LoadGenerated(taskDir).Has(settingsFile, have):
		c.stale = true
	case readErr != nil:
		c.unreadable = true
		c.warning = fmt.Sprintf("mh can't read %s, so it left the file alone, and its gate rules may be missing: %v", c.path, readErr)
	default:
		c.warning = fmt.Sprintf("%s isn't as mh last wrote it, so mh left it alone, and its gate rules may be missing or out of date. "+
			"To get mh's version, move your own settings to settings.local.json in the same folder and delete this file", c.path)
	}
	return c
}

// writeSettings brings the task's settings.json up to date with want, unless
// it's not as mh last wrote it. It then leaves the file alone and returns a warning.
// It also warns if it can't record what it wrote.
func writeSettings(taskDir string, want []byte) (warning string, err error) {
	c := checkSettings(taskDir, want)
	if c.warning != "" {
		return c.warning, nil
	}
	if c.stale {
		if err := os.MkdirAll(filepath.Dir(c.path), 0o755); err != nil {
			return "", err
		}
		if err := fsx.WriteFileAtomic(c.path, want, 0o644); err != nil {
			return "", err
		}
	}
	return harness.RecordGenerated(taskDir, map[string][]byte{settingsFile: want}), nil
}
