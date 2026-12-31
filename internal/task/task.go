// Package task models mh tasks: a folder under tasks_dir holding one git
// worktree per repo, plus .mh/task.toml for managed tasks (design §9).
package task

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/config"
)

// SchemaVersion is the task.toml schema this mh writes.
const SchemaVersion = 4

// Names of mh's files inside a task folder.
const (
	MetaDir     = ".mh"
	FileName    = "task.toml"
	ArchivedDir = ".archived-tasks"
)

// File is the content of .mh/task.toml (design §9.1; harnesses design §6.1).
type File struct {
	Schema   int       `toml:"schema"`
	Profile  string    `toml:"profile"`
	Name     string    `toml:"name"`
	FullName string    `toml:"full_name"`
	Project  string    `toml:"project"`
	Created  time.Time `toml:"created"`
	Playbook string    `toml:"playbook"`
	Issues   []string  `toml:"issues"`
	Source   string    `toml:"source"`
	// Tracker names the tracker chosen for this task; see TrackerOf.
	Tracker string `toml:"tracker,omitempty"`
	// DefaultProfile is nil for a task that follows the config's own.
	DefaultProfile *DefaultProfile `toml:"default_profile"`
	// Roles always has the coordinator's harness.
	Roles     config.RoleOverrides `toml:"roles"`
	Worktrees []Worktree           `toml:"worktrees"`
	Branches  []Branch             `toml:"branches,omitempty"`
}

// DefaultProfile is a copy of the config's default profile, from when the task was
// created or last given a profile. Roles always has the coordinator's harness.
type DefaultProfile struct {
	Name  string               `toml:"name" json:"name"`
	Roles config.RoleOverrides `toml:"roles" json:"roles"`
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

// Branch is a recorded branch of a task that has no worktree of its own: it takes turns
// with others in the repo's main one (design M3 §6.2).
type Branch struct {
	Repo    string    `toml:"repo"`
	Branch  string    `toml:"branch"`
	Base    string    `toml:"base"`
	BaseSHA string    `toml:"base_sha"`
	Created time.Time `toml:"created"`
}

// Extra reports whether w is an additional worktree of its repo, such as a step's,
// rather than the task's main one. A record that doesn't name a folder in the task,
// as after an edit by hand, isn't one.
func (w Worktree) Extra() bool { return isFolderName(w.Dir) && w.Dir != w.Repo }

// FilePath returns the path of task.toml in taskDir.
func FilePath(taskDir string) string { return filepath.Join(taskDir, MetaDir, FileName) }

// IsManaged reports whether taskDir has a readable-looking .mh/task.toml.
// Entry.Managed is broader: any task folder with .mh/, even if task.toml is
// missing or broken.
func IsManaged(taskDir string) bool {
	fi, err := os.Stat(FilePath(taskDir))
	return err == nil && fi.Mode().IsRegular()
}

// Load reads taskDir's task.toml. It refuses schemas newer than this mh knows,
// and reads schema 1, from before harnesses were recorded, as claude-code.
func Load(taskDir string) (*File, error) {
	path := FilePath(taskDir)
	var f File
	if _, err := toml.DecodeFile(path, &f); err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	if f.Schema < 3 {
		f.DefaultProfile = nil
	}
	if f.Schema < 4 {
		f.Branches = nil
	}
	switch {
	case f.Schema > SchemaVersion:
		return nil, fmt.Errorf("%s has schema %d; this mh only knows schemas up to %d, so upgrade mh", path, f.Schema, SchemaVersion)
	case f.Schema < 2:
		f.Profile, f.Roles = "", config.RoleOverrides{"coordinator": {"harness": config.HarnessClaudeCode}}
	default:
		if err := f.Roles.Check(); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if f.Roles["coordinator"]["harness"] == "" {
			return nil, fmt.Errorf("%s: roles.coordinator.harness must be set", path)
		}
		if d := f.DefaultProfile; d != nil {
			if err := d.Roles.Check(); err != nil {
				return nil, fmt.Errorf("%s: default_profile.%w", path, err)
			}
			if d.Roles["coordinator"]["harness"] == "" {
				return nil, fmt.Errorf("%s: default_profile.roles.coordinator.harness must be set", path)
			}
		}
	}
	if f.FullName == "" {
		f.FullName = f.Name
	}
	return &f, nil
}

// Base returns the config that the roles f records go on top of: l with f's copy of
// the default profile, or l itself without one. Its result isn't validated, as with
// WithDefaultProfile.
func Base(l *config.Loaded, taskDir string, f *File) *config.Loaded {
	if f.DefaultProfile == nil {
		return l
	}
	// Not "profile …", which says that a value is from the config's profiles.
	return l.WithDefaultProfile("task "+f.nameIn(taskDir)+", from profile "+f.DefaultProfile.Name, f.DefaultProfile.Roles)
}

// Config returns l with what f records about roles (harnesses design §6.2), where f
// is taskDir's task.toml. Like config.Load, it returns the config along with
// validation errors.
func Config(ctx context.Context, l *config.Loaded, taskDir string, f *File) (*config.Loaded, error) {
	t, err := Base(l, taskDir, f).WithTask(ctx, f.nameIn(taskDir), f.Roles)
	if err != nil {
		err = fmt.Errorf("invalid config with the roles in %s:\n%w", FilePath(taskDir), err)
	}
	return t, err
}

// nameIn is the full name of the task in taskDir, for messages.
func (f *File) nameIn(taskDir string) string {
	if f.FullName == "" {
		return filepath.Base(taskDir)
	}
	return f.FullName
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
