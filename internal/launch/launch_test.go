package launch

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness"
	"github.com/mrpdaemon/mh/internal/runner"
	registry "github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

type stubHarness struct {
	harness.Interactive    // nil: for the methods no test calls
	prepareErr, commandErr error
	calls                  []string
	model                  string // the coordinator model Command saw
	files                  harness.TaskFiles
	filesErr               error
	stale                  []string
}

func (*stubHarness) Name() string { return "stub" }

func (h *stubHarness) Prepare(context.Context, *config.Loaded, harness.Launch) error {
	h.calls = append(h.calls, "prepare")
	return h.prepareErr
}

func (h *stubHarness) WriteTaskFiles(_ context.Context, l *config.Loaded, in harness.Launch) (harness.TaskFiles, error) {
	h.model = l.Config.Roles.Coordinator.Model
	h.calls = append(h.calls, "files "+in.Version)
	return h.files, h.filesErr
}

func (h *stubHarness) CheckTaskFiles(_ context.Context, l *config.Loaded, in harness.Launch) (stale []string, warnings []harness.FileWarning, err error) {
	h.model = l.Config.Roles.Coordinator.Model
	h.calls = append(h.calls, "check "+in.Version)
	return h.stale, []harness.FileWarning{{Text: "left alone", Unreadable: true}}, h.filesErr
}

func (h *stubHarness) Command(l *config.Loaded, in harness.Launch) ([]string, error) {
	h.model = l.Config.Roles.Coordinator.Model
	h.calls = append(h.calls, "command")
	return []string{"stub", in.Source, in.Version}, h.commandErr
}

func (h *stubHarness) ContinueCommand(_ *config.Loaded, in harness.Launch, earlier []harness.Conversation, live []string) ([]string, error) {
	h.calls = append(h.calls, "continue")
	return []string{"stub", in.Task, fmt.Sprint(earlier), strings.Join(live, " ")}, h.commandErr
}

func writeTask(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, task.MetaDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(task.FilePath(dir), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCoordinator(t *testing.T) {
	testutil.Env(t)
	h := &stubHarness{files: harness.TaskFiles{Warnings: []string{"careful"}}}
	remove := Register(h)
	t.Cleanup(remove)
	t.Cleanup(config.RegisterInteractive("stub", config.InteractiveHarness{
		Rule:         func(m string) (string, error) { return m, nil },
		DefaultModel: "stub-model",
		Subagents:    true,
	}))
	ctx := context.Background()
	l, err := config.Load(ctx, config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	// The harness comes from task.toml; the config's is claude-code.
	dir := t.TempDir()
	writeTask(t, dir, "schema = 2\nname = \"x\"\n[roles.coordinator]\nharness = \"stub\"\n")
	in := harness.Launch{Task: "ABC-1-x", TaskDir: dir, Source: "ABC-1", Version: "1.2.3"}
	for _, submit := range []bool{true, false} {
		h.calls = nil
		got, warnings, err := Coordinator(ctx, l, in, submit)
		want := runner.SessionSpec{
			Task: "ABC-1-x", TaskDir: dir, Session: "home",
			Env:          map[string]string{"MH_TASK": "ABC-1-x", "MH_TASK_DIR": dir},
			AgentEnv:     map[string]string{"MH_ROLE": "coordinator"},
			AgentCommand: []string{"stub", "ABC-1", "1.2.3"},
			Submit:       submit,
		}
		if err != nil || !reflect.DeepEqual(got, want) || !slices.Equal(warnings, h.files.Warnings) {
			t.Errorf("submit %v: %+v, %q, %v\nwant %+v", submit, got, warnings, err, want)
		}
		if !slices.Equal(h.calls, []string{"command", "prepare", "files 1.2.3"}) {
			t.Errorf("submit %v: calls = %v", submit, h.calls)
		}
		if h.model != "stub-model" {
			t.Errorf("submit %v: model %q", submit, h.model)
		}
	}

	h.calls = nil
	idle, err := Idle(ctx, l, in)
	want := runner.SessionSpec{
		Task: "ABC-1-x", TaskDir: dir, Session: "home",
		Env:      map[string]string{"MH_TASK": "ABC-1-x", "MH_TASK_DIR": dir},
		AgentEnv: map[string]string{"MH_ROLE": "coordinator"},
	}
	if err != nil || !reflect.DeepEqual(idle, want) || len(h.calls) != 0 {
		t.Errorf("Idle: %+v, %v, calls %v\nwant %+v", idle, err, h.calls, want)
	}

	writeTask(t, dir, "schema = 2\nname = \"x\"\nproject = \"p\"\n[roles.coordinator]\nharness = \"stub\"\n")
	for layout, want := range map[string]string{config.LayoutPerProject: "p", config.LayoutSingle: "mh"} {
		l, err := config.Load(ctx, config.Options{Sets: []string{"runner.tmux.layout=" + layout}})
		if err != nil {
			t.Fatal(err)
		}
		if got, _, err := Coordinator(ctx, l, in, true); err != nil || got.Session != want {
			t.Errorf("%s: session %q, %v; want %q", layout, got.Session, err, want)
		}
	}
	for split, want := range map[string]bool{config.SplitSideBySide: false, config.SplitStacked: true} {
		l, err := config.Load(ctx, config.Options{Sets: []string{"runner.tmux.split=" + split}})
		if err != nil {
			t.Fatal(err)
		}
		if got, _, err := Coordinator(ctx, l, in, true); err != nil || got.Stacked != want {
			t.Errorf("%s: Coordinator has Stacked %v, %v", split, got.Stacked, err)
		}
		if got, err := Idle(ctx, l, in); err != nil || got.Stacked != want {
			t.Errorf("%s: Idle has Stacked %v, %v", split, got.Stacked, err)
		}
	}

	needs, err := config.Load(ctx, config.Options{Sets: []string{
		"services.s1.check=true", "services.s2.check=true", "services.unused.check=true",
		"models.local.id=sonnet", `models.local.needs=["s2"]`, "roles.explorer.model=local", `harnesses.stub.needs=["s1"]`,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got, _, err := Coordinator(ctx, needs, in, true); err != nil || !slices.Equal(got.Services, []string{"s1", "s2"}) {
		t.Errorf("services %q, %v", got.Services, err)
	}

	now := time.Now()
	putSession := func(id, harnessName, role string, active time.Time, ended bool) {
		t.Helper()
		err := registry.Update(dir, id, func(r *registry.Record, _ bool) (bool, error) {
			r.Harness, r.Transcript = harnessName, "/t/"+id
			r.Role, r.ActivitySince, r.Started = role, active, now.Add(-2*time.Hour)
			if ended {
				r.End("exit", active)
			}
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	putSession("s-1", "stub", registry.RoleCoordinator, now.Add(-time.Hour), true)
	putSession("s-2", "stub", registry.RoleCoordinator, now, true)
	putSession("s-3", "stub", registry.RoleExtra, now, true)
	putSession("s-4", "claude-code", "", now, false)
	putSession("s-5", "stub", registry.RoleCoordinator, now.Add(time.Minute), false)
	putSession("s-6", "claude-code", registry.RoleCoordinator, now.Add(time.Second), true)
	h.calls = nil
	cont := in
	cont.Continue = true
	got, _, err := Coordinator(ctx, l, cont, true)
	if want := []string{"stub", "ABC-1-x", "[{s-2 /t/s-2} {s-1 /t/s-1}]", "s-4 s-5"}; err != nil || !slices.Equal(got.AgentCommand, want) || !got.Submit ||
		!slices.Equal(h.calls, []string{"continue", "prepare", "files 1.2.3"}) {
		t.Errorf("Continue: %+v, %v, calls %v; want command %q", got, err, h.calls, want)
	}

	h.commandErr = errors.New("no command")
	h.calls = nil
	if _, _, err := Coordinator(ctx, l, cont, true); !errors.Is(err, h.commandErr) || !slices.Equal(h.calls, []string{"continue"}) {
		t.Errorf("failing ContinueCommand: %v, calls %v", err, h.calls)
	}
	if _, _, err := Coordinator(ctx, l, in, true); !errors.Is(err, h.commandErr) {
		t.Errorf("failing Command: %v", err)
	}
	h.commandErr, h.prepareErr, h.calls = nil, errors.New("not prepared"), nil
	if _, _, err := Coordinator(ctx, l, in, true); !errors.Is(err, h.prepareErr) || !slices.Equal(h.calls, []string{"command", "prepare"}) {
		t.Errorf("failing Prepare: %v, calls %v", err, h.calls)
	}
	h.prepareErr, h.filesErr = nil, errors.New("not written")
	if _, warnings, err := Coordinator(ctx, l, in, true); !errors.Is(err, h.filesErr) || !slices.Equal(warnings, h.files.Warnings) {
		t.Errorf("failing WriteTaskFiles: %v, warnings %q", err, warnings)
	}

	h.filesErr, h.files.DefinitionsChanged, h.model, h.calls = nil, true, "", nil
	files, err := WriteTaskFiles(ctx, l, in)
	if err != nil || !reflect.DeepEqual(files, h.files) || h.model != "stub-model" || !slices.Equal(h.calls, []string{"files 1.2.3"}) {
		t.Errorf("WriteTaskFiles: %+v, %v, model %q, calls %v", files, err, h.model, h.calls)
	}

	h.filesErr, h.stale, h.model, h.calls = errors.New("not checked"), []string{"a"}, "", nil
	stale, warnings, err := CheckTaskFiles(ctx, l, in)
	if !errors.Is(err, h.filesErr) || !slices.Equal(stale, h.stale) || !slices.Equal(warnings, []harness.FileWarning{{Text: "left alone", Unreadable: true}}) ||
		h.model != "stub-model" || !slices.Equal(h.calls, []string{"check 1.2.3"}) {
		t.Errorf("CheckTaskFiles: %q, %+v, %v, model %q, calls %v", stale, warnings, err, h.model, h.calls)
	}

	remove()
	if _, _, err := CheckTaskFiles(ctx, l, in); err == nil || !strings.Contains(err.Error(), `"stub"`) {
		t.Errorf("CheckTaskFiles with an unknown harness: %v", err)
	}
	if _, _, err := Coordinator(ctx, l, in, true); err == nil || !strings.Contains(err.Error(), `"stub"`) {
		t.Errorf("unknown harness: %v", err)
	}

	for _, content := range []string{
		"schema = 2\nname = \"x\"\n",
		"schema = 2\nname = \"x\"\n[roles.coordinator]\nharness = \"gone\"\n",
	} {
		writeTask(t, dir, content)
		if _, _, err := Coordinator(ctx, l, in, true); err == nil || !strings.Contains(err.Error(), task.FilePath(dir)) {
			t.Errorf("%q: %v", content, err)
		}
	}
}

// A launch starts what the coordinator and its subagents need, but not what a
// role that's a process does.
func TestServicesByRunMode(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()
	t.Cleanup(Register(&stubHarness{}))
	t.Cleanup(config.RegisterInteractive("stub", config.InteractiveHarness{
		Rule:      func(m string) (string, error) { return m, nil },
		Subagents: true,
	}))
	dir := t.TempDir()
	in := harness.Launch{Task: "x", TaskDir: dir}
	services := func(roles string) []string {
		t.Helper()
		writeTask(t, dir, "schema = 2\nname = \"x\"\n[roles.coordinator]\nharness = \"stub\"\n"+roles)
		l, err := config.Load(ctx, config.Options{Sets: []string{
			"services.s1.check=true", "services.s2.check=true", "services.fake.check=true", `harnesses.fake.needs=["fake"]`,
			"models.m1.id=one", `models.m1.needs=["s1"]`, "models.m2.id=two", `models.m2.needs=["s2"]`,
		}})
		if err != nil {
			t.Fatal(err)
		}
		spec, _, err := Coordinator(ctx, l, in, true)
		if err != nil {
			t.Fatal(err)
		}
		return spec.Services
	}
	const reviewer = "[roles.explorer]\nmodel = \"m1\"\n[roles.reviewer]\nharness = \"fake\"\nmodel = \"m2\"\n"
	if got := services(reviewer); !slices.Equal(got, []string{"s1"}) {
		t.Errorf("an explorer as a subagent and a reviewer as a process: %q", got)
	}
	const builder = "[roles.builder]\nharness = \"fake\"\nmodel = \"m1\"\n[roles.reviewer]\nharness = \"\"\nmodel = \"m2\"\n"
	if got := services(builder); !slices.Equal(got, []string{"s2"}) {
		t.Errorf("a builder as a process and a reviewer as a subagent: %q", got)
	}
}

// A process's definition isn't written, and one from before stays as it is.
func TestDefinitionsOnlyForSubagents(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()
	folders := map[string]string{"claude-code": filepath.Join(".claude", "agents"), "agy": filepath.Join(".agents", "agents")}
	for _, name := range config.InteractiveHarnesses() {
		dir := t.TempDir()
		in := harness.Launch{Task: "x", TaskDir: dir, Version: "1.2.3"}
		builder, explorer := filepath.Join(dir, folders[name], "mh-builder.md"), filepath.Join(dir, folders[name], "mh-explorer.md")
		write := func(roles string) (changed bool) {
			t.Helper()
			writeTask(t, dir, "schema = 2\nname = \"x\"\n[roles.coordinator]\nharness = \""+name+"\"\n"+roles)
			l, err := config.Load(ctx, config.Options{})
			if err != nil {
				t.Fatal(err)
			}
			res, err := WriteTaskFiles(ctx, l, in)
			if err != nil {
				t.Fatal(err)
			}
			if stale, _, err := CheckTaskFiles(ctx, l, in); err != nil || len(stale) > 0 {
				t.Errorf("%s: stale after writing: %q, %v", name, stale, err)
			}
			return res.DefinitionsChanged
		}
		exists := func(path string) bool {
			_, err := os.Stat(path)
			return err == nil
		}
		// A definition can't name this model in Claude Code.
		const process = "harness = \"fake\"\nmodel = \"any/model\"\n"

		if write("[roles.builder]\n" + process + "[roles.explorer]\n" + process); exists(builder) || exists(explorer) {
			t.Errorf("%s: wrote a process's definition", name)
		}
		if write("[roles.builder]\n" + process); exists(builder) || !exists(explorer) {
			t.Errorf("%s: want only the explorer's definition", name)
		}
		if err := os.WriteFile(builder, []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
		if write("[roles.builder]\n" + process) {
			t.Errorf("%s: a process's definition counts as changed", name)
		}
		if b, err := os.ReadFile(builder); err != nil || string(b) != "old" {
			t.Errorf("%s: a process's old definition is now %q, %v", name, b, err)
		}
		if !write("") {
			t.Errorf("%s: the old definition wasn't replaced once the builder is a subagent", name)
		}
	}
}

// The reviewer's definition is written only if it's a subagent, with inherit for no model.
func TestReviewerDefinition(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()
	for name, tt := range map[string]struct{ folder, model, effort, tools string }{
		"claude-code": {".claude", "claude-opus-5-6", "effort: \"max\"\n", "disallowedTools: Edit, Write, NotebookEdit, Agent\n"},
		"agy":         {".agents", "pro", "", `tools: ["read_file", "run_command", "send_message"]` + "\n"},
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, tt.folder, "agents", "mh-reviewer.md")
		write := func(reviewer string) string {
			t.Helper()
			writeTask(t, dir, "schema = 2\nname = \"x\"\n[roles.coordinator]\nharness = \""+name+"\"\n[roles.reviewer]\n"+reviewer)
			l, err := config.Load(ctx, config.Options{Sets: []string{"models.special=" + tt.model}})
			if err != nil {
				t.Fatal(err)
			}
			in := harness.Launch{Task: "x", TaskDir: dir, Version: "1.2.3"}
			if _, err := WriteTaskFiles(ctx, l, in); err != nil {
				t.Fatal(err)
			}
			if stale, _, err := CheckTaskFiles(ctx, l, in); err != nil || len(stale) > 0 {
				t.Errorf("%s: stale after writing: %q, %v", name, stale, err)
			}
			b, err := os.ReadFile(path)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			return string(b)
		}
		if got := write("harness = \"\"\nrun_as = \"process\"\n"); got != "" {
			t.Errorf("%s: a process has a definition:\n%s", name, got)
		}
		const body = "---\n\n<!-- mh role reviewer, mh 1.2.3 -->\n"
		for reviewer, want := range map[string]string{
			"harness = \"\"\nrun_as = \"subagent\"\neffort = \"\"\n":  "\nmodel: \"inherit\"\n" + tt.tools + body,
			"harness = \"\"\nmodel = \"special\"\neffort = \"max\"\n": "\nmodel: \"" + tt.model + "\"\n" + tt.effort + tt.tools + body,
		} {
			if got := write(reviewer); !strings.HasPrefix(got, "---\nname: ") || !strings.Contains(got, want) {
				t.Errorf("%s: with %q, want %q in\n%s", name, reviewer, want, got)
			}
		}
	}
}

// The generated files depend on what a subagent's role comes to, not on how it's written.
func TestTaskFilesWithTheRolesWrittenOut(t *testing.T) {
	e := testutil.Env(t)
	ctx := context.Background()
	for _, name := range config.InteractiveHarnesses() {
		dir := t.TempDir()
		writeTask(t, dir, "schema = 2\nname = \"x\"\n[roles.coordinator]\nharness = \""+name+"\"\n")
		in := harness.Launch{Task: "x", TaskDir: dir, Version: "1.2.3"}
		files := func(cfg string) (stale []string) {
			t.Helper()
			if err := os.WriteFile(e.ConfigFile, []byte(cfg), 0o644); err != nil {
				t.Fatal(err)
			}
			l, err := config.Load(ctx, config.Options{})
			if err != nil {
				t.Fatal(err)
			}
			if stale, _, err = CheckTaskFiles(ctx, l, in); err != nil {
				t.Fatal(err)
			}
			if _, err := WriteTaskFiles(ctx, l, in); err != nil {
				t.Fatal(err)
			}
			return stale
		}
		if stale := files(""); len(stale) == 0 {
			t.Errorf("%s: nothing was generated", name)
		}
		cfg := "[roles]\ncoordinator.harness = \"" + name + "\"\n"
		for _, role := range []string{"builder", "explorer"} {
			cfg += role + " = {harness = \"" + name + "\", effort = \"\", run_as = \"subagent\", timeout = \"1m\", permissions = \"auto\"}\n"
		}
		if stale := files(cfg); len(stale) > 0 {
			t.Errorf("%s: changed %q", name, stale)
		}
		// Only a harness whose subagents take an effort gets it, and only in that role's definition.
		stale := files(strings.Replace(cfg, `effort = ""`, `effort = "low"`, 1))
		if config.SubagentEffort(name) {
			if len(stale) != 1 || filepath.Base(stale[0]) != harness.BuilderAgent+".md" {
				t.Errorf("%s: a builder's effort changed %q, want only its definition", name, stale)
			}
		} else if len(stale) > 0 {
			t.Errorf("%s: a builder's effort changed %q, want nothing", name, stale)
		}
	}
}

func TestAgentUnset(t *testing.T) {
	testutil.Env(t)
	testutil.StubClaude(t)
	ctx := context.Background()
	for _, c := range []struct {
		harness string
		sets    []string
		want    []string
	}{
		{"agy", nil, testutil.SSHVars},
		{"agy", []string{"harnesses.agy.unset_env=[]"}, nil},
		{"claude-code", nil, nil},
		{"claude-code", []string{`harnesses.claude-code.unset_env=["X"]`}, []string{"X"}},
	} {
		// The config's coordinator is claude-code; the task's roles win.
		l, err := config.Load(ctx, config.Options{Sets: c.sets})
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		writeTask(t, dir, "schema = 2\nname = \"x\"\n[roles.coordinator]\nharness = \""+c.harness+"\"\n")
		got, _, err := Coordinator(ctx, l, harness.Launch{Task: "x", TaskDir: dir}, true)
		if err != nil || !slices.Equal(got.AgentUnset, c.want) {
			t.Errorf("%s %q: AgentUnset = %q, %v; want %q", c.harness, c.sets, got.AgentUnset, err, c.want)
		}
	}
}

func TestHarnessesMatchConfig(t *testing.T) {
	var got []string
	for _, h := range Harnesses() {
		got = append(got, h.Name())
	}
	slices.Sort(got)
	if want := config.InteractiveHarnesses(); !slices.Equal(got, want) {
		t.Errorf("launch has %v, config has %v", got, want)
	}
}

func TestPathWarning(t *testing.T) {
	testutil.Env(t)
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if got := FindPathMh(); got != (PathMh{}) {
		t.Errorf("without mh: %+v", got)
	}
	if got, want := PathWarning(), "mh is not on PATH, so the coordinator can't load its prompt"; got != want {
		t.Errorf("without mh: %q, want %q", got, want)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mh := filepath.Join(dir, "mh")
	if err := os.WriteFile(mh, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, want := FindPathMh(), (PathMh{Path: mh, Self: self}); got != want {
		t.Errorf("another mh: %+v, want %+v", got, want)
	}
	if got, want := PathWarning(), "the coordinator will run "+mh+", not this mh ("+self+")"; got != want {
		t.Errorf("another mh: %q, want %q", got, want)
	}
	if err := os.Remove(mh); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, mh); err != nil {
		t.Fatal(err)
	}
	if got, want := FindPathMh(), (PathMh{Path: mh, Self: self, Same: true}); got != want {
		t.Errorf("this mh through a symlink: %+v, want %+v", got, want)
	}
	if got := PathWarning(); got != "" {
		t.Errorf("this mh through a symlink: %q", got)
	}
}

func TestHarness(t *testing.T) {
	for _, name := range config.InteractiveHarnesses() {
		if h, err := Harness(name); err != nil || h.Name() != name {
			t.Errorf("%s: %v, %v", name, h, err)
		}
	}
	if h, err := Harness("gone"); h != nil || err == nil || !strings.Contains(err.Error(), `"gone"`) {
		t.Errorf("unknown harness: %v, %v", h, err)
	}
}

func TestEarlier(t *testing.T) {
	now := time.Now()
	record := func(id, harness, role string, age time.Duration) *registry.Record {
		return &registry.Record{ID: id, Harness: harness, Role: role, Transcript: "/t/" + id, ActivitySince: now.Add(-age)}
	}
	recs := []*registry.Record{
		record("a-old", "agy", registry.RoleCoordinator, 3*time.Hour),
		record("c-1", "claude-code", registry.RoleCoordinator, time.Hour),
		record("a-extra", "agy", registry.RoleExtra, 0),
		record("a-new", "agy", registry.RoleCoordinator, 2*time.Hour),
		record("a-caller", "agy", registry.RoleCoordinator, 0),
	}
	want := []harness.Conversation{{ID: "a-new", Transcript: "/t/a-new"}, {ID: "a-old", Transcript: "/t/a-old"}}
	if got := Earlier(recs, "agy", "", "a-caller"); !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if got := Earlier(recs, "stub"); len(got) != 0 {
		t.Errorf("another harness: %+v", got)
	}
}

func TestInteractiveCommand(t *testing.T) {
	testutil.Env(t)
	l, err := config.Load(context.Background(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range config.InteractiveHarnesses() {
		h, err := Harness(name)
		if err != nil {
			t.Fatal(err)
		}
		argv, err := h.Command(l, harness.Launch{Task: "x", TaskDir: t.TempDir()})
		if err != nil || argv[0] != config.InteractiveCommand(name) {
			t.Errorf("%s runs %q, %v; config says %q", name, argv, err, config.InteractiveCommand(name))
		}
	}
}

// Each harness's files go once the task has another one, whether or not mh has a
// record of them, although task.toml no longer has the roles they were made with.
func TestRemoveTaskFiles(t *testing.T) {
	e := testutil.Env(t)
	ctx := context.Background()
	const roles = "[roles.builder]\nmodel = \"special\"\n[roles.reviewer]\nharness = \"\"\n"
	names := config.InteractiveHarnesses()
	for i, name := range names {
		other := names[(i+1)%len(names)]
		for _, tt := range []struct {
			name    string
			change  func(dir, record string) error
			version string // that removes the files
			kept    int    // how many files stay
		}{
			{"recorded", nil, "1.2.3", 0},
			{"written by an older mh", nil, "1.2.4", 0},
			{"not recorded", func(_, record string) error { return os.Remove(record) }, "1.2.3", 0},
			{"not recorded, by an older mh", func(_, record string) error { return os.Remove(record) }, "1.2.4", 3},
			{"broken customization", func(string, string) error {
				return os.WriteFile(filepath.Join(filepath.Dir(e.ConfigFile), "roles", "builder.d"), []byte("not a folder"), 0o644)
			}, "1.2.3", 0},
		} {
			custom := filepath.Join(filepath.Dir(e.ConfigFile), "roles")
			if err := errors.Join(os.RemoveAll(custom), os.MkdirAll(custom, 0o755)); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			writeTask(t, dir, "schema = 2\nname = \"x\"\n[roles.coordinator]\nharness = \""+name+"\"\n"+roles)
			l, err := config.Load(ctx, config.Options{Sets: []string{"models.special=" + config.DefaultModel(name)}})
			if err != nil {
				t.Fatal(err)
			}
			in := harness.Launch{Task: "x", TaskDir: dir, Version: "1.2.3"}
			want, _, err := CheckTaskFiles(ctx, l, in)
			if err != nil || len(want) < 4 {
				t.Fatalf("%s: to write: %q, %v", name, want, err)
			}
			if files, err := WriteTaskFiles(ctx, l, in); err != nil || len(files.Warnings) > 0 {
				t.Fatalf("%s: %+v, %v", name, files, err)
			}
			f, err := task.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			old, err := task.Config(ctx, l, dir, f)
			if err != nil {
				t.Fatal(err)
			}
			h, err := Harness(name)
			if err != nil {
				t.Fatal(err)
			}
			generated, err := h.GeneratedFiles(ctx, old, in)
			if got := slices.Sorted(maps.Keys(generated)); err != nil || !slices.Equal(got, slices.Sorted(slices.Values(want))) {
				t.Errorf("%s: GeneratedFiles has %q, %v; WriteTaskFiles wrote %q", name, got, err, want)
			}

			writeTask(t, dir, "schema = 2\nname = \"x\"\n[roles.coordinator]\nharness = \""+other+"\"\n")
			if tt.change != nil {
				if err := tt.change(dir, filepath.Join(dir, task.MetaDir, "cache", "generated.toml")); err != nil {
					t.Fatal(err)
				}
			}
			in.Version = tt.version
			removed, warnings := RemoveTaskFiles(ctx, old, in, name)
			if len(removed) != len(want)-tt.kept || len(warnings) != tt.kept {
				t.Errorf("%s, %s: removed %q, warnings %q; want %d of %q kept", name, tt.name, removed, warnings, tt.kept, want)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || tt.kept == 0 && len(entries) != 1 {
				t.Errorf("%s, %s: left %v, %v", name, tt.name, entries, err)
			}
		}
	}
	if removed, warnings := RemoveTaskFiles(ctx, nil, harness.Launch{TaskDir: t.TempDir()}, "gone"); removed != nil || len(warnings) != 1 || !strings.Contains(warnings[0], `"gone"`) {
		t.Errorf("an unknown harness: removed %q, warnings %q", removed, warnings)
	}
}

// A definition stays when its role becomes a process, but goes with the harness's other files.
func TestRemoveLeftoverDefinition(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()
	l, err := config.Load(ctx, config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range config.InteractiveHarnesses() {
		dir := t.TempDir()
		in := harness.Launch{Task: "x", TaskDir: dir, Version: "1.2.3"}
		var old *config.Loaded
		var definition string
		for _, builder := range []string{"", "[roles.builder]\nharness = \"fake\"\n"} {
			writeTask(t, dir, "schema = 2\nname = \"x\"\n[roles.coordinator]\nharness = \""+name+"\"\n"+builder)
			if _, err := WriteTaskFiles(ctx, l, in); err != nil {
				t.Fatal(err)
			}
			f, err := task.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			if old, err = task.Config(ctx, l, dir, f); err != nil {
				t.Fatal(err)
			}
			found, err := filepath.Glob(filepath.Join(dir, ".*", "agents", harness.BuilderAgent+".md"))
			if err != nil || len(found) != 1 {
				t.Fatalf("%s: the builder's definition: %q, %v", name, found, err)
			}
			if definition, err = filepath.Rel(dir, found[0]); err != nil {
				t.Fatal(err)
			}
		}
		removed, warnings := RemoveTaskFiles(ctx, old, in, name)
		if !slices.Contains(removed, definition) || len(warnings) > 0 {
			t.Errorf("%s: removed %q, warnings %q; want also %s", name, removed, warnings, definition)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
			t.Errorf("%s: left %v, %v", name, entries, err)
		}
	}
}

// A record that can't be saved is one warning, and the files are still written.
func TestTaskFilesWithoutRecord(t *testing.T) {
	testutil.Env(t)
	ctx := context.Background()
	l, err := config.Load(ctx, config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range config.InteractiveHarnesses() {
		dir := t.TempDir()
		writeTask(t, dir, "schema = 2\nname = \"x\"\n[roles.coordinator]\nharness = \""+name+"\"\n")
		if err := os.WriteFile(filepath.Join(dir, task.MetaDir, "cache"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		in := harness.Launch{Task: "x", TaskDir: dir, Version: "1.2.3"}
		_, warnings, err := Coordinator(ctx, l, in, true)
		if err != nil || len(warnings) != 1 || !strings.HasPrefix(warnings[0], "mh couldn't record the files it generated in ") {
			t.Errorf("%s: warnings %q, %v", name, warnings, err)
		}
		if stale, _, err := CheckTaskFiles(ctx, l, in); err != nil || len(stale) > 0 {
			t.Errorf("%s: not written: %q, %v", name, stale, err)
		}
	}
}
