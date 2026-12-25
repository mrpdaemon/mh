package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

const (
	pushRules = `,
      "Bash(git push *)",
      "Bash(git -C * push *)"`
	wantSettings = `{
  "permissions": {
    "ask": [
      "Bash(mh task land *)",
      "Bash(mh task archive *)",
      "Bash(mh task delete *)",
      "Bash(mh cleanup delete *)"` + pushRules + `
    ],
    "allow": [
      "Bash(mh role *)",
      "Bash(mh task status *)",
      "Bash(mh task preview *)",
      "Bash(mh task diff *)",
      "Bash(mh task transcript *)"
    ]
  }
}
`
)

func TestSettings(t *testing.T) {
	for gatesPushes, want := range map[bool]string{true: wantSettings, false: strings.Replace(wantSettings, pushRules, "", 1)} {
		if got, err := Settings(gatesPushes); err != nil || string(got) != want {
			t.Errorf("%v: %v\n%s\nwant\n%s", gatesPushes, err, got, want)
		}
	}
}

func TestWriteSettings(t *testing.T) {
	testutil.Env(t)
	const old, want, own = "{\"old\": 1}\n", "{\"new\": 1}\n", "{ \"mine\": true }"
	record := func(content string) string {
		return "[files]\n\"" + settingsFile + "\" = \"" + hash([]byte(content)) + "\"\n"
	}
	for _, tt := range []struct {
		name         string
		disk, record string // "" for no file
		warn         bool
	}{
		{"nothing there", "", "", false},
		{"deleted", "", record(old), false},
		{"up to date", want, record(want), false},
		{"same content, without a record", want, "", false},
		{"same content, with an old record", want, record(old), false},
		{"as mh last wrote it", old, record(old), false},
		{"the user's own", own, "", true},
		{"changed by the user", own, record(old), true},
		{"broken record", old, "[files", true},
		{"record of the wrong type", old, "files = 3\n", true},
		{"record without the file", old, "[files]\n", true},
		{"blank file", " ", record(old), true},
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, ".claude", "settings.json")
		local := filepath.Join(dir, ".claude", "settings.local.json")
		writeTo(t, local, "local")
		if tt.disk != "" {
			writeTo(t, path, tt.disk)
		}
		if err := os.Mkdir(filepath.Join(dir, ".mh"), 0o755); err != nil {
			t.Fatal(err)
		}
		if tt.record != "" {
			writeTo(t, generatedPath(dir), tt.record)
		}
		for range 2 {
			warning, err := writeSettings(dir, []byte(want))
			if err != nil || (warning != "") != tt.warn || tt.warn && !strings.HasPrefix(warning, path+" isn't as mh last wrote it") {
				t.Errorf("%s: %q, %v; want a warning: %v", tt.name, warning, err, tt.warn)
			}
			wantDisk, wantRecord := want, "# SHA-256 of the files mh generated and may overwrite while they're unchanged.\n"+record(want)
			if tt.record == record(want) {
				wantRecord = tt.record
			}
			if tt.warn {
				wantDisk, wantRecord = tt.disk, tt.record
			}
			if got := readFrom(t, path); got != wantDisk {
				t.Errorf("%s: settings.json = %q, want %q", tt.name, got, wantDisk)
			}
			if got := readFrom(t, generatedPath(dir)); got != wantRecord {
				t.Errorf("%s: generated.toml = %q, want %q", tt.name, got, wantRecord)
			}
		}
		if got := readFrom(t, local); got != "local" {
			t.Errorf("%s: settings.local.json = %q", tt.name, got)
		}
	}
}

func TestWriteSettingsKeepsOtherRecords(t *testing.T) {
	testutil.Env(t)
	dir := t.TempDir()
	writeTo(t, generatedPath(dir), "[files]\n\"other\" = \"abc\"\n")
	if warning, err := writeSettings(dir, []byte("{}")); warning != "" || err != nil {
		t.Fatalf("%q, %v", warning, err)
	}
	if got := readFrom(t, generatedPath(dir)); !strings.Contains(got, "\nother = \"abc\"\n") || !strings.Contains(got, hash([]byte("{}"))) {
		t.Errorf("generated.toml = %q", got)
	}
}

func TestWriteSettingsNotAFile(t *testing.T) {
	testutil.Env(t)
	for name, create := range map[string]func(path string) error{
		"a folder":         func(path string) error { return os.Mkdir(path, 0o755) },
		"a broken symlink": func(path string) error { return os.Symlink("gone.json", path) },
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, ".claude", "settings.json")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := create(path); err != nil {
			t.Fatal(err)
		}
		before, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		warning, err := writeSettings(dir, []byte("{}"))
		if err != nil || !strings.HasPrefix(warning, "mh can't read "+path) {
			t.Errorf("%s: %q, %v", name, warning, err)
		}
		if after, err := os.Lstat(path); err != nil || !os.SameFile(before, after) {
			t.Errorf("%s was replaced: %v", name, err)
		}
	}
}

// The rules follow the task's repos, and a change to them isn't one to the definitions.
func TestWriteTaskFilesSettings(t *testing.T) {
	e := testutil.Env(t)
	ctx := context.Background()
	dir := filepath.Join(e.Root, "tasks", "t1")
	path := filepath.Join(dir, ".claude", "settings.json")
	writeTo(t, e.ConfigFile, "[repos.m]\npath = \"/code/m\"\nkind = \"git\"\n[repos.p]\npath = \"/code/p\"\nkind = \"github\"\n")
	run := func(repos ...string) harness.TaskFiles {
		t.Helper()
		content := "schema = 2\nname = \"t1\"\n[roles.coordinator]\nharness = \"claude-code\"\n"
		for _, r := range repos {
			content += "[[worktrees]]\ndir = \"" + r + "\"\nrepo = \"" + r + "\"\nbranch = \"t1\"\n"
		}
		writeTo(t, task.FilePath(dir), content)
		l, err := config.Load(ctx, config.Options{})
		if err != nil {
			t.Fatal(err)
		}
		res, err := Harness{}.WriteTaskFiles(ctx, l, harness.Launch{Task: "t1", TaskDir: dir, Version: "1.2.3"})
		if err != nil || res.DefinitionsChanged {
			t.Errorf("%q: %+v, %v", repos, res, err)
		}
		return res
	}
	for _, tt := range []struct {
		repos  []string
		pushes bool
	}{{[]string{"m"}, true}, {[]string{"p"}, false}, {[]string{"m", "gone"}, true}, {[]string{"m", "p"}, false}} {
		res := run(tt.repos...)
		want, err := Settings(tt.pushes)
		if err != nil {
			t.Fatal(err)
		}
		if got := readFrom(t, path); got != string(want) || len(res.Warnings) != 0 {
			t.Errorf("%q: warnings %q, settings.json:\n%s", tt.repos, res.Warnings, got)
		}
	}

	writeTo(t, path, "mine")
	if res := run("m"); len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], path) || readFrom(t, path) != "mine" {
		t.Errorf("the user's own file: %+v, now %q", res, readFrom(t, path))
	}

	// A customization that can't be read stops the definitions, not the rules.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	writeTo(t, filepath.Join(filepath.Dir(e.ConfigFile), "roles", "builder.d"), "a file, not a folder")
	l, err := config.Load(ctx, config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = Harness{}.WriteTaskFiles(ctx, l, harness.Launch{Task: "t1", TaskDir: dir})
	if err == nil || !strings.HasPrefix(err.Error(), "generating Claude Code's subagent definitions: ") || readFrom(t, path) != wantSettings {
		t.Errorf("with a broken customization: %v, settings.json:\n%s", err, readFrom(t, path))
	}
}

func writeTo(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// readFrom returns "" for a missing file.
func readFrom(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}
