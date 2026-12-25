package task

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/BurntSushi/toml"
)

// ListArchived returns the archived tasks under tasksDir, the last archived one
// first. Their folder names may have a timestamp added. As with List, an
// unreadable task.toml is recorded in the entry's Err.
func ListArchived(tasksDir string) ([]*Entry, error) {
	entries, err := entriesIn(filepath.Join(tasksDir, ArchivedDir))
	if err != nil {
		return nil, err
	}
	archived := map[*Entry]time.Time{}
	for _, e := range entries {
		path := filepath.Join(e.Dir, MetaDir, ArchiveFileName)
		var f ArchiveFile
		if _, err := toml.DecodeFile(path, &f); err == nil {
			archived[e] = f.Archived
		}
		// Archiving an unmanaged task gives it a .mh/ without a task.toml.
		if _, err := os.Stat(path); err == nil && e.Err != nil && !IsManaged(e.Dir) {
			e.Err = nil
		}
	}
	slices.SortStableFunc(entries, func(a, b *Entry) int {
		return cmp.Or(archived[b].Compare(archived[a]), cmp.Compare(b.Name, a.Name))
	})
	return entries, nil
}
