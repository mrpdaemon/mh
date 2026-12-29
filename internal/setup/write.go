package setup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/fsx"
)

// changes returns the files that the answers change, with their new texts.
func (w *wizard) changes(ctx context.Context) (paths []string, texts map[string]string, err error) {
	texts = w.replace(w.settings, w.repos)
	if w.profile != "" {
		res, err := w.edit(ctx, w.chosen)
		if err != nil {
			return nil, nil, err
		}
		maps.Copy(texts, res.Texts)
	}
	paths = slices.Sorted(maps.Keys(texts))
	if i := slices.Index(paths, w.base.ConfigFile); i > 0 {
		paths = slices.Insert(slices.Delete(paths, i, i+1), 0, w.base.ConfigFile)
	}
	return paths, texts, nil
}

// showChange shows the new text of a file, or for one that has a text already, how it changes.
func (w *wizard) showChange(path, text string) {
	old := w.files[path]
	added, atEnd := strings.CutPrefix(text, old)
	switch {
	case strings.TrimSpace(old) == "":
		w.printf("\n%s:\n\n%s", path, indent(text))
	case atEnd:
		w.printf("\n%s (added at the end):\n\n%s", path, indent(strings.TrimLeft(added, "\r\n")))
	default:
		w.printf("\n%s (- removed, + added):\n\n%s", path, indent(changedLines(old, text)))
	}
}

// save writes the files, all or none.
func (w *wizard) save(paths []string, texts map[string]string) error {
	if err := w.checkUnchanged(); err != nil {
		return err
	}
	for i, path := range paths {
		err := os.MkdirAll(filepath.Dir(path), 0o755)
		if err == nil {
			err = fsx.WriteFileAtomic(path, []byte(texts[path]), 0o644)
		}
		if err == nil {
			continue
		}
		if left := w.restore(paths[:i]); len(left) > 0 {
			return fmt.Errorf("%w; already written, and not restored: %s", err, strings.Join(left, ", "))
		}
		return fmt.Errorf("%w; nothing was written", err)
	}
	for _, path := range paths {
		w.printf("wrote %s\n", path)
	}
	return nil
}

// restore undoes the writes to paths, since the files are only valid together. It
// returns the paths where that failed.
func (w *wizard) restore(paths []string) (left []string) {
	for _, path := range paths {
		var err error
		if old, existed := w.files[path]; existed {
			err = fsx.WriteFileAtomic(path, []byte(old), 0o644)
		} else {
			err = os.Remove(path)
		}
		if err != nil {
			left = append(left, path)
		}
	}
	return left
}

// checkUnchanged keeps the wizard from overwriting what was written while it waited for answers.
func (w *wizard) checkUnchanged() error {
	if _, err := configExists(w.base.ConfigFile); err != nil {
		return err
	}
	files, err := readFiles(w.base)
	if err != nil {
		return fmt.Errorf("%w; nothing was written", err)
	}
	if !maps.Equal(files, w.files) {
		return errors.New("the config files changed in the meantime; nothing was written")
	}
	return nil
}

// readFiles returns the texts of the config files that exist, by path.
func readFiles(l *config.Loaded) (map[string]string, error) {
	paths, err := filepath.Glob(filepath.Join(filepath.Dir(l.ReposFile), "*.toml"))
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	for _, path := range append(paths, l.ConfigFile) {
		b, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		files[path] = string(b)
	}
	return files, nil
}

// line is a line of a TOML text, with the header it's under or that it is.
type line struct{ header, text string }

func splitLines(text string) []line {
	var lines []line
	header := ""
	for _, s := range strings.Split(text, "\n") {
		s = strings.TrimRight(s, "\r")
		if strings.HasPrefix(strings.TrimSpace(s), "[") {
			header = s
		}
		if strings.TrimSpace(s) != "" {
			lines = append(lines, line{header, s})
		}
	}
	return lines
}

// changedLines returns the lines that only one of two TOML texts has, marked with
// - and +, below the headers they're under. The same line in another table
// counts as another one. It leaves out blank lines.
func changedLines(before, after string) string {
	a, b := splitLines(before), splitLines(after)
	// common[i][j] is the length of the longest common subsequence of a[i:] and b[j:].
	common := make([][]int, len(a)+1)
	for i := range common {
		common[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}
	var out strings.Builder
	header := "" // the last one that's in out
	add := func(mark string, l line) {
		if l.header != header && l.header != l.text {
			fmt.Fprintf(&out, "  %s\n", l.header)
		}
		header = l.header
		fmt.Fprintf(&out, "%s %s\n", mark, l.text)
	}
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			i, j = i+1, j+1
		case j == len(b) || i < len(a) && common[i+1][j] >= common[i][j+1]:
			add("-", a[i])
			i++
		default:
			add("+", b[j])
			j++
		}
	}
	return out.String()
}
