package pi

import (
	"bytes"
	_ "embed"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/mrpdaemon/mh/internal/fsx"
	"github.com/mrpdaemon/mh/internal/xdg"
)

//go:embed mh.ts
var extension []byte

// ExtensionPath is where mh writes its extension, for pi's -e.
func ExtensionPath() (string, error) {
	d, err := xdg.DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "pi", "mh.ts"), nil
}

// EnsureExtension writes the extension to path if it isn't there or has other content.
func EnsureExtension(path string) error {
	if _, current, err := ExtensionCurrent(path); err == nil && current {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return fsx.WriteFileAtomic(path, extension, 0o644)
}

// ExtensionCurrent reports whether path exists, and whether it's the extension that this mh writes.
func ExtensionCurrent(path string) (exists, current bool, err error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	} else if err != nil {
		return true, false, err
	}
	return true, bytes.Equal(b, extension), nil
}
