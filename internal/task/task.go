// Package task models mh tasks: a folder under tasks_dir holding one git
// worktree per repo, plus .mh/task.toml for managed tasks (design §9).
package task

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// SchemaVersion is the task.toml schema this mh writes.
const SchemaVersion = 1

// Names of mh's files inside a task folder.
const (
	MetaDir     = ".mh"
	FileName    = "task.toml"
	ArchivedDir = ".archived-tasks"
)

// File is the content of .mh/task.toml (design §9.1).
type File struct {
	Schema    int        `toml:"schema"`
	Name      string     `toml:"name"`
	FullName  string     `toml:"full_name"`
	Project   string     `toml:"project"`
	Created   time.Time  `toml:"created"`
	Playbook  string     `toml:"playbook"`
	Issues    []string   `toml:"issues"`
	Source    string     `toml:"source"`
	Worktrees []Worktree `toml:"worktrees"`
}

// Worktree is one recorded worktree of a task.
type Worktree struct {
	Dir     string    `toml:"dir"` // relative to the task folder
	Repo    string    `toml:"repo"`
	Branch  string    `toml:"branch"`
	Base    string    `toml:"base"`
	BaseSHA string    `toml:"base_sha"`
	Created time.Time `toml:"created"`
}

// FilePath returns the path of task.toml in taskDir.
func FilePath(taskDir string) string { return filepath.Join(taskDir, MetaDir, FileName) }

// IsManaged reports whether taskDir has a readable-looking .mh/task.toml.
// Entry.Managed is broader: any task folder with .mh/, even if task.toml is
// missing or broken.
func IsManaged(taskDir string) bool {
	fi, err := os.Stat(FilePath(taskDir))
	return err == nil && fi.Mode().IsRegular()
}

// Load reads taskDir's task.toml. It refuses schemas newer than this mh knows.
func Load(taskDir string) (*File, error) {
	path := FilePath(taskDir)
	var f File
	if _, err := toml.DecodeFile(path, &f); err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	if f.Schema > SchemaVersion {
		return nil, fmt.Errorf("%s has schema %d; this mh only knows schema %d, so upgrade mh", path, f.Schema, SchemaVersion)
	}
	if f.FullName == "" {
		f.FullName = f.Name
	}
	return &f, nil
}

// Containing returns the task folder that contains dir: the direct child of
// tasksDir that is dir or one of its ancestors, compared after resolving
// symlinks. Archived and other dot folders don't count.
func Containing(tasksDir, dir string) (string, bool, error) {
	root, err := realPath(tasksDir)
	if err != nil {
		return "", false, err
	}
	d, err := realPath(dir)
	if err != nil {
		return "", false, err
	}
	rel, err := filepath.Rel(root, d)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false, nil
	}
	first, _, _ := strings.Cut(rel, string(filepath.Separator))
	if strings.HasPrefix(first, ".") {
		return "", false, nil
	}
	return filepath.Join(root, first), true, nil
}

// realPath makes path absolute and resolves symlinks. A missing path is only
// cleaned, so lookups under a tasks_dir that doesn't exist yet find nothing.
func realPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return abs, nil
	}
	return real, err
}
