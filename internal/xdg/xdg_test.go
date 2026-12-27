package xdg_test

import (
	"path/filepath"
	"testing"

	"github.com/mrpdaemon/mh/internal/testutil"
	"github.com/mrpdaemon/mh/internal/xdg"
)

func TestDirs(t *testing.T) {
	e := testutil.Env(t)
	for name, c := range map[string]struct {
		fn   func() (string, error)
		want string
	}{
		"config": {xdg.ConfigDir, filepath.Join(e.ConfigHome, "mh")},
		"data":   {xdg.DataDir, filepath.Join(e.DataHome, "mh")},
		"state":  {xdg.StateDir, filepath.Join(e.StateHome, "mh")},
	} {
		if got, err := c.fn(); err != nil || got != c.want {
			t.Errorf("%s = %q, %v; want %q", name, got, err, c.want)
		}
	}

	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "relative/ignored")
	if got, _ := xdg.ConfigDir(); got != filepath.Join(e.Home, ".config", "mh") {
		t.Errorf("config fallback = %q", got)
	}
	if got, _ := xdg.DataDir(); got != filepath.Join(e.Home, ".local", "share", "mh") {
		t.Errorf("data fallback = %q", got)
	}

	t.Setenv("XDG_STATE_HOME", "")
	if got, _ := xdg.StateDir(); got != filepath.Join(e.Home, ".local", "state", "mh") {
		t.Errorf("state fallback = %q", got)
	}

	t.Setenv("HOME", "")
	if _, err := xdg.ConfigDir(); err == nil {
		t.Error("no error without HOME")
	}
}

func TestExpandHome(t *testing.T) {
	e := testutil.Env(t)
	for in, want := range map[string]string{
		"~":         e.Home,
		"~/Code":    filepath.Join(e.Home, "Code"),
		"/abs/path": "/abs/path",
		"~user/x":   "~user/x",
		"rel/~/x":   "rel/~/x",
	} {
		if got, err := xdg.ExpandHome(in); err != nil || got != want {
			t.Errorf("ExpandHome(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestShortenHome(t *testing.T) {
	e := testutil.Env(t)
	for in, want := range map[string]string{
		filepath.Join(e.Home, "Code"): "~/Code",
		e.Home + "-other/x":           e.Home + "-other/x",
		"/abs/path":                   "/abs/path",
	} {
		if got := xdg.ShortenHome(in); got != want {
			t.Errorf("ShortenHome(%q) = %q, want %q", in, got, want)
		}
	}
}
