package claudecode

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

func TestDefinitions(t *testing.T) {
	definitions := func(builderEffort, explorerEffort string) map[string]string {
		files := map[string]string{}
		for rel, content := range Definitions(harness.Subagents{
			Builder:  &harness.Subagent{Model: "claude-opus-5-6", Effort: builderEffort, Prompt: "Build.\n"},
			Explorer: &harness.Subagent{Model: "haiku", Effort: explorerEffort, Prompt: "Explore.\n"},
			Reviewer: &harness.Subagent{Effort: explorerEffort, Prompt: "Review.\n"},
		}) {
			files[rel] = string(content)
		}
		return files
	}
	want := func(builderEffort, explorerEffort string) map[string]string {
		return map[string]string{
			".claude/agents/mh-builder.md": "---\nname: mh-builder\ndescription: \"" + harness.BuilderDescription + "\"\n" +
				"model: \"claude-opus-5-6\"\n" + builderEffort + "disallowedTools: Agent\n---\n\nBuild.\n",
			".claude/agents/mh-explorer.md": "---\nname: mh-explorer\ndescription: \"" + harness.ExplorerDescription + "\"\n" +
				"model: \"haiku\"\n" + explorerEffort + "disallowedTools: Edit, Write, NotebookEdit, Agent\n---\n\nExplore.\n",
			".claude/agents/mh-reviewer.md": "---\nname: mh-reviewer\ndescription: \"" + harness.ReviewerDescription + "\"\n" +
				"model: \"inherit\"\n" + explorerEffort + "disallowedTools: Edit, Write, NotebookEdit, Agent\n---\n\nReview.\n",
		}
	}
	for _, c := range []struct{ got, want map[string]string }{
		{definitions("", ""), want("", "")},
		{definitions("low", ""), want("effort: \"low\"\n", "")},
		{definitions("max", "high"), want("effort: \"max\"\n", "effort: \"high\"\n")},
	} {
		if !maps.Equal(c.got, c.want) {
			t.Errorf("got  %q\nwant %q", c.got, c.want)
		}
	}
}

func TestWriteTaskFiles(t *testing.T) {
	e := testutil.Env(t)
	ctx := context.Background()
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(e.Root, "tasks", "t1")
	roles := filepath.Join(filepath.Dir(e.ConfigFile), "roles")
	write(e.ConfigFile, "[models]\ncheap = \"claude-haiku-5-5\"\n")
	// As recorded from a profile.
	write(task.FilePath(dir), "schema = 2\nname = \"t1\"\n[roles.coordinator]\nharness = \"claude-code\"\n[roles.builder]\nmodel = \"claude-sonnet-5-6\"\neffort = \"low\"\n[roles.explorer]\nmodel = \"cheap\"\neffort = \"max\"\n"+
		"[[worktrees]]\ndir = \"app-dir\"\nrepo = \"app\"\nbranch = \"t1\"\nbase = \"origin/main\"\n")
	write(filepath.Join(roles, "builder.d", "house.md"), "House rules.\n")
	write(filepath.Join(roles, "nobody.md"), "x\n")
	mine := filepath.Join(dir, ".claude", "agents", "mine.md")
	write(mine, "mine")

	run := func(wantChanged bool) {
		t.Helper()
		l, err := config.Load(ctx, config.Options{})
		if err != nil {
			t.Fatal(err)
		}
		f, err := task.Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		if l, err = task.Config(ctx, l, dir, f); err != nil {
			t.Fatal(err)
		}
		res, err := Harness{}.WriteTaskFiles(ctx, l, harness.Launch{Task: "t1", TaskDir: dir, Version: "1.2.3"})
		if err != nil || res.DefinitionsChanged != wantChanged {
			t.Errorf("%+v, %v; want changed %v", res, err, wantChanged)
		}
		// Both roles' prompts report it.
		if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "nobody.md is ignored") {
			t.Errorf("warnings %q", res.Warnings)
		}
	}
	read := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, ".claude", "agents", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	run(false)
	builder, explorer := read("mh-builder.md"), read("mh-explorer.md")
	for _, want := range []string{
		"\nmodel: \"claude-sonnet-5-6\"\neffort: \"low\"\n", "\n---\n\n<!-- mh role builder, mh 1.2.3 -->\n", "`t1` in `" + dir + "`",
		"the notes file your brief names", "\n- **Worktree:** the brief names it.\n", "\n<!-- from roles/builder.d/house.md -->\nHouse rules.\n",
	} {
		if !strings.Contains(builder, want) {
			t.Errorf("the builder lacks %q:\n%s", want, builder)
		}
	}
	if !strings.Contains(explorer, "\nmodel: \"claude-haiku-5-5\"\neffort: \"max\"\n") || !strings.Contains(explorer, "<!-- mh role explorer, mh 1.2.3 -->") ||
		strings.Contains(explorer, "House rules") {
		t.Errorf("explorer:\n%s", explorer)
	}
	if strings.Contains(builder+explorer, "app-dir") {
		t.Error("a definition lists the worktrees")
	}
	run(false)

	write(filepath.Join(roles, "builder.d", "house.md"), "New rules.\n")
	run(true)
	if !strings.Contains(read("mh-builder.md"), "New rules.") || read("mh-explorer.md") != explorer {
		t.Error("a changed customization should update only the builder")
	}
	if err := os.Remove(filepath.Join(dir, ".claude", "agents", "mh-explorer.md")); err != nil {
		t.Fatal(err)
	}
	run(false)
	if read("mh-explorer.md") != explorer || read("mine.md") != "mine" {
		t.Error("the explorer wasn't restored, or another file changed")
	}

	if err := os.RemoveAll(filepath.Join(dir, ".claude")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(dir, ".claude"), "")
	l, err := config.Load(ctx, config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = Harness{}.WriteTaskFiles(ctx, l, harness.Launch{Task: "t1", TaskDir: dir})
	if err == nil || !strings.HasPrefix(err.Error(), "generating Claude Code's subagent definitions: ") {
		t.Errorf("with a file at .claude: %v", err)
	}
}
