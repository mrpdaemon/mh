package agy

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestCommand(t *testing.T) {
	const source = "  ABC-12 it's\t\"urgent\"\n"
	const prompt = `/mh-new-task ABC-12 it's "urgent"`
	models := map[string]string{"strongest": "gemini-x", "unset": ""}
	args := map[string]*config.Harness{"agy": {LaunchArgs: []string{"--mode", "auto"}}}
	for _, c := range []struct {
		name          string
		model, effort string
		harnesses     map[string]*config.Harness
		source        string
		want          []string
	}{
		{"everything", "strongest", "high", args, source,
			[]string{"agy", "--no-server", "--model", "gemini-x", "--effort", "high", "--mode", "auto", "-i", prompt}},
		{"nothing", "", "", nil, "", []string{"agy", "--no-server", "-i", "/mh-new-task"}},
		{"effort without a model", "unset", "high", nil, source, []string{"agy", "--no-server", "-i", prompt}},
		{"model without effort", "pro", "", nil, "", []string{"agy", "--no-server", "--model", "pro", "-i", "/mh-new-task"}},
	} {
		l := &config.Loaded{Config: &config.Config{
			Models:    models,
			Roles:     config.Roles{Coordinator: config.Role{Harness: "agy", Model: c.model, Effort: c.effort}},
			Harnesses: c.harnesses,
		}}
		got, err := Harness{}.Command(l, harness.Launch{Source: c.source})
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, %v\nwant %q", c.name, got, err, c.want)
		}
	}
}

func TestFiles(t *testing.T) {
	builder, explorer, skill := ".agents/agents/mh-builder.md", ".agents/agents/mh-explorer.md", ".agents/skills/mh-new-task/SKILL.md"
	hooks := ".agents/hooks.json"
	files := Files(config.SubagentModels{Builder: `gemini-"x"`})
	if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, []string{builder, explorer, hooks, skill}) {
		t.Fatalf("files = %q", got)
	}
	body := "\n---\n\nYour brief starts with an `mh role …` command. Run it first, with `BypassSandbox: true`. " +
		"If its output is cut, read the saved file in full. Then follow it.\n"
	want := "---\nname: \"mh-builder\"\ndescription: \"" + builderDescription + "\"\nmodel: \"gemini-\\\"x\\\"\"\n" +
		`tools: ["read_file", "write_file", "edit_file", "run_command", "manage_task", "send_message"]` + body
	if got := string(files[builder]); got != want {
		t.Errorf("builder = %q\nwant %q", got, want)
	}
	// An empty model is written as inherit.
	want = "---\nname: \"mh-explorer\"\ndescription: \"" + explorerDescription + "\"\nmodel: \"inherit\"\n" +
		`tools: ["read_file", "run_command", "send_message"]` + body
	if got := string(files[explorer]); got != want {
		t.Errorf("explorer = %q\nwant %q", got, want)
	}
	want = `{
  "mh": {
    "SessionStart":  [{"type": "command", "command": "mh hook session-start agy", "timeout": 10}],
    "PreInvocation": [{"type": "command", "command": "mh hook model-call agy", "timeout": 10}],
    "Stop":          [{"type": "command", "command": "mh hook stop agy", "timeout": 30}]
  }
}
`
	if got := string(files[hooks]); got != want || !json.Valid(files[hooks]) {
		t.Errorf("hooks = %q\nwant %q", got, want)
	}
	got := string(files[skill])
	if !strings.HasPrefix(got, "---\nname: \"mh-new-task\"\ndescription: \"") {
		t.Errorf("skill = %q", got)
	}
	for _, s := range []string{
		"only when the user types /mh-new-task", "`mh role coordinator` with `BypassSandbox: true`",
		"read the saved output file to the end", "If the command fails, stop", "text after `/mh-new-task`",
	} {
		if !strings.Contains(got, s) {
			t.Errorf("skill lacks %q:\n%s", s, got)
		}
	}
}

func TestPrepare(t *testing.T) {
	dir := t.TempDir()
	in := harness.Launch{Task: "t1", TaskDir: dir, Version: "1.2.3"}
	prepare := func(m config.SubagentModels) {
		t.Helper()
		if err := (Harness{}).Prepare(context.Background(), &config.Loaded{Models: m}, in); err != nil {
			t.Fatal(err)
		}
		for rel, want := range Files(m) {
			if got, err := os.ReadFile(filepath.Join(dir, rel)); err != nil || string(got) != string(want) {
				t.Errorf("%s = %q, %v; want %q", rel, got, err, want)
			}
		}
	}
	others := []string{
		filepath.Join(dir, ".agents", "agents", "mine.md"),
		filepath.Join(dir, ".agents", "skills", skillName, "extra.md"),
		filepath.Join(dir, ".agents", "rules", "mine.md"),
	}
	for _, p := range others {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("mine"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	prepare(config.SubagentModels{Builder: "pro"})

	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	for rel := range Files(config.SubagentModels{}) {
		if err := os.Chtimes(filepath.Join(dir, rel), old, old); err != nil {
			t.Fatal(err)
		}
	}
	rewritten := func() (names []string) {
		t.Helper()
		for rel := range Files(config.SubagentModels{}) {
			fi, err := os.Stat(filepath.Join(dir, rel))
			if err != nil {
				t.Fatal(err)
			}
			if !fi.ModTime().Equal(old) {
				names = append(names, filepath.Base(rel))
			}
		}
		return names
	}
	prepare(config.SubagentModels{Builder: "pro"})
	if got := rewritten(); len(got) != 0 {
		t.Errorf("unchanged files rewritten: %q", got)
	}
	prepare(config.SubagentModels{Builder: "flash"})
	if got := rewritten(); !slices.Equal(got, []string{"mh-builder.md"}) {
		t.Errorf("rewritten for a new builder model: %q", got)
	}
	hooks := filepath.Join(dir, ".agents", "hooks.json")
	if err := os.WriteFile(hooks, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	prepare(config.SubagentModels{Builder: "flash"})
	if err := os.Remove(hooks); err != nil {
		t.Fatal(err)
	}
	prepare(config.SubagentModels{Builder: "flash"})

	for _, p := range others {
		if b, err := os.ReadFile(p); err != nil || string(b) != "mine" {
			t.Errorf("%s = %q, %v", p, b, err)
		}
	}
	entries := 0
	if err := filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			entries++
		}
		return err
	}); err != nil || entries != len(others)+4 {
		t.Errorf("%d files, %v", entries, err)
	}
}

func TestPrepareFails(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".agents"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	err := Harness{}.Prepare(context.Background(), &config.Loaded{}, harness.Launch{TaskDir: dir})
	if err == nil || !strings.HasPrefix(err.Error(), "generating agy's task files: ") {
		t.Errorf("Prepare with a file at .agents: %v", err)
	}
}

func TestContinueCommand(t *testing.T) {
	e := testutil.Env(t)
	writeTranscript(t, inBrain(e, "c-1", transcriptName), typed("hi"), reply("ok"))
	writeTranscript(t, inBrain(e, "c-2", transcriptName), typed("hi"), reply("ok"))
	writeTranscript(t, inBrain(e, "c-cleared", transcriptName), typed("hi"))
	recorded := writeTranscript(t, filepath.Join(e.Root, "elsewhere", transcriptName), typed("hi"), reply("ok"))

	configured := &config.Config{
		Models:    map[string]string{"strongest": "gemini-x"},
		Roles:     config.Roles{Coordinator: config.Role{Harness: "agy", Model: "strongest", Effort: "high"}},
		Harnesses: map[string]*config.Harness{"agy": {LaunchArgs: []string{"--mode", "auto"}}},
	}
	in := harness.Launch{Task: "t1", TaskDir: e.Root, Source: "ABC-12", Continue: true}
	for _, tc := range []struct {
		name    string
		config  *config.Config
		earlier []harness.Conversation
		want    []string
	}{
		{"everything", configured, []harness.Conversation{conv("c-2", ""), conv("c-1", "")},
			[]string{"agy", "--no-server", "--model", "gemini-x", "--effort", "high", "--mode", "auto", "--conversation", "c-2"}},
		{"no model", &config.Config{}, []harness.Conversation{conv("c-1", "")}, []string{"agy", "--no-server", "--conversation", "c-1"}},
		{"last one cleared", &config.Config{}, []harness.Conversation{conv("c-gone", ""), conv("c-cleared", ""), conv("c-1", "")},
			[]string{"agy", "--no-server", "--conversation", "c-1"}},
		{"recorded elsewhere", &config.Config{}, []harness.Conversation{conv("c-9", recorded)}, []string{"agy", "--no-server", "--conversation", "c-9"}},
	} {
		got, err := Harness{}.ContinueCommand(&config.Loaded{Config: tc.config}, in, tc.earlier, nil)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, %v\nwant %q", tc.name, got, err, tc.want)
		}
	}
	for _, earlier := range [][]harness.Conversation{nil, {conv("c-gone", ""), conv("c-cleared", "")}} {
		argv, err := Harness{}.ContinueCommand(&config.Loaded{Config: configured}, in, earlier, nil)
		if argv != nil || err == nil || !strings.HasPrefix(err.Error(), "nothing to continue: ") || !strings.Contains(err.Error(), "mh task run t1 ") {
			t.Errorf("%v: %q, %v", earlier, argv, err)
		}
	}
}
