// Package xdg locates mh's config, data and state folders. Linux and macOS both use
// the XDG layout (design §6).
package xdg

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Home returns the user's home folder from $HOME.
func Home() (string, error) {
	home := os.Getenv("HOME")
	if home == "" {
		return "", errors.New("HOME is not set")
	}
	return home, nil
}

// ConfigDir returns mh's config folder: $XDG_CONFIG_HOME/mh, or ~/.config/mh.
func ConfigDir() (string, error) {
	return dir("XDG_CONFIG_HOME", ".config")
}

// DataDir returns mh's data folder: $XDG_DATA_HOME/mh, or ~/.local/share/mh.
func DataDir() (string, error) {
	return dir("XDG_DATA_HOME", filepath.Join(".local", "share"))
}

// StateDir returns mh's state folder: $XDG_STATE_HOME/mh, or ~/.local/state/mh.
func StateDir() (string, error) {
	return dir("XDG_STATE_HOME", filepath.Join(".local", "state"))
}

func dir(env, fallback string) (string, error) {
	// The XDG spec says relative values are invalid and should be ignored.
	if base := os.Getenv(env); filepath.IsAbs(base) {
		return filepath.Join(base, "mh"), nil
	}
	home, err := Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, fallback, "mh"), nil
}

// ExpandHome replaces a leading "~" or "~/" in path with the home folder.
func ExpandHome(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, path[1:]), nil
}

// ShortenHome replaces the home folder at the start of path with "~".
func ShortenHome(path string) string {
	home, err := Home()
	if err != nil {
		return path
	}
	if rest, ok := strings.CutPrefix(path, filepath.Clean(home)+"/"); ok {
		return "~/" + rest
	}
	return path
}
