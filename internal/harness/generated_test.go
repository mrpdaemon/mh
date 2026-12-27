package harness

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
)

func put(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRemoveGenerated(t *testing.T) {
	const a, b, c = ".x/agents/a.md", ".x/agents/b.md", ".x/c.json"
	now := map[string][]byte{a: []byte("a2"), b: []byte("b2"), c: []byte("c2")}
	for _, tt := range []struct {
		name     string
		recorded map[string]string // as mh wrote them
		disk     map[string]string // written after that
		setup    func(dir string) error
		unknown  bool // the current content can't be rendered
		removed  []string
		left     []string          // everything outside .mh afterwards
		warnings map[string]string // path -> text in its warning
	}{
		{name: "nothing there"},
		{name: "recorded and current", recorded: map[string]string{a: "a2", b: "b2", c: "c2"}, removed: []string{a, b, c}},
		{name: "from an older version", recorded: map[string]string{a: "a1", b: "b1", c: "c1"}, removed: []string{a, b, c}},
		{name: "current but not recorded", disk: map[string]string{a: "a2", b: "b2", c: "c2"}, removed: []string{a, b, c}},
		{name: "current, with an old record", recorded: map[string]string{a: "a1"}, disk: map[string]string{a: "a2"}, removed: []string{a}},
		{name: "older and not recorded", disk: map[string]string{a: "a1"}, left: []string{a}, warnings: map[string]string{a: "isn't as mh last wrote it"}},
		{name: "edited", recorded: map[string]string{a: "a1", b: "b1", c: "c1"}, disk: map[string]string{a: "mine", c: "mine"},
			removed: []string{b}, left: []string{a, c}, warnings: map[string]string{a: "isn't as mh last wrote it", c: "isn't as mh last wrote it"}},
		{name: "one missing", recorded: map[string]string{a: "a1", b: "b1"},
			setup: func(dir string) error { return os.Remove(filepath.Join(dir, a)) }, removed: []string{b}},
		{name: "the user's own next to them", recorded: map[string]string{a: "a1", b: "b1", c: "c1"}, disk: map[string]string{".x/agents/mine.md": ""},
			removed: []string{a, b, c}, left: []string{".x/agents/mine.md"}},
		{name: "the user's own above them", recorded: map[string]string{a: "a1", b: "b1", c: "c1"}, disk: map[string]string{".x/mine": ""},
			removed: []string{a, b, c}, left: []string{".x/mine"}},
		{name: "unknown content", recorded: map[string]string{a: "a1"}, disk: map[string]string{b: "", c: "c2"}, unknown: true,
			removed: []string{a}, left: []string{b, c}, warnings: map[string]string{b: "no prompt", c: "no prompt"}},
		{name: "a symlink", recorded: map[string]string{a: "a1", c: "c1"}, setup: func(dir string) error {
			return errors.Join(os.Rename(filepath.Join(dir, a), filepath.Join(dir, "target")), os.Symlink(filepath.Join(dir, "target"), filepath.Join(dir, a)))
		}, removed: []string{c}, left: []string{a, "target"}, warnings: map[string]string{a: "is a symlink"}},
		{name: "a broken symlink", setup: func(dir string) error {
			return errors.Join(os.Mkdir(filepath.Join(dir, ".x"), 0o755), os.Symlink("gone", filepath.Join(dir, c)))
		}, left: []string{c}, warnings: map[string]string{c: "is a symlink"}},
		{name: "a symlinked folder", recorded: map[string]string{a: "a1"}, setup: func(dir string) error {
			return errors.Join(os.Rename(filepath.Join(dir, ".x"), filepath.Join(dir, "shared")), os.Symlink("shared", filepath.Join(dir, ".x")))
		}, left: []string{".x", "shared/agents/a.md"}, warnings: map[string]string{a: "is a symlink"}},
		{name: "a folder in its place", disk: map[string]string{c + "/mine": ""}, left: []string{c + "/mine"}, warnings: map[string]string{c: "isn't a regular file"}},
		{name: "a file in place of the folder", disk: map[string]string{".x": "mine"}, left: []string{".x"}},
	} {
		dir := t.TempDir()
		put(t, dir, map[string]string{".mh/cache/generated.toml": "[files]\nother = \"abc\"\n"})
		recorded := map[string][]byte{}
		for rel, content := range tt.recorded {
			recorded[rel] = []byte(content)
		}
		if _, warning, err := WriteFiles(dir, recorded); err != nil || warning != "" {
			t.Fatal(warning, err)
		}
		put(t, dir, tt.disk)
		if tt.setup != nil {
			if err := tt.setup(dir); err != nil {
				t.Fatal(err)
			}
		}
		files, renderErr := now, error(nil)
		if tt.unknown {
			files, renderErr = map[string][]byte{a: nil, b: nil, c: nil}, errors.New("no prompt")
		}

		removed, warnings := RemoveGenerated(dir, files, renderErr)
		if !slices.Equal(removed, tt.removed) {
			t.Errorf("%s: removed %q, want %q", tt.name, removed, tt.removed)
		}
		if len(warnings) != len(tt.warnings) {
			t.Errorf("%s: warnings %q", tt.name, warnings)
		}
		for rel, text := range tt.warnings {
			if !slices.ContainsFunc(warnings, func(w string) bool {
				return strings.Contains(w, filepath.Join(dir, rel)) && strings.Contains(w, text)
			}) {
				t.Errorf("%s: warnings %q, want %q about %s", tt.name, warnings, text, rel)
			}
		}

		var left []string // also empty folders, which there should be none of
		if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || path == dir {
				return err
			}
			rel, _ := filepath.Rel(dir, path)
			if rel == ".mh" {
				return fs.SkipDir
			}
			if entries, _ := os.ReadDir(path); !d.IsDir() || len(entries) == 0 {
				left = append(left, rel)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(left, tt.left) {
			t.Errorf("%s: left %q, want %q", tt.name, left, tt.left)
		}

		record := LoadGenerated(dir).Files
		for rel := range tt.recorded {
			_, kept := record[rel]
			if _, warned := tt.warnings[rel]; kept != warned {
				t.Errorf("%s: %s in the record: %v", tt.name, rel, kept)
			}
		}
		if record["other"] != "abc" {
			t.Errorf("%s: another file's record is gone: %v", tt.name, record)
		}
		before := testutil.Tree(t, dir)
		if removed, _ := RemoveGenerated(dir, files, renderErr); removed != nil || !maps.Equal(before, testutil.Tree(t, dir)) {
			t.Errorf("%s: a second time changed something, or removed %q", tt.name, removed)
		}
	}
}

func TestRemoveGeneratedNoPermission(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read and remove anything")
	}
	const a, b = ".x/a.md", ".y/b.md"
	dir := t.TempDir()
	put(t, dir, map[string]string{".mh/task.toml": ""})
	if _, warning, err := WriteFiles(dir, map[string][]byte{a: []byte("a"), b: []byte("b")}); err != nil || warning != "" {
		t.Fatal(warning, err)
	}
	folder := filepath.Join(dir, ".y")
	t.Cleanup(func() { _ = os.Chmod(folder, 0o755) })
	if err := errors.Join(os.Chmod(filepath.Join(dir, a), 0), os.Chmod(folder, 0o555)); err != nil {
		t.Fatal(err)
	}
	removed, warnings := RemoveGenerated(dir, map[string][]byte{a: []byte("a"), b: []byte("b")}, nil)
	if removed != nil || len(warnings) != 2 || !strings.HasPrefix(warnings[0], "mh can't tell whether "+filepath.Join(dir, a)) ||
		!strings.HasPrefix(warnings[1], "mh couldn't remove a file it generated: ") || !strings.Contains(warnings[1], filepath.Join(dir, b)) {
		t.Errorf("removed %q, warnings %q", removed, warnings)
	}
	if g := LoadGenerated(dir); !g.Has(a, []byte("a")) || !g.Has(b, []byte("b")) {
		t.Errorf("record = %v", g.Files)
	}
}
