package claudecode

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/gates"
	"github.com/mrpdaemon/mh/internal/task"
)

const settingsFile = ".claude/settings.json"

// Read-only commands. `mh agent run` isn't one: with --set it could start any program.
// They're allowed at launch, not in settings.json: Claude Code asks whether to
// trust each folder that has allow rules, even below a trusted one.
var allowed = []gates.Command{
	{"mh", "role"},
	{"mh", "task", "status"},
	{"mh", "task", "preview"},
	{"mh", "task", "diff"},
	{"mh", "task", "transcript"},
}

// Settings returns the task's settings.json with the gate rules (design M2 §8.2).
func Settings(gatesPushes bool) ([]byte, error) {
	var s struct {
		Permissions struct {
			Ask []string `json:"ask"`
		} `json:"permissions"`
	}
	ask := gates.Always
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

// generated is .mh/cache/generated.toml: under [files], the SHA-256 in hex of
// each generated file that could also be the user's own, as mh last wrote it,
// keyed by its slash-separated path relative to the task folder. A file with
// another hash isn't mh's to overwrite (design M2 §8.3).
type generated struct {
	Files map[string]string `toml:"files"`
}

func generatedPath(taskDir string) string {
	return filepath.Join(taskDir, task.MetaDir, "cache", "generated.toml")
}

func hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// settingsCheck is what to do about a task's settings.json. With neither stale
// nor a warning, its content is up to date.
type settingsCheck struct {
	path       string
	stale      bool      // missing, or as mh last wrote it but out of date: mh may write it
	warning    string    // why mh must leave the file alone
	unreadable bool      // that's because mh can't read it
	record     generated // as read, so possibly without the file's current hash
}

// checkSettings compares the task's settings.json with want. It writes nothing.
func checkSettings(taskDir string, want []byte) settingsCheck {
	c := settingsCheck{path: filepath.Join(taskDir, filepath.FromSlash(settingsFile))}
	if _, err := toml.DecodeFile(generatedPath(taskDir), &c.record); err != nil {
		c.record = generated{} // missing or unreadable: nothing is known to be mh's
	}
	have, readErr := os.ReadFile(c.path)
	missing := errors.Is(readErr, fs.ErrNotExist)
	if missing {
		_, err := os.Lstat(c.path)
		missing = err != nil // else it's a broken symlink, which mh didn't make
	}
	switch {
	case readErr == nil && bytes.Equal(have, want):
	case missing, readErr == nil && hash(have) == c.record.Files[settingsFile]:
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
	rec := c.record
	if rec.Files[settingsFile] == hash(want) {
		return "", nil
	}
	if rec.Files == nil {
		rec.Files = map[string]string{}
	}
	rec.Files[settingsFile] = hash(want)
	return "", saveGenerated(taskDir, rec)
}

func saveGenerated(taskDir string, rec generated) error {
	var b bytes.Buffer
	b.WriteString("# SHA-256 of the files mh generated and may overwrite while they're unchanged.\n")
	enc := toml.NewEncoder(&b)
	enc.Indent = ""
	if err := enc.Encode(rec); err != nil {
		return err
	}
	path := generatedPath(taskDir)
	// Not .mh/ itself: a folder that has one counts as a managed task.
	if err := os.Mkdir(filepath.Dir(path), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return fsx.WriteFileAtomic(path, b.Bytes(), 0o644)
}
