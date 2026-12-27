package harness

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/BurntSushi/toml"

	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/task"
)

// Generated is .mh/cache/generated.toml: under [files], the SHA-256 in hex of
// each generated file, as mh last wrote it, keyed by its slash-separated path
// relative to the task folder. A file with another hash may be the user's own
// (design M2 §8.3).
type Generated struct {
	Files map[string]string `toml:"files"`
}

func generatedPath(taskDir string) string {
	return filepath.Join(taskDir, task.MetaDir, "cache", "generated.toml")
}

func hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// LoadGenerated reads the task's record. If it's missing or unreadable, nothing
// is known to be mh's.
func LoadGenerated(taskDir string) Generated {
	var g Generated
	if _, err := toml.DecodeFile(generatedPath(taskDir), &g); err != nil {
		return Generated{}
	}
	return g
}

// Has reports whether content is what mh last wrote to rel.
func (g Generated) Has(rel string, content []byte) bool {
	return g.Files[filepath.ToSlash(rel)] == hash(content)
}

func (g Generated) save(taskDir string) error {
	var b bytes.Buffer
	b.WriteString("# SHA-256 of the files mh generated, to tell whether they've changed since.\n")
	enc := toml.NewEncoder(&b)
	enc.Indent = ""
	if err := enc.Encode(g); err != nil {
		return err
	}
	path := generatedPath(taskDir)
	// Not .mh/ itself: a folder that has one counts as a managed task.
	if err := os.Mkdir(filepath.Dir(path), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return fsx.WriteFileAtomic(path, b.Bytes(), 0o644)
}

// RecordGenerated records files, keyed by path relative to the task folder, as
// written by mh. A failure is only a warning, since the files themselves are there.
func RecordGenerated(taskDir string, files map[string][]byte) (warning string) {
	g := LoadGenerated(taskDir)
	changed := false
	for rel, content := range files {
		if g.Has(rel, content) {
			continue
		}
		if g.Files == nil {
			g.Files = map[string]string{}
		}
		g.Files[filepath.ToSlash(rel)] = hash(content)
		changed = true
	}
	if !changed {
		return ""
	}
	if err := g.save(taskDir); err != nil {
		return fmt.Sprintf("mh couldn't record the files it generated in %s, so it may later take them for yours: %v", generatedPath(taskDir), err)
	}
	return ""
}

// RemoveGenerated removes those of files that are still as mh wrote them, and
// the folders this leaves empty. files has what mh would write now, by path
// relative to the task folder, or nil if it wouldn't write the file or renderErr
// kept it from telling. It
// returns the removed paths, sorted, and a warning for each problem and each
// file it left alone.
func RemoveGenerated(taskDir string, files map[string][]byte, renderErr error) (removed, warnings []string) {
	g := LoadGenerated(taskDir)
	warn := func(format string, args ...any) { warnings = append(warnings, fmt.Sprintf(format, args...)) }
	forgot := false
	forget := func(rel string) {
		if _, ok := g.Files[filepath.ToSlash(rel)]; ok {
			delete(g.Files, filepath.ToSlash(rel))
			forgot = true
		}
	}
	for _, rel := range slices.Sorted(maps.Keys(files)) {
		path, want := filepath.Join(taskDir, rel), files[rel]
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			forget(rel)
			continue
		}
		have, err := readPlain(taskDir, rel)
		switch {
		case err != nil:
			warn("mh can't tell whether %s is still as mh wrote it, so it left the file alone: %v", path, err)
			continue
		case g.Has(rel, have), want != nil && bytes.Equal(have, want):
		case want == nil && renderErr != nil:
			warn("mh can't tell whether %s is still as mh wrote it, so it left the file alone: %v", path, renderErr)
			continue
		default:
			warn("%s isn't as mh last wrote it, so mh left it alone", path)
			continue
		}
		if err := os.Remove(path); err != nil {
			warn("mh couldn't remove a file it generated: %v", err)
			continue
		}
		removed = append(removed, rel)
		forget(rel)
		if err := removeEmptyParents(taskDir, rel); err != nil {
			warn("mh couldn't remove an empty folder: %v", err)
		}
	}
	if forgot {
		if err := g.save(taskDir); err != nil {
			warn("mh couldn't update %s: %v", generatedPath(taskDir), err)
		}
	}
	return removed, warnings
}

// readPlain reads the file at rel in dir, unless it or a folder on the way is a
// symlink: mh didn't make that, and other tasks may share what it points to.
func readPlain(dir, rel string) ([]byte, error) {
	for p := rel; p != "."; p = filepath.Dir(p) {
		path := filepath.Join(dir, p)
		fi, err := os.Lstat(path)
		switch {
		case err != nil:
			return nil, err
		case fi.Mode()&fs.ModeSymlink != 0:
			return nil, fmt.Errorf("%s is a symlink", path)
		case p == rel && !fi.Mode().IsRegular():
			return nil, fmt.Errorf("%s isn't a regular file", path)
		}
	}
	return os.ReadFile(filepath.Join(dir, rel))
}

// removeEmptyParents removes the folders between dir and rel that are empty.
func removeEmptyParents(dir, rel string) error {
	for p := filepath.Dir(rel); p != "."; p = filepath.Dir(p) {
		path := filepath.Join(dir, p)
		// Not os.Remove, which would also remove a file put there in the meantime.
		switch err := syscall.Rmdir(path); {
		case errors.Is(err, fs.ErrExist): // not empty
			return nil
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return &fs.PathError{Op: "rmdir", Path: path, Err: err}
		}
	}
	return nil
}
