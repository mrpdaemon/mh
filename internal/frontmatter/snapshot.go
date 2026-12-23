package frontmatter

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/mrpdaemon/mh/internal/fsx"
)

func snapshotPath(taskDir string) string {
	return filepath.Join(taskDir, ".mh", "cache", "frontmatter.json")
}

// LoadSnapshot returns the front matter last saved for the task in taskDir, or
// nil when there's none. Callers can go on with nil after an error too: the
// next Diff then starts from empty front matter.
func LoadSnapshot(taskDir string) (*FrontMatter, error) {
	path := snapshotPath(taskDir)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var fm *FrontMatter
	if err := json.Unmarshal(b, &fm); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return fm, nil
}

// SaveSnapshot stores fm for the next LoadSnapshot. It creates .mh/cache/ when
// needed, but never .mh/: a folder that has one counts as a managed task.
func SaveSnapshot(taskDir string, fm *FrontMatter) error {
	b, err := json.MarshalIndent(fm, "", "  ")
	if err != nil {
		return err
	}
	path := snapshotPath(taskDir)
	if err := os.Mkdir(filepath.Dir(path), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return fsx.WriteFileNoSync(path, append(b, '\n'), 0o644)
}
