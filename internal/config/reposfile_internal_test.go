package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteRemoved(t *testing.T) {
	const before = "[repos.a]\npath = \"/nonexistent/a\"\n[repos.b]\npath = \"/nonexistent/b\"\n"
	for _, tt := range []struct{ name, after, wantErr string }{
		{"valid removal", "[repos.b]\npath = \"/nonexistent/b\"\n", ""},
		{"also changes another repo", "[repos.b]\npath = \"/nonexistent/c\"\n", "didn't work as expected"},
		{"also removes another repo", "", "didn't work as expected"},
		{"target still present", before, "didn't work as expected"},
		{"invalid TOML", "[repos.b]\npath = \n", "would leave invalid TOML"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.d", "repos.toml")
			err := writeRemoved(path, before, tt.after, "a")
			if tt.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != tt.after {
					t.Errorf("repos.toml = %q, want %q", got, tt.after)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) || !strings.Contains(err.Error(), "nothing was changed") {
				t.Errorf("writeRemoved = %v, want %q and 'nothing was changed'", err, tt.wantErr)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Errorf("file exists after refusal (Stat err = %v)", err)
			}
		})
	}
}

func TestWriteRemovedKeepsEmptyReposTable(t *testing.T) {
	const before, after = "[repos]\n\n[repos.a]\npath = \"/nonexistent/a\"\n", "[repos]\n"
	path := filepath.Join(t.TempDir(), "repos.toml")
	if err := writeRemoved(path, before, after, "a"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != after {
		t.Errorf("repos.toml = %q, want %q", got, after)
	}
}

func TestWriteRemovedRefusesUnreadableBefore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repos.toml")
	err := writeRemoved(path, "[repos.a\n", "", "a")
	if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "nothing was changed") {
		t.Errorf("writeRemoved = %v, want path and 'nothing was changed'", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file exists after refusal (Stat err = %v)", err)
	}
}
