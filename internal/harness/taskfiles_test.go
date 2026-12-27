package harness

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWriteFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".mh"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(want []string, files map[string][]byte) {
		t.Helper()
		defer func() {
			t.Helper()
			if got := StaleFiles(dir, files); got != nil {
				t.Errorf("stale after writing: %q", got)
			}
		}()
		got, warning, err := WriteFiles(dir, files)
		if err != nil || warning != "" || !slices.Equal(got, want) {
			t.Errorf("replaced %q, %q, %v; want %q", got, warning, err, want)
		}
		for rel, content := range files {
			if b, err := os.ReadFile(filepath.Join(dir, rel)); err != nil || string(b) != string(content) {
				t.Errorf("%s = %q, %v; want %q", rel, b, err, content)
			}
			if !LoadGenerated(dir).Has(rel, content) {
				t.Errorf("%s = %q isn't recorded", rel, content)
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

	// A file from an mh that didn't record it is recorded, but not written again.
	record := generatedPath(dir)
	if err := os.WriteFile(record, []byte("[files]\n\"other\" = \"abc\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	write(nil, map[string][]byte{one: []byte("1"), two: []byte("changed")})
	if fi, err := os.Stat(filepath.Join(dir, one)); err != nil || !fi.ModTime().Equal(old) {
		t.Errorf("an unrecorded file was rewritten: %v", err)
	}
	if got := LoadGenerated(dir).Files["other"]; got != "abc" {
		t.Errorf("another file's record = %q", got)
	}
	if err := os.Chtimes(record, old, old); err != nil {
		t.Fatal(err)
	}
	write(nil, map[string][]byte{one: []byte("1")})
	if fi, err := os.Stat(record); err != nil || !fi.ModTime().Equal(old) {
		t.Errorf("an unchanged record was rewritten: %v", err)
	}

	// What was replaced before an error counts, and is recorded.
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join("file", "x")
	got, warning, err := WriteFiles(dir, map[string][]byte{one: []byte("new"), bad: nil, two: []byte("2")})
	if _, ok := LoadGenerated(dir).Files["file/x"]; ok {
		t.Error("a file that couldn't be written is recorded")
	}
	if err == nil || warning != "" || !slices.Equal(got, []string{one, two}) || !LoadGenerated(dir).Has(one, []byte("new")) {
		t.Errorf("replaced %q, %q, %v; want %q, %q and an error", got, warning, err, one, two)
	}
}

func TestWriteFilesWithoutRecord(t *testing.T) {
	dir := t.TempDir() // without .mh/, which mh doesn't create here
	_, warning, err := WriteFiles(dir, map[string][]byte{"one": []byte("1")})
	if err != nil || !strings.HasPrefix(warning, "mh couldn't record the files it generated in "+generatedPath(dir)) {
		t.Errorf("%q, %v", warning, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "one")); err != nil || string(b) != "1" {
		t.Errorf("one = %q, %v", b, err)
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
