package fsx_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/fsx"
)

func TestTailFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	if got := fsx.TailFile(path, 2); got != nil {
		t.Errorf("missing file: %q", got)
	}
	for text, want := range map[string][]string{
		"":                                      nil,
		"\n \n":                                 nil,
		"one":                                   {"one"},
		"one\n\n\x1b[31mtwo\x1b[0m \r\n\n":      {"", "two"},
		strings.Repeat("x", 1<<20) + "\na\nb\n": {"a", "b"},
	} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := fsx.TailFile(path, 2); !slices.Equal(got, want) {
			t.Errorf("%.40q: got %q, want %q", text, got, want)
		}
	}
}
