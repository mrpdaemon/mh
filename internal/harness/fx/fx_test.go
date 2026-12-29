package fx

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

const (
	skillFile     = ".agents/skills/mh-new-task/SKILL.md"
	builderFile   = ".fx/agents/mh-builder/profile.json"
	builderPrompt = ".fx/agents/mh-builder/prompt.md"
)

var (
	fixedPaths    = []string{skillFile, ".fx/agents/mh-runner/profile.json", ".fx/agents/mh-runner/prompt.md"}
	subagentPaths = []string{builderFile, builderPrompt, ".fx/agents/mh-explorer/profile.json", ".fx/agents/mh-explorer/prompt.md",
		".fx/agents/mh-reviewer/profile.json", ".fx/agents/mh-reviewer/prompt.md"}
)

func sorted(lists ...[]string) []string { return slices.Sorted(slices.Values(slices.Concat(lists...))) }

func TestCommand(t *testing.T) {
	const prompt = `$mh-new-task ABC-12 it's "urgent"`
	args := map[string]*config.Harness{"fx": {LaunchArgs: []string{"--permission-mode", "ask"}}}
	for _, c := range []struct {
		name          string
		model, effort string
		harnesses     map[string]*config.Harness
		source        string
		want          []string
	}{
		{"everything", "strongest", "high", args, "  ABC-12 it's\t\"urgent\"\n",
			[]string{"fx", "--model", "some/model", "--effort", "high", "--permission-mode", "ask", prompt}},
		{"nothing", "", "", nil, "", []string{"fx", "$mh-new-task"}},
		{"effort without a model", "unset", "high", nil, "", []string{"fx", "--effort", "high", "$mh-new-task"}},
		{"model without effort", "other/model", "", nil, "", []string{"fx", "--model", "other/model", "$mh-new-task"}},
	} {
		l := &config.Loaded{Config: &config.Config{
			Models:    map[string]config.Model{"strongest": {ID: "some/model"}, "unset": {}},
			Roles:     config.Roles{Coordinator: config.CoordinatorRole{Harness: "fx", Model: c.model, Effort: c.effort}},
			Harnesses: c.harnesses,
		}}
		got, err := Harness{}.Command(l, harness.Launch{Source: c.source})
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, %v\nwant %q", c.name, got, err, c.want)
		}
	}
}

func TestProfiles(t *testing.T) {
	files := Profiles(harness.Subagents{
		Builder:  &harness.Subagent{Model: `some/"model"`, Effort: "low", Prompt: "Build <this>.\n"},
		Explorer: &harness.Subagent{Prompt: "Explore.\n"},
		Reviewer: &harness.Subagent{Effort: "high", Prompt: "Review.\n"},
	})
	want := map[string]string{
		builderFile: `{
  "description": "Implements one step of an mh task's design in the task's worktrees.",
  "model": "some/\"model\"",
  "effort": "low",
  "tools": [
    "*",
    "!subagent"
  ],
  "prompt": "append"
}
`,
		builderPrompt: "Build <this>.\n",
		// fx refuses a profile with an empty model or effort.
		".fx/agents/mh-explorer/profile.json": `{
  "description": "Answers one research question for an mh task. Read-only: never edits files.",
  "tools": [
    "*",
    "!subagent",
    "!write_file",
    "!edit_file",
    "!install_skill"
  ],
  "prompt": "append"
}
`,
		".fx/agents/mh-explorer/prompt.md": "Explore.\n",
		".fx/agents/mh-reviewer/profile.json": `{
  "description": "Reviews one change of an mh task and hands the findings to mh. Read-only: never edits files.",
  "effort": "high",
  "tools": [
    "*",
    "!subagent",
    "!write_file",
    "!edit_file",
    "!install_skill"
  ],
  "prompt": "append"
}
`,
		".fx/agents/mh-reviewer/prompt.md": "Review.\n",
	}
	if len(files) != len(want) {
		t.Errorf("files = %q", slices.Sorted(maps.Keys(files)))
	}
	for rel, content := range want {
		if got := string(files[rel]); got != content {
			t.Errorf("%s = %q\nwant %q", rel, got, content)
		}
	}
	if files := Profiles(harness.Subagents{}); len(files) != 0 {
		t.Errorf("without subagents: %q", slices.Sorted(maps.Keys(files)))
	}
}

func TestFixedFiles(t *testing.T) {
	files := fixedFiles()
	if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, fixedPaths) {
		t.Fatalf("files = %q", got)
	}
	skill := string(files[skillFile])
	const header = "---\nname: \"mh-new-task\"\ndescription: \"Only when the user types $mh-new-task: "
	if !strings.HasPrefix(skill, header) {
		t.Errorf("skill = %q", skill)
	}
	for _, s := range []string{
		"Run `mh role coordinator`", "`bytes omitted`", "`read_tool_result`", "If the command fails, stop", "text after `$mh-new-task`",
	} {
		if !strings.Contains(skill, s) {
			t.Errorf("skill lacks %q:\n%s", s, skill)
		}
	}
	var p map[string]any
	if err := json.Unmarshal(files[".fx/agents/mh-runner/profile.json"], &p); err != nil {
		t.Fatal(err)
	}
	if keys := slices.Sorted(maps.Keys(p)); !slices.Equal(keys, []string{"description", "prompt", "tools"}) || p["prompt"] != "append" {
		t.Errorf("runner's profile = %v", p)
	}
	if !slices.Equal(runnerTools, []string{"shell", "read_tool_result"}) {
		t.Errorf("runner's tools = %q", runnerTools)
	}
	runner := string(files[".fx/agents/mh-runner/prompt.md"])
	for _, s := range []string{
		"anything other than a single `mh agent run` command", "`Not done: I only run mh agent run commands. Send this to the builder instead.`",
		"no `timeout_ms`", "never with `tty=true`", "`mh: still running after 5m` only means", "action `interact`, the same `session_id`, `yield_time_ms` 300000", "never end your turn while it runs", "`exit code: <n>`",
	} {
		if !strings.Contains(runner, s) {
			t.Errorf("runner's prompt lacks %q:\n%s", s, runner)
		}
	}
}

// fxTask returns the folder of a task with an fx coordinator. load reads the
// config with the given roles.
func fxTask(t *testing.T) (e *testutil.Environment, dir string, load func(sets ...string) (*config.Loaded, error)) {
	t.Helper()
	e = testutil.Env(t)
	dir = filepath.Join(e.Root, "tasks", "t1")
	put(t, task.FilePath(dir), "schema = 2\nname = \"t1\"\n[roles.coordinator]\nharness = \"fx\"\n")
	return e, dir, func(sets ...string) (*config.Loaded, error) {
		base := []string{"roles.coordinator.harness=fx", "roles.builder.model=", "roles.explorer.model=", "roles.reviewer.harness="}
		return config.Load(context.Background(), config.Options{Sets: append(base, sets...)})
	}
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// generated returns the paths of the files in the task folder, without .mh.
func generated(t *testing.T, dir string) []string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == task.MetaDir {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		paths = append(paths, rel)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

func mustLoad(t *testing.T, load func(...string) (*config.Loaded, error), sets ...string) *config.Loaded {
	t.Helper()
	l, err := load(sets...)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestWriteTaskFiles(t *testing.T) {
	e, dir, load := fxTask(t)
	in := harness.Launch{Task: "t1", TaskDir: dir, Version: "1.2.3"}
	read := func(rel string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	write := func(wantChanged bool, sets ...string) {
		t.Helper()
		res, err := Harness{}.WriteTaskFiles(context.Background(), mustLoad(t, load, sets...), in)
		if err != nil || res.DefinitionsChanged != wantChanged || len(res.Warnings) > 0 {
			t.Errorf("%q: %+v, %v; want changed %v", sets, res, err, wantChanged)
		}
	}
	mine := []string{".agents/skills/mh-new-task/extra.md", ".fx/agents/mine/profile.json", ".fx/agents/mh-builder/extra.md"}
	for _, rel := range mine {
		put(t, filepath.Join(dir, rel), "mine")
	}

	write(false, "roles.builder.model=some/model", "roles.builder.effort=low")
	if got, want := generated(t, dir), sorted(fixedPaths, subagentPaths, mine); !slices.Equal(got, want) {
		t.Errorf("files = %q\nwant %q", got, want)
	}
	if got := read(builderFile); !strings.Contains(got, `"model": "some/model",`+"\n  "+`"effort": "low",`) {
		t.Errorf("builder = %s", got)
	}
	// The reviewer's effort is high by default.
	if got := read(".fx/agents/mh-reviewer/profile.json"); strings.Contains(got, `"model"`) || !strings.Contains(got, `"effort": "high"`) {
		t.Errorf("reviewer = %s", got)
	}
	for _, role := range []string{"builder", "explorer", "reviewer"} {
		if got := read(".fx/agents/mh-" + role + "/prompt.md"); !strings.HasPrefix(got, "<!-- mh role "+role+", mh 1.2.3 -->\n") {
			t.Errorf("%s's prompt = %q", role, got)
		}
	}
	write(false, "roles.builder.model=some/model", "roles.builder.effort=low")
	write(true, "roles.builder.model=other/model")
	// Only the roles' profiles count as changed.
	put(t, filepath.Join(dir, skillFile), "old")
	write(false, "roles.builder.model=other/model")
	if got := read(skillFile); got != string(fixedFiles()[skillFile]) {
		t.Errorf("skill = %q", got)
	}
	for _, rel := range mine {
		if got := read(rel); got != "mine" {
			t.Errorf("%s = %q", rel, got)
		}
	}

	// A customization that can't be read stops the roles' profiles, not the rest.
	for _, folder := range []string{".agents", ".fx"} {
		if err := os.RemoveAll(filepath.Join(dir, folder)); err != nil {
			t.Fatal(err)
		}
	}
	put(t, filepath.Join(filepath.Dir(e.ConfigFile), "roles", "builder.d"), "a file, not a folder")
	_, err := Harness{}.WriteTaskFiles(context.Background(), mustLoad(t, load), in)
	if err == nil || !strings.HasPrefix(err.Error(), "generating fx's subagent profiles: ") || strings.Contains(err.Error(), "\n") {
		t.Errorf("a broken customization: %v", err)
	}
	if got := generated(t, dir); !slices.Equal(got, fixedPaths) {
		t.Errorf("with a broken customization: %q", got)
	}

	if err := os.RemoveAll(filepath.Join(dir, ".agents")); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, ".agents"), "")
	_, err = Harness{}.WriteTaskFiles(context.Background(), mustLoad(t, load), in)
	if err == nil || !strings.Contains(err.Error(), "\ngenerating fx's skill and mh-runner profile: ") {
		t.Errorf("a file in place of .agents: %v", err)
	}
}

func TestCheckTaskFiles(t *testing.T) {
	e, dir, load := fxTask(t)
	ctx := context.Background()
	in := harness.Launch{Task: "t1", TaskDir: dir, Version: "1.2.3"}
	l := mustLoad(t, load)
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
	all := sorted(fixedPaths, subagentPaths)
	check("nothing written", all...)
	if _, err := (Harness{}).WriteTaskFiles(ctx, l, in); err != nil {
		t.Fatal(err)
	}
	check("up to date")
	for _, rel := range all {
		path := filepath.Join(dir, rel)
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		put(t, path, "changed")
		check("changed "+rel, rel)
		put(t, path, string(content))
	}
	in.Version = "1.2.4"
	check("another version", ".fx/agents/mh-builder/prompt.md", ".fx/agents/mh-explorer/prompt.md", ".fx/agents/mh-reviewer/prompt.md")

	// A customization that can't be read doesn't stop the check of the other files.
	put(t, filepath.Join(filepath.Dir(e.ConfigFile), "roles", "builder.d"), "a file, not a folder")
	put(t, filepath.Join(dir, skillFile), "changed")
	stale, _, err := Harness{}.CheckTaskFiles(ctx, l, in)
	if err == nil || !strings.HasPrefix(err.Error(), "checking fx's subagent profiles: ") || !slices.Equal(stale, []string{skillFile}) {
		t.Errorf("a broken customization: stale %q, %v", stale, err)
	}
}

func TestRemoveGeneratedFiles(t *testing.T) {
	_, dir, load := fxTask(t)
	ctx := context.Background()
	in := harness.Launch{Task: "t1", TaskDir: dir, Version: "1.2.3"}
	write := func(l *config.Loaded) {
		t.Helper()
		if _, err := (Harness{}).WriteTaskFiles(ctx, l, in); err != nil {
			t.Fatal(err)
		}
	}
	write(mustLoad(t, load))

	// Once the builder is a process, its files are still listed, without content.
	l := mustLoad(t, load, "roles.builder.harness=fake")
	write(l)
	files, err := Harness{}.GeneratedFiles(ctx, l, in)
	if got := slices.Sorted(maps.Keys(files)); err != nil || !slices.Equal(got, sorted(fixedPaths, subagentPaths)) {
		t.Fatalf("GeneratedFiles = %q, %v", got, err)
	}
	leftover := maps.Clone(files)
	maps.DeleteFunc(leftover, func(_ string, content []byte) bool { return content != nil })
	if got := slices.Sorted(maps.Keys(leftover)); !slices.Equal(got, []string{builderFile, builderPrompt}) {
		t.Fatalf("without content: %q", got)
	}
	removed, warnings := harness.RemoveGenerated(dir, leftover, nil)
	if !slices.Equal(removed, []string{builderFile, builderPrompt}) || len(warnings) > 0 {
		t.Errorf("the builder's: removed %q, warnings %q", removed, warnings)
	}
	if _, err := os.Stat(filepath.Join(dir, ".fx", "agents", "mh-builder")); !os.IsNotExist(err) {
		t.Errorf("the builder's folder: %v", err)
	}

	mine := ".fx/agents/mine/profile.json"
	put(t, filepath.Join(dir, mine), "{}")
	if _, warnings := harness.RemoveGenerated(dir, files, nil); len(warnings) > 0 {
		t.Errorf("warnings %q", warnings)
	}
	if got := generated(t, dir); !slices.Equal(got, []string{mine}) {
		t.Errorf("left %q", got)
	}
}

// A builder's model left over from a Claude Code coordinator is a config error, not a broken profile.
func TestLeftoverModel(t *testing.T) {
	e, _, load := fxTask(t)
	l, err := load("roles.builder.model=strongest")
	want := "roles.builder: can't be a subagent, since its model \"opus\" is another harness's model name; use an ID from `fx models`, " +
		"such as <provider>/<model>, or an empty value for the coordinator's model " +
		`(roles.builder.model = "strongest" from --set; models.strongest = "opus" from ` + testutil.ProfileFile(e) + `; roles.coordinator.harness = "fx" from --set)`
	if err == nil || err.Error() != want {
		t.Errorf("%+v, %v", l, err)
	}
}

func TestNoConversations(t *testing.T) {
	h, in := Harness{}, harness.Launch{Task: "t1", Continue: true}
	earlier := []harness.Conversation{{ID: "c-1"}}
	argv, err := h.ContinueCommand(&config.Loaded{Config: &config.Config{}}, in, earlier, nil)
	if argv != nil || err == nil || !strings.HasPrefix(err.Error(), "nothing to continue: ") || !strings.Contains(err.Error(), "mh task run t1 ") {
		t.Errorf("ContinueCommand = %q, %v", argv, err)
	}
	if c, err := h.FirstReplied("", earlier); c != nil || err != nil {
		t.Errorf("FirstReplied = %+v, %v", c, err)
	}
	for _, c := range []harness.Conversation{{}, earlier[0]} {
		if found, err := h.FindTranscript("", c); found != nil || err == nil {
			t.Errorf("FindTranscript(%+v) = %+v, %v", c, found, err)
		}
	}
	if tr, err := h.Condense(strings.NewReader("")); tr != nil || err == nil {
		t.Errorf("Condense = %+v, %v", tr, err)
	}
}
