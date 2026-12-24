package prompt

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoaded(t *testing.T) {
	dir := t.TempDir()
	l := &Loaded{Phase: "design", Session: "s-1", At: time.Date(2026, 1, 2, 3, 4, 5, 6, time.FixedZone("", 3600))}
	if err := SaveLoaded(dir, l); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("saved without .mh/: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".mh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadLoaded(dir); got != nil || err != nil {
		t.Errorf("nothing saved: %+v, %v", got, err)
	}
	if err := SaveLoaded(dir, l); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".mh", "cache", "prompt.toml")
	const want = "phase = \"design\"\nsession = \"s-1\"\nat = 2026-01-02T02:04:05Z\n"
	if b, err := os.ReadFile(path); err != nil || string(b) != want {
		t.Errorf("%v, file:\n%s", err, b)
	}
	got, err := LoadLoaded(dir)
	if err != nil || got.Phase != l.Phase || got.Session != l.Session || !got.At.Equal(l.At.Truncate(time.Second)) {
		t.Errorf("%+v, %v", got, err)
	}
	if err := os.WriteFile(path, []byte("phase = ["), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadLoaded(dir); got != nil || err == nil {
		t.Errorf("broken file: %+v, %v", got, err)
	}
}
