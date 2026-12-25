package harness

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestWriteFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(want []string, files map[string][]byte) {
		t.Helper()
		got, err := WriteFiles(dir, files)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("replaced %q, %v; want %q", got, err, want)
		}
		for rel, content := range files {
			if b, err := os.ReadFile(filepath.Join(dir, rel)); err != nil || string(b) != string(content) {
				t.Errorf("%s = %q, %v; want %q", rel, b, err, content)
			}
		}
	}
	one, two := filepath.Join("a", "one"), filepath.Join("b", "two")
	write(nil, map[string][]byte{one: []byte("1"), two: []byte("2")})

	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(dir, one), old, old); err != nil {
		t.Fatal(err)
	}
	write([]string{two}, map[string][]byte{one: []byte("1"), two: []byte("changed")})
	if fi, err := os.Stat(filepath.Join(dir, one)); err != nil || !fi.ModTime().Equal(old) {
		t.Errorf("an unchanged file was rewritten: %v", err)
	}

	// What was replaced before an error counts.
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := WriteFiles(dir, map[string][]byte{one: []byte("new"), filepath.Join("file", "x"): nil})
	if err == nil || !slices.Equal(got, []string{one}) {
		t.Errorf("replaced %q, %v; want %q and an error", got, err, one)
	}
}
