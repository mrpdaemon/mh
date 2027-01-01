package claudecode

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype"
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
      "Bash(mh cleanup delete *)",
      "Bash(gh issue close *)",
      "Bash(gh issue comment *)",
      "Bash(gh issue create *)",
      "Bash(gh issue new *)",
      "Bash(gh issue edit *)",
      "Bash(gh issue reopen *)",
      "Bash(gh issue delete *)",
      "Bash(gh issue transfer *)",
      "Bash(gh issue artifact delete *)",
      "Bash(gh pr merge *)",
      "Bash(gh pr ready *)",
      "Bash(gh pr review *)",
      "Bash(gh pr comment *)",
      "Bash(gh pr close *)",
      "Bash(gh pr reopen *)",
      "Bash(gh stack merge *)"` + pushRules + `
    ]
  }
}
`
)

func generatedPath(taskDir string) string {
	return filepath.Join(taskDir, ".mh", "cache", "generated.toml")
}

func hash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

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
		wantStale := tt.disk != want && !tt.warn
		for range 2 {
			c := checkSettings(dir, []byte(want))
			if c.stale != wantStale || (c.warning != "") != tt.warn {
				t.Errorf("%s: check %+v; want stale %v, a warning: %v", tt.name, c, wantStale, tt.warn)
			}
			wantStale = false
			warning, err := writeSettings(dir, []byte(want))
			if err != nil || (warning != "") != tt.warn || tt.warn && !strings.HasPrefix(warning, path+" isn't as mh last wrote it") {
				t.Errorf("%s: %q, %v; want a warning: %v", tt.name, warning, err, tt.warn)
			}
			if warning != c.warning {
				t.Errorf("%s: the check says %q, the writer %q", tt.name, c.warning, warning)
			}
			wantDisk, wantRecord := want, "# SHA-256 of the files mh generated, to tell whether they've changed since.\n"+record(want)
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
		c := checkSettings(dir, []byte("{}"))
		warning, err := writeSettings(dir, []byte("{}"))
		if err != nil || !strings.HasPrefix(warning, "mh can't read "+path) || c.stale || c.warning != warning {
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

	// A review gates pushes whatever the repos' delivery.
	err := task.Update(dir, func(f *task.File) error { f.Type = tasktype.Review.Name; return nil })
	if err != nil {
		t.Fatal(err)
	}
	l, err := config.Load(ctx, config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := wantedSettings(l, dir); err != nil || string(got) != wantSettings {
		t.Errorf("review with a pr repo: %v\n%s", err, got)
	}

	// A file from an mh that also put the read-only commands there.
	old := strings.Replace(wantSettings, "\n    ]\n", "\n    ],\n    \"allow\": [\n      \"Bash(mh role *)\"\n    ]\n", 1)
	writeTo(t, path, old)
	writeTo(t, generatedPath(dir), "[files]\n\""+settingsFile+"\" = \""+hash([]byte(old))+"\"\n")
	if res := run("m"); len(res.Warnings) != 0 || readFrom(t, path) != wantSettings {
		t.Errorf("an older mh's file: warnings %q, settings.json:\n%s", res.Warnings, readFrom(t, path))
	}

	record := harness.LoadGenerated(dir)
	for _, rel := range []string{settingsFile, ".claude/agents/mh-builder.md", ".claude/agents/mh-explorer.md"} {
		if !record.Has(rel, []byte(readFrom(t, filepath.Join(dir, rel)))) {
			t.Errorf("a record with only settings.json: %s isn't added: %v", rel, record.Files)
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
	if l, err = config.Load(ctx, config.Options{}); err != nil {
		t.Fatal(err)
	}
	_, err = Harness{}.WriteTaskFiles(ctx, l, harness.Launch{Task: "t1", TaskDir: dir})
	if err == nil || !strings.HasPrefix(err.Error(), "generating Claude Code's subagent definitions: ") || readFrom(t, path) != wantSettings {
		t.Errorf("with a broken customization: %v, settings.json:\n%s", err, readFrom(t, path))
	}
}

func TestCheckTaskFiles(t *testing.T) {
	e := testutil.Env(t)
	ctx := context.Background()
	dir := filepath.Join(e.Root, "tasks", "t1")
	writeTo(t, task.FilePath(dir), "schema = 2\nname = \"t1\"\n[roles.coordinator]\nharness = \"claude-code\"\n")
	roles := filepath.Join(filepath.Dir(e.ConfigFile), "roles")
	writeTo(t, filepath.Join(roles, "nobody.md"), "ignored") // reported by the writer only
	in := harness.Launch{Task: "t1", TaskDir: dir, Version: "1.2.3"}
	load := func() *config.Loaded {
		t.Helper()
		l, err := config.Load(ctx, config.Options{})
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	check := func(name string, want ...string) {
		t.Helper()
		before := testutil.Tree(t, e.Root)
		stale, warnings, err := Harness{}.CheckTaskFiles(ctx, load(), in)
		if err != nil || !slices.Equal(stale, want) || len(warnings) != 0 {
			t.Errorf("%s: stale %q, warnings %+v, %v; want %q", name, stale, warnings, err, want)
		}
		if after := testutil.Tree(t, e.Root); !maps.Equal(before, after) {
			t.Errorf("%s: the check changed files: %v\nwas %v", name, after, before)
		}
	}
	write := func() {
		t.Helper()
		if _, err := (Harness{}).WriteTaskFiles(ctx, load(), in); err != nil {
			t.Fatal(err)
		}
	}
	builder, explorer := filepath.Join(".claude", "agents", "mh-builder.md"), filepath.Join(".claude", "agents", "mh-explorer.md")
	settings := filepath.FromSlash(settingsFile)
	check("nothing written", builder, explorer, settings)
	write()
	check("up to date")
	for _, rel := range []string{builder, explorer} {
		writeTo(t, filepath.Join(dir, rel), "changed")
		check("changed "+rel, rel)
		write()
	}
	for _, rel := range []string{builder, explorer, settings} {
		if err := os.Remove(filepath.Join(dir, rel)); err != nil {
			t.Fatal(err)
		}
		check("deleted "+rel, rel)
		write()
	}
	in.Version = "1.2.4"
	check("another version", builder, explorer)
	in.Version = "1.2.3"

	// The rules follow the task's repos, as long as the file is mh's.
	writeTo(t, e.ConfigFile, "[repos.p]\npath = \"/code/p\"\nkind = \"github\"\n")
	check("another repo in the prompts", builder, explorer)
	write()
	writeTo(t, task.FilePath(dir), readFrom(t, task.FilePath(dir))+"[[worktrees]]\ndir = \"p\"\nrepo = \"p\"\nbranch = \"t1\"\n")
	check("other rules", settings)
	write()
	check("other rules, written")

	path := filepath.Join(dir, settings)
	writeTo(t, path, "mine")
	stale, warnings, err := Harness{}.CheckTaskFiles(ctx, load(), in)
	if err != nil || len(stale) != 0 || len(warnings) != 1 || warnings[0].Unreadable || !strings.HasPrefix(warnings[0].Text, path+" isn't as mh last wrote it") {
		t.Errorf("the user's own file: stale %q, warnings %+v, %v", stale, warnings, err)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("gone.json", path); err != nil {
		t.Fatal(err)
	}
	stale, warnings, err = Harness{}.CheckTaskFiles(ctx, load(), in)
	if err != nil || len(stale) != 0 || len(warnings) != 1 || !warnings[0].Unreadable || !strings.HasPrefix(warnings[0].Text, "mh can't read "+path) {
		t.Errorf("a broken symlink: stale %q, warnings %+v, %v", stale, warnings, err)
	}

	// A customization that can't be read doesn't stop the check of the rules.
	writeTo(t, filepath.Join(roles, "builder.d"), "a file, not a folder")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	stale, _, err = Harness{}.CheckTaskFiles(ctx, load(), in)
	if err == nil || !strings.HasPrefix(err.Error(), "checking Claude Code's subagent definitions: ") || !slices.Equal(stale, []string{settings}) {
		t.Errorf("a broken customization: stale %q, %v", stale, err)
	}
	if err := os.Remove(task.FilePath(dir)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = (Harness{}).CheckTaskFiles(ctx, load(), in); err == nil || !strings.Contains(err.Error(), "checking Claude Code's gate rules: ") {
		t.Errorf("no task.toml: %v", err)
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
