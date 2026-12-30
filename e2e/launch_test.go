package e2e

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// TestTaskNewLaunch opens the coordinator on a private tmux server, with a stub claude.
func TestTaskNewLaunch(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	// The plugin runs `mh` from PATH, so put this binary there; mh warns otherwise.
	t.Setenv("PATH", filepath.Dir(mhBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	codeDir := filepath.Join(e.Root, "code")
	app := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ncode_dir = \""+codeDir+"\"\n[repos.app]\npath = \""+app+"\"\n"+
		"[runner.tmux]\nsocket = \""+sock+"\"\n")
	dir := filepath.Join(codeDir, "tasks", "t1")

	r := mh(t, e.Root, nil, "task", "new", "t1", "--repos", "app", "--from", "ABC-1 it's; urgent")
	if r.code != 0 || !strings.Contains(r.stdout, "coordinator started in tmux session home, window t1") || r.stderr != "" {
		t.Fatalf("task new: %+v", r)
	}
	plugin := filepath.Join(e.DataHome, "mh", "claude-code", "plugin")
	want := "ARGS [--model] [opus] [--effort] [high] [--allowedTools] [Bash(mh role *)] [Bash(mh task status *)] [Bash(mh task preview *)] [Bash(mh task diff *)] [Bash(mh task transcript *)] [Bash(mh agent begin *)] [Bash(mh agent finish *)] " +
		"[--plugin-dir] [" + plugin + "] [/mh:new-task ABC-1 it's; urgent]\nPWD " + dir + "\nENV coordinator t1\n"
	if got := waitFile(t, log, "ENV coordinator t1\n"); got != want {
		t.Errorf("claude log = %q\nwant %q", got, want)
	}

	checkShellPane(t, e, sock, dir)

	b, err := os.ReadFile(filepath.Join(dir, ".claude", "agents", "mh-builder.md"))
	if err != nil || !strings.HasPrefix(string(b), "---\nname: mh-builder\n") || !strings.Contains(string(b), "\nmodel: \"opus\"\n") ||
		!strings.Contains(string(b), "<!-- mh role builder, mh ") || strings.Contains(string(b), "`app/`") {
		t.Errorf("mh-builder = %q, %v", b, err)
	}
	settings, err := os.ReadFile(filepath.Join(dir, ".claude", "settings.json"))
	if err != nil || !strings.Contains(string(settings), `"Bash(mh task land *)"`) || !strings.Contains(string(settings), `"Bash(git push *)"`) || strings.Contains(string(settings), `"allow"`) {
		t.Errorf("settings.json = %q, %v", settings, err)
	}
	// The launch adds only the definitions, the gate rules and the runner's record of the window.
	mustMH(t, e.Root, "task", "new", "t2", "--repos", "app", "--no-run")
	wantFiles := append(taskFiles(t, filepath.Join(codeDir, "tasks", "t2")),
		".mh/runner.toml", ".mh/cache/generated.toml", ".claude/agents/mh-builder.md", ".claude/agents/mh-explorer.md", ".claude/settings.json")
	slices.Sort(wantFiles)
	if got := taskFiles(t, dir); !slices.Equal(got, wantFiles) {
		t.Errorf("task folder has %q\nwant %q", got, wantFiles)
	}

	// Archiving closes the recorded window, and only that one.
	if err := exec.Command("tmux", "-L", sock, "new-window", "-d", "-t", "=home:", "-n", "other").Run(); err != nil {
		t.Fatal(err)
	}
	r = mh(t, e.Root, nil, "task", "archive", "t1")
	if r.code != 0 || r.stderr != "" {
		t.Fatalf("archive: %+v", r)
	}
	out, err := exec.Command("tmux", "-L", sock, "list-windows", "-a", "-F", "#{window_name}").Output()
	if err != nil || strings.TrimSpace(string(out)) != "other" {
		t.Errorf("windows after archive: %q, %v; want only other", out, err)
	}
}

func TestTaskNewStacked(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	app := testutil.Clone(t, testutil.Origin(t))
	tasks := filepath.Join(e.Root, "tasks")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\n"+
		"[runner.tmux]\nsocket = \""+sock+"\"\nsplit = \"stacked\"\n")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app")
	waitFile(t, log, "ENV coordinator t1\n")

	out, err := exec.Command("tmux", "-L", sock, "list-panes", "-t", "=home:t1", "-F", "#{pane_id} #{pane_left} #{?pane_top,below,top}").Output()
	panes := strings.Fields(string(out))
	if err != nil || len(panes) != 6 || !slices.Equal(panes[1:3], []string{"0", "top"}) || !slices.Equal(panes[4:], []string{"0", "below"}) {
		t.Fatalf("panes: %q, %v", out, err)
	}
	state, err := os.ReadFile(filepath.Join(tasks, "t1", ".mh", "runner.toml"))
	if err != nil || !strings.Contains(string(state), "agent_pane = \""+panes[0]+"\"\n") {
		t.Errorf("runner.toml = %q, %v; want the top pane, %s", state, err, panes[0])
	}
}

func TestTaskNewZoom(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	app := testutil.Clone(t, testutil.Origin(t))
	tasks := filepath.Join(e.Root, "tasks")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\n"+
		"[runner.tmux]\nsocket = \""+sock+"\"\nzoom = true\n")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app")
	waitFile(t, log, "ENV coordinator t1\n")

	state, err := os.ReadFile(filepath.Join(tasks, "t1", ".mh", "runner.toml"))
	if err != nil {
		t.Fatal(err)
	}
	var agent string
	for _, line := range strings.Split(string(state), "\n") {
		if rest, ok := strings.CutPrefix(line, "agent_pane = \""); ok {
			agent, _, _ = strings.Cut(rest, `"`)
		}
	}
	if agent == "" {
		t.Fatalf("runner.toml = %q", state)
	}
	tmuxOut := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("tmux", append([]string{"-L", sock}, args...)...).Output()
		if err != nil {
			t.Fatalf("tmux %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	if got := tmuxOut("display-message", "-p", "-t", "=home:t1", "#{window_zoomed_flag}"); got != "1" {
		t.Errorf("zoomed = %q, want 1", got)
	}
	if got := tmuxOut("display-message", "-p", "-t", agent, "#{pane_active}"); got != "1" {
		t.Errorf("agent pane %s active = %q, want 1", agent, got)
	}
}

// TestTaskRunInOwnPane runs `mh task run` in the agent pane itself: the
// coordinator replaces mh there, but only at a terminal.
func TestTaskRunInOwnPane(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	log := testutil.StubClaude(t)
	t.Setenv("PATH", filepath.Dir(mhBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	app := testutil.Clone(t, testutil.Origin(t))
	tasks := filepath.Join(e.Root, "tasks")
	writeFile(t, e.ConfigFile, "[paths]\ntasks_dir = \""+tasks+"\"\n[repos.app]\npath = \""+app+"\"\n"+
		"[runner.tmux]\nsocket = \""+sock+"\"\n")
	mustMH(t, e.Root, "task", "new", "t1", "--repos", "app")
	first := waitFile(t, log, "ENV coordinator t1\n")
	agent := "=home:t1.1"
	typeLine := func(line string) {
		t.Helper()
		if out, err := exec.Command("tmux", "-L", sock, "send-keys", "-t", agent, line, "Enter").CombinedOutput(); err != nil {
			t.Fatalf("send-keys: %v: %s", err, out)
		}
	}

	out := filepath.Join(e.Root, "run.out")
	why := "coordinator window already open in tmux session home; nothing was started: mh itself runs in the coordinator's pane, without a terminal\n" +
		"attach with: tmux -L " + sock + " attach -t home\n"
	typeLine("mh task run t1 > " + out + " 2>&1; echo END >> " + out)
	if got := waitFile(t, out, "END\n"); got != why+"END\n" {
		t.Errorf("without a terminal on stdout: %q", got)
	}
	typeLine("mh task run t1 < /dev/null; echo END2 >> " + out)
	waitFile(t, out, "END2\n")
	if got := waitFile(t, log, ""); got != first {
		t.Errorf("claude ran without a terminal: %q", got)
	}

	typeLine("cd / && clear")
	typeLine("mh task run t1; echo END3 >> " + out)
	waitFile(t, out, "END3\n")
	if got := waitFile(t, log, ""); got != first+first {
		t.Errorf("claude log = %q\nwant %q twice", got, first)
	}
	writeFile(t, filepath.Join(e.Home, ".claude", "projects", task.ClaudeSlug(filepath.Join(tasks, "t1")), "s-1.jsonl"),
		`{"type":"user","entrypoint":"cli","message":{"content":"hi"}}`+"\n"+`{"type":"assistant","message":{"content":[{"type":"text","text":"ok"}]}}`+"\n")
	typeLine("mh task run --continue t1; echo END4 >> " + out)
	waitFile(t, out, "END4\n")
	if got, want := waitFile(t, log, ""), first+first+strings.Replace(first, "[/mh:new-task]", "[--resume] [s-1]", 1); got != want {
		t.Errorf("claude log with --continue = %q\nwant %q", got, want)
	}
	// Nothing was typed for it: the command would show in the pane.
	screen, err := exec.Command("tmux", "-L", sock, "capture-pane", "-p", "-J", "-t", agent).Output()
	if err != nil || strings.Contains(string(screen), "--plugin-dir") {
		t.Errorf("pane shows %q, %v", screen, err)
	}
}

// TestTaskNewLaunchAgy opens an agy coordinator from a profile, with a stub agy.
func TestTaskNewLaunchAgy(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	log := testutil.StubAgent(t, "agy")
	testutil.SetSSHVars(t)
	t.Setenv("PATH", filepath.Dir(mhBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	codeDir := filepath.Join(e.Root, "code")
	app := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ncode_dir = \""+codeDir+"\"\n[repos.app]\npath = \""+app+"\"\n"+
		"[runner.tmux]\nsocket = \""+sock+"\"\n"+
		"[harnesses.agy]\nlaunch_args = [\"--mode\", \"auto\"]\n"+
		"[profiles.agy.roles.coordinator]\nharness = \"agy\"\n"+
		"[profiles.agy.roles.builder]\nmodel = \"flash\"\n"+
		"[profiles.agy.roles.reviewer]\nharness = \"claude-code\"\n")
	dir := filepath.Join(codeDir, "tasks", "t1")

	r := mh(t, e.Root, nil, "task", "new", "t1", "--repos", "app", "--profile", "agy", "--from", "ABC-1 it's; urgent")
	if r.code != 0 || !strings.Contains(r.stdout, "coordinator started in tmux session home, window t1") || r.stderr != "" {
		t.Fatalf("task new: %+v", r)
	}
	want := "ARGS [--no-server] [--mode] [auto] [-i] [/mh-new-task ABC-1 it's; urgent]\nPWD " + dir + "\nENV coordinator t1\n"
	if got := waitFile(t, log, "ENV coordinator t1\n"); got != want {
		t.Errorf("agy log = %q\nwant %q", got, want)
	}
	env, err := os.ReadFile(log + ".env")
	if err != nil || !strings.Contains(string(env), "MH_TASK_DIR="+dir+"\n") {
		t.Errorf("agent pane env: %v\n%s", err, env)
	}
	testutil.CheckSSHVars(t, "agy", string(env), false)
	testutil.CheckSSHVars(t, "shell pane", checkShellPane(t, e, sock, dir), true)

	for name, model := range map[string]string{"mh-builder": "flash", "mh-explorer": "inherit"} {
		b, err := os.ReadFile(filepath.Join(dir, ".agents", "agents", name+".md"))
		if err != nil || !strings.HasPrefix(string(b), "---\nname: \""+name+"\"\n") ||
			!strings.Contains(string(b), "\nmodel: \""+model+"\"\n") || !strings.Contains(string(b), "<!-- mh role "+strings.TrimPrefix(name, "mh-")+", mh ") {
			t.Errorf("%s = %q, %v", name, b, err)
		}
	}
	runAgyHooks(t, e, dir)

	// The launch adds only .agents, and mh's records of its files and the window.
	mustMH(t, e.Root, "task", "new", "t2", "--repos", "app", "--profile", "agy", "--no-run")
	wantFiles := append(taskFiles(t, filepath.Join(codeDir, "tasks", "t2")),
		".mh/runner.toml", ".mh/cache/generated.toml", ".agents/agents/mh-builder.md", ".agents/agents/mh-explorer.md", ".agents/hooks.json", ".agents/skills/mh-new-task/SKILL.md")
	slices.Sort(wantFiles)
	if got := taskFiles(t, dir); !slices.Equal(got, wantFiles) {
		t.Errorf("task folder has %q\nwant %q", got, wantFiles)
	}
	if exists(filepath.Join(e.DataHome, "mh", "claude-code")) {
		t.Error("the Claude Code plugin was generated")
	}
}

// TestTaskNewLaunchFx opens an fx coordinator from a profile, with a stub fx.
func TestTaskNewLaunchFx(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	log := testutil.StubAgent(t, "fx")
	tasks := terminalSetup(t, e, "tmux.socket = \""+sock+"\"\n"+
		"[harnesses.fx]\nlaunch_args = [\"--permission-mode\", \"ask\"]\n"+
		"[profiles.fx.roles]\ncoordinator = { harness = \"fx\", effort = \"xhigh\" }\nbuilder.model = \"some-vendor/some-model\"\nreviewer.harness = \"fx\"")
	dir := filepath.Join(tasks, "t1")

	r := mh(t, e.Root, nil, "task", "new", "t1", "--repos", "app", "--profile", "fx", "--from", "ABC-1 it's; urgent")
	const notIndependent = "mh: note: the coordinator and the reviewer both run in fx, so this task's reviews aren't independent\n"
	if r.code != 0 || !strings.Contains(r.stdout, "coordinator started in tmux session home, window t1") || r.stderr != notIndependent {
		t.Fatalf("task new: %+v", r)
	}
	want := "ARGS [--effort] [xhigh] [--permission-mode] [ask] [$mh-new-task ABC-1 it's; urgent]\nPWD " + dir + "\nENV coordinator t1\n"
	if got := waitFile(t, log, "ENV coordinator t1\n"); got != want {
		t.Errorf("fx log = %q\nwant %q", got, want)
	}
	env, err := os.ReadFile(log + ".env")
	if err != nil || !strings.Contains(string(env), "MH_TASK_DIR="+dir+"\n") {
		t.Errorf("agent pane env: %v\n%s", err, env)
	}
	checkShellPane(t, e, sock, dir)

	wantFiles := []string{".agents/skills/mh-new-task/SKILL.md"}
	for agent, want := range map[string][2]string{ // model and effort
		"mh-builder": {"some-vendor/some-model", ""}, "mh-explorer": {}, "mh-reviewer": {"", "high"}, "mh-runner": {},
	} {
		profile, prompt := ".fx/agents/"+agent+"/profile.json", ".fx/agents/"+agent+"/prompt.md"
		wantFiles = append(wantFiles, profile, prompt)
		var got struct{ Model, Effort string }
		b, err := os.ReadFile(filepath.Join(dir, profile))
		if err == nil {
			err = json.Unmarshal(b, &got)
		}
		if err != nil || got.Model != want[0] || got.Effort != want[1] {
			t.Errorf("%s = %s, %v; want model and effort %q", profile, b, err, want)
		}
		b, err = os.ReadFile(filepath.Join(dir, prompt))
		start := "<!-- mh role " + strings.TrimPrefix(agent, "mh-") + ", mh "
		if agent == "mh-runner" {
			start = "# mh runner\n"
		}
		if err != nil || !strings.HasPrefix(string(b), start) {
			t.Errorf("%s = %q, %v", prompt, b, err)
		}
	}
	// The launch adds only those, and mh's records of its files and the window.
	mustMH(t, e.Root, "task", "new", "t2", "--repos", "app", "--profile", "fx", "--no-run")
	wantFiles = append(append(wantFiles, taskFiles(t, filepath.Join(tasks, "t2"))...), ".mh/runner.toml", ".mh/cache/generated.toml")
	slices.Sort(wantFiles)
	if got := taskFiles(t, dir); !slices.Equal(got, wantFiles) {
		t.Errorf("task folder has %q\nwant %q", got, wantFiles)
	}
	if exists(filepath.Join(e.DataHome, "mh", "claude-code")) {
		t.Error("the Claude Code plugin was generated")
	}
	// It has all of the task's files above, so none for hooks: this fx has none.
	if exists(filepath.Join(dir, ".fx", "hooks.json")) {
		t.Error("the hook file was written")
	}
}

// TestTaskNewLaunchFxHooks opens an fx coordinator with a stub of an fx that has
// hooks, and follows the task's state while the hooks run.
func TestTaskNewLaunchFxHooks(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	log := testutil.StubAgent(t, "fx")
	t.Setenv("STUB_FX_HOOKS", "on")
	tasks := terminalSetup(t, e, "tmux.socket = \""+sock+"\"\n"+
		"[profiles.fx.roles]\ncoordinator.harness = \"fx\"\nbuilder.model = \"some-vendor/some-model\"\nreviewer.harness = \"claude-code\"")
	dir := filepath.Join(tasks, "t1")
	r := mh(t, e.Root, nil, "task", "new", "t1", "--repos", "app", "--profile", "fx")
	if r.code != 0 || r.stderr != "mh: note: trusted mh's hooks for fx in t1\n" {
		t.Fatalf("task new: %+v", r)
	}
	waitFile(t, log, "ENV coordinator t1\n")
	list := dir + ": hook list --json\n"
	if got, want := waitFile(t, log+".hooks", ""), list+list+dir+": hook trust\n"+list; got != want {
		t.Errorf("fx was asked %q, want %q", got, want)
	}

	b, err := os.ReadFile(filepath.Join(dir, ".fx", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []struct{ Type, Command string }
		}
	}
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	frontMatter := func(waiting string) {
		t.Helper()
		writeFile(t, filepath.Join(dir, "progress.md"), "---\nphase: design\n"+waiting+"---\n")
	}
	frontMatter("")
	gated := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"ask","permissionDecisionReason":"mh asks the user before every ` + "`git push`" + `."}}` + "\n"
	// fire runs the file's command for an event through sh, as fx does.
	fire := func(name, want string) {
		t.Helper()
		payload, err := os.ReadFile(filepath.Join("..", "internal", "hook", "testdata", "fx", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		event, _, _ := strings.Cut(name, "-")
		groups := file.Hooks[event]
		if len(groups) != 1 || len(groups[0].Hooks) != 1 {
			t.Fatalf("hooks for %s: %+v", event, groups)
		}
		if event == "PreToolUse" && groups[0].Matcher != "shell" {
			t.Errorf("matcher for %s: %q", event, groups[0].Matcher)
		}
		cmd := exec.Command("sh", "-c", groups[0].Hooks[0].Command)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "MH_ROLE=coordinator", "MH_TASK_DIR="+dir)
		cmd.Stdin = strings.NewReader(strings.NewReplacer("/home/user/tasks/demo", dir, "make test", "cd app && git push", "333333333333", "111111111111").Replace(string(payload)))
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != want {
			t.Errorf("%s: %v, printed %s, want %s", name, err, out, want)
		}
	}
	state := func(want string) {
		t.Helper()
		var list []struct {
			Name      string
			Attention struct{ State, Summary string }
		}
		out := mustMH(t, dir, "task", "list", "--json").stdout
		if err := json.Unmarshal([]byte(out), &list); err != nil {
			t.Fatal(err)
		}
		if len(list) != 1 || strings.TrimSpace(list[0].Attention.State+" "+list[0].Attention.Summary) != want {
			t.Errorf("list, want %s:\n%s", want, out)
		}
	}

	state("stopped never started")
	fire("SessionStart-startup", "")
	state("idle")
	fire("UserPromptSubmit", "")
	fire("PreModelRequest", "")
	fire("PreToolUse", gated)
	state("working")
	fire("PermissionRequest", "")
	state("needs-you permission prompt: shell")
	fire("PostToolUse", "")
	fire("PostToolBatch", "")
	state("working")
	t.Setenv("STUB_FX_LIVE", `[{"id":"111111111111","state":"working","agents":[{"id":"222222222222","state":"working"}]}]`)
	fire("Stop", "")
	state("waiting-on-agents 1 subagent")
	fire("PreModelRequest-subagent-report", "")
	state("working")
	t.Setenv("STUB_FX_LIVE", `[{"id":"111111111111","state":"idle"}]`)
	fire("Stop", "")
	state("idle")
	fire("UserPromptSubmit", "")
	frontMatter("waiting: {kind: decision, summary: retries}\n")
	fire("Stop", "")
	state("needs-you decision: retries")
	// fx restarts itself for an update: the process that ran the hooks, here the test, goes on.
	frontMatter("")
	fire("SessionEnd-exit", "")
	state("idle")
	fire("SessionStart-resume", "")
	fire("UserPromptSubmit", "")
	state("working")
	if log := filepath.Join(dir, ".mh", "hooks.log"); exists(log) {
		b, _ := os.ReadFile(log)
		t.Errorf("hooks.log was written: %s", b)
	}
}

// runAgyHooks runs the commands in the task's hooks.json through sh, as agy
// does, with recorded payloads. It works on a copy, to leave the task's files alone.
func runAgyHooks(t *testing.T, e *testutil.Environment, dir string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, ".agents", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	type handler struct{ Type, Command string }
	var hooks map[string]map[string][]struct {
		handler
		Matcher string
		Hooks   []handler
	}
	if err := json.Unmarshal(b, &hooks); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(filepath.Dir(dir), "hooked")
	for _, name := range []string{".mh/task.toml", ".agents/hooks.json"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(copied, name), string(b))
	}
	for _, name := range []string{"SessionStart-new", "PreInvocation-turn-start", "PreToolUse", "Stop-idle"} {
		payload, err := os.ReadFile(filepath.Join("..", "internal", "hook", "testdata", "agy", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		event, _, _ := strings.Cut(name, "-")
		if len(hooks["mh"][event]) != 1 {
			t.Fatalf("hooks for %s: %+v", event, hooks["mh"][event])
		}
		h, want := hooks["mh"][event][0].handler, ""
		if group := hooks["mh"][event][0]; event == "PreToolUse" {
			if group.Matcher != "run_command" || len(group.Hooks) != 1 {
				t.Fatalf("hooks for %s: %+v", event, group)
			}
			h, want = group.Hooks[0], `{"decision":"force_ask","reason":"mh asks the user before every `+"`git push`"+`."}`+"\n"
			payload = []byte(strings.ReplaceAll(string(payload), "make test", "cd app && git push"))
		}
		if h.Type != "command" {
			t.Fatalf("hook for %s: %+v", event, h)
		}
		cmd := exec.Command("sh", "-c", h.Command)
		cmd.Dir = filepath.Join(copied, ".agents")
		cmd.Env = append(os.Environ(), "MH_ROLE=coordinator", "MH_TASK_DIR="+copied)
		cmd.Stdin = strings.NewReader(strings.ReplaceAll(string(payload), "/home/user/tasks/demo", copied))
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != want {
			t.Errorf("%s: %v, printed %s, want %s", event, err, out, want)
		}
	}
	if got, want := eventTypes(readEvents(t, copied)), []string{"session.started", "session.claimed", "turn.ended"}; !slices.Equal(got, want) {
		t.Errorf("events %q, want %q", got, want)
	}
	if exists(filepath.Join(copied, ".mh", "hooks.log")) {
		t.Error("hooks.log was written")
	}
	if err := os.RemoveAll(copied); err != nil {
		t.Fatal(err)
	}
}

// TestTaskNewLaunchPi opens a pi coordinator from a profile, with a stub pi, and
// reopens the conversation that the hooks recorded, in a task with a copy of a default profile.
func TestTaskNewLaunchPi(t *testing.T) {
	e := testutil.Env(t)
	sock := testutil.Tmux(t)
	log := testutil.StubAgent(t, "pi")
	t.Setenv("PATH", filepath.Dir(mhBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	codeDir := filepath.Join(e.Root, "code")
	app := testutil.Clone(t, testutil.Origin(t))
	writeFile(t, e.ConfigFile, "[paths]\ncode_dir = \""+codeDir+"\"\n[repos.app]\npath = \""+app+"\"\n"+
		"[runner.tmux]\nsocket = \""+sock+"\"\n"+
		"[harnesses.pi]\nlaunch_args = [\"--verbose\"]\n"+
		"[profiles.pi.roles.coordinator]\nharness = \"pi\"\nmodel = \"local/test-model\"\neffort = \"medium\"\n")
	dir := filepath.Join(codeDir, "tasks", "t1")

	r := mh(t, e.Root, nil, "task", "new", "t1", "--repos", "app", "--profile", "pi", "--from", "ABC-1 it's; urgent")
	if r.code != 0 || !strings.Contains(r.stdout, "coordinator started in tmux session home, window t1") || r.stderr != "" {
		t.Fatalf("task new: %+v", r)
	}
	extension := filepath.Join(e.DataHome, "mh", "pi", "mh.ts")
	args := "ARGS [--model] [local/test-model] [--thinking] [medium] [--no-approve] [--verbose] [-e] [" + extension + "] "
	want := args + "[/mh-new-task ABC-1 it's; urgent]\nPWD " + dir + "\nENV coordinator t1\n"
	if got := waitFile(t, log, "ENV coordinator t1\n"); got != want {
		t.Errorf("pi log = %q\nwant %q", got, want)
	}
	env, err := os.ReadFile(log + ".env")
	if err != nil || !strings.Contains(string(env), "MH_TASK_DIR="+dir+"\n") {
		t.Errorf("agent pane env: %v\n%s", err, env)
	}
	checkShellPane(t, e, sock, dir)
	source, err := os.ReadFile(filepath.Join("..", "internal", "harness", "pi", "mh.ts"))
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(extension); err != nil || string(b) != string(source) {
		t.Errorf("the extension isn't mh.ts: %v", err)
	}

	// The launch adds only mh's record of the window.
	mustMH(t, e.Root, "task", "new", "t2", "--repos", "app", "--set", "roles.profile=pi", "--no-run")
	other := filepath.Join(codeDir, "tasks", "t2")
	wantFiles := append(taskFiles(t, other), ".mh/runner.toml")
	slices.Sort(wantFiles)
	if got := taskFiles(t, dir); !slices.Equal(got, wantFiles) {
		t.Errorf("task folder has %q\nwant %q", got, wantFiles)
	}
	if exists(filepath.Join(e.DataHome, "mh", "claude-code")) {
		t.Error("the Claude Code plugin was generated")
	}

	session := filepath.Join(e.Root, "session.jsonl")
	writeFile(t, session, `{"type":"message","id":"1","parentId":null,"message":{"role":"assistant","content":[]}}`+"\n")
	runPiHooks(t, other, session)
	mustMH(t, e.Root, "task", "run", "--continue", "t2")
	want += args + "[--session] [" + session + "]\nPWD " + other + "\nENV coordinator t2\n"
	if got := waitFile(t, log, "ENV coordinator t2\n"); got != want {
		t.Errorf("pi log with --continue = %q\nwant %q", got, want)
	}
}

// runPiHooks feeds a session's payloads to mh, as the extension does.
func runPiHooks(t *testing.T, dir, session string) {
	t.Helper()
	for _, name := range []string{
		"session-start-startup", "prompt-submit-user", "post-tool-agent-start", "pre-tool-push", "notification-dialog-open",
		"post-tool-dialog-closed", "stop-completed", "session-end-quit",
	} {
		b, err := os.ReadFile(filepath.Join("..", "internal", "hook", "testdata", "pi", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var payload map[string]any
		if err := json.Unmarshal(b, &payload); err != nil {
			t.Fatal(err)
		}
		payload["cwd"], payload["transcript_path"] = dir, session
		if b, err = json.Marshal(payload); err != nil {
			t.Fatal(err)
		}
		event, want := "", ""
		for _, e := range []string{"session-start", "prompt-submit", "post-tool", "pre-tool", "notification", "stop", "session-end"} {
			if strings.HasPrefix(name, e+"-") {
				event = e
			}
		}
		if event == "pre-tool" {
			want = "{\"ask\":\"mh asks the user before every `git push`.\"}\n"
		}
		cmd := exec.Command(mhBin, "hook", event, "pi")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "MH_ROLE=coordinator", "MH_TASK_DIR="+dir)
		cmd.Stdin = strings.NewReader(string(b))
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != want {
			t.Errorf("%s: %v, printed %s, want %s", name, err, out, want)
		}
	}
	want := []string{"session.started", "session.claimed", "permission.requested", "turn.ended", "session.ended"}
	got := slices.DeleteFunc(eventTypes(readEvents(t, dir)), func(s string) bool { return !slices.Contains(want, s) })
	if !slices.Equal(got, want) {
		t.Errorf("events %q, want %q", got, want)
	}
	if exists(filepath.Join(dir, ".mh", "hooks.log")) {
		t.Error("hooks.log was written")
	}
}

// taskFiles lists every file under dir, sorted, by relative path.
func taskFiles(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		files = append(files, rel)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(files)
	return files
}

// checkShellPane checks that window t1's shell pane is in the task folder and
// gets the task's variables, but not MH_ROLE.
func checkShellPane(t *testing.T, e *testutil.Environment, sock, dir string) (env string) {
	t.Helper()
	panes, err := exec.Command("tmux", "-L", sock, "list-panes", "-t", "=home:t1", "-F", "#{pane_index}\t#{pane_id}\t#{pane_current_path}").Output()
	lines := strings.Split(strings.TrimSpace(string(panes)), "\n")
	if err != nil || len(lines) != 2 {
		t.Fatalf("panes: %q, %v", panes, err)
	}
	shell := strings.SplitN(lines[0], "\t", 3)
	if len(shell) != 3 || shell[0] != "0" {
		t.Fatalf("first pane: %q", lines[0])
	}
	envFile := filepath.Join(e.Root, "shell-env")
	if err := exec.Command("tmux", "-L", sock, "send-keys", "-t", shell[1], "-l",
		"{ env; echo END; } > "+envFile+"\n").Run(); err != nil {
		t.Fatal(err)
	}
	env = waitFile(t, envFile, "END\n")
	if !strings.Contains(env, "MH_TASK=t1\n") || !strings.Contains(env, "MH_TASK_DIR="+dir+"\n") || strings.Contains(env, "MH_ROLE=") {
		t.Errorf("shell pane env:\n%s", env)
	}
	if shell[2] != dir {
		t.Errorf("shell pane cwd = %s, want %s", shell[2], dir)
	}
	return env
}
