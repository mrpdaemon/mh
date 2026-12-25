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
		defer func() {
			t.Helper()
			if got := StaleFiles(dir, files); got != nil {
				t.Errorf("stale after writing: %q", got)
			}
		}()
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

func TestStaleFiles(t *testing.T) {
	dir := t.TempDir()
	for rel, content := range map[string]string{"same": "1", "changed": "old", "other": "x", "folder/x": ""} {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	missing := filepath.Join("a", "missing")
	got := StaleFiles(dir, map[string][]byte{"same": []byte("1"), "changed": []byte("new"), missing: nil, "folder": nil})
	if want := []string{missing, "changed", "folder"}; !slices.Equal(got, want) {
		t.Errorf("stale %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "a")); !os.IsNotExist(err) {
		t.Errorf("the missing file's folder: %v", err)
	}
}
