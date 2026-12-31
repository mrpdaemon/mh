package doctor

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrpdaemon/mh/internal/config"
	"github.com/mrpdaemon/mh/internal/harness/claudecode"
	"github.com/mrpdaemon/mh/internal/harness/pi"
	"github.com/mrpdaemon/mh/internal/runner/tmux"
	"github.com/mrpdaemon/mh/internal/session"
	"github.com/mrpdaemon/mh/internal/session/sessiontest"
	"github.com/mrpdaemon/mh/internal/task"
	"github.com/mrpdaemon/mh/internal/tasktype/tasktypetest"
	"github.com/mrpdaemon/mh/internal/testutil"
)

// window records a task window @1 with the agent pane %2.
func window(t *testing.T, dir string) {
	t.Helper()
	write(t, filepath.Join(dir, tmux.StateFile), "session = \"home\"\nwindow = \"@1\"\nagent_pane = \"%2\"\n")
}

// panes makes tmux list that window for a task, with command in its agent pane.
func panes(t *testing.T, bin, task, command string) {
	t.Helper()
	panesWithPID(t, bin, task, command, 0)
}

// panesWithPID also makes pid both the pane's process and the server. If it
// exists, the two have the same name, so the pane reads as starting.
func panesWithPID(t *testing.T, bin, task, command string, pid int) {
	t.Helper()
	script(t, bin, "tmux", fmt.Sprintf(`case "$*" in
-V) echo tmux 3.4 ;;
*list-windows*) printf 'home\t@1\t\t%%s\n' '%[1]s' ;;
*list-panes*) printf 'home\t@1\t%%%%2\t0\t0\t%[3]d\t%[3]d\t%%s\t/\n' '%[2]s' ;;
*) exit 1 ;;
esac`, task, command, pid))
}

// installPlugin records a global install of the plugin at path.
func installPlugin(t *testing.T, e *testutil.Environment, path string) {
	t.Helper()
	write(t, filepath.Join(e.Home, ".claude", "plugins", "installed_plugins.json"),
		`{"version": 2, "plugins": {"mh@mh": [{"scope": "user", "installPath": "`+path+`", "version": "0.9"}]}}`)
}

// line returns the only finding with a name in a group.
func line(t *testing.T, findings []Finding, group, name string) string {
	t.Helper()
	var found []string
	for _, l := range in(findings, group) {
		if _, rest, _ := strings.Cut(l, " "); strings.HasPrefix(rest, name+": ") {
			found = append(found, l)
		}
	}
	if len(found) != 1 {
		t.Errorf("findings about %s: %q", name, found)
		return ""
	}
	return found[0]
}

func wantLine(t *testing.T, group, name, want string) {
	t.Helper()
	if got := line(t, run(), group, name); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestMhOnPath(t *testing.T) {
	e, bin := setup(t, "")
	mh := filepath.Join(bin, "mh")
	wantLine(t, "hooks", "mh", "ok mh: agents and hooks run "+mh)

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script(t, bin, "mh", "exit 1") // it isn't run
	other := "warn mh: agents and hooks run " + mh + ", not this mh (" + self + ") [run make install, or put this mh's folder first on PATH]"
	wantLine(t, "hooks", "mh", other)

	write(t, e.ConfigFile, "[runner\n")
	wantIn(t, run(), "hooks", other)
	remove(t, mh)
	wantIn(t, run(), "hooks", "fail mh: not found on PATH, so agents and hooks can't run it [run make install, or put mh's folder on PATH]")
}

func TestPlugin(t *testing.T) {
	e, _ := setup(t, "")
	const shown = "~/.local/share/mh/claude-code/plugin"
	const fix = " [mh install claude-code; starting a coordinator also does it]"
	dir, err := claudecode.PluginDir()
	if err != nil {
		t.Fatal(err)
	}
	wantLine(t, "hooks", "plugin", "warn plugin: not generated yet: there's no "+shown+fix)
	generatePlugin := func(version string) {
		t.Helper()
		if _, err := claudecode.EnsurePlugin(dir, version); err != nil {
			t.Fatal(err)
		}
	}
	generatePlugin("0.9")
	wantLine(t, "hooks", "plugin", "warn plugin: "+shown+" isn't what this mh generates"+fix)
	generatePlugin(testVersion)
	wantLine(t, "hooks", "plugin", "ok plugin: "+shown+" is up to date")

	// Only a Claude Code coordinator needs it.
	testutil.SetProfile(t, e, "coordinator.harness=agy")
	names := func() []string {
		var out []string
		for _, f := range run() {
			if f.Group == "hooks" {
				out = append(out, f.Name)
			}
		}
		return out
	}
	if got := names(); !slices.Equal(got, []string{"mh", "global plugin"}) {
		t.Errorf("without a Claude Code coordinator: %q", got)
	}
	newTask(t, e, "fix", task.File{})
	if got := names(); !slices.Equal(got, []string{"mh", "plugin", "global plugin", "Claude Code settings", "sessions"}) {
		t.Errorf("with one in a task: %q", got)
	}
}

func TestFxHooks(t *testing.T) {
	testutil.RequireGit(t)
	const (
		name = "fx hooks"
		list = `{"kind":"hook_list","enabled":%v,"hooks":[{"command":"mh hook stop fx","layer":"project","status":"%s"}]}`
		on   = "ok fx hooks: this fx has hooks, and they're on"
	)
	for _, tt := range []struct{ name, answer, want, task string }{
		{"none", "echo unknown command >&2; exit 1", "ok fx hooks: this fx has no hooks; its dev channel has them, as an experiment", ""},
		{"off", "echo '" + fmt.Sprintf(list, false, "waiting") + "'",
			"warn fx hooks: fx's hooks are off, so mh can't see or guard a coordinator there [fx config set experimental.hooks true]", ""},
		{"no answer", "kill -9 $$", "warn fx hooks: fx didn't say whether it has hooks [run fx hook list --json, and see what's wrong]", ""},
		{"trusted", "echo '" + fmt.Sprintf(list, true, "runs") + "'", on, ""},
		{"untrusted", "echo '" + fmt.Sprintf(list, true, "waiting") + "'", on,
			"warn task fix: fx doesn't run mh's hooks there, and may refuse prompts, until you trust the folder [run fx hook trust in ~/Code/tasks/fix]"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e, bin := setup(t, "")
			script(t, bin, "fx", `case "$*" in "hook list --json") `+tt.answer+" ;; *) echo '0.0.21-3653e26 (dev)' ;; esac")
			t.Chdir(t.TempDir()) // fx's answer for a folder is remembered
			for _, f := range run() {
				if f.Name == name {
					t.Errorf("without an fx coordinator: %+v", f)
				}
			}
			newTask(t, e, "other", task.File{})
			newTask(t, e, "fix", task.File{Roles: config.RoleOverrides{"coordinator": {"harness": "fx"}}})
			findings := run()
			if got := line(t, findings, "hooks", name); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
			var tasks []string
			for _, l := range in(findings, "hooks") {
				if strings.Contains(l, " task ") {
					tasks = append(tasks, l)
				}
			}
			if got := strings.Join(tasks, "\n"); got != tt.task {
				t.Errorf("tasks: %s\nwant %s", got, tt.task)
			}
		})
	}
}

func TestFxForeignHooks(t *testing.T) {
	testutil.RequireGit(t)
	e, bin := setup(t, "")
	script(t, bin, "fx", `echo '{"kind":"hook_list","enabled":true,"hooks":[]}'`)
	t.Chdir(t.TempDir())
	dir := newTask(t, e, "fix", task.File{Roles: config.RoleOverrides{"coordinator": {"harness": "fx"}, "builder": {"model": ""}, "explorer": {"model": ""}}})
	path := filepath.Join(dir, ".fx", "hooks.json")
	write(t, path, `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "make lint"}]}]}}`)
	generate(t, "fix", dir, testVersion)
	const fix = "move your own hooks to ~/.fx/hooks.json, then delete the file"
	wantLine(t, "tasks", "task fix", "warn task fix: "+path+" isn't only mh's, so mh left it alone, and it lacks some of mh's hooks. To get mh's version, "+fix+" ["+fix+"]")
}

// A running coordinator keeps a trusted hook file if the user would have to trust the new one.
func TestFxHooksOnlyAtLaunch(t *testing.T) {
	testutil.RequireGit(t)
	e, bin := setup(t, "")
	script(t, bin, "fx", `echo '{"kind":"hook_list","enabled":true,"hooks":[{"command":"mh hook stop fx","layer":"project","status":"runs"}]}'`)
	t.Chdir(t.TempDir())
	dir := newTask(t, e, "fix", task.File{Roles: config.RoleOverrides{"coordinator": {"harness": "fx"}, "builder": {"model": ""}, "explorer": {"model": ""}}})
	generate(t, "fix", dir, testVersion)
	write(t, filepath.Join(dir, ".fx", "hooks.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "mh hook stop fx"}]}]}}`)
	const stale = "warn task fix: missing or out of date: .fx/hooks.json "
	wantLine(t, "tasks", "task fix", stale+"[run $mh-new-task in its coordinator, or start one with mh task run fix]")
	write(t, filepath.Join(dir, ".mcp.json"), "{}")
	wantLine(t, "tasks", "task fix", stale+"[exit its coordinator if one runs, then run mh task run fix]")
}

// A profile's coordinator is enough for the line, but not one in a missing fx.
func TestFxHooksInProfile(t *testing.T) {
	_, bin := setup(t, "[profiles.p.roles.coordinator]\nharness = \"fx\"\n")
	wantLine(t, "hooks", "fx hooks", "ok fx hooks: this fx has no hooks; its dev channel has them, as an experiment")
	remove(t, filepath.Join(bin, "fx"))
	if got := in(run(), "hooks"); slices.ContainsFunc(got, func(l string) bool { return strings.Contains(l, "fx hooks") }) {
		t.Errorf("without fx: %q", got)
	}
}

func TestPiExtension(t *testing.T) {
	e, _ := setup(t, "", "coordinator.harness=pi")
	const (
		name  = "pi extension"
		shown = "~/.local/share/mh/pi/mh.ts"
		fix   = " [start a coordinator in pi, with mh task new or mh task run; that writes it]"
	)
	path, err := pi.ExtensionPath()
	if err != nil {
		t.Fatal(err)
	}
	wantLine(t, "hooks", name, "warn pi extension: not written yet: there's no "+shown+fix)
	write(t, path, "// an older one")
	wantLine(t, "hooks", name, "warn pi extension: "+shown+" isn't what this mh writes"+fix)
	if err := pi.EnsureExtension(path); err != nil {
		t.Fatal(err)
	}
	wantLine(t, "hooks", name, "ok pi extension: "+shown+" is up to date")
	remove(t, path)
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	wantLine(t, "hooks", name, "warn pi extension: mh can't read it: read "+path+": is a directory [make it readable, or remove it]")

	// Only a pi coordinator needs it.
	checked := func() bool {
		return slices.ContainsFunc(run(), func(f Finding) bool { return f.Name == name })
	}
	testutil.NoProfile(t, e)
	testutil.SetProfile(t, e, "reviewer.harness=pi")
	write(t, e.ConfigFile, "profiles.p.roles.coordinator.harness = \"pi\"\n")
	if checked() {
		t.Error("checked without a pi coordinator")
	}
	testutil.NoProfile(t, e)
	write(t, e.ConfigFile, "roles.profile = \"p\"\nprofiles.p.roles.coordinator.harness = \"pi\"\n")
	if !checked() {
		t.Error("not checked with one in the default profile")
	}
	write(t, e.ConfigFile, "roles.profile = \"none\"\nroles.coordinator = { harness = \"pi\", model = \"\" }\n")
	if checked() {
		t.Error("checked while the default profile is unknown")
	}
	newTask(t, e, "fix", task.File{Roles: config.RoleOverrides{"coordinator": {"harness": "pi"}}})
	if !checked() {
		t.Error("not checked with one in a task")
	}
}

func TestGlobalPlugin(t *testing.T) {
	e, _ := setup(t, "")
	const name, fix = "global plugin", " [mh install claude-code --global]"
	wantLine(t, "hooks", name, "ok global plugin: not installed; mh install claude-code --global adds mh's commands to the sessions that you start yourself")

	dir := filepath.Join(e.Home, "installed")
	installPlugin(t, e, dir)
	wantLine(t, "hooks", name, "warn global plugin: installed, but its folder ~/installed is gone"+fix)
	if _, err := claudecode.EnsurePlugin(dir, "0.9"); err != nil {
		t.Fatal(err)
	}
	wantLine(t, "hooks", name, "warn global plugin: version 0.9 is installed, and it isn't what this mh (1.2.3) generates"+fix)
	if _, err := claudecode.EnsurePlugin(dir, testVersion); err != nil {
		t.Fatal(err)
	}
	wantLine(t, "hooks", name, "ok global plugin: installed and up to date")

	record := filepath.Join(e.Home, ".claude", "plugins", "installed_plugins.json")
	write(t, record, `{"version": 3}`)
	wantLine(t, "hooks", name, "warn global plugin: mh can't tell whether it's installed: "+record+" has a format that mh doesn't know (version 3) [look for mh@mh in claude plugin list]")
}

func TestClaudeCodeSettings(t *testing.T) {
	e, _ := setup(t, "")
	const (
		clean = "ok Claude Code settings: none turns mh's hooks off"
		why   = ", so mh's hooks don't run: it can't tell what a session does, or keep a task to one coordinator [remove that setting]"
	)
	check := func(want ...string) {
		t.Helper()
		var got []string
		for _, l := range in(run(), "hooks") {
			if strings.Contains(l, " Claude Code settings: ") {
				got = append(got, l)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("got:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
		}
	}
	check(clean)

	// The user's settings, both for a task and for the next one, are reported once.
	dir := newTask(t, e, "fix", task.File{})
	user := filepath.Join(e.Home, ".claude", "settings.json")
	write(t, user, `{"disableAllHooks": true}`)
	userOff := "fail Claude Code settings: disableAllHooks is true in " + user + why
	check(userOff)
	local := filepath.Join(dir, ".claude", "settings.local.json")
	write(t, local, `{"disableAllHooks": false}`)
	check(userOff) // the next task doesn't have that file

	policy := filepath.Join(managed(), "managed-settings.json")
	write(t, policy, `{"allowManagedHooksOnly": true}`)
	write(t, user, `{"disableAllHooks": tru}`)
	write(t, local, `{"enabledPlugins": {"mh@inline": false}}`)
	check("fail Claude Code settings: allowManagedHooksOnly is true in "+policy+why,
		`fail Claude Code settings: enabledPlugins["mh@inline"] is false in `+local+why,
		"warn Claude Code settings: mh can't tell whether its hooks are off: "+user+": invalid character '}' in literal true (expecting 'e') [correct the file]")

	// A configured agy coordinator leaves only the task's.
	remove(t, policy)
	remove(t, user)
	testutil.SetProfile(t, e, "coordinator.harness=agy")
	check(`fail Claude Code settings: enabledPlugins["mh@inline"] is false in ` + local + why)
}

// New tasks of a type run on the profile that it names, so what its coordinator's harness needs
// is checked before there's a task.
func TestHooksOfATypesProfile(t *testing.T) {
	const plugin, extension, settings = "warn plugin", "warn pi extension", "fail Claude Code settings"
	for _, tc := range []struct {
		configured, profile string   // the coordinators' harnesses
		unnamed, named      []string // the findings without and with a type that names the profile
	}{
		{"pi", "claude-code", []string{extension}, []string{plugin, extension, settings}},
		{"claude-code", "pi", []string{plugin, settings}, []string{plugin, extension, settings}},
		{"agy", "claude-code", nil, []string{plugin, settings}},
		{"agy", "pi", nil, []string{extension}},
	} {
		t.Run(tc.profile+" on "+tc.configured, func(t *testing.T) {
			e, _ := setup(t, "[profiles.p.roles.coordinator]\nharness = \""+tc.profile+"\"\n", "coordinator.harness="+tc.configured)
			survey := tasktypetest.Register(t)
			write(t, filepath.Join(e.Home, ".claude", "settings.json"), `{"disableAllHooks": true}`)
			findings := func(sets ...string) []string {
				var got []string
				for _, l := range in(run(sets...), "hooks") {
					if name, _, _ := strings.Cut(l, ": "); name != "ok mh" && name != "ok global plugin" {
						got = append(got, name)
					}
				}
				return got
			}
			if got := findings(); !slices.Equal(got, tc.unnamed) {
				t.Errorf("no type names the profile: %q, want %q", got, tc.unnamed)
			}
			for _, typ := range []string{"development", survey.Name} {
				if got := findings("types." + typ + ".profile=p"); !slices.Equal(got, tc.named) {
					t.Errorf("%s names it: %q, want %q", typ, got, tc.named)
				}
			}
		})
	}
}

func TestSessions(t *testing.T) {
	const clean = "ok sessions: mh knows the session of every coordinator that runs in a task's window"
	e, bin := setup(t, "")
	dir := newTask(t, e, "fix", task.File{})
	sessions := func(sets ...string) string {
		var got []string
		for _, l := range in(run(sets...), "hooks") {
			if strings.Contains(l, " sessions: ") || strings.Contains(l, " task fix: ") {
				got = append(got, l)
			}
		}
		return strings.Join(got, "\n")
	}
	check := func(what, want string) {
		t.Helper()
		if got := sessions(); got != want {
			t.Errorf("%s: %s\nwant %s", what, got, want)
		}
	}
	check("no window", clean)
	window(t, dir)
	panes(t, bin, "fix", "bash")
	check("a shell", clean)
	panes(t, bin, "fix", "mh")
	check("mh itself", clean)
	panes(t, bin, "fix", filepath.Base(os.Args[0]))
	check("this binary", clean)

	panesWithPID(t, bin, "fix", "tmux", os.Getpid())
	check("a starting pane", clean)

	panes(t, bin, "fix", "claude")
	const unknown = "warn task fix: claude runs in the coordinator's pane, but mh has no record of a running session [exit it, then run mh task run fix]"
	check("no session", unknown)
	pid, stop := testutil.Sleeper(t)
	sessiontest.Put(t, dir, "s1", session.RoleCoordinator, pid)
	check("a live session", clean)
	stop()
	check("a dead session", unknown)
	records := filepath.Join(dir, ".mh", "sessions")
	remove(t, records)
	write(t, records, "")
	check("unreadable records", "warn task fix: mh can't read its sessions: open "+records+": not a directory [make the folder readable]")
	remove(t, records)
	if got := sessions("runner.kind=terminal"); got != "" {
		t.Errorf("terminal runner: %s", got)
	}

	newTask(t, e, "fix", task.File{Roles: config.RoleOverrides{"coordinator": {"harness": "agy"}}})
	panes(t, bin, "fix", "agy")
	check("agy", "warn task fix: agy runs in the coordinator's pane, but mh has no record of a running session; agy reports none before the first prompt "+
		"[type a prompt if it's a new session, or else exit it, then run mh task run fix]")

	newTask(t, e, "fix", task.File{Roles: config.RoleOverrides{"coordinator": {"harness": "fx"}}})
	panes(t, bin, "fix", "fx")
	check("fx without hooks", "")
	hooked := t.TempDir() // the first fx's answer for the folder is remembered
	script(t, hooked, "fx", `echo '{"kind":"hook_list","enabled":true,"hooks":[]}'`)
	t.Setenv("PATH", hooked+string(os.PathListSeparator)+os.Getenv("PATH"))
	check("fx with hooks", "warn task fix: fx runs in the coordinator's pane, but mh has no record of a running session; fx reports none before the first prompt "+
		"[type a prompt if it's a new session, or else exit it, then run mh task run fix]")

	newTask(t, e, "fix", task.File{Roles: config.RoleOverrides{"coordinator": {"harness": "agy"}}})
	script(t, bin, "tmux", "echo boom >&2; exit 1")
	check("tmux fails", "warn sessions: not checked, since tmux doesn't work: tmux list-windows: boom [fix tmux first]")
	setFor(t, &tmuxTimeout, 300*time.Millisecond)
	setFor(t, &versionTimeout, 300*time.Millisecond)
	script(t, bin, "tmux", "exec sleep 1000")
	if got := sessions(); !strings.HasPrefix(got, "warn sessions: not checked, since tmux doesn't work: ") {
		t.Errorf("tmux hangs: %s", got)
	}
}
