package prompt

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/task"
)

// Loaded is the phase whose instructions the coordinator got last, a phase or
// PhaseAll, and the session that got them.
type Loaded struct {
	Phase   string    `toml:"phase"`
	Session string    `toml:"session"`
	At      time.Time `toml:"at"`
}

func loadedPath(taskDir string) string {
	return filepath.Join(taskDir, task.MetaDir, "cache", "prompt.toml")
}

// LoadLoaded returns what SaveLoaded last stored for the task in taskDir, or
// nil when there's none.
func LoadLoaded(taskDir string) (*Loaded, error) {
	path := loadedPath(taskDir)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	l := &Loaded{}
	if _, err := toml.Decode(string(b), l); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return l, nil
}

// SaveLoaded stores l for the next LoadLoaded, with the time in whole seconds.
// It creates .mh/cache/ when needed, but never .mh/: a folder that has one
// counts as a managed task.
func SaveLoaded(taskDir string, l *Loaded) error {
	saved := *l
	saved.At = l.At.UTC().Truncate(time.Second)
	var b bytes.Buffer
	if err := toml.NewEncoder(&b).Encode(saved); err != nil {
		return err
	}
	path := loadedPath(taskDir)
	if err := os.Mkdir(filepath.Dir(path), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return fsx.WriteFileNoSync(path, b.Bytes(), 0o644)
}
