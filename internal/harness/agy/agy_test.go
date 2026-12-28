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

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestCommand(t *testing.T) {
	const source = "  ABC-12 it's\t\"urgent\"\n"
	const prompt = `/mh-new-task ABC-12 it's "urgent"`
	models := map[string]config.Model{"strongest": {ID: "gemini-x"}, "unset": {}}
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
			Roles:     config.Roles{Coordinator: config.CoordinatorRole{Harness: "agy", Model: c.model, Effort: c.effort}},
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
	reviewer, hooks := ".agents/agents/mh-reviewer.md", ".agents/hooks.json"
	files := Definitions(harness.Subagents{
		Builder:  &harness.Subagent{Model: `gemini-"x"`, Effort: "low", Prompt: "Build.\n"},
		Explorer: &harness.Subagent{Prompt: "Explore.\n"},
		Reviewer: &harness.Subagent{Effort: "high", Prompt: "Review.\n"},
	})
	maps.Copy(files, fixedFiles())
	if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, []string{builder, explorer, reviewer, hooks, skill}) {
		t.Fatalf("files = %q", got)
	}
	want := "---\nname: \"mh-builder\"\ndescription: \"" + harness.BuilderDescription + "\"\nmodel: \"gemini-\\\"x\\\"\"\n" +
		`tools: ["read_file", "write_file", "edit_file", "run_command", "manage_task", "send_message"]` + "\n---\n\nBuild.\n"
	if got := string(files[builder]); got != want {
		t.Errorf("builder = %q\nwant %q", got, want)
	}
	// An empty model is written as inherit.
	want = "---\nname: \"mh-explorer\"\ndescription: \"" + harness.ExplorerDescription + "\"\nmodel: \"inherit\"\n" +
		`tools: ["read_file", "run_command", "send_message"]` + "\n---\n\nExplore.\n"
	if got := string(files[explorer]); got != want {
		t.Errorf("explorer = %q\nwant %q", got, want)
	}
	want = "---\nname: \"mh-reviewer\"\ndescription: \"" + harness.ReviewerDescription + "\"\nmodel: \"inherit\"\n" +
		`tools: ["read_file", "run_command", "send_message"]` + "\n---\n\nReview.\n"
	if got := string(files[reviewer]); got != want {
		t.Errorf("reviewer = %q\nwant %q", got, want)
	}
	want = `{
  "mh": {
    "SessionStart":  [{"type": "command", "command": "mh hook session-start agy", "timeout": 10}],
    "PreInvocation": [{"type": "command", "command": "mh hook model-call agy", "timeout": 10}],
    "PreToolUse":    [{"matcher": "run_command", "hooks": [{"type": "command", "command": "mh hook pre-tool agy", "timeout": 10}]}],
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

func TestWriteTaskFiles(t *testing.T) {
	e := testutil.Env(t)
	dir := t.TempDir()
	taskFile := task.FilePath(dir)
	if err := os.MkdirAll(filepath.Dir(taskFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(taskFile, []byte("schema = 2\nname = \"t1\"\n[roles.coordinator]\nharness = \"agy\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	in := harness.Launch{Task: "t1", TaskDir: dir, Version: "1.2.3"}
	path := func(name string) string {
		if name == "hooks.json" {
			return filepath.Join(dir, ".agents", name)
		}
		return filepath.Join(dir, ".agents", "agents", name)
	}
	write := func(builder string, wantChanged bool) {
		t.Helper()
		l, err := config.Load(context.Background(), config.Options{Sets: []string{"roles.coordinator.harness=agy",
			"roles.builder.model=" + builder, "roles.explorer.model="}})
		if err != nil {
			t.Fatal(err)
		}
		res, err := Harness{}.WriteTaskFiles(context.Background(), l, in)
		if err != nil || res.DefinitionsChanged != wantChanged || len(res.Warnings) > 0 {
			t.Errorf("%+v, %v; want changed %v", res, err, wantChanged)
		}
		for name, want := range map[string]string{
			"mh-builder.md":  "\nmodel: \"" + builder + "\"\ntools: " + builderTools + "\n---\n\n<!-- mh role builder, mh 1.2.3 -->\n",
			"mh-explorer.md": "\nmodel: \"inherit\"\ntools: " + explorerTools + "\n---\n\n<!-- mh role explorer, mh 1.2.3 -->\n",
			"mh-reviewer.md": "\nmodel: \"inherit\"\ntools: " + explorerTools + "\n---\n\n<!-- mh role reviewer, mh 1.2.3 -->\n",
			"hooks.json":     hooks,
		} {
			if b, err := os.ReadFile(path(name)); err != nil || !strings.Contains(string(b), want) {
				t.Errorf("%s = %q, %v; want %q in it", name, b, err, want)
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
	write("pro", false)
	write("pro", false)
	write("flash", true)
	// Only the definitions count as changed.
	if err := os.WriteFile(path("hooks.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	write("flash", false)
	if err := os.Remove(path("mh-builder.md")); err != nil {
		t.Fatal(err)
	}
	write("pro", false)

	for _, p := range others {
		if b, err := os.ReadFile(p); err != nil || string(b) != "mine" {
			t.Errorf("%s = %q, %v", p, b, err)
		}
	}
	entries := 0
	if err := filepath.WalkDir(filepath.Join(dir, ".agents"), func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			entries++
		}
		return err
	}); err != nil || entries != len(others)+5 {
		t.Errorf("%d files, %v", entries, err)
	}

	fail := func(wantErrs ...string) {
		t.Helper()
		l, err := config.Load(context.Background(), config.Options{})
		if err != nil {
			t.Fatal(err)
		}
		_, err = Harness{}.WriteTaskFiles(context.Background(), l, in)
		if err == nil {
			t.Fatal("no error")
		}
		lines := strings.Split(err.Error(), "\n")
		if !slices.EqualFunc(lines, wantErrs, strings.HasPrefix) {
			t.Errorf("error %q, want lines starting with %q", err, wantErrs)
		}
	}
	const definitionsErr, fixedErr = "generating agy's subagent definitions: ", "generating agy's hooks and skill: "
	agents := filepath.Join(dir, ".agents")
	if err := os.RemoveAll(agents); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agents, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	fail(definitionsErr, fixedErr)

	// A customization that can't be read stops the definitions, not the gate hook and the skill.
	if err := os.Remove(agents); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(agents, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path("hooks.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	custom := filepath.Join(filepath.Dir(e.ConfigFile), "roles", "builder.d")
	if err := os.MkdirAll(filepath.Dir(custom), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(custom, []byte("a file, not a folder"), 0o644); err != nil {
		t.Fatal(err)
	}
	fail(definitionsErr)
	for rel, want := range fixedFiles() {
		if b, err := os.ReadFile(filepath.Join(dir, rel)); err != nil || string(b) != string(want) {
			t.Errorf("with a broken customization: %s = %q, %v", rel, b, err)
		}
	}
	if _, err := os.Stat(path("mh-builder.md")); !os.IsNotExist(err) {
		t.Errorf("with a broken customization: mh-builder.md: %v", err)
	}
}

func TestCheckTaskFiles(t *testing.T) {
	e := testutil.Env(t)
	ctx := context.Background()
	dir := filepath.Join(e.Root, "tasks", "t1")
	put := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(task.FilePath(dir), "schema = 2\nname = \"t1\"\n[roles.coordinator]\nharness = \"agy\"\n")
	in := harness.Launch{Task: "t1", TaskDir: dir, Version: "1.2.3"}
	l, err := config.Load(ctx, config.Options{Sets: []string{"roles.coordinator.harness=agy", "roles.builder.model=pro", "roles.explorer.model="}})
	if err != nil {
		t.Fatal(err)
	}
	check := func(name string, want ...string) {
		t.Helper()
		before := testutil.Tree(t, e.Root)
		stale, warnings, err := Harness{}.CheckTaskFiles(ctx, l, in)
		if err != nil || !slices.Equal(stale, want) || len(warnings) != 0 {
			t.Errorf("%s: stale %q, warnings %+v, %v; want %q", name, stale, warnings, err, want)
		}
		if after := testutil.Tree(t, e.Root); !maps.Equal(before, after) {
			t.Errorf("%s: the check changed files: %v\nwas %v", name, after, before)
		}
	}
	write := func() {
		t.Helper()
		if _, err := (Harness{}).WriteTaskFiles(ctx, l, in); err != nil {
			t.Fatal(err)
		}
	}
	definitions := []string{filepath.Join(agentsDir, "mh-builder.md"), filepath.Join(agentsDir, "mh-explorer.md"), filepath.Join(agentsDir, "mh-reviewer.md")}
	fixed := slices.Sorted(maps.Keys(fixedFiles()))
	all := slices.Concat(definitions, fixed)
	check("nothing written", all...)
	write()
	check("up to date")
	for _, rel := range all {
		put(filepath.Join(dir, rel), "changed")
		check("changed "+rel, rel)
		write()
		if err := os.Remove(filepath.Join(dir, rel)); err != nil {
			t.Fatal(err)
		}
		check("deleted "+rel, rel)
		write()
	}
	in.Version = "1.2.4"
	check("another version", definitions...)

	// A customization that can't be read doesn't stop the check of the other files.
	put(filepath.Join(filepath.Dir(e.ConfigFile), "roles", "builder.d"), "a file, not a folder")
	put(filepath.Join(dir, fixed[0]), "changed")
	stale, _, err := Harness{}.CheckTaskFiles(ctx, l, in)
	if err == nil || !strings.HasPrefix(err.Error(), "checking agy's subagent definitions: ") || !slices.Equal(stale, fixed[:1]) {
		t.Errorf("a broken customization: stale %q, %v", stale, err)
	}
}

func TestContinueCommand(t *testing.T) {
	e := testutil.Env(t)
	writeTranscript(t, inBrain(e, "c-1", transcriptName), typed("hi"), reply("ok"))
	writeTranscript(t, inBrain(e, "c-2", transcriptName), typed("hi"), reply("ok"))
	writeTranscript(t, inBrain(e, "c-cleared", transcriptName), typed("hi"))
	recorded := writeTranscript(t, filepath.Join(e.Root, "elsewhere", transcriptName), typed("hi"), reply("ok"))

	configured := &config.Config{
		Models:    map[string]config.Model{"strongest": {ID: "gemini-x"}},
		Roles:     config.Roles{Coordinator: config.CoordinatorRole{Harness: "agy", Model: "strongest", Effort: "high"}},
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
